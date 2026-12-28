// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

// Package agentkit defines the portable agent integration contract shared by
// Quardexus hosts such as Multidex. It deliberately contains no UI or host
// policy: applications keep ownership of prompts, permissions and rendering,
// while providers share identities, discovery, sessions and normalized events.
package agentkit

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Kind identifies a provider implementation. GUI and CLI surfaces that can be
// controlled by one provider may share a kind; independently controllable
// surfaces (Antigravity GUI and AGY CLI) have distinct kinds.
type Kind string

const (
	KindClaude      Kind = "claude"
	KindCodex       Kind = "codex"
	KindCodexGUI    Kind = "codex-gui"
	KindCursor      Kind = "cursor"
	KindCursorGUI   Kind = "cursor-gui"
	KindAntigravity Kind = "antigravity"
	KindAgyCLI      Kind = "agy"
	// Deprecated: Gemini CLI was discontinued in favor of Antigravity (agy).
	KindGemini Kind = "gemini"
	// KindAGY is kept for source compatibility with early adopters.
	KindAGY = KindAgyCLI
)

// Protocol names the native machine protocol behind an agent surface.
type Protocol string

const (
	ProtocolClaudeStreamJSON Protocol = "claude-stream-json"
	ProtocolCodexExecJSONL   Protocol = "codex-exec-jsonl"
	ProtocolCodexAppServer   Protocol = "codex-app-server"
	ProtocolAntigravityCDP   Protocol = "antigravity-cdp"
	ProtocolChromiumCDP      Protocol = "chromium-cdp"
	ProtocolAgyPrint         Protocol = "agy-print"
	ProtocolCursorPrint      Protocol = "cursor-print"
	// Deprecated: Gemini CLI was discontinued in favor of Antigravity (agy).
	ProtocolGeminiJSONL Protocol = "gemini-jsonl"
	ProtocolACP         Protocol = "acp"
)

// Surface describes how an installed agent is controlled.
type Surface string

const (
	SurfaceCLI Surface = "cli"
	SurfaceGUI Surface = "gui"
	SurfaceAPI Surface = "api"
)

// EventKind is the normalized type of a transcript item.
type EventKind string

const (
	EvStatus             EventKind = "status"
	EvUser               EventKind = "user"
	EvAssistant          EventKind = "assistant"
	EvDelta              EventKind = "delta"
	EvToolUse            EventKind = "tool_use"
	EvToolResult         EventKind = "tool_result"
	EvError              EventKind = "error"
	EvDone               EventKind = "done"
	EvThought            EventKind = "thought"
	EvPlan               EventKind = "plan"
	EvUsage              EventKind = "usage"
	EvSessionState       EventKind = "session_state"
	EvPermissionRequest  EventKind = "permission_request"
	EvPermissionResolved EventKind = "permission_resolved"
)

// Event is the provider-independent transcript item consumed by every host.
type Event struct {
	SessionID string          `json:"session_id,omitempty"`
	Provider  Kind            `json:"provider"`
	Kind      EventKind       `json:"kind"`
	Text      string          `json:"text,omitempty"`
	Tool      string          `json:"tool,omitempty"`
	ToolInput json.RawMessage `json:"tool_input,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	Ts        time.Time       `json:"ts"`
	RequestID string          `json:"request_id,omitempty"`
}

// Capabilities lets hosts expose only operations a provider can perform.
type Capabilities struct {
	CanSpawn     bool `json:"can_spawn"`
	CanAttach    bool `json:"can_attach"`
	CanInterrupt bool `json:"can_interrupt"`
	CanResume    bool `json:"can_resume"`
	CanSetEffort bool `json:"can_set_effort,omitempty"`
	// CanCompact reports on-demand compaction of a native session's context;
	// NativeCompactionFor says how each kind performs it.
	CanCompact bool `json:"can_compact,omitempty"`
}

// AgentInfo is the detection result returned by a registered Provider.
type AgentInfo struct {
	Kind         Kind              `json:"kind"`
	DisplayName  string            `json:"display_name"`
	Surface      Surface           `json:"surface,omitempty"`
	Protocol     Protocol          `json:"protocol,omitempty"`
	Path         string            `json:"path,omitempty"`
	Version      string            `json:"version,omitempty"`
	Detected     bool              `json:"detected"`
	Capabilities Capabilities      `json:"capabilities"`
	DetectError  string            `json:"detect_error,omitempty"`
	Note         string            `json:"note,omitempty"`
	Args         []string          `json:"args,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
}

// SpawnOpts is provider-independent session configuration.
type SpawnOpts struct {
	Cwd            string
	Model          string
	Effort         string // empty inherits the native default; providers must validate non-empty values
	Permissions    Permissions
	InitialPrompt  string
	AllowedTools   []string
	Env            map[string]string
	ConversationID string
}

// SessionInfo is the wire description of a live or attached session.
type SessionInfo struct {
	ID               string    `json:"id"`
	Provider         Kind      `json:"provider"`
	Model            string    `json:"model,omitempty"`
	Effort           string    `json:"effort,omitempty"`
	Surface          Surface   `json:"surface,omitempty"`
	Cwd              string    `json:"cwd"`
	StartedAt        time.Time `json:"started_at"`
	Mode             string    `json:"mode"`
	ParentID         string    `json:"parent_id,omitempty"`
	AgentType        string    `json:"agent_type,omitempty"`
	Description      string    `json:"description,omitempty"`
	ConversationID   string    `json:"conversation_id,omitempty"`
	ConversationURL  string    `json:"conversation_url,omitempty"`
	ConversationName string    `json:"conversation_name,omitempty"`
	Originator       string    `json:"originator,omitempty"`
}

// Session is the common per-conversation control surface.
type Session interface {
	ID() string
	Info() SessionInfo
	Events() <-chan Event
	Send(ctx context.Context, text string) error
	Interrupt() error
	Close() error
}

// Provider is a pluggable agent integration.
type Provider interface {
	Kind() Kind
	Detect(ctx context.Context) AgentInfo
	Spawn(ctx context.Context, opts SpawnOpts) (Session, error)
	Attach(ctx context.Context, source string) (Session, error)
}

var (
	ErrNotSupported     = errors.New("operation not supported by this provider")
	ErrAttachReadOnly   = errors.New("attached sessions are read-only")
	ErrAgentNotDetected = errors.New("agent not detected on this host")
	ErrSessionClosed    = errors.New("session is closed")
)
