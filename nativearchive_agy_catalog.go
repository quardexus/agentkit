// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

func (a *fileNativeArchive) agyUnavailableCandidate(id string, candidates map[string]*archiveCandidate) *archiveCandidate {
	ref := NativeSessionRef{Kind: a.options.Kind, ProfileID: a.options.ProfileID, ID: id}
	key := archiveRefKey(ref)
	if candidate := candidates[key]; candidate != nil {
		return candidate
	}
	candidate := &archiveCandidate{descriptor: NativeSessionDescriptor{Ref: ref, Capabilities: NativeSessionCapabilities{ListSessions: true}}}
	candidates[key] = candidate
	return candidate
}

// Enumerate identities from filenames only. SQLite and encrypted native
// conversations are never opened. Artifact-only identities remain visible but
// do not prove there is a conversation that the provider can resume.
func (a *fileNativeArchive) addAgyNativeSources(ctx context.Context, candidates map[string]*archiveCandidate) error {
	for _, directory := range []string{"brain", "conversations"} {
		root := filepath.Join(a.options.Root, directory)
		if err := archivePathWithin(a.options.Root, root); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return ErrNativeArchiveIO
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			return ErrNativeArchiveIO
		}
		for _, entry := range entries {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			id := entry.Name()
			extension := filepath.Ext(id)
			if directory == "conversations" {
				if entry.IsDir() || extension != ".db" && extension != ".pb" {
					continue
				}
				id = strings.TrimSuffix(id, extension)
			} else if !entry.IsDir() {
				continue
			}
			if !canonicalUUID(id) {
				continue
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return ErrNativeArchiveIO
			}
			path := filepath.Join(root, entry.Name())
			if err := archivePathWithin(a.options.Root, path); err != nil {
				return ErrNativeArchiveIO
			}
			info, err := entry.Info()
			if err != nil || directory == "conversations" && !info.Mode().IsRegular() {
				return ErrNativeArchiveIO
			}
			candidate := a.agyUnavailableCandidate(id, candidates)
			if info.ModTime().After(candidate.descriptor.UpdatedAt) {
				candidate.descriptor.UpdatedAt = info.ModTime().UTC()
			}
			if directory != "conversations" {
				continue
			}
			candidate.descriptor.Capabilities.ResumeExact = true
		}
	}
	return nil
}
