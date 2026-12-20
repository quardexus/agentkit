// SPDX-License-Identifier: MIT
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
)

// PathCandidate describes an install location without baking one host's home
// directory into the catalog.
type PathCandidate struct {
	OS       string
	BaseEnv  string
	Absolute string
	Elements []string
	// Pattern is a filepath.Glob pattern relative to BaseEnv. It is used for
	// versioned desktop runtimes whose install directory is not stable (for
	// example Codex's WindowsApps and local runtime directories).
	Pattern string
}

func (candidate PathCandidate) Resolve() string {
	paths := candidate.ResolveAll()
	if len(paths) == 0 {
		return ""
	}
	return paths[0]
}

// ResolveAll expands a candidate into deterministic, sorted paths. Ordinary
// candidates still resolve to at most one path, preserving Resolve semantics.
func (candidate PathCandidate) ResolveAll() []string {
	if candidate.OS != "" && candidate.OS != runtime.GOOS {
		return nil
	}
	if candidate.Absolute != "" {
		return []string{filepath.Clean(candidate.Absolute)}
	}
	base := ""
	if candidate.BaseEnv == "HOME" {
		base, _ = os.UserHomeDir()
	} else if candidate.BaseEnv != "" {
		base = os.Getenv(candidate.BaseEnv)
	}
	if base == "" {
		return nil
	}
	if candidate.Pattern != "" {
		matches, err := filepath.Glob(filepath.Join(base, candidate.Pattern))
		if err != nil {
			return nil
		}
		sort.Sort(sort.Reverse(sort.StringSlice(matches)))
		return matches
	}
	return []string{filepath.Join(append([]string{base}, candidate.Elements...)...)}
}

// Definition is one discoverable control surface. ID is stable in manifests
// and APIs; Kind groups implementations; Surface tells hosts whether the path
// is a headless CLI, desktop GUI or remote API.
type Definition struct {
	ID          string
	Kind        Kind
	DisplayName string
	Surface     Surface
	Protocol    Protocol
	Binaries    []string
	Fallbacks   []PathCandidate
	VersionArgs []string
	// Args are the default protocol invocation flags (e.g. ["--acp"] for ACP agents).
	Args []string
	// Env holds default environment variables (e.g. from acp.json).
	Env      map[string]string
	Headless bool
	// PreferFallbacks lets a desktop surface prefer its bundled runtime over
	// a same-named command on PATH. This keeps Codex GUI distinct from Codex
	// CLI while retaining the same app-server protocol implementation.
	PreferFallbacks bool
	Capabilities    Capabilities
	Note            string
}

type Catalog struct {
	definitions []Definition
}

func NewCatalog(definitions ...Definition) Catalog {
	copyOf := append([]Definition(nil), definitions...)
	sort.SliceStable(copyOf, func(i, j int) bool { return copyOf[i].ID < copyOf[j].ID })
	return Catalog{definitions: copyOf}
}

func (catalog Catalog) All() []Definition {
	return append([]Definition(nil), catalog.definitions...)
}

func (catalog Catalog) ByID(id string) (Definition, bool) {
	for _, definition := range catalog.definitions {
		if definition.ID == id {
			return definition, true
		}
	}
	return Definition{}, false
}

func (catalog Catalog) Surface(surface Surface) []Definition {
	definitions := make([]Definition, 0)
	for _, definition := range catalog.definitions {
		if definition.Surface == surface {
			definitions = append(definitions, definition)
		}
	}
	return definitions
}

// DefaultCatalog is the single cross-platform identity and install-location
// source used by Quardexus hosts. Provider packages may add richer
// product-specific probes, but must not fork IDs or display names.
func DefaultCatalog() Catalog {
	spawnAttach := Capabilities{CanSpawn: true, CanAttach: true, CanInterrupt: true, CanResume: true, CanSetEffort: true, CanCompact: true}
	// AGY resumes a conversation by id (--conversation) but cannot attach.
	spawnResume := Capabilities{CanSpawn: true, CanInterrupt: true, CanResume: true, CanSetEffort: true, CanCompact: true}
	return NewCatalog(
		Definition{
			ID: "claude", Kind: KindClaude, DisplayName: "Claude Code", Surface: SurfaceCLI,
			Protocol: ProtocolClaudeStreamJSON,
			Binaries: []string{"claude"}, VersionArgs: []string{"--version"}, Headless: true,
			Capabilities: spawnAttach,
			Fallbacks: []PathCandidate{
				{BaseEnv: "HOME", Elements: []string{".local", "bin", executable("claude")}},
			},
		},
		Definition{
			ID: "agy", Kind: KindAgyCLI, DisplayName: "Antigravity CLI", Surface: SurfaceCLI,
			Protocol: ProtocolAgyPrint,
			Binaries: []string{"agy"}, VersionArgs: []string{"--version"}, Headless: true,
			Capabilities: spawnResume,
			Fallbacks: []PathCandidate{
				{OS: "windows", BaseEnv: "LOCALAPPDATA", Elements: []string{"agy", "bin", "agy.exe"}},
				{BaseEnv: "HOME", Elements: []string{".local", "bin", executable("agy")}},
				{OS: "linux", Absolute: "/usr/local/bin/agy"},
			},
		},
		Definition{
			ID: "antigravity", Kind: KindAntigravity, DisplayName: "Google Antigravity", Surface: SurfaceGUI,
			Protocol: ProtocolAntigravityCDP,
			Binaries: []string{"antigravity"}, Capabilities: Capabilities{CanSpawn: true},
			Fallbacks: []PathCandidate{
				{OS: "windows", BaseEnv: "LOCALAPPDATA", Elements: []string{"Programs", "Antigravity", "Antigravity.exe"}},
				{OS: "windows", BaseEnv: "LOCALAPPDATA", Elements: []string{"Antigravity", "Antigravity.exe"}},
				{OS: "windows", BaseEnv: "ProgramFiles", Elements: []string{"Antigravity", "Antigravity.exe"}},
				{OS: "darwin", Absolute: "/Applications/Antigravity.app/Contents/MacOS/Antigravity"},
				{OS: "linux", Absolute: "/usr/bin/antigravity"},
				{OS: "linux", Absolute: "/usr/local/bin/antigravity"},
				{OS: "linux", BaseEnv: "HOME", Elements: []string{".local", "bin", "antigravity"}},
			},
		},
		Definition{
			ID: "codex", Kind: KindCodex, DisplayName: "OpenAI Codex CLI", Surface: SurfaceCLI,
			Protocol: ProtocolCodexExecJSONL,
			Binaries: []string{"codex"}, VersionArgs: []string{"--version"}, Headless: true,
			Capabilities: spawnAttach,
			Fallbacks: []PathCandidate{
				{OS: "windows", BaseEnv: "APPDATA", Elements: []string{"npm", "codex.cmd"}},
				{BaseEnv: "HOME", Elements: []string{".local", "bin", executable("codex")}},
			},
		},
		Definition{
			ID: "codex-gui", Kind: KindCodexGUI, DisplayName: "OpenAI Codex", Surface: SurfaceGUI,
			Protocol: ProtocolCodexAppServer, Capabilities: spawnAttach,
			Note:     "Uses the official local codex app-server thread/turn protocol",
			Binaries: []string{"codex"}, VersionArgs: []string{"--version"}, Headless: true,
			PreferFallbacks: true,
			Fallbacks: []PathCandidate{
				{OS: "windows", BaseEnv: "LOCALAPPDATA", Pattern: filepath.Join("OpenAI", "Codex", "bin", "*", "codex.exe")},
				{OS: "windows", BaseEnv: "ProgramFiles", Pattern: filepath.Join("WindowsApps", "OpenAI.Codex_*", "app", "resources", "codex.exe")},
				{OS: "windows", BaseEnv: "LOCALAPPDATA", Elements: []string{"Programs", "Codex", "resources", "codex.exe"}},
				{OS: "darwin", Absolute: "/Applications/Codex.app/Contents/Resources/codex"},
				{OS: "linux", BaseEnv: "HOME", Elements: []string{".local", "bin", "codex-desktop"}},
			},
		},
		Definition{
			ID: "cursor", Kind: KindCursor, DisplayName: "Cursor CLI", Surface: SurfaceCLI,
			Protocol: ProtocolCursorPrint,
			Binaries: []string{"cursor-agent"}, VersionArgs: []string{"--version"}, Headless: true,
			Capabilities: Capabilities{CanSpawn: true, CanInterrupt: true, CanResume: true, CanCompact: true},
		},
		Definition{
			ID: "cursor-gui", Kind: KindCursorGUI, DisplayName: "Cursor", Surface: SurfaceGUI,
			Protocol: ProtocolChromiumCDP,
			Binaries: []string{"cursor"}, Capabilities: Capabilities{CanSpawn: true},
			Fallbacks: []PathCandidate{
				{OS: "windows", BaseEnv: "LOCALAPPDATA", Elements: []string{"Programs", "cursor", "Cursor.exe"}},
				{OS: "darwin", Absolute: "/Applications/Cursor.app/Contents/MacOS/Cursor"},
				{OS: "linux", Absolute: "/usr/bin/cursor"},
				{OS: "linux", Absolute: "/usr/local/bin/cursor"},
			},
		},
		Definition{
			ID: "gemini", Kind: KindGemini, DisplayName: "Gemini CLI", Surface: SurfaceCLI,
			Protocol: ProtocolGeminiJSONL,
			Binaries: []string{"gemini"}, VersionArgs: []string{"--version"}, Headless: true,
			Capabilities: Capabilities{CanSpawn: true, CanInterrupt: true, CanResume: true},
			Fallbacks: []PathCandidate{
				{OS: "windows", BaseEnv: "APPDATA", Elements: []string{"npm", "gemini.cmd"}},
				{BaseEnv: "HOME", Elements: []string{".local", "bin", executable("gemini")}},
			},
		},
	)
}

func executable(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}
