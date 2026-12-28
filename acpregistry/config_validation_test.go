// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package acpregistry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCustomServerBoundsAndIdentifiers(t *testing.T) {
	f := filepath.Join(t.TempDir(), "acp.json")
	for _, data := range []string{
		strings.Repeat(" ", (1<<20)+1),
		`{"agent_servers":{"One":{"command":"a"},"one":{"command":"b"}}}`,
		`{"agent_servers":{"x":{"command":"a","env":{"A=B":"test"}}}}`,
		`{"agent_servers":{"x":{"command":"a","args":["\u0000"]}}}`,
	} {
		if err := os.WriteFile(f, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadCustomServers(f); err == nil {
			t.Fatal("invalid config accepted")
		}
	}
	if err := os.WriteFile(f, []byte(`{"agent_servers":{"B":{"command":"b"},"A":{"command":"a"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadCustomServers(f)
	if err != nil || len(got) != 2 || got[0].ID != "a" {
		t.Fatal(got, err)
	}
}
