// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package acp

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestReadTextFileLineBounds(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "sample.txt")
	if err := os.WriteFile(file, []byte("first\nsecond\nthird"), 0600); err != nil {
		t.Fatal(err)
	}
	cs := newCallbackState(Policy{WorkspaceDir: root, ReadOnly: true})
	for _, tt := range []struct {
		name        string
		line, limit int
		want        string
	}{
		{"middle", 2, 1, "second"},
		{"empty", 2, 0, ""},
		{"rest", 2, -1, "second\nthird"},
		{"largest limit", 2, math.MaxInt, "second\nthird"},
		{"past end", math.MaxInt, math.MaxInt, ""},
		{"last", 3, math.MaxInt - 1, "third"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := cs.readTextFile(ReadTextFileParams{Path: file, Line: &tt.line, Limit: &tt.limit})
			if err != nil || got["content"] != tt.want {
				t.Fatalf("read = %v, %v, want %q", got, err, tt.want)
			}
		})
	}
}
