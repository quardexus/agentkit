// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

//go:build !windows

package acp

import (
	"os"
	"os/exec"
	"syscall"
)

func configureCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// processTree is the process group of a command.
type processTree struct{ group int }

func ownTree(process *os.Process) processTree { return processTree{group: process.Pid} }

// kill leaves a finished command alone: its number may belong to another one.
func (t *processTree) kill(reaped bool) {
	if t.group > 0 && !reaped {
		_ = syscall.Kill(-t.group, syscall.SIGKILL)
	}
}
