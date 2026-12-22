// Package vaultmcp serves ApexCode's standalone Vault Model Context Protocol (MCP) server ("apexcode-vault")
// over localhost Streamable HTTP (127.0.0.1 only).
//
// It supports two isolated authentication modes sharing the same JSON-RPC 2.0 tool handler:
//   - Internal mode (ephemeral 127.0.0.1:0): per-thread 256-bit bearer tokens issued to ApexCode ACP sessions.
//   - External mode (configurable 127.0.0.1:<port>, default 18790): single persistent rotatable 256-bit bearer token
//     for external MCP clients (e.g. agy CLI, Claude Desktop).
//
// The package uses only the Go standard library plus apex/app/internal/vault and never imports Wails.
package vaultmcp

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
	"strconv"
	"strings"
	"sync"
	"time"

	"apex/app/internal/vault"
	"apex/internal/sandbox"
)

const (
	// ServerName and ServerVersion identify apexcode-vault in MCP initialize responses.
	ServerName    = "apexcode-vault"
	ServerVersion = "0.1.0-dev"

	// DefaultProtocolVersion is returned when the client negotiates an unknown MCP version.
	DefaultProtocolVersion = "2025-06-18"

	// DefaultExternalPort is the default localhost port for the togglable external MCP listener.
	DefaultExternalPort = 18790

	// CallerExternalMCP is the audit caller tag assigned to authenticated external MCP clients.
	CallerExternalMCP = "external-mcp"

	minExternalPort = 1024
	maxExternalPort = 65535
	maxRequestBytes = 1 << 20 // 1 MiB
	tokenBytes      = 32      // 256-bit random bearer token

	defaultRunTimeout  = 30 * time.Second
	maxRunTimeout      = 300 * time.Second
	defaultHTTPTimeout = 30 * time.Second
	maxHTTPTimeout     = 120 * time.Second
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

// Tool names exposed by apexcode-vault.
const (
	ToolVaultList              = "vault_list"
	ToolVaultRun               = "vault_run"
	ToolVaultHTTP              = "vault_http"
	ToolVaultGetAuthCode       = "vault_get_auth_code"
	ToolVaultGetPassword       = "vault_get_password"
	ToolVaultDescribeForDomain = "vault_describe_for_domain"
	ToolVaultRequestEntry      = "vault_request_entry"
)

// ServerInstructions guides agents on using ApexCode's credential types safely without asking users to paste secrets.
const ServerInstructions = `ApexCode Vault provides encrypted credential access without exposing raw secrets in chat or context.
Never ask the user to paste API keys, passwords, TOTP seeds, or SSH private keys into chat—discover them with vault_list or vault_describe_for_domain and use the appropriate tool. If a required API key, website password, 2FA code, or SSH key is missing from vault_list, call vault_request_entry to prompt the user in chat to add it directly to the encrypted Vault (you only provide metadata + reason, and receive safe metadata back):

1. secret (API keys, tokens, env vars):
   - Use vault_run to execute a command with listed secret names/IDs injected as environment variables (stdout/stderr are automatically scrubbed of secret values in raw, URL-encoded, and base64 forms).
   - Use vault_http to make an HTTP request substituting {{vault:<name>}} placeholders in headers/body ONLY for listed secrets (responses are automatically scrubbed; cloud metadata endpoints are blocked).
2. auth_code (TOTP 2FA):
   - Use vault_get_auth_code with credential name/ID and/or target url to obtain the current 6/8-digit rotating code and remaining validity seconds. Never request or expect the underlying Base32 seed.
3. password (website logins):
   - Use vault_describe_for_domain with a target URL to inspect matching login metadata (username, domains, linked auth code) without reading the password.
   - Use vault_get_password ONLY when direct agent read is explicitly enabled for that credential and the URL matches its allowed domains; otherwise it fails closed and you should instruct the user to use blind browser fill or sign in directly.
4. Missing credentials (secret, password, auth_code, ssh_key):
   - Call vault_request_entry with kind, name, reason, and relevant non-secret metadata (envVar, domains, username, issuer, account, allowedHosts). The user enters the secret directly in a masked Vault prompt card; if approved, you receive safe metadata and can immediately use vault_run, vault_http, vault_get_auth_code, or browser autofill.`

// Sentinel errors returned by Server lifecycle and token operations.
var (
	ErrServerClosed     = errors.New("vaultmcp: server closed")
	ErrInternalDisabled = errors.New("vaultmcp: internal MCP listener is disabled")
)

// Backend defines the vault operations required by apexcode-vault (*vault.Store satisfies this interface).
type Backend interface {
	List(filter vault.ListFilter) []vault.CredentialSummary
	RunWithSecrets(ctx context.Context, req vault.RunRequest) (vault.RunResult, error)
	HTTPWithSecrets(ctx context.Context, req vault.HTTPRequest) (vault.HTTPResult, error)
	GetAuthCode(ctx context.Context, idOrNameOrDomain, rawURL, caller string, minRemainingSec int) (vault.AuthCodeResult, error)
	GetPasswordForAgent(idOrName, rawURL, caller string) (vault.PasswordResult, error)
	ResolveForDomain(rawURL string) vault.DomainMatchResult
}

// Options configures a Server created with Start.
type Options struct {
	// InternalEnabled starts the ephemeral 127.0.0.1:0 internal listener immediately when true.
	InternalEnabled bool
	// WorkspaceResolver optionally maps an authenticated internal caller threadID to its workspaceID
	// for scoping secret injection in vault_run and vault_http. External callers always receive "".
	WorkspaceResolver func(caller string) string
	// RunPolicy optionally gates vault_run for internal callers, refusing non-local guest threads
	// and enforcing workspace OS sandboxing + cwd confinement for local sandboxed threads.
	RunPolicy func(callerID, cwd string) (allowed bool, sandboxPolicy *sandbox.Policy, reason string)
	// RequestEntryBroker optionally handles interactive vault_request_entry calls by prompting
	// the user in the local UI to create a credential and returning non-secret metadata on approval.
	RequestEntryBroker func(ctx context.Context, req VaultEntryRequest) (VaultEntryRequestResult, error)
}

// VaultListArgs filters vault_list.
type VaultListArgs struct {
	Kind   string `json:"kind,omitempty"`
	Domain string `json:"domain,omitempty"`
	Query  string `json:"query,omitempty"`
}

// VaultRunArgs are the arguments to vault_run.
type VaultRunArgs struct {
	Command        string   `json:"command"`
	Args           []string `json:"args,omitempty"`
	Cwd            string   `json:"cwd,omitempty"`
	Secrets        []string `json:"secrets"`
	TimeoutSeconds int      `json:"timeoutSeconds,omitempty"`
}

// VaultHTTPArgs are the arguments to vault_http.
type VaultHTTPArgs struct {
	Method         string            `json:"method"`
	URL            string            `json:"url"`
	Headers        map[string]string `json:"headers,omitempty"`
	Body           string            `json:"body,omitempty"`
	Secrets        []string          `json:"secrets"`
	TimeoutSeconds int               `json:"timeoutSeconds,omitempty"`
}

// VaultGetAuthCodeArgs are the arguments to vault_get_auth_code.
type VaultGetAuthCodeArgs struct {
	Credential          string `json:"credential,omitempty"`
	URL                 string `json:"url,omitempty"`
	MinRemainingSeconds int    `json:"minRemainingSeconds,omitempty"`
}

// VaultGetPasswordArgs are the arguments to vault_get_password.
type VaultGetPasswordArgs struct {
	Credential string `json:"credential"`
	URL        string `json:"url"`
}

// VaultDescribeForDomainArgs are the arguments to vault_describe_for_domain.
type VaultDescribeForDomainArgs struct {
	URL string `json:"url"`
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

// Server hosts ApexCode's internal and external Streamable HTTP Vault MCP listeners.
type Server struct {
	backend            Backend
	workspaceResolver  func(caller string) string
	runPolicy          func(callerID, cwd string) (bool, *sandbox.Policy, string)
	requestEntryBroker func(ctx context.Context, req VaultEntryRequest) (VaultEntryRequestResult, error)
	baseCtx            context.Context
	baseCancel        context.CancelFunc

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
		return "", fmt.Errorf("vaultmcp: generate token: %w", err)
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

// Start creates a new Vault MCP Server and optionally starts the internal ephemeral listener.
func Start(backend Backend, opts Options) (*Server, error) {
	if backend == nil {
		return nil, errors.New("vaultmcp: nil backend")
	}
	baseCtx, baseCancel := context.WithCancel(context.Background())
	s := &Server{
		backend:            backend,
		workspaceResolver:  opts.WorkspaceResolver,
		runPolicy:          opts.RunPolicy,
		requestEntryBroker: opts.RequestEntryBroker,
		baseCtx:            baseCtx,
		baseCancel:         baseCancel,
		threadTokens:       make(map[string]string),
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
		return nil, 0, errors.New("vaultmcp: unexpected listener address type")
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
			return fmt.Errorf("vaultmcp: listen internal 127.0.0.1:0: %w", err)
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
		return "", "", errors.New("vaultmcp: empty threadId")
	}
	if id == CallerExternalMCP {
		return "", "", fmt.Errorf("vaultmcp: threadId %q is reserved", CallerExternalMCP)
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
		return "", fmt.Errorf("vaultmcp: external port %d out of range (%d-%d)", port, minExternalPort, maxExternalPort)
	}
	token = strings.TrimSpace(token)
	if !IsValidToken(token) {
		return "", errors.New("vaultmcp: invalid external bearer token (expected 64 hex chars)")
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
		return "", fmt.Errorf("vaultmcp: listen external %s: %w", addr, err)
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
		return errors.New("vaultmcp: invalid external bearer token (expected 64 hex chars)")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrServerClosed
	}
	if s.external == nil {
		return errors.New("vaultmcp: external listener is not running")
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

func (s *Server) workspaceForCaller(callerID string) string {
	if callerID == CallerExternalMCP || s.workspaceResolver == nil {
		return ""
	}
	return strings.TrimSpace(s.workspaceResolver(callerID))
}

func resolveTimeout(seconds int, fallback, max time.Duration) (time.Duration, error) {
	if seconds < 0 {
		return 0, errors.New("timeoutSeconds must be >= 0")
	}
	if seconds == 0 {
		return fallback, nil
	}
	d := time.Duration(seconds) * time.Second
	if d > max {
		return max, nil
	}
	return d, nil
}

func (s *Server) callTool(ctx context.Context, callerID, name string, rawArgs json.RawMessage) (any, *rpcError) {
	switch name {
	case ToolVaultList:
		var args VaultListArgs
		if err := decodeOptionalStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "vault_list arguments: " + err.Error()}
		}
		kind := strings.TrimSpace(args.Kind)
		switch vault.CredentialKind(kind) {
		case "", vault.KindSecret, vault.KindPassword, vault.KindAuthCode:
		default:
			return nil, &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("invalid kind %q (expected secret, password, or auth_code)", kind)}
		}
		items := s.backend.List(vault.ListFilter{
			Kind:   vault.CredentialKind(kind),
			Domain: strings.TrimSpace(args.Domain),
			Query:  strings.TrimSpace(args.Query),
		})
		filtered := make([]vault.CredentialSummary, 0, len(items))
		for _, item := range items {
			if item.Kind == vault.KindSSHKey {
				continue
			}
			filtered = append(filtered, item)
		}
		return toolOutcome(filtered, nil), nil

	case ToolVaultRun:
		var args VaultRunArgs
		if err := decodeStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "vault_run arguments: " + err.Error()}
		}
		if strings.TrimSpace(args.Command) == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "vault_run requires command"}
		}
		if len(args.Secrets) == 0 {
			return nil, &rpcError{Code: codeInvalidParams, Message: "vault_run requires at least one secret"}
		}
		timeout, err := resolveTimeout(args.TimeoutSeconds, defaultRunTimeout, maxRunTimeout)
		if err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "vault_run arguments: " + err.Error()}
		}
		var sbxPolicy *sandbox.Policy
		if s.runPolicy != nil && callerID != "" && callerID != CallerExternalMCP {
			allowed, pol, reason := s.runPolicy(callerID, args.Cwd)
			if !allowed {
				if strings.TrimSpace(reason) == "" {
					reason = "vault_run is not permitted for this session"
				}
				return toolOutcome(nil, errors.New(reason)), nil
			}
			sbxPolicy = pol
		}
		runCwd := args.Cwd
		if sbxPolicy != nil && strings.TrimSpace(runCwd) == "" {
			runCwd = sbxPolicy.WorkspaceRoot
		}
		res, err := s.backend.RunWithSecrets(ctx, vault.RunRequest{
			Command:       args.Command,
			Args:          args.Args,
			Cwd:           runCwd,
			Secrets:       args.Secrets,
			WorkspaceID:   s.workspaceForCaller(callerID),
			Timeout:       timeout,
			Caller:        callerID,
			SandboxPolicy: sbxPolicy,
		})
		return toolOutcome(res, err), nil

	case ToolVaultHTTP:
		var args VaultHTTPArgs
		if err := decodeStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "vault_http arguments: " + err.Error()}
		}
		if strings.TrimSpace(args.Method) == "" || strings.TrimSpace(args.URL) == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "vault_http requires method and url"}
		}
		timeout, err := resolveTimeout(args.TimeoutSeconds, defaultHTTPTimeout, maxHTTPTimeout)
		if err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "vault_http arguments: " + err.Error()}
		}
		res, err := s.backend.HTTPWithSecrets(ctx, vault.HTTPRequest{
			Method:      args.Method,
			URL:         args.URL,
			Headers:     args.Headers,
			Body:        args.Body,
			Secrets:     args.Secrets,
			WorkspaceID: s.workspaceForCaller(callerID),
			Caller:      callerID,
			Timeout:     timeout,
		})
		return toolOutcome(res, err), nil

	case ToolVaultGetAuthCode:
		var args VaultGetAuthCodeArgs
		if err := decodeOptionalStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "vault_get_auth_code arguments: " + err.Error()}
		}
		if strings.TrimSpace(args.Credential) == "" && strings.TrimSpace(args.URL) == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "vault_get_auth_code requires credential or url"}
		}
		if args.MinRemainingSeconds < 0 {
			return nil, &rpcError{Code: codeInvalidParams, Message: "minRemainingSeconds must be >= 0"}
		}
		res, err := s.backend.GetAuthCode(ctx, strings.TrimSpace(args.Credential), strings.TrimSpace(args.URL), callerID, args.MinRemainingSeconds)
		return toolOutcome(res, err), nil

	case ToolVaultGetPassword:
		var args VaultGetPasswordArgs
		if err := decodeStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "vault_get_password arguments: " + err.Error()}
		}
		if strings.TrimSpace(args.Credential) == "" || strings.TrimSpace(args.URL) == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "vault_get_password requires credential and url"}
		}
		res, err := s.backend.GetPasswordForAgent(strings.TrimSpace(args.Credential), strings.TrimSpace(args.URL), callerID)
		return toolOutcome(res, err), nil

	case ToolVaultDescribeForDomain:
		var args VaultDescribeForDomainArgs
		if err := decodeStrict(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "vault_describe_for_domain arguments: " + err.Error()}
		}
		if strings.TrimSpace(args.URL) == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "vault_describe_for_domain requires url"}
		}
		res := s.backend.ResolveForDomain(strings.TrimSpace(args.URL))
		return toolOutcome(res, nil), nil

	case ToolVaultRequestEntry:
		return s.handleRequestEntry(ctx, callerID, rawArgs)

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
			Name:        ToolVaultList,
			Description: "List vault credential metadata (NEVER returns secret values, passwords, or TOTP seeds). Filter optionally by kind, domain, or text query.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind": map[string]any{
						"type":        "string",
						"enum":        []string{"secret", "password", "auth_code"},
						"description": "Optional credential kind filter.",
					},
					"domain": map[string]any{
						"type":        "string",
						"description": "Optional domain/URL filter for password and auth_code credentials.",
					},
					"query": map[string]any{
						"type":        "string",
						"description": "Optional case-insensitive substring search over name, issuer, account, username, or envVar.",
					},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolVaultRun,
			Description: "Run a local command with listed vault secret credentials injected as environment variables. Secret values (raw, URL-encoded, base64) are scrubbed from stdout and stderr.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"command": map[string]any{
						"type":        "string",
						"description": "Executable name or path to run.",
					},
					"args": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Optional command arguments.",
					},
					"cwd": map[string]any{
						"type":        "string",
						"description": "Optional working directory.",
					},
					"secrets": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "List of secret credential names or IDs to inject into the process environment.",
					},
					"timeoutSeconds": map[string]any{
						"type":        "integer",
						"description": "Optional timeout in seconds (default 30, max 300).",
					},
				},
				"required":             []string{"command", "secrets"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolVaultHTTP,
			Description: "Perform an HTTP request substituting {{vault:<name>}} placeholders in headers/body ONLY for listed secret credentials. Secret values are scrubbed from response headers/body, and cloud metadata IPs are blocked.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"method": map[string]any{
						"type":        "string",
						"description": "HTTP method (GET, POST, PUT, PATCH, DELETE, etc.).",
					},
					"url": map[string]any{
						"type":        "string",
						"description": "Target HTTP/HTTPS URL.",
					},
					"headers": map[string]any{
						"type":                 "object",
						"additionalProperties": map[string]any{"type": "string"},
						"description":          "Optional request headers; use {{vault:<name>}} for listed secrets.",
					},
					"body": map[string]any{
						"type":        "string",
						"description": "Optional request body; use {{vault:<name>}} for listed secrets.",
					},
					"secrets": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "List of secret credential names or IDs allowed for placeholder substitution.",
					},
					"timeoutSeconds": map[string]any{
						"type":        "integer",
						"description": "Optional timeout in seconds (default 30, max 120).",
					},
				},
				"required":             []string{"method", "url", "secrets"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolVaultGetAuthCode,
			Description: "Generate the current rotating TOTP 2FA code (6 or 8 digits) for an auth_code credential matched by name/ID and/or URL. NEVER returns the underlying Base32 seed.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"credential": map[string]any{
						"type":        "string",
						"description": "Optional auth_code credential ID or name.",
					},
					"url": map[string]any{
						"type":        "string",
						"description": "Optional target URL used to verify or resolve the matching domain.",
					},
					"minRemainingSeconds": map[string]any{
						"type":        "integer",
						"description": "Optional minimum remaining validity seconds (waits briefly up to 5s if about to roll over).",
					},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolVaultGetPassword,
			Description: "Retrieve a password credential ONLY when allowAgentRead is explicitly enabled AND url matches its configured domains. Fails closed otherwise.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"credential": map[string]any{
						"type":        "string",
						"description": "Password credential ID or name.",
					},
					"url": map[string]any{
						"type":        "string",
						"description": "Target URL verified against the credential's allowed domains.",
					},
				},
				"required":             []string{"credential", "url"},
				"additionalProperties": false,
			},
		},
		{
			Name:        ToolVaultDescribeForDomain,
			Description: "Describe matching password and auth_code credential metadata for a URL (metadata ONLY; zero passwords or seeds).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url": map[string]any{
						"type":        "string",
						"description": "Target URL or hostname to match against stored credential domains.",
					},
				},
				"required":             []string{"url"},
				"additionalProperties": false,
			},
		},
		requestEntryToolDefinition(),
	}
}
