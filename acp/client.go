// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quardexus/agentkit"
)

// Options configures an ACP stdio client subprocess.
type Options struct {
	Command string
	Args    []string
	// Env explicitly supplies additional variables (including provider credentials) only to the agent.
	Env              map[string]string
	Cwd              string
	MCPServers       []MCPServer
	ClientInfo       ClientInfo
	Policy           Policy
	HandshakeTimeout time.Duration
	CancelGrace      time.Duration
	OnUpdate         func(sessionID string, update SessionUpdate)
	Kind             agentkit.Kind
}

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type pendingCall struct {
	ch chan rpcEnvelope
}

type stderrTail struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (s *stderrTail) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf.Write(p)
	if s.buf.Len() > s.max {
		b := s.buf.Bytes()
		kept := append([]byte(nil), b[len(b)-s.max:]...)
		s.buf.Reset()
		s.buf.Write(kept)
	}
	return len(p), nil
}

func (s *stderrTail) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.TrimSpace(s.buf.String())
}

// Client manages one ACP v1 JSON-RPC 2.0 stdio connection to an agent process.
const maxPendingRequests = 128

type Client struct {
	callbackCtx   context.Context
	stopCallbacks context.CancelFunc
	callbackSlots chan struct{}
	opts          Options
	cmd           *exec.Cmd
	launch        agentkit.CommandLaunch
	stdin         io.WriteCloser
	stdout        io.ReadCloser
	stderr        *stderrTail
	callbacks     *callbackState

	writeMu sync.Mutex
	mu      sync.Mutex
	nextID  atomic.Int64
	pending map[string]*pendingCall
	closed  bool
	initRes InitializeResult

	updateMu sync.RWMutex
	onUpdate func(sessionID string, update SessionUpdate)

	readerDone chan struct{}
	closeOnce  sync.Once
	closeErr   error
}

// Start launches the agent subprocess and starts the JSON-RPC reader loop.
// Call Initialize next to negotiate ACP v1 capabilities.
func Start(ctx context.Context, opts Options) (*Client, error) {
	if strings.TrimSpace(opts.Command) == "" {
		return nil, errors.New("acp command is required")
	}
	if opts.ClientInfo.Name == "" {
		opts.ClientInfo = ClientInfo{Name: "agentkit", Version: "0.1.20"}
	}
	if opts.HandshakeTimeout <= 0 {
		opts.HandshakeTimeout = DefaultHandshakeTimeout
	}
	if opts.CancelGrace <= 0 {
		opts.CancelGrace = DefaultCancelGracePeriod
	}
	if opts.Policy.WorkspaceDir == "" {
		opts.Policy.WorkspaceDir = opts.Cwd
	}

	// Never tie the subprocess lifetime directly to a short handshake context;
	// explicit Close() and turn-level cancellation manage lifecycle cleanly.
	program, args, err := agentkit.Installation{Kind: opts.Kind, Path: opts.Command}.Program(opts.Args...)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(program, args...)
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	env, err := childEnvironment(opts.Env, nil)
	if err != nil {
		return nil, err
	}
	cmd.Env = env

	stderr := &stderrTail{max: MaxStderrBytes}
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	launch := newOwnedLaunch(context.Background(), cmd, opts.Kind)
	stdout, err := launch.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := launch.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}

	callbackCtx, stopCallbacks := context.WithCancel(context.Background())
	c := &Client{
		callbackCtx: callbackCtx, stopCallbacks: stopCallbacks, callbackSlots: make(chan struct{}, 32),
		opts:       opts,
		cmd:        cmd,
		launch:     launch,
		stdin:      stdin,
		stdout:     stdout,
		stderr:     stderr,
		callbacks:  newCallbackState(opts.Policy),
		pending:    make(map[string]*pendingCall),
		onUpdate:   opts.OnUpdate,
		readerDone: make(chan struct{}),
	}
	go c.readLoop()
	_ = ctx
	return c, nil
}

// SetUpdateHandler replaces the session/update notification callback.
func (c *Client) SetUpdateHandler(fn func(sessionID string, update SessionUpdate)) {
	c.updateMu.Lock()
	c.onUpdate = fn
	c.updateMu.Unlock()
}

// InitResult returns the last InitializeResult negotiated with the agent.
func (c *Client) InitResult() InitializeResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.initRes
}

// Stderr returns the bounded diagnostic stderr tail captured from the agent.
func (c *Client) Stderr() string {
	return c.stderr.String()
}

// Initialize runs the ACP v1 initialize handshake under HandshakeTimeout.
func (c *Client) Initialize(ctx context.Context) (InitializeResult, error) {
	hctx, cancel := context.WithTimeout(ctx, c.opts.HandshakeTimeout)
	defer cancel()
	params := InitializeParams{
		ProtocolVersion: ProtocolVersion,
		ClientInfo:      c.opts.ClientInfo,
		ClientCapabilities: ClientCapabilities{
			FS: FSCapabilities{
				ReadTextFile:  !c.opts.Policy.NoTools,
				WriteTextFile: c.opts.Policy.allowsWrite(),
			},
			Terminal: c.opts.Policy.allowsExec(),
		},
	}
	var res InitializeResult
	if err := c.call(hctx, "initialize", params, &res); err != nil {
		return InitializeResult{}, err
	}
	c.mu.Lock()
	c.initRes = res
	c.mu.Unlock()
	return res, nil
}

// Authenticate sends an ACP authenticate request for a specific auth method ID.
func (c *Client) Authenticate(ctx context.Context, methodID string) error {
	hctx, cancel := context.WithTimeout(ctx, c.opts.HandshakeTimeout)
	defer cancel()
	return c.call(hctx, "authenticate", map[string]any{"methodId": methodID}, nil)
}

// Logout sends an ACP logout request.
func (c *Client) Logout(ctx context.Context) error {
	hctx, cancel := context.WithTimeout(ctx, c.opts.HandshakeTimeout)
	defer cancel()
	return c.call(hctx, "logout", map[string]any{}, nil)
}

func mcpServersWire(servers []MCPServer) any {
	if len(servers) == 0 {
		return []any{}
	}
	return servers
}

// NewSession calls session/new under HandshakeTimeout using Options.MCPServers.
func (c *Client) NewSession(ctx context.Context, cwd string) (SessionResponse, error) {
	return c.NewSessionWithMCP(ctx, cwd, c.opts.MCPServers)
}

// NewSessionWithMCP calls session/new with explicit MCP servers.
func (c *Client) NewSessionWithMCP(ctx context.Context, cwd string, servers []MCPServer) (SessionResponse, error) {
	hctx, cancel := context.WithTimeout(ctx, c.opts.HandshakeTimeout)
	defer cancel()
	var res SessionResponse
	err := c.call(hctx, "session/new", map[string]any{
		"cwd":        cwd,
		"mcpServers": mcpServersWire(servers),
	}, &res)
	return res, err
}

// LoadSession calls session/load under HandshakeTimeout using Options.MCPServers.
func (c *Client) LoadSession(ctx context.Context, sessionID, cwd string) (SessionResponse, error) {
	return c.LoadSessionWithMCP(ctx, sessionID, cwd, c.opts.MCPServers)
}

// LoadSessionWithMCP calls session/load with explicit MCP servers.
func (c *Client) LoadSessionWithMCP(ctx context.Context, sessionID, cwd string, servers []MCPServer) (SessionResponse, error) {
	hctx, cancel := context.WithTimeout(ctx, c.opts.HandshakeTimeout)
	defer cancel()
	var res SessionResponse
	err := c.call(hctx, "session/load", map[string]any{
		"sessionId":  sessionID,
		"cwd":        cwd,
		"mcpServers": mcpServersWire(servers),
	}, &res)
	if res.SessionID == "" {
		res.SessionID = sessionID
	}
	return res, err
}

// ResumeSession calls session/resume under HandshakeTimeout.
func (c *Client) ResumeSession(ctx context.Context, sessionID, cwd string) (SessionResponse, error) {
	hctx, cancel := context.WithTimeout(ctx, c.opts.HandshakeTimeout)
	defer cancel()
	var res SessionResponse
	err := c.call(hctx, "session/resume", map[string]any{
		"sessionId": sessionID,
		"cwd":       cwd,
	}, &res)
	if res.SessionID == "" {
		res.SessionID = sessionID
	}
	return res, err
}

// ListSessions calls session/list under HandshakeTimeout.
func (c *Client) ListSessions(ctx context.Context, cwd, cursor string) (SessionListResult, error) {
	hctx, cancel := context.WithTimeout(ctx, c.opts.HandshakeTimeout)
	defer cancel()
	params := map[string]any{}
	if cwd != "" {
		params["cwd"] = cwd
	}
	if cursor != "" {
		params["cursor"] = cursor
	}
	var res SessionListResult
	err := c.call(hctx, "session/list", params, &res)
	return res, err
}

// SetMode calls session/set_mode under HandshakeTimeout.
func (c *Client) SetMode(ctx context.Context, sessionID, modeID string) error {
	hctx, cancel := context.WithTimeout(ctx, c.opts.HandshakeTimeout)
	defer cancel()
	return c.call(hctx, "session/set_mode", map[string]any{
		"sessionId": sessionID,
		"modeId":    modeID,
	}, nil)
}

// SetConfigOption calls session/set_config_option under HandshakeTimeout.
func (c *Client) SetConfigOption(ctx context.Context, sessionID, configID string, value any) ([]SessionConfigOption, error) {
	hctx, cancel := context.WithTimeout(ctx, c.opts.HandshakeTimeout)
	defer cancel()
	var res struct {
		ConfigOptions []SessionConfigOption `json:"configOptions"`
	}
	if err := c.call(hctx, "session/set_config_option", map[string]any{
		"sessionId": sessionID,
		"configId":  configID,
		"value":     value,
	}, &res); err != nil {
		return nil, err
	}
	return res.ConfigOptions, nil
}

// CloseSession calls session/close if advertised by the agent.
func (c *Client) CloseSession(ctx context.Context, sessionID string) error {
	hctx, cancel := context.WithTimeout(ctx, c.opts.HandshakeTimeout)
	defer cancel()
	return c.call(hctx, "session/close", map[string]any{"sessionId": sessionID}, nil)
}

// Cancel sends a session/cancel notification for the active turn.
func (c *Client) Cancel(sessionID string) error {
	return c.notify("session/cancel", map[string]any{"sessionId": sessionID})
}

// Prompt sends session/prompt using the caller's context with no artificial
// short timeout. If onDispatch is non-nil it runs immediately before the
// JSON-RPC request hits stdin; returning an error aborts before sending.
func (c *Client) Prompt(ctx context.Context, sessionID string, blocks []ContentBlock, onDispatch func() error) (PromptResult, error) {
	if err := ctx.Err(); err != nil {
		return PromptResult{}, err
	}
	if onDispatch != nil {
		if err := onDispatch(); err != nil {
			return PromptResult{}, err
		}
	}
	id := c.nextID.Add(1)
	idKey := fmt.Sprint(id)
	ch := make(chan rpcEnvelope, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return PromptResult{}, ErrClosed
	}
	if len(c.pending) >= maxPendingRequests {
		c.mu.Unlock()
		return PromptResult{}, errors.New("too many pending requests")
	}
	c.pending[idKey] = &pendingCall{ch: ch}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, idKey)
		c.mu.Unlock()
	}()

	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "session/prompt",
		"params": map[string]any{
			"sessionId": sessionID,
			"prompt":    blocks,
		},
	}
	if err := c.writeJSON(req); err != nil {
		return PromptResult{}, err
	}
	select {
	case msg, ok := <-ch:
		if !ok {
			return PromptResult{}, c.eofError()
		}
		if msg.Error != nil {
			return PromptResult{}, c.wrapRPCError(msg.Error)
		}
		var res PromptResult
		if len(msg.Result) > 0 {
			if err := json.Unmarshal(msg.Result, &res); err != nil {
				return PromptResult{}, fmt.Errorf("%w: decode session/prompt: %v", ErrProtocol, err)
			}
		}
		return res, nil
	case <-ctx.Done():
		_ = c.Cancel(sessionID)
		timer := time.NewTimer(c.opts.CancelGrace)
		defer timer.Stop()
		select {
		case msg, ok := <-ch:
			if ok && msg.Error == nil {
				var res PromptResult
				_ = json.Unmarshal(msg.Result, &res)
				return res, ctx.Err()
			}
		case <-timer.C:
			_ = c.Close()
		}
		return PromptResult{}, ctx.Err()
	}
}

func (c *Client) call(ctx context.Context, method string, params any, out any) error {
	id := c.nextID.Add(1)
	idKey := fmt.Sprint(id)
	ch := make(chan rpcEnvelope, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClosed
	}
	if len(c.pending) >= maxPendingRequests {
		c.mu.Unlock()
		return errors.New("too many pending requests")
	}
	c.pending[idKey] = &pendingCall{ch: ch}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, idKey)
		c.mu.Unlock()
	}()

	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}
	if err := c.writeJSON(req); err != nil {
		return err
	}
	select {
	case msg, ok := <-ch:
		if !ok {
			return c.eofError()
		}
		if msg.Error != nil {
			return c.wrapRPCError(msg.Error)
		}
		if out != nil && len(msg.Result) > 0 {
			if err := json.Unmarshal(msg.Result, out); err != nil {
				return fmt.Errorf("%w: decode %s: %v", ErrProtocol, method, err)
			}
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) notify(method string, params any) error {
	return c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

func (c *Client) writeJSON(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.stdin.Write(raw)
	return err
}

func (c *Client) wrapRPCError(err *RPCError) error {
	if err.Code == ErrCodeAuthRequired {
		return &AuthRequiredError{
			RPCError:    *err,
			AuthMethods: c.InitResult().AuthMethods,
		}
	}
	return err
}

func (c *Client) eofError() error {
	if tail := c.Stderr(); tail != "" {
		return fmt.Errorf("%w: %s", ErrClosed, tail)
	}
	return ErrClosed
}

func (c *Client) readLoop() {
	defer func() {
		c.stopCallbacks()
		c.callbacks.closeAll()
		c.mu.Lock()
		c.closed = true
		for id, p := range c.pending {
			close(p.ch)
			delete(c.pending, id)
		}
		c.mu.Unlock()
		close(c.readerDone)
	}()

	scanner := bufio.NewScanner(c.stdout)
	scanner.Buffer(make([]byte, 16<<10), MaxFrameBytes)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var env rpcEnvelope
		if err := json.Unmarshal(line, &env); err != nil {
			continue
		}
		if env.Method != "" && len(env.ID) == 0 {
			c.handleNotification(env)
			continue
		}
		if env.Method != "" && len(env.ID) > 0 {
			select {
			case c.callbackSlots <- struct{}{}:
				go func(request rpcEnvelope) { defer func() { <-c.callbackSlots }(); c.handleAgentRequest(request) }(env)
			default:
				_ = c.writeJSON(map[string]any{"jsonrpc": "2.0", "id": env.ID, "error": &RPCError{Code: ErrCodeInternalError, Message: "callback limit reached"}})
			}
			continue
		}
		idKey := strings.Trim(string(env.ID), `" `)
		c.mu.Lock()
		p, ok := c.pending[idKey]
		c.mu.Unlock()
		if ok {
			select {
			case p.ch <- env:
			default:
			}
		}
	}
}

func (c *Client) handleNotification(env rpcEnvelope) {
	if env.Method != "session/update" {
		return
	}
	var payload struct {
		SessionID string        `json:"sessionId"`
		Update    SessionUpdate `json:"update"`
	}
	if err := json.Unmarshal(env.Params, &payload); err != nil {
		return
	}
	c.updateMu.RLock()
	fn := c.onUpdate
	c.updateMu.RUnlock()
	if fn != nil {
		fn(payload.SessionID, payload.Update)
	}
}

func (c *Client) handleAgentRequest(env rpcEnvelope) {
	ctx, cancel := context.WithTimeout(c.callbackCtx, 6*time.Hour)
	defer cancel()
	reply := func(result any, rpcErr *RPCError) {
		resp := map[string]any{
			"jsonrpc": "2.0",
			"id":      json.RawMessage(env.ID),
		}
		if rpcErr != nil {
			resp["error"] = rpcErr
		} else {
			resp["result"] = result
		}
		_ = c.writeJSON(resp)
	}

	switch env.Method {
	case "session/request_permission":
		var params RequestPermissionParams
		if err := json.Unmarshal(env.Params, &params); err != nil {
			reply(nil, &RPCError{Code: ErrCodeInvalidParams, Message: err.Error()})
			return
		}
		outcome := c.callbacks.handlePermission(ctx, params)
		reply(RequestPermissionResult{Outcome: outcome}, nil)
	case "fs/read_text_file":
		var params ReadTextFileParams
		if err := json.Unmarshal(env.Params, &params); err != nil {
			reply(nil, &RPCError{Code: ErrCodeInvalidParams, Message: err.Error()})
			return
		}
		res, err := c.callbacks.readTextFile(params)
		if err != nil {
			reply(nil, &RPCError{Code: ErrCodeInternalError, Message: err.Error()})
			return
		}
		reply(res, nil)
	case "fs/write_text_file":
		var params WriteTextFileParams
		if err := json.Unmarshal(env.Params, &params); err != nil {
			reply(nil, &RPCError{Code: ErrCodeInvalidParams, Message: err.Error()})
			return
		}
		res, err := c.callbacks.writeTextFile(params)
		if err != nil {
			reply(nil, &RPCError{Code: ErrCodeInternalError, Message: err.Error()})
			return
		}
		reply(res, nil)
	case "terminal/create":
		var params TerminalCreateParams
		if err := json.Unmarshal(env.Params, &params); err != nil {
			reply(nil, &RPCError{Code: ErrCodeInvalidParams, Message: err.Error()})
			return
		}
		res, err := c.callbacks.createTerminal(c.callbackCtx, params)
		if err != nil {
			reply(nil, &RPCError{Code: ErrCodeInternalError, Message: err.Error()})
			return
		}
		reply(res, nil)
	case "terminal/output":
		var params TerminalIDParams
		if err := json.Unmarshal(env.Params, &params); err != nil {
			reply(nil, &RPCError{Code: ErrCodeInvalidParams, Message: err.Error()})
			return
		}
		res, err := c.callbacks.terminalOutput(params)
		if err != nil {
			reply(nil, &RPCError{Code: ErrCodeInternalError, Message: err.Error()})
			return
		}
		reply(res, nil)
	case "terminal/wait_for_exit":
		var params TerminalIDParams
		if err := json.Unmarshal(env.Params, &params); err != nil {
			reply(nil, &RPCError{Code: ErrCodeInvalidParams, Message: err.Error()})
			return
		}
		res, err := c.callbacks.terminalWait(ctx, params)
		if err != nil {
			reply(nil, &RPCError{Code: ErrCodeInternalError, Message: err.Error()})
			return
		}
		reply(res, nil)
	case "terminal/kill":
		var params TerminalIDParams
		if err := json.Unmarshal(env.Params, &params); err != nil {
			reply(nil, &RPCError{Code: ErrCodeInvalidParams, Message: err.Error()})
			return
		}
		res, err := c.callbacks.terminalKill(params)
		if err != nil {
			reply(nil, &RPCError{Code: ErrCodeInternalError, Message: err.Error()})
			return
		}
		reply(res, nil)
	case "terminal/release":
		var params TerminalIDParams
		if err := json.Unmarshal(env.Params, &params); err != nil {
			reply(nil, &RPCError{Code: ErrCodeInvalidParams, Message: err.Error()})
			return
		}
		res, err := c.callbacks.terminalRelease(params)
		if err != nil {
			reply(nil, &RPCError{Code: ErrCodeInternalError, Message: err.Error()})
			return
		}
		reply(res, nil)
	default:
		reply(nil, &RPCError{Code: ErrCodeMethodNotFound, Message: "unsupported client method: " + env.Method})
	}
}

// Close closes stdio, terminates any managed terminals and the agent process,
// and waits for the reader loop to exit.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		c.stopCallbacks()
		c.callbacks.closeAll()
		_ = c.stdin.Close()
		_ = c.launch.Kill()
		_ = c.stdout.Close()
		<-c.readerDone
		_ = c.launch.Wait()
	})
	return c.closeErr
}
