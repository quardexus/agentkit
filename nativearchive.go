// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// NativeSessionRef addresses retained native data, not a host conversation.
// Kind is canonical across transport aliases (codex and codex-gui share codex).
// ProfileID identifies a physical store, never an executable or CLI version.
// SubagentID selects a child archive; it does not make that child resumable.
type NativeSessionRef struct {
	Kind       Kind   `json:"kind"`
	ProfileID  string `json:"profile_id"`
	ID         string `json:"id"`
	SubagentID string `json:"subagent_id,omitempty"`
}

type NativeSessionCapabilities struct {
	ListSessions bool `json:"list_sessions"`
	// ReadHistory reports that ReadHistory/ReadRecord can serve this session.
	// Built-in catalogs set it for Claude and Codex transcripts only.
	ReadHistory bool `json:"read_history"`
	ResumeExact bool `json:"resume_exact"`
}

type NativeSessionDescriptor struct {
	Ref          NativeSessionRef          `json:"ref"`
	Title        string                    `json:"title,omitempty"`
	Cwd          string                    `json:"cwd,omitempty"`
	Model        string                    `json:"model,omitempty"`
	CreatedAt    time.Time                 `json:"created_at,omitempty"`
	UpdatedAt    time.Time                 `json:"updated_at,omitempty"`
	Parent       *NativeSessionRef         `json:"parent,omitempty"`
	Archived     bool                      `json:"archived,omitempty"`
	Capabilities NativeSessionCapabilities `json:"capabilities"`
}

type NativeSessionListOptions struct {
	Cursor           string
	Limit            int
	IncludeSubagents bool
}

type NativeSessionPage struct {
	Sessions   []NativeSessionDescriptor `json:"sessions"`
	NextCursor string                    `json:"next_cursor,omitempty"`
}

const (
	NativeHistoryArchive      = "archive"
	NativeHistoryResumeBranch = "resume_branch"
	NativeHistoryComplete     = "complete"
	NativeHistoryPartial      = "partial"
	NativeHistoryUnknown      = "unknown"
)

// NativeHistoryCoverage says whether a history snapshot is complete or which
// source defects (malformed, oversized or unterminated records, broken parent
// links) make it partial.
type NativeHistoryCoverage struct {
	State   string   `json:"state"`
	Reasons []string `json:"reasons,omitempty"`
}

type NativeHistorySnapshot struct {
	ID       string                `json:"id"`
	Revision string                `json:"revision"`
	View     string                `json:"view"`
	LeafID   string                `json:"leaf_id,omitempty"`
	Coverage NativeHistoryCoverage `json:"coverage"`
}

type NativeHistoryOptions struct {
	Cursor   string
	Limit    int
	MaxBytes int
	View     string
	LeafID   string
}

// NativeContentBlock is one normalized part of a history item. A body too large
// for the page is replaced by TextRef (decoded text) or RawRef (exact record
// bytes), both read through ReadRecord.
type NativeContentBlock struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	TextRef   string          `json:"text_ref,omitempty"`
	Tool      string          `json:"tool,omitempty"`
	Name      string          `json:"name,omitempty"`
	CallID    string          `json:"call_id,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	Output    json.RawMessage `json:"output,omitempty"`
	URL       string          `json:"url,omitempty"`
	MIMEType  string          `json:"mime_type,omitempty"`
	Truncated bool            `json:"truncated,omitempty"`
	Raw       json.RawMessage `json:"raw,omitempty"`
	RawRef    string          `json:"raw_ref,omitempty"`
	// textPath locates the block's string inside its record for TextRef.
	textPath []string
}

type NativeHistoryItem struct {
	ID              string               `json:"id"`
	NativeID        string               `json:"native_id,omitempty"`
	Ordinal         int64                `json:"ordinal"`
	Role            string               `json:"role"`
	NativeType      string               `json:"native_type"`
	Timestamp       string               `json:"timestamp,omitempty"`
	ParentID        string               `json:"parent_id,omitempty"`
	LogicalParentID string               `json:"logical_parent_id,omitempty"`
	BranchID        string               `json:"branch_id,omitempty"`
	Sidechain       bool                 `json:"sidechain,omitempty"`
	Blocks          []NativeContentBlock `json:"blocks"`
	Raw             json.RawMessage      `json:"raw,omitempty"`
	RawRef          string               `json:"raw_ref,omitempty"`
}

type NativeHistoryPage struct {
	Version    string                `json:"version"`
	Session    NativeSessionRef      `json:"session"`
	Snapshot   NativeHistorySnapshot `json:"snapshot"`
	Items      []NativeHistoryItem   `json:"items"`
	NextCursor string                `json:"next_cursor,omitempty"`
}

// NativeRecordPage is one window of a record and measures offsets in bytes.
// Raw record Data uses
// JSON's base64 encoding for []byte, so arbitrary UTF-8 boundaries are lossless.
// A text_ref returns Text with UTF-8-aligned byte boundaries instead. Callers
// advance with NextOffset; no text is silently cut off.
type NativeRecordPage struct {
	Unit       string `json:"unit"`
	Data       []byte `json:"data,omitempty"`
	Text       string `json:"text,omitempty"`
	Offset     int64  `json:"offset"`
	NextOffset int64  `json:"next_offset"`
	TotalBytes int64  `json:"total_bytes"`
	EOF        bool   `json:"eof"`
}

// NativeArchive is a catalog of retained native sessions. Provider, Session,
// native exact resume and legacy Attach retain their contracts. No operation
// here starts inference or restores context. The provider owns its context.
//
// Listing reads metadata only. ReadHistory and ReadRecord are optional and
// read a transcript only when called: built-in catalogs serve Claude and Codex
// JSONL transcripts and return ErrNotSupported for other stores.
type NativeArchive interface {
	ListSessions(context.Context, NativeSessionListOptions) (NativeSessionPage, error)
	DescribeSession(context.Context, NativeSessionRef) (NativeSessionDescriptor, error)
	ReadHistory(context.Context, NativeSessionRef, NativeHistoryOptions) (NativeHistoryPage, error)
	ReadRecord(context.Context, NativeSessionRef, string, int64, int) (NativeRecordPage, error)
}

// Root is trusted host configuration: never accept a path from an HTTP caller.
// Claude: config directory containing projects; Codex: CODEX_HOME containing
// sessions/archived_sessions; AGY: app-data directory containing conversations
// and brain. Cursor CLI: config directory containing chats.
// ProfileID may be supplied by a host's stable profile registry. Empty derives
// an opaque identity from the canonical store path, independent of CLI version.
type NativeArchiveOptions struct {
	Kind      Kind
	Root      string
	ProfileID string
	Format    string
}

var (
	ErrNativeSessionNotFound = errors.New("native session archive not found")
	ErrNativeHistoryChanged  = errors.New("native session archive changed; start a new snapshot")
	ErrInvalidHistoryCursor  = errors.New("invalid native history cursor")
	ErrInvalidNativeArchive  = errors.New("invalid native archive configuration")
	ErrNativeArchiveIO       = errors.New("native session archive is unreadable")
	// ErrNativeSessionAmbiguous reports several stored copies of one native ID
	// when none is provably the copy its CLI resumes with the complete history.
	ErrNativeSessionAmbiguous = errors.New("native session has conflicting stored copies")
)

// CanonicalNativeKind identifies a native store family, not a transport.
func CanonicalNativeKind(kind Kind) Kind {
	switch kind {
	case KindCodexGUI:
		return KindCodex
	case KindAntigravity:
		return KindAgyCLI
	case KindCursorGUI:
		return KindCursor
	default:
		return kind
	}
}

// Provider adapters register only during package initialization. This is not
// mutable host policy and does not alter the existing provider registry.
var nativeArchiveOpeners = map[Kind]func(NativeArchiveOptions) (NativeArchive, error){}

func OpenNativeArchive(options NativeArchiveOptions) (NativeArchive, error) {
	if options.Format == "" && options.Kind == KindCursorGUI {
		options.Format = string(KindCursorGUI)
	}
	if options.Root == "" {
		defaults, err := DefaultNativeArchiveOptions(Installation{Kind: options.Kind})
		if err != nil {
			return nil, err
		}
		options.Root = defaults[0].Root
		if options.Format == "" {
			options.Format = defaults[0].Format
		}
	}
	options.Kind = CanonicalNativeKind(options.Kind)
	if open := nativeArchiveOpeners[options.Kind]; open != nil {
		return open(options)
	}
	return nil, ErrNotSupported
}
