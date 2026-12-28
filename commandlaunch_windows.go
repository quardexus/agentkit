//go:build windows

// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Antigravity's headless run starts a detached background updater
// (`agy --bg-updater`, once per 15-minute check window) which in turn runs
// `agy --version` with default creation flags. That grandchild has no console
// to inherit, so Windows gives it a fresh, visible conhost window for about
// 85 ms: the console flash users saw on the first request after a pause. No
// flag passed to the first agy process (CREATE_NO_WINDOW, a hidden
// CREATE_NEW_CONSOLE) reaches that grandchild — the updater is created without
// a console on purpose. What every descendant does inherit is the desktop, so
// agy is started on a private desktop that is never switched to: any console
// window created anywhere in its process tree opens there instead of on the
// user's screen. Pipes, environment, working directory, job-object guarding and
// context cancellation behave exactly as with os/exec.
var hiddenAgentDesktopName = "AgentKitHidden-" + rand.Text()

// agentLaunchWaitDelay bounds how long Wait keeps draining the stdio copiers
// after the child exited, mirroring exec.Cmd.WaitDelay: a leftover descendant
// that inherited a pipe end must not hold a finished request hostage.
const agentLaunchWaitDelay = 3 * time.Second

var (
	agentLaunchUser32       = windows.NewLazySystemDLL("user32.dll")
	procAgentCreateDesktopW = agentLaunchUser32.NewProc("CreateDesktopW")

	hiddenAgentDesktopOnce sync.Once
	hiddenAgentDesktopHnd  windows.Handle
	hiddenAgentDesktopErr  error
)

// hiddenAgentDesktop creates the private desktop once per process and keeps
// it open for the process lifetime. CreateDesktop opens an existing desktop of
// the same name, so several host processes in one session share it.
func hiddenAgentDesktop() (windows.Handle, error) {
	hiddenAgentDesktopOnce.Do(func() {
		name, err := windows.UTF16PtrFromString(hiddenAgentDesktopName)
		if err != nil {
			hiddenAgentDesktopErr = err
			return
		}
		handle, _, callErr := procAgentCreateDesktopW.Call(
			uintptr(unsafe.Pointer(name)), 0, 0, 0, uintptr(windows.GENERIC_ALL), 0,
		)
		if handle == 0 {
			hiddenAgentDesktopErr = fmt.Errorf("CreateDesktop %s: %w", hiddenAgentDesktopName, callErr)
			return
		}
		hiddenAgentDesktopHnd = windows.Handle(handle)
	})
	return hiddenAgentDesktopHnd, hiddenAgentDesktopErr
}

// NewCommandLaunch starts Antigravity on the hidden desktop and every other
// provider through os/exec. Without an interactive window station (a service
// session) the desktop cannot be created and agy falls back to os/exec too.
func NewCommandLaunch(ctx context.Context, cmd *exec.Cmd, kind Kind) CommandLaunch {
	if kind != KindAgyCLI || !hiddenDesktopLaunchSupports(cmd) {
		return &execLaunch{cmd: cmd}
	}
	if _, err := hiddenAgentDesktop(); err != nil {
		return &execLaunch{cmd: cmd}
	}
	return &hiddenDesktopLaunch{ctx: ctx, cmd: cmd, desktop: hiddenAgentDesktopName}
}

// hiddenDesktopLaunchSupports rejects SysProcAttr features the launcher does
// not reimplement. The provider never sets them; falling back keeps behavior
// identical instead of silently dropping a token or a parent process.
func hiddenDesktopLaunchSupports(cmd *exec.Cmd) bool {
	sys := cmd.SysProcAttr
	if sys == nil {
		return true
	}
	return sys.Token == 0 && sys.ParentProcess == 0 &&
		sys.ProcessAttributes == nil && sys.ThreadAttributes == nil && !sys.NoInheritHandles
}

// hiddenDesktopLaunch is exec.Cmd's Start/Wait rebuilt on CreateProcess with
// STARTUPINFO.lpDesktop set. Only the three standard handles are inherited,
// through PROC_THREAD_ATTRIBUTE_HANDLE_LIST exactly as os/exec does it.
type hiddenDesktopLaunch struct {
	ctx     context.Context
	cmd     *exec.Cmd
	desktop string

	mu      sync.Mutex
	started bool
	handle  windows.Handle // full-access handle from CreateProcess, used by Kill
	process *os.Process

	stdoutR *os.File // parent end handed out by StdoutPipe
	stdoutW *os.File // child end

	closeAfterStart []io.Closer
	closeAfterWait  []io.Closer
	copiers         []func() error
	copyErrs        chan error
	done            chan struct{}
}

func (l *hiddenDesktopLaunch) StdoutPipe() (io.ReadCloser, error) {
	if l.cmd.Stdout != nil {
		return nil, errors.New("agent launch: Stdout already set")
	}
	if l.started {
		return nil, errors.New("agent launch: StdoutPipe after process started")
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	l.stdoutR, l.stdoutW = pr, pw
	return pr, nil
}

func (l *hiddenDesktopLaunch) Process() *os.Process { return l.process }

func (l *hiddenDesktopLaunch) Kill() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.handle == 0 {
		if l.process != nil {
			return os.ErrProcessDone
		}
		return errors.New("agent launch: process not started")
	}
	if err := windows.TerminateProcess(l.handle, 1); err != nil {
		if state, waitErr := windows.WaitForSingleObject(l.handle, 0); waitErr == nil && state == windows.WAIT_OBJECT_0 {
			return os.ErrProcessDone
		}
		return err
	}
	return nil
}

func (l *hiddenDesktopLaunch) Start() error {
	cmd := l.cmd
	if l.ctx != nil && l.ctx.Err() != nil {
		return l.ctx.Err()
	}
	if cmd.Err != nil {
		return cmd.Err
	}
	if l.started {
		return errors.New("agent launch: already started")
	}
	l.started = true
	sys := cmd.SysProcAttr
	if sys == nil {
		sys = &syscall.SysProcAttr{}
	}

	fail := func(err error) error {
		closeAll(l.closeAfterStart)
		closeAll(l.closeAfterWait)
		return err
	}

	// os/exec resolves a relative program path against Dir, not the parent's
	// working directory; keep that rule.
	argv0 := cmd.Path
	if cmd.Dir != "" && !filepath.IsAbs(argv0) {
		argv0 = filepath.Join(cmd.Dir, argv0)
	}

	files, err := l.childFiles()
	if err != nil {
		return fail(err)
	}

	// Inheritable duplicates of the three standard handles, and nothing else:
	// the child must not inherit the host's own open files or pipes.
	current := windows.CurrentProcess()
	dups := make([]windows.Handle, 0, 3)
	defer func() {
		for _, h := range dups {
			_ = windows.CloseHandle(h)
		}
	}()
	for _, f := range files {
		var dup windows.Handle
		if err := windows.DuplicateHandle(current, windows.Handle(f.Fd()), current, &dup, 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return fail(fmt.Errorf("duplicate standard handle: %w", err))
		}
		dups = append(dups, dup)
	}
	inherited := append([]windows.Handle(nil), dups...)
	for _, h := range sys.AdditionalInheritedHandles {
		if h != 0 {
			inherited = append(inherited, windows.Handle(h))
		}
	}
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return fail(fmt.Errorf("process attribute list: %w", err))
	}
	defer attrs.Delete()
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&inherited[0]), uintptr(len(inherited))*unsafe.Sizeof(inherited[0])); err != nil {
		return fail(fmt.Errorf("inherited handle list: %w", err))
	}

	si := new(windows.StartupInfoEx)
	si.Cb = uint32(unsafe.Sizeof(*si))
	si.Flags = windows.STARTF_USESTDHANDLES
	if sys.HideWindow {
		si.Flags |= windows.STARTF_USESHOWWINDOW
		si.ShowWindow = windows.SW_HIDE
	}
	if si.Desktop, err = windows.UTF16PtrFromString(l.desktop); err != nil {
		return fail(err)
	}
	si.StdInput, si.StdOutput, si.StdErr = dups[0], dups[1], dups[2]
	si.ProcThreadAttributeList = attrs.List()

	argv0p, err := windows.UTF16PtrFromString(argv0)
	if err != nil {
		return fail(err)
	}
	cmdline := sys.CmdLine
	if cmdline == "" {
		cmdline = agentCommandLine(cmd.Args)
	}
	cmdlinep, err := windows.UTF16PtrFromString(cmdline)
	if err != nil {
		return fail(err)
	}
	var dirp *uint16
	if cmd.Dir != "" {
		if dirp, err = windows.UTF16PtrFromString(cmd.Dir); err != nil {
			return fail(err)
		}
	}
	env := cmd.Env
	if env == nil {
		env = os.Environ()
	}
	block, err := agentEnvBlock(env)
	if err != nil {
		return fail(err)
	}

	flags := sys.CreationFlags | windows.CREATE_UNICODE_ENVIRONMENT | windows.EXTENDED_STARTUPINFO_PRESENT
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(argv0p, cmdlinep, nil, nil, true, flags, &block[0], dirp, &si.StartupInfo, &pi); err != nil {
		return fail(fmt.Errorf("start %s on hidden desktop: %w", argv0, err))
	}
	_ = windows.CloseHandle(pi.Thread)
	process, err := os.FindProcess(int(pi.ProcessId))
	if err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Process)
		return fail(fmt.Errorf("open started process %d: %w", pi.ProcessId, err))
	}
	l.mu.Lock()
	l.handle = pi.Process
	l.process = process
	cmd.Process = process
	l.mu.Unlock()

	closeAll(l.closeAfterStart)
	l.closeAfterStart = nil
	l.done = make(chan struct{})
	l.copyErrs = make(chan error, len(l.copiers))
	for _, copier := range l.copiers {
		go func(run func() error) { l.copyErrs <- run() }(copier)
	}
	if l.ctx != nil {
		go func() {
			select {
			case <-l.ctx.Done():
				_ = l.Kill()
			case <-l.done:
			}
		}()
	}
	return nil
}

// childFiles prepares the child's standard handles the way os/exec does:
// *os.File values are passed through, nil becomes NUL, everything else is
// bridged through a pipe and a copying goroutine.
func (l *hiddenDesktopLaunch) childFiles() ([3]*os.File, error) {
	var files [3]*os.File
	stdin, err := l.readerFile(l.cmd.Stdin)
	if err != nil {
		return files, err
	}
	files[0] = stdin
	if l.stdoutW != nil {
		files[1] = l.stdoutW
		l.closeAfterStart = append(l.closeAfterStart, l.stdoutW)
		l.closeAfterWait = append(l.closeAfterWait, l.stdoutR)
	} else {
		out, err := l.writerFile(l.cmd.Stdout)
		if err != nil {
			return files, err
		}
		files[1] = out
	}
	// As with os/exec.CombinedOutput, a shared writer must have just one
	// copier. Concurrent writes would race and corrupt a bytes.Buffer.
	if l.cmd.Stdout != nil && reflect.TypeOf(l.cmd.Stdout).Comparable() && l.cmd.Stdout == l.cmd.Stderr {
		files[2] = files[1]
		return files, nil
	}
	stderr, err := l.writerFile(l.cmd.Stderr)
	if err != nil {
		return files, err
	}
	files[2] = stderr
	return files, nil
}

func (l *hiddenDesktopLaunch) readerFile(r io.Reader) (*os.File, error) {
	if r == nil {
		f, err := os.Open(os.DevNull)
		if err != nil {
			return nil, err
		}
		l.closeAfterStart = append(l.closeAfterStart, f)
		return f, nil
	}
	if f, ok := r.(*os.File); ok {
		return f, nil
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	l.closeAfterStart = append(l.closeAfterStart, pr)
	l.closeAfterWait = append(l.closeAfterWait, pw)
	l.copiers = append(l.copiers, func() error {
		_, err := io.Copy(pw, r)
		if skipAgentStdinCopyError(err) {
			err = nil
		}
		if closeErr := pw.Close(); err == nil {
			err = closeErr
		}
		return err
	})
	return pr, nil
}

func (l *hiddenDesktopLaunch) writerFile(w io.Writer) (*os.File, error) {
	if w == nil {
		f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			return nil, err
		}
		l.closeAfterStart = append(l.closeAfterStart, f)
		return f, nil
	}
	if f, ok := w.(*os.File); ok {
		return f, nil
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	l.closeAfterStart = append(l.closeAfterStart, pw)
	l.closeAfterWait = append(l.closeAfterWait, pr)
	l.copiers = append(l.copiers, func() error {
		_, err := io.Copy(w, pr)
		_ = pr.Close()
		return err
	})
	return pw, nil
}

// Wait mirrors exec.Cmd.Wait: it returns *exec.ExitError for a non-zero exit
// and otherwise the first stdio copy error, and it closes the parent's pipe
// ends once the child is gone.
func (l *hiddenDesktopLaunch) Wait() error {
	if l.process == nil {
		return errors.New("agent launch: not started")
	}
	state, waitErr := l.process.Wait()
	l.cmd.ProcessState = state

	var copyErr error
	remaining := len(l.copiers)
	waitDelay := l.cmd.WaitDelay
	if waitDelay <= 0 {
		waitDelay = agentLaunchWaitDelay
	}
	timer := time.NewTimer(waitDelay)
	defer timer.Stop()
	for expired := 0; remaining > 0 && expired < 2; {
		select {
		case err := <-l.copyErrs:
			remaining--
			if copyErr == nil && expired == 0 {
				copyErr = err
			}
		case <-timer.C:
			// Something in the tree still holds a pipe end; cut the copiers
			// loose rather than waiting on a process the guard will reap.
			expired++
			if copyErr == nil && l.cmd.WaitDelay > 0 {
				copyErr = exec.ErrWaitDelay
			}
			closeAll(l.closeAfterWait)
			timer.Reset(waitDelay)
		}
	}
	close(l.done)
	closeAll(l.closeAfterWait)
	l.closeAfterWait = nil

	l.mu.Lock()
	if l.handle != 0 {
		_ = windows.CloseHandle(l.handle)
		l.handle = 0
	}
	l.mu.Unlock()

	if waitErr != nil {
		return waitErr
	}
	if !state.Success() {
		return &exec.ExitError{ProcessState: state}
	}
	return copyErr
}

func closeAll(closers []io.Closer) {
	for _, c := range closers {
		_ = c.Close()
	}
}

// skipAgentStdinCopyError matches os/exec: a child that exits before draining
// stdin is not a launch failure.
func skipAgentStdinCopyError(err error) bool {
	var pathErr *fs.PathError
	return errors.As(err, &pathErr) && pathErr.Op == "write" &&
		(pathErr.Err == windows.ERROR_BROKEN_PIPE || pathErr.Err == windows.ERROR_NO_DATA)
}

// agentCommandLine joins argv the way os/exec does for CreateProcess.
func agentCommandLine(args []string) string {
	var b strings.Builder
	for i, arg := range args {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(syscall.EscapeArg(arg))
	}
	return b.String()
}

// agentEnvBlock builds the NUL-separated UTF-16 environment block. Like
// os/exec it guarantees SYSTEMROOT, which Windows DLL loading depends on.
func agentEnvBlock(env []string) ([]uint16, error) {
	hasSystemRoot := false
	for _, kv := range env {
		if strings.ContainsRune(kv, 0) {
			return nil, errors.New("environment variable contains NUL")
		}
		if len(kv) >= 11 && strings.EqualFold(kv[:11], "SYSTEMROOT=") {
			hasSystemRoot = true
		}
	}
	if !hasSystemRoot {
		if root := os.Getenv("SYSTEMROOT"); root != "" {
			env = append(env, "SYSTEMROOT="+root)
		}
	}
	if len(env) == 0 {
		return []uint16{0, 0}, nil
	}
	block := make([]uint16, 0, 4096)
	for _, kv := range env {
		block = append(block, utf16.Encode([]rune(kv))...)
		block = append(block, 0)
	}
	return append(block, 0), nil
}
