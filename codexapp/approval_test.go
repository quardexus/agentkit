// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package codexapp

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"
)

func TestClientHandlesApprovalRequests(t *testing.T) {
	pr, pw := io.Pipe()
	defer pr.Close()

	var gotMethod string
	var gotParams json.RawMessage
	client := &Client{
		stdin:      pw,
		pending:    make(map[int64]chan response),
		rawEvents:  make(chan Notification, 4),
		events:     make(chan Notification, 4),
		closing:    make(chan struct{}),
		forceClose: make(chan struct{}),
		done:       make(chan struct{}),
		approvals: newApprovalState(func(_ context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
			gotMethod = method
			gotParams = params
			return json.RawMessage(`{"decision":"acceptForSession"}`), nil
		}),
	}

	replyCh := make(chan string, 1)
	go func() {
		buf := make([]byte, 4096)
		n, err := pr.Read(buf)
		if err != nil {
			replyCh <- ""
			return
		}
		replyCh <- string(buf[:n])
	}()

	msg := rpcMessage{
		ID:     json.RawMessage(`42`),
		Method: "item/commandExecution/requestApproval",
		Params: json.RawMessage(`{"command":["ls","-la"],"cwd":"/tmp"}`),
	}
	if !client.handleApproval(msg) {
		t.Fatal("expected handleApproval to claim command approval request")
	}

	select {
	case raw := <-replyCh:
		var env struct {
			ID     int64 `json:"id"`
			Result struct {
				Decision string `json:"decision"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(raw), &env); err != nil {
			t.Fatalf("invalid reply %q: %v", raw, err)
		}
		if env.ID != 42 || env.Result.Decision != "acceptForSession" {
			t.Fatalf("unexpected reply: %s", raw)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for approval reply")
	}
	if gotMethod != "item/commandExecution/requestApproval" || string(gotParams) != `{"command":["ls","-la"],"cwd":"/tmp"}` {
		t.Fatalf("unexpected callback args: method=%q params=%s", gotMethod, string(gotParams))
	}
}

func TestClientRejectsUnsupportedApprovalError(t *testing.T) {
	msg := rpcMessage{
		ID:     json.RawMessage(`7`),
		Method: "some/unknownMethod",
		Params: json.RawMessage(`{}`),
	}
	client := &Client{approvals: newApprovalState(func(context.Context, string, json.RawMessage) (json.RawMessage, error) {
		t.Fatal("must not invoke approval callback for unknown method")
		return nil, nil
	})}
	if client.handleApproval(msg) {
		t.Fatal("unknown method should not be handled by approvals")
	}
}
