// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package acp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRootedFileLimits(t *testing.T) {
	dir := t.TempDir()
	cs := newCallbackState(Policy{WorkspaceDir: dir})
	path := filepath.Join("nest", "file")
	if _, err := cs.writeTextFile(WriteTextFileParams{Path: path, Content: "one\ntwo\nthree"}); err != nil {
		t.Fatal(err)
	}
	line, limit := 2, 1
	if got, err := cs.readTextFile(ReadTextFileParams{Path: path, Line: &line, Limit: &limit}); err != nil || got["content"] != "two" {
		t.Fatal(got, err)
	}
	if _, err := cs.writeTextFile(WriteTextFileParams{Path: path, Content: strings.Repeat("x", maxFileBytes+1)}); err == nil {
		t.Fatal("large write accepted")
	}
	if got, err := cs.readTextFile(ReadTextFileParams{Path: path}); err != nil || got["content"] != "one\ntwo\nthree" {
		t.Fatal("failed write changed file")
	}
	if err := os.Truncate(filepath.Join(dir, path), maxFileBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := cs.readTextFile(ReadTextFileParams{Path: path}); err == nil {
		t.Fatal("large read accepted")
	}
	if _, err := cs.writeTextFile(WriteTextFileParams{Path: filepath.Join(t.TempDir(), "outside")}); err == nil {
		t.Fatal("escaped root")
	}
}
func TestTerminalLimitAndClose(t *testing.T) {
	term := managedTerminal{limit: 4}
	for _, text := range []string{"ab", "cde", "123456", "7"} {
		if n, err := term.Write([]byte(text)); err != nil || n != len(text) {
			t.Fatal(n, err)
		}
	}
	if !term.truncated || term.buf.String() != "4567" {
		t.Fatal("wrong terminal tail")
	}
	cs := newCallbackState(Policy{WorkspaceDir: t.TempDir()})
	cs.closeAll()
	if _, err := cs.createTerminal(context.Background(), TerminalCreateParams{Command: os.Args[0], Args: []string{"-test.run=^$"}}); err == nil {
		t.Fatal("started after close")
	}
}
func TestPendingCapacity(t *testing.T) {
	c := &Client{pending: map[string]*pendingCall{}}
	for i := 0; i < maxPendingRequests; i++ {
		c.pending[string(rune(i))] = nil
	}
	if err := c.call(t.Context(), "test", nil, nil); err == nil {
		t.Fatal("unlimited calls")
	}
	if _, err := c.Prompt(t.Context(), "test", nil, nil); err == nil {
		t.Fatal("unlimited prompts")
	}
}
