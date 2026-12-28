// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package codexapp

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
)

// Built-in request_user_input currently has no ThreadItem. Tool-backed
// requestUserInput (notably MCP approvals) does have item/started metadata.
// Observe it on the RPC reader before exposing a request, so a slow host event
// consumer cannot accidentally mistake a pending tool approval for a question.
type userInputState struct {
	handler func(context.Context, json.RawMessage) (json.RawMessage, error)
	mu      sync.Mutex
	pending map[string]context.CancelFunc
	closed  bool
	// Only the reader goroutine touches itemTypes and overflow.
	itemTypes map[string]string
	overflow  bool
}

func newUserInputState(handler func(context.Context, json.RawMessage) (json.RawMessage, error)) *userInputState {
	return &userInputState{handler: handler, pending: map[string]context.CancelFunc{}, itemTypes: map[string]string{}}
}

func userInputItemKey(threadID, turnID, itemID string) string {
	return threadID + "\x00" + turnID + "\x00" + itemID
}

func (client *Client) observeUserInputEvent(message rpcMessage) {
	state := client.userInput
	if state == nil {
		return
	}
	var params struct {
		ThreadID  string          `json:"threadId"`
		TurnID    string          `json:"turnId"`
		RequestID json.RawMessage `json:"requestId"`
		Turn      struct {
			ID string `json:"id"`
		} `json:"turn"`
		Item struct {
			ID     string `json:"id"`
			Type   string `json:"type"`
			Name   string `json:"name"`
			CallID string `json:"call_id"`
		} `json:"item"`
	}
	if json.Unmarshal(message.Params, &params) != nil {
		return
	}
	switch message.Method {
	case "item/started", "item/completed", "rawResponseItem/completed":
		id, kind := params.Item.ID, params.Item.Type
		if message.Method == "rawResponseItem/completed" {
			if kind != "function_call" || params.Item.Name != "request_user_input" {
				return
			}
			id, kind = params.Item.CallID, "requestUserInput"
		}
		if params.ThreadID == "" || params.TurnID == "" || id == "" {
			return
		}
		if len(state.itemTypes) >= 2048 {
			state.overflow = true
			return
		}
		state.itemTypes[userInputItemKey(params.ThreadID, params.TurnID, id)] = kind
	case "serverRequest/resolved":
		state.mu.Lock()
		cancel := state.pending[string(params.RequestID)]
		state.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	case "turn/completed":
		prefix := userInputItemKey(params.ThreadID, params.Turn.ID, "")
		for key := range state.itemTypes {
			if strings.HasPrefix(key, prefix) {
				delete(state.itemTypes, key)
			}
		}
	}
}

func (client *Client) handleUserInput(message rpcMessage) bool {
	state := client.userInput
	if state == nil || message.Method != "item/tool/requestUserInput" {
		return false
	}
	var scope struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
		ItemID   string `json:"itemId"`
	}
	if json.Unmarshal(message.Params, &scope) != nil || scope.ThreadID == "" || scope.TurnID == "" || scope.ItemID == "" || len(message.Params) > 1<<20 {
		return false
	}
	itemType := state.itemTypes[userInputItemKey(scope.ThreadID, scope.TurnID, scope.ItemID)]
	if state.overflow || itemType != "" && itemType != "requestUserInput" {
		return false
	}
	id := string(message.ID)
	state.mu.Lock()
	if state.closed || len(state.pending) >= 8 || state.pending[id] != nil {
		state.mu.Unlock()
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	state.pending[id] = cancel
	state.mu.Unlock()
	go func() {
		defer cancel()
		result, err := state.handler(ctx, message.Params)
		state.mu.Lock()
		delete(state.pending, id)
		state.mu.Unlock()
		if err != nil || ctx.Err() != nil || len(result) > 1<<20 || !json.Valid(result) {
			_ = client.write(map[string]any{"id": json.RawMessage(message.ID), "error": rpcError{Code: -32000, Message: "native user input was not provided"}})
			return
		}
		_ = client.write(map[string]any{"id": json.RawMessage(message.ID), "result": result})
	}()
	return true
}

func (client *Client) cancelUserInputs() {
	if state := client.userInput; state != nil {
		state.mu.Lock()
		state.closed = true
		for _, cancel := range state.pending {
			cancel()
		}
		state.mu.Unlock()
	}
}
