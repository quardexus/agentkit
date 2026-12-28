// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const nativeFileTestID = "12345678-1234-4234-8234-123456789abc"

func nativeFileWrite(t *testing.T, path string, raw []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func nativeFileJSON(t *testing.T, records ...any) []byte {
	t.Helper()
	var raw []byte
	for _, record := range records {
		b, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		raw = append(raw, b...)
		raw = append(raw, '\n')
	}
	return raw
}

func nativeFileOpen(t *testing.T, kind Kind, root string) (NativeArchive, NativeSessionRef) {
	t.Helper()
	archive, err := OpenNativeArchive(NativeArchiveOptions{Kind: kind, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	page, err := archive.ListSessions(context.Background(), NativeSessionListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Sessions) != 1 {
		t.Fatalf("sessions=%d, want 1", len(page.Sessions))
	}
	return archive, page.Sessions[0].Ref
}

func nativeClaudeRecord(id, parent, kind string) map[string]any {
	return map[string]any{"uuid": id, "parentUuid": parent, "type": kind, "sessionId": nativeFileTestID, "cwd": "/fixture/work", "timestamp": "2026-10-02T10:00:00Z", "message": map[string]any{"content": kind + " " + id}}
}

func TestNativeCatalogCodexMetadataWithoutTranscript(t *testing.T) {
	root := t.TempDir()
	workspace := t.TempDir()
	path := filepath.Join(root, "sessions", "2026", "10", "03", "rollout-"+nativeFileTestID+".jsonl")
	meta := nativeFileJSON(t, map[string]any{"type": "session_meta", "payload": map[string]any{"id": nativeFileTestID, "cwd": workspace, "model": "fixture-model", "timestamp": "2026-10-03T12:00:00Z"}})
	// The catalog must not parse a native message body, even if it is huge or
	// belongs to a new provider format that the host cannot understand.
	raw := append(meta, bytes.Repeat([]byte{0xff}, 2<<20)...)
	nativeFileWrite(t, path, raw)
	archive, ref := nativeFileOpen(t, KindCodex, root)
	d, err := archive.DescribeSession(context.Background(), ref)
	if err != nil || d.Cwd != workspace || d.Model != "fixture-model" || d.CreatedAt.IsZero() || !d.Capabilities.ResumeExact || !d.Capabilities.ReadHistory {
		t.Fatalf("descriptor=%+v err=%v", d, err)
	}
	// History is read only on request; an unreadable tail stays addressable
	// and marks the snapshot partial instead of failing the session.
	page, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{})
	if err != nil || len(page.Items) != 2 || page.Snapshot.Coverage.State != NativeHistoryPartial {
		t.Fatalf("history=%+v err=%v", page, err)
	}
	unchanged, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(unchanged, raw) {
		t.Fatalf("catalog modified source: %v", err)
	}
}

func assertNativeHistoryUnsupported(t *testing.T, archive NativeArchive, ref NativeSessionRef) {
	t.Helper()
	if _, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("history=%v", err)
	}
	if _, err := archive.ReadRecord(context.Background(), ref, "old-source-record", 0, 1024); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("record=%v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := archive.ReadHistory(ctx, ref, NativeHistoryOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("history cancellation=%v", err)
	}
	if _, err := archive.ReadRecord(ctx, ref, "old-source-record", 0, 1024); !errors.Is(err, context.Canceled) {
		t.Fatalf("record cancellation=%v", err)
	}
}

func TestNativeCatalogAgyDoesNotReadDatabasesOrTranscripts(t *testing.T) {
	root := t.TempDir()
	ids := []string{nativeFileTestID, "22345678-1234-4234-8234-123456789abc", "32345678-1234-4234-8234-123456789abc"}
	files := map[string][]byte{
		filepath.Join(root, "conversations", ids[0]+".db"):                                         []byte("not a SQLite database"),
		filepath.Join(root, "conversations", ids[0]+".db-wal"):                                     []byte("unreadable WAL format"),
		filepath.Join(root, "conversations", ids[1]+".pb"):                                         []byte("encrypted native session"),
		filepath.Join(root, "brain", ids[2], ".system_generated", "logs", "transcript_full.jsonl"): []byte("not JSONL"),
		filepath.Join(root, "conversation_summaries.db"):                                           []byte("not a summary database"),
	}
	for path, raw := range files {
		nativeFileWrite(t, path, raw)
	}
	archive, err := OpenNativeArchive(NativeArchiveOptions{Kind: KindAgyCLI, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	page, err := archive.ListSessions(context.Background(), NativeSessionListOptions{})
	if err != nil || len(page.Sessions) != 3 {
		t.Fatalf("catalog=%+v err=%v", page, err)
	}
	for _, listed := range page.Sessions {
		d, err := archive.DescribeSession(context.Background(), listed.Ref)
		wantResume := d.Ref.ID != ids[2]
		if err != nil || d.Cwd != "" || d.Title != "" || d.Capabilities.ReadHistory || d.Capabilities.ResumeExact != wantResume {
			t.Fatalf("descriptor=%+v err=%v", d, err)
		}
		assertNativeHistoryUnsupported(t, archive, d.Ref)
	}
	for path, raw := range files {
		unchanged, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(unchanged, raw) {
			t.Fatalf("modified native file %s: %v", path, err)
		}
	}
}

func TestNativeArchiveListPaginationIdentityAndDefaults(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("%08d-1234-4234-8234-123456789abc", i)
		path := filepath.Join(root, "sessions", "rollout-"+id+".jsonl")
		nativeFileWrite(t, path, nativeFileJSON(t, map[string]any{"type": "session_meta", "payload": map[string]any{"id": id}}))
		stamp := time.Unix(1700000000+int64(i), 0)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	archive, err := OpenNativeArchive(NativeArchiveOptions{Kind: KindCodex, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	page, err := archive.ListSessions(context.Background(), NativeSessionListOptions{Limit: 1})
	if err != nil || len(page.Sessions) != 1 || page.NextCursor == "" {
		t.Fatalf("first list=%+v %v", page, err)
	}
	next, err := archive.ListSessions(context.Background(), NativeSessionListOptions{Limit: 2, Cursor: page.NextCursor})
	if err != nil || len(next.Sessions) != 2 || next.NextCursor != "" {
		t.Fatalf("next list=%+v %v", next, err)
	}
	if _, err := archive.ListSessions(context.Background(), NativeSessionListOptions{Cursor: page.NextCursor, IncludeSubagents: true}); !errors.Is(err, ErrInvalidHistoryCursor) {
		t.Fatalf("wrong list scope=%v", err)
	}
	t.Setenv("CODEX_HOME", root)
	cli, err := OpenNativeArchive(NativeArchiveOptions{Kind: KindCodex})
	if err != nil {
		t.Fatal(err)
	}
	gui, err := OpenNativeArchive(NativeArchiveOptions{Kind: KindCodexGUI})
	if err != nil {
		t.Fatal(err)
	}
	cliList, _ := cli.ListSessions(context.Background(), NativeSessionListOptions{})
	guiList, _ := gui.ListSessions(context.Background(), NativeSessionListOptions{})
	if cliList.Sessions[0].Ref != guiList.Sessions[0].Ref {
		t.Fatal("CLI and GUI same physical store got different identities")
	}
	options, err := DefaultNativeArchiveOptions(Installation{Kind: KindAntigravity})
	if err != nil || len(options) != 2 || !strings.HasSuffix(options[0].Root, "antigravity") || !strings.HasSuffix(options[1].Root, "antigravity-ide") {
		t.Fatalf("GUI stores=%+v %v", options, err)
	}
	options, err = DefaultNativeArchiveOptions(Installation{Kind: KindAgyCLI})
	if err != nil || !strings.HasSuffix(options[0].Root, "antigravity-cli") {
		t.Fatalf("CLI store=%+v %v", options, err)
	}
	for _, bad := range []NativeArchiveOptions{{Kind: KindClaude, Root: "relative"}, {Kind: KindClaude, Root: root, ProfileID: "bad\nprofile"}} {
		if _, err := OpenNativeArchive(bad); !errors.Is(err, ErrInvalidNativeArchive) {
			t.Fatalf("invalid options=%+v %v", bad, err)
		}
	}
}

func TestNativeCatalogIdentityMismatchAndAmbiguityStayVisible(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "sessions", "rollout-"+nativeFileTestID+".jsonl")
	nativeFileWrite(t, path, nativeFileJSON(t, map[string]any{"type": "session_meta", "payload": map[string]any{"id": "22345678-1234-4234-8234-123456789abc"}}))
	archive, ref := nativeFileOpen(t, KindCodex, root)
	d, err := archive.DescribeSession(context.Background(), ref)
	if err != nil || d.Capabilities.ResumeExact || d.Capabilities.ReadHistory {
		t.Fatalf("mismatch descriptor=%+v %v", d, err)
	}
	nativeFileWrite(t, filepath.Join(root, "archived_sessions", "rollout-duplicate-"+nativeFileTestID+".jsonl"), nativeFileJSON(t, map[string]any{"type": "session_meta", "payload": map[string]any{"id": nativeFileTestID}}))
	list, err := archive.ListSessions(context.Background(), NativeSessionListOptions{})
	if err != nil || len(list.Sessions) != 1 || list.Sessions[0].Capabilities.ResumeExact || list.Sessions[0].Capabilities.ReadHistory {
		t.Fatalf("ambiguous list=%+v %v", list, err)
	}
	if _, err := archive.DescribeSession(context.Background(), ref); !errors.Is(err, ErrNativeSessionAmbiguous) {
		t.Fatalf("ambiguous describe=%v", err)
	}
	ref.ProfileID = "other-profile"
	if _, err := archive.DescribeSession(context.Background(), ref); !errors.Is(err, ErrNativeSessionNotFound) {
		t.Fatalf("foreign profile=%v", err)
	}
}

func TestNativeCatalogCancellationAndInvalidCursor(t *testing.T) {
	root := t.TempDir()
	nativeFileWrite(t, filepath.Join(root, "conversations", nativeFileTestID+".db"), []byte("native store"))
	archive, ref := nativeFileOpen(t, KindAgyCLI, root)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := archive.ListSessions(ctx, NativeSessionListOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("list cancellation=%v", err)
	}
	if _, err := archive.DescribeSession(ctx, ref); !errors.Is(err, context.Canceled) {
		t.Fatalf("describe cancellation=%v", err)
	}
	for _, options := range []NativeSessionListOptions{{Limit: -1}, {Limit: 201}, {Cursor: "not a cursor"}} {
		if _, err := archive.ListSessions(context.Background(), options); !errors.Is(err, ErrInvalidHistoryCursor) {
			t.Fatalf("invalid list options %+v: %v", options, err)
		}
	}
}

func TestNativeCatalogRejectsOutsideStoreSymlink(t *testing.T) {
	outside := t.TempDir()
	source := filepath.Join(outside, "native.db")
	nativeFileWrite(t, source, []byte("external file"))
	root := t.TempDir()
	target := filepath.Join(root, "conversations", nativeFileTestID+".db")
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(source, target); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	archive, err := OpenNativeArchive(NativeArchiveOptions{Kind: KindAgyCLI, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := archive.ListSessions(context.Background(), NativeSessionListOptions{}); !errors.Is(err, ErrNativeArchiveIO) {
		t.Fatalf("outside symlink=%v", err)
	}
}
