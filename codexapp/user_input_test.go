// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package codexapp

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

type inputReplies struct{ replies chan rpcMessage }

func (w *inputReplies) Write(raw []byte) (int, error) {
	var m rpcMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return 0, err
	}
	w.replies <- m
	return len(raw), nil
}
func (*inputReplies) Close() error { return nil }

func inputTestRequest() rpcMessage {
	return rpcMessage{ID: json.RawMessage(`17`), Method: "item/tool/requestUserInput", Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","itemId":"question","questions":[{"id":"choice","question":"Color?"}]}`)}
}

func TestUserInputHandlerIsAsyncAndDoesNotHandleApprovals(t *testing.T) {
	started, answer := make(chan struct{}), make(chan struct{})
	writer := &inputReplies{make(chan rpcMessage, 4)}
	client := &Client{stdin: writer, done: make(chan struct{}), userInput: newUserInputState(func(ctx context.Context, _ json.RawMessage) (json.RawMessage, error) {
		close(started)
		select {
		case <-answer:
			return json.RawMessage(`{"answers":{"choice":{"answers":["Blue"]}}}`), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})}
	if !client.handleUserInput(inputTestRequest()) {
		t.Fatal("question was not handled")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("handler not started")
	}
	approval := inputTestRequest()
	approval.Method = "item/commandExecution/requestApproval"
	if client.handleUserInput(approval) {
		t.Fatal("command approval reached question handler")
	}
	client.observeUserInputEvent(rpcMessage{Method: "item/started", Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","item":{"id":"mcp","type":"mcpToolCall"}}`)})
	mcp := inputTestRequest()
	mcp.ID = json.RawMessage(`18`)
	mcp.Params = json.RawMessage(`{"threadId":"thread","turnId":"turn","itemId":"mcp","questions":[{"id":"accept","question":"Approve?"}]}`)
	if client.handleUserInput(mcp) {
		t.Fatal("MCP tool approval reached question handler")
	}
	close(answer)
	select {
	case response := <-writer.replies:
		if response.Error != nil || string(response.ID) != "17" || string(response.Result) != `{"answers":{"choice":{"answers":["Blue"]}}}` {
			t.Fatalf("response=%+v", response)
		}
	case <-time.After(time.Second):
		t.Fatal("question response did not arrive")
	}
}

func TestUserInputResolvedAndShutdownCancelPendingHostWait(t *testing.T) {
	for _, mode := range []string{"resolved", "shutdown"} {
		t.Run(mode, func(t *testing.T) {
			started := make(chan struct{})
			cancelled := make(chan error, 1)
			writer := &inputReplies{make(chan rpcMessage, 1)}
			client := &Client{stdin: writer, done: make(chan struct{}), userInput: newUserInputState(func(ctx context.Context, _ json.RawMessage) (json.RawMessage, error) {
				close(started)
				<-ctx.Done()
				cancelled <- ctx.Err()
				return nil, ctx.Err()
			})}
			if !client.handleUserInput(inputTestRequest()) {
				t.Fatal("question not handled")
			}
			<-started
			if mode == "resolved" {
				client.observeUserInputEvent(rpcMessage{Method: "serverRequest/resolved", Params: json.RawMessage(`{"threadId":"thread","requestId":17}`)})
			} else {
				client.cancelUserInputs()
			}
			select {
			case err := <-cancelled:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("question wait survived cancellation")
			}
			select {
			case response := <-writer.replies:
				if response.Error == nil {
					t.Fatal("cancelled question was answered")
				}
			case <-time.After(time.Second):
				t.Fatal("cancelled reply missing")
			}
		})
	}
}
