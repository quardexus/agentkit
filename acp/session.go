// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/quardexus/agentkit"
)

// TurnOptions controls one high-level ACP turn over a Client.
type TurnOptions struct {
	SessionID  string // empty creates a new session; non-empty loads/resumes
	Cwd        string
	Model      string
	Effort     string
	Mode       string
	MCPServers []MCPServer
	Prompt     []ContentBlock
	OnSession  func(sessionID string) error
	OnDispatch func() error
	OnDelta    func(text string)
	OnThought  func(text string)
	OnToolCall func(update SessionUpdate)
	OnUsage    func(usage Usage)
}

// TurnOutcome summarizes the result of a high-level ACP turn.
type TurnOutcome struct {
	SessionID     string
	Text          string
	Thought       string
	StopReason    string
	InputNotSent  bool
	Reseeded      bool
	Usage         *Usage
	Models        []ModelInfo
	Efforts       []ConfigOptionValue
	Modes         *SessionModeState
	ConfigOptions []SessionConfigOption
}

// RunTurn runs initialize (if needed), creates or resumes/loads a session,
// applies model/effort configOptions when requested, and executes session/prompt.
// If SessionID cannot be resumed (-32002), allowReseed controls whether a fresh
// session is created automatically.
func (c *Client) RunTurn(ctx context.Context, opts TurnOptions, allowReseed bool) (TurnOutcome, error) {
	outcome := TurnOutcome{InputNotSent: true}
	initRes := c.InitResult()
	if initRes.ProtocolVersion == 0 {
		var err error
		initRes, err = c.Initialize(ctx)
		if err != nil {
			return outcome, err
		}
	}

	var (
		sessResp SessionResponse
		err      error
	)
	servers := opts.MCPServers
	if len(servers) == 0 {
		servers = c.opts.MCPServers
	}
	if opts.SessionID != "" {
		if initRes.AgentCapabilities.CanResume() {
			sessResp, err = c.ResumeSession(ctx, opts.SessionID, opts.Cwd)
		} else if initRes.AgentCapabilities.LoadSession {
			sessResp, err = c.LoadSessionWithMCP(ctx, opts.SessionID, opts.Cwd, servers)
		} else {
			err = ErrResourceNotFound
		}
		if err != nil {
			if allowReseed && errors.Is(err, ErrResourceNotFound) {
				sessResp, err = c.NewSessionWithMCP(ctx, opts.Cwd, servers)
				if err != nil {
					return outcome, err
				}
				outcome.Reseeded = true
			} else {
				return outcome, err
			}
		}
	} else {
		sessResp, err = c.NewSessionWithMCP(ctx, opts.Cwd, servers)
		if err != nil {
			return outcome, err
		}
	}

	outcome.SessionID = sessResp.SessionID
	outcome.Modes = sessResp.Modes
	outcome.ConfigOptions = sessResp.ConfigOptions
	if opts.OnSession != nil && sessResp.SessionID != "" {
		if err := opts.OnSession(sessResp.SessionID); err != nil {
			return outcome, err
		}
	}

	models, _, modelCfgID, efforts, _, effortCfgID := ExtractModels(sessResp.ConfigOptions, sessResp.Models)
	outcome.Models = models
	outcome.Efforts = efforts

	if opts.Mode != "" {
		if err := c.SetMode(ctx, sessResp.SessionID, opts.Mode); err != nil {
			return outcome, err
		}
	}
	if opts.Model != "" && modelCfgID != "" {
		updated, err := c.SetConfigOption(ctx, sessResp.SessionID, modelCfgID, opts.Model)
		if err != nil {
			return outcome, err
		}
		if len(updated) > 0 {
			outcome.ConfigOptions = updated
			models, _, _, efforts, _, effortCfgID = ExtractModels(updated, sessResp.Models)
			outcome.Models = models
			outcome.Efforts = efforts
		}
	}
	if opts.Effort != "" && effortCfgID != "" {
		updated, err := c.SetConfigOption(ctx, sessResp.SessionID, effortCfgID, opts.Effort)
		if err != nil {
			return outcome, err
		}
		if len(updated) > 0 {
			outcome.ConfigOptions = updated
		}
	}

	var (
		mu      sync.Mutex
		text    strings.Builder
		thought strings.Builder
		usage   *Usage
	)
	prevHandler := func(string, SessionUpdate) {}
	c.updateMu.RLock()
	if c.onUpdate != nil {
		prevHandler = c.onUpdate
	}
	c.updateMu.RUnlock()
	c.SetUpdateHandler(func(sessionID string, update SessionUpdate) {
		prevHandler(sessionID, update)
		if sessionID != "" && sessionID != sessResp.SessionID {
			return
		}
		switch update.SessionUpdate {
		case "agent_message_chunk":
			if update.Content != nil && update.Content.Text != "" {
				mu.Lock()
				text.WriteString(update.Content.Text)
				mu.Unlock()
				if opts.OnDelta != nil {
					opts.OnDelta(update.Content.Text)
				}
			}
		case "agent_thought_chunk":
			if update.Content != nil && update.Content.Text != "" {
				mu.Lock()
				thought.WriteString(update.Content.Text)
				mu.Unlock()
				if opts.OnThought != nil {
					opts.OnThought(update.Content.Text)
				}
			}
		case "tool_call", "tool_call_update":
			if opts.OnToolCall != nil {
				opts.OnToolCall(update)
			}
		case "usage_update":
			u := Usage{Used: update.Used, Size: update.Size}
			if update.Usage != nil {
				u = *update.Usage
				if u.Used == 0 {
					u.Used = update.Used
				}
				if u.Size == 0 {
					u.Size = update.Size
				}
			}
			mu.Lock()
			usage = &u
			mu.Unlock()
			if opts.OnUsage != nil {
				opts.OnUsage(u)
			}
		}
	})
	defer c.SetUpdateHandler(prevHandler)

	dispatched := false
	res, err := c.Prompt(ctx, sessResp.SessionID, opts.Prompt, func() error {
		if opts.OnDispatch != nil {
			if err := opts.OnDispatch(); err != nil {
				return err
			}
		}
		dispatched = true
		return nil
	})
	outcome.InputNotSent = !dispatched
	mu.Lock()
	outcome.Text = text.String()
	outcome.Thought = thought.String()
	outcome.Usage = usage
	mu.Unlock()
	outcome.StopReason = res.StopReason
	return outcome, err
}

// ConvertEvent translates an ACP SessionUpdate into a normalized agentkit.Event.
func ConvertEvent(provider agentkit.Kind, sessionID string, u SessionUpdate) (agentkit.Event, bool) {
	ev := agentkit.Event{SessionID: sessionID, Provider: provider}
	switch u.SessionUpdate {
	case "agent_message_chunk":
		ev.Kind = agentkit.EvDelta
		if u.Content != nil {
			ev.Text = u.Content.Text
		}
		return ev, ev.Text != ""
	case "agent_thought_chunk":
		ev.Kind = agentkit.EvThought
		if u.Content != nil {
			ev.Text = u.Content.Text
		}
		return ev, ev.Text != ""
	case "plan":
		ev.Kind = agentkit.EvPlan
		entries := u.Entries
		if len(entries) == 0 && len(u.PlanEntries) > 0 {
			entries, _ = json.Marshal(u.PlanEntries)
		}
		if len(entries) == 0 {
			entries = json.RawMessage(`[]`)
		}
		raw, _ := json.Marshal(map[string]any{"entries": json.RawMessage(entries)})
		ev.Payload = raw
		return ev, true
	case "usage_update":
		ev.Kind = agentkit.EvUsage
		usage := Usage{Used: u.Used, Size: u.Size}
		if u.Usage != nil {
			usage = *u.Usage
			if usage.Used == 0 {
				usage.Used = u.Used
			}
			if usage.Size == 0 {
				usage.Size = u.Size
			}
		}
		raw, _ := json.Marshal(usage)
		ev.Payload = raw
		return ev, true
	case "current_mode_update", "config_option_update":
		ev.Kind = agentkit.EvSessionState
		state := map[string]any{}
		if u.CurrentModeID != "" {
			state["currentModeId"] = u.CurrentModeID
		}
		if len(u.ConfigOptions) > 0 {
			state["configOptions"] = u.ConfigOptions
		}
		raw, _ := json.Marshal(state)
		ev.Payload = raw
		return ev, len(state) > 0
	case "tool_call":
		ev.Kind = agentkit.EvToolUse
		ev.Tool = u.Title
		if ev.Tool == "" {
			ev.Tool = u.Kind
		}
		ev.ToolInput = u.RawInput
		ev.RequestID = u.ToolCallID
		payload := map[string]any{}
		if u.Kind != "" {
			payload["kind"] = u.Kind
		}
		if u.Status != "" {
			payload["status"] = u.Status
		}
		if len(u.Locations) > 0 {
			payload["locations"] = u.Locations
		}
		if len(u.ToolContent) > 0 {
			payload["content"] = u.ToolContent
		}
		if len(u.RawInput) > 0 {
			payload["rawInput"] = json.RawMessage(u.RawInput)
		}
		if len(payload) > 0 {
			ev.Payload, _ = json.Marshal(payload)
		}
		return ev, true
	case "tool_call_update":
		ev.Kind = agentkit.EvToolResult
		ev.Tool = u.Title
		ev.RequestID = u.ToolCallID
		payload := map[string]any{}
		if u.Kind != "" {
			payload["kind"] = u.Kind
		}
		if u.Status != "" {
			payload["status"] = u.Status
		}
		if len(u.Locations) > 0 {
			payload["locations"] = u.Locations
		}
		if len(u.ToolContent) > 0 {
			payload["content"] = u.ToolContent
		}
		if len(u.RawOutput) > 0 {
			payload["rawOutput"] = json.RawMessage(u.RawOutput)
		}
		if len(payload) == 0 {
			payload["status"] = u.Status
		}
		ev.Payload, _ = json.Marshal(payload)
		return ev, true
	default:
		return agentkit.Event{}, false
	}
}

// ProbeModels launches an ACP agent briefly to perform initialize + session/new
// and extract advertised models and reasoning efforts without sending a prompt.
func ProbeModels(ctx context.Context, opts Options) (agentkit.ModelCatalog, error) {
	client, err := Start(ctx, opts)
	if err != nil {
		return agentkit.ModelCatalog{}, err
	}
	defer client.Close()
	if _, err := client.Initialize(ctx); err != nil {
		return agentkit.ModelCatalog{}, err
	}
	sess, err := client.NewSession(ctx, opts.Cwd)
	if err != nil {
		return agentkit.ModelCatalog{}, err
	}
	models, current, _, efforts, currentEffort, _ := ExtractModels(sess.ConfigOptions, sess.Models)
	if len(models) == 0 {
		return agentkit.ModelCatalog{}, fmt.Errorf("%w: agent advertised no models", agentkit.ErrModelDiscoveryUnavailable)
	}
	out := make([]agentkit.Model, 0, len(models))
	var effortOpts []agentkit.EffortOption
	for _, e := range efforts {
		effortOpts = append(effortOpts, agentkit.EffortOption{ID: e.Value, Description: e.Name})
	}
	for _, m := range models {
		var supports *bool
		if len(effortOpts) > 0 {
			b := true
			supports = &b
		}
		name := m.Name
		if name == "" {
			name = m.ModelID
		}
		out = append(out, agentkit.Model{
			ID:               m.ModelID,
			Name:             name,
			Description:      m.Description,
			Default:          m.ModelID == current,
			SupportsEffort:   supports,
			SupportedEfforts: effortOpts,
			DefaultEffort:    currentEffort,
		})
	}
	return agentkit.ModelCatalog{Models: out, Source: "acp"}, nil
}
