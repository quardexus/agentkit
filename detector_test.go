// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
)

func TestDefaultCatalogSeparatesCLIAndGUISurfaces(t *testing.T) {
	seen := map[Kind]Definition{}
	for _, descriptor := range DefaultCatalog().All() {
		if _, exists := seen[descriptor.Kind]; exists {
			t.Fatalf("duplicate kind %q", descriptor.Kind)
		}
		seen[descriptor.Kind] = descriptor
	}
	for _, kind := range []Kind{KindAgyCLI, KindAntigravity, KindCodex, KindCodexGUI} {
		if _, ok := seen[kind]; !ok {
			t.Fatalf("catalog is missing %q", kind)
		}
	}
	if seen[KindAgyCLI].Surface != SurfaceCLI || seen[KindAntigravity].Surface != SurfaceGUI {
		t.Fatal("Antigravity CLI and GUI were not kept as separate surfaces")
	}
	if seen[KindCodex].Protocol != ProtocolCodexExecJSONL || seen[KindCodexGUI].Protocol != ProtocolCodexAppServer {
		t.Fatal("Codex CLI and GUI do not use their intended protocols")
	}
}

func TestDetectorCachesFoundAgentsAndRechecksMissingOnly(t *testing.T) {
	lookups := map[string]int{}
	var lookupsMu sync.Mutex
	versionKinds := make(chan Kind, 1)
	detector := NewDetector(DetectorOptions{
		Catalog: []Definition{
			{Kind: KindCodex, DisplayName: "Codex CLI", Surface: SurfaceCLI, Binaries: []string{"codex"}, VersionArgs: []string{"--version"}},
			{Kind: KindAgyCLI, DisplayName: "AGY CLI", Surface: SurfaceCLI, Binaries: []string{"agy"}, VersionArgs: []string{"--version"}},
		},
		LookupPath: func(name string) (string, error) {
			lookupsMu.Lock()
			defer lookupsMu.Unlock()
			lookups[name]++
			if name == "codex" {
				return "/bin/codex", nil
			}
			return "", errors.New("missing")
		},
		Stat: func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
		ReadVersionForKind: func(_ context.Context, kind Kind, _ string, _ []string) (string, error) {
			versionKinds <- kind
			return "codex-cli 1.2.3", nil
		},
	})

	first := detector.Refresh(context.Background())
	if len(first) != 2 || lookups["codex"] != 1 || lookups["agy"] != 1 {
		t.Fatalf("first discovery = %#v, lookups = %#v", first, lookups)
	}
	select {
	case kind := <-versionKinds:
		if kind != KindCodex {
			t.Fatalf("version probe kind = %q, want %q", kind, KindCodex)
		}
	default:
		t.Fatal("version probe was not called")
	}
	second := detector.RefreshMissing(context.Background())
	if len(second) != 2 || lookups["codex"] != 1 || lookups["agy"] != 2 {
		t.Fatalf("incremental discovery did not reuse the found agent: %#v", lookups)
	}
	if snapshot := detector.Snapshot(); len(snapshot) != 2 {
		t.Fatalf("snapshot length = %d", len(snapshot))
	}
}

func TestDetectorKeepsLegacyReadVersionSeam(t *testing.T) {
	type versionCall struct {
		path string
		args []string
	}
	calls := make(chan versionCall, 1)
	detector := NewDetector(DetectorOptions{
		Catalog: []Definition{
			{Kind: KindCodex, DisplayName: "Codex CLI", Surface: SurfaceCLI, Binaries: []string{"codex"}, VersionArgs: []string{"--version"}},
		},
		LookupPath: func(string) (string, error) { return "/bin/codex", nil },
		Stat:       func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
		ReadVersion: func(_ context.Context, path string, args []string) (string, error) {
			calls <- versionCall{path: path, args: append([]string(nil), args...)}
			return "codex-cli 1.2.3", nil
		},
	})

	entries := detector.Refresh(context.Background())
	if len(entries) != 1 || entries[0].Version != "1.2.3" {
		t.Fatalf("legacy version discovery = %#v", entries)
	}
	select {
	case call := <-calls:
		if call.path != "/bin/codex" || len(call.args) != 1 || call.args[0] != "--version" {
			t.Fatalf("legacy version call = %#v", call)
		}
	default:
		t.Fatal("legacy version probe was not called")
	}
}
