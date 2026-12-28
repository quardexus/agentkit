// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeArchiveJoinProfilesAndAliases(t *testing.T) {
	var archives []NativeArchive
	var roots []string
	for range 2 {
		root := t.TempDir()
		roots = append(roots, root)
		nativeFileWrite(t, filepath.Join(root, "conversations", nativeFileTestID+".db"), []byte("native database"))
		archive, err := OpenNativeArchive(NativeArchiveOptions{Kind: KindAgyCLI, Root: root})
		if err != nil {
			t.Fatal(err)
		}
		archives = append(archives, archive)
	}
	// A second transport over the same physical store must not duplicate it.
	alias, err := OpenNativeArchive(NativeArchiveOptions{Kind: KindAntigravity, Root: roots[0]})
	if err != nil {
		t.Fatal(err)
	}
	archives = append(archives, alias)
	joined, err := JoinNativeArchives(archives)
	if err != nil {
		t.Fatal(err)
	}
	first, err := joined.ListSessions(context.Background(), NativeSessionListOptions{Limit: 1})
	if err != nil || len(first.Sessions) != 1 || first.NextCursor == "" {
		t.Fatalf("first=%+v %v", first, err)
	}
	second, err := joined.ListSessions(context.Background(), NativeSessionListOptions{Limit: 1, Cursor: first.NextCursor})
	if err != nil || len(second.Sessions) != 1 || second.NextCursor != "" {
		t.Fatalf("second=%+v %v", second, err)
	}
	if first.Sessions[0].Ref.ProfileID == second.Sessions[0].Ref.ProfileID || first.Sessions[0].Ref.ID != second.Sessions[0].Ref.ID {
		t.Fatal("native ID was not scoped to its store")
	}
	for _, listed := range append(first.Sessions, second.Sessions...) {
		d, err := joined.DescribeSession(context.Background(), listed.Ref)
		if err != nil || !sameNativeDescriptor(d, listed) {
			t.Fatalf("routed descriptor=%+v err=%v", d, err)
		}
		assertNativeHistoryUnsupported(t, joined, d.Ref)
	}
	ref := first.Sessions[0].Ref
	ref.ProfileID = "unconfigured"
	if _, err := joined.DescribeSession(context.Background(), ref); !errors.Is(err, ErrNativeSessionNotFound) {
		t.Fatalf("unknown profile=%v", err)
	}
	stamp := time.Unix(1800000000, 0)
	if err := os.Chtimes(filepath.Join(roots[0], "conversations", nativeFileTestID+".db"), stamp, stamp); err != nil {
		t.Fatal(err)
	}
	stable, err := joined.ListSessions(context.Background(), NativeSessionListOptions{Cursor: first.NextCursor})
	if err != nil || len(stable.Sessions) != 1 || !sameNativeDescriptor(stable.Sessions[0], second.Sessions[0]) {
		t.Fatalf("joined catalog lost its paging snapshot=%+v %v", stable, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := joined.ListSessions(ctx, NativeSessionListOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("joined cancel=%v", err)
	}
}

func TestNativeArchiveJoinDelegatesHistoryAndRecord(t *testing.T) {
	claudeRoot := t.TempDir()
	claudeFile := filepath.Join(claudeRoot, "projects", "proj", nativeFileTestID+".jsonl")
	nativeFileWrite(t, claudeFile, []byte(
		`{"type":"user","uuid":"u1","timestamp":"2026-01-01T00:00:00Z","cwd":"`+filepath.ToSlash(claudeRoot)+`","sessionId":"`+nativeFileTestID+`","message":{"role":"user","content":"hello from claude"}}`+"\n",
	))
	claudeArchive, err := OpenNativeArchive(NativeArchiveOptions{Kind: KindClaude, Root: claudeRoot})
	if err != nil {
		t.Fatal(err)
	}
	codexRoot := t.TempDir()
	codexID := "22222222-2222-4222-8222-222222222222"
	codexFile := filepath.Join(codexRoot, "sessions", "rollout-"+codexID+".jsonl")
	nativeFileWrite(t, codexFile, []byte(
		`{"type":"session_meta","timestamp":"2026-01-01T00:00:00Z","payload":{"id":"`+codexID+`","cwd":"`+filepath.ToSlash(codexRoot)+`"}}`+"\n"+
			`{"type":"response_item","timestamp":"2026-01-01T00:00:01Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hello from codex"}]}}`+"\n",
	))
	codexArchive, err := OpenNativeArchive(NativeArchiveOptions{Kind: KindCodex, Root: codexRoot})
	if err != nil {
		t.Fatal(err)
	}
	joined, err := JoinNativeArchives([]NativeArchive{claudeArchive, codexArchive})
	if err != nil {
		t.Fatal(err)
	}
	page, err := joined.ListSessions(context.Background(), NativeSessionListOptions{Limit: 10})
	if err != nil || len(page.Sessions) != 2 {
		t.Fatalf("list=%+v err=%v", page, err)
	}
	for _, d := range page.Sessions {
		history, err := joined.ReadHistory(context.Background(), d.Ref, NativeHistoryOptions{Limit: 10})
		if err != nil || len(history.Items) == 0 {
			t.Fatalf("ReadHistory(%+v) = %+v, err=%v", d.Ref, history, err)
		}
		if len(history.Items[0].Blocks) > 0 && history.Items[0].Blocks[0].RawRef != "" {
			rec, err := joined.ReadRecord(context.Background(), d.Ref, history.Items[0].Blocks[0].RawRef, 0, 1024)
			if err != nil || rec.Text == "" {
				t.Fatalf("ReadRecord(%+v) = %+v, err=%v", d.Ref, rec, err)
			}
		}
	}
	unknown := NativeSessionRef{Kind: KindClaude, ProfileID: "missing", ID: nativeFileTestID}
	if _, err := joined.ReadHistory(context.Background(), unknown, NativeHistoryOptions{}); !errors.Is(err, ErrNativeSessionNotFound) {
		t.Fatalf("unknown ReadHistory = %v", err)
	}
	if _, err := joined.ReadRecord(context.Background(), unknown, "ref", 0, 64); !errors.Is(err, ErrNativeSessionNotFound) {
		t.Fatalf("unknown ReadRecord = %v", err)
	}
}

func TestNativeArchiveJoinRejectsConflictingProfiles(t *testing.T) {
	var archives []NativeArchive
	for _, model := range []string{"model-a", "model-b"} {
		root := t.TempDir()
		nativeFileWrite(t, filepath.Join(root, "sessions", "rollout-"+nativeFileTestID+".jsonl"), nativeFileJSON(t, map[string]any{"type": "session_meta", "payload": map[string]any{"id": nativeFileTestID, "model": model}}))
		archive, err := OpenNativeArchive(NativeArchiveOptions{Kind: KindCodex, Root: root, ProfileID: "invalid-shared-profile"})
		if err != nil {
			t.Fatal(err)
		}
		archives = append(archives, archive)
	}
	joined, err := JoinNativeArchives(archives)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := joined.ListSessions(context.Background(), NativeSessionListOptions{}); !errors.Is(err, ErrNativeArchiveIO) {
		t.Fatalf("conflicting list=%v", err)
	}
	ref := NativeSessionRef{Kind: KindCodex, ProfileID: "invalid-shared-profile", ID: nativeFileTestID}
	if _, err := joined.DescribeSession(context.Background(), ref); !errors.Is(err, ErrNativeArchiveIO) {
		t.Fatalf("conflicting descriptor=%v", err)
	}
	if _, err := JoinNativeArchives([]NativeArchive{nil}); !errors.Is(err, ErrInvalidNativeArchive) {
		t.Fatalf("nil archive=%v", err)
	}
}
