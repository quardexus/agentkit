// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

var testCursorFlags = []string{"-p", "--output-format", "stream-json"}

func TestCursorNativeAddressing(t *testing.T) {
	if !SupportsNativeSessions(KindCursor) {
		t.Fatal("Cursor must support exact native sessions")
	}
	for _, resume := range []string{"", testOtherID} {
		got, err := TurnArgv(TurnArgvOptions{Kind: KindCursor, ResumeID: resume, Model: "chosen-model", Flags: testCursorFlags})
		want := join(testCursorFlags, []string{"--model", "chosen-model"})
		if resume != "" {
			want = append(want, "--resume", resume)
		}
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("resume %q: %q, %v; want %q", resume, got, err, want)
		}
	}
	for _, id := range []string{"-1", "latest", "", "--continue", strings.ToUpper(testOtherID)} {
		if err := ValidateNativeID(KindCursor, id); !errors.Is(err, ErrInvalidNativeSessionID) {
			t.Fatalf("unsafe id %q: %v", id, err)
		}
	}
	for _, flag := range []string{"--resume", "--resume=-1", "--continue", "--last", "--all", "--fork-session", "--model=x", "resume", "ls", "create-chat", "--worktree", "-w", "--", "-"} {
		if _, err := TurnArgv(TurnArgvOptions{Kind: KindCursor, Flags: join(testCursorFlags, []string{flag})}); !errors.Is(err, ErrInvalidNativeTurn) {
			t.Fatalf("unsafe flag %q: %v", flag, err)
		}
	}
	for _, flags := range [][]string{nil, {"-p", "--output-format", "text"}, {"-p", "--output-format", "stream-json", "--output-format=json"}} {
		if _, err := TurnArgv(TurnArgvOptions{Kind: KindCursor, Flags: flags}); !errors.Is(err, ErrInvalidNativeTurn) {
			t.Fatalf("unobservable flags %q: %v", flags, err)
		}
	}
	if _, err := TurnArgv(TurnArgvOptions{Kind: KindCursor, NewID: testOtherID, Flags: testCursorFlags}); !errors.Is(err, ErrInvalidNativeTurn) {
		t.Fatalf("Cursor assigns its own id: %v", err)
	}
}

func TestCursorNativeIdentityAndFailure(t *testing.T) {
	observer := NewSessionObserver(KindCursor)
	for _, frameType := range []string{"system", "user", "assistant", "tool_call", "result"} {
		line := []byte(`{"type":"` + frameType + `","session_id":"` + testOtherID + `"}`)
		id, first := observer.Observe(line)
		if frameType == "system" && (!first || id != testOtherID) {
			t.Fatalf("init id not observed: %q, %v", id, first)
		}
	}
	observer.Observe([]byte(`{"type":"result","session_id":"` + testClaudeID + `"}`))
	if err := ClassifySessionFailure(KindCursor, "", observer.IDs(), testOtherID); !errors.Is(err, ErrNativeSessionUnavailable) {
		t.Fatalf("changed id was trusted: %v", err)
	}
	for _, diagnostic := range []string{"Chat not found", "Error: Chat not found: " + testOtherID} {
		if err := ClassifySessionFailure(KindCursor, diagnostic, nil, testOtherID); !errors.Is(err, ErrNativeSessionUnavailable) {
			t.Fatalf("unknown chat %q: %v", diagnostic, err)
		}
	}
	for _, diagnostic := range []string{"model not found", "Error: quota exhausted", "request failed with 404", "The response says Chat not found", "Error: Chat not found in documentation"} {
		if err := ClassifySessionFailure(KindCursor, diagnostic, nil, testOtherID); err != nil {
			t.Fatalf("unrelated failure classified: %q: %v", diagnostic, err)
		}
	}
}
