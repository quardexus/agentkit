// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// TestSlowVersionHelperProcess answers like a CLI that needs longer than the
// former two-second probe to print its version.
func TestSlowVersionHelperProcess(t *testing.T) {
	if os.Args[len(os.Args)-1] != "-test.run=^TestSlowVersionHelperProcess$" {
		return
	}
	if os.Getenv("AGENTKIT_PRIVATE_SENTINEL") != "" {
		os.Exit(1)
	}
	time.Sleep(2300 * time.Millisecond)
	fmt.Print("slow 9.8.7")
	os.Exit(0)
}

func TestDetectWaitsForASlowVersion(t *testing.T) {
	t.Setenv("AGENTKIT_PRIVATE_SENTINEL", "not-for-probes")
	args := []string{"-test.run=^TestSlowVersionHelperProcess$"}
	installation := Detect(context.Background(), Definition{Kind: Kind("slow-cli"), Binaries: []string{os.Args[0]}, VersionArgs: args})
	if !installation.Detected || installation.Version != "9.8.7" {
		t.Fatalf("Detect dropped a slow version: %+v", installation)
	}
	path, version, err := DetectOnPath(context.Background(), os.Args[0], args[0], 0)
	if err != nil || path == "" || version != "9.8.7" {
		t.Fatalf("DetectOnPath dropped a slow version: %q %q %v", path, version, err)
	}
}
