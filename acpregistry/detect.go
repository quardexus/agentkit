// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package acpregistry

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/quardexus/agentkit"
)

// nativeAliases maps ACP Registry IDs that duplicate built-in native CLI IDs.
var nativeAliases = map[string]string{
	"claude-acp":      "claude",
	"codex-acp":       "codex",
	"antigravity-acp": "agy",
	"cursor":          "cursor",
	"opencode-v2":     "opencode",
}

var retiredACPAgents = map[string]bool{
	"gemini":     true,
	"gemini-cli": true,
}

// IsRetiredAgent reports whether an ACP agent ID has been discontinued
// upstream (e.g. Gemini CLI migrated to Antigravity) and must never be
// exposed from embedded or custom ACP registries.
func IsRetiredAgent(id string) bool {
	return retiredACPAgents[strings.ToLower(strings.TrimSpace(id))]
}

// knownPackageBinaries maps npx/uvx registry IDs to locally installed CLI names
// so detection stays instantaneous and never invokes npx or network installers.
var knownPackageBinaries = map[string][]string{
	"auggie":             {"auggie"},
	"bob":                {"bob"},
	"claude-acp":         {"claude-agent-acp"},
	"cline":              {"cline"},
	"codebuddy-code":     {"codebuddy"},
	"codex-acp":          {"codex-acp"},
	"deepagents":         {"deepagents-acp"},
	"dimcode":            {"dimcode"},
	"dirac":              {"dirac-cli", "dirac"},
	"factory-droid":      {"droid"},
	"fast-agent":         {"fast-agent-acp", "fast-agent"},
	"github-copilot-cli": {"copilot"},
	"glm-acp-agent":      {"glm-acp-agent"},
	"grok-build":         {"grok"},
	"kilo":               {"kilo", "kilocode"},
	"kimi-code":          {"kimi-code", "kimi"},
	"minimax-code":       {"minimax-code-acp", "minimax"},
	"minion-code":        {"minion-code"},
	"nova":               {"nova"},
	"pi-acp":             {"pi-acp", "pi"},
	"qoder":              {"qodercli", "qoder"},
	"qwen-code":          {"qwen"},
	"sigit":              {"sigit"},
}

// BinCacheDir returns the optional local cache directory for downloaded ACP
// binaries (AGENTKIT_ACP_BIN_DIR or OS cache directory).
func BinCacheDir() string {
	if custom := strings.TrimSpace(os.Getenv("AGENTKIT_ACP_BIN_DIR")); custom != "" {
		return custom
	}
	if runtime.GOOS == "windows" {
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			return filepath.Join(local, "agentkit", "acp-bin")
		}
	}
	if cache, err := os.UserCacheDir(); err == nil && cache != "" {
		return filepath.Join(cache, "agentkit", "acp-bin")
	}
	return ""
}

// Definitions builds the unified, deduplicated CLI + ACP catalog combining:
//  1. The 4 canonical native CLIs (claude, agy, codex, cursor),
//  2. All embedded ACP Registry agents (mapped to fast non-network lookups),
//  3. Custom servers from ~/.jetbrains/acp.json (or AGENTKIT_ACP_CONFIG).
//
// Legacy CDP GUI scraping surfaces are intentionally excluded.
func Definitions() []agentkit.Definition {
	base := agentkit.DefaultCatalog()
	order := []string{"claude", "agy", "codex", "cursor"}
	seen := map[string]bool{}
	defs := make([]agentkit.Definition, 0, 50)
	for _, id := range order {
		if d, ok := base.ByID(id); ok {
			defs = append(defs, d)
			seen[id] = true
		}
	}

	reg, err := Embedded()
	if err == nil {
		agents := append([]Agent(nil), reg.Agents...)
		sort.Slice(agents, func(i, j int) bool { return agents[i].ID < agents[j].ID })
		for _, a := range agents {
			if IsRetiredAgent(a.ID) {
				continue
			}
			if _, aliased := nativeAliases[a.ID]; aliased {
				continue
			}
			if seen[a.ID] {
				continue
			}
			defs = append(defs, DefinitionFromAgent(a))
			seen[a.ID] = true
		}
	}

	if customs, err := LoadCustomServers(DefaultConfigPath()); err == nil {
		for _, s := range customs {
			if IsRetiredAgent(s.ID) || seen[s.ID] {
				continue
			}
			defs = append(defs, agentkit.Definition{
				ID:          s.ID,
				Kind:        agentkit.Kind(s.ID),
				DisplayName: s.ID + " (ACP)",
				Surface:     agentkit.SurfaceCLI,
				Protocol:    agentkit.ProtocolACP,
				Binaries:    []string{s.Command},
				Args:        s.Args,
				Env:         s.Env,
				Headless:    true,
				Capabilities: agentkit.Capabilities{
					CanSpawn:     true,
					CanInterrupt: true,
					CanResume:    true,
					CanSetEffort: true,
				},
				Note: "Configured via acp.json",
			})
			seen[s.ID] = true
		}
	}
	return defs
}

// DefinitionFromAgent converts one ACP Registry agent into an agentkit.Definition.
func DefinitionFromAgent(a Agent) agentkit.Definition {
	bins := []string{}
	args := []string{}
	env := map[string]string{}
	fallbacks := []agentkit.PathCandidate{}
	cacheDir := BinCacheDir()

	if target, ok := a.Distribution.Binary[CurrentPlatformKey()]; ok {
		base := BinaryBasename(target.Cmd)
		if base != "" {
			bins = append(bins, base)
			if trimmed := strings.TrimSuffix(base, ".exe"); trimmed != base {
				bins = append(bins, trimmed)
			}
			if cacheDir != "" {
				fallbacks = append(fallbacks, agentkit.PathCandidate{
					Absolute: filepath.Join(cacheDir, a.ID, base),
				})
			}
		}
		args = append(args, target.Args...)
		for k, v := range target.Env {
			env[k] = v
		}
	}
	if len(bins) == 0 {
		if mapped, ok := knownPackageBinaries[a.ID]; ok {
			bins = append(bins, mapped...)
		} else {
			bins = append(bins, a.ID)
		}
	}
	if a.Distribution.Npx != nil {
		if len(args) == 0 {
			args = append(args, a.Distribution.Npx.Args...)
		}
		for k, v := range a.Distribution.Npx.Env {
			env[k] = v
		}
		for _, bin := range bins {
			if runtime.GOOS == "windows" {
				fallbacks = append(fallbacks, agentkit.PathCandidate{OS: "windows", BaseEnv: "APPDATA", Elements: []string{"npm", bin + ".cmd"}})
			}
			fallbacks = append(fallbacks, agentkit.PathCandidate{BaseEnv: "HOME", Elements: []string{".local", "bin", bin}})
		}
	} else if a.Distribution.Uvx != nil {
		if len(args) == 0 {
			args = append(args, a.Distribution.Uvx.Args...)
		}
		for k, v := range a.Distribution.Uvx.Env {
			env[k] = v
		}
		for _, bin := range bins {
			fallbacks = append(fallbacks, agentkit.PathCandidate{BaseEnv: "HOME", Elements: []string{".local", "bin", bin}})
		}
	}

	return agentkit.Definition{
		ID:          a.ID,
		Kind:        agentkit.Kind(a.ID),
		DisplayName: a.Name,
		Surface:     agentkit.SurfaceCLI,
		Protocol:    agentkit.ProtocolACP,
		Binaries:    dedupeStrings(bins),
		Fallbacks:   fallbacks,
		VersionArgs: []string{"--version"},
		Args:        args,
		Env:         env,
		Headless:    true,
		Capabilities: agentkit.Capabilities{
			CanSpawn:     true,
			CanInterrupt: true,
			CanResume:    true,
			CanSetEffort: true,
		},
		Note: a.Description,
	}
}

// DetectAll probes the unified CLI + ACP Registry catalog concurrently without
// network calls or npx downloads.
func DetectAll(ctx context.Context) []agentkit.Installation {
	defs := Definitions()
	return agentkit.DetectCatalog(ctx, agentkit.NewCatalog(defs...))
}

func dedupeStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
