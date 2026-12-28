// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMetadataPagingSurvivesConcurrentNativeActivityAndRefreshesBeforeResume(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("%08d-1234-4234-8234-123456789abc", i)
		path := filepath.Join(root, "sessions", "rollout-"+id+".jsonl")
		nativeFileWrite(t, path, nativeFileJSON(t, map[string]any{"type": "session_meta", "payload": map[string]any{"id": id, "cwd": root}}))
		stamp := time.Unix(1700000000+int64(i), 0)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	archive, err := OpenNativeArchive(NativeArchiveOptions{Kind: KindCodex, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	first, err := archive.ListSessions(t.Context(), NativeSessionListOptions{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	old, err := archive.ListSessions(t.Context(), NativeSessionListOptions{Cursor: first.NextCursor, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	changed := old.Sessions[1].Ref
	path := filepath.Join(root, "sessions", "rollout-"+changed.ID+".jsonl")
	stamp := time.Unix(1800000000, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	old.Sessions[0].Title = "caller mutation"
	page, err := archive.ListSessions(t.Context(), NativeSessionListOptions{Cursor: first.NextCursor, Limit: 2})
	if err != nil || len(page.Sessions) != 2 || page.Sessions[1].Ref != changed || page.Sessions[0].Title == "caller mutation" {
		t.Fatalf("unstable page %+v %v", page, err)
	}
	fresh, err := archive.ListSessions(t.Context(), NativeSessionListOptions{Limit: 1})
	if err != nil || fresh.Sessions[0].Ref != changed {
		t.Fatalf("refresh stale %+v %v", fresh, err)
	}
	descriptor, err := archive.DescribeSession(t.Context(), changed)
	if err != nil || !descriptor.UpdatedAt.Equal(stamp) {
		t.Fatalf("resume metadata stale %+v %v", descriptor, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := archive.ListSessions(ctx, NativeSessionListOptions{Cursor: first.NextCursor}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	cache := &archive.(*fileNativeArchive).catalog
	cache.mu.Lock()
	for key, value := range cache.entries {
		value.created = time.Now().Add(-6 * time.Minute)
		cache.entries[key] = value
	}
	cache.mu.Unlock()
	if _, err := archive.ListSessions(t.Context(), NativeSessionListOptions{Cursor: first.NextCursor}); !errors.Is(err, ErrNativeHistoryChanged) {
		t.Fatalf("expired snapshot=%v", err)
	}
}
