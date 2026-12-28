//go:build !windows

// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"context"
	"os/exec"
)

// NewCommandLaunch runs every provider through os/exec outside Windows; the
// hidden-desktop launcher exists only for Windows console windows.
func NewCommandLaunch(_ context.Context, cmd *exec.Cmd, _ Kind) CommandLaunch {
	return &execLaunch{cmd: cmd}
}
