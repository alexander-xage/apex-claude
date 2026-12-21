// Package browsermcp serves ApexCode's standalone Agentic Browser Model Context Protocol (MCP) server
// ("apexcode-browser") over localhost Streamable HTTP (127.0.0.1 only).
//
// It supports two isolated authentication modes sharing the same JSON-RPC 2.0 tool handler:
//   - Internal mode (ephemeral 127.0.0.1:0): per-thread 256-bit bearer tokens issued to ApexCode ACP sessions.
//   - External mode (configurable 127.0.0.1:<port>, default 18791): single persistent rotatable 256-bit bearer token
//     for external MCP clients (e.g. agy CLI, Claude Desktop).
//
// The package uses only the Go standard library plus apex/app/internal/browser and never imports Wails.
package browsermcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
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
	"strconv"
	"strings"
	"sync"
	"time"

	"apex/app/internal/browser"
)

const (
	// ServerName and ServerVersion identify apexcode-browser in MCP initialize responses.
	ServerName    = "apexcode-browser"
	ServerVersion = "0.1.0-dev"

	// DefaultProtocolVersion is returned when the client negotiates an unknown MCP version.
	DefaultProtocolVersion = "2025-06-18"

	// DefaultExternalPort is the default localhost port for the togglable external MCP listener.
	DefaultExternalPort = 18791

	// CallerExternalMCP is the audit caller tag assigned to authenticated external MCP clients.
	CallerExternalMCP = "external-mcp"

	minExternalPort = 1024
	maxExternalPort = 65535
	maxRequestBytes = 1 << 20 // 1 MiB
	tokenBytes      = 32      // 256-bit random bearer token

	defaultScrollAmountPx = 600
	defaultMaxNodes       = 400
	defaultConsoleLimit   = 100
	defaultNetworkLimit   = 100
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

// Tool names exposed by apexcode-browser.
const (
	ToolBrowserOpen         = "browser_open"
	ToolBrowserNavigate     = "browser_navigate"
	ToolBrowserSnapshot     = "browser_snapshot"
	ToolBrowserClick        = "browser_click"
	ToolBrowserType         = "browser_type"
	ToolBrowserScroll       = "browser_scroll"
	ToolBrowserScreenshot   = "browser_screenshot"
	ToolBrowserConsole      = "browser_console"
	ToolBrowserNetwork      = "browser_network"
	ToolBrowserEval         = "browser_eval"
	ToolBrowserFillLogin    = "browser_fill_login"
	ToolBrowserFillAuthCode = "browser_fill_auth_code"
)

// ServerInstructions guides agents on managed Chromium (CDP) / optional Gecko browsing, @eN ref/epoch workflow,
// blind vault autofill, and the strict anti-CAPTCHA human-handoff boundary.
const ServerInstructions = `ApexCode Browser provides a managed Chromium (CDP) agentic browser (with optional Gecko WebDriver BiDi fallback) featuring built-in apexcode-vault integration and strict secret isolation.

Workflow:
1. Open or navigate a tab with browser_open / browser_navigate.
2. Call browser_snapshot to obtain semantic @eN element refs and the current snapshotEpoch.
3. Pass both the @eN ref and matching snapshotEpoch to browser_click, browser_type, browser_fill_login, and browser_fill_auth_code.
   - If a tool fails with ERR_STALE_SNAPSHOT, the page navigated or changed; call browser_snapshot again and retry with the new refs and snapshotEpoch.
4. Use browser_scroll, browser_screenshot (always masks password and vault-tainted fields for agents), browser_console, browser_network, and browser_eval (isolatedWorld defaults to true) to inspect page state. All text outputs are scrubbed of vault-tainted secrets.

Blind Vault Autofill (NEVER ask the user to paste passwords or TOTP seeds):
- Use browser_fill_login with usernameRef, passwordRef, and snapshotEpoch to inject a matching website password credential directly from apexcode-vault.
- Use browser_fill_auth_code with codeRef and snapshotEpoch to inject a fresh rotating RFC 6238 TOTP code directly from apexcode-vault.
- Neither tool accepts a url parameter; the origin is verified strictly from the engine's committed top-frame state. Neither tool ever returns password, seed, or code values.

Strict Anti-CAPTCHA / Human-Handoff Rule:
- NEVER attempt to solve, click through, wait out, or bypass CAPTCHAs, Cloudflare Turnstile, reCAPTCHA, hCaptcha, proof-of-work gates, or WebAuthn/Passkey prompts.
- Whenever any tool returns status "human_required", STOP immediately and ask the user to complete verification or SSO in BrowserPane and click Resume Agent.`

// Sentinel errors returned by Server lifecycle and token operations.
var (
	ErrServerClosed     = errors.New("browsermcp: server closed")
	ErrInternalDisabled = errors.New("browsermcp: internal MCP listener is disabled")
)

// Backend defines the browser operations required by apexcode-browser (*browser.Manager satisfies this interface).
type Backend interface {
	Open(ctx context.Context, opts browser.OpenTabOptions) (browser.TabInfo, error)
	Navigate(ctx context.Context, opts browser.NavigateOptions) (browser.NavigateResult, error)
	Snapshot(ctx context.Context, opts browser.SnapshotOptions) (browser.SnapshotResult, error)
	Click(ctx context.Context, opts browser.ClickOptions) error
	Type(ctx context.Context, opts browser.TypeOptions) error
	Scroll(ctx context.Context, opts browser.ScrollOptions) (browser.ScrollResult, error)
	Screenshot(ctx context.Context, opts browser.ScreenshotOptions) (browser.ScreenshotResult, error)
	Console(ctx context.Context, opts browser.ConsoleOptions) ([]browser.ConsoleEntry, error)
	Network(ctx context.Context, opts browser.NetworkOptions) (browser.NetworkResult, error)
	Eval(ctx context.Context, tabID, expression string, isolatedWorld bool) (browser.EvalOutcome, error)
	FillLogin(ctx context.Context, caller string, opts browser.FillLoginOptions) (browser.FillLoginResult, error)
	FillAuthCode(ctx context.Context, caller string, opts browser.FillAuthCodeOptions) (browser.FillAuthCodeResult, error)
}

var _ Backend = (*browser.Manager)(nil)

// Options configures a Server created with Start.
type Options struct {
	// InternalEnabled starts the ephemeral 127.0.0.1:0 internal listener immediately when true.
	InternalEnabled bool
}

// BrowserOpenArgs are the arguments to browser_open.
type BrowserOpenArgs struct {
	URL      string `json:"url,omitempty"`
	Profile  string `json:"profile,omitempty"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	OpenPane *bool  `json:"openPane,omitempty"`
}

// BrowserNavigateArgs are the arguments to browser_navigate.
type BrowserNavigateArgs struct {
	TabID     string `json:"tabId"`
	Action    string `json:"action"`
	URL       string `json:"url,omitempty"`
	WaitUntil string `json:"waitUntil,omitempty"`
}

// BrowserSnapshotArgs are the arguments to browser_snapshot.
type BrowserSnapshotArgs struct {
	TabID    string `json:"tabId"`
	Mode     string `json:"mode,omitempty"`
	ScopeRef string `json:"scopeRef,omitempty"`
	MaxNodes int    `json:"maxNodes,omitempty"`
}

// BrowserClickArgs are the arguments to browser_click.
type BrowserClickArgs struct {
	TabID         string   `json:"tabId"`
	Ref           string   `json:"ref"`
	SnapshotEpoch *uint64  `json:"snapshotEpoch"`
	Button        string   `json:"button,omitempty"`
	ClickCount    int      `json:"clickCount,omitempty"`
	Modifiers     []string `json:"modifiers,omitempty"`
}

// BrowserTypeArgs are the arguments to browser_type.
type BrowserTypeArgs struct {
	TabID         string  `json:"tabId"`
	Ref           string  `json:"ref"`
	SnapshotEpoch *uint64 `json:"snapshotEpoch"`
	Text          string  `json:"text"`
	ClearFirst    *bool   `json:"clearFirst,omitempty"`
	Submit        bool    `json:"submit,omitempty"`
}

// BrowserScrollArgs are the arguments to browser_scroll.
type BrowserScrollArgs struct {
	TabID     string `json:"tabId"`
	Direction string `json:"direction,omitempty"`
	AmountPx  int    `json:"amountPx,omitempty"`
	Ref       string `json:"ref,omitempty"`
}

// BrowserScreenshotArgs are the arguments to browser_screenshot.
// MaskSecrets is accepted for schema compatibility but ALWAYS enforced as ForAgent: true.
type BrowserScreenshotArgs struct {
	TabID       string `json:"tabId"`
	Ref         string `json:"ref,omitempty"`
	FullPage    bool   `json:"fullPage,omitempty"`
	MaskSecrets *bool  `json:"maskSecrets,omitempty"`
}

// BrowserConsoleArgs are the arguments to browser_console.
type BrowserConsoleArgs struct {
	TabID    string `json:"tabId"`
	Level    string `json:"level,omitempty"`
	SinceSeq uint64 `json:"sinceSeq,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Clear    bool   `json:"clear,omitempty"`
}

// BrowserNetworkArgs are the arguments to browser_network.
type BrowserNetworkArgs struct {
	TabID     string            `json:"tabId"`
	Action    string            `json:"action"`
	RequestID string            `json:"requestId,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Patterns  []string          `json:"patterns,omitempty"`
	Limit     int               `json:"limit,omitempty"`
}

// BrowserEvalArgs are the arguments to browser_eval.
type BrowserEvalArgs struct {
	TabID         string `json:"tabId"`
	Expression    string `json:"expression"`
	IsolatedWorld *bool  `json:"isolatedWorld,omitempty"`
}

// BrowserFillLoginArgs are the arguments to browser_fill_login.
// Intentionally has NO url field: origin is always verified from the engine's committed state.
type BrowserFillLoginArgs struct {
	TabID         string  `json:"tabId"`
	UsernameRef   string  `json:"usernameRef"`
	PasswordRef   string  `json:"passwordRef"`
	SnapshotEpoch *uint64 `json:"snapshotEpoch"`
	Credential    string  `json:"credential,omitempty"`
	SubmitRef     string  `json:"submitRef,omitempty"`
}

// BrowserFillAuthCodeArgs are the arguments to browser_fill_auth_code.
// Intentionally has NO url field: origin is always verified from the engine's committed state.
type BrowserFillAuthCodeArgs struct {
	TabID               string  `json:"tabId"`
	CodeRef             string  `json:"codeRef"`
	SnapshotEpoch       *uint64 `json:"snapshotEpoch"`
	Credential          string  `json:"credential,omitempty"`
	MinRemainingSeconds int     `json:"minRemainingSeconds,omitempty"`
	SubmitRef           string  `json:"submitRef,omitempty"`
}

type listenerInstance struct {
	ln   net.Listener
	srv  *http.Server
	port int
}

func (l *listenerInstance) addr() string {
	return l.ln.Addr().String()
}

func (l *listenerInstance) url() string {
	return "http://" + l.addr() + "/mcp"
}

func (l *listenerInstance) shutdown() error {
	_ = l.ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := l.srv.Shutdown(ctx)
	if err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// Server hosts ApexCode's internal and external Streamable HTTP Browser MCP listeners.
type Server struct {
	backend    Backend
	baseCtx    context.Context
	baseCancel context.CancelFunc

	mu            sync.RWMutex
	closed        bool
	internal      *listenerInstance
	threadTokens  map[string]string // threadID -> 64-char hex bearer token
	external      *listenerInstance
	externalToken string // 64-char hex bearer token for external MCP clients

	closeOnce sync.Once
	closeErr  error
}

// GenerateToken returns a cryptographically random 256-bit hex-encoded bearer token.
func GenerateToken() (string, error) {
	var raw [tokenBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("browsermcp: generate token: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

// IsValidToken reports whether token is a well-formed 256-bit hex bearer token.
func IsValidToken(token string) bool {
	if len(token) != tokenBytes*2 {
		return false
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

// Start creates a new Browser MCP Server and optionally starts the internal ephemeral listener.
func Start(backend Backend, opts Options) (*Server, error) {
	if backend == nil {
		return nil, errors.New("browsermcp: nil backend")
	}
	baseCtx, baseCancel := context.WithCancel(context.Background())
	s := &Server{
		backend:      backend,
		baseCtx:      baseCtx,
		baseCancel:   baseCancel,
		threadTokens: make(map[string]string),
	}
	if opts.InternalEnabled {
		if err := s.SetInternalEnabled(true); err != nil {
			baseCancel()
			return nil, err
		}
	}
	return s, nil
}

func (s *Server) newListener(addr string, authFn func(authHeader string) (string, bool)) (*listenerInstance, int, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, 0, err
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		return nil, 0, errors.New("browsermcp: unexpected listener address type")
	}
	inst := &listenerInstance{
		ln:   ln,
		port: tcpAddr.Port,
	}
	inst.srv = &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.serveHTTP(w, r, authFn)
		}),
		BaseContext:       func(net.Listener) context.Context { return s.baseCtx },
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = inst.srv.Serve(ln)
	}()
	return inst, tcpAddr.Port, nil
}

// SetInternalEnabled starts or stops the internal ephemeral 127.0.0.1:0 listener.
// Disabling revokes all active per-thread bearer tokens immediately.
func (s *Server) SetInternalEnabled(enabled bool) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrServerClosed
	}
	if enabled {
		if s.internal != nil {
			s.mu.Unlock()
			return nil
		}
		inst, _, err := s.newListener("127.0.0.1:0", s.authenticateInternal)
		if err != nil {
			s.mu.Unlock()
			return fmt.Errorf("browsermcp: listen internal 127.0.0.1:0: %w", err)
		}
		s.internal = inst
		s.mu.Unlock()
		return nil
	}
	old := s.internal
	s.internal = nil
	clear(s.threadTokens)
	s.mu.Unlock()

	if old != nil {
		return old.shutdown()
	}
	return nil
}

// InternalEnabled reports whether the internal listener is currently running.
func (s *Server) InternalEnabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return !s.closed && s.internal != nil
}

// InternalURL returns "http://127.0.0.1:<port>/mcp" for the internal listener, or "" if stopped.
func (s *Server) InternalURL() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.internal == nil {
		return ""
	}
	return s.internal.url()
}

// IssueThreadToken generates and registers a fresh 256-bit bearer token for threadID,
// replacing any previous token for that thread.
func (s *Server) IssueThreadToken(threadID string) (endpointURL, token string, err error) {
	id := strings.TrimSpace(threadID)
	if id == "" {
		return "", "", errors.New("browsermcp: empty threadId")
	}
	if id == CallerExternalMCP {
		return "", "", fmt.Errorf("browsermcp: threadId %q is reserved", CallerExternalMCP)
	}
	tok, err := GenerateToken()
	if err != nil {
		return "", "", err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", "", ErrServerClosed
	}
	if s.internal == nil {
		return "", "", ErrInternalDisabled
	}
	s.threadTokens[id] = tok
	return s.internal.url(), tok, nil
}

// RevokeThreadToken invalidates any bearer token currently issued to threadID.
func (s *Server) RevokeThreadToken(threadID string) {
	s.mu.Lock()
	delete(s.threadTokens, strings.TrimSpace(threadID))
	s.mu.Unlock()
}

// RevokeAllThreadTokens invalidates every issued per-thread bearer token.
func (s *Server) RevokeAllThreadTokens() {
	s.mu.Lock()
	clear(s.threadTokens)
	s.mu.Unlock()
}

// StartExternal starts (or updates) the external loopback-only MCP listener at 127.0.0.1:<port>.
// If already running on the same port, the bearer token is swapped atomically without dropping the listener.
// If changing ports fails to bind, the previous listener remains running and an error is returned.
func (s *Server) StartExternal(port int, token string) (string, error) {
	if port < minExternalPort || port > maxExternalPort {
		return "", fmt.Errorf("browsermcp: external port %d out of range (%d-%d)", port, minExternalPort, maxExternalPort)
	}
	token = strings.TrimSpace(token)
	if !IsValidToken(token) {
		return "", errors.New("browsermcp: invalid external bearer token (expected 64 hex chars)")
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", ErrServerClosed
	}
	if s.external != nil && s.external.port == port {
		s.externalToken = token
		u := s.external.url()
		s.mu.Unlock()
		return u, nil
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	inst, _, err := s.newListener(addr, s.authenticateExternal)
	if err != nil {
		s.mu.Unlock()
		return "", fmt.Errorf("browsermcp: listen external %s: %w", addr, err)
	}
	old := s.external
	s.external = inst
	s.externalToken = token
	u := inst.url()
	s.mu.Unlock()

	if old != nil {
		_ = old.shutdown()
	}
	return u, nil
}

// StopExternal stops the external MCP listener and clears its in-memory bearer token.
func (s *Server) StopExternal() error {
	s.mu.Lock()
	old := s.external
	s.external = nil
	s.externalToken = ""
	s.mu.Unlock()

	if old != nil {
		return old.shutdown()
	}
	return nil
}

// SetExternalToken atomically rotates the bearer token on a running external listener.
func (s *Server) SetExternalToken(token string) error {
	token = strings.TrimSpace(token)
	if !IsValidToken(token) {
		return errors.New("browsermcp: invalid external bearer token (expected 64 hex chars)")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrServerClosed
	}
	if s.external == nil {
		return errors.New("browsermcp: external listener is not running")
	}
	s.externalToken = token
	return nil
}

// ExternalRunning reports whether the external listener is currently active.
func (s *Server) ExternalRunning() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return !s.closed && s.external != nil
}

// ExternalPort returns the bound port of the external listener, or 0 if stopped.
func (s *Server) ExternalPort() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.external == nil {
		return 0
	}
	return s.external.port
}

// ExternalURL returns "http://127.0.0.1:<port>/mcp" for the external listener, or "" if stopped.
func (s *Server) ExternalURL() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.external == nil {
		return ""
	}
	return s.external.url()
}

// Close revokes all tokens, cancels in-flight request contexts, and stops both listeners.
// It is idempotent and safe for concurrent calls.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		clear(s.threadTokens)
		s.externalToken = ""
		in := s.internal
		s.internal = nil
		ext := s.external
		s.external = nil
		s.mu.Unlock()

		s.baseCancel()
		var errs []error
		if in != nil {
			if err := in.shutdown(); err != nil {
				errs = append(errs, err)
			}
		}
		if ext != nil {
			if err := ext.shutdown(); err != nil {
				errs = append(errs, err)
			}
		}
		s.closeErr = errors.Join(errs...)
	})
	return s.closeErr
}

func extractBearerToken(authHeader string) (string, bool) {
	scheme, token, ok := strings.Cut(strings.TrimSpace(authHeader), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	if !IsValidToken(token) {
		return "", false
	}
	return token, true
}

func (s *Server) authenticateInternal(authHeader string) (string, bool) {
	token, ok := extractBearerToken(authHeader)
	if !ok {
		return "", false
	}
	tokenBuf := []byte(token)

	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.internal == nil {
		return "", false
	}
	var matchedID string
	matched := 0
	for id, candidate := range s.threadTokens {
		if len(candidate) == len(tokenBuf) && subtle.ConstantTimeCompare(tokenBuf, []byte(candidate)) == 1 {
			matchedID = id
			matched = 1
		}
	}
	return matchedID, matched == 1
}

func (s *Server) authenticateExternal(authHeader string) (string, bool) {
	token, ok := extractBearerToken(authHeader)
	if !ok {
		return "", false
	}
	tokenBuf := []byte(token)

	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.external == nil || s.externalToken == "" {
		return "", false
	}
	if len(s.externalToken) != len(tokenBuf) {
		return "", false
	}
	if subtle.ConstantTimeCompare(tokenBuf, []byte(s.externalToken)) != 1 {
		return "", false
	}
	return CallerExternalMCP, true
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

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request, authFn func(string) (string, bool)) {
	// 1. Authenticate bearer token first: missing, invalid, or revoked tokens always get 401.
	callerID, ok := authFn(r.Header.Get("Authorization"))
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
		w.Header().Set("Allow", "POST, DELETE")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "SSE stream not offered; use POST"})
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	case http.MethodPost:
		s.handlePost(w, r, callerID)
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

func (s *Server) handlePost(w http.ResponseWriter, r *http.Request, callerID string) {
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
			if resp, hasResp := s.processOne(r.Context(), callerID, item); hasResp {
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

	resp, hasResp := s.processOne(r.Context(), callerID, trimmed)
	if !hasResp {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) processOne(ctx context.Context, callerID string, raw json.RawMessage) (rpcResponse, bool) {
	var env rpcEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return rpcErrResp(json.RawMessage("null"), codeParseError, "invalid JSON: "+err.Error()), true
	}
	if env.JSONRPC != "2.0" {
		return rpcErrResp(normalizeID(env.ID), codeInvalidRequest, `jsonrpc must be "2.0"`), true
	}

	hasID := len(env.ID) > 0 && string(bytes.TrimSpace(env.ID)) != "null"

	if env.Method == "" {
		if len(env.Result) > 0 || len(env.Error) > 0 {
			return rpcResponse{}, false
		}
		return rpcErrResp(normalizeID(env.ID), codeInvalidRequest, "missing method"), true
	}

	if !hasID {
		return rpcResponse{}, false
	}

	res, errResp := s.dispatch(ctx, callerID, env.Method, env.Params)
	if errResp != nil {
		return rpcResponse{JSONRPC: "2.0", ID: env.ID, Error: errResp}, true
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

func (s *Server) dispatch(ctx context.Context, callerID, method string, params json.RawMessage) (any, *rpcError) {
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
		return s.callTool(ctx, callerID, call.Name, call.Arguments)

	default:
		return nil, &rpcError{Code: codeMethodNotFound, Message: "method not found: " + method}
	}
}

func (s *Server) callTool(ctx context.Context, callerID, name string, rawArgs json.RawMessage) (any, *rpcError) {
	switch name {
	case ToolBrowserOpen:
		var args BrowserOpenArgs
		if err := decodeOptionalStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_open arguments: " + err.Error()}
		}
		profile := strings.TrimSpace(args.Profile)
		if profile == "" {
			profile = "ephemeral"
		}
		if profile != "ephemeral" && profile != "workspace" {
			return nil, &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("invalid profile %q (expected ephemeral or workspace)", profile)}
		}
		if args.Width < 0 || args.Height < 0 {
			return nil, &rpcError{Code: codeInvalidParams, Message: "width and height must be >= 0"}
		}
		openPane := true
		if args.OpenPane != nil {
			openPane = *args.OpenPane
		}
		res, err := s.backend.Open(ctx, browser.OpenTabOptions{
			URL:      strings.TrimSpace(args.URL),
			Profile:  profile,
			Width:    args.Width,
			Height:   args.Height,
			OpenPane: &openPane,
		})
		return toolOutcome("", res, err), nil

	case ToolBrowserNavigate:
		var args BrowserNavigateArgs
		if err := decodeStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_navigate arguments: " + err.Error()}
		}
		tabID := strings.TrimSpace(args.TabID)
		if tabID == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_navigate requires tabId"}
		}
		action := strings.TrimSpace(args.Action)
		switch browser.NavAction(action) {
		case browser.NavGoto, browser.NavBack, browser.NavForward, browser.NavReload:
		default:
			return nil, &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("invalid action %q (expected goto, back, forward, or reload)", action)}
		}
		rawURL := strings.TrimSpace(args.URL)
		if browser.NavAction(action) == browser.NavGoto && rawURL == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_navigate action \"goto\" requires url"}
		}
		waitUntil := strings.TrimSpace(args.WaitUntil)
		switch browser.WaitUntil(waitUntil) {
		case "", browser.WaitCommit, browser.WaitDOMContentLoaded, browser.WaitNetworkIdle:
		default:
			return nil, &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("invalid waitUntil %q (expected commit, domcontentloaded, or networkidle)", waitUntil)}
		}
		res, err := s.backend.Navigate(ctx, browser.NavigateOptions{
			TabID:     tabID,
			Action:    browser.NavAction(action),
			URL:       rawURL,
			WaitUntil: browser.WaitUntil(waitUntil),
		})
		if err == nil && res.Status == "human_required" {
			return humanRequiredResult(tabID, res.HumanChallenge, res), nil
		}
		return toolOutcome(tabID, res, err), nil

	case ToolBrowserSnapshot:
		var args BrowserSnapshotArgs
		if err := decodeStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_snapshot arguments: " + err.Error()}
		}
		tabID := strings.TrimSpace(args.TabID)
		if tabID == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_snapshot requires tabId"}
		}
		mode := strings.TrimSpace(args.Mode)
		if mode == "" {
			mode = "interactive"
		}
		if mode != "interactive" && mode != "full" && mode != "text" {
			return nil, &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("invalid mode %q (expected interactive, full, or text)", mode)}
		}
		if args.MaxNodes < 0 {
			return nil, &rpcError{Code: codeInvalidParams, Message: "maxNodes must be >= 0"}
		}
		maxNodes := args.MaxNodes
		if maxNodes == 0 {
			maxNodes = defaultMaxNodes
		}
		res, err := s.backend.Snapshot(ctx, browser.SnapshotOptions{
			TabID:    tabID,
			Mode:     mode,
			ScopeRef: strings.TrimSpace(args.ScopeRef),
			MaxNodes: maxNodes,
		})
		if err == nil && res.HumanRequired {
			return humanRequiredResult(tabID, res.HumanReason, res), nil
		}
		return toolOutcome(tabID, res, err), nil

	case ToolBrowserClick:
		var args BrowserClickArgs
		if err := decodeStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_click arguments: " + err.Error()}
		}
		tabID := strings.TrimSpace(args.TabID)
		ref := strings.TrimSpace(args.Ref)
		if tabID == "" || ref == "" || args.SnapshotEpoch == nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_click requires tabId, ref, and snapshotEpoch"}
		}
		button := strings.TrimSpace(args.Button)
		if button == "" {
			button = "left"
		}
		if button != "left" && button != "right" && button != "middle" {
			return nil, &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("invalid button %q (expected left, right, or middle)", button)}
		}
		if args.ClickCount < 0 {
			return nil, &rpcError{Code: codeInvalidParams, Message: "clickCount must be >= 0"}
		}
		clickCount := args.ClickCount
		if clickCount == 0 {
			clickCount = 1
		}
		err := s.backend.Click(ctx, browser.ClickOptions{
			TabID:         tabID,
			Ref:           ref,
			SnapshotEpoch: *args.SnapshotEpoch,
			Button:        button,
			ClickCount:    clickCount,
			Modifiers:     args.Modifiers,
		})
		return toolOutcome(tabID, map[string]any{"ok": true, "tabId": tabID, "ref": ref}, err), nil

	case ToolBrowserType:
		var args BrowserTypeArgs
		if err := decodeStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_type arguments: " + err.Error()}
		}
		tabID := strings.TrimSpace(args.TabID)
		ref := strings.TrimSpace(args.Ref)
		if tabID == "" || ref == "" || args.SnapshotEpoch == nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_type requires tabId, ref, and snapshotEpoch"}
		}
		clearFirst := true
		if args.ClearFirst != nil {
			clearFirst = *args.ClearFirst
		}
		err := s.backend.Type(ctx, browser.TypeOptions{
			TabID:         tabID,
			Ref:           ref,
			SnapshotEpoch: *args.SnapshotEpoch,
			Text:          args.Text,
			ClearFirst:    &clearFirst,
			Submit:        args.Submit,
		})
		return toolOutcome(tabID, map[string]any{"ok": true, "tabId": tabID, "ref": ref, "submitted": args.Submit}, err), nil

	case ToolBrowserScroll:
		var args BrowserScrollArgs
		if err := decodeStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_scroll arguments: " + err.Error()}
		}
		tabID := strings.TrimSpace(args.TabID)
		if tabID == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_scroll requires tabId"}
		}
		direction := strings.TrimSpace(args.Direction)
		if direction == "" {
			direction = "down"
		}
		if direction != "down" && direction != "up" && direction != "left" && direction != "right" {
			return nil, &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("invalid direction %q (expected down, up, left, or right)", direction)}
		}
		if args.AmountPx < 0 {
			return nil, &rpcError{Code: codeInvalidParams, Message: "amountPx must be >= 0"}
		}
		amount := args.AmountPx
		if amount == 0 {
			amount = defaultScrollAmountPx
		}
		res, err := s.backend.Scroll(ctx, browser.ScrollOptions{
			TabID:     tabID,
			Direction: direction,
			AmountPx:  amount,
			Ref:       strings.TrimSpace(args.Ref),
		})
		return toolOutcome(tabID, res, err), nil

	case ToolBrowserScreenshot:
		var args BrowserScreenshotArgs
		if err := decodeStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_screenshot arguments: " + err.Error()}
		}
		tabID := strings.TrimSpace(args.TabID)
		if tabID == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_screenshot requires tabId"}
		}
		// SECURITY: Agent screenshots MUST ALWAYS mask password and vault-tainted bounding boxes,
		// regardless of caller-supplied maskSecrets.
		res, err := s.backend.Screenshot(ctx, browser.ScreenshotOptions{
			TabID:       tabID,
			Ref:         strings.TrimSpace(args.Ref),
			FullPage:    args.FullPage,
			MaskSecrets: true,
			ForAgent:    true,
		})
		if err != nil {
			return browserErrorResult(tabID, err), nil
		}
		return screenshotResult(tabID, res), nil

	case ToolBrowserConsole:
		var args BrowserConsoleArgs
		if err := decodeStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_console arguments: " + err.Error()}
		}
		tabID := strings.TrimSpace(args.TabID)
		if tabID == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_console requires tabId"}
		}
		level := strings.TrimSpace(args.Level)
		if level == "" {
			level = "all"
		}
		if level != "all" && level != "warn" && level != "error" {
			return nil, &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("invalid level %q (expected all, warn, or error)", level)}
		}
		if args.Limit < 0 {
			return nil, &rpcError{Code: codeInvalidParams, Message: "limit must be >= 0"}
		}
		limit := args.Limit
		if limit == 0 {
			limit = defaultConsoleLimit
		}
		entries, err := s.backend.Console(ctx, browser.ConsoleOptions{
			TabID:    tabID,
			Level:    level,
			SinceSeq: args.SinceSeq,
			Limit:    limit,
			Clear:    args.Clear,
		})
		if err == nil && entries == nil {
			entries = []browser.ConsoleEntry{}
		}
		return toolOutcome(tabID, entries, err), nil

	case ToolBrowserNetwork:
		var args BrowserNetworkArgs
		if err := decodeStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_network arguments: " + err.Error()}
		}
		tabID := strings.TrimSpace(args.TabID)
		if tabID == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_network requires tabId"}
		}
		action := strings.TrimSpace(args.Action)
		switch action {
		case "list", "detail", "set_headers", "block_patterns":
		default:
			return nil, &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("invalid action %q (expected list, detail, set_headers, or block_patterns)", action)}
		}
		if action == "detail" && strings.TrimSpace(args.RequestID) == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_network action \"detail\" requires requestId"}
		}
		if args.Limit < 0 {
			return nil, &rpcError{Code: codeInvalidParams, Message: "limit must be >= 0"}
		}
		limit := args.Limit
		if limit == 0 {
			limit = defaultNetworkLimit
		}
		res, err := s.backend.Network(ctx, browser.NetworkOptions{
			TabID:     tabID,
			Action:    action,
			RequestID: strings.TrimSpace(args.RequestID),
			Headers:   args.Headers,
			Patterns:  args.Patterns,
			Limit:     limit,
		})
		return toolOutcome(tabID, res, err), nil

	case ToolBrowserEval:
		var args BrowserEvalArgs
		if err := decodeStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_eval arguments: " + err.Error()}
		}
		tabID := strings.TrimSpace(args.TabID)
		if tabID == "" || strings.TrimSpace(args.Expression) == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_eval requires tabId and expression"}
		}
		isolatedWorld := true
		if args.IsolatedWorld != nil {
			isolatedWorld = *args.IsolatedWorld
		}
		res, err := s.backend.Eval(ctx, tabID, args.Expression, isolatedWorld)
		return toolOutcome(tabID, res, err), nil

	case ToolBrowserFillLogin:
		var args BrowserFillLoginArgs
		if err := decodeStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_fill_login arguments: " + err.Error()}
		}
		tabID := strings.TrimSpace(args.TabID)
		userRef := strings.TrimSpace(args.UsernameRef)
		passRef := strings.TrimSpace(args.PasswordRef)
		if tabID == "" || userRef == "" || passRef == "" || args.SnapshotEpoch == nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_fill_login requires tabId, usernameRef, passwordRef, and snapshotEpoch"}
		}
		res, err := s.backend.FillLogin(ctx, callerID, browser.FillLoginOptions{
			TabID:         tabID,
			UsernameRef:   userRef,
			PasswordRef:   passRef,
			SnapshotEpoch: *args.SnapshotEpoch,
			Credential:    strings.TrimSpace(args.Credential),
			SubmitRef:     strings.TrimSpace(args.SubmitRef),
		})
		return toolOutcome(tabID, res, err), nil

	case ToolBrowserFillAuthCode:
		var args BrowserFillAuthCodeArgs
		if err := decodeStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_fill_auth_code arguments: " + err.Error()}
		}
		tabID := strings.TrimSpace(args.TabID)
		codeRef := strings.TrimSpace(args.CodeRef)
		if tabID == "" || codeRef == "" || args.SnapshotEpoch == nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "browser_fill_auth_code requires tabId, codeRef, and snapshotEpoch"}
		}
		if args.MinRemainingSeconds < 0 {
			return nil, &rpcError{Code: codeInvalidParams, Message: "minRemainingSeconds must be >= 0"}
		}
		res, err := s.backend.FillAuthCode(ctx, callerID, browser.FillAuthCodeOptions{
			TabID:               tabID,
			CodeRef:             codeRef,
			SnapshotEpoch:       *args.SnapshotEpoch,
			Credential:          strings.TrimSpace(args.Credential),
			MinRemainingSeconds: args.MinRemainingSeconds,
			SubmitRef:           strings.TrimSpace(args.SubmitRef),
		})
		return toolOutcome(tabID, res, err), nil

	default:
		return nil, &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("unknown tool %q", name)}
	}
}

type contentItem struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

type callToolResult struct {
	Content           []contentItem `json:"content"`
	StructuredContent any           `json:"structuredContent,omitempty"`
	IsError           bool          `json:"isError,omitempty"`
}

const humanRequiredGuidance = "STOP immediately. Human verification, CAPTCHA, or SSO gate detected. Ask the user to complete verification in BrowserPane and click Resume Agent. Never attempt to solve or bypass it."

func humanRequiredResult(tabID, reason string, extra any) callToolResult {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "captcha_or_sso_gate"
	}
	payload := map[string]any{
		"status":  "human_required",
		"tabId":   tabID,
		"reason":  reason,
		"message": humanRequiredGuidance,
	}
	if extra != nil {
		payload["detail"] = extra
	}
	b, _ := json.Marshal(payload)
	return callToolResult{
		Content:           []contentItem{{Type: "text", Text: string(b)}},
		StructuredContent: payload,
		IsError:           true,
	}
}

func browserErrorResult(tabID string, err error) callToolResult {
	if errors.Is(err, browser.ErrHumanRequired) {
		reason := strings.TrimSpace(strings.TrimPrefix(err.Error(), browser.ErrHumanRequired.Error()))
		reason = strings.TrimLeft(reason, ": -")
		return humanRequiredResult(tabID, reason, nil)
	}
	if errors.Is(err, browser.ErrStaleSnapshot) {
		payload := map[string]any{
			"code":    "ERR_STALE_SNAPSHOT",
			"tabId":   tabID,
			"error":   err.Error(),
			"message": "Snapshot epoch is stale; call browser_snapshot again and retry with fresh @eN refs and snapshotEpoch.",
		}
		b, _ := json.Marshal(payload)
		return callToolResult{
			Content:           []contentItem{{Type: "text", Text: string(b)}},
			StructuredContent: payload,
			IsError:           true,
		}
	}
	return callToolResult{
		Content: []contentItem{{Type: "text", Text: err.Error()}},
		IsError: true,
	}
}

func toolOutcome(tabID string, res any, err error) callToolResult {
	if err != nil {
		return browserErrorResult(tabID, err)
	}
	b, mErr := json.Marshal(res)
	if mErr != nil {
		return callToolResult{
			Content: []contentItem{{Type: "text", Text: mErr.Error()}},
			IsError: true,
		}
	}
	return callToolResult{
		Content:           []contentItem{{Type: "text", Text: string(b)}},
		StructuredContent: res,
	}
}

func screenshotResult(tabID string, res browser.ScreenshotResult) callToolResult {
	meta := map[string]any{
		"tabId":       tabID,
		"width":       res.Width,
		"height":      res.Height,
		"maskedRects": res.MaskedRects,
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return callToolResult{
			Content: []contentItem{{Type: "text", Text: err.Error()}},
			IsError: true,
		}
	}
	mimeType := res.MIMEType
	if mimeType == "" {
		mimeType = "image/png"
	}
	return callToolResult{
		Content: []contentItem{
			{
				Type:     "image",
				MimeType: mimeType,
				Data:     base64.StdEncoding.EncodeToString(res.PNG),
			},
			{
				Type: "text",
				Text: string(metaJSON),
			},
		},
		StructuredContent: meta,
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
			Name:        ToolBrowserOpen,
			Description: "Open a new managed Chromium (CDP) or Gecko browser tab (lazily starts the browser engine if needed), optionally navigating to url and opening BrowserPane.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url": map[string]any{
						"type":        "string",
						"description": "Optional initial http:// or https:// URL to open.",
					},
					"profile": map[string]any{
						"type":        "string",
						"enum":        []string{"ephemeral", "workspace"},
						"description": "Optional browser profile mode (default ephemeral).",
					},
					"width": map[string]any{
						"type":        "integer",
						"description": "Optional initial viewport width in logical pixels (default 1280).",
					},
					"height": map[string]any{
						"type":        "integer",
						"description": "Optional initial viewport height in logical pixels (default 800).",
					},
					"openPane": map[string]any{
						"type":        "boolean",
						"description": "Optional whether to open/focus BrowserPane in the IDE (default true).",
					},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolBrowserNavigate,
			Description: "Navigate a browser tab (goto, back, forward, reload). Blocks non-http(s) schemes and cloud metadata SSRF IPs; increments snapshotEpoch. Returns human_required if a CAPTCHA/SSO challenge is detected.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tabId": map[string]any{
						"type":        "string",
						"description": "Target browser tab ID.",
					},
					"action": map[string]any{
						"type":        "string",
						"enum":        []string{"goto", "back", "forward", "reload"},
						"description": "Navigation action.",
					},
					"url": map[string]any{
						"type":        "string",
						"description": "Target http:// or https:// URL (required when action is goto).",
					},
					"waitUntil": map[string]any{
						"type":        "string",
						"enum":        []string{"commit", "domcontentloaded", "networkidle"},
						"description": "Optional load milestone to wait for.",
					},
				},
				"required":             []string{"tabId", "action"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolBrowserSnapshot,
			Description: "Capture the tab's pruned semantic DOM/AX tree with @eN element refs and current snapshotEpoch. Password and vault-tainted values are always masked as [REDACTED:vault].",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tabId": map[string]any{
						"type":        "string",
						"description": "Target browser tab ID.",
					},
					"mode": map[string]any{
						"type":        "string",
						"enum":        []string{"interactive", "full", "text"},
						"description": "Optional snapshot verbosity mode (default interactive).",
					},
					"scopeRef": map[string]any{
						"type":        "string",
						"description": "Optional @eN ref to scope the snapshot subtree.",
					},
					"maxNodes": map[string]any{
						"type":        "integer",
						"description": "Optional maximum number of DOM/AX nodes to include (default 400).",
					},
				},
				"required":             []string{"tabId"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolBrowserClick,
			Description: "Click an @eN element ref using native trusted input (isTrusted: true). Requires matching snapshotEpoch (fails fast with ERR_STALE_SNAPSHOT if stale).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tabId": map[string]any{
						"type":        "string",
						"description": "Target browser tab ID.",
					},
					"ref": map[string]any{
						"type":        "string",
						"description": "Element ref from browser_snapshot (e.g. @e4).",
					},
					"snapshotEpoch": map[string]any{
						"type":        "integer",
						"description": "Snapshot epoch returned by the browser_snapshot that produced ref.",
					},
					"button": map[string]any{
						"type":        "string",
						"enum":        []string{"left", "right", "middle"},
						"description": "Optional mouse button (default left).",
					},
					"clickCount": map[string]any{
						"type":        "integer",
						"description": "Optional click count (default 1).",
					},
					"modifiers": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Optional keyboard modifiers (e.g. Shift, Control, Alt, Meta).",
					},
				},
				"required":             []string{"tabId", "ref", "snapshotEpoch"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolBrowserType,
			Description: "Focus an @eN element ref and type text using native trusted input (optionally clearing first and pressing Enter). Requires matching snapshotEpoch.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tabId": map[string]any{
						"type":        "string",
						"description": "Target browser tab ID.",
					},
					"ref": map[string]any{
						"type":        "string",
						"description": "Target input ref from browser_snapshot (e.g. @e2).",
					},
					"snapshotEpoch": map[string]any{
						"type":        "integer",
						"description": "Snapshot epoch returned by the browser_snapshot that produced ref.",
					},
					"text": map[string]any{
						"type":        "string",
						"description": "Text to type into the element.",
					},
					"clearFirst": map[string]any{
						"type":        "boolean",
						"description": "Optional whether to clear existing field content first (default true).",
					},
					"submit": map[string]any{
						"type":        "boolean",
						"description": "Optional whether to press Enter after typing (default false).",
					},
				},
				"required":             []string{"tabId", "ref", "snapshotEpoch", "text"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolBrowserScroll,
			Description: "Scroll the tab viewport or a scrollable @eN container ref via native wheel input.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tabId": map[string]any{
						"type":        "string",
						"description": "Target browser tab ID.",
					},
					"direction": map[string]any{
						"type":        "string",
						"enum":        []string{"down", "up", "left", "right"},
						"description": "Scroll direction (default down).",
					},
					"amountPx": map[string]any{
						"type":        "integer",
						"description": "Scroll distance in logical pixels (default 600).",
					},
					"ref": map[string]any{
						"type":        "string",
						"description": "Optional @eN scrollable container ref.",
					},
				},
				"required":             []string{"tabId"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolBrowserScreenshot,
			Description: "Capture a PNG screenshot of the tab as an MCP image content block plus viewport metadata. Password and vault-tainted bounding boxes are ALWAYS masked for agent calls.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tabId": map[string]any{
						"type":        "string",
						"description": "Target browser tab ID.",
					},
					"ref": map[string]any{
						"type":        "string",
						"description": "Optional @eN ref to capture.",
					},
					"fullPage": map[string]any{
						"type":        "boolean",
						"description": "Optional capture full scrollable page (default false).",
					},
					"maskSecrets": map[string]any{
						"type":        "boolean",
						"description": "Ignored for safety: secret and password bounding-box masking is always enforced for agent calls.",
					},
				},
				"required":             []string{"tabId"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolBrowserConsole,
			Description: "Read the tab's bounded console and uncaught exception ring buffer, scrubbed of vault-tainted secrets.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tabId": map[string]any{
						"type":        "string",
						"description": "Target browser tab ID.",
					},
					"level": map[string]any{
						"type":        "string",
						"enum":        []string{"all", "warn", "error"},
						"description": "Optional log level filter (default all).",
					},
					"sinceSeq": map[string]any{
						"type":        "integer",
						"description": "Optional sequence number to return entries strictly after.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Optional maximum entries to return (default 100).",
					},
					"clear": map[string]any{
						"type":        "boolean",
						"description": "Optional clear the console ring buffer after reading.",
					},
				},
				"required":             []string{"tabId"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolBrowserNetwork,
			Description: "Inspect the tab's sanitized network ring buffer (Authorization/Cookie redacted and vault secrets scrubbed) or configure extra headers / URL block patterns.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tabId": map[string]any{
						"type":        "string",
						"description": "Target browser tab ID.",
					},
					"action": map[string]any{
						"type":        "string",
						"enum":        []string{"list", "detail", "set_headers", "block_patterns"},
						"description": "Network inspection or policy action.",
					},
					"requestId": map[string]any{
						"type":        "string",
						"description": "Request ID (required when action is detail).",
					},
					"headers": map[string]any{
						"type":                 "object",
						"additionalProperties": map[string]any{"type": "string"},
						"description":          "Extra headers to inject (when action is set_headers).",
					},
					"patterns": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "URL blocklist patterns (when action is block_patterns).",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Optional maximum entries to return (default 100).",
					},
				},
				"required":             []string{"tabId", "action"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolBrowserEval,
			Description: "Evaluate JavaScript in the tab (isolatedWorld defaults to true so zero globals leak onto the page). Tainted DOM values are masked and output is scrubbed of vault secrets.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tabId": map[string]any{
						"type":        "string",
						"description": "Target browser tab ID.",
					},
					"expression": map[string]any{
						"type":        "string",
						"description": "JavaScript expression to evaluate.",
					},
					"isolatedWorld": map[string]any{
						"type":        "boolean",
						"description": "Optional run inside an isolated JS world (Chromium V8 isolated world / Gecko sandbox; default true).",
					},
				},
				"required":             []string{"tabId", "expression"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolBrowserFillLogin,
			Description: "Blindly autofill a matching apexcode-vault password credential into usernameRef and passwordRef. Origin is verified strictly from the engine's committed state (no url argument accepted). NEVER returns the password.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tabId": map[string]any{
						"type":        "string",
						"description": "Target browser tab ID.",
					},
					"usernameRef": map[string]any{
						"type":        "string",
						"description": "Username/email input ref from browser_snapshot.",
					},
					"passwordRef": map[string]any{
						"type":        "string",
						"description": "Password input ref from browser_snapshot.",
					},
					"snapshotEpoch": map[string]any{
						"type":        "integer",
						"description": "Snapshot epoch matching usernameRef/passwordRef.",
					},
					"credential": map[string]any{
						"type":        "string",
						"description": "Optional password credential ID or name (auto-matched by committed origin if omitted).",
					},
					"submitRef": map[string]any{
						"type":        "string",
						"description": "Optional submit button ref to click after filling.",
					},
				},
				"required":             []string{"tabId", "usernameRef", "passwordRef", "snapshotEpoch"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolBrowserFillAuthCode,
			Description: "Blindly autofill a fresh RFC 6238 TOTP 2FA code from apexcode-vault into codeRef. Origin is verified strictly from the engine's committed state (no url argument accepted). NEVER returns the seed or code.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tabId": map[string]any{
						"type":        "string",
						"description": "Target browser tab ID.",
					},
					"codeRef": map[string]any{
						"type":        "string",
						"description": "2FA/OTP input ref from browser_snapshot.",
					},
					"snapshotEpoch": map[string]any{
						"type":        "integer",
						"description": "Snapshot epoch matching codeRef.",
					},
					"credential": map[string]any{
						"type":        "string",
						"description": "Optional auth_code credential ID or name (uses linked auth code or origin match if omitted).",
					},
					"minRemainingSeconds": map[string]any{
						"type":        "integer",
						"description": "Optional minimum remaining validity seconds (waits briefly up to 5s if expiring).",
					},
					"submitRef": map[string]any{
						"type":        "string",
						"description": "Optional submit button ref to click after filling.",
					},
				},
				"required":             []string{"tabId", "codeRef", "snapshotEpoch"},
				"additionalProperties": false,
			},
		},
	}
}
