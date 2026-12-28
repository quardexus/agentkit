// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"
)

// Optional history for the JSONL transcripts of Claude Code and Codex. Listing
// never reaches this code: only an explicit ReadHistory or ReadRecord indexes
// one transcript, up to a pinned byte extent. Both CLIs only append, so a page
// cursor keeps working while the session grows; a rewritten prefix fails with
// ErrNativeHistoryChanged. Message bodies are read from the source file per
// page and verified against the digest taken while indexing.

const (
	// nativeArchiveMetadataLimit bounds the bytes of one record decoded while
	// indexing; a larger record stays addressable through its raw_ref.
	nativeArchiveMetadataLimit = 16 << 20
	nativeArchivePageBytes     = 512 << 10
	nativeArchiveContentBytes  = 256 << 10
	// nativeArchiveRacyWindow: a file state whose modification time is this
	// close to when its content was proven is not trusted by size and time
	// alone. Timestamps are coarse on many filesystems (a few milliseconds on
	// Linux, 2 s on FAT), so a same-size rewrite right after the proof can keep
	// both; such a state is hashed again, as git treats a "racy" index entry.
	nativeArchiveRacyWindow = 2 * time.Second
)

func nativeHistoryKind(kind Kind) bool {
	return kind == KindClaude || kind == KindCodex
}

type archiveRecord struct {
	offset, size int64
	digest       string
	item         NativeHistoryItem
	meta         bool
}

type fileArchiveSnapshot struct {
	ref      NativeSessionRef
	path     string
	info     fs.FileInfo
	size     int64
	revision string
	records  []archiveRecord
	coverage NativeHistoryCoverage
	// seen is the last file state proven to keep the indexed prefix, and
	// provenAt when reading the content for that proof began.
	mu       sync.Mutex
	seen     fs.FileInfo
	provenAt time.Time
}

// historySnapshots keeps the last few indexes so paging does not rescan.
type historySnapshots struct {
	mu      sync.Mutex
	entries map[string]*fileArchiveSnapshot
}

func historySnapshotKey(ref NativeSessionRef, size int64) string {
	return archiveRefKey(ref) + "\x00" + strconv.FormatInt(size, 10)
}

func (h *historySnapshots) get(key string) *fileArchiveSnapshot {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.entries[key]
}

func (h *historySnapshots) put(key string, snapshot *fileArchiveSnapshot) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.entries == nil || len(h.entries) >= 4 {
		h.entries = make(map[string]*fileArchiveSnapshot)
	}
	h.entries[key] = snapshot
}

// intact reports whether the indexed extent is still the file's prefix. An
// unchanged file is trusted; after any write the prefix is hashed again, so an
// append keeps the snapshot and a rewrite invalidates it. "Unchanged" needs the
// same size and modification time, and that time well before the last proof
// (nativeArchiveRacyWindow).
func (s *fileArchiveSnapshot) intact(ctx context.Context) error {
	info, err := os.Lstat(s.path)
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, s.info) || info.Size() < s.size {
		return ErrNativeHistoryChanged
	}
	s.mu.Lock()
	seen, provenAt := s.seen, s.provenAt
	s.mu.Unlock()
	if info.Size() == seen.Size() && info.ModTime().Equal(seen.ModTime()) &&
		seen.ModTime().Before(provenAt.Add(-nativeArchiveRacyWindow)) {
		return nil
	}
	checked := time.Now()
	file, err := os.Open(s.path)
	if err != nil {
		return ErrNativeArchiveIO
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, &contextReader{ctx, io.LimitReader(file, s.size)}); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrNativeArchiveIO
	}
	if hex.EncodeToString(hash.Sum(nil)) != s.revision {
		return ErrNativeHistoryChanged
	}
	s.mu.Lock()
	s.seen, s.provenAt = info, checked
	s.mu.Unlock()
	return nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func coverageReason(coverage *NativeHistoryCoverage, reason string) {
	coverage.State = NativeHistoryPartial
	for _, existing := range coverage.Reasons {
		if existing == reason {
			return
		}
	}
	coverage.Reasons = append(coverage.Reasons, reason)
}

// snapshot indexes the transcript of ref. pinned > 0 re-opens the extent a
// cursor was issued for; 0 indexes the file as it is now.
func (a *fileNativeArchive) snapshot(ctx context.Context, ref NativeSessionRef, pinned int64) (*fileArchiveSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !nativeHistoryKind(a.options.Kind) {
		return nil, ErrNotSupported
	}
	if !a.validRef(ref) {
		return nil, ErrNativeSessionNotFound
	}
	if pinned > 0 {
		if cached := a.history.get(historySnapshotKey(ref, pinned)); cached != nil && cached.intact(ctx) == nil {
			return cached, nil
		}
	}
	candidate, err := a.candidate(ctx, ref)
	if err != nil {
		return nil, err
	}
	if err := archivePathWithin(a.options.Root, candidate.path); err != nil {
		return nil, ErrNativeArchiveIO
	}
	info, err := os.Lstat(candidate.path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, ErrNativeArchiveIO
	}
	size := info.Size()
	if pinned > 0 {
		if pinned > size {
			return nil, ErrNativeHistoryChanged
		}
		size = pinned
	}
	key := historySnapshotKey(ref, size)
	if !candidate.descriptor.Capabilities.ReadHistory {
		return nil, fmt.Errorf("%w: the transcript records name another session", ErrNotSupported)
	}
	if cached := a.history.get(key); cached != nil && cached.path == candidate.path && cached.intact(ctx) == nil {
		return cached, nil
	}
	snapshot, err := scanArchiveSnapshot(ctx, a.options.Kind, ref, candidate.path, info, size)
	if err != nil {
		return nil, err
	}
	a.history.put(key, snapshot)
	return snapshot, nil
}

func scanArchiveSnapshot(ctx context.Context, kind Kind, ref NativeSessionRef, path string, info fs.FileInfo, size int64) (*fileArchiveSnapshot, error) {
	provenAt := time.Now()
	file, err := os.Open(path)
	if err != nil {
		return nil, ErrNativeArchiveIO
	}
	defer file.Close()
	if actual, err := file.Stat(); err != nil || !os.SameFile(actual, info) || actual.Size() < size {
		return nil, ErrNativeHistoryChanged
	}
	snapshot := &fileArchiveSnapshot{ref: ref, path: path, info: info, seen: info, provenAt: provenAt, size: size, coverage: NativeHistoryCoverage{State: NativeHistoryComplete}}
	hash := sha256.New()
	rd := bufio.NewReaderSize(io.TeeReader(io.LimitReader(file, size), hash), 64<<10)
	offset := int64(0)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var raw []byte
		var recordSize int64
		recordHash := sha256.New()
		oversized := false
		ended := false
		var readErr error
		for {
			fragment, err := rd.ReadSlice('\n')
			recordSize += int64(len(fragment))
			_, _ = recordHash.Write(fragment)
			if !oversized && len(raw)+len(fragment) <= nativeArchiveMetadataLimit {
				raw = append(raw, fragment...)
			} else {
				oversized = true
				raw = nil
			}
			if err != bufio.ErrBufferFull {
				readErr = err
				ended = len(fragment) > 0 && fragment[len(fragment)-1] == '\n'
				break
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if recordSize == 0 && readErr == io.EOF {
			break
		}
		if readErr != nil && readErr != io.EOF {
			return nil, ErrNativeArchiveIO
		}
		if !oversized && len(bytes.TrimSpace(raw)) == 0 {
			offset += recordSize
			if readErr == io.EOF {
				break
			}
			continue
		}
		ordinal := int64(len(snapshot.records))
		item, meta, reasons := normalizeArchiveItem(kind, raw, ordinal)
		if oversized {
			item = NativeHistoryItem{ID: fmt.Sprintf("record:%d", ordinal), Ordinal: ordinal, Role: "unknown", NativeType: "oversized"}
			meta, reasons = false, []string{"oversized_record_metadata"}
		}
		for _, reason := range reasons {
			coverageReason(&snapshot.coverage, reason)
		}
		if !ended && readErr == io.EOF {
			coverageReason(&snapshot.coverage, "unterminated_record")
		}
		item.Blocks = nil
		item.Raw = nil
		snapshot.records = append(snapshot.records, archiveRecord{offset: offset, size: recordSize, digest: hex.EncodeToString(recordHash.Sum(nil)), item: item, meta: meta})
		offset += recordSize
		if readErr == io.EOF {
			break
		}
	}
	snapshot.revision = hex.EncodeToString(hash.Sum(nil))
	snapshot.indexRecordIdentities()
	return snapshot, nil
}

// Native files can retain several revisions of one message UUID. Keep every
// source record addressable, but give earlier revisions their own display key.
// Parent links resolve to the last retained revision, matching Claude's reader.
func (s *fileArchiveSnapshot) indexRecordIdentities() {
	last := make(map[string]int, len(s.records))
	for i, record := range s.records {
		last[record.item.ID] = i
	}
	for i := range s.records {
		item := &s.records[i].item
		if last[item.ID] != i {
			item.NativeID = item.ID
			item.ID = fmt.Sprintf("record:%d:revision:%s", item.Ordinal, item.ID)
			item.Role = "metadata"
			item.NativeType = "revision/" + item.NativeType
		}
	}
	if s.ref.Kind != KindClaude {
		return
	}
	state := make(map[string]uint8, len(last))
	for id := range last {
		var visited []string
		for id != "" {
			if state[id] == 2 {
				break
			}
			if state[id] == 1 {
				coverageReason(&s.coverage, "parent_cycle")
				break
			}
			i, exists := last[id]
			if !exists {
				coverageReason(&s.coverage, "missing_parent")
				break
			}
			state[id] = 1
			visited = append(visited, id)
			id = s.records[i].item.ParentID
		}
		for _, id := range visited {
			state[id] = 2
		}
	}
}

func (s *fileArchiveSnapshot) view(options NativeHistoryOptions) ([]int, NativeHistorySnapshot, error) {
	view := options.View
	if view == "" {
		view = NativeHistoryArchive
	}
	if view != NativeHistoryArchive && view != NativeHistoryResumeBranch {
		return nil, NativeHistorySnapshot{}, ErrInvalidHistoryCursor
	}
	indices := make([]int, 0, len(s.records))
	coverage := s.coverage
	coverage.Reasons = append([]string(nil), coverage.Reasons...)
	leaf := options.LeafID
	if view == NativeHistoryArchive {
		if leaf != "" {
			return nil, NativeHistorySnapshot{}, ErrInvalidHistoryCursor
		}
		for i := range s.records {
			indices = append(indices, i)
		}
	} else {
		if s.ref.Kind != KindClaude {
			return nil, NativeHistorySnapshot{}, ErrNotSupported
		}
		byID := map[string]int{}
		parents := map[string]bool{}
		for i, record := range s.records {
			byID[record.item.ID] = i
			if record.item.ParentID != "" {
				parents[record.item.ParentID] = true
			}
		}
		if leaf == "" {
			// Claude may append attachment/progress nodes after the final
			// assistant message. Walk each terminal back to the nearest message,
			// then choose the most recent main-chain message by file position.
			best := -1
			for _, terminal := range s.records {
				if parents[terminal.item.ID] {
					continue
				}
				seen := map[string]bool{}
				for id := terminal.item.ID; id != "" && !seen[id]; {
					seen[id] = true
					i, ok := byID[id]
					if !ok {
						break
					}
					r := s.records[i]
					if (r.item.Role == "user" || r.item.Role == "assistant") && !r.meta {
						if (!r.item.Sidechain || s.ref.SubagentID != "") && i > best {
							best = i
							leaf = id
						}
						break
					}
					id = r.item.ParentID
				}
			}
		} else if _, ok := byID[leaf]; !ok {
			return nil, NativeHistorySnapshot{}, ErrInvalidHistoryCursor
		}
		seen := map[string]bool{}
		for id := leaf; id != ""; {
			if seen[id] {
				coverageReason(&coverage, "parent_cycle")
				break
			}
			seen[id] = true
			i, ok := byID[id]
			if !ok {
				coverageReason(&coverage, "missing_parent")
				break
			}
			indices = append(indices, i)
			id = s.records[i].item.ParentID
		}
		for i, j := 0, len(indices)-1; i < j; i, j = i+1, j-1 {
			indices[i], indices[j] = indices[j], indices[i]
		}
		if leaf == "" && len(s.records) > 0 {
			coverageReason(&coverage, "missing_resume_leaf")
		}
	}
	id := archiveDigest(archiveRefKey(s.ref) + "\x00" + s.revision + "\x00" + view + "\x00" + leaf)
	return indices, NativeHistorySnapshot{ID: id, Revision: s.revision, View: view, LeafID: leaf, Coverage: coverage}, nil
}

func (s *fileArchiveSnapshot) readRange(ctx context.Context, offset, size int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if offset < 0 || size < 0 || offset+size > s.size {
		return nil, ErrInvalidHistoryCursor
	}
	file, err := os.Open(s.path)
	if err != nil {
		return nil, ErrNativeArchiveIO
	}
	defer file.Close()
	if actual, err := file.Stat(); err != nil || !os.SameFile(actual, s.info) || actual.Size() < s.size {
		return nil, ErrNativeHistoryChanged
	}
	data := make([]byte, int(size))
	if _, err := file.ReadAt(data, offset); err != nil && !(err == io.EOF && size == 0) {
		return nil, ErrNativeHistoryChanged
	}
	return data, nil
}

// recordBytes returns a complete record, verified against its indexed digest.
func (s *fileArchiveSnapshot) recordBytes(ctx context.Context, record archiveRecord) ([]byte, error) {
	raw, err := s.readRange(ctx, record.offset, record.size)
	if err != nil {
		return nil, err
	}
	if archiveDigest(string(raw)) != record.digest {
		return nil, ErrNativeHistoryChanged
	}
	return raw, nil
}

func (a *fileNativeArchive) ReadHistory(ctx context.Context, ref NativeSessionRef, options NativeHistoryOptions) (NativeHistoryPage, error) {
	if err := ctx.Err(); err != nil {
		return NativeHistoryPage{}, err
	}
	if !nativeHistoryKind(a.options.Kind) {
		return NativeHistoryPage{}, ErrNotSupported
	}
	limit, err := archiveLimit(options.Limit, 50, 200)
	if err != nil {
		return NativeHistoryPage{}, err
	}
	maxBytes, err := archiveLimit(options.MaxBytes, nativeArchivePageBytes, 4<<20)
	if err != nil {
		return NativeHistoryPage{}, err
	}
	if maxBytes < 4096 {
		return NativeHistoryPage{}, ErrInvalidHistoryCursor
	}
	scope := archiveRefKey(ref)
	var cursor archiveCursor
	if options.Cursor != "" {
		cursor, err = decodeArchiveCursor(options.Cursor)
		if err != nil || cursor.Scope != scope || cursor.Size <= 0 || len(cursor.Path) > 0 {
			return NativeHistoryPage{}, ErrInvalidHistoryCursor
		}
	}
	snapshot, err := a.snapshot(ctx, ref, cursor.Size)
	if err != nil {
		return NativeHistoryPage{}, err
	}
	indices, view, err := snapshot.view(options)
	if err != nil {
		return NativeHistoryPage{}, err
	}
	start := 0
	if options.Cursor != "" {
		if cursor.View != view.View || cursor.Leaf != options.LeafID {
			return NativeHistoryPage{}, ErrInvalidHistoryCursor
		}
		if cursor.Revision != view.ID {
			return NativeHistoryPage{}, ErrNativeHistoryChanged
		}
		start = cursor.Index
	}
	if start > len(indices) {
		return NativeHistoryPage{}, ErrInvalidHistoryCursor
	}
	next := func(index int) archiveCursor {
		return archiveCursor{Version: 1, Scope: scope, Revision: view.ID, Index: index, View: view.View, Leaf: options.LeafID, Size: snapshot.size}
	}
	page := NativeHistoryPage{Version: "1.0", Session: ref, Snapshot: view, Items: []NativeHistoryItem{}}
	base, _ := json.Marshal(page)
	// Reserve the envelope and largest possible continuation token before
	// adding items. MaxBytes bounds the complete serialized page, not just
	// its body; the last page may simply use less than this reservation.
	used := len(base) + len(encodeArchiveCursor(next(len(indices)))) + len(`,"next_cursor":""`)
	itemBudget := maxBytes - used
	if itemBudget < 256 {
		return NativeHistoryPage{}, ErrInvalidHistoryCursor
	}
	end := start
	for end < len(indices) && len(page.Items) < limit {
		i := indices[end]
		record := snapshot.records[i]
		recordRef := archiveCursor{Version: 1, Scope: scope, Revision: snapshot.revision, Index: i, Size: snapshot.size}
		item := record.item
		item.RawRef = encodeArchiveCursor(recordRef)
		item.Blocks = []NativeContentBlock{{Type: "unknown", RawRef: item.RawRef}}
		if record.size <= nativeArchiveMetadataLimit {
			raw, err := snapshot.recordBytes(ctx, record)
			if err != nil {
				return NativeHistoryPage{}, err
			}
			full, _, _ := normalizeArchiveItem(a.options.Kind, raw, record.item.Ordinal)
			item.Blocks = full.Blocks
			// Large bodies remain addressable via raw_ref and text_ref. This is
			// transport paging, not truncation of the retained native data.
			compactArchiveItem(&item, recordRef, itemBudget/3)
		}
		for b := range item.Blocks {
			item.Blocks[b].ID = item.ID + ":block:" + strconv.Itoa(b)
		}
		if view.LeafID != "" {
			item.BranchID = view.LeafID
		}
		encoded, _ := json.Marshal(item)
		if len(page.Items) > 0 && used+len(encoded)+1 > maxBytes {
			break
		}
		if len(encoded) > itemBudget {
			item.Blocks = []NativeContentBlock{{ID: item.ID + ":raw", Type: "unknown", RawRef: item.RawRef}}
			encoded, _ = json.Marshal(item)
		}
		if len(encoded) > itemBudget {
			return NativeHistoryPage{}, ErrInvalidHistoryCursor
		}
		page.Items = append(page.Items, item)
		used += len(encoded) + 1
		end++
	}
	if end < len(indices) {
		page.NextCursor = encodeArchiveCursor(next(end))
	}
	return page, nil
}

// ReadRecord serves a window of one indexed record: its exact bytes, or with a
// text_ref the decoded UTF-8 string it addresses, split on rune boundaries.
func (a *fileNativeArchive) ReadRecord(ctx context.Context, ref NativeSessionRef, recordRef string, offset int64, limit int) (NativeRecordPage, error) {
	if err := ctx.Err(); err != nil {
		return NativeRecordPage{}, err
	}
	if !nativeHistoryKind(a.options.Kind) {
		return NativeRecordPage{}, ErrNotSupported
	}
	limit, err := archiveLimit(limit, 64<<10, nativeArchiveContentBytes)
	if err != nil || offset < 0 {
		return NativeRecordPage{}, ErrInvalidHistoryCursor
	}
	c, err := decodeArchiveCursor(recordRef)
	if err != nil || c.Scope != archiveRefKey(ref) || c.Size <= 0 || c.View != "" {
		return NativeRecordPage{}, ErrInvalidHistoryCursor
	}
	snapshot, err := a.snapshot(ctx, ref, c.Size)
	if err != nil {
		return NativeRecordPage{}, err
	}
	if snapshot.revision != c.Revision {
		return NativeRecordPage{}, ErrNativeHistoryChanged
	}
	if c.Index >= len(snapshot.records) {
		return NativeRecordPage{}, ErrInvalidHistoryCursor
	}
	record := snapshot.records[c.Index]
	if len(c.Path) > 0 {
		if record.size > nativeArchiveMetadataLimit {
			return NativeRecordPage{}, ErrInvalidHistoryCursor
		}
		raw, err := snapshot.recordBytes(ctx, record)
		if err != nil {
			return NativeRecordPage{}, err
		}
		return archiveTextWindow(raw, c.Path, offset, limit)
	}
	if offset > record.size {
		return NativeRecordPage{}, ErrInvalidHistoryCursor
	}
	n := min(int64(limit), record.size-offset)
	var data []byte
	if record.size <= nativeArchiveMetadataLimit {
		raw, err := snapshot.recordBytes(ctx, record)
		if err != nil {
			return NativeRecordPage{}, err
		}
		data = raw[offset : offset+n]
	} else if data, err = snapshot.readRange(ctx, record.offset+offset, n); err != nil {
		return NativeRecordPage{}, err
	}
	return NativeRecordPage{Unit: "bytes", Data: data, Offset: offset, NextOffset: offset + n, TotalBytes: record.size, EOF: offset+n == record.size}, nil
}

// archiveTextWindow resolves path (object keys and array indexes) to one JSON
// string. Offsets count bytes of its UTF-8 form and must fall on rune starts.
func archiveTextWindow(raw []byte, path []string, offset int64, limit int) (NativeRecordPage, error) {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return NativeRecordPage{}, ErrInvalidHistoryCursor
	}
	for _, key := range path {
		switch node := value.(type) {
		case map[string]any:
			next, ok := node[key]
			if !ok {
				return NativeRecordPage{}, ErrInvalidHistoryCursor
			}
			value = next
		case []any:
			i, err := strconv.Atoi(key)
			if err != nil || i < 0 || i >= len(node) {
				return NativeRecordPage{}, ErrInvalidHistoryCursor
			}
			value = node[i]
		default:
			return NativeRecordPage{}, ErrInvalidHistoryCursor
		}
	}
	text, ok := value.(string)
	if !ok {
		return NativeRecordPage{}, ErrInvalidHistoryCursor
	}
	total := int64(len(text))
	if offset > total || offset < total && !utf8.RuneStart(text[offset]) {
		return NativeRecordPage{}, ErrInvalidHistoryCursor
	}
	end := min(offset+int64(limit), total)
	for end < total && end > offset && !utf8.RuneStart(text[end]) {
		end--
	}
	if end == offset && offset < total {
		// The window is narrower than this rune: still make progress.
		_, size := utf8.DecodeRuneInString(text[offset:])
		end = offset + int64(size)
	}
	return NativeRecordPage{Unit: "bytes", Text: text[offset:end], Offset: offset, NextOffset: end, TotalBytes: total, EOF: end == total}, nil
}
