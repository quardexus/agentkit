// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

//go:build windows

package agentkit

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func configureCommand(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
}

// configureVersionCommand gives AGY a hidden console that its short-lived
// helper processes can inherit. CREATE_NO_WINDOW would leave those helpers
// without a console and Windows could briefly create a visible one for them.
// NewCommandLaunch also isolates detached updater descendants on a private
// desktop. Other version probes retain the generic no-console policy.
func configureVersionCommand(command *exec.Cmd, kind Kind) {
	configureCommand(command)
	if kind != KindAgyCLI {
		return
	}
	command.SysProcAttr.CreationFlags &^= windows.CREATE_NO_WINDOW
	command.SysProcAttr.CreationFlags |= windows.CREATE_NEW_CONSOLE
}
