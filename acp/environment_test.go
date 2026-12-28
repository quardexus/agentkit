// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package acp

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The child reports only boolean results for synthetic test variables.
func TestChildEnvironmentProbe(t *testing.T) {
	out := os.Getenv("ACP_PROBE_FILE")
	if out == "" {
		return
	}
	result := "ok"
	switch {
	case os.Getenv("ACP_EXPLICIT") != "expected":
		result = "explicit variable lost"
	case os.Getenv("PATH") == "":
		result = "PATH lost"
	case os.Getenv("ACP_UNRELATED_MARKER") != "":
		result = "inherited unrelated host variable"
	}
	if err := os.WriteFile(out, []byte(result), 0600); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func TestChildEnvironment(t *testing.T) {
	t.Setenv("ACP_UNRELATED_MARKER", "synthetic")
	for _, name := range []string{"agent", "terminal"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "check")
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			args := []string{"-test.run=^TestChildEnvironmentProbe$"}
			if name == "agent" {
				c, err := Start(ctx, Options{Command: exe, Args: args, Env: map[string]string{"ACP_PROBE_FILE": file, "ACP_EXPLICIT": "expected"}})
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				select {
				case <-c.readerDone:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			} else {
				state := newCallbackState(Policy{WorkspaceDir: dir})
				defer state.closeAll()
				result, err := state.createTerminal(ctx, TerminalCreateParams{Command: exe, Args: args, Env: []EnvVar{{Name: "ACP_PROBE_FILE", Value: file}, {Name: "ACP_EXPLICIT", Value: "first"}, {Name: "ACP_EXPLICIT", Value: "expected"}}})
				if err != nil {
					t.Fatal(err)
				}
				_, err = state.terminalWait(ctx, TerminalIDParams{TerminalID: result["terminalId"].(string)})
				if err != nil {
					t.Fatal(err)
				}
			}
			got, err := os.ReadFile(file)
			if err != nil || string(got) != "ok" {
				t.Fatalf("child environment: %s %v", got, err)
			}
		})
	}
}

func TestEnvironmentEntries(t *testing.T) {
	t.Setenv("ACP_SYNTHETIC", "private")
	out, err := childEnvironment(map[string]string{"ACP_SYNTHETIC": "grant", "ACP_KEEP": "ok"}, []EnvVar{{Name: "ACP_SYNTHETIC", Value: "first"}, {Name: "ACP_SYNTHETIC", Value: "last=one"}})
	if err != nil {
		t.Fatal(err)
	}
	count, keep := 0, false
	for _, v := range out {
		if strings.HasPrefix(v, "ACP_SYNTHETIC=") {
			count++
			if v != "ACP_SYNTHETIC=last=one" {
				t.Fatal("wrong value")
			}
		}
		if v == "ACP_KEEP=ok" {
			keep = true
		}
	}
	if count != 1 || !keep {
		t.Fatalf("entries %d grant %t", count, keep)
	}
	for _, pair := range []EnvVar{{Name: ""}, {Name: "A=B"}, {Name: "A\x00B"}, {Name: "A", Value: "\x00"}} {
		if _, err = childEnvironment(nil, []EnvVar{pair}); err == nil {
			t.Error("invalid terminal entry accepted")
		}
		if _, err = childEnvironment(map[string]string{pair.Name: pair.Value}, nil); err == nil {
			t.Error("invalid grant accepted")
		}
	}
	_, err = childEnvironment(map[string]string{"ACP_CASE": "one", "acp_case": "other"}, nil)
	if (err != nil) != (runtime.GOOS == "windows") {
		t.Error("wrong platform case handling")
	}
}
