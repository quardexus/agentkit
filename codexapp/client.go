// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

// Package codexapp implements the official Codex app-server stdio protocol.
// It is intentionally host-neutral so desktop, web, and terminal Quardexus hosts
// can share one live Codex thread implementation.
package codexapp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quardexus/agentkit"
)

type ClientInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Version string `json:"version"`
}

type Notification struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// RPCError is a protocol rejection returned by app-server, distinct from a
// transport failure for which the host cannot infer whether input was accepted.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (err *RPCError) Error() string {
	return fmt.Sprintf("app-server error %d: %s", err.Code, err.Message)
}

type rpcError = RPCError

type rpcMessage struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

type response struct {
	result json.RawMessage
	err    error
}

const maxStderrBytes = 4096

type boundedStderr struct {
	mu  sync.Mutex
	buf []byte
}

func (b *boundedStderr) Write(p []byte) (int, error) {
	n := len(p)
	if n == 0 {
		return 0, nil
	}
	b.mu.Lock()
	if n >= maxStderrBytes {
		b.buf = append(b.buf[:0], p[n-maxStderrBytes:]...)
	} else {
		if total := len(b.buf) + n; total > maxStderrBytes {
			drop := total - maxStderrBytes
			copy(b.buf, b.buf[drop:])
			b.buf = b.buf[:len(b.buf)-drop]
		}
		b.buf = append(b.buf, p...)
	}
	b.mu.Unlock()
	return n, nil
}

func (b *boundedStderr) Tail(limit int) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if limit <= 0 || len(b.buf) == 0 {
		return ""
	}
	if len(b.buf) <= limit {
		return string(b.buf)
	}
	return string(b.buf[len(b.buf)-limit:])
}

// Client owns one app-server subprocess and multiplexes requests and events.
type Client struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser

	writeMu     sync.Mutex
	inputClosed atomic.Bool
	closing     chan struct{}
	mu          sync.Mutex
	pending     map[int64]chan response
	nextID      atomic.Int64

	rawEvents  chan Notification
	events     chan Notification
	pumpDone   chan struct{}
	forceClose chan struct{}
	forceOnce  sync.Once
	done       chan struct{}
	closeOnce  sync.Once
	errMu      sync.RWMutex
	lastErr    error
	stderr     boundedStderr
	userInput  *userInputState
	approvals  *approvalState
}

// Start launches `codex app-server` and completes the required handshake.
func Start(ctx context.Context, executable string, info ClientInfo) (*Client, error) {
	return StartWithOptions(ctx, executable, info, StartOptions{})
}

// StartOptions configures only this owned subprocess. Args are host-owned
// app-server flags; neither they nor Cwd change the user's persistent config.
type StartOptions struct {
	Cwd  string
	Args []string
	// Command is an optional process factory for hosts and process-level tests.
	// The returned command must not have been started. Nil uses exec.Command.
	Command func(string, ...string) *exec.Cmd
	// OnUserInput handles native clarifications asynchronously. Permission,
	// command, file, and MCP approval requests are never sent to this callback.
	OnUserInput func(context.Context, json.RawMessage) (json.RawMessage, error)
	// OnApproval handles server-initiated command, file-change, and patch
	// approval requests asynchronously.
	OnApproval func(context.Context, string, json.RawMessage) (json.RawMessage, error)
}

// StartWithOptions is Start with explicit per-process working directory and
// configuration flags. The caller owns cancellation after the handshake and
// must call Close or CloseGracefully for every successful start.
func StartWithOptions(ctx context.Context, executable string, info ClientInfo, options StartOptions) (*Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if executable == "" {
		return nil, errors.New("codex executable is empty")
	}
	if info.Name == "" {
		info.Name = "quardexus_agentkit"
	}
	if info.Title == "" {
		info.Title = "Quardexus AgentKit"
	}
	if info.Version == "" {
		info.Version = "dev"
	}

	factory := options.Command
	if factory == nil {
		factory = exec.Command
	}
	program, args, err := agentkit.Installation{Kind: agentkit.KindCodex, Path: executable}.Program(append([]string{"app-server", "--listen", "stdio://"}, options.Args...)...)
	if err != nil {
		return nil, fmt.Errorf("start codex app-server: %w", err)
	}
	command := factory(program, args...)
	if command.Env == nil {
		command.Env = agentkit.ProcessEnvironment()
	}
	if options.Cwd != "" {
		command.Dir = options.Cwd
	}
	configureCommand(command)
	stdin, err := command.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("codex app-server stdin: %w", err)
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("codex app-server stdout: %w", err)
	}
	client := &Client{
		cmd: command, stdin: stdin, pending: make(map[int64]chan response),
		rawEvents: make(chan Notification), events: make(chan Notification, 256),
		pumpDone: make(chan struct{}), forceClose: make(chan struct{}),
		done: make(chan struct{}), closing: make(chan struct{}),
	}
	if options.OnUserInput != nil {
		client.userInput = newUserInputState(options.OnUserInput)
	}
	if options.OnApproval != nil {
		client.approvals = newApprovalState(options.OnApproval)
	}
	command.Stderr = &client.stderr
	if err := command.Start(); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("start codex app-server: %w", err)
	}
	go client.pumpEvents()
	go client.readLoop(stdout)

	handshakeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var initialized json.RawMessage
	if err := client.Request(handshakeCtx, "initialize", map[string]any{
		"clientInfo":   info,
		"capabilities": map[string]any{"experimentalApi": true},
	}, &initialized); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("initialize codex app-server: %w", err)
	}
	if err := client.Notify("initialized", map[string]any{}); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("acknowledge codex app-server: %w", err)
	}
	return client, nil
}

func (client *Client) Notifications() <-chan Notification { return client.events }
func (client *Client) Done() <-chan struct{}              { return client.done }

func (client *Client) Err() error {
	client.errMu.RLock()
	defer client.errMu.RUnlock()
	return client.lastErr
}

// Request sends one app-server request and decodes its result into result.
// Cancellation during a blocked write closes input: a partially written JSON
// frame cannot safely be followed by another request on this transport.
func (client *Client) Request(ctx context.Context, method string, params, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id := client.nextID.Add(1)
	reply := make(chan response, 1)
	client.mu.Lock()
	client.pending[id] = reply
	client.mu.Unlock()
	if err := client.writeContext(ctx, map[string]any{"method": method, "id": id, "params": params}); err != nil {
		client.removePending(id)
		return err
	}

	select {
	case <-ctx.Done():
		client.removePending(id)
		return ctx.Err()
	case <-client.done:
		client.removePending(id)
		if err := client.Err(); err != nil {
			return err
		}
		return io.EOF
	case value := <-reply:
		if value.err != nil {
			return value.err
		}
		if result == nil || len(value.result) == 0 || string(value.result) == "null" {
			return nil
		}
		if err := json.Unmarshal(value.result, result); err != nil {
			return fmt.Errorf("decode %s response: %w", method, err)
		}
		return nil
	}
}

func (client *Client) Notify(method string, params any) error {
	return client.write(map[string]any{"method": method, "params": params})
}

func (client *Client) write(value any) error {
	return client.writeContext(context.Background(), value)
}

func (client *Client) writeContext(ctx context.Context, value any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	payload = append(payload, '\n')
	// os.File.Close interrupts pending pipe I/O. It must remain independent of
	// writeMu, including when this request is queued behind another writer.
	stop := context.AfterFunc(ctx, func() { _ = client.closeInput() })
	defer stop()
	client.writeMu.Lock()
	defer client.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if client.inputClosed.Load() {
		return io.ErrClosedPipe
	}
	select {
	case <-client.done:
		return io.ErrClosedPipe
	default:
	}
	_, err = client.stdin.Write(payload)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (client *Client) triggerForceClose() {
	client.forceOnce.Do(func() {
		if client.forceClose != nil {
			close(client.forceClose)
		}
	})
}

// pumpEvents is the sole writer and closer of client.events so readLoop and
// forced shutdown timeouts can never race or panic on a closed channel.
func (client *Client) pumpEvents() {
	defer close(client.events)
	defer close(client.pumpDone)
	for {
		select {
		case n, ok := <-client.rawEvents:
			if !ok {
				return
			}
			select {
			case client.events <- n:
			case <-client.closing:
				return
			case <-client.forceClose:
				return
			}
		case <-client.closing:
			return
		case <-client.forceClose:
			return
		}
	}
}

func (client *Client) readLoop(stdout io.Reader) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		var message rpcMessage
		if err := json.Unmarshal(scanner.Bytes(), &message); err != nil {
			continue
		}
		if len(message.ID) > 0 && message.Method == "" {
			client.deliverResponse(message)
			continue
		}
		if len(message.ID) > 0 && message.Method != "" {
			if client.handleUserInput(message) {
				continue
			}
			if client.handleApproval(message) {
				continue
			}
			// Fail closed so an unsupported server-initiated request never hangs.
			_ = client.write(map[string]any{
				"id":    json.RawMessage(message.ID),
				"error": rpcError{Code: -32601, Message: "server request is not supported by this client"},
			})
			continue
		}
		if message.Method != "" {
			client.observeUserInputEvent(message)
			client.observeApprovalEvent(message)
			select {
			case client.rawEvents <- Notification{Method: message.Method, Params: message.Params}:
			case <-client.closing:
			case <-client.forceClose:
			case <-client.done:
			}
		}
	}
	close(client.rawEvents)
	err := scanner.Err()
	if client.cmd != nil {
		if err != nil && client.cmd.Process != nil {
			_ = client.cmd.Process.Kill()
		}
		waitErr := client.cmd.Wait()
		if err == nil {
			err = waitErr
		}
	}
	if err != nil {
		detail := client.stderr.Tail(800)
		if detail != "" {
			err = fmt.Errorf("codex app-server stopped: %w: %s", err, detail)
		}
	}
	select {
	case <-client.pumpDone:
	case <-client.forceClose:
	}
	client.shutdown(err)
}

func (client *Client) deliverResponse(message rpcMessage) {
	id, err := strconv.ParseInt(string(message.ID), 10, 64)
	if err != nil {
		return
	}
	client.mu.Lock()
	reply := client.pending[id]
	delete(client.pending, id)
	client.mu.Unlock()
	if reply == nil {
		return
	}
	if message.Error != nil {
		reply <- response{err: message.Error}
		return
	}
	reply <- response{result: message.Result}
}

func (client *Client) removePending(id int64) {
	client.mu.Lock()
	delete(client.pending, id)
	client.mu.Unlock()
}

func (client *Client) shutdown(err error) {
	client.closeOnce.Do(func() {
		client.cancelUserInputs()
		client.cancelApprovals()
		client.errMu.Lock()
		client.lastErr = err
		client.errMu.Unlock()
		close(client.done)
		client.mu.Lock()
		for id, reply := range client.pending {
			reply <- response{err: io.EOF}
			delete(client.pending, id)
		}
		client.mu.Unlock()
	})
}

func (client *Client) Close() error {
	select {
	case <-client.done:
		return nil
	default:
	}
	_ = client.closeInput()
	if client.cmd != nil && client.cmd.Process != nil {
		_ = client.cmd.Process.Kill()
	}
	select {
	case <-client.done:
	case <-time.After(5 * time.Second):
		client.triggerForceClose()
		client.shutdown(errors.New("timed out stopping codex app-server"))
	}
	return nil
}

func (client *Client) closeInput() error {
	// Never acquire writeMu here: a full stdin pipe may keep a writer holding
	// that mutex forever. Closing the OS pipe is what releases that writer.
	if !client.inputClosed.CompareAndSwap(false, true) {
		return nil
	}
	client.cancelUserInputs()
	client.cancelApprovals()
	if client.closing != nil {
		close(client.closing)
	}
	return client.stdin.Close()
}

// CloseGracefully closes stdin, drains remaining notifications and waits for
// app-server to flush its sessions and exit on its own. Nil proves exit status
// zero. A deadline force-stops the owned process and returns the context error;
// unlike Close, that outcome must not be treated as a clean native-session exit.
// Call only after the host has handled the active turn's terminal notification.
func (client *Client) CloseGracefully(ctx context.Context) error {
	select {
	case <-client.done:
		return client.Err()
	default:
	}
	if err := client.closeInput(); err != nil {
		_ = client.Close()
		return err
	}
	select {
	case <-client.done:
		return client.Err()
	case <-ctx.Done():
		_ = client.Close()
		return ctx.Err()
	}
}

func (client *Client) StartThread(ctx context.Context, cwd string) (string, error) {
	params := map[string]any{}
	if cwd != "" {
		params["cwd"] = cwd
	}
	var result struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := client.Request(ctx, "thread/start", params, &result); err != nil {
		return "", err
	}
	if result.Thread.ID == "" {
		return "", errors.New("thread/start returned an empty thread id")
	}
	return result.Thread.ID, nil
}

func (client *Client) ResumeThread(ctx context.Context, threadID string) error {
	if threadID == "" {
		return errors.New("thread id is empty")
	}
	return client.Request(ctx, "thread/resume", map[string]any{"threadId": threadID}, nil)
}

type TurnOptions struct {
	Cwd            string
	Model          string
	Effort         string
	ApprovalPolicy string
	SandboxPolicy  any
}

func (client *Client) StartTurn(ctx context.Context, threadID, text string, options TurnOptions) (string, error) {
	if err := agentkit.ValidateEffort(agentkit.KindCodexGUI, options.Effort); err != nil {
		return "", err
	}
	params := map[string]any{
		"threadId": threadID,
		"input":    []map[string]string{{"type": "text", "text": text}},
	}
	if options.Cwd != "" {
		params["cwd"] = options.Cwd
	}
	if options.Model != "" {
		params["model"] = options.Model
	}
	if options.Effort != "" {
		params["effort"] = options.Effort
	}
	if options.ApprovalPolicy != "" {
		params["approvalPolicy"] = options.ApprovalPolicy
	}
	if options.SandboxPolicy != nil {
		params["sandboxPolicy"] = options.SandboxPolicy
	}
	var result struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err := client.Request(ctx, "turn/start", params, &result); err != nil {
		return "", err
	}
	if result.Turn.ID == "" {
		return "", errors.New("turn/start returned an empty turn id")
	}
	return result.Turn.ID, nil
}

func (client *Client) InterruptTurn(ctx context.Context, threadID, turnID string) error {
	if threadID == "" || turnID == "" {
		return nil
	}
	return client.Request(ctx, "turn/interrupt", map[string]any{"threadId": threadID, "turnId": turnID}, nil)
}

const (
	// NotificationThreadCompacted is the deprecated notice that a thread's
	// history was compacted ({threadId, turnId}). Codex 0.160 no longer sends
	// it: the compaction turn's contextCompaction item proves the compaction.
	NotificationThreadCompacted = "thread/compacted"
	// NotificationThreadTokenUsage reports a thread's token usage
	// ({threadId, turnId, tokenUsage: {last, total, modelContextWindow}}).
	NotificationThreadTokenUsage = "thread/tokenUsage/updated"
	// NotificationConfigWarning reports a non-fatal configuration notice from
	// codex app-server ({summary, details}), such as unrecognized keys written
	// by another Codex surface into ~/.codex/config.toml.
	NotificationConfigWarning = "configWarning"
)

// ConfigWarning is the decoded payload of NotificationConfigWarning.
type ConfigWarning struct {
	Summary string `json:"summary"`
	Details string `json:"details,omitempty"`
}

// ParseConfigWarning decodes a NotificationConfigWarning notification.
func ParseConfigWarning(notification Notification) (ConfigWarning, bool) {
	if notification.Method != NotificationConfigWarning {
		return ConfigWarning{}, false
	}
	var params ConfigWarning
	if json.Unmarshal(notification.Params, &params) != nil {
		return ConfigWarning{}, false
	}
	return params, true
}

// CompactThread starts on-demand compaction of a loaded thread (resume it
// first). The request returns at once. The server runs the compaction as a
// turn of its own: ThreadCompacted recognizes its proof on Notifications, and
// that turn's turn/completed ends it.
func (client *Client) CompactThread(ctx context.Context, threadID string) error {
	if threadID == "" {
		return errors.New("thread id is empty")
	}
	return client.Request(ctx, "thread/compact/start", map[string]any{"threadId": threadID}, nil)
}

// TokenUsage is a thread's token accounting from NotificationThreadTokenUsage.
// Last is the most recent model call: its input is the current context
// occupancy. ModelContextWindow is the model's window, when reported.
type TokenUsage struct {
	Last               TokenUsageBreakdown `json:"last"`
	Total              TokenUsageBreakdown `json:"total"`
	ModelContextWindow *int64              `json:"modelContextWindow"`
}

type TokenUsageBreakdown struct {
	InputTokens           int64 `json:"inputTokens"`
	CachedInputTokens     int64 `json:"cachedInputTokens"`
	CacheWriteInputTokens int64 `json:"cacheWriteInputTokens"`
	OutputTokens          int64 `json:"outputTokens"`
	ReasoningOutputTokens int64 `json:"reasoningOutputTokens"`
	TotalTokens           int64 `json:"totalTokens"`
}

// ThreadTokenUsage decodes a NotificationThreadTokenUsage for threadID.
func ThreadTokenUsage(notification Notification, threadID string) (TokenUsage, bool) {
	if notification.Method != NotificationThreadTokenUsage {
		return TokenUsage{}, false
	}
	var params struct {
		ThreadID   string     `json:"threadId"`
		TokenUsage TokenUsage `json:"tokenUsage"`
	}
	if json.Unmarshal(notification.Params, &params) != nil || params.ThreadID != threadID {
		return TokenUsage{}, false
	}
	return params.TokenUsage, true
}

// ThreadCompacted reports whether a notification proves compaction of
// threadID: the completed contextCompaction item ({threadId, turnId, item}),
// or the older NotificationThreadCompacted notice.
func ThreadCompacted(notification Notification, threadID string) bool {
	if notification.Method != NotificationThreadCompacted && notification.Method != "item/completed" {
		return false
	}
	var params struct {
		ThreadID string `json:"threadId"`
		Item     struct {
			Type string `json:"type"`
		} `json:"item"`
	}
	if json.Unmarshal(notification.Params, &params) != nil || params.ThreadID != threadID {
		return false
	}
	return notification.Method == NotificationThreadCompacted || params.Item.Type == "contextCompaction"
}
