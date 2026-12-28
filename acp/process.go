// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package acp

import (
	"context"
	"os/exec"
	"sync"
	"time"

	"github.com/quardexus/agentkit"
)

// killGrace limits how long a killed process may hold our pipes.
const killGrace = 3 * time.Second

// ownedLaunch is a command together with everything it starts: Kill ends the
// whole tree, not only the first process.
type ownedLaunch struct {
	agentkit.CommandLaunch
	mu     sync.Mutex
	tree   processTree
	reaped bool
}

func newOwnedLaunch(ctx context.Context, cmd *exec.Cmd, kind agentkit.Kind) *ownedLaunch {
	configureCommand(cmd)
	cmd.WaitDelay = killGrace
	return &ownedLaunch{CommandLaunch: agentkit.NewCommandLaunch(ctx, cmd, kind)}
}

func (l *ownedLaunch) Start() error {
	if err := l.CommandLaunch.Start(); err != nil {
		return err
	}
	l.mu.Lock()
	l.tree = ownTree(l.Process())
	l.mu.Unlock()
	return nil
}

func (l *ownedLaunch) Wait() error {
	err := l.CommandLaunch.Wait()
	l.mu.Lock()
	l.reaped = true
	l.mu.Unlock()
	return err
}

func (l *ownedLaunch) Kill() error {
	l.mu.Lock()
	l.tree.kill(l.reaped)
	reaped := l.reaped
	l.mu.Unlock()
	if reaped {
		return nil
	}
	return l.CommandLaunch.Kill()
}
