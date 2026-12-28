// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package acpregistry

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/quardexus/agentkit"
)

func TestEmbeddedRegistryAndDeduplication(t *testing.T) {
	reg, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Agents) < 40 {
		t.Fatalf("expected >=40 ACP registry agents, got %d", len(reg.Agents))
	}

	defs := Definitions()
	seen := map[string]int{}
	for _, d := range defs {
		seen[d.ID]++
		if d.Surface != agentkit.SurfaceCLI {
			t.Fatalf("expected SurfaceCLI for %s, got %s", d.ID, d.Surface)
		}
	}
	for _, required := range []string{"claude", "agy", "codex", "cursor", "opencode", "goose", "junie"} {
		if seen[required] != 1 {
			t.Fatalf("expected %q exactly once, got %d", required, seen[required])
		}
	}
	for _, aliased := range []string{"claude-acp", "codex-acp", "antigravity-acp", "opencode-v2", "cursor-gui", "codex-gui", "antigravity", "gemini", "gemini-cli"} {
		if seen[aliased] != 0 {
			t.Fatalf("expected duplicate/retired %q excluded, got %d", aliased, seen[aliased])
		}
	}
}

func TestCustomACPConfigOverride(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "acp.json")
	content := `{"agent_servers":{"My Custom Agent":{"command":"my-custom-acp","args":["--stdio"],"env":{"FOO":"bar"}},"Gemini":{"command":"gemini","args":["--acp"]}}}`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTKIT_ACP_CONFIG", cfgPath)
	defs := Definitions()
	found := false
	for _, d := range defs {
		if d.ID == "gemini" || d.ID == "gemini-cli" {
			t.Fatalf("retired agent %q must not load from acp.json", d.ID)
		}
		if d.ID == "my-custom-agent" {
			found = true
			if d.Protocol != agentkit.ProtocolACP || len(d.Args) != 1 || d.Args[0] != "--stdio" || d.Env["FOO"] != "bar" {
				t.Fatalf("unexpected custom definition: %+v", d)
			}
		}
	}
	if !found {
		t.Fatal("expected custom agent from acp.json")
	}
}
