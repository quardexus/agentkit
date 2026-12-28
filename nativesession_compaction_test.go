// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"errors"
	"reflect"
	"testing"
)

func TestNativeCompactionPerKind(t *testing.T) {
	for kind, want := range map[Kind]NativeCompaction{
		KindClaude:   {Command: "/compact", Instructions: true},
		KindAgyCLI:   {Command: "/compact"},
		KindCursor:   {Command: "/summarize"},
		KindCodex:    {AppServer: true},
		KindCodexGUI: {AppServer: true},
	} {
		got, ok := NativeCompactionFor(kind)
		if !ok || got != want {
			t.Fatalf("%s: NativeCompactionFor() = %+v, %v; want %+v", kind, got, ok, want)
		}
	}
	for _, kind := range []Kind{KindAntigravity, KindCursorGUI, KindGemini, Kind("unknown")} {
		if _, ok := NativeCompactionFor(kind); ok {
			t.Fatalf("%s must not claim native compaction", kind)
		}
	}
	// The catalog advertises exactly the kinds that know how to compact.
	for _, definition := range DefaultCatalog().All() {
		_, compacts := NativeCompactionFor(definition.Kind)
		if definition.Capabilities.CanCompact != compacts {
			t.Fatalf("%s: CanCompact = %v, NativeCompactionFor = %v", definition.ID, definition.Capabilities.CanCompact, compacts)
		}
	}
}

// Print-mode CLIs run a slash command only as their argv prompt, so a
// compaction turn puts the command last, after the session addressing.
func TestTurnArgvPromptIsTheFinalArgvWord(t *testing.T) {
	for name, tc := range map[string]struct {
		opts TurnArgvOptions
		want []string
	}{
		"claude": {TurnArgvOptions{Kind: KindClaude, ResumeID: testClaudeID, Flags: testClaudeManaged, Prompt: "/compact keep the task"},
			join(testClaudeManaged, []string{"--resume", testClaudeID, "/compact keep the task"})},
		// Antigravity's -p takes the prompt as its value (agy 1.4.0 rejects
		// "-p --output-format"), so the prompt is attached to --print.
		"agy": {TurnArgvOptions{Kind: KindAgyCLI, ResumeID: testAgyID, Flags: []string{"--output-format", "stream-json"}, Prompt: "/compact"},
			[]string{"--output-format", "stream-json", "--conversation", testAgyID, "--print=/compact"}},
		"cursor": {TurnArgvOptions{Kind: KindCursor, ResumeID: testAgyID, Flags: testCursorFlags, Prompt: "/summarize"},
			join(testCursorFlags, []string{"--resume", testAgyID, "/summarize"})},
	} {
		got, err := TurnArgv(tc.opts)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s: TurnArgv() =\n%q\nwant\n%q", name, got, tc.want)
		}
	}
	for name, opts := range map[string]TurnArgvOptions{
		"codex reads stdin": {Kind: KindCodex, ResumeID: testCodexID, Flags: testCodexManaged, Prompt: "/compact"},
		"option-like":       {Kind: KindClaude, ResumeID: testClaudeID, Flags: testClaudeManaged, Prompt: "--resume"},
		"multi-line":        {Kind: KindClaude, ResumeID: testClaudeID, Flags: testClaudeManaged, Prompt: "/compact\nrm"},
		"agy second prompt": {Kind: KindAgyCLI, ResumeID: testAgyID, Flags: []string{"-p", "--output-format", "stream-json"}, Prompt: "/compact"},
		"agy attached -p":   {Kind: KindAgyCLI, ResumeID: testAgyID, Flags: []string{"--print=hi", "--output-format", "stream-json"}, Prompt: "/compact"},
	} {
		if _, err := TurnArgv(opts); !errors.Is(err, ErrInvalidNativeTurn) {
			t.Fatalf("%s: err = %v, want ErrInvalidNativeTurn", name, err)
		}
	}
}
