// SPDX-License-Identifier: MIT
// Copyright (c) 2026 Quardexus

// Package acp implements an Agent Client Protocol (ACP v1) client over stdio
// JSON-RPC 2.0, matching https://github.com/agentclientprotocol/agent-client-protocol
// (schema/v1). Hosts supply permissions, workspace confinement, and optional
// interactive callbacks; transport and framing live solely here.
package acp

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const ProtocolVersion = 1

const (
	ErrCodeAuthRequired      = -32000
	ErrCodeResourceNotFound  = -32002
	ErrCodeRequestCancelled  = -32800
	ErrCodeMethodNotFound    = -32601
	ErrCodeInvalidParams     = -32602
	ErrCodeInternalError     = -32603
	DefaultHandshakeTimeout  = 20 * time.Second
	DefaultCancelGracePeriod = 3 * time.Second
	MaxFrameBytes            = 16 << 20 // 16 MiB
	MaxStderrBytes           = 16 << 10 // 16 KiB ring tail
)

var (
	ErrAuthRequired     = errors.New("acp authentication required")
	ErrResourceNotFound = errors.New("acp resource not found")
	ErrCancelled        = errors.New("acp request cancelled")
	ErrProtocol         = errors.New("acp protocol error")
	ErrClosed           = errors.New("acp client closed")
)

// RPCError represents a JSON-RPC 2.0 error returned by an ACP agent.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("acp error %d: %s", e.Code, e.Message)
}

func (e *RPCError) Unwrap() error {
	if e == nil {
		return nil
	}
	switch e.Code {
	case ErrCodeAuthRequired:
		return ErrAuthRequired
	case ErrCodeResourceNotFound:
		return ErrResourceNotFound
	case ErrCodeRequestCancelled:
		return ErrCancelled
	default:
		return ErrProtocol
	}
}

// AuthRequiredError wraps a -32000 JSON-RPC error with advertised auth methods.
type AuthRequiredError struct {
	RPCError
	AuthMethods []AuthMethod `json:"auth_methods,omitempty"`
}

func (e *AuthRequiredError) Error() string {
	if e == nil {
		return ErrAuthRequired.Error()
	}
	return fmt.Sprintf("%s: %s", ErrAuthRequired.Error(), e.Message)
}

func (e *AuthRequiredError) Unwrap() error { return ErrAuthRequired }

type ClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type FSCapabilities struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

type ClientCapabilities struct {
	FS       FSCapabilities `json:"fs"`
	Terminal bool           `json:"terminal"`
}

type InitializeParams struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientInfo         ClientInfo         `json:"clientInfo"`
	ClientCapabilities ClientCapabilities `json:"clientCapabilities"`
}

type PromptCapabilities struct {
	Image           bool `json:"image,omitempty"`
	Audio           bool `json:"audio,omitempty"`
	EmbeddedContext bool `json:"embeddedContext,omitempty"`
}

type SessionCapabilities struct {
	List   json.RawMessage `json:"list,omitempty"`
	Resume json.RawMessage `json:"resume,omitempty"`
	Close  json.RawMessage `json:"close,omitempty"`
	Delete json.RawMessage `json:"delete,omitempty"`
}

type AgentCapabilities struct {
	LoadSession         bool                `json:"loadSession,omitempty"`
	PromptCapabilities  PromptCapabilities  `json:"promptCapabilities,omitempty"`
	SessionCapabilities SessionCapabilities `json:"sessionCapabilities,omitempty"`
}

func (c AgentCapabilities) CanResume() bool {
	return len(c.SessionCapabilities.Resume) > 0 && string(c.SessionCapabilities.Resume) != "null" && string(c.SessionCapabilities.Resume) != "false"
}

func (c AgentCapabilities) CanList() bool {
	return len(c.SessionCapabilities.List) > 0 && string(c.SessionCapabilities.List) != "null" && string(c.SessionCapabilities.List) != "false"
}

func (c AgentCapabilities) CanClose() bool {
	return len(c.SessionCapabilities.Close) > 0 && string(c.SessionCapabilities.Close) != "null" && string(c.SessionCapabilities.Close) != "false"
}

type AgentInfo struct {
	Name    string `json:"name,omitempty"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version,omitempty"`
}

type AuthMethod struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

type InitializeResult struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities,omitempty"`
	AgentInfo         AgentInfo         `json:"agentInfo,omitempty"`
	AuthMethods       []AuthMethod      `json:"authMethods,omitempty"`
}

type ConfigOptionValue struct {
	Value       string `json:"value"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

type SessionConfigOption struct {
	ID           string              `json:"id"`
	Name         string              `json:"name,omitempty"`
	Description  string              `json:"description,omitempty"`
	Category     string              `json:"category,omitempty"`
	Type         string              `json:"type,omitempty"`
	CurrentValue json.RawMessage     `json:"currentValue,omitempty"`
	Options      []ConfigOptionValue `json:"options,omitempty"`
}

type ModelInfo struct {
	ModelID     string `json:"modelId"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

type SessionModelState struct {
	AvailableModels []ModelInfo `json:"availableModels,omitempty"`
	CurrentModelID  string      `json:"currentModelId,omitempty"`
}

type SessionMode struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

type SessionModeState struct {
	AvailableModes []SessionMode `json:"availableModes,omitempty"`
	CurrentModeID  string        `json:"currentModeId,omitempty"`
}

type SessionResponse struct {
	SessionID     string                `json:"sessionId"`
	ConfigOptions []SessionConfigOption `json:"configOptions,omitempty"`
	Models        *SessionModelState    `json:"models,omitempty"`
	Modes         *SessionModeState     `json:"modes,omitempty"`
}

type SessionSummary struct {
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd,omitempty"`
	Title     string `json:"title,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

type SessionListResult struct {
	Sessions   []SessionSummary `json:"sessions"`
	NextCursor string           `json:"nextCursor,omitempty"`
}

type ContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	URI      string `json:"uri,omitempty"`
	Name     string `json:"name,omitempty"`
}

type PromptResult struct {
	StopReason string `json:"stopReason"`
}

type Usage struct {
	InputTokens  int64 `json:"inputTokens,omitempty"`
	OutputTokens int64 `json:"outputTokens,omitempty"`
	CachedTokens int64 `json:"cachedTokens,omitempty"`
	Used         int64 `json:"used,omitempty"`
	Size         int64 `json:"size,omitempty"`
}

type MCPServer struct {
	Type    string   `json:"type,omitempty"`
	Name    string   `json:"name"`
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	Env     []EnvVar `json:"env,omitempty"`
	URL     string   `json:"url,omitempty"`
	Headers []EnvVar `json:"headers,omitempty"`
}

type PlanEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority,omitempty"`
	Status   string `json:"status,omitempty"`
}

type ToolCallLocation struct {
	Path string `json:"path"`
	Line *int   `json:"line,omitempty"`
}

type ToolCallContent struct {
	Type       string        `json:"type"` // "content" | "diff" | "terminal"
	Content    *ContentBlock `json:"content,omitempty"`
	Path       string        `json:"path,omitempty"`
	OldText    *string       `json:"oldText,omitempty"`
	NewText    *string       `json:"newText,omitempty"`
	TerminalID string        `json:"terminalId,omitempty"`
}

type SessionUpdate struct {
	SessionUpdate string                `json:"sessionUpdate"`
	Content       *ContentBlock         `json:"-"`
	ToolContent   []ToolCallContent     `json:"-"`
	Locations     []ToolCallLocation    `json:"locations,omitempty"`
	PlanEntries   []PlanEntry           `json:"-"`
	ToolCallID    string                `json:"toolCallId,omitempty"`
	Title         string                `json:"title,omitempty"`
	Kind          string                `json:"kind,omitempty"`
	Status        string                `json:"status,omitempty"`
	RawInput      json.RawMessage       `json:"rawInput,omitempty"`
	RawOutput     json.RawMessage       `json:"rawOutput,omitempty"`
	ConfigOptions []SessionConfigOption `json:"configOptions,omitempty"`
	CurrentModeID string                `json:"currentModeId,omitempty"`
	Entries       json.RawMessage       `json:"entries,omitempty"`
	Used          int64                 `json:"used,omitempty"`
	Size          int64                 `json:"size,omitempty"`
	Usage         *Usage                `json:"usage,omitempty"`
}

func (u *SessionUpdate) UnmarshalJSON(data []byte) error {
	type sessionUpdateAlias SessionUpdate
	var raw struct {
		sessionUpdateAlias
		RawContent json.RawMessage `json:"content,omitempty"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*u = SessionUpdate(raw.sessionUpdateAlias)
	trimmed := raw.RawContent
	for len(trimmed) > 0 && (trimmed[0] == ' ' || trimmed[0] == '\t' || trimmed[0] == '\r' || trimmed[0] == '\n') {
		trimmed = trimmed[1:]
	}
	if len(trimmed) > 0 {
		switch trimmed[0] {
		case '{':
			var block ContentBlock
			if err := json.Unmarshal(trimmed, &block); err != nil {
				return err
			}
			u.Content = &block
		case '[':
			var items []ToolCallContent
			if err := json.Unmarshal(trimmed, &items); err != nil {
				return err
			}
			u.ToolContent = items
		}
	}
	if u.SessionUpdate == "plan" && len(u.Entries) > 0 {
		var entries []PlanEntry
		if json.Unmarshal(u.Entries, &entries) == nil {
			u.PlanEntries = entries
		}
	}
	return nil
}

func (u SessionUpdate) MarshalJSON() ([]byte, error) {
	type sessionUpdateAlias SessionUpdate
	out := struct {
		sessionUpdateAlias
		Content any `json:"content,omitempty"`
	}{
		sessionUpdateAlias: sessionUpdateAlias(u),
	}
	if u.Content != nil {
		out.Content = u.Content
	} else if len(u.ToolContent) > 0 {
		out.Content = u.ToolContent
	}
	return json.Marshal(out)
}

type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name,omitempty"`
	Kind     string `json:"kind"` // allow_once, allow_always, reject_once, reject_always
}

type ToolCallSummary struct {
	ToolCallID string          `json:"toolCallId,omitempty"`
	Title      string          `json:"title,omitempty"`
	Kind       string          `json:"kind,omitempty"`
	Status     string          `json:"status,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
}

type RequestPermissionParams struct {
	SessionID string             `json:"sessionId"`
	ToolCall  ToolCallSummary    `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
}

type RequestPermissionOutcome struct {
	Outcome  string `json:"outcome"` // "selected" | "cancelled"
	OptionID string `json:"optionId,omitempty"`
}

type RequestPermissionResult struct {
	Outcome RequestPermissionOutcome `json:"outcome"`
}

type ReadTextFileParams struct {
	SessionID string `json:"sessionId"`
	Path      string `json:"path"`
	Line      *int   `json:"line,omitempty"`
	Limit     *int   `json:"limit,omitempty"`
}

type WriteTextFileParams struct {
	SessionID string `json:"sessionId"`
	Path      string `json:"path"`
	Content   string `json:"content"`
}

type TerminalCreateParams struct {
	SessionID       string            `json:"sessionId"`
	Command         string            `json:"command"`
	Args            []string          `json:"args,omitempty"`
	Env             []EnvVar          `json:"env,omitempty"`
	Cwd             string            `json:"cwd,omitempty"`
	OutputByteLimit *int              `json:"outputByteLimit,omitempty"`
}

type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type TerminalIDParams struct {
	SessionID  string `json:"sessionId"`
	TerminalID string `json:"terminalId"`
}

// ConfigStringValue decodes a string currentValue from a SessionConfigOption.
func (o SessionConfigOption) ConfigStringValue() string {
	var s string
	if len(o.CurrentValue) == 0 || json.Unmarshal(o.CurrentValue, &s) != nil {
		return ""
	}
	return s
}

// ExtractModels reads available models and reasoning efforts from an ACP session
// response using standard configOptions (category="model" / "thought_level")
// and falling back to legacy models metadata when present.
func ExtractModels(options []SessionConfigOption, legacy *SessionModelState) (models []ModelInfo, currentModel string, modelConfigID string, efforts []ConfigOptionValue, currentEffort string, effortConfigID string) {
	for _, opt := range options {
		switch opt.Category {
		case "model":
			modelConfigID = opt.ID
			currentModel = opt.ConfigStringValue()
			for _, v := range opt.Options {
				models = append(models, ModelInfo{ModelID: v.Value, Name: v.Name, Description: v.Description})
			}
		case "thought_level":
			effortConfigID = opt.ID
			currentEffort = opt.ConfigStringValue()
			efforts = append(efforts, opt.Options...)
		}
	}
	if len(models) == 0 && legacy != nil {
		models = append(models, legacy.AvailableModels...)
		if currentModel == "" {
			currentModel = legacy.CurrentModelID
		}
	}
	return models, currentModel, modelConfigID, efforts, currentEffort, effortConfigID
}
