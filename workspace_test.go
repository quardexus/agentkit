// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWorkingDirectoryIdentity(t *testing.T) {
	dir := t.TempDir()
	other := t.TempDir()
	file := filepath.Join(dir, "ordinary-file")
	if err := os.WriteFile(file, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{"", dir}, {".", dir}, {dir, other}, {file, file}, {filepath.Join(dir, "missing"), filepath.Join(dir, "missing")}} {
		if SameWorkingDirectory(pair[0], pair[1]) {
			t.Fatalf("unverified workspace accepted: %q", pair)
		}
	}
	if !SameWorkingDirectory(dir, dir+string(filepath.Separator)+".") {
		t.Fatal("same directory was rejected")
	}
	if runtime.GOOS == "windows" {
		if !SameWorkingDirectory(dir, `\\?\`+dir) || !SameWorkingDirectory(dir, strings.ToUpper(dir)) {
			t.Fatal("Windows namespace/case aliases were rejected")
		}
	}
}

func TestWorkingDirectoryLinkIdentity(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "workspace")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("directory links unavailable: %v", err)
	}
	if !SameWorkingDirectory(dir, link) || SameWorkingDirectory(t.TempDir(), link) {
		t.Fatal("directory link identity was not preserved")
	}
}

// Opt-in integration evidence for a real mapped drive; no network mapping or
// shared-directory mutation is performed by this test.
func TestWorkingDirectoryMappedDrive(t *testing.T) {
	left, right := os.Getenv("AGENTKIT_TEST_MAPPED_ROOT"), os.Getenv("AGENTKIT_TEST_UNC_ROOT")
	if runtime.GOOS != "windows" || left == "" || right == "" {
		t.Skip("requires explicit mapped-drive and UNC integration paths")
	}
	if !SameWorkingDirectory(left, right) || !SameWorkingDirectory(right, left) {
		t.Fatal("mapped drive and UNC workspace identities differ")
	}
}
