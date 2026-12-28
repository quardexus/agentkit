// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

//go:build !windows

package codexapp

import "os/exec"

func configureCommand(_ *exec.Cmd) {}
