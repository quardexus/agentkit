// SPDX-License-Identifier: MIT
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func testModelInstallation(kind Kind) Installation {
	return Installation{ID: string(kind), Kind: kind, Surface: SurfaceCLI, Detected: true, Path: os.Args[0]}
}

func testModelLister(t *testing.T, fixture string, invocation *([]string)) modelLister {
	t.Helper()
	return modelLister{command: func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		if invocation != nil {
			*invocation = slices.Clone(args)
		}
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestModelsHelperProcess$")
		cmd.Env = append(os.Environ(), "AGENTKIT_MODELS_HELPER="+fixture)
		return cmd
	}}
}

func TestModelsHelperProcess(t *testing.T) {
	fixture := os.Getenv("AGENTKIT_MODELS_HELPER")
	if fixture == "" {
		return
	}
	defer os.Exit(0)
	switch fixture {
	case "agy":
		fmt.Fprintln(os.Stderr, "Fetching available models...")
		fmt.Print("Fetching available models...\nmodel-a\tModel A\nmodel-b\tModel B\nmodel-a\tDuplicate\n--bad\tBad\n")
		return
	case "empty":
		fmt.Print("No available models\n")
		return
	case "failure":
		fmt.Fprintln(os.Stderr, "private-token SECRET internal-url localhost")
		os.Exit(1)
	case "large":
		fmt.Print(strings.Repeat("x", modelProbeOutputLimit+1))
		return
	case "hang":
		time.Sleep(30 * time.Second)
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var message map[string]json.RawMessage
		if err := json.Unmarshal(scanner.Bytes(), &message); err != nil {
			os.Exit(2)
		}
		if fixture == "claude" || fixture == "claude-error" {
			var kind, requestID string
			_ = json.Unmarshal(message["type"], &kind)
			_ = json.Unmarshal(message["request_id"], &requestID)
			var request struct {
				Subtype string `json:"subtype"`
			}
			_ = json.Unmarshal(message["request"], &request)
			if kind != "control_request" || request.Subtype != "initialize" {
				os.Exit(3) // Discovery must never send a model prompt.
			}
			if fixture == "claude-error" {
				_ = encoder.Encode(map[string]any{"type": "control_response", "response": map[string]any{"request_id": requestID, "subtype": "error", "error": "SECRET"}})
				return
			}
			fmt.Println(`{"type":"system","private_config":"SECRET"}`)
			fmt.Println(`{"type":"control_response","response":{"request_id":"unrelated","subtype":"error"}}`)
			_ = encoder.Encode(map[string]any{"type": "control_response", "response": map[string]any{
				"request_id": requestID, "subtype": "success", "response": map[string]any{
					"account": "SECRET", "models": []any{
						map[string]any{"value": "default", "displayName": "Default", "description": "Recommended", "resolvedModel": "native-model", "supportsEffort": true, "supportedEffortLevels": []string{"low", "high", "max"}},
						map[string]any{"value": "opus[1m]", "displayName": "Opus"},
					},
				},
			}})
			continue // Parent closes the process after receiving the catalog.
		}
		var method string
		_ = json.Unmarshal(message["method"], &method)
		switch method {
		case "initialize":
			_ = encoder.Encode(map[string]any{"id": message["id"], "result": map[string]any{}})
		case "initialized":
		case "model/list":
			var params struct {
				Cursor        string `json:"cursor"`
				IncludeHidden bool   `json:"includeHidden"`
			}
			_ = json.Unmarshal(message["params"], &params)
			if params.IncludeHidden {
				os.Exit(4)
			}
			if fixture == "codex-error" {
				_ = encoder.Encode(map[string]any{"id": message["id"], "error": map[string]any{"message": "private SECRET config"}})
				continue
			}
			if fixture == "codex-invalid" {
				_ = encoder.Encode(map[string]any{"id": message["id"], "result": "invalid"})
				continue
			}
			if fixture == "codex-cycle" {
				_ = encoder.Encode(map[string]any{"id": message["id"], "result": map[string]any{"data": []any{}, "nextCursor": "repeat"}})
				continue
			}
			rows := []any{map[string]any{"id": "opaque-id", "model": "model-one", "displayName": "Model One", "description": "Description", "isDefault": true,
				"defaultReasoningEffort": "medium", "supportedReasoningEfforts": []any{
					map[string]any{"reasoningEffort": "medium", "description": "Balanced"},
					map[string]any{"reasoningEffort": "future-native-level", "description": "New native level"},
				}}, map[string]any{"id": "secret-model", "model": "hidden-model", "hidden": true}}
			var next any = "second-page"
			if params.Cursor != "" {
				if params.Cursor != "second-page" {
					os.Exit(5)
				}
				rows = []any{map[string]any{"id": "model-two"}, map[string]any{"id": "duplicate", "model": "model-one"}}
				next = nil
			}
			_ = encoder.Encode(map[string]any{"id": message["id"], "result": map[string]any{"data": rows, "nextCursor": next, "private_metadata": "SECRET"}})
		default:
			os.Exit(6) // No threads, turns, reads, tools, or configuration writes.
		}
	}
}

func TestListModelsUsesNativeCodexPagesAndHidesInternalMetadata(t *testing.T) {
	var args []string
	catalog, err := testModelLister(t, "codex", &args).list(context.Background(), testModelInstallation(KindCodex))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(args, []string{"app-server", "--listen", "stdio://"}) {
		t.Fatalf("unexpected invocation %v", args)
	}
	supported := true
	want := []Model{{ID: "model-one", Name: "Model One", Description: "Description", Default: true, SupportsEffort: &supported, DefaultEffort: "medium",
		SupportedEfforts: []EffortOption{{ID: "medium", Description: "Balanced"}, {ID: "future-native-level", Description: "New native level"}}}, {ID: "model-two", Name: "model-two"}}
	if catalog.Source != "codex-app-server" || !reflect.DeepEqual(catalog.Models, want) {
		t.Fatalf("unexpected catalog %#v", catalog)
	}
	payload, _ := json.Marshal(catalog)
	for _, forbidden := range []string{"SECRET", "opaque-id", "hidden-model", "private_metadata", os.Args[0]} {
		if strings.Contains(string(payload), forbidden) {
			t.Fatalf("unexpected private metadata in response: %s", payload)
		}
	}
}

func TestCodexGUIExposesNativeEffortsThroughItsOwnRuntime(t *testing.T) {
	installation := testModelInstallation(KindCodexGUI)
	installation.Surface = SurfaceGUI
	catalog, err := testModelLister(t, "codex", nil).list(context.Background(), installation)
	if err != nil || len(catalog.Models) != 2 {
		t.Fatalf("GUI model discovery: %#v %v", catalog, err)
	}
	if catalog.Models[0].DefaultEffort != "medium" || len(catalog.Models[0].SupportedEfforts) != 2 {
		t.Fatalf("GUI effort metadata missing: %#v", catalog.Models[0])
	}
}

func TestListModelsUsesClaudeInitializeWithoutPromptHooksOrMCP(t *testing.T) {
	var args []string
	catalog, err := testModelLister(t, "claude", &args).list(context.Background(), testModelInstallation(KindClaude))
	if err != nil {
		t.Fatal(err)
	}
	for option, value := range map[string]string{
		"--input-format": "stream-json", "--output-format": "stream-json", "--mcp-config": `{"mcpServers":{}}`,
		"--settings": `{"disableAllHooks":true}`, "--setting-sources": "user", "--tools": "",
	} {
		i := slices.Index(args, option)
		if i < 0 || i+1 >= len(args) || args[i+1] != value {
			t.Fatalf("missing safe discovery argument %q=%q in %v", option, value, args)
		}
	}
	for _, option := range []string{"--no-session-persistence", "--strict-mcp-config", "--disable-slash-commands"} {
		if !slices.Contains(args, option) {
			t.Fatalf("missing argument %q", option)
		}
	}
	supported := true
	want := []Model{{ID: "default", Name: "Default", Description: "Recommended", Default: true, SupportsEffort: &supported,
		SupportedEfforts: []EffortOption{{ID: "low"}, {ID: "high"}, {ID: "max"}}}, {ID: "opus[1m]", Name: "Opus"}}
	if catalog.Source != "claude-initialize" || !reflect.DeepEqual(catalog.Models, want) {
		t.Fatalf("unexpected catalog %#v", catalog)
	}
}

func TestListModelsUsesNativeAgyTSV(t *testing.T) {
	var args []string
	catalog, err := testModelLister(t, "agy", &args).list(context.Background(), testModelInstallation(KindAgyCLI))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(args, []string{"models"}) || catalog.Source != "agy-models" {
		t.Fatalf("unexpected invocation %v / %#v", args, catalog)
	}
	want := []Model{{ID: "model-a", Name: "Model A"}, {ID: "model-b", Name: "Model B"}}
	if !reflect.DeepEqual(catalog.Models, want) {
		t.Fatalf("unexpected catalog %#v", catalog)
	}
}

func TestListModelsFailuresAreBoundedAndSanitized(t *testing.T) {
	for _, test := range []struct {
		kind    Kind
		fixture string
	}{
		{KindAgyCLI, "failure"}, {KindAgyCLI, "large"}, {KindAgyCLI, "empty"},
		{KindCodex, "codex-error"}, {KindCodex, "codex-invalid"}, {KindCodex, "codex-cycle"},
		{KindClaude, "claude-error"},
	} {
		t.Run(test.fixture, func(t *testing.T) {
			catalog, err := testModelLister(t, test.fixture, nil).list(context.Background(), testModelInstallation(test.kind))
			if !errors.Is(err, ErrModelDiscoveryUnavailable) || err.Error() != ErrModelDiscoveryUnavailable.Error() || len(catalog.Models) != 0 {
				t.Fatalf("failure leaked or produced fallback: %#v, %v", catalog, err)
			}
		})
	}
}

func TestListModelsCancellationStopsWaitingForNativeProcess(t *testing.T) {
	for _, kind := range []Kind{KindAgyCLI, KindCodex, KindClaude} {
		t.Run(string(kind), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
			defer cancel()
			start := time.Now()
			_, err := testModelLister(t, "hang", nil).list(ctx, testModelInstallation(kind))
			if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 3*time.Second {
				t.Fatalf("cancellation did not finish promptly: %v in %v", err, time.Since(start))
			}
		})
	}
}

func TestListModelsRequiresDetectedSupportedCLI(t *testing.T) {
	lister := modelLister{command: func(context.Context, string, ...string) *exec.Cmd {
		t.Fatal("must not spawn for unavailable or unsupported installations")
		return nil
	}}
	for _, test := range []struct {
		installation Installation
		want         error
	}{
		{Installation{Kind: KindCodex, Surface: SurfaceCLI, Path: "missing"}, ErrAgentNotDetected},
		{Installation{Kind: KindClaude, Surface: SurfaceCLI, Detected: true}, ErrAgentNotDetected},
		{Installation{Kind: KindAntigravity, Surface: SurfaceGUI, Detected: true, Path: "desktop"}, ErrNotSupported},
		{testModelInstallation(KindCursor), ErrNotSupported},
	} {
		if _, err := lister.list(context.Background(), test.installation); !errors.Is(err, test.want) {
			t.Fatalf("installation %#v: got %v, want %v", test.installation, err, test.want)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := lister.list(ctx, testModelInstallation(KindCodex)); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}

func TestCleanModelsPreservesOrderAliasesAndBoundsDisplayText(t *testing.T) {
	models := cleanModels([]Model{
		{ID: " model-z ", Name: "Z\x00\nName", Description: strings.Repeat("я", 2000)},
		{ID: "model-z", Name: "Duplicate"}, {ID: "--model", Name: "Flag"},
		{ID: "bad\nmodel"}, {ID: "opus[1m]"}, {ID: "openai/model:a"},
	})
	if len(models) != 3 || models[0].ID != "model-z" || models[0].Name != "ZName" || len([]rune(models[0].Description)) != 1024 || models[1].Name != "opus[1m]" {
		t.Fatalf("unexpected sanitized catalog %#v", models)
	}
}

func TestModelExecutableFindsNativeWindowsCodexWithoutShell(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows npm layout")
	}
	dir := t.TempDir()
	arch, triple := "x64", "x86_64-pc-windows-msvc"
	if runtime.GOARCH == "arm64" {
		arch, triple = "arm64", "aarch64-pc-windows-msvc"
	}
	native := filepath.Join(dir, "node_modules", "@openai", "codex", "node_modules", "@openai", "codex-win32-"+arch, "vendor", triple, "bin", "codex.exe")
	if err := os.MkdirAll(filepath.Dir(native), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(native, nil, 0600); err != nil {
		t.Fatal(err)
	}
	installation := Installation{Kind: KindCodex, Path: filepath.Join(dir, "codex.cmd")}
	if got, prefix, err := modelExecutable(installation); err != nil || got != native || len(prefix) != 0 {
		t.Fatalf("resolved %q, %v; want native executable", got, err)
	}
	installation.Kind = KindClaude
	if _, _, err := modelExecutable(installation); !errors.Is(err, ErrModelDiscoveryUnavailable) {
		t.Fatalf("arbitrary batch script must not be run through a shell: %v", err)
	}
	script := filepath.Join(dir, "node_modules", "@anthropic-ai", "claude-code", "cli.js")
	if err := os.MkdirAll(filepath.Dir(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{script, filepath.Join(dir, "node.exe")} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got, prefix, err := modelExecutable(installation); err != nil || got != filepath.Join(dir, "node.exe") || !reflect.DeepEqual(prefix, []string{script}) {
		t.Fatalf("Claude npm shim must resolve to node + script without shell: %q, %v, %v", got, prefix, err)
	}
}

func TestLiveModelDiscovery(t *testing.T) {
	if os.Getenv("AGENTKIT_MODEL_DISCOVERY_LIVE") != "1" {
		t.Skip("set AGENTKIT_MODEL_DISCOVERY_LIVE=1 for installed, signed-in native agents")
	}
	for _, kind := range []Kind{KindCodex, KindClaude, KindAgyCLI} {
		t.Run(string(kind), func(t *testing.T) {
			definition, _ := DefaultCatalog().ByID(string(kind))
			installation := Detect(context.Background(), definition)
			if !installation.Detected {
				t.Skip("not installed")
			}
			catalog, err := ListModels(context.Background(), installation)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%s returned %d native model options", catalog.Source, len(catalog.Models))
		})
	}
}
