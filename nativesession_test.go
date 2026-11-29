// SPDX-License-Identifier: MIT
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

const (
	testClaudeID = "9b2f4c1e-7d3a-4f60-8e21-5a9c0b7d4e13"
	testCodexID  = "0199a6c2-5b7e-7c10-9d4f-3e2a1b0c9d8e"
	testAgyID    = "35f24ff6-0f13-489f-aee8-3ac0f306209b"
	testOtherID  = "7c4d2b1a-0e9f-4a8b-9c7d-6e5f4a3b2c1d"
)

// Flags as Multidex passes them today (inference/cli.go), per CLI and policy.
var (
	testClaudeOrdinary = []string{"-p", "--output-format", "stream-json", "--include-partial-messages", "--verbose", "--tools", "", "--permission-mode", "dontAsk"}
	testClaudeManaged  = append(slices.Clone(testClaudeOrdinary), "--safe-mode", "--strict-mcp-config", "--permission-prompts", "none", "--system-prompt-file", "/data/runtime/native-cli/claude/root.md")
	testCodexOrdinary  = []string{"--json", "-c", `sandbox_mode="read-only"`, "--skip-git-repo-check"}
	testCodexManaged   = append(slices.Clone(testCodexOrdinary), "-c", `model_instructions_file="/data/runtime/native-cli/codex/root.md"`, "--disable", "shell_tool", "--disable", "multi_agent")
	testAgyManaged     = []string{"--sandbox", "--disable-slash-commands", "--print-timeout", "24h", "--input-format", "stream-json", "--output-format", "stream-json", "--json-schema", "/data/runtime/native-cli/agy.schema/response-schema.json"}
	testAgyOrdinary    = []string{"--sandbox", "--dangerously-skip-permissions", "--disable-slash-commands", "--print-timeout", "24h", "--input-format", "stream-json", "--output-format=stream-json"}
)

func join(parts ...[]string) []string { return slices.Concat(parts...) }

func TestSupportsNativeSessions(t *testing.T) {
	for _, kind := range []Kind{KindClaude, KindCodex, KindAgyCLI, KindAGY, KindCursor} {
		if !SupportsNativeSessions(kind) {
			t.Fatalf("%q must support native sessions", kind)
		}
	}
	for _, kind := range []Kind{KindCodexGUI, KindAntigravity, KindCursorGUI, KindGemini, ""} {
		if SupportsNativeSessions(kind) {
			t.Fatalf("%q must not support native sessions", kind)
		}
	}
}

func TestNewNativeSessionIDPreallocatesOnlyClaude(t *testing.T) {
	seen := make(map[string]bool)
	for range 64 {
		id, ok := NewNativeSessionID(KindClaude)
		if !ok || ValidateNativeID(KindClaude, id) != nil || id[14] != '4' || !strings.ContainsRune("89ab", rune(id[19])) || seen[id] {
			t.Fatalf("NewNativeSessionID(claude) = %q, %v; want a fresh canonical UUIDv4", id, ok)
		}
		seen[id] = true
	}
	for _, kind := range []Kind{KindCodex, KindAgyCLI, KindCodexGUI, KindCursor, KindGemini, ""} {
		if id, ok := NewNativeSessionID(kind); ok || id != "" {
			t.Fatalf("NewNativeSessionID(%q) = %q, %v; the CLI assigns this id", kind, id, ok)
		}
	}
}

func TestValidateNativeIDIsAnArgvGuard(t *testing.T) {
	for _, kind := range []Kind{KindClaude, KindCodex, KindAgyCLI, KindCursor} {
		for _, id := range []string{testClaudeID, testCodexID, testAgyID} {
			if err := ValidateNativeID(kind, id); err != nil {
				t.Fatalf("ValidateNativeID(%s, %q) = %v", kind, id, err)
			}
		}
		for _, id := range []string{
			"", "-", "--help", "-c", "--continue", "--last", "multidex-thread",
			strings.ToUpper(testClaudeID), "{" + testClaudeID + "}", "urn:uuid:" + testClaudeID,
			strings.ReplaceAll(testClaudeID, "-", ""), testClaudeID[:35], testClaudeID + "0",
			" " + testClaudeID, testClaudeID + "\n", testClaudeID[:35] + "\x00", testClaudeID + " --continue",
			"9b2f4c1e-7d3a-4f60-8e21-5a9c0b7d4e1g", "9b2f4c1e_7d3a-4f60-8e21-5a9c0b7d4e13",
			"00000000-0000-0000-0000-000000000000",
		} {
			if err := ValidateNativeID(kind, id); !errors.Is(err, ErrInvalidNativeSessionID) {
				t.Fatalf("ValidateNativeID(%s, %q) = %v; want ErrInvalidNativeSessionID", kind, id, err)
			}
		}
	}
	for _, kind := range []Kind{KindCodexGUI, KindAntigravity, KindGemini, ""} {
		if err := ValidateNativeID(kind, testClaudeID); !errors.Is(err, ErrNotSupported) {
			t.Fatalf("ValidateNativeID(%q) = %v; want ErrNotSupported", kind, err)
		}
	}
}

func TestTurnArgvGolden(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts TurnArgvOptions
		want []string
	}{{
		name: "claude create ordinary",
		opts: TurnArgvOptions{Kind: KindClaude, NewID: testClaudeID, Flags: join(testClaudeOrdinary, []string{"-n", "Multidex 1a2b3c4d"})},
		want: join(testClaudeOrdinary, []string{"-n", "Multidex 1a2b3c4d", "--session-id", testClaudeID}),
	}, {
		name: "claude create managed",
		opts: TurnArgvOptions{Kind: KindClaude, NewID: testClaudeID, Model: "opus[1m]", Flags: join(testClaudeManaged, []string{"-n", "Multidex 1a2b3c4d"})},
		want: join(testClaudeManaged, []string{"-n", "Multidex 1a2b3c4d", "--model", "opus[1m]", "--session-id", testClaudeID}),
	}, {
		name: "claude resume managed",
		opts: TurnArgvOptions{Kind: KindClaude, ResumeID: testClaudeID, Model: "opus[1m]", Flags: testClaudeManaged},
		want: join(testClaudeManaged, []string{"--model", "opus[1m]", "--resume", testClaudeID}),
	}, {
		name: "codex create ordinary",
		opts: TurnArgvOptions{Kind: KindCodex, Model: "gpt-5.5", Flags: testCodexOrdinary},
		want: join([]string{"exec"}, testCodexOrdinary, []string{"--model", "gpt-5.5", "-"}),
	}, {
		name: "codex create managed",
		opts: TurnArgvOptions{Kind: KindCodex, Flags: testCodexManaged},
		want: join([]string{"exec"}, testCodexManaged, []string{"-"}),
	}, {
		name: "codex resume managed",
		opts: TurnArgvOptions{Kind: KindCodex, ResumeID: testCodexID, Model: "gpt-5.5", Flags: testCodexManaged},
		want: join([]string{"exec", "resume"}, testCodexManaged, []string{"--model", "gpt-5.5", testCodexID, "-"}),
	}, {
		name: "agy create managed",
		opts: TurnArgvOptions{Kind: KindAgyCLI, Model: "gemini-3.8-flash", Flags: testAgyManaged},
		want: join(testAgyManaged, []string{"--model", "gemini-3.8-flash"}),
	}, {
		name: "agy resume managed",
		opts: TurnArgvOptions{Kind: KindAgyCLI, ResumeID: testAgyID, Model: "gemini-3.8-flash", Flags: testAgyManaged},
		want: join(testAgyManaged, []string{"--model", "gemini-3.8-flash", "--conversation", testAgyID}),
	}, {
		name: "agy resume ordinary",
		opts: TurnArgvOptions{Kind: KindAGY, ResumeID: testAgyID, Flags: testAgyOrdinary},
		want: join(testAgyOrdinary, []string{"--conversation", testAgyID}),
	}} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := TurnArgv(tc.opts)
			if err != nil {
				t.Fatalf("TurnArgv() error = %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("TurnArgv() =\n%q\nwant\n%q", got, tc.want)
			}
		})
	}
}

func TestTurnArgvDoesNotAliasFlags(t *testing.T) {
	flags := make([]string, len(testAgyManaged), len(testAgyManaged)+8)
	copy(flags, testAgyManaged)
	argv, err := TurnArgv(TurnArgvOptions{Kind: KindAgyCLI, ResumeID: testAgyID, Model: "m", Flags: flags})
	if err != nil {
		t.Fatal(err)
	}
	argv[0] = "mutated"
	if flags[0] != testAgyManaged[0] || flags[:cap(flags)][len(flags)] != "" {
		t.Fatalf("TurnArgv wrote into the caller's Flags: %q", flags[:cap(flags)])
	}
}

// No flag that selects a session by recency, forks it, drops its persistence or
// duplicates TurnArgv's own addressing ever reaches argv, in any spelling.
func TestTurnArgvRejectsSessionSelectingFlags(t *testing.T) {
	for _, tc := range []struct {
		kind       Kind
		flags      []string
		newID      string
		resumeID   string
		everywhere []string
		resumeOnly []string
	}{{
		kind: KindClaude, flags: testClaudeManaged, newID: testClaudeID, resumeID: testClaudeID,
		everywhere: []string{
			"-c", "--continue", "--continue=true", "-pc", "-cp", "-r", "-r" + testOtherID, "-pr",
			"--resume", "--resume=" + testOtherID, "--session-id", "--session-id=" + testOtherID,
			"--fork-session", "--from-pr", "--from-pr=12", "--teleport", "--bg", "--background",
			"--no-session-persistence", "--model", "--model=opus", "--last", "--all", "--", "-",
		},
	}, {
		kind: KindCodex, flags: testCodexManaged, resumeID: testCodexID,
		everywhere: []string{
			"--last", "--all", "--continue", "--fork-session", "--ephemeral",
			"--model", "--model=gpt-5.5", "-m", "-mgpt-5.5", "exec", "resume", "fork", "review", "--", "-",
		},
		resumeOnly: []string{
			"-s", "-sread-only", "-s=read-only", "--sandbox", "--sandbox=read-only", "-C", "-C/tmp", "--cd", "--cd=/tmp",
			"--color", "--color=never", "--add-dir", "--add-dir=/tmp", "-p", "-pdefault", "--profile", "--oss",
			"--local-provider", "--approve-for-me", "--worktree",
		},
	}, {
		kind: KindAgyCLI, flags: testAgyManaged, resumeID: testAgyID,
		everywhere: []string{
			"-c", "--continue", "--continue=true", "-continue", "-cp", "-pc",
			"--conversation", "--conversation=" + testOtherID, "-conversation", "-conversation=" + testOtherID,
			"--model", "-model", "--model=m", "--last", "--all", "--fork-session", "--", "-",
		},
	}} {
		create := TurnArgvOptions{Kind: tc.kind, NewID: tc.newID}
		resume := TurnArgvOptions{Kind: tc.kind, ResumeID: tc.resumeID}
		for _, token := range tc.everywhere {
			for _, opts := range []TurnArgvOptions{create, resume} {
				opts.Flags = join(tc.flags, []string{token})
				if argv, err := TurnArgv(opts); !errors.Is(err, ErrInvalidNativeTurn) {
					t.Fatalf("%s %q (resume=%v): TurnArgv() = %q, %v; want ErrInvalidNativeTurn", tc.kind, token, opts.ResumeID != "", argv, err)
				}
			}
		}
		for _, token := range tc.resumeOnly {
			resume.Flags = join(tc.flags, []string{token})
			if argv, err := TurnArgv(resume); !errors.Is(err, ErrInvalidNativeTurn) {
				t.Fatalf("%s resume %q: TurnArgv() = %q, %v; want ErrInvalidNativeTurn", tc.kind, token, argv, err)
			}
			create.Flags = join(tc.flags, []string{token})
			if _, err := TurnArgv(create); err != nil {
				t.Fatalf("%s create %q is a valid exec option: %v", tc.kind, token, err)
			}
		}
	}
	// Codex's -c is --config, which both forms need; it never means --continue.
	if _, err := TurnArgv(TurnArgvOptions{Kind: KindCodex, ResumeID: testCodexID, Flags: join(testCodexOrdinary, []string{"-c", "approval_policy=\"never\"", "-cfoo=1"})}); err != nil {
		t.Fatalf("codex -c overrides must stay allowed: %v", err)
	}
}

func TestTurnArgvRejectsInvalidAddressing(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts TurnArgvOptions
		want error
	}{
		{"claude without id", TurnArgvOptions{Kind: KindClaude, Flags: testClaudeManaged}, ErrInvalidNativeTurn},
		{"both ids", TurnArgvOptions{Kind: KindClaude, NewID: testClaudeID, ResumeID: testOtherID, Flags: testClaudeManaged}, ErrInvalidNativeTurn},
		{"codex new id", TurnArgvOptions{Kind: KindCodex, NewID: testCodexID, Flags: testCodexOrdinary}, ErrInvalidNativeTurn},
		{"agy new id", TurnArgvOptions{Kind: KindAgyCLI, NewID: testAgyID, Flags: testAgyManaged}, ErrInvalidNativeTurn},
		{"claude flag as resume id", TurnArgvOptions{Kind: KindClaude, ResumeID: "--help", Flags: testClaudeManaged}, ErrInvalidNativeSessionID},
		{"claude flag as new id", TurnArgvOptions{Kind: KindClaude, NewID: "-c", Flags: testClaudeManaged}, ErrInvalidNativeSessionID},
		{"codex thread name", TurnArgvOptions{Kind: KindCodex, ResumeID: "multidex-thread", Flags: testCodexOrdinary}, ErrInvalidNativeSessionID},
		{"agy uppercase id", TurnArgvOptions{Kind: KindAgyCLI, ResumeID: strings.ToUpper(testAgyID), Flags: testAgyManaged}, ErrInvalidNativeSessionID},
		{"model as flag", TurnArgvOptions{Kind: KindCodex, Model: "--continue", Flags: testCodexOrdinary}, ErrInvalidNativeTurn},
		{"model with newline", TurnArgvOptions{Kind: KindAgyCLI, Model: "m\n--continue", Flags: testAgyManaged}, ErrInvalidNativeTurn},
		{"codex without json", TurnArgvOptions{Kind: KindCodex, ResumeID: testCodexID, Flags: []string{"--skip-git-repo-check"}}, ErrInvalidNativeTurn},
		{"agy without output format", TurnArgvOptions{Kind: KindAgyCLI, Flags: []string{"--sandbox"}}, ErrInvalidNativeTurn},
		{"agy json output", TurnArgvOptions{Kind: KindAgyCLI, Flags: []string{"--output-format", "json"}}, ErrInvalidNativeTurn},
		{"agy text output wins", TurnArgvOptions{Kind: KindAgyCLI, Flags: []string{"--output-format", "stream-json", "--output-format=text"}}, ErrInvalidNativeTurn},
		{"agy dangling output format", TurnArgvOptions{Kind: KindAgyCLI, Flags: []string{"--output-format"}}, ErrInvalidNativeTurn},
		{"codex gui", TurnArgvOptions{Kind: KindCodexGUI, Flags: testCodexOrdinary}, ErrNotSupported},
		{"gemini", TurnArgvOptions{Kind: KindGemini}, ErrNotSupported},
	} {
		if argv, err := TurnArgv(tc.opts); !errors.Is(err, tc.want) || argv != nil {
			t.Fatalf("%s: TurnArgv() = %q, %v; want %v", tc.name, argv, err, tc.want)
		}
	}
	if _, err := TurnArgv(TurnArgvOptions{Kind: KindAgyCLI, Flags: []string{"-output-format", "stream-json"}}); err != nil {
		t.Fatalf("agy single-dash output format: %v", err)
	}
}

type observerStep struct {
	line  string
	newID string // the id Observe reports as first seen on this line
}

func TestSessionObserverFixtures(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kind  Kind
		steps []observerStep
		want  []string
	}{{
		name: "codex thread.started only",
		kind: KindCodex,
		steps: []observerStep{
			{line: "Reading prompt from stdin..."},
			{line: `{"type":"thread.started","thread_id":"` + testCodexID + `"}`, newID: testCodexID},
			{line: `{"type":"turn.started"}`},
			{line: `{"type":"item.completed","item":{"id":"item_0","type":"collab_tool_call","sender_thread_id":"` + testOtherID + `","receiver_thread_ids":["` + testOtherID + `"]}}`},
			{line: `{"type":"item.completed","item":{"id":"item_1","type":"agent_message","text":"done"}}`},
			{line: `{"type":"turn.completed","usage":{"input_tokens":10,"cached_input_tokens":8,"output_tokens":2}}`},
		},
		want: []string{testCodexID},
	}, {
		name: "codex resume answered by another thread",
		kind: KindCodex,
		steps: []observerStep{
			{line: `{"type":"thread.started","thread_id":"` + testOtherID + `"}`, newID: testOtherID},
			{line: `{"type":"thread.started","thread_id":"` + strings.ToUpper(testOtherID) + `"}`},
		},
		want: []string{testOtherID},
	}, {
		name: "claude init, status and result",
		kind: KindClaude,
		steps: []observerStep{
			{line: `{"type":"system","subtype":"init","cwd":"/w","session_id":"` + testClaudeID + `","tools":[],"model":"opus","permissionMode":"dontAsk"}`, newID: testClaudeID},
			{line: `{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}},"session_id":"` + testClaudeID + `"}`},
			{line: `{"type":"system","subtype":"status","status":"compacting","session_id":"` + testClaudeID + `"}`},
			{line: `{"type":"result","subtype":"success","is_error":false,"result":"hi","session_id":"` + testClaudeID + `"}`},
		},
		want: []string{testClaudeID},
	}, {
		name: "claude result from a different session",
		kind: KindClaude,
		steps: []observerStep{
			{line: `{"type":"system","subtype":"init","session_id":"` + testClaudeID + `"}`, newID: testClaudeID},
			{line: `{"type":"result","subtype":"error_during_execution","is_error":true,"session_id":"` + testOtherID + `"}`, newID: testOtherID},
		},
		want: []string{testClaudeID, testOtherID},
	}, {
		// The shape of a live agy 1.2 stream-json run: top-level on init,
		// nested in step_update and result.
		name: "agy top-level and nested",
		kind: KindAgyCLI,
		steps: []observerStep{
			{line: `{"event":"init","conversation_id":"` + testAgyID + `","init":{"cwd":"/w","tools":["view_file"],"permission_mode":"request-review"}}`, newID: testAgyID},
			{line: `{"event":"step_update","step_update":{"conversation_id":"` + testAgyID + `","step_index":0,"state":"DONE","step_type":"user_input"}}`},
			{line: `{"event":"step_update","step_update":{"conversation_id":"` + testAgyID + `","step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"x"}}`},
			{line: `{"event":"result","result":{"conversation_id":"` + testAgyID + `","status":"SUCCESS","response":"x"}}`},
		},
		want: []string{testAgyID},
	}, {
		name: "agy nested only",
		kind: KindAgyCLI,
		steps: []observerStep{
			{line: `{"event":"init","init":{"permission_mode":"request-review"}}`},
			{line: `{"event":"step_update","step_update":{"conversation_id":"` + testAgyID + `","step_index":1,"state":"DONE","step_type":"unknown"}}`, newID: testAgyID},
		},
		want: []string{testAgyID},
	}, {
		name:  "agy top-level on a result",
		kind:  KindAgyCLI,
		steps: []observerStep{{line: `{"event":"result","conversation_id":"` + testAgyID + `","result":{"status":"SUCCESS"}}`, newID: testAgyID}},
		want:  []string{testAgyID},
	}, {
		name:  "agy error result carries an empty id",
		kind:  KindAgyCLI,
		steps: []observerStep{{line: `{"event":"result","result":{"conversation_id":"","status":"ERROR","response":"","error":"invalid model selection"}}`}},
	}, {
		// An unknown --conversation id silently starts a new conversation.
		name: "agy silent fallback reports the new id",
		kind: KindAgyCLI,
		steps: []observerStep{
			{line: `{"event":"init","conversation_id":"` + testOtherID + `","init":{}}`, newID: testOtherID},
			{line: `{"event":"result","result":{"conversation_id":"` + testOtherID + `","status":"SUCCESS"}}`},
		},
		want: []string{testOtherID},
	}, {
		name: "malformed and foreign lines",
		kind: KindAgyCLI,
		steps: []observerStep{
			{line: ""}, {line: "   "}, {line: "Conversation " + testAgyID + " not found, ignoring --conversation flag"},
			{line: `{"event":`}, {line: `["conversation_id"]`}, {line: `{"conversation_id":"` + testAgyID + `"}`},
			{line: `{"event":"result","result":"conversation_id"}`}, {line: `{"event":"result","result":null,"x":"conversation_id"}`},
			{line: `{"event":"init","conversation_id":42}`}, {line: `{"event":"init","conversation_id":null}`},
			{line: `{"event":7,"conversation_id":"` + testAgyID + `"}`},
		},
	}, {
		name:  "unsupported kind",
		kind:  KindCodexGUI,
		steps: []observerStep{{line: `{"type":"thread.started","thread_id":"` + testCodexID + `"}`}},
	}} {
		t.Run(tc.name, func(t *testing.T) {
			observer := NewSessionObserver(tc.kind)
			for index, step := range tc.steps {
				id, isNew := observer.Observe([]byte(step.line + "\r\n"))
				if id != step.newID || isNew != (step.newID != "") {
					t.Fatalf("line %d: Observe() = %q, %v; want %q", index, id, isNew, step.newID)
				}
			}
			if got := observer.IDs(); !slices.Equal(got, tc.want) {
				t.Fatalf("IDs() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSessionObserverBoundsAndCopies(t *testing.T) {
	observer := NewSessionObserver(KindCodex)
	huge := strings.Repeat("a", 4096)
	observer.Observe([]byte(`{"type":"thread.started","thread_id":"` + huge + `"}`))
	for index := range 20 {
		observer.Observe(fmt.Appendf(nil, `{"type":"thread.started","thread_id":"id-%d"}`, index))
	}
	ids := observer.IDs()
	if len(ids) != observedIDsLimit || ids[0] != huge[:observedIDLimit] {
		t.Fatalf("observer kept %d ids, first %d bytes", len(ids), len(ids[0]))
	}
	ids[0] = "mutated"
	if observer.IDs()[0] == "mutated" {
		t.Fatal("IDs() exposes the observer's own slice")
	}
	var nilObserver *SessionObserver
	if id, ok := nilObserver.Observe([]byte(`{"type":"thread.started","thread_id":"x"}`)); ok || id != "" || nilObserver.IDs() != nil {
		t.Fatal("a nil observer must observe nothing")
	}
}

func TestSessionObserverIsSafeForConcurrentUse(t *testing.T) {
	observer := NewSessionObserver(KindAgyCLI)
	line := []byte(`{"event":"step_update","step_update":{"conversation_id":"` + testAgyID + `"}}`)
	var group sync.WaitGroup
	reported := make(chan string, 64)
	for range 8 {
		group.Add(1)
		go func() {
			defer group.Done()
			for range 8 {
				if id, ok := observer.Observe(line); ok {
					reported <- id
				}
				_ = observer.IDs()
			}
		}()
	}
	group.Wait()
	close(reported)
	var got []string
	for id := range reported {
		got = append(got, id)
	}
	if !slices.Equal(got, []string{testAgyID}) || !slices.Equal(observer.IDs(), []string{testAgyID}) {
		t.Fatalf("concurrent observers reported %q, kept %q", got, observer.IDs())
	}
}

// Each id rule documents itself with an example frame; the rule, and the full
// observer, must read a canonical id from it.
func TestNativeIDRuleExamples(t *testing.T) {
	for kind, rules := range nativeIDRules {
		for _, rule := range rules {
			observer := NewSessionObserver(kind)
			id, ok := observer.Observe([]byte(rule.example))
			if !ok || ValidateNativeID(kind, id) != nil || rule.source == "" {
				t.Fatalf("%s rule %q: example yields %q, %v", kind, rule.key, id, ok)
			}
		}
	}
}

func TestClassifySessionFailure(t *testing.T) {
	for _, tc := range []struct {
		name       string
		kind       Kind
		diagnostic string
		observed   []string
		expected   string
		want       error
		reason     string
	}{
		{"claude unknown id", KindClaude, "No conversation found with session ID: " + testClaudeID, nil, testClaudeID, ErrNativeSessionUnavailable, "not_found"},
		{"claude load failure", KindClaude, "--resume session load failed (EACCES): permission denied", nil, testClaudeID, ErrNativeSessionUnavailable, "load_failed"},
		{"claude resume failure", KindClaude, "Failed to resume session " + testClaudeID, nil, testClaudeID, ErrNativeSessionUnavailable, "load_failed"},
		{"claude invalid id", KindClaude, "Error: Invalid session ID. Must be a valid UUID.", nil, testClaudeID, ErrNativeSessionUnavailable, "invalid_id"},
		{"claude id in use", KindClaude, "claude: exit status 1: Error: Session ID 45365523-40b8 is already in use.", nil, testClaudeID, ErrNativeSessionBusy, "in_use"},
		{"claude oauth port in use", KindClaude, "OAuth callback port 54545 is already in use", nil, testClaudeID, nil, ""},
		{"claude rate limit", KindClaude, `API Error: 429 {"type":"rate_limit_error"}`, []string{testClaudeID}, testClaudeID, nil, ""},
		{"unavailable beats busy", KindClaude, "Session ID " + testClaudeID + " is already in use.\nNo conversation found with session ID: " + testClaudeID, nil, testClaudeID, ErrNativeSessionUnavailable, "not_found"},
		{"codex missing rollout", KindCodex, "Error: thread/resume failed: no rollout found for thread id " + testCodexID, nil, testCodexID, ErrNativeSessionUnavailable, "not_found"},
		{"codex missing thread", KindCodex, "Error: thread not found: " + testCodexID, nil, testCodexID, ErrNativeSessionUnavailable, "not_found"},
		{"codex unrelated not-found", KindCodex, "thread section not found: s1", nil, testCodexID, nil, ""},
		{"codex stream error", KindCodex, "stream disconnected before completion", []string{testCodexID}, testCodexID, nil, ""},
		{"agy unknown id", KindAgyCLI, "Conversation " + testAgyID + " not found, ignoring --conversation flag", nil, testAgyID, ErrNativeSessionUnavailable, "not_found"},
		{"agy unknown id in print mode", KindAgyCLI, `warning: conversation "` + testAgyID + `" not found`, nil, testAgyID, ErrNativeSessionUnavailable, "not_found"},
		{"agy unrelated not-found", KindAgyCLI, `warning: model "gemini-x" not found`, []string{testAgyID}, testAgyID, nil, ""},
		{"agy open elsewhere", KindAgyCLI, "When you opened this conversation it was already open in another CLI instance on this machine.", []string{testAgyID}, testAgyID, ErrNativeSessionBusy, "open_elsewhere"},
		{"agy quota", KindAgyCLI, "Antigravity result ERROR: quota exhausted", []string{testAgyID}, testAgyID, nil, ""},
		{"same id", KindClaude, "", []string{testClaudeID, testClaudeID}, testClaudeID, nil, ""},
		{"same id other case", KindClaude, "", []string{strings.ToUpper(testClaudeID)}, testClaudeID, nil, ""},
		{"mismatch beats busy text", KindClaude, "Session ID " + testClaudeID + " is already in use.", []string{testOtherID}, testClaudeID, ErrNativeSessionUnavailable, "id_mismatch"},
		{"agy silent fallback", KindAgyCLI, "", []string{testOtherID}, testAgyID, ErrNativeSessionUnavailable, "id_mismatch"},
		{"codex resumed another thread", KindCodex, "", []string{testCodexID, testOtherID}, testCodexID, ErrNativeSessionUnavailable, "id_mismatch"},
		{"create reports one id", KindCodex, "", []string{testCodexID}, "", nil, ""},
		{"create reports two ids", KindAgyCLI, "", []string{testAgyID, testOtherID}, "", ErrNativeSessionUnavailable, "ambiguous_id"},
		{"empty ids", KindAgyCLI, "", []string{"", ""}, testAgyID, nil, ""},
		{"unsupported kind", KindGemini, "No conversation found with session ID: " + testClaudeID, []string{testOtherID}, testClaudeID, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ClassifySessionFailure(tc.kind, tc.diagnostic, tc.observed, tc.expected)
			if tc.want == nil {
				if err != nil {
					t.Fatalf("ClassifySessionFailure() = %v, want nil", err)
				}
				return
			}
			var failure *SessionFailure
			if !errors.Is(err, tc.want) || !errors.As(err, &failure) || failure.Kind != tc.kind || failure.Reason != tc.reason {
				t.Fatalf("ClassifySessionFailure() = %#v, want %v (%s)", err, tc.want, tc.reason)
			}
			for _, private := range []string{testClaudeID, testCodexID, testAgyID, testOtherID, "45365523", "EACCES"} {
				if strings.Contains(err.Error(), private) {
					t.Fatalf("classification echoes CLI output: %q", err.Error())
				}
			}
		})
	}
}

// Each failure rule documents itself with an example diagnostic, which must
// classify to that rule: a reordered or widened rule cannot shadow another.
func TestSessionFailureRuleExamples(t *testing.T) {
	for kind, rules := range sessionFailureRules {
		for _, rule := range rules {
			var failure *SessionFailure
			err := ClassifySessionFailure(kind, rule.example, nil, "")
			if !errors.As(err, &failure) || failure.Reason != rule.reason || !errors.Is(err, rule.err) || rule.source == "" {
				t.Fatalf("%s rule %q: example classifies as %v", kind, rule.pattern, err)
			}
		}
	}
}
