package vaultmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"apex/app/internal/vault"
	"apex/internal/config"
	"apex/internal/sandbox"
)

type fakeBackend struct {
	mu sync.Mutex

	lastFilter       vault.ListFilter
	lastRunReq       vault.RunRequest
	lastHTTPReq      vault.HTTPRequest
	lastAuthCall     [4]any // idOrNameOrDomain, rawURL, caller, minRemainingSec
	lastPasswordCall [3]string
	lastDomainURL    string

	listItems   []vault.CredentialSummary
	runRes      vault.RunResult
	runErr      error
	httpRes     vault.HTTPResult
	httpErr     error
	authRes     vault.AuthCodeResult
	authErr     error
	passwordRes vault.PasswordResult
	passwordErr error
	domainRes   vault.DomainMatchResult
}

func (f *fakeBackend) List(filter vault.ListFilter) []vault.CredentialSummary {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastFilter = filter
	return f.listItems
}

func (f *fakeBackend) RunWithSecrets(_ context.Context, req vault.RunRequest) (vault.RunResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastRunReq = req
	return f.runRes, f.runErr
}

func (f *fakeBackend) HTTPWithSecrets(_ context.Context, req vault.HTTPRequest) (vault.HTTPResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastHTTPReq = req
	return f.httpRes, f.httpErr
}

func (f *fakeBackend) GetAuthCode(_ context.Context, idOrNameOrDomain, rawURL, caller string, minRemainingSec int) (vault.AuthCodeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastAuthCall = [4]any{idOrNameOrDomain, rawURL, caller, minRemainingSec}
	return f.authRes, f.authErr
}

func (f *fakeBackend) GetPasswordForAgent(idOrName, rawURL, caller string) (vault.PasswordResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastPasswordCall = [3]string{idOrName, rawURL, caller}
	return f.passwordRes, f.passwordErr
}

func (f *fakeBackend) ResolveForDomain(rawURL string) vault.DomainMatchResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastDomainURL = rawURL
	return f.domainRes
}

func postRPC(t *testing.T, endpoint, token string, body any) (*http.Response, []byte) {
	t.Helper()
	var payload []byte
	switch v := body.(type) {
	case []byte:
		payload = v
	case string:
		payload = []byte(v)
	default:
		var err error
		payload, err = json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal rpc: %v", err)
		}
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp, data
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func decodeCallResult(t *testing.T, raw []byte) (callToolResult, *rpcError) {
	t.Helper()
	var env struct {
		Result callToolResult `json:"result"`
		Error  *rpcError      `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal response %s: %v", string(raw), err)
	}
	return env.Result, env.Error
}

func TestServerProtocolAndGuards(t *testing.T) {
	fb := &fakeBackend{}
	srv, err := Start(fb, Options{InternalEnabled: true})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = srv.Close() }()

	if !strings.HasPrefix(srv.InternalURL(), "http://127.0.0.1:") || !strings.HasSuffix(srv.InternalURL(), "/mcp") {
		t.Fatalf("unexpected InternalURL: %q", srv.InternalURL())
	}

	url, tok, err := srv.IssueThreadToken("thread-1")
	if err != nil {
		t.Fatalf("IssueThreadToken: %v", err)
	}

	// Reserved caller name cannot be issued to internal thread.
	if _, _, err := srv.IssueThreadToken(CallerExternalMCP); err == nil {
		t.Fatal("expected error issuing token for reserved external-mcp threadId")
	}

	// Missing auth -> 401.
	resp, _ := postRPC(t, url, "", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing auth status = %d, want 401", resp.StatusCode)
	}
	if resp.Header.Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("missing WWW-Authenticate Bearer header")
	}

	// Wrong token -> 401.
	badTok, _ := GenerateToken()
	resp, _ = postRPC(t, url, badTok, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", resp.StatusCode)
	}

	// DNS-rebinding Host guard -> 403.
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Host = "evil.example.com:9999"
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("host guard request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad host status = %d, want 403", resp.StatusCode)
	}

	// CSRF Origin guard -> 403.
	req, _ = http.NewRequest(http.MethodPost, url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example.com")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("origin guard request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad origin status = %d, want 403", resp.StatusCode)
	}

	// Localhost Origin allowed -> 200.
	req, _ = http.NewRequest(http.MethodPost, url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://127.0.0.1:3000")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("localhost origin request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("localhost origin status = %d, want 200", resp.StatusCode)
	}

	// GET -> 405, DELETE -> 204, unknown path -> 404.
	req, _ = http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", resp.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodDelete, url, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", resp.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodPost, strings.TrimSuffix(url, "/mcp")+"/other", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown path status = %d, want 404", resp.StatusCode)
	}

	// Unsupported media type -> 415.
	req, _ = http.NewRequest(http.MethodPost, url, strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "text/plain")
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain status = %d, want 415", resp.StatusCode)
	}

	// Oversized body (> 1 MiB) -> 413.
	big := make([]byte, maxRequestBytes+10)
	for i := range big {
		big[i] = 'a'
	}
	resp, _ = postRPC(t, url, tok, big)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413", resp.StatusCode)
	}

	// Notification -> 202.
	resp, _ = postRPC(t, url, tok, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("notification status = %d, want 202", resp.StatusCode)
	}

	// Initialize version negotiation & instructions.
	for _, tc := range []struct {
		ask  string
		want string
	}{
		{"2025-06-18", "2025-06-18"},
		{"2025-03-26", "2025-03-26"},
		{"2024-11-05", "2024-11-05"},
		{"1999-01-01", DefaultProtocolVersion},
	} {
		resp, data := postRPC(t, url, tok, map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "initialize",
			"params":  map[string]any{"protocolVersion": tc.ask},
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("initialize status = %d", resp.StatusCode)
		}
		var out struct {
			Result struct {
				ProtocolVersion string `json:"protocolVersion"`
				Instructions    string `json:"instructions"`
				ServerInfo      struct {
					Name string `json:"name"`
				} `json:"serverInfo"`
			} `json:"result"`
		}
		if err := json.Unmarshal(data, &out); err != nil {
			t.Fatalf("unmarshal initialize: %v", err)
		}
		if out.Result.ProtocolVersion != tc.want {
			t.Fatalf("negotiated version = %q, want %q", out.Result.ProtocolVersion, tc.want)
		}
		if out.Result.ServerInfo.Name != ServerName {
			t.Fatalf("serverInfo.name = %q, want %q", out.Result.ServerInfo.Name, ServerName)
		}
		for _, word := range []string{"secret", "password", "auth_code", "vault_run", "vault_http", "vault_get_auth_code", "vault_request_entry"} {
			if !strings.Contains(out.Result.Instructions, word) {
				t.Fatalf("instructions missing %q", word)
			}
		}
	}

	// tools/list contains exact 7 tools.
	_, data := postRPC(t, url, tok, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	var listResp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &listResp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	gotNames := make([]string, 0, len(listResp.Result.Tools))
	for _, tool := range listResp.Result.Tools {
		gotNames = append(gotNames, tool.Name)
	}
	wantNames := []string{
		ToolVaultList,
		ToolVaultRun,
		ToolVaultHTTP,
		ToolVaultGetAuthCode,
		ToolVaultGetPassword,
		ToolVaultDescribeForDomain,
		ToolVaultRequestEntry,
	}
	if !slices.Equal(gotNames, wantNames) {
		t.Fatalf("tools/list = %v, want %v", gotNames, wantNames)
	}

	// Revoke token -> 401.
	srv.RevokeThreadToken("thread-1")
	resp, _ = postRPC(t, url, tok, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "ping"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked token status = %d, want 401", resp.StatusCode)
	}
}

func TestServerToolDispatchAndCallerIsolation(t *testing.T) {
	fb := &fakeBackend{
		listItems: []vault.CredentialSummary{{ID: "c1", Name: "Stripe", Kind: vault.KindSecret, HasSecret: true}},
		runRes:    vault.RunResult{ExitCode: 0, Stdout: "[REDACTED]", ScrubbedCount: 1},
		httpRes:   vault.HTTPResult{StatusCode: 200, Body: "ok", ScrubbedCount: 1},
		authRes:   vault.AuthCodeResult{CredentialID: "a1", Name: "GH", Code: "123456", ExpiresInSeconds: 20, Period: 30},
		domainRes: vault.DomainMatchResult{Host: "github.com", Valid: true},
	}
	srv, err := Start(fb, Options{
		InternalEnabled: true,
		WorkspaceResolver: func(caller string) string {
			if caller == "thread-ws" {
				return "ws-42"
			}
			return ""
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = srv.Close() }()

	inURL, inTok, err := srv.IssueThreadToken("thread-ws")
	if err != nil {
		t.Fatalf("IssueThreadToken: %v", err)
	}
	extPort := freePort(t)
	extTok, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	extURL, err := srv.StartExternal(extPort, extTok)
	if err != nil {
		t.Fatalf("StartExternal: %v", err)
	}

	// Cross-listener token isolation.
	resp, _ := postRPC(t, extURL, inTok, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("internal token accepted on external listener: %d", resp.StatusCode)
	}
	resp, _ = postRPC(t, inURL, extTok, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("external token accepted on internal listener: %d", resp.StatusCode)
	}

	// 1. vault_list
	_, data := postRPC(t, inURL, inTok, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": ToolVaultList, "arguments": map[string]any{"kind": "secret", "domain": "api.stripe.com", "query": "str"}},
	})
	res, rpcErr := decodeCallResult(t, data)
	if rpcErr != nil || res.IsError {
		t.Fatalf("vault_list failed: rpcErr=%v res=%+v", rpcErr, res)
	}
	if fb.lastFilter.Kind != vault.KindSecret || fb.lastFilter.Domain != "api.stripe.com" || fb.lastFilter.Query != "str" {
		t.Fatalf("unexpected list filter: %+v", fb.lastFilter)
	}

	// 2. vault_run (internal caller gets threadId + workspaceId)
	_, data = postRPC(t, inURL, inTok, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": ToolVaultRun, "arguments": map[string]any{"command": "env", "secrets": []string{"Stripe"}, "timeoutSeconds": 999}},
	})
	res, rpcErr = decodeCallResult(t, data)
	if rpcErr != nil || res.IsError {
		t.Fatalf("vault_run failed: rpcErr=%v res=%+v", rpcErr, res)
	}
	if fb.lastRunReq.Caller != "thread-ws" || fb.lastRunReq.WorkspaceID != "ws-42" || fb.lastRunReq.Timeout != maxRunTimeout {
		t.Fatalf("unexpected internal run req: %+v", fb.lastRunReq)
	}

	// 3. vault_http (external caller gets "external-mcp" + empty workspaceId)
	_, data = postRPC(t, extURL, extTok, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": ToolVaultHTTP, "arguments": map[string]any{"method": "GET", "url": "https://api.example.com", "secrets": []string{"Stripe"}}},
	})
	res, rpcErr = decodeCallResult(t, data)
	if rpcErr != nil || res.IsError {
		t.Fatalf("vault_http failed: rpcErr=%v res=%+v", rpcErr, res)
	}
	if fb.lastHTTPReq.Caller != CallerExternalMCP || fb.lastHTTPReq.WorkspaceID != "" || fb.lastHTTPReq.Timeout != defaultHTTPTimeout {
		t.Fatalf("unexpected external http req: %+v", fb.lastHTTPReq)
	}

	// 4. vault_get_auth_code
	_, data = postRPC(t, inURL, inTok, map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/call",
		"params": map[string]any{"name": ToolVaultGetAuthCode, "arguments": map[string]any{"credential": "GH", "url": "https://github.com", "minRemainingSeconds": 5}},
	})
	res, rpcErr = decodeCallResult(t, data)
	if rpcErr != nil || res.IsError {
		t.Fatalf("vault_get_auth_code failed: rpcErr=%v res=%+v", rpcErr, res)
	}
	if fb.lastAuthCall[2] != "thread-ws" || fb.lastAuthCall[3] != 5 {
		t.Fatalf("unexpected auth code call: %+v", fb.lastAuthCall)
	}

	// 5. vault_get_password fails cleanly when backend denies
	fb.passwordErr = vault.ErrAgentReadDenied
	_, data = postRPC(t, inURL, inTok, map[string]any{
		"jsonrpc": "2.0", "id": 5, "method": "tools/call",
		"params": map[string]any{"name": ToolVaultGetPassword, "arguments": map[string]any{"credential": "GHPass", "url": "https://github.com"}},
	})
	res, rpcErr = decodeCallResult(t, data)
	if rpcErr != nil || !res.IsError || !strings.Contains(res.Content[0].Text, vault.ErrAgentReadDenied.Error()) {
		t.Fatalf("expected isError with ErrAgentReadDenied, got rpcErr=%v res=%+v", rpcErr, res)
	}

	// 6. vault_describe_for_domain
	_, data = postRPC(t, inURL, inTok, map[string]any{
		"jsonrpc": "2.0", "id": 6, "method": "tools/call",
		"params": map[string]any{"name": ToolVaultDescribeForDomain, "arguments": map[string]any{"url": "https://github.com/login"}},
	})
	res, rpcErr = decodeCallResult(t, data)
	if rpcErr != nil || res.IsError || fb.lastDomainURL != "https://github.com/login" {
		t.Fatalf("vault_describe_for_domain failed: rpcErr=%v res=%+v url=%q", rpcErr, res, fb.lastDomainURL)
	}

	// Strict validation failures.
	invalidCalls := []map[string]any{
		{"name": ToolVaultList, "arguments": map[string]any{"kind": "bogus"}},
		{"name": ToolVaultList, "arguments": map[string]any{"unknown": true}},
		{"name": ToolVaultRun, "arguments": map[string]any{"command": "ls", "secrets": []string{}, "timeoutSeconds": -1}},
		{"name": ToolVaultGetAuthCode, "arguments": map[string]any{}},
		{"name": ToolVaultGetPassword, "arguments": map[string]any{"credential": "x"}},
		{"name": ToolVaultDescribeForDomain, "arguments": map[string]any{}},
		{"name": "unknown_tool", "arguments": map[string]any{}},
	}
	for i, params := range invalidCalls {
		_, data = postRPC(t, inURL, inTok, map[string]any{"jsonrpc": "2.0", "id": 100 + i, "method": "tools/call", "params": params})
		_, rpcErr = decodeCallResult(t, data)
		if rpcErr == nil || rpcErr.Code != codeInvalidParams {
			t.Fatalf("case %d (%v): want codeInvalidParams, got %+v", i, params["name"], rpcErr)
		}
	}
}

func TestServerLifecycleAndExternalRotation(t *testing.T) {
	fb := &fakeBackend{}
	srv, err := Start(fb, Options{InternalEnabled: false})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = srv.Close() }()

	if srv.InternalEnabled() || srv.InternalURL() != "" {
		t.Fatal("expected internal disabled initially")
	}
	if _, _, err := srv.IssueThreadToken("t1"); !errors.Is(err, ErrInternalDisabled) {
		t.Fatalf("IssueThreadToken when disabled = %v, want ErrInternalDisabled", err)
	}

	// Enable internal, issue token, then disable -> old listener stops & tokens revoked.
	if err := srv.SetInternalEnabled(true); err != nil {
		t.Fatalf("SetInternalEnabled(true): %v", err)
	}
	if _, _, err := srv.IssueThreadToken("t1"); err != nil {
		t.Fatalf("IssueThreadToken after enable: %v", err)
	}
	if err := srv.SetInternalEnabled(false); err != nil {
		t.Fatalf("SetInternalEnabled(false): %v", err)
	}
	if srv.InternalEnabled() || srv.InternalURL() != "" {
		t.Fatal("expected internal stopped after disable")
	}

	// Invalid port / token rejected.
	tok1, _ := GenerateToken()
	if _, err := srv.StartExternal(80, tok1); err == nil {
		t.Fatal("expected error for port 80")
	}
	if _, err := srv.StartExternal(freePort(t), "short"); err == nil {
		t.Fatal("expected error for invalid token")
	}

	// Start external, rotate token in place.
	port := freePort(t)
	extURL, err := srv.StartExternal(port, tok1)
	if err != nil {
		t.Fatalf("StartExternal: %v", err)
	}
	resp, _ := postRPC(t, extURL, tok1, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tok1 ping status = %d, want 200", resp.StatusCode)
	}

	tok2, _ := GenerateToken()
	if err := srv.SetExternalToken(tok2); err != nil {
		t.Fatalf("SetExternalToken: %v", err)
	}
	resp, _ = postRPC(t, extURL, tok1, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "ping"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("rotated old tok1 status = %d, want 401", resp.StatusCode)
	}
	resp, _ = postRPC(t, extURL, tok2, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "ping"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("new tok2 ping status = %d, want 200", resp.StatusCode)
	}

	// Failing to bind an occupied port leaves previous external listener running.
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen blocker: %v", err)
	}
	defer blocker.Close()
	blockedPort := blocker.Addr().(*net.TCPAddr).Port
	if _, err := srv.StartExternal(blockedPort, tok2); err == nil {
		t.Fatal("expected error binding occupied port")
	}
	if !srv.ExternalRunning() || srv.ExternalPort() != port {
		t.Fatalf("expected previous listener on port %d to remain running", port)
	}

	// Stop external and verify closed idempotency.
	if err := srv.StopExternal(); err != nil {
		t.Fatalf("StopExternal: %v", err)
	}
	if srv.ExternalRunning() || srv.ExternalURL() != "" {
		t.Fatal("expected external stopped")
	}
	if err := srv.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := srv.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, _, err := srv.IssueThreadToken("t2"); !errors.Is(err, ErrServerClosed) {
		t.Fatalf("IssueThreadToken after Close = %v, want ErrServerClosed", err)
	}
}

func TestSSHKeyBlockedOverMCP(t *testing.T) {
	store, err := vault.NewStore("", vault.NewMemoryKeyProvider())
	if err != nil {
		t.Fatalf("vault.NewStore: %v", err)
	}
	const privKey = "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAABG5vbmU=\n-----END OPENSSH PRIVATE KEY-----"
	const passphrase = "ssh-mcp-never-leak-passphrase!"
	sshSum, err := store.Upsert(vault.CredentialInput{
		Name:          "prod-ssh",
		Kind:          vault.KindSSHKey,
		Scope:         "ws-1",
		Username:      "deploy",
		SSHPrivateKey: privKey,
		SSHPassphrase: passphrase,
		SSHPublicKey:  "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMCPTEST deploy@prod",
		AllowedHosts:  []string{"prod.internal"},
	})
	if err != nil {
		t.Fatalf("Upsert ssh_key: %v", err)
	}
	if _, err := store.Upsert(vault.CredentialInput{
		Name:   "visible-secret",
		Kind:   vault.KindSecret,
		Scope:  "ws-1",
		EnvVar: "VISIBLE_SECRET",
		Value:  "top-secret-value-not-in-list",
	}); err != nil {
		t.Fatalf("Upsert secret: %v", err)
	}

	srv, err := Start(store, Options{
		InternalEnabled: true,
		WorkspaceResolver: func(string) string {
			return "ws-1"
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = srv.Close() }()

	endpoint, tok, err := srv.IssueThreadToken("thread-ssh")
	if err != nil {
		t.Fatalf("IssueThreadToken: %v", err)
	}

	// 1. vault_list with kind="ssh_key" is rejected as invalid params.
	_, data := postRPC(t, endpoint, tok, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": ToolVaultList, "arguments": map[string]any{"kind": "ssh_key"}},
	})
	_, rpcErr := decodeCallResult(t, data)
	if rpcErr == nil || rpcErr.Code != codeInvalidParams {
		t.Fatalf("expected invalid params for vault_list kind=ssh_key, got %+v", rpcErr)
	}

	// 2. vault_list with no filter completely excludes KindSSHKey records (including metadata).
	_, data = postRPC(t, endpoint, tok, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": ToolVaultList, "arguments": map[string]any{}},
	})
	res, rpcErr := decodeCallResult(t, data)
	if rpcErr != nil || res.IsError {
		t.Fatalf("vault_list failed: rpcErr=%v res=%+v", rpcErr, res)
	}
	if !strings.Contains(string(data), "visible-secret") {
		t.Fatalf("vault_list did not return non-SSH credential: %s", string(data))
	}
	for _, needle := range []string{
		sshSum.ID,
		"prod-ssh",
		"prod.internal",
		"ssh-ed25519",
		"deploy",
		sshSum.SSHKeyFingerprint,
		privKey,
		passphrase,
		"BEGIN OPENSSH",
		"sshPrivateKey",
		"sshPassphrase",
	} {
		if strings.Contains(string(data), needle) {
			t.Fatalf("vault_list leaked SSH credential data %q: %s", needle, string(data))
		}
	}

	// 3. vault_run, vault_http, vault_get_password, vault_get_auth_code MUST reject ssh_key by ID and name.
	deniedCalls := []map[string]any{
		{"name": ToolVaultRun, "arguments": map[string]any{"command": "echo", "args": []string{"hi"}, "secrets": []string{sshSum.ID}}},
		{"name": ToolVaultRun, "arguments": map[string]any{"command": "echo", "args": []string{"hi"}, "secrets": []string{"prod-ssh"}}},
		{"name": ToolVaultHTTP, "arguments": map[string]any{"method": "GET", "url": "https://example.com", "headers": map[string]string{"Authorization": "Bearer {{vault:prod-ssh}}"}, "secrets": []string{"prod-ssh"}}},
		{"name": ToolVaultHTTP, "arguments": map[string]any{"method": "GET", "url": "https://example.com", "secrets": []string{sshSum.ID}}},
		{"name": ToolVaultGetPassword, "arguments": map[string]any{"credential": sshSum.ID, "url": "https://prod.internal"}},
		{"name": ToolVaultGetPassword, "arguments": map[string]any{"credential": "prod-ssh", "url": "https://prod.internal"}},
		{"name": ToolVaultGetAuthCode, "arguments": map[string]any{"credential": sshSum.ID}},
		{"name": ToolVaultGetAuthCode, "arguments": map[string]any{"credential": "prod-ssh", "url": "https://prod.internal"}},
	}
	for i, params := range deniedCalls {
		_, data = postRPC(t, endpoint, tok, map[string]any{
			"jsonrpc": "2.0", "id": 10 + i, "method": "tools/call", "params": params,
		})
		res, rpcErr = decodeCallResult(t, data)
		if rpcErr != nil || !res.IsError {
			t.Fatalf("call %d (%v) expected isError=true, got rpcErr=%v res=%+v", i, params["name"], rpcErr, res)
		}
		if !strings.Contains(res.Content[0].Text, vault.ErrWrongKind.Error()) {
			t.Fatalf("call %d (%v) expected ErrWrongKind, got %q", i, params["name"], res.Content[0].Text)
		}
		for _, needle := range []string{privKey, passphrase, "BEGIN OPENSSH"} {
			if strings.Contains(string(data), needle) {
				t.Fatalf("call %d leaked %q: %s", i, needle, string(data))
			}
		}
	}

	// 4. vault_describe_for_domain never returns ssh_key credentials.
	_, data = postRPC(t, endpoint, tok, map[string]any{
		"jsonrpc": "2.0", "id": 99, "method": "tools/call",
		"params": map[string]any{"name": ToolVaultDescribeForDomain, "arguments": map[string]any{"url": "https://prod.internal"}},
	})
	res, rpcErr = decodeCallResult(t, data)
	if rpcErr != nil || res.IsError {
		t.Fatalf("vault_describe_for_domain failed: rpcErr=%v res=%+v", rpcErr, res)
	}
	if strings.Contains(string(data), "prod-ssh") || strings.Contains(string(data), privKey) || strings.Contains(string(data), passphrase) {
		t.Fatalf("vault_describe_for_domain unexpectedly included ssh_key: %s", string(data))
	}
}

func TestVaultRunEmptySecretsAndRunPolicy(t *testing.T) {
	fb := &fakeBackend{}
	var gotPolicyCaller, gotPolicyCwd string
	wsRoot := t.TempDir()
	srv, err := Start(fb, Options{
		InternalEnabled: true,
		WorkspaceResolver: func(caller string) string {
			return "ws-1"
		},
		RunPolicy: func(callerID, cwd string) (bool, *sandbox.Policy, string) {
			gotPolicyCaller = callerID
			gotPolicyCwd = cwd
			if callerID == "t-remote" {
				return false, nil, "vault_run disabled for non-local remote threads"
			}
			return true, &sandbox.Policy{
				WorkspaceRoot: wsRoot,
				Mode:          config.SandboxWorkspace,
				Network:       config.NetworkLoopback,
			}, ""
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	endpoint, tokRemote, err := srv.IssueThreadToken("t-remote")
	if err != nil {
		t.Fatal(err)
	}
	_, tokLocal, err := srv.IssueThreadToken("t-local")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Empty secrets list rejected with -32602.
	_, data := postRPC(t, endpoint, tokLocal, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{
			"name":      ToolVaultRun,
			"arguments": map[string]any{"command": "id", "secrets": []string{}},
		},
	})
	_, rpcErr := decodeCallResult(t, data)
	if rpcErr == nil || rpcErr.Code != codeInvalidParams {
		t.Fatalf("expected -32602 for empty secrets, got rpcErr=%+v data=%s", rpcErr, string(data))
	}

	// 2. RunPolicy denial rejects non-local thread without executing backend.
	_, data = postRPC(t, endpoint, tokRemote, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{
			"name":      ToolVaultRun,
			"arguments": map[string]any{"command": "id", "secrets": []string{"API_KEY"}},
		},
	})
	res, rpcErr := decodeCallResult(t, data)
	if rpcErr != nil || !res.IsError || !strings.Contains(res.Content[0].Text, "non-local") {
		t.Fatalf("expected RunPolicy denial, got rpcErr=%v res=%+v", rpcErr, res)
	}
	if fb.lastRunReq.Command != "" {
		t.Fatalf("backend RunWithSecrets must not be invoked when RunPolicy denies: %+v", fb.lastRunReq)
	}

	// 3. RunPolicy sandbox policy is propagated onto RunRequest and defaults Cwd to WorkspaceRoot.
	_, data = postRPC(t, endpoint, tokLocal, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{
			"name":      ToolVaultRun,
			"arguments": map[string]any{"command": "env", "secrets": []string{"API_KEY"}},
		},
	})
	res, rpcErr = decodeCallResult(t, data)
	if rpcErr != nil || res.IsError {
		t.Fatalf("expected sandboxed RunPolicy call to succeed, got rpcErr=%v res=%+v", rpcErr, res)
	}
	if gotPolicyCaller != "t-local" || gotPolicyCwd != "" {
		t.Fatalf("unexpected policy args: caller=%q cwd=%q", gotPolicyCaller, gotPolicyCwd)
	}
	if fb.lastRunReq.SandboxPolicy == nil || fb.lastRunReq.SandboxPolicy.WorkspaceRoot != wsRoot || fb.lastRunReq.Cwd != wsRoot {
		t.Fatalf("expected SandboxPolicy and WorkspaceRoot Cwd on RunRequest, got %+v", fb.lastRunReq)
	}
}

func TestVaultRequestEntryApprovalDenialTimeoutValidationAndMissingBroker(t *testing.T) {
	// 1. Missing broker fails closed.
	fb := &fakeBackend{}
	srvNoBroker, err := Start(fb, Options{InternalEnabled: true})
	if err != nil {
		t.Fatalf("Start without broker: %v", err)
	}
	defer func() { _ = srvNoBroker.Close() }()
	noBrokerURL, noBrokerTok, err := srvNoBroker.IssueThreadToken("thread-nobroker")
	if err != nil {
		t.Fatal(err)
	}
	_, data := postRPC(t, noBrokerURL, noBrokerTok, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{
			"name": ToolVaultRequestEntry,
			"arguments": map[string]any{
				"kind":   "secret",
				"name":   "OpenAI Key",
				"reason": "Needed to run API integration tests",
				"envVar": "OPENAI_API_KEY",
			},
		},
	})
	res, rpcErr := decodeCallResult(t, data)
	if rpcErr != nil || !res.IsError || !strings.Contains(res.Content[0].Text, ErrRequestBrokerUnavailable.Error()) {
		t.Fatalf("expected fail-closed missing broker error, got rpcErr=%+v res=%+v", rpcErr, res)
	}

	// 2. Live broker covering approval (metadata-only!), denial, timeout/cancellation, and strict validation.
	const rawSecretNeverReturned = "sk_live_NEVER_RETURN_IN_MCP_RESPONSE_999"
	var (
		mu       sync.Mutex
		lastReq  VaultEntryRequest
		nextMode string
	)
	srv, err := Start(fb, Options{
		InternalEnabled: true,
		WorkspaceResolver: func(caller string) string {
			if caller == "thread-req" {
				return "ws-req"
			}
			return ""
		},
		RequestEntryBroker: func(ctx context.Context, req VaultEntryRequest) (VaultEntryRequestResult, error) {
			mu.Lock()
			lastReq = req
			mode := nextMode
			mu.Unlock()
			switch mode {
			case "approve":
				return VaultEntryRequestResult{
					Approved: true,
					Credential: &vault.CredentialSummary{
						ID:        "cred_approved_1",
						Name:      req.Name,
						Kind:      req.Kind,
						Scope:     req.Scope,
						EnvVar:    req.EnvVar,
						Domains:   req.Domains,
						Username:  req.Username,
						HasSecret: true,
					},
				}, nil
			case "deny":
				return VaultEntryRequestResult{
					Approved: false,
					Reason:   "not needed right now",
				}, nil
			case "block":
				<-ctx.Done()
				return VaultEntryRequestResult{}, ctx.Err()
			default:
				return VaultEntryRequestResult{}, errors.New("unexpected mode")
			}
		},
	})
	if err != nil {
		t.Fatalf("Start with broker: %v", err)
	}
	defer func() { _ = srv.Close() }()

	endpoint, tok, err := srv.IssueThreadToken("thread-req")
	if err != nil {
		t.Fatal(err)
	}

	// Approval returns safe metadata only and populates threadId + default workspace scope.
	mu.Lock()
	nextMode = "approve"
	mu.Unlock()
	_, data = postRPC(t, endpoint, tok, map[string]any{
		"jsonrpc": "2.0", "id": 10, "method": "tools/call",
		"params": map[string]any{
			"name": ToolVaultRequestEntry,
			"arguments": map[string]any{
				"kind":     "password",
				"name":     "GitHub Work",
				"reason":   "Need GitHub login for blind browser autofill",
				"domains":  []string{"https://github.com/login"},
				"username": "octocat",
			},
		},
	})
	res, rpcErr = decodeCallResult(t, data)
	if rpcErr != nil || res.IsError {
		t.Fatalf("approve call failed: rpcErr=%+v res=%+v", rpcErr, res)
	}
	if strings.Contains(string(data), rawSecretNeverReturned) {
		t.Fatalf("response leaked raw secret: %s", string(data))
	}
	var out vaultRequestEntryToolResult
	if err := json.Unmarshal([]byte(res.Content[0].Text), &out); err != nil {
		t.Fatalf("unmarshal tool text: %v", err)
	}
	if !out.Approved || out.ID != "cred_approved_1" || out.Name != "GitHub Work" || out.Kind != vault.KindPassword || out.Username != "octocat" || !slices.Equal(out.Domains, []string{"github.com"}) {
		t.Fatalf("unexpected approved metadata: %+v", out)
	}
	mu.Lock()
	gotReq := lastReq
	mu.Unlock()
	if gotReq.ID == "" || gotReq.ThreadID != "thread-req" || gotReq.Scope != "ws-req" || gotReq.CreatedAt.IsZero() {
		t.Fatalf("unexpected broker VaultEntryRequest: %+v", gotReq)
	}

	// Denial returns approved=false with reason (not an unhandled RPC error).
	mu.Lock()
	nextMode = "deny"
	mu.Unlock()
	_, data = postRPC(t, endpoint, tok, map[string]any{
		"jsonrpc": "2.0", "id": 11, "method": "tools/call",
		"params": map[string]any{
			"name": ToolVaultRequestEntry,
			"arguments": map[string]any{
				"kind":   "secret",
				"name":   "Prod Stripe Key",
				"reason": "Check billing",
				"envVar": "STRIPE_KEY",
			},
		},
	})
	res, rpcErr = decodeCallResult(t, data)
	if rpcErr != nil || res.IsError {
		t.Fatalf("deny call failed unexpectedly: rpcErr=%+v res=%+v", rpcErr, res)
	}
	var denyOut vaultRequestEntryToolResult
	if err := json.Unmarshal([]byte(res.Content[0].Text), &denyOut); err != nil {
		t.Fatalf("unmarshal deny text: %v", err)
	}
	if denyOut.Approved || denyOut.Reason != "not needed right now" || denyOut.ID != "" {
		t.Fatalf("unexpected deny output: %+v", denyOut)
	}

	// Timeout / client cancellation unblocks broker via ctx.Done().
	mu.Lock()
	nextMode = "block"
	mu.Unlock()
	cancelCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 12, "method": "tools/call",
		"params": map[string]any{
			"name": ToolVaultRequestEntry,
			"arguments": map[string]any{
				"kind":   "ssh_key",
				"name":   "Staging SSH",
				"reason": "Connect to staging VM",
			},
		},
	})
	httpReq, _ := http.NewRequestWithContext(cancelCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+tok)
	if _, err := http.DefaultClient.Do(httpReq); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded on blocked broker, got %v", err)
	}

	// Strict validation: reject unknown kinds, empty name/reason, control chars, invalid envVar, raw secret fields.
	invalidArgs := []map[string]any{
		{"kind": "bogus", "name": "X", "reason": "R"},
		{"kind": "secret", "name": "", "reason": "R"},
		{"kind": "secret", "name": "X", "reason": "   "},
		{"kind": "secret", "name": "Bad\nName", "reason": "R"},
		{"kind": "secret", "name": "X", "reason": "Bad\x00Reason"},
		{"kind": "secret", "name": "X", "reason": "R", "envVar": "123BAD"},
		{"kind": "secret", "name": "X", "reason": "R", "value": "raw-secret-rejected"},
		{"kind": "password", "name": "X", "reason": "R", "password": "raw-password-rejected"},
		{"kind": "auth_code", "name": "X", "reason": "R", "seed": "JBSWY3DPEHPK3PXP"},
		{"kind": "ssh_key", "name": "X", "reason": "R", "sshPrivateKey": "-----BEGIN"},
		{"kind": "secret", "name": "X", "reason": "R", "unknownField": true},
	}
	for i, args := range invalidArgs {
		_, data = postRPC(t, endpoint, tok, map[string]any{
			"jsonrpc": "2.0", "id": 200 + i, "method": "tools/call",
			"params": map[string]any{"name": ToolVaultRequestEntry, "arguments": args},
		})
		_, rpcErr = decodeCallResult(t, data)
		if rpcErr == nil || rpcErr.Code != codeInvalidParams {
			t.Fatalf("invalid case %d (%v): want codeInvalidParams, got %+v", i, args, rpcErr)
		}
	}
}
