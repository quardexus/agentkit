// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"
)

// The GUI retained summary catalog predates conversation_summaries.db. The
// same summary wire message is stored as CLI raw_summary: map field1 entries
// contain UUID field1 and summary field2; summary's repeated workspace field9
// contains URI field1. Workspace URI equality was checked against all local
// nonempty SQL/raw_summary pairs, not inferred from titles or prompt content.
func (a *fileNativeArchive) readAgyProtoCatalogMetadata(ctx context.Context, candidates map[string]*archiveCandidate) error {
	for _, name := range []string{"agyhub_summaries_proto.pb", "jetbox_summaries_proto.pb"} {
		path := filepath.Join(a.options.Root, name)
		if err := archivePathWithin(a.options.Root, path); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return ErrNativeArchiveIO
		}
		file, err := os.Open(path)
		if err != nil {
			return ErrNativeArchiveIO
		}
		before, err := file.Stat()
		if err != nil {
			file.Close()
			return ErrNativeArchiveIO
		}
		raw, err := io.ReadAll(io.LimitReader(file, (16<<20)+1))
		file.Close()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || len(raw) > 16<<20 {
			return ErrNativeArchiveIO
		}
		after, err := os.Stat(path)
		if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
			return ErrNativeHistoryChanged
		}
		root, err := parseNativeArchiveProto(raw)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, entryRaw := range root.bytes(1) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			entry, err := parseNativeArchiveProto(entryRaw)
			if err != nil {
				return err
			}
			ids, summaries := entry.bytes(1), entry.bytes(2)
			if len(ids) != 1 || len(summaries) != 1 || !canonicalUUID(string(ids[0])) {
				return ErrNativeArchiveIO
			}
			id := string(ids[0])
			if seen[id] {
				return ErrNativeArchiveIO
			}
			seen[id] = true
			ref := NativeSessionRef{Kind: a.options.Kind, ProfileID: a.options.ProfileID, ID: id}
			candidate := a.agyUnavailableCandidate(ref.ID, candidates)
			summary, err := parseNativeArchiveProto(summaries[0])
			if err != nil {
				return err
			}
			if title := summary.bytes(1); len(title) == 1 && utf8.Valid(title[0]) {
				candidate.descriptor.Title = archiveTitle(string(title[0]))
			}
			workspaces := summary.bytes(9)
			if len(workspaces) == 1 {
				workspace, err := parseNativeArchiveProto(workspaces[0])
				if err != nil {
					return err
				}
				if uri := workspace.bytes(1); len(uri) == 1 && utf8.Valid(uri[0]) {
					candidate.descriptor.Cwd = nativeArchiveFileURI(string(uri[0]))
				}
			}
		}
		return nil
	}
	return nil
}
