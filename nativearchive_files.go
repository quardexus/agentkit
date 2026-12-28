// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

func init() {
	for _, kind := range []Kind{KindClaude, KindCodex, KindAgyCLI, KindCursor} {
		nativeArchiveOpeners[kind] = openFileNativeArchive
	}
}

// DefaultNativeArchiveOptions resolves only standard local stores. It reads no
// transcripts and starts no CLI. Hosts may separately configure trusted custom
// profiles. GUI and CLI aliases of the same Codex home get the same profile ID.
// Antigravity desktop and IDE stores are distinct and are both returned.
func DefaultNativeArchiveOptions(installation Installation) ([]NativeArchiveOptions, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, ErrInvalidNativeArchive
	}
	options := NativeArchiveOptions{Kind: CanonicalNativeKind(installation.Kind)}
	switch installation.Kind {
	case KindClaude:
		options.Root = os.Getenv("CLAUDE_CONFIG_DIR")
		if options.Root == "" {
			options.Root = filepath.Join(home, ".claude")
		}
	case KindCodex, KindCodexGUI:
		options.Root = os.Getenv("CODEX_HOME")
		if options.Root == "" {
			options.Root = filepath.Join(home, ".codex")
		}
	case KindAgyCLI:
		options.Root = filepath.Join(home, ".gemini", "antigravity-cli")
	case KindAntigravity:
		return []NativeArchiveOptions{
			{Kind: KindAgyCLI, Root: filepath.Join(home, ".gemini", "antigravity"), Format: "antigravity-desktop"},
			{Kind: KindAgyCLI, Root: filepath.Join(home, ".gemini", "antigravity-ide"), Format: "antigravity-ide"},
		}, nil
	case KindCursor, KindCursorGUI:
		// Cursor's adapter owns its distinct CLI and IDE storage formats.
		options.Format = string(installation.Kind)
		options.Root, err = defaultCursorArchiveRoot(installation.Kind == KindCursorGUI)
		if err != nil {
			return nil, err
		}
	default:
		return nil, ErrNotSupported
	}
	return []NativeArchiveOptions{options}, nil
}

func OpenDefaultNativeArchives(installation Installation) ([]NativeArchive, error) {
	options, err := DefaultNativeArchiveOptions(installation)
	if err != nil {
		return nil, err
	}
	archives := make([]NativeArchive, 0, len(options))
	for _, option := range options {
		archive, err := OpenNativeArchive(option)
		if err != nil {
			return nil, err
		}
		archives = append(archives, archive)
	}
	return archives, nil
}

func normalizeNativeArchiveOptions(options NativeArchiveOptions) (NativeArchiveOptions, error) {
	options.Kind = CanonicalNativeKind(options.Kind)
	if options.Root == "" || !filepath.IsAbs(options.Root) || strings.ContainsRune(options.Root, 0) {
		return options, ErrInvalidNativeArchive
	}
	options.Root = filepath.Clean(options.Root)
	if resolved, err := filepath.EvalSymlinks(options.Root); err == nil {
		options.Root = resolved
	}
	identity := options.Root
	if runtime.GOOS == "windows" {
		identity = strings.ToLower(identity)
	}
	if options.ProfileID == "" {
		options.ProfileID = archiveDigest(string(options.Kind) + "\x00" + identity)
	}
	if len(options.ProfileID) > 256 || !utf8.ValidString(options.ProfileID) || strings.ContainsAny(options.ProfileID, "\x00\r\n") {
		return options, ErrInvalidNativeArchive
	}
	return options, nil
}

// fileNativeArchive retains catalog configuration. Listing never parses native
// message bodies; only an explicit history read indexes one transcript.
type fileNativeArchive struct {
	options NativeArchiveOptions
	catalog catalogSnapshots
	history historySnapshots
}

type archiveCandidate struct {
	descriptor NativeSessionDescriptor
	ambiguous  bool
	// path is the transcript a history read uses: the only file for Codex,
	// the resumable copy for Claude.
	path string
	// copies holds every stored transcript of one Claude ID; see
	// nativearchive_claude_copies.go for how a duplicate is resolved.
	copies []claudeTranscriptCopy
}

func openFileNativeArchive(options NativeArchiveOptions) (NativeArchive, error) {
	if options.Root == "" {
		defaults, err := DefaultNativeArchiveOptions(Installation{Kind: options.Kind})
		if err != nil {
			return nil, err
		}
		options.Root = defaults[0].Root
	}
	options, err := normalizeNativeArchiveOptions(options)
	if err != nil {
		return nil, err
	}
	if options.Kind == KindCursor && options.Format != "" && options.Format != "cursor" && options.Format != "cursor-cli" && options.Format != "cursor-gui" && options.Format != "cursor-ide" {
		return nil, ErrNotSupported
	}
	return &fileNativeArchive{options: options}, nil
}

func archiveDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
func archiveRefKey(ref NativeSessionRef) string {
	return string(ref.Kind) + "\x00" + ref.ProfileID + "\x00" + ref.ID + "\x00" + ref.SubagentID
}
func (a *fileNativeArchive) validRef(ref NativeSessionRef) bool {
	return ref.Kind == a.options.Kind && ref.ProfileID == a.options.ProfileID && canonicalUUID(ref.ID) &&
		(ref.SubagentID == "" || a.options.Kind == KindClaude && safeArchiveComponent(ref.SubagentID))
}
func safeArchiveComponent(value string) bool {
	if len(value) == 0 || len(value) > 128 || value == "." || value == ".." {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// WalkDir never follows directory links. A file link is likewise excluded so
// a native store cannot cause arbitrary files outside that store to be read.
func archiveWalk(ctx context.Context, root string, visit func(string, fs.DirEntry) error) error {
	const maxArchiveEntries = 100000
	seen := 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		seen++
		if seen > maxArchiveEntries {
			return ErrNativeArchiveIO
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if path == root && os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return ErrNativeArchiveIO
		}
		return visit(path, entry)
	})
	if err != nil && ctx.Err() == nil {
		return ErrNativeArchiveIO
	}
	return err
}

func (a *fileNativeArchive) candidates(ctx context.Context, includeSubagents bool) (map[string]*archiveCandidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	result := make(map[string]*archiveCandidate)
	add := func(id, child, path string, archived bool) error {
		if !canonicalUUID(id) || child != "" && !safeArchiveComponent(child) {
			return nil
		}
		if err := archivePathWithin(a.options.Root, path); err != nil {
			return ErrNativeArchiveIO
		}
		info, err := os.Stat(path)
		if err != nil {
			return ErrNativeArchiveIO
		}
		ref := NativeSessionRef{Kind: a.options.Kind, ProfileID: a.options.ProfileID, ID: id, SubagentID: child}
		key := archiveRefKey(ref)
		previous := result[key]
		if previous != nil && a.options.Kind != KindClaude {
			previous.ambiguous = true
			return nil
		}
		d := NativeSessionDescriptor{Ref: ref, UpdatedAt: info.ModTime().UTC(), Archived: archived,
			Capabilities: NativeSessionCapabilities{ListSessions: true, ReadHistory: nativeHistoryKind(a.options.Kind), ResumeExact: child == ""}}
		if child != "" {
			parent := ref
			parent.SubagentID = ""
			d.Parent = &parent
		}
		candidate := &archiveCandidate{descriptor: d, path: path}
		if a.options.Kind == KindCodex || a.options.Kind == KindClaude {
			if err := a.readHeadMetadata(ctx, path, candidate); err != nil {
				return err
			}
		}
		if a.options.Kind == KindClaude {
			rel, err := filepath.Rel(filepath.Join(a.options.Root, "projects"), path)
			if err != nil {
				return ErrNativeArchiveIO
			}
			stored := claudeTranscriptCopy{path: path, folder: strings.SplitN(rel, string(filepath.Separator), 2)[0], size: info.Size(), descriptor: candidate.descriptor}
			if previous != nil {
				previous.ambiguous = true
				previous.copies = append(previous.copies, stored)
				return nil
			}
			candidate.copies = []claudeTranscriptCopy{stored}
		}
		result[key] = candidate
		return nil
	}
	switch a.options.Kind {
	case KindClaude:
		root := filepath.Join(a.options.Root, "projects")
		err := archiveWalk(ctx, root, func(path string, entry fs.DirEntry) error {
			if entry.IsDir() || filepath.Ext(path) != ".jsonl" {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return ErrNativeArchiveIO
			}
			parts := strings.Split(rel, string(filepath.Separator))
			if len(parts) == 2 {
				return add(strings.TrimSuffix(parts[1], ".jsonl"), "", path, false)
			}
			if includeSubagents && len(parts) == 4 && parts[2] == "subagents" && strings.HasPrefix(parts[3], "agent-") {
				return add(parts[1], strings.TrimSuffix(strings.TrimPrefix(parts[3], "agent-"), ".jsonl"), path, false)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	case KindCodex:
		for _, directory := range []string{"sessions", "archived_sessions"} {
			err := archiveWalk(ctx, filepath.Join(a.options.Root, directory), func(path string, entry fs.DirEntry) error {
				if entry.IsDir() || filepath.Ext(path) != ".jsonl" {
					return nil
				}
				base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
				if len(base) < 36 {
					return nil
				}
				id := base[len(base)-36:]
				return add(id, "", path, directory == "archived_sessions")
			})
			if err != nil {
				return nil, err
			}
		}
	case KindAgyCLI:
		if err := a.addAgyNativeSources(ctx, result); err != nil {
			return nil, err
		}
		if err := a.readAgyProtoCatalogMetadata(ctx, result); err != nil {
			return nil, err
		}
	case KindCursor:
		if err := a.addCursorNativeSources(ctx, result); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// Resolve every ancestor, including manually addressed catalog source paths.
// WalkDir alone cannot protect a path with a symlink in an intermediate part.
func archivePathWithin(root, path string) error {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return ErrNativeArchiveIO
	}
	return nil
}

func (a *fileNativeArchive) readHeadMetadata(ctx context.Context, path string, candidate *archiveCandidate) error {
	descriptor := &candidate.descriptor
	file, err := os.Open(path)
	if err != nil {
		return ErrNativeArchiveIO
	}
	defer file.Close()
	if a.options.Kind == KindClaude {
		return readClaudeCatalogMetadata(ctx, file, candidate)
	}
	line, prefix, err := bufio.NewReaderSize(io.LimitReader(file, 65536), 65536).ReadLine()
	if err != nil {
		if err == io.EOF {
			return nil
		}
		return ErrNativeArchiveIO
	}
	if prefix {
		return nil
	}
	var frame map[string]json.RawMessage
	if json.Unmarshal(line, &frame) != nil {
		return nil
	}
	var payload map[string]json.RawMessage
	_ = json.Unmarshal(frame["payload"], &payload)
	if archiveString(frame, "type") == "session_meta" {
		if id := archiveString(payload, "id"); id != "" && id != descriptor.Ref.ID {
			descriptor.Capabilities.ResumeExact = false
			descriptor.Capabilities.ReadHistory = false
			return nil
		}
		descriptor.Cwd = archiveString(payload, "cwd")
		descriptor.Model = archiveString(payload, "model")
		_ = json.Unmarshal(payload["timestamp"], &descriptor.CreatedAt)
	}
	return nil
}

type archiveCursor struct {
	Version  int    `json:"v"`
	Scope    string `json:"s"`
	Revision string `json:"r"`
	Index    int    `json:"i"`
	// History cursors also pin the view and the indexed transcript extent;
	// Path addresses one JSON string inside a record for text windows.
	View string   `json:"view,omitempty"`
	Leaf string   `json:"leaf,omitempty"`
	Size int64    `json:"n,omitempty"`
	Path []string `json:"p,omitempty"`
}

func encodeArchiveCursor(cursor archiveCursor) string {
	raw, _ := json.Marshal(cursor)
	return base64.RawURLEncoding.EncodeToString(raw)
}
func decodeArchiveCursor(raw string) (archiveCursor, error) {
	var c archiveCursor
	if len(raw) > 8192 {
		return c, ErrInvalidHistoryCursor
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || json.Unmarshal(data, &c) != nil || c.Version != 1 || c.Index < 0 {
		return c, ErrInvalidHistoryCursor
	}
	return c, nil
}
func archiveLimit(value, defaultValue, max int) (int, error) {
	if value == 0 {
		return defaultValue, nil
	}
	if value < 1 || value > max {
		return 0, ErrInvalidHistoryCursor
	}
	return value, nil
}

func (a *fileNativeArchive) ListSessions(ctx context.Context, options NativeSessionListOptions) (NativeSessionPage, error) {
	if err := ctx.Err(); err != nil {
		return NativeSessionPage{}, err
	}
	limit, err := archiveLimit(options.Limit, 50, 200)
	if err != nil {
		return NativeSessionPage{}, err
	}
	scope := archiveDigest(string(a.options.Kind) + a.options.ProfileID + strconv.FormatBool(options.IncludeSubagents))
	if page, hit, err := a.catalog.read(options.Cursor, scope, limit); hit || err != nil {
		return page, err
	}
	candidates, err := a.candidates(ctx, options.IncludeSubagents)
	if err != nil {
		return NativeSessionPage{}, err
	}
	items := make([]NativeSessionDescriptor, 0, len(candidates))
	for _, candidate := range candidates {
		if len(candidate.copies) > 1 {
			preferClaudeHomeCopy(candidate)
		}
		d := candidate.descriptor
		if candidate.ambiguous {
			d.Capabilities.ReadHistory = false
			d.Capabilities.ResumeExact = false
		}
		items = append(items, d)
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
		c, err := decodeArchiveCursor(options.Cursor)
		if err != nil || c.Scope != scope {
			return NativeSessionPage{}, ErrInvalidHistoryCursor
		}
		if c.Revision != revision {
			return NativeSessionPage{}, ErrNativeHistoryChanged
		}
		start = c.Index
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

func (a *fileNativeArchive) candidate(ctx context.Context, ref NativeSessionRef) (*archiveCandidate, error) {
	if !a.validRef(ref) {
		return nil, ErrNativeSessionNotFound
	}
	candidates, err := a.candidates(ctx, ref.SubagentID != "")
	if err != nil {
		return nil, err
	}
	candidate := candidates[archiveRefKey(ref)]
	if candidate == nil {
		return nil, ErrNativeSessionNotFound
	}
	if len(candidate.copies) > 1 {
		if err := verifyClaudeHomeCopy(ctx, candidate); err != nil {
			return nil, err
		}
		if candidate.ambiguous {
			return nil, errClaudeCopiesDiverge
		}
	}
	if candidate.ambiguous {
		return nil, ErrNativeSessionAmbiguous
	}
	return candidate, nil
}

func (a *fileNativeArchive) DescribeSession(ctx context.Context, ref NativeSessionRef) (NativeSessionDescriptor, error) {
	candidate, err := a.candidate(ctx, ref)
	if err != nil {
		return NativeSessionDescriptor{}, err
	}
	return candidate.descriptor, nil
}
