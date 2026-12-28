// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDefaultCatalogHasEveryRequestedSurface(t *testing.T) {
	catalog := DefaultCatalog()
	for _, id := range []string{"agy", "antigravity", "codex", "codex-gui"} {
		definition, ok := catalog.ByID(id)
		if !ok {
			t.Fatalf("missing catalog definition %q", id)
		}
		if definition.ID == "" || definition.DisplayName == "" || definition.Surface == "" {
			t.Fatalf("incomplete definition %#v", definition)
		}
	}
	if cli, _ := catalog.ByID("agy"); cli.Surface != SurfaceCLI || !cli.Headless {
		t.Fatalf("AGY CLI must be a headless CLI: %#v", cli)
	}
	if gui, _ := catalog.ByID("antigravity"); gui.Surface != SurfaceGUI || gui.Headless {
		t.Fatalf("Antigravity must be a GUI surface: %#v", gui)
	}
}

// Every native-session CLI is a headless surface that can resume by id.
func TestDefaultCatalogNativeSessionCLIsResumeHeadlessly(t *testing.T) {
	catalog := DefaultCatalog()
	for _, id := range []string{"claude", "codex", "agy"} {
		definition, _ := catalog.ByID(id)
		if !SupportsNativeSessions(definition.Kind) || definition.Surface != SurfaceCLI || !definition.Headless || !definition.Capabilities.CanResume {
			t.Fatalf("%s must be a resumable headless CLI: %#v", id, definition)
		}
	}
	if agy, _ := catalog.ByID("agy"); agy.Capabilities.CanAttach {
		t.Fatalf("AGY cannot attach to a running session: %#v", agy.Capabilities)
	}
}

func TestCandidateGlobResolutionPrefersNewestPath(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"z", "a"} {
		path := filepath.Join(dir, name, "codex.exe")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("AGENTKIT_TEST_ROOT", dir)
	paths := (PathCandidate{BaseEnv: "AGENTKIT_TEST_ROOT", Pattern: filepath.Join("*", "codex.exe")}).ResolveAll()
	if len(paths) != 2 || filepath.Base(filepath.Dir(paths[0])) != "z" || filepath.Base(filepath.Dir(paths[1])) != "a" {
		t.Fatalf("unexpected glob resolution: %#v", paths)
	}
}

func TestCandidateResolutionStaysOnDeclaredPlatform(t *testing.T) {
	candidate := PathCandidate{OS: "definitely-not-" + runtime.GOOS, Absolute: "/tmp/agent"}
	if got := candidate.Resolve(); got != "" {
		t.Fatalf("foreign-platform candidate resolved to %q", got)
	}
}

func TestDetectMissingSurfaceKeepsStableIdentity(t *testing.T) {
	installation := Detect(context.Background(), Definition{
		ID: "missing-test-agent", Kind: Kind("missing"), DisplayName: "Missing", Surface: SurfaceCLI,
		Binaries: []string{"quardexus-agent-that-does-not-exist"}, Headless: true,
	})
	if installation.Detected || installation.ID != "missing-test-agent" || installation.Surface != SurfaceCLI {
		t.Fatalf("unexpected detection result: %#v", installation)
	}
}

func TestParseVersion(t *testing.T) {
	if got := ParseVersion("OpenAI Codex 1.23.4-beta.1\n"); got != "1.23.4-beta.1" {
		t.Fatalf("ParseVersion() = %q", got)
	}
}
