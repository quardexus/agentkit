// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package codexapp

import (
	"context"
	"encoding/json"
	"sync"
)

// approvalState handles server-initiated approval RPCs from Codex app-server
// without ever blocking the JSON-RPC reader goroutine.
type approvalState struct {
	handler func(context.Context, string, json.RawMessage) (json.RawMessage, error)
	mu      sync.Mutex
	pending map[string]context.CancelFunc
	closed  bool
}

func newApprovalState(handler func(context.Context, string, json.RawMessage) (json.RawMessage, error)) *approvalState {
	return &approvalState{handler: handler, pending: map[string]context.CancelFunc{}}
}

func isApprovalMethod(method string) bool {
	switch method {
	case "item/commandExecution/requestApproval",
		"item/fileChange/requestApproval",
		"execCommandApproval",
		"applyPatchApproval":
		return true
	default:
		return false
	}
}

func (client *Client) observeApprovalEvent(message rpcMessage) {
	state := client.approvals
	if state == nil || message.Method != "serverRequest/resolved" {
		return
	}
	var params struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(message.Params, &params) != nil {
		return
	}
	state.mu.Lock()
	cancel := state.pending[string(params.RequestID)]
	state.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (client *Client) handleApproval(message rpcMessage) bool {
	state := client.approvals
	if state == nil || !isApprovalMethod(message.Method) {
		return false
	}
	if len(message.Params) > 1<<20 {
		return false
	}
	id := string(message.ID)
	state.mu.Lock()
	if state.closed || len(state.pending) >= 16 || state.pending[id] != nil {
		state.mu.Unlock()
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	state.pending[id] = cancel
	state.mu.Unlock()
	go func() {
		defer cancel()
		result, err := state.handler(ctx, message.Method, message.Params)
		state.mu.Lock()
		delete(state.pending, id)
		state.mu.Unlock()
		if err != nil || ctx.Err() != nil || len(result) > 1<<20 || !json.Valid(result) {
			_ = client.write(map[string]any{"id": json.RawMessage(message.ID), "error": rpcError{Code: -32000, Message: "approval request was not resolved"}})
			return
		}
		_ = client.write(map[string]any{"id": json.RawMessage(message.ID), "result": result})
	}()
	return true
}

func (client *Client) cancelApprovals() {
	if state := client.approvals; state != nil {
		state.mu.Lock()
		state.closed = true
		for _, cancel := range state.pending {
			cancel()
		}
		state.mu.Unlock()
	}
}
