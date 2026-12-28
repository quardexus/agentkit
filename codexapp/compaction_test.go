// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package codexapp

import (
	"encoding/json"
	"testing"
)

func TestThreadCompactionAndTokenUsageNotifications(t *testing.T) {
	usage := Notification{Method: NotificationThreadTokenUsage, Params: json.RawMessage(`{"threadId":"t1","turnId":"u1","tokenUsage":{"last":{"inputTokens":210000,"cachedInputTokens":200000,"outputTokens":30,"totalTokens":210030},"total":{"inputTokens":900000},"modelContextWindow":400000}}`)}
	got, ok := ThreadTokenUsage(usage, "t1")
	if !ok || got.Last.InputTokens != 210000 || got.Last.CachedInputTokens != 200000 || got.ModelContextWindow == nil || *got.ModelContextWindow != 400000 {
		t.Fatalf("ThreadTokenUsage() = %+v, %v", got, ok)
	}
	if _, ok := ThreadTokenUsage(usage, "other"); ok {
		t.Fatal("another thread's usage must not be reported")
	}
	// Codex 0.160.1 proves a compaction only with its completed item.
	item := `{"item":{"type":"contextCompaction","id":"c1"},"threadId":"t1","turnId":"u2","completedAtMs":1}`
	completed := Notification{Method: "item/completed", Params: json.RawMessage(item)}
	started := Notification{Method: "item/started", Params: json.RawMessage(item)}
	message := Notification{Method: "item/completed", Params: json.RawMessage(`{"item":{"type":"agentMessage","id":"m1","text":"contextCompaction"},"threadId":"t1","turnId":"u2"}`)}
	legacy := Notification{Method: NotificationThreadCompacted, Params: json.RawMessage(`{"threadId":"t1","turnId":"u2"}`)}
	for _, proof := range []Notification{completed, legacy} {
		if !ThreadCompacted(proof, "t1") || ThreadCompacted(proof, "t2") {
			t.Fatalf("ThreadCompacted(%s) must match only its own thread's compaction", proof.Method)
		}
	}
	for _, other := range []Notification{started, message, usage} {
		if ThreadCompacted(other, "t1") {
			t.Fatalf("ThreadCompacted(%s) is not a finished compaction", other.Params)
		}
	}
}
