package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Handler serves what an ACP agent sends the client.
//
// SessionUpdate runs on the connection's read goroutine, in wire order, and must not block. RequestPermission runs on
// its own goroutine and blocks until the user decides; it must return promptly once ctx is cancelled (the agent went
// away).
type Handler interface {
	SessionUpdate(n SessionNotification)
	RequestPermission(ctx context.Context, req RequestPermissionRequest) (RequestPermissionResponse, error)
}

// Shutdown timings; tests shorten them.
var (
	closeGrace   = 2 * time.Second // after closing stdin, before SIGTERM
	termGrace    = 3 * time.Second // after SIGTERM, before SIGKILL
	drainTimeout = 2 * time.Second // after the process exits, for stdout to reach EOF
)

// Client is one ACP agent child process.
type Client struct {
	cmd    *exec.Cmd
	conn   *Conn
	stderr *tailBuffer

	done    chan struct{} // closed once the process has exited and stdout is drained
	waitErr error         // the process's exit error; read only after done

	closeOnce sync.Once
	closing   chan struct{}
}

// Start spawns the agent in dir and connects to its stdio. The process is the agent's to end: it exits on its own,
// or Close ends it.
func Start(cfg AgentConfig, dir string, h Handler) (*Client, error) {
	var cleanupOnce sync.Once
	cleanup := func() {
		if cfg.OnCleanup != nil {
			cleanupOnce.Do(cfg.OnCleanup)
		}
	}
	started := false
	defer func() {
		if !started {
			cleanup()
		}
	}()

	if cfg.Command == "" {
		return nil, errors.New("acp: agent has no command")
	}
	cmd := exec.Command(cfg.Command, cfg.Args...)
	cmd.Dir = dir
	var extraDirs []string
	if d := filepath.Dir(cfg.Command); d != "" && d != "." {
		extraDirs = append(extraDirs, d)
	}
	cmd.Env = append(EnrichedEnviron(extraDirs...), cfg.Env...)
	setProcAttr(cmd)

	// Own pipes, not cmd.*Pipe: Wait must not close our read ends or wait on copies that a grandchild holding the
	// pipes open could stall forever.
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		closeAll(stdinR, stdinW)
		return nil, err
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		closeAll(stdinR, stdinW, stdoutR, stdoutW)
		return nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdinR, stdoutW, stderrW
	if err := cmd.Start(); err != nil {
		closeAll(stdinR, stdinW, stdoutR, stdoutW, stderrR, stderrW)
		return nil, fmt.Errorf("acp: start %s: %w", cfg.Command, err)
	}
	closeAll(stdinR, stdoutW, stderrW) // the child's ends

	c := &Client{cmd: cmd, stderr: newTailBuffer(8 << 10), done: make(chan struct{}), closing: make(chan struct{})}
	go func() { _, _ = io.Copy(c.stderr, stderrR); _ = stderrR.Close() }()
	c.conn = NewConn(stdoutR, stdinW, &rpcAdapter{h: h})

	started = true
	go func() {
		c.waitErr = cmd.Wait()
		select {
		case <-c.conn.Done():
		case <-time.After(drainTimeout):
			_ = stdoutR.Close() // a grandchild still holds stdout; stop reading
			<-c.conn.Done()
		}
		_ = stdoutR.Close()
		cleanup()
		close(c.done)
	}()
	return c, nil
}

// Initialize performs the ACP handshake. fs and terminal are not offered, so the agent uses its own tools.
func (c *Client) Initialize(ctx context.Context, info Implementation) (InitializeResponse, error) {
	var resp InitializeResponse
	err := c.conn.Call(ctx, MethodInitialize, InitializeRequest{
		ProtocolVersion: ProtocolVersion,
		ClientInfo:      &info,
	}, &resp)
	if err != nil {
		return resp, fmt.Errorf("initialize: %w", c.explain(err))
	}
	if resp.ProtocolVersion != ProtocolVersion {
		return resp, fmt.Errorf("initialize: agent speaks ACP v%d, want v%d", resp.ProtocolVersion, ProtocolVersion)
	}
	return resp, nil
}

// NewSession opens a session rooted at cwd, injecting any provided MCP servers. Wire arrays (mcpServers and each
// server's headers) are always marshaled as JSON arrays, never null.
func (c *Client) NewSession(ctx context.Context, cwd string, mcpServers ...McpServer) (NewSessionResponse, error) {
	servers := normalizeMCPServers(mcpServers)
	var resp NewSessionResponse
	if err := c.conn.Call(ctx, MethodSessionNew, NewSessionRequest{Cwd: cwd, McpServers: servers}, &resp); err != nil {
		var rpcErr *Error
		if errors.As(err, &rpcErr) && rpcErr.Code == CodeAuthRequired {
			return resp, fmt.Errorf("session/new: agent needs authentication (log in with the harness's CLI first): %w", err)
		}
		return resp, fmt.Errorf("session/new: %w", c.explain(err))
	}
	if resp.SessionID == "" {
		return resp, errors.New("session/new: agent returned no sessionId")
	}
	return resp, nil
}

// LoadSession resumes a prior session by id rooted at cwd, injecting any provided MCP servers. Wire arrays (mcpServers
// and each server's headers) are always marshaled as JSON arrays, never null. When the agent omits sessionId in its
// response (standard ACP v1), LoadSession populates it with the requested sessionID.
func (c *Client) LoadSession(ctx context.Context, sessionID, cwd string, mcpServers ...McpServer) (LoadSessionResponse, error) {
	if strings.TrimSpace(sessionID) == "" {
		return LoadSessionResponse{}, errors.New("session/load: empty sessionId")
	}
	servers := normalizeMCPServers(mcpServers)
	var resp LoadSessionResponse
	if err := c.conn.Call(ctx, MethodSessionLoad, LoadSessionRequest{
		SessionID:  sessionID,
		Cwd:        cwd,
		McpServers: servers,
	}, &resp); err != nil {
		var rpcErr *Error
		if errors.As(err, &rpcErr) && rpcErr.Code == CodeAuthRequired {
			return resp, fmt.Errorf("session/load: agent needs authentication (log in with the harness's CLI first): %w", err)
		}
		return resp, fmt.Errorf("session/load: %w", c.explain(err))
	}
	if resp.SessionID == "" {
		resp.SessionID = sessionID
	}
	return resp, nil
}

func normalizeMCPServers(mcpServers []McpServer) []McpServer {
	servers := make([]McpServer, len(mcpServers))
	for i, s := range mcpServers {
		if s.Type == "http" || s.Type == "sse" {
			if s.Headers == nil {
				s.Headers = []HTTPHeader{}
			} else {
				s.Headers = append([]HTTPHeader(nil), s.Headers...)
			}
			s.Command, s.Args, s.Env = "", nil, nil
		} else {
			s.Type = ""
			if s.Args == nil {
				s.Args = []string{}
			} else {
				s.Args = append([]string(nil), s.Args...)
			}
			if s.Env == nil {
				s.Env = []EnvVariable{}
			} else {
				s.Env = append([]EnvVariable(nil), s.Env...)
			}
			s.URL, s.Headers = "", nil
		}
		servers[i] = s
	}
	return servers
}

// Prompt runs one turn and blocks until the agent reports why it stopped. A cancelled turn is not an error: it
// returns StopCancelled.
func (c *Client) Prompt(ctx context.Context, sessionID string, prompt []ContentBlock) (StopReason, error) {
	var resp PromptResponse
	if err := c.conn.Call(ctx, MethodSessionPrompt, PromptRequest{SessionID: sessionID, Prompt: prompt}, &resp); err != nil {
		return "", fmt.Errorf("session/prompt: %w", c.explain(err))
	}
	return resp.StopReason, nil
}

// Steer injects a user steering message into an active turn without cancelling it. Only call when
// InitializeResponse.SteerMethod() is non-empty (`_session/steering` for Codex-ACP / Claude-SDK-ACP,
// or `session/steer`).
func (c *Client) Steer(ctx context.Context, sessionID, method string, prompt []ContentBlock) error {
	if method == "" {
		method = MethodSessionSteer
	}
	if method == MethodSessionSteering {
		var resp SteerResponse
		req := SteerRequest{
			SessionID: sessionID,
			Prompt:    prompt,
			Meta: &SteerMeta{
				Steering: &SteerOptions{IdleBehavior: "promptRequired"},
			},
		}
		if err := c.conn.Call(ctx, method, req, &resp); err != nil {
			return fmt.Errorf("%s: %w", method, c.explain(err))
		}
		if resp.Outcome == "promptRequired" || resp.Reason == "noRunningTurn" {
			return fmt.Errorf("%s: no running turn (%s)", method, resp.Reason)
		}
		return nil
	}
	if err := c.conn.Call(ctx, method, PromptRequest{SessionID: sessionID, Prompt: prompt}, nil); err != nil {
		return fmt.Errorf("%s: %w", method, c.explain(err))
	}
	return nil
}

// Cancel asks the agent to stop the session's running turn.
func (c *Client) Cancel(sessionID string) error {
	return c.conn.Notify(MethodSessionCancel, CancelNotification{SessionID: sessionID})
}

// Authenticate invokes ACP authenticate with the chosen methodId.
func (c *Client) Authenticate(ctx context.Context, methodID string) error {
	if strings.TrimSpace(methodID) == "" {
		return errors.New("authenticate: empty methodId")
	}
	if err := c.conn.Call(ctx, MethodAuthenticate, AuthenticateRequest{MethodID: methodID}, nil); err != nil {
		return fmt.Errorf("authenticate: %w", c.explain(err))
	}
	return nil
}

// SetMode switches the active session's permission/operation mode via session/set_mode.
func (c *Client) SetMode(ctx context.Context, sessionID, modeID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return errors.New("session/set_mode: empty sessionId")
	}
	if strings.TrimSpace(modeID) == "" {
		return errors.New("session/set_mode: empty modeId")
	}
	if err := c.conn.Call(ctx, MethodSessionSetMode, SetModeRequest{SessionID: sessionID, ModeID: modeID}, nil); err != nil {
		return fmt.Errorf("session/set_mode: %w", c.explain(err))
	}
	return nil
}

// SetModel switches the active session's model via session/set_model (legacy fallback when configOptions are absent).
func (c *Client) SetModel(ctx context.Context, sessionID, modelID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return errors.New("session/set_model: empty sessionId")
	}
	if strings.TrimSpace(modelID) == "" {
		return errors.New("session/set_model: empty modelId")
	}
	if err := c.conn.Call(ctx, MethodSessionSetModel, SetModelRequest{SessionID: sessionID, ModelID: modelID}, nil); err != nil {
		return fmt.Errorf("session/set_model: %w", c.explain(err))
	}
	return nil
}

// SetConfigOption updates one ACP session config option (e.g. model, thought_level, mode) and returns the full updated list.
func (c *Client) SetConfigOption(ctx context.Context, sessionID, configID, value string) ([]ConfigOption, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, errors.New("session/set_config_option: empty sessionId")
	}
	if strings.TrimSpace(configID) == "" {
		return nil, errors.New("session/set_config_option: empty configId")
	}
	var resp SetConfigOptionResponse
	if err := c.conn.Call(ctx, MethodSessionSetConfigOption, SetConfigOptionRequest{
		SessionID: sessionID,
		ConfigID:  configID,
		Value:     value,
	}, &resp); err != nil {
		return nil, fmt.Errorf("session/set_config_option: %w", c.explain(err))
	}
	return resp.ConfigOptions, nil
}

// CloseSession politely closes an ACP session when the agent advertises sessionCapabilities.close.
func (c *Client) CloseSession(ctx context.Context, sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return nil
	}
	if err := c.conn.Call(ctx, MethodSessionClose, CloseSessionRequest{SessionID: sessionID}, nil); err != nil {
		return fmt.Errorf("session/close: %w", c.explain(err))
	}
	return nil
}

// Done is closed once the agent process has exited.
func (c *Client) Done() <-chan struct{} { return c.done }

// ExitErr is the process's exit error, valid once Done is closed.
func (c *Client) ExitErr() error {
	<-c.done
	return c.waitErr
}

// Stderr is the tail of the agent's stderr.
func (c *Client) Stderr() string { return c.stderr.String() }

// ExitReason describes how the process ended, with its stderr tail. Valid once Done is closed.
func (c *Client) ExitReason() string {
	reason := "exit status 0"
	if err := c.ExitErr(); err != nil {
		reason = err.Error()
	}
	if tail := strings.TrimSpace(c.Stderr()); tail != "" {
		reason += ": " + lastLines(tail, 5)
	}
	return reason
}

// Close ends the agent: it closes stdin, then sends SIGTERM after a grace period and SIGKILL after another. It
// returns once the process has exited, and is safe to call more than once.
func (c *Client) Close() {
	c.closeOnce.Do(func() {
		close(c.closing)
		_ = c.conn.Close()
		select {
		case <-c.done:
			return
		case <-time.After(closeGrace):
		}
		_ = terminate(c.cmd.Process)
		select {
		case <-c.done:
			return
		case <-time.After(termGrace):
		}
		_ = kill(c.cmd.Process)
	})
	<-c.done
}

// Closing reports whether Close has been called.
func (c *Client) Closing() bool {
	select {
	case <-c.closing:
		return true
	default:
		return false
	}
}

// explain adds the agent's exit reason to an error caused by the connection dying under a call.
func (c *Client) explain(err error) error {
	if !errors.Is(err, ErrClosed) || c.Closing() {
		return err
	}
	select {
	case <-c.done:
		return fmt.Errorf("%w (agent exited: %s)", err, c.ExitReason())
	case <-time.After(100 * time.Millisecond):
		return err
	}
}

type rpcAdapter struct{ h Handler }

func (a *rpcAdapter) HandleNotification(method string, params json.RawMessage) {
	if method != MethodSessionUpdate {
		return
	}
	var n SessionNotification
	if err := json.Unmarshal(params, &n); err != nil {
		return // a malformed update cannot be shown; skip it rather than kill the session
	}
	a.h.SessionUpdate(n)
}

func (a *rpcAdapter) HandleRequest(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case MethodRequestPermission:
		var req RequestPermissionRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &Error{Code: CodeInvalidParams, Message: err.Error()}
		}
		return a.h.RequestPermission(ctx, req)
	default:
		return nil, MethodNotFound(method)
	}
}

func closeAll(files ...*os.File) {
	for _, f := range files {
		_ = f.Close()
	}
}

func lastLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func newTailBuffer(max int) *tailBuffer { return &tailBuffer{max: max} }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
