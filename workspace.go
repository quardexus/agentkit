// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"os"
	"path/filepath"
)

// SameWorkingDirectory verifies filesystem identity, not spelling. In
// particular a mapped Windows drive, UNC path and directory link can identify
// the same workspace. Both paths must be absolute, accessible directories;
// missing or unverifiable paths never qualify an exact native resume.
func SameWorkingDirectory(left, right string) bool {
	if !filepath.IsAbs(left) || !filepath.IsAbs(right) {
		return false
	}
	a, err := os.Stat(left)
	if err != nil || !a.IsDir() {
		return false
	}
	b, err := os.Stat(right)
	return err == nil && b.IsDir() && os.SameFile(a, b)
}
