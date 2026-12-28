// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package acp_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quardexus/agentkit"
	"github.com/quardexus/agentkit/acp"
	"github.com/quardexus/agentkit/acp/acptest"
)

func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_ACP_MOCK") != "1" {
		return
	}
	if err := acptest.ServeMockAgentStdio(os.Stdin, os.Stdout); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func mockOptions(t *testing.T, extraEnv map[string]string, policy acp.Policy) acp.Options {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"GO_WANT_ACP_MOCK": "1"}
	for k, v := range extraEnv {
		env[k] = v
	}
	return acp.Options{
		Command:          exe,
		Args:             []string{"-test.run=^TestHelperProcess$"},
		Env:              env,
		Cwd:              t.TempDir(),
		Policy:           policy,
		HandshakeTimeout: 5 * time.Second,
	}
}

func TestACPFullTurnResumeReseedAndCancel(t *testing.T) {
	opts := mockOptions(t, nil, acp.Policy{})
	client, err := acp.Start(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	var deltas, thoughts strings.Builder
	var dispatched bool
	out, err := client.RunTurn(context.Background(), acp.TurnOptions{
		Cwd:       opts.Cwd,
		Model:     "mock-model-b",
		Effort:    "high",
		Prompt:    []acp.ContentBlock{{Type: "text", Text: "ping"}},
		OnDelta:   func(s string) { deltas.WriteString(s) },
		OnThought: func(s string) { thoughts.WriteString(s) },
		OnDispatch: func() error {
			dispatched = true
			return nil
		},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !dispatched || out.InputNotSent {
		t.Fatalf("expected dispatched turn: %+v", out)
	}
	if out.Text != "echo(mock-model-b/high): ping" || deltas.String() != out.Text {
		t.Fatalf("unexpected text=%q deltas=%q", out.Text, deltas.String())
	}
	if thoughts.String() != "thinking..." || out.Usage == nil || out.Usage.Used != 42 {
		t.Fatalf("unexpected thought=%q usage=%+v", thoughts.String(), out.Usage)
	}

	// Probe models without sending a prompt.
	catalog, err := acp.ProbeModels(context.Background(), opts)
	if err != nil || len(catalog.Models) != 2 {
		t.Fatalf("ProbeModels=%+v err=%v", catalog, err)
	}

	// Reseed on -32002 resource_not_found.
	reseedOpts := mockOptions(t, map[string]string{"ACPTEST_UNKNOWN_SESSION": "1"}, acp.Policy{})
	c2, err := acp.Start(context.Background(), reseedOpts)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	out2, err := c2.RunTurn(context.Background(), acp.TurnOptions{
		SessionID: "missing-session",
		Cwd:       reseedOpts.Cwd,
		Prompt:    []acp.ContentBlock{{Type: "text", Text: "hi"}},
	}, true)
	if err != nil || !out2.Reseeded || out2.SessionID == "missing-session" {
		t.Fatalf("reseed=%+v err=%v", out2, err)
	}

	// Auth required (-32000) maps to typed ErrAuthRequired and proves InputNotSent.
	authOpts := mockOptions(t, map[string]string{"ACPTEST_REQUIRE_AUTH": "1"}, acp.Policy{})
	c3, err := acp.Start(context.Background(), authOpts)
	if err != nil {
		t.Fatal(err)
	}
	defer c3.Close()
	out3, err := c3.RunTurn(context.Background(), acp.TurnOptions{
		Cwd:    authOpts.Cwd,
		Prompt: []acp.ContentBlock{{Type: "text", Text: "hi"}},
	}, false)
	if !errors.Is(err, acp.ErrAuthRequired) || !out3.InputNotSent {
		t.Fatalf("auth err=%v out=%+v", err, out3)
	}

	// Cancellation sends session/cancel and ends promptly.
	cancelOpts := mockOptions(t, map[string]string{"ACPTEST_SLEEP_MS": "5000"}, acp.Policy{})
	c4, err := acp.Start(context.Background(), cancelOpts)
	if err != nil {
		t.Fatal(err)
	}
	defer c4.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	_, err = c4.RunTurn(ctx, acp.TurnOptions{
		Cwd:    cancelOpts.Cwd,
		Prompt: []acp.ContentBlock{{Type: "text", Text: "slow"}},
	}, false)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
}

func TestACPPermissionsWorkspaceBoundsAndBYOK(t *testing.T) {
	// NoTools denies write permissions and fs/write_text_file.
	dir := t.TempDir()
	opts := mockOptions(t, map[string]string{
		"ACPTEST_REQUEST_PERMISSION": "1",
		"ACPTEST_WRITE_FILE":         filepath.Join(dir, "blocked.txt"),
	}, acp.Policy{WorkspaceDir: dir, NoTools: true})
	c, err := acp.Start(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	out, err := c.RunTurn(context.Background(), acp.TurnOptions{
		Cwd:    dir,
		Prompt: []acp.ContentBlock{{Type: "text", Text: "test"}},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Text, `"optionId":"reject"`) {
		t.Fatalf("expected reject permission outcome, got %q", out.Text)
	}
	if _, err := os.Stat(filepath.Join(dir, "blocked.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("blocked.txt should not exist, err=%v", err)
	}

	// Workspace boundary blocks traversal outside workspace.
	outside := filepath.Join(t.TempDir(), "escape.txt")
	optsEsc := mockOptions(t, map[string]string{
		"ACPTEST_WRITE_FILE": outside,
	}, acp.Policy{WorkspaceDir: dir})
	cEsc, err := acp.Start(context.Background(), optsEsc)
	if err != nil {
		t.Fatal(err)
	}
	defer cEsc.Close()
	if _, err := cEsc.RunTurn(context.Background(), acp.TurnOptions{
		Cwd:    dir,
		Prompt: []acp.ContentBlock{{Type: "text", Text: "escape"}},
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(outside); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("outside file must not be created: %v", err)
	}

	// Level 2 BYOK mock LLM round-trip.
	llm := acptest.NewMockLLMServer("byok-verified")
	defer llm.Close()
	byokOpts := mockOptions(t, map[string]string{"ACPTEST_LLM_URL": llm.URL}, acp.Policy{WorkspaceDir: dir})
	cByok, err := acp.Start(context.Background(), byokOpts)
	if err != nil {
		t.Fatal(err)
	}
	defer cByok.Close()
	outByok, err := cByok.RunTurn(context.Background(), acp.TurnOptions{
		Cwd:    dir,
		Prompt: []acp.ContentBlock{{Type: "text", Text: "ask"}},
	}, false)
	if err != nil || outByok.Text != "byok-verified" {
		t.Fatalf("BYOK out=%+v err=%v", outByok, err)
	}
}

func TestACPMCPServersModeAndPolymorphicUpdates(t *testing.T) {
	dir := t.TempDir()
	opts := mockOptions(t, map[string]string{
		"ACPTEST_EMIT_RICH": "1",
		"ACPTEST_ECHO_MCP":  "1",
		"ACPTEST_ECHO_MODE": "1",
	}, acp.Policy{WorkspaceDir: dir})
	opts.MCPServers = []acp.MCPServer{{
		Name:    "multigen",
		Command: "multigen",
		Args:    []string{"mcp-bridge"},
		Env:     []acp.EnvVar{{Name: "MULTIGEN_SESSION_ID", Value: "s-1"}},
	}}
	c, err := acp.Start(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	var sawPlan, sawDiff, sawMode bool
	var thoughtEv agentkit.Event
	out, err := c.RunTurn(context.Background(), acp.TurnOptions{
		Cwd:    dir,
		Mode:   "plan",
		Prompt: []acp.ContentBlock{{Type: "text", Text: "make a diff"}},
		OnToolCall: func(u acp.SessionUpdate) {
			if len(u.ToolContent) == 1 && u.ToolContent[0].Type == "diff" && u.ToolContent[0].Path == "main.go" {
				sawDiff = true
				ev, ok := acp.ConvertEvent("opencode", "s-1", u)
				if !ok || !strings.Contains(string(ev.Payload), `"oldText":"old"`) {
					t.Errorf("expected diff payload in ConvertEvent, got ok=%v payload=%s", ok, string(ev.Payload))
				}
			}
		},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if out.Modes == nil || len(out.Modes.AvailableModes) != 3 {
		t.Fatalf("expected available modes, got %+v", out.Modes)
	}
	if !strings.Contains(out.Text, `"name":"multigen"`) {
		t.Fatalf("expected mcpServers echoed, got %q", out.Text)
	}
	if !strings.Contains(out.Text, "[mode:plan]") {
		t.Fatalf("expected mode=plan echoed, got %q", out.Text)
	}
	if !sawDiff {
		t.Fatal("expected polymorphic tool_call_update diff content")
	}

	// Verify ConvertEvent for plan, thought, usage, and mode update.
	planEv, ok := acp.ConvertEvent("opencode", "s-1", acp.SessionUpdate{
		SessionUpdate: "plan",
		Entries:       json.RawMessage(`[{"content":"Step 1","status":"completed"}]`),
	})
	sawPlan = ok && planEv.Kind == agentkit.EvPlan && strings.Contains(string(planEv.Payload), "Step 1")
	thoughtEv, ok = acp.ConvertEvent("opencode", "s-1", acp.SessionUpdate{
		SessionUpdate: "agent_thought_chunk",
		Content:       &acp.ContentBlock{Type: "text", Text: "hmm"},
	})
	modeEv, modeOK := acp.ConvertEvent("opencode", "s-1", acp.SessionUpdate{
		SessionUpdate: "current_mode_update",
		CurrentModeID: "plan",
	})
	sawMode = modeOK && modeEv.Kind == agentkit.EvSessionState && strings.Contains(string(modeEv.Payload), `"currentModeId":"plan"`)
	if !sawPlan || !ok || thoughtEv.Kind != agentkit.EvThought || !sawMode {
		t.Fatalf("ConvertEvent failed: sawPlan=%v thought=%+v sawMode=%v", sawPlan, thoughtEv, sawMode)
	}
}
