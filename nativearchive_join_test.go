// SPDX-License-Identifier: MIT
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
