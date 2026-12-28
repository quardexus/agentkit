//go:build windows

// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	agentLaunchHelperRole   = "AGENTKIT_COMMAND_LAUNCH_HELPER"
	agentLaunchHelperReport = "AGENTKIT_COMMAND_LAUNCH_REPORT"
	agentLaunchHelperProbe  = "AGENTKIT_COMMAND_LAUNCH_PROBE"
)

var (
	agentLaunchTestUser32             = windows.NewLazySystemDLL("user32.dll")
	procTestGetThreadDesktop          = agentLaunchTestUser32.NewProc("GetThreadDesktop")
	procTestGetUserObjectInformationW = agentLaunchTestUser32.NewProc("GetUserObjectInformationW")
)

// currentThreadDesktopName reports the desktop the calling process was started
// on ("Default" for an ordinary interactive process).
func currentThreadDesktopName() (string, error) {
	desktop, _, err := procTestGetThreadDesktop.Call(uintptr(windows.GetCurrentThreadId()))
	if desktop == 0 {
		return "", fmt.Errorf("GetThreadDesktop: %w", err)
	}
	const uoiName = 2
	var name [256]uint16
	var needed uint32
	ok, _, err := procTestGetUserObjectInformationW.Call(desktop, uoiName,
		uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)*2), uintptr(unsafe.Pointer(&needed)))
	if ok == 0 {
		return "", fmt.Errorf("GetUserObjectInformation: %w", err)
	}
	return windows.UTF16ToString(name[:]), nil
}

// TestAgentLaunchHelperProcess is the body of every helper process spawned by
// the launcher tests. Under a normal `go test` it does nothing.
func TestAgentLaunchHelperProcess(t *testing.T) {
	// The probe inherits no host-only variables. Carry the test destination
	// in the subtest selector so DetectOnPath still takes a single argument.
	if _, spec, ok := strings.Cut(os.Args[len(os.Args)-1], "-test.run=^TestAgentLaunchHelperProcess$/"); ok {
		mode, encoded, _ := strings.Cut(spec, "/")
		report, err := hex.DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv(agentLaunchHelperRole, "chain-agy")
		t.Setenv(agentLaunchHelperReport, string(report))
		t.Setenv(agentLaunchHelperProbe, mode)
	}
	switch os.Getenv(agentLaunchHelperRole) {
	case "":
		return
	case "chain-agy":
		// Antigravity's process shape: a background helper detached from any
		// console, which then starts an ordinary console child.
		updater := exec.Command(os.Args[0], "-test.run=^TestAgentLaunchHelperProcess$")
		updater.Env = append(os.Environ(), agentLaunchHelperRole+"=chain-updater")
		updater.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008 /* DETACHED_PROCESS */}
		if err := updater.Start(); err != nil {
			fmt.Fprintln(os.Stderr, "start updater:", err)
			os.Exit(2)
		}
		_ = updater.Wait()
		switch os.Getenv(agentLaunchHelperProbe) {
		case "version":
			fmt.Print("agy 1.2.3")
		case "models":
			fmt.Print("model-a\tModel A\n")
		default:
			fmt.Print("OK")
		}
		os.Exit(0)
	case "chain-updater":
		leaf := exec.Command(os.Args[0], "-test.run=^TestAgentLaunchHelperProcess$")
		leaf.Env = append(os.Environ(), agentLaunchHelperRole+"=chain-leaf")
		_ = leaf.Run()
		os.Exit(0)
	case "chain-leaf":
		name, err := currentThreadDesktopName()
		if err != nil {
			name = "error: " + err.Error()
		}
		_ = os.WriteFile(os.Getenv(agentLaunchHelperReport), []byte(name), 0o600)
		os.Exit(0)
	case "echo":
		in, _ := io.ReadAll(os.Stdin)
		wd, _ := os.Getwd()
		fmt.Printf("stdin=%s;env=%s;cwd=%s", in, os.Getenv(agentLaunchHelperProbe), filepath.Base(wd))
		fmt.Fprint(os.Stderr, "stderr-line")
		os.Exit(3)
	case "sleep":
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
}

func helperAgyCommand(ctx context.Context, role string, env ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgentLaunchHelperProcess$")
	cmd.Env = append(append(os.Environ(), agentLaunchHelperRole+"="+role), env...)
	configureVersionCommand(cmd, KindAgyCLI)
	return cmd
}

func requireHiddenDesktopLaunch(t *testing.T, launch CommandLaunch) *hiddenDesktopLaunch {
	t.Helper()
	hidden, ok := launch.(*hiddenDesktopLaunch)
	if !ok {
		_, err := hiddenAgentDesktop()
		t.Skipf("hidden desktop unavailable in this session: %v", err)
	}
	return hidden
}

// The flash came from a console grandchild of a console-less, detached helper.
// Nothing passed to the first process reaches it — only the desktop does.
func TestHiddenDesktopLaunchKeepsConsoleGrandchildrenOffTheUserDesktop(t *testing.T) {
	report := filepath.Join(t.TempDir(), "leaf-desktop.txt")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := helperAgyCommand(ctx, "chain-agy", agentLaunchHelperReport+"="+report)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	launch := NewCommandLaunch(ctx, cmd, "agy")
	requireHiddenDesktopLaunch(t, launch)
	stdout, err := launch.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := launch.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	out, _ := io.ReadAll(stdout)
	if err := launch.Wait(); err != nil {
		t.Fatalf("Wait: %v (stderr %q)", err, stderr.String())
	}
	if string(out) != "OK" {
		t.Fatalf("stdout = %q, want OK (stderr %q)", out, stderr.String())
	}

	leafDesktop, err := os.ReadFile(report)
	if err != nil {
		t.Fatalf("grandchild left no report: %v", err)
	}
	if string(leafDesktop) != hiddenAgentDesktopName {
		t.Fatalf("console grandchild ran on desktop %q, want %q", leafDesktop, hiddenAgentDesktopName)
	}
	own, err := currentThreadDesktopName()
	if err != nil {
		t.Fatal(err)
	}
	if own == hiddenAgentDesktopName {
		t.Fatalf("test process itself runs on %q; the assertion above proves nothing", own)
	}
}

// Every reply from the CLI arrives through these pipes, and the prompt goes
// down stdin; rebuilding Start on CreateProcess must not cost any of it.
func TestHiddenDesktopLaunchPreservesStdioEnvDirAndExitStatus(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dir := t.TempDir()
	cmd := helperAgyCommand(ctx, "echo", agentLaunchHelperProbe+"=probe-value")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader("hello-stdin")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	launch := NewCommandLaunch(ctx, cmd, "agy")
	requireHiddenDesktopLaunch(t, launch)
	stdout, err := launch.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := launch.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if launch.Process() == nil || launch.Process().Pid <= 0 {
		t.Fatal("Process() is not available after Start")
	}
	out, _ := io.ReadAll(stdout)
	err = launch.Wait()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 3 {
		t.Fatalf("Wait = %v, want *exec.ExitError with code 3", err)
	}
	want := "stdin=hello-stdin;env=probe-value;cwd=" + filepath.Base(dir)
	if string(out) != want {
		t.Fatalf("stdout = %q, want %q", out, want)
	}
	if stderr.String() != "stderr-line" {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestHiddenDesktopLaunchStopsWhenContextIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := helperAgyCommand(ctx, "sleep")
	launch := NewCommandLaunch(ctx, cmd, "agy")
	requireHiddenDesktopLaunch(t, launch)
	stdout, err := launch.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := launch.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	go func() { _, _ = io.Copy(io.Discard, stdout) }()

	cancel()
	done := make(chan error, 1)
	go func() { done <- launch.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Wait returned nil after the child was killed")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Wait did not return after the context was cancelled")
	}
	if err := launch.Kill(); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("Kill after Wait = %v, want os.ErrProcessDone", err)
	}
}

func TestNewAgentLaunchKeepsOtherProvidersOnExec(t *testing.T) {
	for _, kind := range []Kind{KindClaude, KindCodex, KindCursor} {
		cmd := exec.Command("cmd.exe", "/c", "echo ok")
		if _, ok := NewCommandLaunch(context.Background(), cmd, kind).(*execLaunch); !ok {
			t.Fatalf("%s: expected the os/exec launcher", kind)
		}
	}
	cmd := exec.Command("agy.exe", "--version")
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(1)}
	if _, ok := NewCommandLaunch(context.Background(), cmd, "agy").(*execLaunch); !ok {
		t.Fatal("unsupported SysProcAttr must fall back to os/exec")
	}
}

func TestAgentEnvBlockGuaranteesSystemRoot(t *testing.T) {
	block, err := agentEnvBlock([]string{"A=1"})
	if err != nil {
		t.Fatal(err)
	}
	text := string(utf16Decode(block))
	if !strings.Contains(strings.ToUpper(text), "SYSTEMROOT=") {
		t.Fatalf("env block lacks SYSTEMROOT: %q", text)
	}
	if !strings.HasSuffix(text, "\x00\x00") {
		t.Fatalf("env block is not double-NUL terminated: %q", text)
	}
	if _, err := agentEnvBlock([]string{"A=1\x002"}); err == nil {
		t.Fatal("embedded NUL must be rejected")
	}
}

func TestAgyDiscoveryKeepsUpdaterGrandchildrenOffTheUserDesktop(t *testing.T) {
	requireHiddenDesktopLaunch(t, NewCommandLaunch(context.Background(), exec.Command("agy.exe"), KindAgyCLI))
	for _, entry := range []string{"detect", "detector", "path", "models"} {
		t.Run(entry, func(t *testing.T) {
			report := filepath.Join(t.TempDir(), "desktop.txt")
			mode := "version"
			if entry == "models" {
				mode = "models"
			}
			// The desktop is the assertion, not the speed: a loaded CI runner
			// can take more than five seconds to start a helper, so every probe
			// here gets a generous budget.
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			args := []string{"-test.run=^TestAgentLaunchHelperProcess$/" + mode + "/" + hex.EncodeToString([]byte(report))}
			switch entry {
			case "detect":
				installation := Detect(ctx, Definition{Kind: KindAgyCLI, Binaries: []string{os.Args[0]}, VersionArgs: args})
				if installation.Version != "1.2.3" {
					t.Fatalf("version: %+v", installation)
				}
			case "detector":
				version, err := runVersion(ctx, KindAgyCLI, os.Args[0], args)
				if err != nil || version != "agy 1.2.3" {
					t.Fatalf("version: %q %v", version, err)
				}
			case "path":
				// Antivirus scans this fresh copy before its first start, which
				// took longer than the former five-second probe budget.
				binary := filepath.Join(t.TempDir(), "agy.exe")
				data, err := os.ReadFile(os.Args[0])
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(binary, data, 0700); err != nil {
					t.Fatal(err)
				}
				_, version, err := DetectOnPath(ctx, binary, args[0], 45*time.Second)
				if err != nil || version != "1.2.3" {
					t.Fatalf("version: %q %v", version, err)
				}
			case "models":
				lister := modelLister{command: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
					return exec.CommandContext(ctx, os.Args[0], args...)
				}}
				catalog, err := lister.list(ctx, testModelInstallation(KindAgyCLI))
				if err != nil || len(catalog.Models) != 1 || catalog.Models[0].ID != "model-a" {
					t.Fatalf("models: %+v %v", catalog, err)
				}
			}
			name, err := os.ReadFile(report)
			if err != nil || string(name) != hiddenAgentDesktopName {
				t.Fatalf("grandchild desktop: %q %v", name, err)
			}
		})
	}
}

func TestHiddenDesktopCombinedOutputSerializesSharedWriter(t *testing.T) {
	ctx := context.Background()
	cmd := helperAgyCommand(ctx, "echo")
	requireHiddenDesktopLaunch(t, NewCommandLaunch(ctx, cmd, KindAgyCLI))
	output, err := commandCombinedOutput(ctx, cmd, KindAgyCLI)
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 3 {
		t.Fatalf("exit: %v", err)
	}
	for _, want := range []string{"stdin=;env=;cwd=", "stderr-line"} {
		if strings.Count(string(output), want) != 1 {
			t.Fatalf("combined output lost data: %q", output)
		}
	}
}

func TestHiddenDesktopDoesNotStartWithCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	launch := NewCommandLaunch(ctx, helperAgyCommand(ctx, "sleep"), KindAgyCLI)
	if err := launch.Start(); !errors.Is(err, context.Canceled) || launch.Process() != nil {
		t.Fatalf("cancelled launch: %v", err)
	}
}

func utf16Decode(block []uint16) []rune {
	out := make([]rune, 0, len(block))
	for _, unit := range block {
		out = append(out, rune(unit))
	}
	return out
}
