// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeCatalogCursorCLIIdentityWithoutOpeningStore(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "chats", "workspace-hash", nativeFileTestID, "store.db")
	raw := []byte("opaque native store, not a valid database")
	nativeFileWrite(t, path, raw)
	nativeFileWrite(t, path+"-wal", []byte("unreadable WAL"))
	archive, ref := nativeFileOpen(t, KindCursor, root)
	d, err := archive.DescribeSession(context.Background(), ref)
	if err != nil || d.Ref.ID != nativeFileTestID || d.Cwd != "" || d.Capabilities.ReadHistory || d.Capabilities.ResumeExact {
		t.Fatalf("descriptor=%+v err=%v", d, err)
	}
	// Main/child status and original CWD are in the opaque database. A
	// filename must not be promoted to a verified resumable main session.
	assertNativeHistoryUnsupported(t, archive, ref)
	unchanged, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(raw, unchanged) {
		t.Fatalf("source modified: %v", err)
	}
}

func TestNativeCatalogCursorIDEUnsupportedWithoutDatabase(t *testing.T) {
	root := t.TempDir()
	nativeFileWrite(t, filepath.Join(root, "state.vscdb"), []byte("not a database"))
	for _, format := range []string{"", "cursor-ide", "cursor-gui"} {
		archive, err := OpenNativeArchive(NativeArchiveOptions{Kind: KindCursorGUI, Root: root, Format: format})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := archive.ListSessions(context.Background(), NativeSessionListOptions{}); !errors.Is(err, ErrNotSupported) {
			t.Fatalf("IDE listing %q=%v", format, err)
		}
		assertNativeHistoryUnsupported(t, archive, NativeSessionRef{Kind: KindCursor, ID: nativeFileTestID})
	}
}

func TestNativeCatalogCursorDuplicateIdentityIsVisibleError(t *testing.T) {
	root := t.TempDir()
	for _, workspace := range []string{"one", "two"} {
		nativeFileWrite(t, filepath.Join(root, "chats", workspace, nativeFileTestID, "store.db"), []byte("native database"))
	}
	archive, err := OpenNativeArchive(NativeArchiveOptions{Kind: KindCursor, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := archive.ListSessions(context.Background(), NativeSessionListOptions{}); !errors.Is(err, ErrNativeArchiveIO) {
		t.Fatalf("ambiguous Cursor identity=%v", err)
	}
}

func TestNativeCatalogHistoryStubsDoNotNeedAnExistingSource(t *testing.T) {
	for _, kind := range []Kind{KindAgyCLI, KindAntigravity, KindCursor, KindCursorGUI} {
		archive, err := OpenNativeArchive(NativeArchiveOptions{Kind: kind, Root: filepath.Join(t.TempDir(), "absent")})
		if err != nil {
			t.Fatal(err)
		}
		assertNativeHistoryUnsupported(t, archive, NativeSessionRef{Kind: CanonicalNativeKind(kind), ID: nativeFileTestID})
	}
	// Claude and Codex transcripts are readable; a missing one is not found.
	for _, kind := range []Kind{KindClaude, KindCodex, KindCodexGUI} {
		archive, err := OpenNativeArchive(NativeArchiveOptions{Kind: kind, Root: filepath.Join(t.TempDir(), "absent")})
		if err != nil {
			t.Fatal(err)
		}
		ref := NativeSessionRef{Kind: CanonicalNativeKind(kind), ProfileID: archive.(*fileNativeArchive).options.ProfileID, ID: nativeFileTestID}
		if _, err := archive.ReadHistory(context.Background(), ref, NativeHistoryOptions{}); !errors.Is(err, ErrNativeSessionNotFound) {
			t.Fatalf("%s history=%v", kind, err)
		}
		if _, err := archive.ReadRecord(context.Background(), ref, "old-source-record", 0, 1024); !errors.Is(err, ErrInvalidHistoryCursor) {
			t.Fatalf("%s record=%v", kind, err)
		}
	}
}
