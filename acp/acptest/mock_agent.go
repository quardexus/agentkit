// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

// Package acptest provides a deterministic in-process ACP v1 mock agent
// (served over stdio) and a mock OpenAI/Anthropic SSE LLM server for L1/L2
// testing across AgentKit, Multidex, and Multigen.
package acptest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// ServeMockAgentStdio runs a complete deterministic ACP v1 agent on stdin/stdout.
// Controlled by environment variables:
//   - ACPTEST_REQUIRE_AUTH=1: session/new returns -32000 auth_required
//   - ACPTEST_UNKNOWN_SESSION=1: session/resume returns -32002 resource_not_found
//   - ACPTEST_REQUEST_PERMISSION=1: session/prompt asks session/request_permission before replying
//   - ACPTEST_WRITE_FILE=<path>: session/prompt calls fs/write_text_file
//   - ACPTEST_READ_FILE=<path>: session/prompt calls fs/read_text_file
//   - ACPTEST_SLEEP_MS=<n>: delays prompt completion so cancel can be tested
//   - ACPTEST_LLM_URL=<url>: calls mock OpenAI /v1/chat/completions for BYOK L2 testing
func ServeMockAgentStdio(stdin io.Reader, stdout io.Writer) error {
	var writeMu sync.Mutex
	send := func(msg any) {
		raw, err := json.Marshal(msg)
		if err != nil {
			return
		}
		writeMu.Lock()
		_, _ = stdout.Write(append(raw, '\n'))
		writeMu.Unlock()
	}

	nextID := 1000
	pending := map[string]chan json.RawMessage{}
	var pendingMu sync.Mutex
	callClient := func(method string, params any) json.RawMessage {
		nextID++
		id := fmt.Sprint(nextID)
		ch := make(chan json.RawMessage, 1)
		pendingMu.Lock()
		pending[id] = ch
		pendingMu.Unlock()
		send(map[string]any{"jsonrpc": "2.0", "id": nextID, "method": method, "params": params})
		res := <-ch
		pendingMu.Lock()
		delete(pending, id)
		pendingMu.Unlock()
		return res
	}

	var cancelMu sync.Mutex
	cancelled := map[string]bool{}
	sessions := map[string]bool{}
	var model = "mock-model-a"
	var effort = "medium"
	var mode = "code"
	var lastMCPServers json.RawMessage

	scanner := bufio.NewScanner(stdin)
	scanner.Buffer(make([]byte, 16<<10), 16<<20)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var env struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(line, &env); err != nil {
			continue
		}
		if env.Method == "" && len(env.ID) > 0 {
			idKey := strings.Trim(string(env.ID), `" `)
			pendingMu.Lock()
			ch, ok := pending[idKey]
			pendingMu.Unlock()
			if ok {
				payload := env.Result
				if len(payload) == 0 {
					payload = env.Error
				}
				ch <- payload
			}
			continue
		}
		reply := func(result any, errObj any) {
			resp := map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(env.ID)}
			if errObj != nil {
				resp["error"] = errObj
			} else {
				resp["result"] = result
			}
			send(resp)
		}

		configOptions := func() []map[string]any {
			return []map[string]any{
				{
					"id":           "model",
					"name":         "Model",
					"category":     "model",
					"type":         "select",
					"currentValue": model,
					"options": []map[string]any{
						{"value": "mock-model-a", "name": "Mock Model A"},
						{"value": "mock-model-b", "name": "Mock Model B"},
					},
				},
				{
					"id":           "effort",
					"name":         "Thought Level",
					"category":     "thought_level",
					"type":         "select",
					"currentValue": effort,
					"options": []map[string]any{
						{"value": "low", "name": "Low"},
						{"value": "medium", "name": "Medium"},
						{"value": "high", "name": "High"},
					},
				},
			}
		}

		switch env.Method {
		case "initialize":
			reply(map[string]any{
				"protocolVersion": 1,
				"agentInfo":       map[string]any{"name": "mock-acp", "version": "1.0.0"},
				"agentCapabilities": map[string]any{
					"loadSession":         true,
					"promptCapabilities":  map[string]any{"image": true, "embeddedContext": true},
					"sessionCapabilities": map[string]any{"resume": map[string]any{}, "list": map[string]any{}, "close": map[string]any{}},
				},
				"authMethods": []map[string]any{{"id": "oauth", "name": "OAuth Login"}},
			}, nil)
		case "session/new":
			if os.Getenv("ACPTEST_REQUIRE_AUTH") == "1" {
				reply(nil, map[string]any{"code": -32000, "message": "sign in required"})
				continue
			}
			var np struct {
				MCPServers json.RawMessage `json:"mcpServers"`
			}
			_ = json.Unmarshal(env.Params, &np)
			if len(np.MCPServers) > 0 {
				lastMCPServers = np.MCPServers
			}
			sid := fmt.Sprintf("sess-%d", len(sessions)+1)
			sessions[sid] = true
			reply(map[string]any{
				"sessionId":     sid,
				"configOptions": configOptions(),
				"modes": map[string]any{
					"currentModeId": mode,
					"availableModes": []map[string]any{
						{"id": "code", "name": "Code"},
						{"id": "plan", "name": "Plan"},
						{"id": "ask", "name": "Ask"},
					},
				},
			}, nil)
		case "session/set_mode":
			var p struct {
				SessionID string `json:"sessionId"`
				ModeID    string `json:"modeId"`
			}
			_ = json.Unmarshal(env.Params, &p)
			if p.ModeID != "" {
				mode = p.ModeID
			}
			send(map[string]any{
				"jsonrpc": "2.0", "method": "session/update",
				"params": map[string]any{
					"sessionId": p.SessionID,
					"update":    map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": mode},
				},
			})
			reply(map[string]any{}, nil)
		case "session/resume", "session/load":
			var p struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(env.Params, &p)
			if os.Getenv("ACPTEST_UNKNOWN_SESSION") == "1" {
				reply(nil, map[string]any{"code": -32002, "message": "session not found"})
				continue
			}
			sessions[p.SessionID] = true
			reply(map[string]any{"sessionId": p.SessionID, "configOptions": configOptions()}, nil)
		case "session/list":
			items := []map[string]any{}
			for sid := range sessions {
				items = append(items, map[string]any{"sessionId": sid, "title": "Mock " + sid})
			}
			reply(map[string]any{"sessions": items}, nil)
		case "session/set_config_option":
			var p struct {
				ConfigID string `json:"configId"`
				Value    string `json:"value"`
			}
			_ = json.Unmarshal(env.Params, &p)
			if p.ConfigID == "model" {
				model = p.Value
			}
			if p.ConfigID == "effort" {
				effort = p.Value
			}
			reply(map[string]any{"configOptions": configOptions()}, nil)
		case "session/cancel":
			var p struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(env.Params, &p)
			cancelMu.Lock()
			cancelled[p.SessionID] = true
			cancelMu.Unlock()
		case "session/close":
			reply(map[string]any{}, nil)
		case "session/prompt":
			var p struct {
				SessionID string `json:"sessionId"`
				Prompt    []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"prompt"`
			}
			_ = json.Unmarshal(env.Params, &p)
			go func() {
				var promptText strings.Builder
				for _, b := range p.Prompt {
					if b.Type == "text" {
						promptText.WriteString(b.Text)
					}
				}
				if sleepStr := os.Getenv("ACPTEST_SLEEP_MS"); sleepStr != "" {
					var ms int
					_, _ = fmt.Sscanf(sleepStr, "%d", &ms)
					deadline := time.Now().Add(time.Duration(ms) * time.Millisecond)
					for time.Now().Before(deadline) {
						cancelMu.Lock()
						c := cancelled[p.SessionID]
						cancelMu.Unlock()
						if c {
							reply(map[string]any{"stopReason": "cancelled"}, nil)
							return
						}
						time.Sleep(10 * time.Millisecond)
					}
				}
				if path := os.Getenv("ACPTEST_WRITE_FILE"); path != "" {
					res := callClient("fs/write_text_file", map[string]any{
						"sessionId": p.SessionID,
						"path":      path,
						"content":   "written-by-mock",
					})
					send(map[string]any{
						"jsonrpc": "2.0", "method": "session/update",
						"params": map[string]any{
							"sessionId": p.SessionID,
							"update": map[string]any{
								"sessionUpdate": "tool_call_update",
								"toolCallId":    "tc-write",
								"title":         "write",
								"status":        "completed",
								"rawOutput":     json.RawMessage(res),
							},
						},
					})
				}
				if path := os.Getenv("ACPTEST_READ_FILE"); path != "" {
					res := callClient("fs/read_text_file", map[string]any{
						"sessionId": p.SessionID,
						"path":      path,
					})
					send(map[string]any{
						"jsonrpc": "2.0", "method": "session/update",
						"params": map[string]any{
							"sessionId": p.SessionID,
							"update": map[string]any{
								"sessionUpdate": "tool_call_update",
								"toolCallId":    "tc-read",
								"title":         "read",
								"status":        "completed",
								"rawOutput":     json.RawMessage(res),
							},
						},
					})
				}
				if os.Getenv("ACPTEST_REQUEST_PERMISSION") == "1" {
					res := callClient("session/request_permission", map[string]any{
						"sessionId": p.SessionID,
						"toolCall":  map[string]any{"toolCallId": "tc-1", "title": "Edit file", "kind": "edit"},
						"options": []map[string]any{
							{"optionId": "allow", "name": "Allow once", "kind": "allow_once"},
							{"optionId": "reject", "name": "Reject once", "kind": "reject_once"},
						},
					})
					send(map[string]any{
						"jsonrpc": "2.0", "method": "session/update",
						"params": map[string]any{
							"sessionId": p.SessionID,
							"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"type": "text", "text": "[perm:" + string(res) + "] "},
							},
						},
					})
				}
				send(map[string]any{
					"jsonrpc": "2.0", "method": "session/update",
					"params": map[string]any{
						"sessionId": p.SessionID,
						"update": map[string]any{
							"sessionUpdate": "agent_thought_chunk",
							"content":       map[string]any{"type": "text", "text": "thinking..."},
						},
					},
				})
				if os.Getenv("ACPTEST_EMIT_RICH") == "1" || strings.Contains(promptText.String(), "diff") {
					send(map[string]any{
						"jsonrpc": "2.0", "method": "session/update",
						"params": map[string]any{
							"sessionId": p.SessionID,
							"update": map[string]any{
								"sessionUpdate": "plan",
								"entries": []map[string]any{
									{"content": "Read file", "priority": "high", "status": "completed"},
									{"content": "Apply diff", "priority": "medium", "status": "in_progress"},
								},
							},
						},
					})
					send(map[string]any{
						"jsonrpc": "2.0", "method": "session/update",
						"params": map[string]any{
							"sessionId": p.SessionID,
							"update": map[string]any{
								"sessionUpdate": "tool_call_update",
								"toolCallId":    "tc-diff-1",
								"title":         "Edit main.go",
								"kind":          "edit",
								"status":        "completed",
								"locations":     []map[string]any{{"path": "main.go", "line": 3}},
								"content": []map[string]any{
									{"type": "diff", "path": "main.go", "oldText": "old", "newText": "new"},
								},
							},
						},
					})
				}
				answer := fmt.Sprintf("echo(%s/%s): %s", model, effort, promptText.String())
				if len(lastMCPServers) > 0 && os.Getenv("ACPTEST_ECHO_MCP") == "1" {
					answer += " [mcp:" + string(lastMCPServers) + "]"
				}
				if os.Getenv("ACPTEST_ECHO_MODE") == "1" {
					answer += " [mode:" + mode + "]"
				}
				if llmURL := os.Getenv("ACPTEST_LLM_URL"); llmURL != "" {
					answer = callMockLLM(llmURL, model, promptText.String())
				}
				send(map[string]any{
					"jsonrpc": "2.0", "method": "session/update",
					"params": map[string]any{
						"sessionId": p.SessionID,
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": answer},
						},
					},
				})
				send(map[string]any{
					"jsonrpc": "2.0", "method": "session/update",
					"params": map[string]any{
						"sessionId": p.SessionID,
						"update":    map[string]any{"sessionUpdate": "usage_update", "used": 42, "size": 1000},
					},
				})
				reply(map[string]any{"stopReason": "end_turn"}, nil)
			}()
		default:
			reply(nil, map[string]any{"code": -32601, "message": "method not found: " + env.Method})
		}
	}
	return scanner.Err()
}

func callMockLLM(baseURL, model, prompt string) string {
	body, _ := json.Marshal(map[string]any{
		"model":    model,
		"stream":   false,
		"messages": []map[string]any{{"role": "user", "content": prompt}},
	})
	resp, err := http.Post(strings.TrimRight(baseURL, "/")+"/v1/chat/completions", "application/json", bytes.NewReader(body))
	if err != nil {
		return "llm-error: " + err.Error()
	}
	defer resp.Body.Close()
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&parsed)
	if len(parsed.Choices) > 0 {
		return parsed.Choices[0].Message.Content
	}
	return "llm-empty"
}
