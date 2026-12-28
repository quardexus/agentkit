// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package codexapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quardexus/agentkit"
)

func TestRPCMessageDecodesNotificationAndResponse(t *testing.T) {
	var notification rpcMessage
	if err := json.Unmarshal([]byte(`{"method":"item/agentMessage/delta","params":{"delta":"hello"}}`), &notification); err != nil {
		t.Fatal(err)
	}
	if notification.Method != "item/agentMessage/delta" || len(notification.ID) != 0 {
		t.Fatalf("notification = %#v", notification)
	}

	var response rpcMessage
	if err := json.Unmarshal([]byte(`{"id":7,"result":{"thread":{"id":"thr_1"}}}`), &response); err != nil {
		t.Fatal(err)
	}
	if string(response.ID) != "7" || len(response.Result) == 0 {
		t.Fatalf("response = %#v", response)
	}
}

// Respond at the wire boundary so tests verify the public method's actual RPC
// payload, including omission of defaults, without starting inference.
type turnRecorder struct {
	client   *Client
	requests []rpcMessage
}

func (w *turnRecorder) Write(data []byte) (int, error) {
	var request rpcMessage
	if err := json.Unmarshal(data, &request); err != nil {
		return 0, err
	}
	w.requests = append(w.requests, request)
	w.client.deliverResponse(rpcMessage{ID: request.ID, Result: json.RawMessage(`{"turn":{"id":"turn-1"}}`)})
	return len(data), nil
}
func (*turnRecorder) Close() error { return nil }

func TestStartTurnTransmitsEffortAndKeepsDefaultsUnset(t *testing.T) {
	client := &Client{pending: make(map[int64]chan response), done: make(chan struct{})}
	recorder := &turnRecorder{client: client}
	client.stdin = recorder
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, options := range []TurnOptions{{Model: "native-model", Effort: "high"}, {Effort: "future-native-level"}, {}} {
		id, err := client.StartTurn(ctx, "thread-1", "hello", options)
		if err != nil || id != "turn-1" {
			t.Fatalf("StartTurn: %s %v", id, err)
		}
		request := recorder.requests[len(recorder.requests)-1]
		var params map[string]any
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Fatal(err)
		}
		if request.Method != "turn/start" || params["threadId"] != "thread-1" {
			t.Fatal(request)
		}
		for key, want := range map[string]string{"model": options.Model, "effort": options.Effort} {
			got, exists := params[key]
			if want == "" && exists || want != "" && got != want {
				t.Fatalf("%s: got %v, want %q", key, got, want)
			}
		}
	}
	before := len(recorder.requests)
	if _, err := client.StartTurn(ctx, "thread-1", "hello", TurnOptions{Effort: "high\n"}); !errors.Is(err, agentkit.ErrInvalidEffort) {
		t.Fatal(err)
	}
	if len(recorder.requests) != before {
		t.Fatal("invalid effort was transmitted")
	}
}

func TestParseConfigWarning(t *testing.T) {
	raw := Notification{
		Method: NotificationConfigWarning,
		Params: json.RawMessage(`{"summary":"Codex is ignoring 3 unrecognized configuration settings. Check for typos or deprecated settings.","details":null}`),
	}
	w, ok := ParseConfigWarning(raw)
	if !ok || w.Summary == "" {
		t.Fatalf("ParseConfigWarning = (%+v, %v), want ok with summary", w, ok)
	}
	if !agentkit.IsNonFatalDiagnostic(agentkit.KindCodexGUI, w.Summary) {
		t.Fatalf("expected configWarning summary to classify as non-fatal diagnostic: %q", w.Summary)
	}
	if _, ok := ParseConfigWarning(Notification{Method: "error", Params: raw.Params}); ok {
		t.Fatal("ParseConfigWarning must reject non-configWarning methods")
	}
}

type noopWriteCloser struct{}

func (noopWriteCloser) Write(p []byte) (int, error) { return len(p), nil }
func (noopWriteCloser) Close() error                { return nil }

func TestBoundedStderrCapAndConcurrentTail(t *testing.T) {
	var buf boundedStderr
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			chunk := []byte(fmt.Sprintf("[g%d:%s]\n", id, strings.Repeat("x", 300)))
			for i := 0; i < 30; i++ {
				_, _ = buf.Write(chunk)
				_ = buf.Tail(800)
			}
		}(g)
	}
	wg.Wait()
	if got := len(buf.Tail(maxStderrBytes * 2)); got > maxStderrBytes {
		t.Fatalf("boundedStderr retained %d bytes > cap %d", got, maxStderrBytes)
	}
	var seq boundedStderr
	_, _ = seq.Write([]byte(strings.Repeat("a", 3000)))
	_, _ = seq.Write([]byte(strings.Repeat("b", 2000)))
	if len(seq.buf) != maxStderrBytes {
		t.Fatalf("len(seq.buf) = %d, want %d", len(seq.buf), maxStderrBytes)
	}
	tail := seq.Tail(800)
	if len(tail) != 800 || tail != strings.Repeat("b", 800) {
		t.Fatalf("Tail(800) unexpected length=%d", len(tail))
	}
}

func TestPumpEventsNormalDrainBeforeDone(t *testing.T) {
	pr, pw := io.Pipe()
	client := &Client{
		stdin:      noopWriteCloser{},
		pending:    make(map[int64]chan response),
		rawEvents:  make(chan Notification),
		events:     make(chan Notification, 256),
		pumpDone:   make(chan struct{}),
		forceClose: make(chan struct{}),
		done:       make(chan struct{}),
		closing:    make(chan struct{}),
	}
	go client.pumpEvents()
	go client.readLoop(pr)

	for i := 0; i < 12; i++ {
		if _, err := fmt.Fprintf(pw, "{\"method\":\"item/delta\",\"params\":{\"i\":%d}}\n", i); err != nil {
			t.Fatal(err)
		}
	}
	_ = pw.Close()

	select {
	case <-client.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for client.Done()")
	}

	var count int
	for range client.Notifications() {
		count++
	}
	if count != 12 {
		t.Fatalf("drained %d notifications, want 12", count)
	}
}

func TestPumpEventsNotificationFloodAndForcedShutdownRace(t *testing.T) {
	pr, pw := io.Pipe()
	client := &Client{
		stdin:      noopWriteCloser{},
		pending:    make(map[int64]chan response),
		rawEvents:  make(chan Notification),
		events:     make(chan Notification, 256),
		pumpDone:   make(chan struct{}),
		forceClose: make(chan struct{}),
		done:       make(chan struct{}),
		closing:    make(chan struct{}),
	}
	go client.pumpEvents()
	go client.readLoop(pr)

	// Flood past the 256 notification buffer and concurrently write stderr, then force shutdown
	// BEFORE closing stdout so readLoop continues receiving lines past shutdown.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 400; i++ {
			_, _ = client.stderr.Write([]byte("stderr burst line\n"))
			if _, err := fmt.Fprintf(pw, "{\"method\":\"flood/event\",\"params\":{\"i\":%d}}\n", i); err != nil {
				return
			}
		}
	}()

	time.Sleep(15 * time.Millisecond)
	_ = client.closeInput()
	client.triggerForceClose()
	client.shutdown(errors.New("timed out stopping codex app-server"))

	select {
	case <-client.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("forced shutdown did not close Done")
	}

	wg.Wait()
	// Emit additional lines after forced shutdown to prove no send-on-closed-channel panic.
	_, _ = fmt.Fprintf(pw, "{\"method\":\"late/afterShutdown\",\"params\":{}}\n")
	_ = pw.Close()

	timeout := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-client.Notifications():
			if !ok {
				return
			}
		case <-timeout:
			t.Fatal("Notifications channel did not close after pumpEvents exit")
		}
	}
}
