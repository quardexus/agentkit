// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	claudeCopyEntry1 = "a0000000-0000-4000-8000-000000000001"
	claudeCopyEntry2 = "a0000000-0000-4000-8000-000000000002"
	claudeCopyEntry3 = "a0000000-0000-4000-8000-000000000003"
	claudeCopyEntry4 = "a0000000-0000-4000-8000-000000000004"
)

func claudeCopyPath(root, folder string) string {
	return filepath.Join(root, "projects", folder, nativeFileTestID+".jsonl")
}

func claudeCopyTitle(title string) map[string]any {
	return map[string]any{"type": "custom-title", "customTitle": title, "sessionId": nativeFileTestID}
}

func TestClaudeProjectFolderMatchesObservedNames(t *testing.T) {
	for cwd, want := range map[string]string{
		`D:\workspace`:                 "D--workspace",
		`\\192.0.2.20\share\workspace`: "--192-0-2-20-share-workspace",
		`C:\Users\alice\Desktop\app\runtime\native-cli\claude`: "C--Users-alice-Desktop-app-runtime-native-cli-claude",
		"/fixture/work": "-fixture-work",
	} {
		if got := claudeProjectFolder(cwd); got != want {
			t.Fatalf("claudeProjectFolder(%q)=%q, want %q", cwd, got, want)
		}
	}
}

// The same conversation stored under a drive-letter folder and a UNC alias:
// the CLI resumes the copy of its own workspace, which must hold every turn.
func TestNativeCatalogClaudeDuplicateResumesWorkspaceCopy(t *testing.T) {
	root := t.TempDir()
	home := claudeCopyPath(root, "-fixture-work")
	alias := claudeCopyPath(root, "--share-fixture-work")
	stale := claudeCopyPath(root, "--old-share-fixture-work")
	nativeFileWrite(t, stale, nativeFileJSON(t, nativeClaudeRecord(claudeCopyEntry1, "", "user")))
	nativeFileWrite(t, alias, nativeFileJSON(t,
		nativeClaudeRecord(claudeCopyEntry1, "", "user"),
		nativeClaudeRecord(claudeCopyEntry2, claudeCopyEntry1, "assistant"),
		claudeCopyTitle("renamed later")))
	nativeFileWrite(t, home, nativeFileJSON(t,
		nativeClaudeRecord(claudeCopyEntry1, "", "user"),
		nativeClaudeRecord(claudeCopyEntry2, claudeCopyEntry1, "assistant"),
		nativeClaudeRecord(claudeCopyEntry3, claudeCopyEntry2, "user"),
		claudeCopyTitle("renamed later")))
	// A title appended to the alias makes it the most recently written file.
	homeTime := time.Date(2026, 10, 17, 5, 37, 52, 0, time.UTC)
	for path, at := range map[string]time.Time{stale: homeTime.Add(-240 * time.Hour), home: homeTime, alias: homeTime.Add(time.Second)} {
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	archive, ref := nativeFileOpen(t, KindClaude, root)
	list, err := archive.ListSessions(context.Background(), NativeSessionListOptions{})
	if err != nil || len(list.Sessions) != 1 || !list.Sessions[0].Capabilities.ResumeExact || !list.Sessions[0].UpdatedAt.Equal(homeTime) {
		t.Fatalf("listed duplicate=%+v %v", list, err)
	}
	d, err := archive.DescribeSession(context.Background(), ref)
	if err != nil || !d.Capabilities.ResumeExact || d.Cwd != "/fixture/work" || !d.UpdatedAt.Equal(homeTime) {
		t.Fatalf("described duplicate=%+v %v", d, err)
	}
}

func TestNativeCatalogClaudeDuplicateRefusesUnprovenCopy(t *testing.T) {
	root := t.TempDir()
	home := claudeCopyPath(root, "-fixture-work")
	alias := claudeCopyPath(root, "--share-fixture-work")
	nativeFileWrite(t, home, nativeFileJSON(t,
		nativeClaudeRecord(claudeCopyEntry1, "", "user"),
		nativeClaudeRecord(claudeCopyEntry2, claudeCopyEntry1, "assistant")))
	// The alias continued on its own: resuming the home copy would drop entry 4.
	diverged := nativeClaudeRecord(claudeCopyEntry4, claudeCopyEntry1, "assistant")
	diverged["message"] = map[string]any{"content": strings.Repeat("newer turn ", 64)}
	nativeFileWrite(t, alias, nativeFileJSON(t, nativeClaudeRecord(claudeCopyEntry1, "", "user"), diverged))
	archive, ref := nativeFileOpen(t, KindClaude, root)
	list, err := archive.ListSessions(context.Background(), NativeSessionListOptions{})
	if err != nil || len(list.Sessions) != 1 || list.Sessions[0].Capabilities.ResumeExact {
		t.Fatalf("larger diverged copy listed=%+v %v", list, err)
	}
	if _, err := archive.DescribeSession(context.Background(), ref); !errors.Is(err, ErrNativeSessionAmbiguous) || errors.Is(err, ErrNativeArchiveIO) {
		t.Fatalf("diverged describe=%v", err)
	}
	// Without a copy in the workspace folder the CLI would not find the session.
	if err := os.Remove(home); err != nil {
		t.Fatal(err)
	}
	nativeFileWrite(t, claudeCopyPath(root, "--old-share-fixture-work"), nativeFileJSON(t, nativeClaudeRecord(claudeCopyEntry1, "", "user")))
	if _, err := archive.DescribeSession(context.Background(), ref); !errors.Is(err, ErrNativeSessionAmbiguous) {
		t.Fatalf("missing workspace copy=%v", err)
	}
	// A home copy whose records name another session is never resumed.
	foreign := nativeClaudeRecord(claudeCopyEntry1, "", "user")
	foreign["sessionId"] = "22345678-1234-4234-8234-123456789abc"
	nativeFileWrite(t, home, nativeFileJSON(t, foreign, diverged))
	if _, err := archive.DescribeSession(context.Background(), ref); !errors.Is(err, ErrNativeSessionAmbiguous) {
		t.Fatalf("foreign workspace copy=%v", err)
	}
}

func TestClaudeLastEntryIDSpansWindowsAndSkipsMetadata(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "last.jsonl")
	large := nativeClaudeRecord(claudeCopyEntry3, claudeCopyEntry2, "assistant")
	large["message"] = map[string]any{"content": strings.Repeat("x", 600<<10)}
	nativeFileWrite(t, path, nativeFileJSON(t,
		nativeClaudeRecord(claudeCopyEntry2, claudeCopyEntry1, "user"),
		large,
		map[string]any{"type": "summary", "leafUuid": claudeCopyEntry1},
		claudeCopyTitle("title"),
		map[string]any{"type": "queue-operation", "operation": "dequeue"}))
	if id, known, err := claudeLastEntryID(context.Background(), path); err != nil || !known || id != claudeCopyEntry3 {
		t.Fatalf("last entry=%q known=%v %v", id, known, err)
	}
	metadataOnly := filepath.Join(root, "metadata.jsonl")
	nativeFileWrite(t, metadataOnly, nativeFileJSON(t, claudeCopyTitle("title")))
	if id, known, err := claudeLastEntryID(context.Background(), metadataOnly); err != nil || !known || id != "" {
		t.Fatalf("metadata-only last entry=%q known=%v %v", id, known, err)
	}
}

func TestClaudeContainsEntriesAcrossReadBoundary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "copy.jsonl")
	needle := `"uuid":"` + claudeCopyEntry2 + `"`
	// Place the needle across the first 1 MiB read.
	raw := []byte(strings.Repeat("x", (1<<20)-len(needle)/2) + needle + "\n")
	nativeFileWrite(t, path, raw)
	if ok, err := claudeContainsEntries(context.Background(), path, []string{claudeCopyEntry2}); err != nil || !ok {
		t.Fatalf("straddling match=%v %v", ok, err)
	}
	if ok, err := claudeContainsEntries(context.Background(), path, []string{claudeCopyEntry2, claudeCopyEntry4}); err != nil || ok {
		t.Fatalf("missing entry=%v %v", ok, err)
	}
}
