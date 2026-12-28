// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import "context"

// TurnCallbacks delivers streaming events from any agent transport uniformly.
type TurnCallbacks struct {
	OnSession  func(sessionID string) error
	OnDispatch func() error
	OnDelta    func(text string)
	OnThought  func(text string)
	OnTool     func(ev Event)
}

// TurnRequest is the transport-neutral request for a single agent turn.
type TurnRequest struct {
	Installation Installation
	SessionID    string // empty creates a new session; non-empty resumes/loads
	Cwd          string
	Model        string
	Effort       string
	Prompt       string
	Permissions  Permissions
	NoTools      bool
	ReadOnly     bool
	AllowReseed  bool
	Callbacks    TurnCallbacks
}

// TurnResult is the transport-neutral outcome of a single agent turn.
type TurnResult struct {
	SessionID    string
	Text         string
	Thought      string
	StopReason   string
	InputNotSent bool
	Reseeded     bool
}

// Driver is the uniform interface implemented by ACP v1 and native CLI drivers
// so hosts such as Multidex and Multigen interact with every agent identically.
type Driver interface {
	RunTurn(ctx context.Context, req TurnRequest) (TurnResult, error)
	ListModels(ctx context.Context, installation Installation, cwd string) (ModelCatalog, error)
}
