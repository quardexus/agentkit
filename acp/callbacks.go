// SPDX-License-Identifier: MIT
// Copyright (c) 2026 Quardexus

package acp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/quardexus/agentkit"
)

// Policy controls what an ACP agent is allowed to perform through client-side
// callbacks (fs/*, terminal/*, session/request_permission).
type Policy struct {
	WorkspaceDir        string
	ReadOnly            bool
	NoTools             bool
	ApprovalNever       bool
	OnPermissionRequest func(context.Context, RequestPermissionParams) (RequestPermissionOutcome, error)
}

func (p Policy) allowsWrite() bool {
	return !p.NoTools && !p.ReadOnly
}

func (p Policy) allowsExec() bool {
	return !p.NoTools && !p.ReadOnly
}

type managedTerminal struct {
	id         string
	cmd        *exec.Cmd
	launch     agentkit.CommandLaunch
	mu         sync.Mutex
	buf        bytes.Buffer
	limit      int
	truncated  bool
	done       chan struct{}
	exitCode   *int
	exitSignal string
}

func (t *managedTerminal) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf.Write(p)
	if t.limit > 0 && t.buf.Len() > t.limit {
		excess := t.buf.Len() - t.limit
		b := t.buf.Bytes()
		kept := append([]byte(nil), b[excess:]...)
		t.buf.Reset()
		t.buf.Write(kept)
		t.truncated = true
	}
	return len(p), nil
}

type callbackState struct {
	policy    Policy
	mu        sync.Mutex
	terminals map[string]*managedTerminal
	nextTerm  atomic.Int64
}

func newCallbackState(policy Policy) *callbackState {
	return &callbackState{
		policy:    policy,
		terminals: make(map[string]*managedTerminal),
	}
}

func (cs *callbackState) closeAll() {
	cs.mu.Lock()
	list := make([]*managedTerminal, 0, len(cs.terminals))
	for id, term := range cs.terminals {
		list = append(list, term)
		delete(cs.terminals, id)
	}
	cs.mu.Unlock()
	for _, term := range list {
		_ = term.launch.Kill()
		<-term.done
	}
}

func (cs *callbackState) resolveInWorkspace(target string) (string, error) {
	if cs.policy.WorkspaceDir == "" {
		return "", errors.New("workspace boundary is not configured")
	}
	rootAbs, err := filepath.Abs(cs.policy.WorkspaceDir)
	if err != nil {
		return "", err
	}
	rootReal, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return "", fmt.Errorf("resolve workspace root: %w", err)
	}
	var candidate string
	if filepath.IsAbs(target) {
		candidate = filepath.Clean(target)
	} else {
		candidate = filepath.Join(rootReal, target)
	}
	// Resolve deepest existing ancestor to defeat symlink escapes on new files.
	probe := candidate
	var suffix []string
	for {
		realPath, err := filepath.EvalSymlinks(probe)
		if err == nil {
			resolved := realPath
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			rel, relErr := filepath.Rel(rootReal, resolved)
			if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
				return "", errors.New("path escapes workspace boundary")
			}
			return resolved, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return "", errors.New("path escapes workspace boundary")
		}
		suffix = append(suffix, filepath.Base(probe))
		probe = parent
	}
}

func (cs *callbackState) handlePermission(ctx context.Context, params RequestPermissionParams) RequestPermissionOutcome {
	if ctx.Err() != nil {
		return RequestPermissionOutcome{Outcome: "cancelled"}
	}
	if cs.policy.NoTools {
		return pickPermission(params.Options, "reject_once", "reject_always")
	}
	if cs.policy.OnPermissionRequest != nil && !cs.policy.ApprovalNever {
		outcome, err := cs.policy.OnPermissionRequest(ctx, params)
		if err != nil {
			if ctx.Err() != nil {
				return RequestPermissionOutcome{Outcome: "cancelled"}
			}
			return pickPermission(params.Options, "reject_once", "reject_always")
		}
		return outcome
	}
	isMutating := isMutatingToolKind(params.ToolCall.Kind)
	if cs.policy.ReadOnly && isMutating {
		return pickPermission(params.Options, "reject_once", "reject_always")
	}
	if cs.policy.ApprovalNever && isMutating {
		return pickPermission(params.Options, "reject_once", "reject_always")
	}
	if outcome := pickPermission(params.Options, "allow_once", "allow_always"); outcome.Outcome == "selected" {
		return outcome
	}
	return RequestPermissionOutcome{Outcome: "cancelled"}
}

func isMutatingToolKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "read", "search", "fetch", "think":
		return false
	default:
		// Fail closed: edit, delete, move, execute, other, unknown are mutating.
		return true
	}
}

func pickPermission(options []PermissionOption, preferredKinds ...string) RequestPermissionOutcome {
	for _, kind := range preferredKinds {
		for _, opt := range options {
			if opt.Kind == kind {
				return RequestPermissionOutcome{Outcome: "selected", OptionID: opt.OptionID}
			}
		}
	}
	return RequestPermissionOutcome{Outcome: "cancelled"}
}

func (cs *callbackState) readTextFile(params ReadTextFileParams) (map[string]any, error) {
	if cs.policy.NoTools {
		return nil, errors.New("file access denied by no-tools policy")
	}
	resolved, err := cs.resolveInWorkspace(params.Path)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(resolved)
	if err != nil {
		return nil, err
	}
	content := string(raw)
	if params.Line != nil || params.Limit != nil {
		lines := strings.Split(content, "\n")
		start := 0
		if params.Line != nil && *params.Line > 1 {
			start = *params.Line - 1
		}
		if start > len(lines) {
			start = len(lines)
		}
		end := len(lines)
		if params.Limit != nil && *params.Limit >= 0 && start+*params.Limit < end {
			end = start + *params.Limit
		}
		content = strings.Join(lines[start:end], "\n")
	}
	return map[string]any{"content": content}, nil
}

func (cs *callbackState) writeTextFile(params WriteTextFileParams) (map[string]any, error) {
	if !cs.policy.allowsWrite() {
		return nil, errors.New("file writes denied by host permissions")
	}
	resolved, err := cs.resolveInWorkspace(params.Path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(resolved, []byte(params.Content), 0o644); err != nil {
		return nil, err
	}
	return map[string]any{}, nil
}

func (cs *callbackState) createTerminal(ctx context.Context, params TerminalCreateParams) (map[string]any, error) {
	if !cs.policy.allowsExec() {
		return nil, errors.New("terminal execution denied by host permissions")
	}
	if strings.TrimSpace(params.Command) == "" {
		return nil, errors.New("terminal command is required")
	}
	cwd := cs.policy.WorkspaceDir
	if params.Cwd != "" {
		resolved, err := cs.resolveInWorkspace(params.Cwd)
		if err != nil {
			return nil, err
		}
		cwd = resolved
	}
	limit := 1 << 20
	if params.OutputByteLimit != nil && *params.OutputByteLimit > 0 {
		limit = *params.OutputByteLimit
	}
	cmd := exec.CommandContext(ctx, params.Command, params.Args...)
	cmd.Dir = cwd
	env := slices.Clone(os.Environ())
	for _, ev := range params.Env {
		env = append(env, ev.Name+"="+ev.Value)
	}
	cmd.Env = env
	term := &managedTerminal{
		id:    fmt.Sprintf("term-%d", cs.nextTerm.Add(1)),
		cmd:   cmd,
		limit: limit,
		done:  make(chan struct{}),
	}
	cmd.Stdout = term
	cmd.Stderr = term
	cmd.Stdin = nil
	launch := agentkit.NewCommandLaunch(ctx, cmd, agentkit.Kind(""))
	term.launch = launch
	if err := launch.Start(); err != nil {
		return nil, err
	}
	cs.mu.Lock()
	cs.terminals[term.id] = term
	cs.mu.Unlock()
	go func() {
		defer close(term.done)
		err := launch.Wait()
		term.mu.Lock()
		defer term.mu.Unlock()
		if err == nil {
			code := 0
			term.exitCode = &code
			return
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code := exitErr.ExitCode()
			term.exitCode = &code
			return
		}
		code := -1
		term.exitCode = &code
	}()
	return map[string]any{"terminalId": term.id}, nil
}

func (cs *callbackState) getTerminal(id string) (*managedTerminal, error) {
	cs.mu.Lock()
	term, ok := cs.terminals[id]
	cs.mu.Unlock()
	if !ok {
		return nil, errors.New("unknown terminal id")
	}
	return term, nil
}

func (cs *callbackState) terminalOutput(params TerminalIDParams) (map[string]any, error) {
	term, err := cs.getTerminal(params.TerminalID)
	if err != nil {
		return nil, err
	}
	term.mu.Lock()
	defer term.mu.Unlock()
	res := map[string]any{
		"output":    term.buf.String(),
		"truncated": term.truncated,
	}
	if term.exitCode != nil {
		res["exitStatus"] = map[string]any{"exitCode": *term.exitCode}
	}
	return res, nil
}

func (cs *callbackState) terminalWait(ctx context.Context, params TerminalIDParams) (map[string]any, error) {
	term, err := cs.getTerminal(params.TerminalID)
	if err != nil {
		return nil, err
	}
	select {
	case <-term.done:
		term.mu.Lock()
		code := -1
		if term.exitCode != nil {
			code = *term.exitCode
		}
		term.mu.Unlock()
		return map[string]any{"exitCode": code}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (cs *callbackState) terminalKill(params TerminalIDParams) (map[string]any, error) {
	term, err := cs.getTerminal(params.TerminalID)
	if err != nil {
		return nil, err
	}
	_ = term.launch.Kill()
	return map[string]any{}, nil
}

func (cs *callbackState) terminalRelease(params TerminalIDParams) (map[string]any, error) {
	cs.mu.Lock()
	term, ok := cs.terminals[params.TerminalID]
	delete(cs.terminals, params.TerminalID)
	cs.mu.Unlock()
	if !ok {
		return nil, errors.New("unknown terminal id")
	}
	_ = term.launch.Kill()
	<-term.done
	return map[string]any{}, nil
}

var _ io.Writer = (*managedTerminal)(nil)
