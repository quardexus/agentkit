// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package acp

import (
	"context"

	"github.com/quardexus/agentkit"
)

// Driver implements agentkit.Driver over ACP v1 stdio JSON-RPC.
type Driver struct {
	ClientInfo          ClientInfo
	OnPermissionRequest func(context.Context, RequestPermissionParams) (RequestPermissionOutcome, error)
}

// RunTurn executes one uniform turn over an ACP v1 subprocess.
func (d Driver) RunTurn(ctx context.Context, req agentkit.TurnRequest) (agentkit.TurnResult, error) {
	if !req.Installation.Detected || req.Installation.Path == "" {
		return agentkit.TurnResult{InputNotSent: true}, agentkit.ErrAgentNotDetected
	}
	policy := Policy{
		WorkspaceDir:        req.Cwd,
		NoTools:             req.NoTools,
		ReadOnly:            req.ReadOnly,
		ApprovalNever:       req.Permissions.ApprovalPolicy == "never",
		OnPermissionRequest: d.OnPermissionRequest,
	}
	client, err := Start(ctx, Options{
		Command:    req.Installation.Path,
		Args:       req.Installation.Args,
		Env:        req.Installation.Env,
		Cwd:        req.Cwd,
		ClientInfo: d.ClientInfo,
		Policy:     policy,
		Kind:       req.Installation.Kind,
	})
	if err != nil {
		return agentkit.TurnResult{InputNotSent: true}, err
	}
	defer client.Close()

	out, err := client.RunTurn(ctx, TurnOptions{
		SessionID:  req.SessionID,
		Cwd:        req.Cwd,
		Model:      req.Model,
		Effort:     req.Effort,
		Prompt:     []ContentBlock{{Type: "text", Text: req.Prompt}},
		OnSession:  req.Callbacks.OnSession,
		OnDispatch: req.Callbacks.OnDispatch,
		OnDelta:    req.Callbacks.OnDelta,
		OnThought:  req.Callbacks.OnThought,
		OnToolCall: func(u SessionUpdate) {
			if req.Callbacks.OnTool == nil {
				return
			}
			if ev, ok := ConvertEvent(req.Installation.Kind, req.SessionID, u); ok {
				req.Callbacks.OnTool(ev)
			}
		},
	}, req.AllowReseed)
	return agentkit.TurnResult{
		SessionID:    out.SessionID,
		Text:         out.Text,
		Thought:      out.Thought,
		StopReason:   out.StopReason,
		InputNotSent: out.InputNotSent,
		Reseeded:     out.Reseeded,
	}, err
}

// ListModels discovers advertised models and efforts through ACP initialize + session/new.
func (d Driver) ListModels(ctx context.Context, installation agentkit.Installation, cwd string) (agentkit.ModelCatalog, error) {
	if !installation.Detected || installation.Path == "" {
		return agentkit.ModelCatalog{}, agentkit.ErrAgentNotDetected
	}
	return ProbeModels(ctx, Options{
		Command:    installation.Path,
		Args:       installation.Args,
		Env:        installation.Env,
		Cwd:        cwd,
		ClientInfo: d.ClientInfo,
		Policy:     Policy{WorkspaceDir: cwd, NoTools: true, ReadOnly: true},
		Kind:       installation.Kind,
	})
}

var _ agentkit.Driver = Driver{}
