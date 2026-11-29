package codexapp

import (
	"context"
	"encoding/json"
	"errors"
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
