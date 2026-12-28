// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

//go:build !windows

package agentkit

import "os/exec"

func configureCommand(_ *exec.Cmd) {}

func configureVersionCommand(command *exec.Cmd, _ Kind) {
	configureCommand(command)
}
