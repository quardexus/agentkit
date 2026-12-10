// SPDX-License-Identifier: MIT
// Copyright (c) 2026 Quardexus

//go:build !windows

package codexapp

import "os/exec"

func configureCommand(_ *exec.Cmd) {}
