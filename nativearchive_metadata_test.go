// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func nativeMetadataURI(path string) string {
	path = filepath.ToSlash(path)
	if len(path) > 1 && path[1] == ':' {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func TestNativeArchiveClaudeWorkspaceAfterServiceSnapshot(t *testing.T) {
	root := t.TempDir()
	workspace := t.TempDir()
	service := map[string]any{"type": "file-history-snapshot", "data": strings.Repeat("x", 80<<10)}
	user := nativeClaudeRecord("u", "", "user")
	user["cwd"] = workspace
	assistant := nativeClaudeRecord("a", "u", "assistant")
	assistant["cwd"] = workspace
	assistant["message"] = map[string]any{"model": "fixture-model", "content": "fixture response"}
	title := map[string]any{"type": "custom-title", "sessionId": nativeFileTestID, "customTitle": "Explicit title"}
	nativeFileWrite(t, filepath.Join(root, "projects", "untrusted-encoded-path", nativeFileTestID+".jsonl"), nativeFileJSON(t, service, user, assistant, title))
	archive, ref := nativeFileOpen(t, KindClaude, root)
	d, err := archive.DescribeSession(context.Background(), ref)
	if err != nil || d.Cwd != workspace || d.Model != "fixture-model" || d.Title != "Explicit title" {
		t.Fatalf("metadata=%+v err=%v", d, err)
	}
}

func nativeMetadataPB(field int, data []byte) []byte {
	var result []byte
	result = binary.AppendUvarint(result, uint64(field<<3|2))
	result = binary.AppendUvarint(result, uint64(len(data)))
	return append(result, data...)
}

func TestNativeArchiveAgyGUIProtoWorkspace(t *testing.T) {
	root := t.TempDir()
	workspace := t.TempDir()
	nativeFileWrite(t, filepath.Join(root, "brain", nativeFileTestID, ".system_generated", "logs", "transcript_full.jsonl"), []byte("{}\n"))
	summary := append(nativeMetadataPB(1, []byte("Native GUI title")), nativeMetadataPB(9, nativeMetadataPB(1, []byte(nativeMetadataURI(workspace))))...)
	entry := append(nativeMetadataPB(1, []byte(nativeFileTestID)), nativeMetadataPB(2, summary)...)
	path := filepath.Join(root, "agyhub_summaries_proto.pb")
	raw := nativeMetadataPB(1, entry)
	nativeFileWrite(t, path, raw)
	archive, ref := nativeFileOpen(t, KindAntigravity, root)
	d, err := archive.DescribeSession(context.Background(), ref)
	if err != nil || d.Cwd != workspace || d.Title != "Native GUI title" {
		t.Fatalf("GUI metadata=%+v err=%v", d, err)
	}
	unchanged, _ := os.ReadFile(path)
	if !bytes.Equal(unchanged, raw) {
		t.Fatal("metadata read changed protobuf")
	}
	nativeFileWrite(t, path, append(raw, raw...))
	if _, err := archive.ListSessions(context.Background(), NativeSessionListOptions{}); !errors.Is(err, ErrNativeArchiveIO) {
		t.Fatalf("duplicate summary identity=%v", err)
	}
}

func TestNativeCatalogClaudeChildIsNotMainSession(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "projects", "fixture-project")
	nativeFileWrite(t, filepath.Join(base, nativeFileTestID+".jsonl"), nativeFileJSON(t, nativeClaudeRecord("main", "", "user")))
	nativeFileWrite(t, filepath.Join(base, nativeFileTestID, "subagents", "agent-child.jsonl"), nativeFileJSON(t, nativeClaudeRecord("child", "", "assistant")))
	archive, ref := nativeFileOpen(t, KindClaude, root)
	page, err := archive.ListSessions(context.Background(), NativeSessionListOptions{IncludeSubagents: true})
	if err != nil || len(page.Sessions) != 2 {
		t.Fatalf("subagent catalog=%+v err=%v", page, err)
	}
	for _, d := range page.Sessions {
		if !d.Capabilities.ReadHistory {
			t.Fatal("transcript history not advertised")
		}
		if d.Ref.SubagentID != "" && (d.Parent == nil || *d.Parent != ref || d.Capabilities.ResumeExact) {
			t.Fatalf("child identity=%+v", d)
		}
	}
}

func TestNativeCatalogConcurrentMetadataReads(t *testing.T) {
	root := t.TempDir()
	nativeFileWrite(t, filepath.Join(root, "projects", "fixture-project", nativeFileTestID+".jsonl"), nativeFileJSON(t, nativeClaudeRecord("main", "", "user")))
	archive, ref := nativeFileOpen(t, KindClaude, root)
	var workers sync.WaitGroup
	for range 8 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for range 10 {
				page, err := archive.ListSessions(context.Background(), NativeSessionListOptions{})
				if err != nil || len(page.Sessions) != 1 {
					t.Errorf("concurrent catalog=%+v err=%v", page, err)
					return
				}
				d, err := archive.DescribeSession(context.Background(), ref)
				if err != nil || d.Cwd != "/fixture/work" {
					t.Errorf("concurrent descriptor=%+v err=%v", d, err)
					return
				}
			}
		}()
	}
	workers.Wait()
}

func TestNativeCatalogWorkspaceURIMustBeExplicitLocalPath(t *testing.T) {
	for _, value := range []string{"https://example.test/project", "file:relative", "file:///tmp/project?x=1", "file:///tmp/project#other", "file://user@host/project", "file:///tmp/encoded%00path"} {
		if got := nativeArchiveFileURI(value); got != "" {
			t.Errorf("unsafe URI %q resolved to %q", value, got)
		}
	}
	workspace := t.TempDir()
	if got := nativeArchiveFileURI(nativeMetadataURI(workspace)); got != filepath.Clean(workspace) {
		t.Fatalf("local workspace roundtrip=%q", got)
	}
}
