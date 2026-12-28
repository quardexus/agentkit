// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDescribeModelHelperProcess(t *testing.T) {
	fixture := os.Getenv("AGENTKIT_DESCRIBE_HELPER")
	if fixture == "" {
		return
	}
	defer os.Exit(0)
	var args []string
	if json.Unmarshal([]byte(os.Getenv("AGENTKIT_DESCRIBE_ARGS")), &args) != nil || len(args) < 4 || !slices.Equal(args[:3], []string{"--output-format", "json", "--print"}) {
		os.Exit(2)
	}
	report := strings.TrimPrefix(args[3], "/")
	if report != "model" && report != "effort" {
		os.Exit(3) // No arbitrary prompt, command setter, or session addressing.
	}
	model := "gemini-3.8-flash-high"
	if len(args) != 4 {
		if len(args) != 6 || args[4] != "--model" || args[5] == "" {
			os.Exit(4)
		}
		model = args[5]
	}
	if report == "effort" && len(args) != 6 {
		os.Exit(5) // The second report must pin the resolved model.
	}
	dir, _ := os.Getwd()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 || !strings.HasPrefix(filepath.Base(dir), "agentkit-models-") {
		os.Exit(6) // No project instructions/configuration in the probe cwd.
	}
	if fixture == "hang" || fixture == "hang-effort" && report == "effort" {
		if ready := os.Getenv("AGENTKIT_DESCRIBE_READY"); ready != "" {
			if err := os.WriteFile(ready, []byte(report), 0600); err != nil {
				os.Exit(7)
			}
		}
		time.Sleep(30 * time.Second)
		return
	}
	if fixture == "large" {
		fmt.Print(strings.Repeat("x", modelProbeOutputLimit+1))
		return
	}
	if fixture == "failure" || fixture == "effort-failure" && report == "effort" {
		fmt.Fprint(os.Stderr, "SECRET credential and private path")
		os.Exit(1)
	}
	if model == "pro" {
		model = "gemini-3.1-pro-high"
	}
	data := map[string]any{"id": model, "label": " Native\nModel\x00 ", "effort": "high", "is_default": false, "private_metadata": "SECRET"}
	if report == "effort" {
		data = map[string]any{"adjustable": true, "current": "high", "available": []string{"low", "medium", "high"}, "private_metadata": "SECRET"}
		switch model {
		case "gemini-3.1-pro-high":
			data["available"] = []string{"low", "high"}
		case "claude-opus-4-6-thinking":
			data = map[string]any{"adjustable": false}
		}
	}
	envelope := map[string]any{"status": "SUCCESS", "conversation_id": "", "num_turns": 0, "command": map[string]any{"name": report, "data": data}, "private_metadata": "SECRET"}
	switch fixture {
	case "status-error":
		envelope["status"] = "ERROR"
		envelope["error"] = "SECRET native diagnostic"
	case "wrong-command":
		envelope["command"].(map[string]any)["name"] = "query"
	case "conversation":
		envelope["conversation_id"] = "some-session"
	case "turn":
		envelope["num_turns"] = 1
	case "missing-envelope":
		delete(envelope, "conversation_id")
	case "invalid-id":
		data["id"] = "--injected"
	case "missing-adjustable":
		delete(data, "adjustable")
	case "null-adjustable":
		data["adjustable"] = nil
	case "empty-levels":
		data["available"] = []string{}
	case "invalid-level":
		data["available"] = []string{"high", "--private"}
	case "unknown-current":
		data["current"] = "max"
	case "changed-current":
		data["current"] = "medium"
	case "invalid-data":
		envelope["command"].(map[string]any)["data"] = "SECRET"
	}
	_ = json.NewEncoder(os.Stdout).Encode(envelope)
	if fixture == "trailing-data" {
		fmt.Print(`{"private":"SECRET"}`)
	}
}

func describeModelLister(t *testing.T, fixture string, commands *[]*exec.Cmd, calls *[][]string) modelLister {
	t.Helper()
	return modelLister{command: func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		if calls != nil {
			*calls = append(*calls, slices.Clone(args))
		}
		raw, _ := json.Marshal(args)
		command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDescribeModelHelperProcess$")
		command.Env = append(os.Environ(), "AGENTKIT_DESCRIBE_HELPER="+fixture, "AGENTKIT_DESCRIBE_ARGS="+string(raw))
		if commands != nil {
			*commands = append(*commands, command)
		}
		return command
	}}
}

func agyDescribeInstallation() Installation {
	installation := testModelInstallation(KindAgyCLI)
	installation.Version = "1.2.14"
	return installation
}

func TestDescribeAgyModelResolvesDefaultAndEffortWithoutChangingSelection(t *testing.T) {
	for _, tc := range []struct {
		requested, resolved string
		levels              []string
	}{
		{"", "gemini-3.8-flash-high", []string{"low", "medium", "high"}},
		{"gemini-3.1-pro-high", "gemini-3.1-pro-high", []string{"low", "high"}},
		{"pro", "gemini-3.1-pro-high", []string{"low", "high"}},
		{"claude-opus-4-6-thinking", "claude-opus-4-6-thinking", nil},
	} {
		t.Run(tc.requested, func(t *testing.T) {
			var calls [][]string
			var commands []*exec.Cmd
			got, err := describeModelLister(t, "success", &commands, &calls).describe(context.Background(), agyDescribeInstallation(), tc.requested)
			if err != nil || got.ID != tc.resolved || got.Name != "NativeModel" || got.Default != (tc.requested == "") || got.SupportsEffort == nil || *got.SupportsEffort != (len(tc.levels) > 0) {
				t.Fatalf("unexpected model: %+v %v", got, err)
			}
			var levels []string
			for _, level := range got.SupportedEfforts {
				levels = append(levels, level.ID)
			}
			if !reflect.DeepEqual(levels, tc.levels) || len(levels) > 0 && got.DefaultEffort != "high" || len(levels) == 0 && got.DefaultEffort != "" {
				t.Fatalf("wrong model-specific capabilities: %+v", got)
			}
			first := []string{"--output-format", "json", "--print", "/model"}
			if tc.requested != "" {
				first = append(first, "--model", tc.requested)
			}
			want := [][]string{first, {"--output-format", "json", "--print", "/effort", "--model", tc.resolved}}
			if !reflect.DeepEqual(calls, want) {
				t.Fatalf("probe changed requested selection or invoked a turn/setter: %v", calls)
			}
			if commands[0].Dir != commands[1].Dir {
				t.Fatal("reports must share one isolated cwd")
			}
			if _, err := os.Stat(commands[0].Dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("probe cwd was not cleaned up: %v", err)
			}
			encoded, _ := json.Marshal(got)
			if strings.Contains(string(encoded), "SECRET") {
				t.Fatalf("private metadata escaped: %s", encoded)
			}
		})
	}
}

func TestDescribeAgyModelRejectsUnsafeVersionsAndInvalidSelectionsBeforeLaunch(t *testing.T) {
	lister := modelLister{command: func(context.Context, string, ...string) *exec.Cmd {
		t.Fatal("unsafe or unavailable discovery must never launch a process")
		return nil
	}}
	for _, version := range []string{"", "1.1.10", "1.1", "0.9.99", "1.1.11-rc.1", "1.2.14-dev", "unknown", "999999999999999999999999.0.0"} {
		installation := agyDescribeInstallation()
		installation.Version = version
		if _, err := lister.describe(context.Background(), installation, ""); !errors.Is(err, ErrModelDiscoveryUnavailable) {
			t.Fatalf("unsafe version %q: %v", version, err)
		}
	}
	for _, version := range []string{"1.1.11", "1.1.12", "1.2.14", "v1.2.14", "2.0.0", "1.1.11+vendor.1"} {
		if !agyReadOnlyModelReports(version) {
			t.Fatalf("supported release rejected: %s", version)
		}
	}
	for _, model := range []string{"--flag", "model\n", "model name", strings.Repeat("x", 257)} {
		if _, err := lister.describe(context.Background(), agyDescribeInstallation(), model); !errors.Is(err, ErrModelDiscoveryUnavailable) {
			t.Fatalf("invalid model %q: %v", model, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := lister.describe(ctx, agyDescribeInstallation(), ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled discovery: %v", err)
	}
	installation := agyDescribeInstallation()
	installation.Detected = false
	if _, err := lister.describe(context.Background(), installation, ""); !errors.Is(err, ErrAgentNotDetected) {
		t.Fatalf("undetected installation: %v", err)
	}
	installation = testModelInstallation(KindCursor)
	if _, err := lister.describe(context.Background(), installation, ""); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("unsupported installation: %v", err)
	}
}

func TestDescribeAgyModelFailuresAreBoundedSanitizedAndHaveNoFallback(t *testing.T) {
	for _, fixture := range []string{"failure", "effort-failure", "large", "status-error", "wrong-command", "conversation", "turn", "missing-envelope", "invalid-id", "missing-adjustable", "null-adjustable", "empty-levels", "invalid-level", "unknown-current", "changed-current", "invalid-data", "trailing-data"} {
		t.Run(fixture, func(t *testing.T) {
			var commands []*exec.Cmd
			model, err := describeModelLister(t, fixture, &commands, nil).describe(context.Background(), agyDescribeInstallation(), "")
			if !errors.Is(err, ErrModelDiscoveryUnavailable) || err.Error() != ErrModelDiscoveryUnavailable.Error() || !reflect.DeepEqual(model, Model{}) {
				t.Fatalf("failure leaked or produced invented capabilities: %+v %v", model, err)
			}
			for _, command := range commands {
				if _, err := os.Stat(command.Dir); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("failed probe cwd remains: %v", err)
				}
			}
		})
	}
}

func TestDescribeAgyModelCancellationStopsEitherReport(t *testing.T) {
	for _, fixture := range []string{"hang", "hang-effort"} {
		t.Run(fixture, func(t *testing.T) {
			// Process startup is not the cancellation latency being tested. Wait
			// until the intended report is executing before cancelling it; a busy
			// Windows runner may need more than 150 ms to launch the first report.
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ready := filepath.Join(t.TempDir(), "ready")
			var commands []*exec.Cmd
			lister := describeModelLister(t, fixture, &commands, nil)
			command := lister.command
			lister.command = func(ctx context.Context, name string, args ...string) *exec.Cmd {
				cmd := command(ctx, name, args...)
				cmd.Env = append(cmd.Env, "AGENTKIT_DESCRIBE_READY="+ready)
				return cmd
			}
			done := make(chan error, 1)
			go func() {
				_, err := lister.describe(ctx, agyDescribeInstallation(), "")
				done <- err
			}()
			startup := time.NewTimer(10 * time.Second)
			defer startup.Stop()
			poll := time.NewTicker(10 * time.Millisecond)
			defer poll.Stop()
			wantReport := "model"
			if fixture == "hang-effort" {
				wantReport = "effort"
			}
			for {
				if body, err := os.ReadFile(ready); err == nil && string(body) == wantReport {
					break
				}
				select {
				case err := <-done:
					t.Fatalf("report exited before cancellation: %v", err)
				case <-startup.C:
					t.Fatal("target report did not start")
				case <-poll.C:
				}
			}
			start := time.Now()
			cancel()
			var err error
			select {
			case err = <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("cancellation did not stop the report within 3 seconds")
			}
			if !errors.Is(err, context.Canceled) || time.Since(start) > 3*time.Second {
				t.Fatalf("cancellation did not finish promptly: %v after %v", err, time.Since(start))
			}
			if fixture == "hang-effort" && len(commands) != 2 {
				t.Fatalf("second report was not exercised: %d commands", len(commands))
			}
			if _, err := os.Stat(commands[0].Dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("canceled probe cwd remains: %v", err)
			}
		})
	}
}

func TestDescribeCatalogModelPreservesNativeAliasesAndUniqueDefault(t *testing.T) {
	for _, tc := range []struct {
		kind              Kind
		fixture, selected string
		want              string
	}{
		{KindCodex, "codex", "", "model-one"},
		{KindCodex, "codex", "model-two", "model-two"},
		{KindClaude, "claude", "", "default"},
		{KindClaude, "claude", "opus[1m]", "opus[1m]"},
	} {
		got, err := testModelLister(t, tc.fixture, nil).describe(context.Background(), testModelInstallation(tc.kind), tc.selected)
		if err != nil || got.ID != tc.want {
			t.Fatalf("%s %q: %+v %v", tc.kind, tc.selected, got, err)
		}
	}
	for _, catalog := range []ModelCatalog{
		{},
		{Models: []Model{{ID: "one"}}},
		{Models: []Model{{ID: "one", Default: true}, {ID: "two", Default: true}}},
	} {
		if _, err := selectCatalogModel(catalog, ""); !errors.Is(err, ErrModelDiscoveryUnavailable) {
			t.Fatalf("guessed default from %+v: %v", catalog, err)
		}
	}
	if _, err := selectCatalogModel(ModelCatalog{Models: []Model{{ID: "one", Default: true}}}, "missing"); !errors.Is(err, ErrModelDiscoveryUnavailable) {
		t.Fatalf("unknown explicit model inherited default: %v", err)
	}
}
