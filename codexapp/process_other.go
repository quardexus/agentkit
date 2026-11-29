//go:build !windows

package codexapp

import "os/exec"

func configureCommand(_ *exec.Cmd) {}
