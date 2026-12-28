// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"sync"
	"time"
)

// Catalog snapshots contain metadata only. They keep paging stable while other
// native sessions write, without retaining transcripts or touching source files.
type catalogSnapshot struct {
	items   []NativeSessionDescriptor
	created time.Time
}
type catalogSnapshots struct {
	mu      sync.Mutex
	entries map[string]catalogSnapshot
}

func cloneCatalog(items []NativeSessionDescriptor) []NativeSessionDescriptor {
	copy := append([]NativeSessionDescriptor(nil), items...)
	for i := range copy {
		if copy[i].Parent != nil {
			parent := *copy[i].Parent
			copy[i].Parent = &parent
		}
	}
	return copy
}

func (c *catalogSnapshots) read(raw, scope string, limit int) (NativeSessionPage, bool, error) {
	if raw == "" {
		return NativeSessionPage{}, false, nil
	}
	cursor, err := decodeArchiveCursor(raw)
	if err != nil || cursor.Scope != scope {
		return NativeSessionPage{}, true, ErrInvalidHistoryCursor
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	key := scope + "\x00" + cursor.Revision
	snapshot, ok := c.entries[key]
	if !ok {
		return NativeSessionPage{}, false, nil
	}
	if time.Since(snapshot.created) > 5*time.Minute {
		delete(c.entries, key)
		return NativeSessionPage{}, false, nil
	}
	if cursor.Index > len(snapshot.items) {
		return NativeSessionPage{}, true, ErrInvalidHistoryCursor
	}
	end := min(cursor.Index+limit, len(snapshot.items))
	page := NativeSessionPage{Sessions: cloneCatalog(snapshot.items[cursor.Index:end])}
	if end < len(snapshot.items) {
		cursor.Index = end
		page.NextCursor = encodeArchiveCursor(cursor)
	}
	return page, true, nil
}

func (c *catalogSnapshots) remember(scope, revision string, items []NativeSessionDescriptor) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]catalogSnapshot{}
	}
	key := scope + "\x00" + revision
	if _, ok := c.entries[key]; ok {
		return
	}
	for len(c.entries) >= 4 {
		oldest := ""
		var stamp time.Time
		for id, value := range c.entries {
			if oldest == "" || value.created.Before(stamp) {
				oldest, stamp = id, value.created
			}
		}
		delete(c.entries, oldest)
	}
	c.entries[key] = catalogSnapshot{items: cloneCatalog(items), created: time.Now()}
}
