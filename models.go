// SPDX-License-Identifier: MIT
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Model is a picker option returned by the installed agent. ID is the exact
// value to pass to --model, including native aliases such as Claude's default.
type Model struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Default     bool   `json:"default,omitempty"`
	// Nil support means the native catalog did not advertise this capability.
	SupportsEffort   *bool          `json:"supports_effort,omitempty"`
	SupportedEfforts []EffortOption `json:"supported_efforts,omitempty"`
	DefaultEffort    string         `json:"default_effort,omitempty"`
}

// ModelCatalog contains only display metadata. It deliberately excludes local
// paths, credentials, settings, account details and subprocess diagnostics.
type ModelCatalog struct {
	Models []Model `json:"models"`
	Source string  `json:"source"`
}

// ErrModelDiscoveryUnavailable is safe to display to a user. Raw subprocess
// output is never attached: CLI diagnostics may contain private configuration.
var ErrModelDiscoveryUnavailable = errors.New("the agent's model list is unavailable; check its connection and sign-in, then refresh")

const modelProbeTimeout = 20 * time.Second
const modelProbeOutputLimit = 2 * 1024 * 1024

// SupportsModelDiscovery identifies integrations with a native model catalog.
func SupportsModelDiscovery(kind Kind) bool {
	return kind == KindCodex || kind == KindCodexGUI || kind == KindClaude || kind == KindAgyCLI
}

// SupportsInstallationModelDiscovery reports whether an installation can
// advertise models either natively or through the ACP v1 protocol.
func SupportsInstallationModelDiscovery(inst Installation) bool {
	return SupportsModelDiscovery(inst.Kind) || inst.Protocol == ProtocolACP
}

// ListModels queries the installed CLI's native picker catalog without sending
// a prompt or starting a model turn. The host supplies its own detected
// installation, owns caching, and decides when to refresh. Empty catalogs and
// failed probes are errors; no guessed or stale fallback models are returned.
// A listed model is advertised by the CLI, not a guarantee of remaining quota.
func ListModels(ctx context.Context, installation Installation) (ModelCatalog, error) {
	return (modelLister{command: exec.CommandContext}).list(ctx, installation)
}

type modelLister struct {
	command func(context.Context, string, ...string) *exec.Cmd
}

func (l modelLister) list(ctx context.Context, installation Installation) (ModelCatalog, error) {
	if !installation.Detected || strings.TrimSpace(installation.Path) == "" {
		return ModelCatalog{}, ErrAgentNotDetected
	}
	if !SupportsModelDiscovery(installation.Kind) || (installation.Surface != SurfaceCLI && !(installation.Kind == KindCodexGUI && installation.Surface == SurfaceGUI)) {
		return ModelCatalog{}, ErrNotSupported
	}
	if err := ctx.Err(); err != nil {
		return ModelCatalog{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, modelProbeTimeout)
	defer cancel()
	// Never load project-local instructions, plugins or settings from the
	// host application's current working directory.
	dir, err := os.MkdirTemp("", "agentkit-models-*")
	if err != nil {
		return ModelCatalog{}, ErrModelDiscoveryUnavailable
	}
	defer os.RemoveAll(dir)
	path, prefix, err := modelExecutable(installation)
	if err != nil {
		return ModelCatalog{}, ErrModelDiscoveryUnavailable
	}
	if len(prefix) > 0 {
		command := l.command
		l.command = func(ctx context.Context, executable string, args ...string) *exec.Cmd {
			return command(ctx, executable, append(slices.Clone(prefix), args...)...)
		}
	}
	var catalog ModelCatalog
	switch installation.Kind {
	case KindCodex, KindCodexGUI:
		catalog, err = l.codex(ctx, path, dir)
	case KindClaude:
		catalog, err = l.claude(ctx, path, dir)
	case KindAgyCLI:
		catalog, err = l.agy(ctx, path, dir)
	}
	if ctx.Err() != nil {
		return ModelCatalog{}, ctx.Err()
	}
	if err != nil {
		return ModelCatalog{}, ErrModelDiscoveryUnavailable
	}
	catalog.Models = cleanModels(catalog.Models)
	if len(catalog.Models) == 0 {
		return ModelCatalog{}, ErrModelDiscoveryUnavailable
	}
	return catalog, nil
}

// npm's Windows shim needs cmd.exe and leaves grandchildren after cancellation.
// Resolve the package's native Codex binary instead, without parsing or running
// shell text. Both current optional-package and older bundled layouts are used.
func modelExecutable(installation Installation) (string, []string, error) {
	path := installation.Path
	if runtime.GOOS != "windows" || (strings.ToLower(filepath.Ext(path)) != ".cmd" && strings.ToLower(filepath.Ext(path)) != ".bat") {
		return path, nil, nil
	}
	if installation.Kind == KindClaude {
		// Older Claude Code distributions are npm packages. Run their JS
		// entry point through Node directly, never through a batch shell.
		script := filepath.Join(filepath.Dir(path), "node_modules", "@anthropic-ai", "claude-code", "cli.js")
		if info, err := os.Stat(script); err == nil && !info.IsDir() {
			node := filepath.Join(filepath.Dir(path), "node.exe")
			if info, err := os.Stat(node); err != nil || info.IsDir() {
				node, err = exec.LookPath("node")
				if err != nil {
					return "", nil, err
				}
			}
			return node, []string{script}, nil
		}
	}
	if installation.Kind != KindCodex && installation.Kind != KindCodexGUI {
		return "", nil, ErrModelDiscoveryUnavailable
	}
	arch, triple := "x64", "x86_64-pc-windows-msvc"
	if runtime.GOARCH == "arm64" {
		arch, triple = "arm64", "aarch64-pc-windows-msvc"
	}
	root := filepath.Join(filepath.Dir(path), "node_modules", "@openai", "codex")
	for _, candidate := range []string{
		filepath.Join(root, "node_modules", "@openai", "codex-win32-"+arch, "vendor", triple, "bin", "codex.exe"),
		filepath.Join(root, "node_modules", "@openai", "codex-win32-"+arch, "vendor", triple, "codex", "codex.exe"),
		filepath.Join(filepath.Dir(root), "codex-win32-"+arch, "vendor", triple, "bin", "codex.exe"),
		filepath.Join(filepath.Dir(root), "codex-win32-"+arch, "vendor", triple, "codex", "codex.exe"),
		filepath.Join(root, "vendor", triple, "codex", "codex.exe"),
		filepath.Join(root, "vendor", triple, "bin", "codex.exe"),
	} {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil, nil
		}
	}
	return "", nil, ErrModelDiscoveryUnavailable
}

type modelProcess struct {
	command *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	scanner *bufio.Scanner
	stopIO  func() bool
}

func (l modelLister) start(ctx context.Context, kind Kind, path, dir string, args ...string) (*modelProcess, error) {
	command := l.command(ctx, path, args...)
	command.Dir = dir
	command.WaitDelay = time.Second
	configureVersionCommand(command, kind)
	command.Stderr = io.Discard
	stdin, err := command.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := command.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	scanner := bufio.NewScanner(io.LimitReader(stdout, modelProbeOutputLimit))
	scanner.Buffer(make([]byte, 4096), modelProbeOutputLimit)
	// npm launchers on Unix can pass these pipes to a native child. Closing
	// our pipe ends on cancellation both delivers EOF and unblocks scanning,
	// even if that child briefly outlives its launcher.
	stopIO := context.AfterFunc(ctx, func() {
		_ = stdin.Close()
		_ = stdout.Close()
	})
	return &modelProcess{command: command, stdin: stdin, stdout: stdout, scanner: scanner, stopIO: stopIO}, nil
}

func (p *modelProcess) close() {
	p.stopIO()
	_ = p.stdin.Close()
	_ = p.command.Process.Kill()
	_ = p.stdout.Close()
	_ = p.command.Wait()
}

func (p *modelProcess) send(value any) error {
	return json.NewEncoder(p.stdin).Encode(value)
}

func (p *modelProcess) rpc(id int, method string, params, result any) error {
	if err := p.send(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return err
	}
	for p.scanner.Scan() {
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Error  json.RawMessage `json:"error"`
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal(p.scanner.Bytes(), &message) != nil {
			continue
		}
		// Never approve a server-initiated operation during discovery.
		if message.Method != "" && len(message.ID) > 0 {
			if err := p.send(map[string]any{"id": message.ID, "error": map[string]any{"code": -32601, "message": "model discovery only"}}); err != nil {
				return err
			}
			continue
		}
		if string(message.ID) != fmt.Sprint(id) {
			continue
		}
		if len(message.Error) > 0 && string(message.Error) != "null" {
			return ErrModelDiscoveryUnavailable
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(message.Result, result)
	}
	return ErrModelDiscoveryUnavailable
}

func (l modelLister) codex(ctx context.Context, path, dir string) (ModelCatalog, error) {
	p, err := l.start(ctx, KindCodex, path, dir, "app-server", "--listen", "stdio://")
	if err != nil {
		return ModelCatalog{}, err
	}
	defer p.close()
	if err := p.rpc(1, "initialize", map[string]any{"clientInfo": map[string]string{"name": "quardexus_agentkit", "title": "AgentKit model discovery", "version": "1"}}, nil); err != nil {
		return ModelCatalog{}, err
	}
	if err := p.send(map[string]any{"method": "initialized", "params": map[string]any{}}); err != nil {
		return ModelCatalog{}, err
	}
	catalog := ModelCatalog{Source: "codex-app-server"}
	cursor := ""
	seenCursors := make(map[string]bool)
	for page := 0; page < 32; page++ {
		params := map[string]any{"limit": 100, "includeHidden": false}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var result struct {
			Data []struct {
				ID                        string `json:"id"`
				Model                     string `json:"model"`
				DisplayName               string `json:"displayName"`
				Description               string `json:"description"`
				Hidden                    bool   `json:"hidden"`
				IsDefault                 bool   `json:"isDefault"`
				DefaultReasoningEffort    string `json:"defaultReasoningEffort"`
				SupportedReasoningEfforts []struct {
					ReasoningEffort string `json:"reasoningEffort"`
					Description     string `json:"description"`
				} `json:"supportedReasoningEfforts"`
			} `json:"data"`
			NextCursor string `json:"nextCursor"`
		}
		if err := p.rpc(page+2, "model/list", params, &result); err != nil {
			return ModelCatalog{}, err
		}
		for _, row := range result.Data {
			if row.Hidden {
				continue
			}
			id := row.Model
			if id == "" {
				id = row.ID
			}
			model := Model{ID: id, Name: row.DisplayName, Description: row.Description, Default: row.IsDefault, DefaultEffort: row.DefaultReasoningEffort}
			if row.SupportedReasoningEfforts != nil {
				supported := len(row.SupportedReasoningEfforts) > 0
				model.SupportsEffort = &supported
			}
			for _, option := range row.SupportedReasoningEfforts {
				model.SupportedEfforts = append(model.SupportedEfforts, EffortOption{ID: option.ReasoningEffort, Description: option.Description})
			}
			catalog.Models = append(catalog.Models, model)
		}
		if result.NextCursor == "" {
			return catalog, nil
		}
		if seenCursors[result.NextCursor] {
			return ModelCatalog{}, ErrModelDiscoveryUnavailable
		}
		cursor = result.NextCursor
		seenCursors[cursor] = true
	}
	return ModelCatalog{}, ErrModelDiscoveryUnavailable
}

func (l modelLister) claude(ctx context.Context, path, dir string) (ModelCatalog, error) {
	p, err := l.start(ctx, KindClaude, path, dir,
		"--print", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--no-session-persistence", "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`,
		"--settings", `{"disableAllHooks":true}`, "--setting-sources", "user", "--tools", "", "--disable-slash-commands")
	if err != nil {
		return ModelCatalog{}, err
	}
	defer p.close()
	const requestID = "agentkit-models"
	if err := p.send(map[string]any{"type": "control_request", "request_id": requestID, "request": map[string]string{"subtype": "initialize"}}); err != nil {
		return ModelCatalog{}, err
	}
	for p.scanner.Scan() {
		var message struct {
			Type     string `json:"type"`
			Response struct {
				Subtype   string `json:"subtype"`
				RequestID string `json:"request_id"`
				Response  struct {
					Models []struct {
						Value                 string   `json:"value"`
						DisplayName           string   `json:"displayName"`
						Description           string   `json:"description"`
						SupportsEffort        *bool    `json:"supportsEffort"`
						SupportedEffortLevels []string `json:"supportedEffortLevels"`
					} `json:"models"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal(p.scanner.Bytes(), &message) != nil || message.Type != "control_response" || message.Response.RequestID != requestID {
			continue
		}
		if message.Response.Subtype != "success" {
			return ModelCatalog{}, ErrModelDiscoveryUnavailable
		}
		catalog := ModelCatalog{Source: "claude-initialize"}
		for _, row := range message.Response.Response.Models {
			model := Model{ID: row.Value, Name: row.DisplayName, Description: row.Description, Default: row.Value == "default", SupportsEffort: row.SupportsEffort}
			for _, level := range row.SupportedEffortLevels {
				model.SupportedEfforts = append(model.SupportedEfforts, EffortOption{ID: level})
			}
			catalog.Models = append(catalog.Models, model)
		}
		return catalog, nil
	}
	return ModelCatalog{}, ErrModelDiscoveryUnavailable
}

func (l modelLister) agy(ctx context.Context, path, dir string) (ModelCatalog, error) {
	command := l.command(ctx, path, "models")
	command.Dir = dir
	command.WaitDelay = time.Second
	configureVersionCommand(command, KindAgyCLI)
	var output modelOutput
	command.Stdout = &output
	command.Stderr = io.Discard
	if err := runCommand(ctx, command, KindAgyCLI); err != nil {
		return ModelCatalog{}, err
	}
	catalog := ModelCatalog{Source: "agy-models"}
	for _, line := range strings.Split(output.String(), "\n") {
		id, name, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if ok {
			catalog.Models = append(catalog.Models, Model{ID: id, Name: name})
		}
	}
	return catalog, nil
}

type modelOutput struct{ bytes.Buffer }

func (b *modelOutput) Write(p []byte) (int, error) {
	if len(p) > modelProbeOutputLimit-b.Len() {
		return 0, ErrModelDiscoveryUnavailable
	}
	return b.Buffer.Write(p)
}

var modelIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/@\[\]-]{0,255}$`)

func cleanModels(models []Model) []Model {
	out := make([]Model, 0, len(models))
	seen := make(map[string]bool)
	for _, model := range models {
		model.ID = strings.TrimSpace(model.ID)
		if !modelIDPattern.MatchString(model.ID) || seen[model.ID] {
			continue
		}
		seen[model.ID] = true
		model.Name = modelText(model.Name, 256)
		model.Description = modelText(model.Description, 1024)
		model.SupportedEfforts = cleanEfforts(model.SupportedEfforts)
		if !effortIDPattern.MatchString(model.DefaultEffort) || len(model.SupportedEfforts) > 0 && !slices.ContainsFunc(model.SupportedEfforts, func(option EffortOption) bool { return option.ID == model.DefaultEffort }) {
			model.DefaultEffort = ""
		}
		if model.SupportsEffort != nil && !*model.SupportsEffort {
			model.SupportedEfforts, model.DefaultEffort = nil, ""
		}
		if model.Name == "" {
			model.Name = model.ID
		}
		out = append(out, model)
	}
	return out
}

func modelText(value string, limit int) string {
	var out []rune
	for _, r := range strings.TrimSpace(value) {
		if !unicode.IsControl(r) {
			out = append(out, r)
			if len(out) == limit {
				break
			}
		}
	}
	return string(out)
}
