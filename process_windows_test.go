// SPDX-License-Identifier: MIT
// Copyright (c) 2026 Quardexus

//go:build windows

package agentkit

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestConfigureVersionCommandGivesAgyHiddenInheritedConsole(t *testing.T) {
	command := exec.Command("agy.exe", "--version")
	configureVersionCommand(command, KindAgyCLI)

	if command.SysProcAttr == nil {
		t.Fatal("SysProcAttr was not configured")
	}
	if !command.SysProcAttr.HideWindow {
		t.Fatal("HideWindow is false")
	}
	if command.SysProcAttr.CreationFlags&windows.CREATE_NEW_CONSOLE == 0 {
		t.Fatalf("CreationFlags = %#x, want CREATE_NEW_CONSOLE", command.SysProcAttr.CreationFlags)
	}
	if command.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW != 0 {
		t.Fatalf("CreationFlags = %#x, do not want CREATE_NO_WINDOW", command.SysProcAttr.CreationFlags)
	}
}

func TestConfigureVersionCommandKeepsOtherProbesWindowless(t *testing.T) {
	for _, kind := range []Kind{KindClaude, KindCodex, KindAntigravity, KindGemini} {
		t.Run(string(kind), func(t *testing.T) {
			command := exec.Command("agent.exe", "--version")
			configureVersionCommand(command, kind)

			if command.SysProcAttr == nil {
				t.Fatal("SysProcAttr was not configured")
			}
			if !command.SysProcAttr.HideWindow {
				t.Fatal("HideWindow is false")
			}
			if command.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
				t.Fatalf("CreationFlags = %#x, want CREATE_NO_WINDOW", command.SysProcAttr.CreationFlags)
			}
			if command.SysProcAttr.CreationFlags&windows.CREATE_NEW_CONSOLE != 0 {
				t.Fatalf("CreationFlags = %#x, do not want CREATE_NEW_CONSOLE", command.SysProcAttr.CreationFlags)
			}
		})
	}
}

func TestRunVersionKeepsAgyStdoutPipe(t *testing.T) {
	if os.Getenv("AGENTKIT_AGY_VERSION_HELPER") == "1" {
		fmt.Print("agy 1.2.3")
		return
	}
	t.Setenv("AGENTKIT_AGY_VERSION_HELPER", "1")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	version, err := runVersion(ctx, KindAgyCLI, os.Args[0], []string{"-test.run=^TestRunVersionKeepsAgyStdoutPipe$"})
	if err != nil {
		t.Fatalf("AGY-configured version probe failed: %v", err)
	}
	if !strings.Contains(version, "agy 1.2.3") {
		t.Fatalf("version output = %q, want it to contain %q", version, "agy 1.2.3")
	}
}
