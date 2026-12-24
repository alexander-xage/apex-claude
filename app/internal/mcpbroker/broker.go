// Package mcpbroker serves ApexCode's in-process Model Context Protocol (MCP) broker over localhost Streamable HTTP.
//
// Each ACP child session receives its own cryptographic bearer token in session/new's mcpServers header list, binding
// every tool call to an authenticated caller threadId without trusting tool arguments. The package uses only the Go
// standard library and never imports Wails.
package mcpbroker

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// ServerName and ServerVersion identify the broker in MCP initialize responses.
	ServerName    = "apexcode-mcp"
	ServerVersion = "0.1.0-dev"

	// DefaultProtocolVersion is returned when the client asks for an unknown MCP version.
	DefaultProtocolVersion = "2025-06-18"

	maxRequestBytes = 1 << 20 // 1 MiB
	tokenBytes      = 32      // 256-bit random secret
)

var supportedProtocolVersions = []string{
	"2025-06-18",
	"2025-03-26",
	"2024-11-05",
}

// JSON-RPC 2.0 standard error codes.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

// Tool names exposed by the broker.
const (
	ToolListSessions          = "list_sessions"
	ToolSendMessage           = "send_message"
	ToolLaunchThread          = "launch_thread"
	ToolSpawnSubagent         = "spawn_subagent"
	ToolSpawnInternalSubagent = "spawn_internal_subagent"
	ToolDelegateWorker        = "delegate_worker"
	ToolWorkerStatus          = "worker_status"
	ToolGetAppState           = "get_app_state"
	ToolConfigureSettings     = "configure_settings"
	ToolManageAppWindow       = "manage_app_window"
	ToolManageMCPServers      = "manage_mcp_servers"
	ToolReadApexCodeGuide     = "read_apexcode_guide"
	ToolOpenFile              = "open_file"
)

// ServerInstructions is returned in MCP initialize responses so every ACP agent knows how to use ApexCode's
// cross-ACP communication and app-control tools.
const ServerInstructions = `ApexCode provides native cross-ACP communication and app-control tools via this MCP server:
- launch_thread: Start an independent top-level peer thread on any ACP harness (agy, claude, codex) with optional model, effort, workspace/cwd, skills, and initial prompt. Communicates peer-to-peer via send_message; does not auto-report.
- spawn_subagent: Start a cross-ACP child subagent on any ACP harness (can differ from your own) nested under your thread. Auto-reports its final result back to you; use for parallel slices or delegating to another provider/model.
- spawn_internal_subagent: Start a same-harness child subagent locked to your current ACP harness (e.g. a lighter model or fresh context on the same provider). Auto-reports its final result back to you.
- list_sessions / send_message: Discover active threads and message any peer or child thread directly (self-prompting is blocked).
- delegate_worker / worker_status: Spawn and monitor git-worktree-isolated Apex workers when .apex/workers/ is enabled.
- get_app_state / configure_settings / manage_app_window / manage_mcp_servers: Inspect and configure ApexCode settings, windows, workspaces, and global MCP servers.
- open_file: Open a local file (text/code, image, PDF) or directory in an ApexCode File Browser tab for the user to inspect (optional mode: "tab" or "split").
- read_apexcode_guide: Passive guide tool—call with an optional topic (overview, architecture, settings, windows, mcp, comms, shortcuts, all) whenever you need to understand how ApexCode works.`

// ErrBrokerClosed is returned when issuing tokens on a closed broker.
var ErrBrokerClosed = errors.New("mcpbroker: broker closed")

// ListSessionsArgs filters list_sessions.
type ListSessionsArgs struct {
	WorkspaceID    string `json:"workspaceId,omitempty"`
	IncludeStopped bool   `json:"includeStopped,omitempty"`
}

// SessionSummary is one thread row returned by list_sessions.
type SessionSummary struct {
	ThreadID       string `json:"threadId"`
	Title          string `json:"title"`
	WorkspaceID    string `json:"workspaceId"`
	Harness        string `json:"harness"`
	State          string `json:"state"`
	Role           string `json:"role,omitempty"`
	ParentThreadID string `json:"parentThreadId,omitempty"`
	WorkerID       string `json:"workerId,omitempty"`
	Cwd            string `json:"cwd"`
}

// ListSessionsResult is the structured output of list_sessions.
type ListSessionsResult struct {
	CallerThreadID string           `json:"callerThreadId"`
	Sessions       []SessionSummary `json:"sessions"`
}

// SendMessageArgs are the arguments to send_message.
type SendMessageArgs struct {
	To      string `json:"to"`
	Body    string `json:"body"`
	Summary string `json:"summary,omitempty"`
}

// SendMessageResult is the structured output of send_message.
type SendMessageResult struct {
	Delivered    bool   `json:"delivered"`
	Delivery     string `json:"delivery"` // "woken" | "queued"
	FromThreadID string `json:"fromThreadId"`
	ToThreadID   string `json:"toThreadId"`
	ToTitle      string `json:"toTitle"`
	QueueDepth   int    `json:"queueDepth"`
}

// DelegateWorkerArgs are the arguments to delegate_worker.
type DelegateWorkerArgs struct {
	Slug     string   `json:"slug"`
	Brief    string   `json:"brief"`
	Harness  string   `json:"harness,omitempty"`
	Title    string   `json:"title,omitempty"`
	RepoPath string   `json:"repoPath,omitempty"`
	Base     string   `json:"base,omitempty"`
	Item     string   `json:"item,omitempty"`
	Skills   []string `json:"skills,omitempty"`
}

// DelegateWorkerResult is the structured output of delegate_worker.
type DelegateWorkerResult struct {
	WorkerID       string `json:"workerId"`
	ThreadID       string `json:"threadId"`
	ParentThreadID string `json:"parentThreadId"`
	Title          string `json:"title"`
	Harness        string `json:"harness"`
	Branch         string `json:"branch"`
	Base           string `json:"base"`
	WorktreePath   string `json:"worktreePath"`
	RepoPath       string `json:"repoPath"`
	State          string `json:"state"`
}

// WorkerStatusArgs filters worker_status.
type WorkerStatusArgs struct {
	WorkerID string `json:"workerId,omitempty"`
}

// DelegatedWorkerStatus is one delegated worker's combined ACP and git worktree status.
type DelegatedWorkerStatus struct {
	WorkerID     string `json:"workerId"`
	ThreadID     string `json:"threadId"`
	Title        string `json:"title"`
	Harness      string `json:"harness"`
	State        string `json:"state"`
	WorkerState  string `json:"workerState"`
	Branch       string `json:"branch"`
	WorktreePath string `json:"worktreePath"`
	Ahead        int    `json:"ahead"`
	Dirty        int    `json:"dirty"`
	LastOutput   string `json:"lastOutput"`
}

// WorkerStatusResult is the structured output of worker_status.
type WorkerStatusResult struct {
	Workers []DelegatedWorkerStatus `json:"workers"`
}

// LaunchThreadArgs are the arguments to launch_thread (top-level peer thread).
type LaunchThreadArgs struct {
	Title       string   `json:"title,omitempty"`
	Prompt      string   `json:"prompt,omitempty"`
	Harness     string   `json:"harness,omitempty"`
	AccountID   string   `json:"accountId,omitempty"`
	Model       string   `json:"model,omitempty"`
	Effort      string   `json:"effort,omitempty"`
	Ultracode   bool     `json:"ultracode,omitempty"`
	WorkspaceID string   `json:"workspaceId,omitempty"`
	Cwd         string   `json:"cwd,omitempty"`
	Skills      []string `json:"skills,omitempty"`
}

// LaunchThreadResult is the structured output of launch_thread.
type LaunchThreadResult struct {
	ThreadID    string `json:"threadId"`
	Title       string `json:"title"`
	WorkspaceID string `json:"workspaceId"`
	Harness     string `json:"harness"`
	AccountID   string `json:"accountId,omitempty"`
	Model       string `json:"model,omitempty"`
	Effort      string `json:"effort,omitempty"`
	Cwd         string `json:"cwd"`
	State       string `json:"state"`
}

// SpawnSubagentArgs are the arguments to spawn_subagent (cross-ACP child subagent) and spawn_internal_subagent
// (same-harness child subagent).
type SpawnSubagentArgs struct {
	Brief     string   `json:"brief"`
	Title     string   `json:"title,omitempty"`
	Role      string   `json:"role,omitempty"`
	Harness   string   `json:"harness,omitempty"`
	AccountID string   `json:"accountId,omitempty"`
	Model     string   `json:"model,omitempty"`
	Effort    string   `json:"effort,omitempty"`
	Ultracode bool     `json:"ultracode,omitempty"`
	Cwd       string   `json:"cwd,omitempty"`
	Skills    []string `json:"skills,omitempty"`
}

// SpawnSubagentResult is the structured output of spawn_subagent and spawn_internal_subagent.
type SpawnSubagentResult struct {
	ThreadID       string `json:"threadId"`
	ParentThreadID string `json:"parentThreadId"`
	Title          string `json:"title"`
	Harness        string `json:"harness"`
	AccountID      string `json:"accountId,omitempty"`
	Model          string `json:"model,omitempty"`
	Effort         string `json:"effort,omitempty"`
	Cwd            string `json:"cwd"`
	Mode           string `json:"mode"` // "cross-acp" | "internal"
	State          string `json:"state"`
}

// AppStateResult is the read-only snapshot returned by get_app_state.
type AppStateResult struct {
	StateDir          string `json:"stateDir,omitempty"`
	GuidePath         string `json:"guidePath,omitempty"`
	ActiveWorkspaceID string `json:"activeWorkspaceId,omitempty"`
	UIPrefs           any    `json:"uiPrefs,omitempty"`
	Workspaces        any    `json:"workspaces,omitempty"`
	Windows           any    `json:"windows,omitempty"`
	MCPServers        any    `json:"mcpServers,omitempty"`
	Harnesses         any    `json:"harnesses,omitempty"`
	Models            any    `json:"models,omitempty"`
}

// ConfigureSettingsArgs patches ApexCode UI preferences; omitted fields stay unchanged.
type ConfigureSettingsArgs struct {
	Theme                 *string                       `json:"theme,omitempty"`
	FontSize              *int                          `json:"fontSize,omitempty"`
	UIScale               *float64                      `json:"uiScale,omitempty"`
	ShowSystemLogs        *bool                         `json:"showSystemLogs,omitempty"`
	DefaultHarness        *string                       `json:"defaultHarness,omitempty"`
	LeftSidebarCollapsed  *bool                         `json:"leftSidebarCollapsed,omitempty"`
	RightSidebarCollapsed *bool                         `json:"rightSidebarCollapsed,omitempty"`
	SidebarPlacement      *ConfigureSidebarPlacement    `json:"sidebarPlacement,omitempty"`
	ACPPrefs              map[string]ConfigureACPUIPref `json:"acpPrefs,omitempty"`
}

// ConfigureSidebarPlacement moves sidebar sections between "left" and "right".
type ConfigureSidebarPlacement struct {
	Workspaces *string `json:"workspaces,omitempty"`
	Threads    *string `json:"threads,omitempty"`
	Apex       *string `json:"apex,omitempty"`
	Windows    *string `json:"windows,omitempty"`
}

// ConfigureACPUIPref patches per-harness ACP preferences.
type ConfigureACPUIPref struct {
	DefaultModel    *string `json:"defaultModel,omitempty"`
	DefaultEffort   *string `json:"defaultEffort,omitempty"`
	ShowThoughts    *bool   `json:"showThoughts,omitempty"`
	AutoExpandTools *bool   `json:"autoExpandTools,omitempty"`
	MidRunDelivery  *string `json:"midRunDelivery,omitempty"` // "queue" | "steer"
}

// SteerNudgeDrainer is an optional interface implemented by Backend to drain all pending
// mid-run steer messages for a thread when an MCP tool call completes, injecting them all
// at once as a <user_steer_nudge> content block without cancelling the active turn.
type SteerNudgeDrainer interface {
	DrainSteerNudge(threadID string) []string
}

// ConfigureSettingsResult returns the updated normalized UI preferences.
type ConfigureSettingsResult struct {
	UIPrefs any `json:"uiPrefs"`
}

// ManageAppWindowArgs controls ApexCode windows and workspace focus (no self-prompting).
type ManageAppWindowArgs struct {
	Action      string `json:"action"` // spawn_secondary | focus_window | close_window | detach_thread | redock_thread | set_active_workspace
	WindowID    string `json:"windowId,omitempty"`
	ThreadID    string `json:"threadId,omitempty"`
	WorkspaceID string `json:"workspaceId,omitempty"`
	Title       string `json:"title,omitempty"`
}

// ManageAppWindowResult reports the outcome of manage_app_window.
type ManageAppWindowResult struct {
	Action            string `json:"action"`
	OK                bool   `json:"ok"`
	Window            any    `json:"window,omitempty"`
	ActiveWorkspaceID string `json:"activeWorkspaceId,omitempty"`
}

// ManageMCPServersArgs lists, creates/updates, toggles, or deletes global MCP servers.
type ManageMCPServersArgs struct {
	Action    string            `json:"action"` // list | save | toggle | delete
	ID        string            `json:"id,omitempty"`
	Name      string            `json:"name,omitempty"`
	Transport string            `json:"transport,omitempty"` // stdio | http | sse
	Enabled   *bool             `json:"enabled,omitempty"`
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
}

// ManageMCPServersResult returns the current (secret-redacted) list of global MCP servers.
type ManageMCPServersResult struct {
	Action  string `json:"action"`
	Servers any    `json:"servers"`
}

// ReadApexCodeGuideArgs selects an optional topic from ApexCode's internal passive guide.
type ReadApexCodeGuideArgs struct {
	Topic string `json:"topic,omitempty"` // all | overview | architecture | settings | windows | mcp | comms | shortcuts
}

// ReadApexCodeGuideResult returns the requested guide section and available topics.
type ReadApexCodeGuideResult struct {
	Topic     string   `json:"topic"`
	Topics    []string `json:"topics"`
	GuidePath string   `json:"guidePath,omitempty"`
	Content   string   `json:"content"`
}

// OpenFileArgs requests opening a local file or directory in an ApexCode File Browser tab.
type OpenFileArgs struct {
	Path  string `json:"path"`
	Mode  string `json:"mode,omitempty"`  // "tab" (default) | "split"
	Title string `json:"title,omitempty"` // optional custom tab title
}

// OpenFileResult reports the resolved file/directory opened in the UI.
type OpenFileResult struct {
	OK       bool   `json:"ok"`
	Path     string `json:"path"`
	RootPath string `json:"rootPath"`
	IsDir    bool   `json:"isDir"`
	Mode     string `json:"mode"`
}

// Backend executes authenticated MCP tool calls for callerThreadID.
type Backend interface {
	ListSessions(ctx context.Context, callerThreadID string, args ListSessionsArgs) (ListSessionsResult, error)
	SendMessage(ctx context.Context, callerThreadID string, args SendMessageArgs) (SendMessageResult, error)
	LaunchThread(ctx context.Context, callerThreadID string, args LaunchThreadArgs) (LaunchThreadResult, error)
	SpawnSubagent(ctx context.Context, callerThreadID string, args SpawnSubagentArgs) (SpawnSubagentResult, error)
	SpawnInternalSubagent(ctx context.Context, callerThreadID string, args SpawnSubagentArgs) (SpawnSubagentResult, error)
	DelegateWorker(ctx context.Context, callerThreadID string, args DelegateWorkerArgs) (DelegateWorkerResult, error)
	WorkerStatus(ctx context.Context, callerThreadID string, args WorkerStatusArgs) (WorkerStatusResult, error)
	GetAppState(ctx context.Context, callerThreadID string) (AppStateResult, error)
	ConfigureSettings(ctx context.Context, callerThreadID string, args ConfigureSettingsArgs) (ConfigureSettingsResult, error)
	ManageAppWindow(ctx context.Context, callerThreadID string, args ManageAppWindowArgs) (ManageAppWindowResult, error)
	ManageMCPServers(ctx context.Context, callerThreadID string, args ManageMCPServersArgs) (ManageMCPServersResult, error)
	ReadApexCodeGuide(ctx context.Context, callerThreadID string, args ReadApexCodeGuideArgs) (ReadApexCodeGuideResult, error)
	OpenFile(ctx context.Context, callerThreadID string, args OpenFileArgs) (OpenFileResult, error)
}

// Broker is an in-process Streamable HTTP MCP server bound to 127.0.0.1:<ephemeral>.
type Broker struct {
	backend    Backend
	ln         net.Listener
	srv        *http.Server
	baseCtx    context.Context
	baseCancel context.CancelFunc

	mu           sync.RWMutex
	closed       bool
	threadTokens map[string]string // threadId -> hex bearer token

	closeOnce sync.Once
	closeErr  error
}

// Start binds an ephemeral listener on 127.0.0.1:0 and begins serving /mcp.
func Start(backend Backend) (*Broker, error) {
	if backend == nil {
		return nil, errors.New("mcpbroker: nil backend")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("mcpbroker: listen 127.0.0.1:0: %w", err)
	}
	baseCtx, baseCancel := context.WithCancel(context.Background())
	b := &Broker{
		backend:      backend,
		ln:           ln,
		baseCtx:      baseCtx,
		baseCancel:   baseCancel,
		threadTokens: make(map[string]string),
	}
	b.srv = &http.Server{
		Handler:           http.HandlerFunc(b.serveHTTP),
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = b.srv.Serve(ln)
	}()
	return b, nil
}

// Addr returns the listener's "127.0.0.1:<port>" address.
func (b *Broker) Addr() string { return b.ln.Addr().String() }

// URL returns the full Streamable HTTP MCP endpoint URL ("http://127.0.0.1:<port>/mcp").
func (b *Broker) URL() string { return "http://" + b.Addr() + "/mcp" }

// IssueToken generates and registers a fresh 256-bit bearer token for threadID, replacing any previous token for that
// thread.
func (b *Broker) IssueToken(threadID string) (string, error) {
	if strings.TrimSpace(threadID) == "" {
		return "", errors.New("mcpbroker: empty threadId")
	}
	var raw [tokenBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("mcpbroker: generate token: %w", err)
	}
	tok := hex.EncodeToString(raw[:])

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return "", ErrBrokerClosed
	}
	b.threadTokens[threadID] = tok
	return tok, nil
}

// RevokeThread invalidates any bearer token currently issued to threadID.
func (b *Broker) RevokeThread(threadID string) {
	b.mu.Lock()
	delete(b.threadTokens, threadID)
	b.mu.Unlock()
}

// RevokeAll invalidates every issued bearer token.
func (b *Broker) RevokeAll() {
	b.mu.Lock()
	clear(b.threadTokens)
	b.mu.Unlock()
}

// Close revokes all tokens, cancels in-flight request contexts, closes the localhost listener, and shuts down the HTTP
// server. It is idempotent and safe for concurrent calls.
func (b *Broker) Close() error {
	b.closeOnce.Do(func() {
		b.mu.Lock()
		b.closed = true
		clear(b.threadTokens)
		b.mu.Unlock()

		b.baseCancel()
		_ = b.ln.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err := b.srv.Shutdown(ctx)
		if err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, context.Canceled) {
			b.closeErr = err
		}
	})
	return b.closeErr
}

func (b *Broker) authenticate(authHeader string) (string, bool) {
	scheme, token, ok := strings.Cut(strings.TrimSpace(authHeader), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	if len(token) != tokenBytes*2 {
		return "", false
	}
	tokenBuf := []byte(token)

	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return "", false
	}
	var matchedID string
	matched := 0
	for id, candidate := range b.threadTokens {
		if len(candidate) == len(tokenBuf) && subtle.ConstantTimeCompare(tokenBuf, []byte(candidate)) == 1 {
			matchedID = id
			matched = 1
		}
	}
	return matchedID, matched == 1
}

func validHost(raw string) bool {
	if raw == "" {
		return false
	}
	host := raw
	if strings.Contains(raw, ":") {
		h, port, err := net.SplitHostPort(raw)
		if err != nil || port == "" {
			return false
		}
		host = h
	}
	return host == "127.0.0.1" || strings.EqualFold(host, "localhost")
}

func validOrigin(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	h := u.Hostname()
	return h == "127.0.0.1" || strings.EqualFold(h, "localhost") || h == "::1"
}

func (b *Broker) serveHTTP(w http.ResponseWriter, r *http.Request) {
	// 1. Authenticate per-thread bearer token first: missing, invalid, or revoked tokens always get 401.
	callerID, ok := b.authenticate(r.Header.Get("Authorization"))
	if !ok {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	// 2. DNS-rebinding & CSRF guards: localhost Host and (when present) localhost Origin only.
	if !validHost(r.Host) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden host"})
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && !validOrigin(origin) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden origin"})
		return
	}

	if r.URL.Path != "/mcp" {
		http.NotFound(w, r)
		return
	}

	switch r.Method {
	case http.MethodGet:
		// MCP Streamable HTTP allows returning 405 when server-initiated SSE streams are not offered.
		w.Header().Set("Allow", "POST, DELETE")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "SSE stream not offered; use POST"})
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	case http.MethodPost:
		b.handlePost(w, r, callerID)
	default:
		w.Header().Set("Allow", "POST, DELETE")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func (b *Broker) handlePost(w http.ResponseWriter, r *http.Request, callerID string) {
	if ct := strings.TrimSpace(r.Header.Get("Content-Type")); ct != "" {
		mediaType, _, err := mime.ParseMediaType(ct)
		if err != nil || mediaType != "application/json" {
			writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "Content-Type must be application/json"})
			return
		}
	}

	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body exceeds 1 MiB"})
			return
		}
		writeJSON(w, http.StatusBadRequest, rpcErrResp(json.RawMessage("null"), codeParseError, "failed to read request body"))
		return
	}

	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		writeJSON(w, http.StatusBadRequest, rpcErrResp(json.RawMessage("null"), codeParseError, "empty request body"))
		return
	}

	if trimmed[0] == '[' {
		var batch []json.RawMessage
		if err := json.Unmarshal(trimmed, &batch); err != nil {
			writeJSON(w, http.StatusOK, rpcErrResp(json.RawMessage("null"), codeParseError, "invalid JSON: "+err.Error()))
			return
		}
		if len(batch) == 0 {
			writeJSON(w, http.StatusOK, rpcErrResp(json.RawMessage("null"), codeInvalidRequest, "empty batch"))
			return
		}
		var responses []rpcResponse
		for _, item := range batch {
			if resp, hasResp := b.processOne(r.Context(), callerID, item); hasResp {
				responses = append(responses, resp)
			}
		}
		if len(responses) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeJSON(w, http.StatusOK, responses)
		return
	}

	resp, hasResp := b.processOne(r.Context(), callerID, trimmed)
	if !hasResp {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (b *Broker) processOne(ctx context.Context, callerID string, raw json.RawMessage) (rpcResponse, bool) {
	var env rpcEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return rpcErrResp(json.RawMessage("null"), codeParseError, "invalid JSON: "+err.Error()), true
	}
	if env.JSONRPC != "2.0" {
		id := normalizeID(env.ID)
		return rpcErrResp(id, codeInvalidRequest, "jsonrpc must be \"2.0\""), true
	}

	hasID := len(env.ID) > 0 && string(bytes.TrimSpace(env.ID)) != "null"

	// Client response message (no method, carries result or error).
	if env.Method == "" {
		if len(env.Result) > 0 || len(env.Error) > 0 {
			return rpcResponse{}, false
		}
		return rpcErrResp(normalizeID(env.ID), codeInvalidRequest, "missing method"), true
	}

	// JSON-RPC notification (no id): MCP Streamable HTTP acknowledges with 202 Accepted and empty body.
	if !hasID {
		return rpcResponse{}, false
	}

	res, rpcErr := b.dispatch(ctx, callerID, env.Method, env.Params)
	if rpcErr != nil {
		return rpcResponse{JSONRPC: "2.0", ID: env.ID, Error: rpcErr}, true
	}
	return rpcResponse{JSONRPC: "2.0", ID: env.ID, Result: res}, true
}

func normalizeID(id json.RawMessage) json.RawMessage {
	if len(id) == 0 {
		return json.RawMessage("null")
	}
	return id
}

func rpcErrResp(id json.RawMessage, code int, msg string) rpcResponse {
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: msg},
	}
}

func (b *Broker) dispatch(ctx context.Context, callerID, method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case "initialize":
		var req struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(params) > 0 && string(bytes.TrimSpace(params)) != "null" {
			if err := json.Unmarshal(params, &req); err != nil {
				return nil, &rpcError{Code: codeInvalidParams, Message: "initialize params: " + err.Error()}
			}
		}
		version := DefaultProtocolVersion
		if slices.Contains(supportedProtocolVersions, req.ProtocolVersion) {
			version = req.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": version,
			"capabilities": map[string]any{
				"tools": map[string]any{},
			},
			"serverInfo": map[string]any{
				"name":    ServerName,
				"version": ServerVersion,
			},
			"instructions": ServerInstructions,
		}, nil

	case "ping":
		return map[string]any{}, nil

	case "tools/list":
		return map[string]any{
			"tools": toolDefinitions(),
		}, nil

	case "tools/call":
		var call struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := decodeStrict(params, &call); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "tools/call params: " + err.Error()}
		}
		if call.Name == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "tools/call requires name"}
		}
		out, rpcErr := b.callTool(ctx, callerID, call.Name, call.Arguments)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if res, ok := out.(callToolResult); ok {
			if drainer, ok := b.backend.(SteerNudgeDrainer); ok {
				if nudges := drainer.DrainSteerNudge(callerID); len(nudges) > 0 {
					res.Content = append(res.Content, textContent{
						Type: "text",
						Text: formatUserSteerNudge(nudges),
					})
					return res, nil
				}
			}
		}
		return out, nil

	default:
		return nil, &rpcError{Code: codeMethodNotFound, Message: "method not found: " + method}
	}
}

func (b *Broker) callTool(ctx context.Context, callerID, name string, rawArgs json.RawMessage) (any, *rpcError) {
	switch name {
	case ToolListSessions:
		var args ListSessionsArgs
		if err := decodeOptionalStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "list_sessions arguments: " + err.Error()}
		}
		res, err := b.backend.ListSessions(ctx, callerID, args)
		return toolOutcome(res, err), nil

	case ToolSendMessage:
		var args SendMessageArgs
		if err := decodeOptionalStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "send_message arguments: " + err.Error()}
		}
		res, err := b.backend.SendMessage(ctx, callerID, args)
		return toolOutcome(res, err), nil

	case ToolLaunchThread:
		var args LaunchThreadArgs
		if err := decodeOptionalStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "launch_thread arguments: " + err.Error()}
		}
		res, err := b.backend.LaunchThread(ctx, callerID, args)
		return toolOutcome(res, err), nil

	case ToolSpawnSubagent:
		var args SpawnSubagentArgs
		if err := decodeOptionalStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "spawn_subagent arguments: " + err.Error()}
		}
		res, err := b.backend.SpawnSubagent(ctx, callerID, args)
		return toolOutcome(res, err), nil

	case ToolSpawnInternalSubagent:
		var args SpawnSubagentArgs
		if err := decodeOptionalStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "spawn_internal_subagent arguments: " + err.Error()}
		}
		res, err := b.backend.SpawnInternalSubagent(ctx, callerID, args)
		return toolOutcome(res, err), nil

	case ToolDelegateWorker:
		var args DelegateWorkerArgs
		if err := decodeOptionalStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "delegate_worker arguments: " + err.Error()}
		}
		res, err := b.backend.DelegateWorker(ctx, callerID, args)
		return toolOutcome(res, err), nil

	case ToolWorkerStatus:
		var args WorkerStatusArgs
		if err := decodeOptionalStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "worker_status arguments: " + err.Error()}
		}
		res, err := b.backend.WorkerStatus(ctx, callerID, args)
		return toolOutcome(res, err), nil

	case ToolGetAppState:
		if err := decodeOptionalStrict(rawArgs, &struct{}{}); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "get_app_state arguments: " + err.Error()}
		}
		res, err := b.backend.GetAppState(ctx, callerID)
		return toolOutcome(res, err), nil

	case ToolConfigureSettings:
		var args ConfigureSettingsArgs
		if err := decodeOptionalStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "configure_settings arguments: " + err.Error()}
		}
		res, err := b.backend.ConfigureSettings(ctx, callerID, args)
		return toolOutcome(res, err), nil

	case ToolManageAppWindow:
		var args ManageAppWindowArgs
		if err := decodeOptionalStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "manage_app_window arguments: " + err.Error()}
		}
		res, err := b.backend.ManageAppWindow(ctx, callerID, args)
		return toolOutcome(res, err), nil

	case ToolManageMCPServers:
		var args ManageMCPServersArgs
		if err := decodeOptionalStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "manage_mcp_servers arguments: " + err.Error()}
		}
		res, err := b.backend.ManageMCPServers(ctx, callerID, args)
		return toolOutcome(res, err), nil

	case ToolReadApexCodeGuide:
		var args ReadApexCodeGuideArgs
		if err := decodeOptionalStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "read_apexcode_guide arguments: " + err.Error()}
		}
		res, err := b.backend.ReadApexCodeGuide(ctx, callerID, args)
		return toolOutcome(res, err), nil

	case ToolOpenFile:
		var args OpenFileArgs
		if err := decodeStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "open_file arguments: " + err.Error()}
		}
		res, err := b.backend.OpenFile(ctx, callerID, args)
		return toolOutcome(res, err), nil

	default:
		return nil, &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("unknown tool %q", name)}
	}
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type callToolResult struct {
	Content           []textContent `json:"content"`
	StructuredContent any           `json:"structuredContent,omitempty"`
	IsError           bool          `json:"isError,omitempty"`
}

func formatUserSteerNudge(messages []string) string {
	var b strings.Builder
	b.WriteString("<user_steer_nudge>\n")
	b.WriteString("The user sent steering input while your turn is in progress. Incorporate all items below immediately without dropping your current work:\n")
	for i, msg := range messages {
		if len(messages) > 1 {
			fmt.Fprintf(&b, "\n[%d] %s\n", i+1, strings.TrimSpace(msg))
		} else {
			fmt.Fprintf(&b, "\n%s\n", strings.TrimSpace(msg))
		}
	}
	b.WriteString("</user_steer_nudge>")
	return b.String()
}

func toolOutcome(res any, err error) callToolResult {
	if err != nil {
		return callToolResult{
			Content: []textContent{{Type: "text", Text: err.Error()}},
			IsError: true,
		}
	}
	b, mErr := json.Marshal(res)
	if mErr != nil {
		return callToolResult{
			Content: []textContent{{Type: "text", Text: mErr.Error()}},
			IsError: true,
		}
	}
	return callToolResult{
		Content:           []textContent{{Type: "text", Text: string(b)}},
		StructuredContent: res,
	}
}

func decodeOptionalStrict(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	return decodeStrict(trimmed, dst)
}

func decodeStrict(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return errors.New("empty JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

type toolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func toolDefinitions() []toolDefinition {
	return []toolDefinition{
		{
			Name:        ToolListSessions,
			Description: "List active ACP threads across ApexCode workspaces, including callerThreadId, role, parentThreadId, and workerId.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspaceId": map[string]any{
						"type":        "string",
						"description": "Optional workspaceId filter.",
					},
					"includeStopped": map[string]any{
						"type":        "boolean",
						"description": "Include stopped sessions in the list (default false).",
					},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolSendMessage,
			Description: "Send a native A2A message to another thread by threadId or unique title. Wakes idle sessions immediately via session/prompt or queues in FIFO order if busy.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"to": map[string]any{
						"type":        "string",
						"description": "Target threadId (e.g. \"t2\") or unique thread title.",
					},
					"body": map[string]any{
						"type":        "string",
						"description": "Plain-text message body.",
					},
					"summary": map[string]any{
						"type":        "string",
						"description": "Optional one-line summary (max 120 chars).",
					},
				},
				"required":             []string{"to", "body"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolLaunchThread,
			Description: "Launch a new independent top-level ACP thread on any harness (agy, claude, codex) with optional model, effort, workspace, skills, and initial prompt. Communicates peer-to-peer via send_message and does not auto-report.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"title": map[string]any{
						"type":        "string",
						"description": "Optional display title for the new top-level thread.",
					},
					"prompt": map[string]any{
						"type":        "string",
						"description": "Optional initial prompt to deliver once the ACP session starts.",
					},
					"harness": map[string]any{
						"type":        "string",
						"description": "Optional ACP harness id (agy, claude, codex). Defaults to caller's harness.",
					},
					"accountId": map[string]any{
						"type":        "string",
						"description": "Optional account id or label (from get_app_state harnesses/models) to launch under. Defaults to the harness's active account.",
					},
					"model": map[string]any{
						"type":        "string",
						"description": "Optional model id for the new session (see per-account models in get_app_state).",
					},
					"effort": map[string]any{
						"type":        "string",
						"description": "Optional reasoning effort level (e.g. low, medium, high, xhigh, max).",
					},
					"ultracode": map[string]any{
						"type":        "boolean",
						"description": "Optional Claude Ultracode toggle (standing dynamic-workflow orchestration alongside any effort level).",
					},
					"workspaceId": map[string]any{
						"type":        "string",
						"description": "Optional target workspaceId. Defaults to caller's workspace.",
					},
					"cwd": map[string]any{
						"type":        "string",
						"description": "Optional working directory inside the target workspace.",
					},
					"skills": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Optional Apex Agent skill names to invoke at session start (e.g. [\"main\"]).",
					},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolSpawnSubagent,
			Description: "Spawn a cross-ACP child subagent thread nested under the caller on any ACP harness (agy, claude, codex), send the task brief, and automatically report completion back to the caller.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"brief": map[string]any{
						"type":        "string",
						"description": "Task assignment brief sent to the subagent via session/prompt.",
					},
					"title": map[string]any{
						"type":        "string",
						"description": "Optional display title for the subagent thread.",
					},
					"role": map[string]any{
						"type":        "string",
						"description": "Optional short role label (e.g. \"reviewer\", \"researcher\").",
					},
					"harness": map[string]any{
						"type":        "string",
						"description": "Target ACP harness id (agy, claude, codex). Defaults to caller's harness.",
					},
					"accountId": map[string]any{
						"type":        "string",
						"description": "Optional account id or label (from get_app_state harnesses/models) for the target harness.",
					},
					"model": map[string]any{
						"type":        "string",
						"description": "Optional model id for the subagent session (see per-account models in get_app_state).",
					},
					"effort": map[string]any{
						"type":        "string",
						"description": "Optional reasoning effort level.",
					},
					"ultracode": map[string]any{
						"type":        "boolean",
						"description": "Optional Claude Ultracode toggle alongside any effort level.",
					},
					"cwd": map[string]any{
						"type":        "string",
						"description": "Optional working directory inside the caller's workspace.",
					},
					"skills": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Optional skill names prepended to the brief.",
					},
				},
				"required":             []string{"brief"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolSpawnInternalSubagent,
			Description: "Spawn a same-harness internal child subagent nested under the caller (locked to the caller's current ACP harness), send the task brief, and automatically report completion back to the caller.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"brief": map[string]any{
						"type":        "string",
						"description": "Task assignment brief sent to the internal subagent via session/prompt.",
					},
					"title": map[string]any{
						"type":        "string",
						"description": "Optional display title for the subagent thread.",
					},
					"role": map[string]any{
						"type":        "string",
						"description": "Optional short role label (e.g. \"researcher\", \"verifier\").",
					},
					"accountId": map[string]any{
						"type":        "string",
						"description": "Optional account id or label on the same harness (from get_app_state harnesses/models).",
					},
					"model": map[string]any{
						"type":        "string",
						"description": "Optional model id on the same harness (see per-account models in get_app_state).",
					},
					"effort": map[string]any{
						"type":        "string",
						"description": "Optional reasoning effort level.",
					},
					"ultracode": map[string]any{
						"type":        "boolean",
						"description": "Optional Claude Ultracode toggle alongside any effort level.",
					},
					"cwd": map[string]any{
						"type":        "string",
						"description": "Optional working directory inside the caller's workspace.",
					},
					"skills": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Optional skill names prepended to the brief.",
					},
				},
				"required":             []string{"brief"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolDelegateWorker,
			Description: "Spawn an isolated apex worker git worktree and child ACP thread nested under the caller, send the task brief, and automatically report completion back to the caller.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"slug": map[string]any{
						"type":        "string",
						"description": "Kebab-case worker slug (e.g. \"oauth-middleware\").",
					},
					"brief": map[string]any{
						"type":        "string",
						"description": "Task assignment brief sent to the worker via session/prompt.",
					},
					"harness": map[string]any{
						"type":        "string",
						"description": "Optional ACP harness id (agy, claude, codex).",
					},
					"title": map[string]any{
						"type":        "string",
						"description": "Optional display title for the worker thread.",
					},
					"repoPath": map[string]any{
						"type":        "string",
						"description": "Optional absolute git repository path within the caller's workspace.",
					},
					"base": map[string]any{
						"type":        "string",
						"description": "Optional base branch name (defaults to the repo's current branch).",
					},
					"item": map[string]any{
						"type":        "string",
						"description": "Optional ledger item id or agent/id.",
					},
					"skills": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Optional skill names recorded in the worker manifest.",
					},
				},
				"required":             []string{"slug", "brief"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolWorkerStatus,
			Description: "Inspect the live ACP run state, git worktree ahead/dirty counts, and latest output of the caller's delegated workers.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workerId": map[string]any{
						"type":        "string",
						"description": "Optional workerId (e.g. \"001\") or child threadId filter.",
					},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolGetAppState,
			Description: "Read ApexCode's live configuration and state: UI preferences (theme, fontSize, uiScale, sidebars, acpPrefs), workspaces, open windows, global MCP servers (secrets redacted), and installed harnesses.",
			InputSchema: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolConfigureSettings,
			Description: "Update ApexCode UI preferences (theme, fontSize, uiScale, showSystemLogs, defaultHarness, leftSidebarCollapsed, rightSidebarCollapsed, sidebarPlacement, acpPrefs). Only provided fields are modified; changes persist and broadcast immediately.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"theme": map[string]any{
						"type": "string",
						"enum": []string{
							"dark-tui",
							"midnight-black",
							"high-contrast",
							"tokyo-night",
							"gruvbox-dark",
							"nord",
							"catppuccin-mocha",
							"light-tui",
							"solarized-light",
						},
						"description": "UI theme.",
					},
					"fontSize": map[string]any{
						"type":        "integer",
						"description": "Monospace font size in px (11-18).",
					},
					"uiScale": map[string]any{
						"type":        "number",
						"description": "Native WebView zoom scale (0.75-2.5, e.g. 1.0 = 100%).",
					},
					"showSystemLogs": map[string]any{
						"type":        "boolean",
						"description": "Show internal system log notices in chat scrollback.",
					},
					"defaultHarness": map[string]any{
						"type":        "string",
						"description": "Default ACP harness id (agy, claude, codex).",
					},
					"leftSidebarCollapsed": map[string]any{
						"type":        "boolean",
						"description": "false pins the left sidebar open; true auto-collapses it.",
					},
					"rightSidebarCollapsed": map[string]any{
						"type":        "boolean",
						"description": "false pins the right sidebar open; true auto-collapses it.",
					},
					"sidebarPlacement": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"workspaces": map[string]any{"type": "string", "enum": []string{"left", "right"}},
							"threads":    map[string]any{"type": "string", "enum": []string{"left", "right"}},
							"apex":       map[string]any{"type": "string", "enum": []string{"left", "right"}},
							"windows":    map[string]any{"type": "string", "enum": []string{"left", "right"}},
						},
						"additionalProperties": false,
					},
					"acpPrefs": map[string]any{
						"type":        "object",
						"description": "Per-harness defaults merged by harness id (defaultModel, defaultEffort, showThoughts, autoExpandTools).",
					},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolManageAppWindow,
			Description: "Control ApexCode windows and workspace focus (spawn_secondary, focus_window, close_window, detach_thread, redock_thread, set_active_workspace). Cannot self-prompt or close the main window.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action": map[string]any{
						"type":        "string",
						"enum":        []string{"spawn_secondary", "focus_window", "close_window", "detach_thread", "redock_thread", "set_active_workspace"},
						"description": "Window or workspace action to perform.",
					},
					"windowId": map[string]any{
						"type":        "string",
						"description": "Target window id (for focus_window, close_window).",
					},
					"threadId": map[string]any{
						"type":        "string",
						"description": "Target thread id (for detach_thread, redock_thread).",
					},
					"workspaceId": map[string]any{
						"type":        "string",
						"description": "Target workspace id (for set_active_workspace).",
					},
					"title": map[string]any{
						"type":        "string",
						"description": "Optional window title (for spawn_secondary).",
					},
				},
				"required":             []string{"action"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolManageMCPServers,
			Description: "List, save (create/update), toggle, or delete ApexCode global MCP servers injected into all ACP sessions (stdio, http, or sse). Env and header secret values are redacted in responses.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action": map[string]any{
						"type":        "string",
						"enum":        []string{"list", "save", "toggle", "delete"},
						"description": "Operation to perform.",
					},
					"id": map[string]any{
						"type":        "string",
						"description": "Server id (required for toggle/delete; optional for save to update an existing server).",
					},
					"name": map[string]any{
						"type":        "string",
						"description": "Unique server name (required for save; \"apexcode\" is reserved).",
					},
					"transport": map[string]any{
						"type":        "string",
						"enum":        []string{"stdio", "http", "sse"},
						"description": "MCP transport type (for save).",
					},
					"enabled": map[string]any{
						"type":        "boolean",
						"description": "Enable or disable the server (defaults to true on save; required for toggle).",
					},
					"command": map[string]any{
						"type":        "string",
						"description": "Executable command (for stdio save).",
					},
					"args": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Command arguments (for stdio save).",
					},
					"env": map[string]any{
						"type":        "object",
						"description": "Environment variable map (for stdio save).",
					},
					"url": map[string]any{
						"type":        "string",
						"description": "http:// or https:// endpoint URL (for http/sse save).",
					},
					"headers": map[string]any{
						"type":        "object",
						"description": "HTTP headers map (for http/sse save).",
					},
				},
				"required":             []string{"action"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolReadApexCodeGuide,
			Description: "Passive internal guide tool: read documentation explaining ApexCode's architecture, state files, settings, windows, global MCP servers, cross-ACP communication, and keyboard shortcuts.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"topic": map[string]any{
						"type":        "string",
						"enum":        []string{"all", "overview", "architecture", "settings", "windows", "mcp", "comms", "shortcuts"},
						"description": "Optional topic section to read (default \"all\").",
					},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolOpenFile,
			Description: "Open a local file (text/code, image, PDF) or directory in an ApexCode File Browser tab so the user can view it directly.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path": map[string]any{
						"type":        "string",
						"description": "File or directory path (absolute, ~, or relative to your thread's working directory).",
					},
					"mode": map[string]any{
						"type":        "string",
						"enum":        []string{"tab", "split"},
						"description": "Where to open the tab: \"tab\" (default, in the active pane) or \"split\" (side-by-side split pane).",
					},
					"title": map[string]any{
						"type":        "string",
						"description": "Optional custom label for the opened tab.",
					},
				},
				"required":             []string{"path"},
				"additionalProperties": false,
			},
		},
	}
}
