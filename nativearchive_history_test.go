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
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func nativeHistoryIDs(page NativeHistoryPage) []string {
	ids := make([]string, len(page.Items))
	for i := range page.Items {
		ids[i] = page.Items[i].ID
	}
	return ids
}

func TestNativeHistoryClaudeBranchesAndCompaction(t *testing.T) {
	root := t.TempDir()
	records := []any{nativeClaudeRecord("u0", "", "user"), nativeClaudeRecord("a0", "u0", "assistant"), nativeClaudeRecord("ua", "a0", "user"), nativeClaudeRecord("aa", "ua", "assistant"), nativeClaudeRecord("ub", "a0", "user"), nativeClaudeRecord("ab", "ub", "assistant"), nativeClaudeRecord("attachment", "ab", "attachment"), nativeClaudeRecord("progress", "attachment", "progress")}
	side := nativeClaudeRecord("side", "a0", "assistant")
	side["isSidechain"] = true
	records = append(records, side)
	path := filepath.Join(root, "projects", "project", nativeFileTestID+".jsonl")
	nativeFileWrite(t, path, nativeFileJSON(t, records...))
	archive, ref := nativeFileOpen(t, KindClaude, root)
	page, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{View: NativeHistoryResumeBranch})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"u0", "a0", "ub", "ab"}; !reflect.DeepEqual(nativeHistoryIDs(page), want) {
		t.Fatalf("main chain=%v want=%v", nativeHistoryIDs(page), want)
	}
	if page.Snapshot.LeafID != "ab" || page.Snapshot.Coverage.State != NativeHistoryComplete {
		t.Fatalf("snapshot=%+v", page.Snapshot)
	}
	if b := page.Items[0].Blocks[0]; b.Type != "text" || b.Text != "user u0" {
		t.Fatalf("message block=%+v", b)
	}
	fork, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{View: NativeHistoryResumeBranch, LeafID: "aa"})
	if err != nil || !reflect.DeepEqual(nativeHistoryIDs(fork), []string{"u0", "a0", "ua", "aa"}) {
		t.Fatalf("fork=%v err=%v", nativeHistoryIDs(fork), err)
	}
	all, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{})
	if err != nil || len(all.Items) != len(records) || all.Version != "1.0" {
		t.Fatalf("all=%d err=%v", len(all.Items), err)
	}
	if !all.Items[8].Sidechain || all.Items[6].Blocks[0].Type != "file" {
		t.Fatal("sidechain/attachment semantics lost")
	}
	if _, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{View: NativeHistoryResumeBranch, LeafID: "absent"}); !errors.Is(err, ErrInvalidHistoryCursor) {
		t.Fatalf("missing leaf=%v", err)
	}
	compact := nativeClaudeRecord("compact", "", "system")
	compact["subtype"] = "compact_boundary"
	compact["logicalParentUuid"] = "ab"
	compact["compactMetadata"] = map[string]any{"trigger": "auto"}
	records = append(records, compact, nativeClaudeRecord("uc", "compact", "user"), nativeClaudeRecord("ac", "uc", "assistant"))
	nativeFileWrite(t, path, nativeFileJSON(t, records...))
	page, err = archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{View: NativeHistoryResumeBranch})
	if err != nil || !reflect.DeepEqual(nativeHistoryIDs(page), []string{"compact", "uc", "ac"}) {
		t.Fatalf("compacted chain=%v err=%v", nativeHistoryIDs(page), err)
	}
	if page.Items[0].LogicalParentID != "ab" || page.Items[0].Blocks[0].Type != "compaction" {
		t.Fatal("compaction boundary lost")
	}
	all, err = archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{})
	if err != nil || len(all.Items) != len(records) {
		t.Fatal("compaction erased retained archive")
	}
}

func TestNativeHistoryClaudeSubagentAndRevisions(t *testing.T) {
	root := t.TempDir()
	parent := filepath.Join(root, "projects", "project", nativeFileTestID+".jsonl")
	draft := nativeClaudeRecord("a", "u", "assistant")
	draft["message"] = map[string]any{"content": "draft"}
	final := nativeClaudeRecord("a", "u", "assistant")
	final["message"] = map[string]any{"content": "final"}
	nativeFileWrite(t, parent, nativeFileJSON(t, nativeClaudeRecord("u", "", "user"), draft, final))
	child := nativeClaudeRecord("child", "", "assistant")
	child["isSidechain"] = true
	nativeFileWrite(t, filepath.Join(root, "projects", "project", nativeFileTestID, "subagents", "agent-worker7.jsonl"), nativeFileJSON(t, child))
	archive, ref := nativeFileOpen(t, KindClaude, root)
	all, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if all.Items[1].ID == all.Items[2].ID || all.Items[1].NativeID != "a" || all.Items[1].Role != "metadata" {
		t.Fatalf("revision identities=%+v", all.Items)
	}
	page, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{View: NativeHistoryResumeBranch})
	if err != nil || !reflect.DeepEqual(nativeHistoryIDs(page), []string{"u", "a"}) || page.Items[1].Blocks[0].Text != "final" {
		t.Fatalf("last revision=%v err=%v", nativeHistoryIDs(page), err)
	}
	list, err := archive.ListSessions(context.Background(), NativeSessionListOptions{IncludeSubagents: true})
	if err != nil || len(list.Sessions) != 2 {
		t.Fatalf("children=%+v err=%v", list, err)
	}
	for _, d := range list.Sessions {
		if d.Ref.SubagentID == "" {
			continue
		}
		page, err = archive.ReadHistory(context.Background(), d.Ref, NativeHistoryOptions{View: NativeHistoryResumeBranch})
		if err != nil || !reflect.DeepEqual(nativeHistoryIDs(page), []string{"child"}) {
			t.Fatalf("child chain=%v err=%v", nativeHistoryIDs(page), err)
		}
	}
}

func TestNativeHistoryClaudeBrokenParentCoverage(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		records      []any
	}{
		{"missing", "missing_parent", []any{nativeClaudeRecord("a", "gone", "assistant")}},
		{"cycle", "parent_cycle", []any{nativeClaudeRecord("a", "b", "user"), nativeClaudeRecord("b", "a", "assistant")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			nativeFileWrite(t, filepath.Join(root, "projects", "project", nativeFileTestID+".jsonl"), nativeFileJSON(t, tc.records...))
			archive, ref := nativeFileOpen(t, KindClaude, root)
			page, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{})
			if err != nil || page.Snapshot.Coverage.State != NativeHistoryPartial || !slices.Contains(page.Snapshot.Coverage.Reasons, tc.reason) {
				t.Fatalf("coverage=%+v err=%v", page.Snapshot.Coverage, err)
			}
		})
	}
}

func TestNativeHistoryCodexPagedTypedAndUnknown(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "sessions", "2026", "10", "02", "rollout-2026-10-02-"+nativeFileTestID+".jsonl")
	records := []any{map[string]any{"type": "session_meta", "payload": map[string]any{"id": nativeFileTestID, "cwd": "/fixture/codex", "timestamp": "2026-10-02T10:00:00Z"}}}
	for i := 0; i < 320; i++ {
		records = append(records, map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "id": fmt.Sprint(i), "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": fmt.Sprintf("entry %d", i)}}}})
	}
	records = append(records,
		map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call", "name": "read_file", "call_id": "call1", "arguments": "{\"path\":\"fixture.txt\"}"}},
		map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call_output", "call_id": "call1", "output": "fixture output"}},
		map[string]any{"type": "response_item", "payload": map[string]any{"type": "reasoning", "summary": []any{map[string]any{"type": "summary_text", "text": "retained reasoning"}}, "encrypted_content": "opaque"}},
		map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_image", "image_url": "data:image/png;base64,AA=="}}}},
		map[string]any{"type": "event_msg", "payload": map[string]any{"type": "agent_message", "message": "mirror"}},
		map[string]any{"type": "future_variant", "payload": map[string]any{"nested": []any{1, "raw retained"}}},
	)
	raw := nativeFileJSON(t, records...)
	nativeFileWrite(t, path, raw)
	before, _ := os.Stat(path)
	archive, ref := nativeFileOpen(t, KindCodexGUI, root)
	if ref.Kind != KindCodex {
		t.Fatalf("kind=%s", ref.Kind)
	}
	var items []NativeHistoryItem
	cursor := ""
	snapshot := ""
	for n := 0; n < 100; n++ {
		page, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{Limit: 13, MaxBytes: 8192, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		if page.Snapshot.Coverage.State != NativeHistoryComplete || len(page.Items) > 13 {
			t.Fatalf("page=%+v", page.Snapshot)
		}
		encoded, _ := json.Marshal(page)
		if len(encoded) > 8192 {
			t.Fatalf("page bytes=%d exceeds requested maximum", len(encoded))
		}
		if snapshot != "" && snapshot != page.Snapshot.ID {
			t.Fatal("snapshot changed during stable paging")
		}
		snapshot = page.Snapshot.ID
		items = append(items, page.Items...)
		cursor = page.NextCursor
		if cursor == "" {
			break
		}
	}
	if cursor != "" || len(items) != len(records) {
		t.Fatalf("retained=%d want=%d next=%q", len(items), len(records), cursor)
	}
	for i, item := range items {
		if item.Ordinal != int64(i) {
			t.Fatalf("ordinal %d=%d", i, item.Ordinal)
		}
	}
	if b := items[321].Blocks[0]; b.Type != "tool_call" || b.Tool != "read_file" || b.CallID != "call1" || len(b.Input) == 0 {
		t.Fatalf("call=%+v", b)
	}
	if b := items[322].Blocks[0]; b.Type != "tool_result" || b.CallID != "call1" || string(b.Output) != `"fixture output"` || items[322].Role != "tool" {
		t.Fatalf("result=%+v", b)
	}
	if b := items[323].Blocks[0]; b.Type != "reasoning" || b.Text != "retained reasoning" {
		t.Fatalf("reasoning=%+v", b)
	}
	if b := items[324].Blocks[0]; b.Type != "image" || b.URL == "" {
		t.Fatalf("image=%+v", b)
	}
	if items[325].Role != "metadata" || items[326].Blocks[0].Type != "unknown" || !bytes.Contains(items[326].Blocks[0].Raw, []byte("raw retained")) {
		t.Fatal("unknown record or event mirror semantics lost")
	}
	if _, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{View: NativeHistoryResumeBranch}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("codex resume branch=%v", err)
	}
	got, _ := os.ReadFile(path)
	after, _ := os.Stat(path)
	if !bytes.Equal(got, raw) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("read operations changed native file")
	}
	ref.ProfileID = "other-profile"
	if _, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{}); !errors.Is(err, ErrNativeSessionNotFound) {
		t.Fatalf("foreign profile=%v", err)
	}
}

func TestNativeHistoryLargeTextWindowsAndRaw(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "projects", "project", nativeFileTestID+".jsonl")
	want := strings.Repeat("Пример 😀 \\\"\n", 1600)
	record := nativeClaudeRecord("a", "", "assistant")
	record["message"] = map[string]any{"content": []any{map[string]any{"type": "text", "text": want}}}
	raw := nativeFileJSON(t, record)
	nativeFileWrite(t, path, raw)
	archive, ref := nativeFileOpen(t, KindClaude, root)
	page, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{MaxBytes: 4096})
	if err != nil {
		t.Fatal(err)
	}
	block := page.Items[0].Blocks[0]
	if block.Type != "text" || block.TextRef == "" || block.Text != "" || block.Truncated {
		t.Fatalf("paged block=%+v", block)
	}
	var got strings.Builder
	var offset int64
	for {
		window, err := archive.ReadRecord(context.Background(), ref, block.TextRef, offset, 4093)
		if err != nil || window.Unit != "bytes" || window.TotalBytes != int64(len(want)) || !utf8.ValidString(window.Text) {
			t.Fatalf("text window=%+v err=%v", window, err)
		}
		got.WriteString(window.Text)
		if !window.EOF && window.NextOffset <= offset {
			t.Fatal("non-progressing text cursor")
		}
		offset = window.NextOffset
		if window.EOF {
			break
		}
	}
	if got.String() != want {
		t.Fatal("decoded text windows lost bytes")
	}
	if _, err := archive.ReadRecord(context.Background(), ref, block.TextRef, 1, 20); !errors.Is(err, ErrInvalidHistoryCursor) {
		t.Fatalf("inside rune=%v", err)
	}
	var restored []byte
	offset = 0
	for {
		p, err := archive.ReadRecord(context.Background(), ref, page.Items[0].RawRef, offset, 997)
		if err != nil {
			t.Fatal(err)
		}
		restored = append(restored, p.Data...)
		offset = p.NextOffset
		if p.EOF {
			break
		}
	}
	if !bytes.Equal(restored, raw) {
		t.Fatal("raw record windows changed escaping or line endings")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := archive.ReadRecord(ctx, ref, block.TextRef, 0, 4096); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel=%v", err)
	}
}

func TestNativeHistoryTextWindowsSplitOnRunes(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "projects", "project", nativeFileTestID+".jsonl")
	encoded := `"😀\uD800a\b\f\n\r\t\/\\\"é"`
	raw := []byte(`{"type":"assistant","uuid":"a","message":{"content":[{"type":"text","text":` + encoded + `}]}}` + "\n")
	var want string
	if err := json.Unmarshal([]byte(encoded), &want); err != nil {
		t.Fatal(err)
	}
	nativeFileWrite(t, path, raw)
	archive, ref := nativeFileOpen(t, KindClaude, root)
	page, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{MaxBytes: 4096})
	if err != nil {
		t.Fatal(err)
	}
	cursor, err := decodeArchiveCursor(page.Items[0].RawRef)
	if err != nil {
		t.Fatal(err)
	}
	cursor.Path = []string{"message", "content", "0", "text"}
	var got strings.Builder
	var offset int64
	for {
		p, err := archive.ReadRecord(context.Background(), ref, encodeArchiveCursor(cursor), offset, 1)
		if err != nil {
			t.Fatal(err)
		}
		got.WriteString(p.Text)
		offset = p.NextOffset
		if p.EOF {
			break
		}
	}
	if got.String() != want {
		t.Fatalf("decoded=%q want=%q", got.String(), want)
	}
	cursor.Path = []string{"message", "content", "7", "text"}
	if _, err := archive.ReadRecord(context.Background(), ref, encodeArchiveCursor(cursor), 0, 10); !errors.Is(err, ErrInvalidHistoryCursor) {
		t.Fatalf("missing path=%v", err)
	}
}

func TestNativeHistoryOversizedAndMalformedRemainReadable(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "projects", "project", nativeFileTestID+".jsonl")
	large := []byte(`{"type":"future","body":"` + strings.Repeat("x", nativeArchiveMetadataLimit) + `"}` + "\n")
	malformed := []byte("{\"unfinished\":")
	raw := append(append([]byte(nil), large...), malformed...)
	nativeFileWrite(t, path, raw)
	archive, ref := nativeFileOpen(t, KindClaude, root)
	page, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{MaxBytes: 4096})
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("items=%d err=%v", len(page.Items), err)
	}
	for _, reason := range []string{"oversized_record_metadata", "malformed_record", "unterminated_record"} {
		if !slices.Contains(page.Snapshot.Coverage.Reasons, reason) {
			t.Fatalf("missing reason %s in %+v", reason, page.Snapshot.Coverage)
		}
	}
	p, err := archive.ReadRecord(context.Background(), ref, page.Items[0].RawRef, int64(len(large)-10), 10)
	if err != nil || !p.EOF || !bytes.Equal(p.Data, large[len(large)-10:]) {
		t.Fatalf("large tail=%+v err=%v", p, err)
	}
	p, err = archive.ReadRecord(context.Background(), ref, page.Items[1].RawRef, 0, 1024)
	if err != nil || !bytes.Equal(p.Data, malformed) {
		t.Fatalf("malformed raw=%+v err=%v", p, err)
	}
}

// Both CLIs append to a live transcript. A cursor pins the extent it was
// issued for, so paging survives new turns; a rewritten prefix does not.
func TestNativeHistoryCursorSurvivesAppendNotRewrite(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "projects", "project", nativeFileTestID+".jsonl")
	raw := nativeFileJSON(t, nativeClaudeRecord("u", "", "user"), nativeClaudeRecord("a", "u", "assistant"))
	nativeFileWrite(t, path, raw)
	archive, ref := nativeFileOpen(t, KindClaude, root)
	first, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{Limit: 1})
	if err != nil || first.NextCursor == "" {
		t.Fatalf("first=%+v %v", first, err)
	}
	for _, opts := range []NativeHistoryOptions{{Cursor: "bad"}, {Cursor: first.NextCursor, View: NativeHistoryResumeBranch}, {Limit: -1}, {MaxBytes: 1}, {View: "unknown"}, {LeafID: "u"}} {
		if _, err := archive.ReadHistory(context.Background(), ref, opts); !errors.Is(err, ErrInvalidHistoryCursor) {
			t.Fatalf("options=%+v err=%v", opts, err)
		}
	}
	other := ref
	other.ID = "22345678-1234-4234-8234-123456789abc"
	if _, err := archive.ReadRecord(context.Background(), other, first.Items[0].RawRef, 0, 100); !errors.Is(err, ErrInvalidHistoryCursor) {
		t.Fatalf("cross-session ref=%v", err)
	}
	appended := append(append([]byte(nil), raw...), nativeFileJSON(t, nativeClaudeRecord("next", "a", "user"))...)
	nativeFileWrite(t, path, appended)
	second, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{Cursor: first.NextCursor})
	if err != nil || !reflect.DeepEqual(nativeHistoryIDs(second), []string{"a"}) || second.NextCursor != "" || second.Snapshot.ID != first.Snapshot.ID {
		t.Fatalf("continued=%v next=%q err=%v", nativeHistoryIDs(second), second.NextCursor, err)
	}
	if p, err := archive.ReadRecord(context.Background(), ref, first.Items[0].RawRef, 0, 1<<16); err != nil || !bytes.Contains(p.Data, []byte(`"uuid":"u"`)) {
		t.Fatalf("pinned raw=%+v err=%v", p, err)
	}
	fresh, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{})
	if err != nil || len(fresh.Items) != 3 || fresh.Snapshot.ID == first.Snapshot.ID {
		t.Fatalf("fresh=%+v %v", fresh, err)
	}
	// A same-size rewrite that keeps the modification time, as a coarse
	// filesystem clock does for writes within one tick (seen on Linux runners).
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	rewritten := bytes.Replace(appended, []byte(`"uuid":"u"`), []byte(`"uuid":"x"`), 1)
	nativeFileWrite(t, path, rewritten)
	if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{Cursor: first.NextCursor}); !errors.Is(err, ErrNativeHistoryChanged) {
		t.Fatalf("rewritten history=%v", err)
	}
	if _, err := archive.ReadRecord(context.Background(), ref, first.Items[0].RawRef, 0, 100); !errors.Is(err, ErrNativeHistoryChanged) {
		t.Fatalf("rewritten raw=%v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := archive.ReadHistory(ctx, ref, NativeHistoryOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("read cancel=%v", err)
	}
}

func TestNativeHistoryReadsTheResumableClaudeCopy(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "work")
	home := filepath.Join(root, "projects", claudeProjectFolder(workspace), nativeFileTestID+".jsonl")
	stray := filepath.Join(root, "projects", "elsewhere", nativeFileTestID+".jsonl")
	turn := func(id, parent, kind string) map[string]any {
		record := nativeClaudeRecord(id, parent, kind)
		record["cwd"] = workspace
		return record
	}
	older := []any{turn("11111111-1111-4111-8111-111111111111", "", "user")}
	newer := append(older, turn("22222222-2222-4222-8222-222222222222", "11111111-1111-4111-8111-111111111111", "assistant"))
	nativeFileWrite(t, stray, nativeFileJSON(t, older...))
	nativeFileWrite(t, home, nativeFileJSON(t, newer...))
	archive, ref := nativeFileOpen(t, KindClaude, root)
	page, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{})
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("home copy=%v err=%v", nativeHistoryIDs(page), err)
	}
	nativeFileWrite(t, stray, nativeFileJSON(t, append(newer, turn("33333333-3333-4333-8333-333333333333", "22222222-2222-4222-8222-222222222222", "user"))...))
	if _, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{}); !errors.Is(err, ErrNativeSessionAmbiguous) {
		t.Fatalf("diverged copies=%v", err)
	}
}

func TestNativeHistoryCodexCompactionKeepsReplacementHistory(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "sessions", "rollout-"+nativeFileTestID+".jsonl")
	nativeFileWrite(t, path, nativeFileJSON(t,
		map[string]any{"type": "session_meta", "payload": map[string]any{"id": nativeFileTestID}},
		map[string]any{"type": "compacted", "payload": map[string]any{"message": "", "replacement_history": []any{map[string]any{"type": "message", "role": "user"}}}},
	))
	archive, ref := nativeFileOpen(t, KindCodex, root)
	page, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{})
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("items=%d err=%v", len(page.Items), err)
	}
	if b := page.Items[1].Blocks[0]; b.Type != "compaction" || !bytes.Contains(b.Raw, []byte("replacement_history")) {
		t.Fatalf("compaction=%+v", b)
	}
}
