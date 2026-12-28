// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
)

// CommandLaunch starts an already configured command, preserving its stdio,
// environment and directory. Use its Start/Wait pair instead of cmd.Start/Wait.
// On Windows, AGY and its updater descendants run on a private desktop, keeping
// background console windows off the user's screen. Hosts retain process-tree
// ownership through Process; other providers use os/exec unchanged.
type CommandLaunch interface {
	StdoutPipe() (io.ReadCloser, error)
	Start() error
	Wait() error
	Process() *os.Process
	Kill() error
}

type execLaunch struct{ cmd *exec.Cmd }

func (l *execLaunch) StdoutPipe() (io.ReadCloser, error) { return l.cmd.StdoutPipe() }
func (l *execLaunch) Start() error                       { return l.cmd.Start() }
func (l *execLaunch) Wait() error                        { return l.cmd.Wait() }
func (l *execLaunch) Process() *os.Process               { return l.cmd.Process }
func (l *execLaunch) Kill() error                        { return l.cmd.Process.Kill() }

func runCommand(ctx context.Context, cmd *exec.Cmd, kind Kind) error {
	launch := NewCommandLaunch(ctx, cmd, kind)
	if err := launch.Start(); err != nil {
		return err
	}
	return launch.Wait()
}

func commandCombinedOutput(ctx context.Context, cmd *exec.Cmd, kind Kind) ([]byte, error) {
	if cmd.Stdout != nil || cmd.Stderr != nil {
		return nil, errors.New("command output already set")
	}
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	err := runCommand(ctx, cmd, kind)
	return output.Bytes(), err
}
