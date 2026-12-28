// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
)

type joinedNativeArchive struct {
	archives []NativeArchive
	catalog  catalogSnapshots
}

// OpenDefaultNativeArchive exposes all standard stores for one installation
// through one paged catalog. A returned ref always retains its source profile.
func OpenDefaultNativeArchive(installation Installation) (NativeArchive, error) {
	archives, err := OpenDefaultNativeArchives(installation)
	if err != nil {
		return nil, err
	}
	return JoinNativeArchives(archives)
}

// JoinNativeArchives combines trusted host-configured readers. It does not
// accept filesystem paths and never changes a provider's selected profile.
// Metadata is merged for a stable catalog revision. Built-in catalogs do not
// expose external transcript bodies.
func JoinNativeArchives(archives []NativeArchive) (NativeArchive, error) {
	if len(archives) == 0 {
		return nil, ErrNotSupported
	}
	copyOf := append([]NativeArchive(nil), archives...)
	for _, archive := range copyOf {
		if archive == nil {
			return nil, ErrInvalidNativeArchive
		}
	}
	if len(copyOf) == 1 {
		return copyOf[0], nil
	}
	return &joinedNativeArchive{archives: copyOf}, nil
}

func (a *joinedNativeArchive) ListSessions(ctx context.Context, options NativeSessionListOptions) (NativeSessionPage, error) {
	if err := ctx.Err(); err != nil {
		return NativeSessionPage{}, err
	}
	limit, err := archiveLimit(options.Limit, 50, 200)
	if err != nil {
		return NativeSessionPage{}, err
	}
	scope := "joined-native-catalog:" + strconv.FormatBool(options.IncludeSubagents)
	if page, hit, err := a.catalog.read(options.Cursor, scope, limit); hit || err != nil {
		return page, err
	}
	descriptors := make(map[string]NativeSessionDescriptor)
	for _, archive := range a.archives {
		cursor := ""
		seen := map[string]bool{}
		for {
			if ctx.Err() != nil {
				return NativeSessionPage{}, ctx.Err()
			}
			page, err := archive.ListSessions(ctx, NativeSessionListOptions{Limit: 200, Cursor: cursor, IncludeSubagents: options.IncludeSubagents})
			if err != nil {
				return NativeSessionPage{}, err
			}
			for _, descriptor := range page.Sessions {
				key := archiveRefKey(descriptor.Ref)
				if previous, exists := descriptors[key]; exists && !sameNativeDescriptor(previous, descriptor) {
					return NativeSessionPage{}, ErrNativeArchiveIO
				}
				descriptors[key] = descriptor
			}
			if page.NextCursor == "" {
				break
			}
			if seen[page.NextCursor] {
				return NativeSessionPage{}, ErrNativeArchiveIO
			}
			seen[page.NextCursor] = true
			cursor = page.NextCursor
		}
	}
	items := make([]NativeSessionDescriptor, 0, len(descriptors))
	for _, descriptor := range descriptors {
		items = append(items, descriptor)
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].UpdatedAt.Equal(items[j].UpdatedAt) {
			return items[i].UpdatedAt.After(items[j].UpdatedAt)
		}
		return archiveRefKey(items[i].Ref) < archiveRefKey(items[j].Ref)
	})
	raw, _ := json.Marshal(items)
	revision := archiveDigest(string(raw))
	start := 0
	if options.Cursor != "" {
		cursor, err := decodeArchiveCursor(options.Cursor)
		if err != nil || cursor.Scope != scope {
			return NativeSessionPage{}, ErrInvalidHistoryCursor
		}
		if cursor.Revision != revision {
			return NativeSessionPage{}, ErrNativeHistoryChanged
		}
		start = cursor.Index
	}
	if start > len(items) {
		return NativeSessionPage{}, ErrInvalidHistoryCursor
	}
	a.catalog.remember(scope, revision, items)
	end := min(start+limit, len(items))
	page := NativeSessionPage{Sessions: items[start:end]}
	if end < len(items) {
		page.NextCursor = encodeArchiveCursor(archiveCursor{Version: 1, Scope: scope, Revision: revision, Index: end})
	}
	return page, nil
}

func sameNativeDescriptor(a, b NativeSessionDescriptor) bool {
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)
	return bytes.Equal(left, right)
}

func (a *joinedNativeArchive) source(ctx context.Context, ref NativeSessionRef) (NativeArchive, NativeSessionDescriptor, error) {
	var selected NativeArchive
	var descriptor NativeSessionDescriptor
	for _, archive := range a.archives {
		if ctx.Err() != nil {
			return nil, NativeSessionDescriptor{}, ctx.Err()
		}
		d, err := archive.DescribeSession(ctx, ref)
		if errors.Is(err, ErrNativeSessionNotFound) {
			continue
		}
		if err != nil {
			return nil, NativeSessionDescriptor{}, err
		}
		if selected != nil && !sameNativeDescriptor(descriptor, d) {
			return nil, NativeSessionDescriptor{}, ErrNativeArchiveIO
		}
		if selected == nil {
			selected, descriptor = archive, d
		}
	}
	if selected == nil {
		return nil, NativeSessionDescriptor{}, ErrNativeSessionNotFound
	}
	return selected, descriptor, nil
}

func (a *joinedNativeArchive) DescribeSession(ctx context.Context, ref NativeSessionRef) (NativeSessionDescriptor, error) {
	_, descriptor, err := a.source(ctx, ref)
	return descriptor, err
}

func (a *joinedNativeArchive) ReadHistory(ctx context.Context, ref NativeSessionRef, options NativeHistoryOptions) (NativeHistoryPage, error) {
	if err := ctx.Err(); err != nil {
		return NativeHistoryPage{}, err
	}
	archive, _, err := a.source(ctx, ref)
	if err != nil {
		return NativeHistoryPage{}, err
	}
	return archive.ReadHistory(ctx, ref, options)
}

func (a *joinedNativeArchive) ReadRecord(ctx context.Context, ref NativeSessionRef, recordRef string, offset int64, limit int) (NativeRecordPage, error) {
	if err := ctx.Err(); err != nil {
		return NativeRecordPage{}, err
	}
	archive, _, err := a.source(ctx, ref)
	if err != nil {
		return NativeRecordPage{}, err
	}
	return archive.ReadRecord(ctx, ref, recordRef, offset, limit)
}
