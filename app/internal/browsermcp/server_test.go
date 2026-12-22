package browsermcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"apex/app/internal/browser"
	"apex/app/internal/vault"
)

type fakeBackend struct {
	mu sync.Mutex

	lastOpenOpts       browser.OpenTabOptions
	lastNavOpts        browser.NavigateOptions
	lastSnapOpts       browser.SnapshotOptions
	lastClickOpts      browser.ClickOptions
	lastTypeOpts       browser.TypeOptions
	lastScrollOpts     browser.ScrollOptions
	lastScreenshotOpts browser.ScreenshotOptions
	lastConsoleOpts    browser.ConsoleOptions
	lastNetworkOpts    browser.NetworkOptions
	lastEvalTabID      string
	lastEvalExpr       string
	lastEvalIsolated   bool
	lastFillLoginCall  struct {
		caller string
		opts   browser.FillLoginOptions
	}
	lastFillAuthCall struct {
		caller string
		opts   browser.FillAuthCodeOptions
	}

	openRes       browser.TabInfo
	openErr       error
	navRes        browser.NavigateResult
	navErr        error
	snapRes       browser.SnapshotResult
	snapErr       error
	clickErr      error
	typeErr       error
	scrollRes     browser.ScrollResult
	scrollErr     error
	screenshotRes browser.ScreenshotResult
	screenshotErr error
	consoleRes    []browser.ConsoleEntry
	consoleErr    error
	networkRes    browser.NetworkResult
	networkErr    error
	evalRes       browser.EvalOutcome
	evalErr       error
	fillLoginRes  browser.FillLoginResult
	fillLoginErr  error
	fillAuthRes   browser.FillAuthCodeResult
	fillAuthErr   error
}

func (f *fakeBackend) Open(_ context.Context, opts browser.OpenTabOptions) (browser.TabInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastOpenOpts = opts
	return f.openRes, f.openErr
}

func (f *fakeBackend) Navigate(_ context.Context, opts browser.NavigateOptions) (browser.NavigateResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastNavOpts = opts
	return f.navRes, f.navErr
}

func (f *fakeBackend) Snapshot(_ context.Context, opts browser.SnapshotOptions) (browser.SnapshotResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastSnapOpts = opts
	return f.snapRes, f.snapErr
}

func (f *fakeBackend) Click(_ context.Context, opts browser.ClickOptions) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastClickOpts = opts
	return f.clickErr
}

func (f *fakeBackend) Type(_ context.Context, opts browser.TypeOptions) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastTypeOpts = opts
	return f.typeErr
}

func (f *fakeBackend) Scroll(_ context.Context, opts browser.ScrollOptions) (browser.ScrollResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastScrollOpts = opts
	return f.scrollRes, f.scrollErr
}

func (f *fakeBackend) Screenshot(_ context.Context, opts browser.ScreenshotOptions) (browser.ScreenshotResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastScreenshotOpts = opts
	return f.screenshotRes, f.screenshotErr
}

func (f *fakeBackend) Console(_ context.Context, opts browser.ConsoleOptions) ([]browser.ConsoleEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastConsoleOpts = opts
	return f.consoleRes, f.consoleErr
}

func (f *fakeBackend) Network(_ context.Context, opts browser.NetworkOptions) (browser.NetworkResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastNetworkOpts = opts
	return f.networkRes, f.networkErr
}

func (f *fakeBackend) Eval(_ context.Context, tabID, expression string, isolatedWorld bool) (browser.EvalOutcome, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastEvalTabID = tabID
	f.lastEvalExpr = expression
	f.lastEvalIsolated = isolatedWorld
	return f.evalRes, f.evalErr
}

func (f *fakeBackend) FillLogin(_ context.Context, caller string, opts browser.FillLoginOptions) (browser.FillLoginResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastFillLoginCall = struct {
		caller string
		opts   browser.FillLoginOptions
	}{caller: caller, opts: opts}
	return f.fillLoginRes, f.fillLoginErr
}

func (f *fakeBackend) FillAuthCode(_ context.Context, caller string, opts browser.FillAuthCodeOptions) (browser.FillAuthCodeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastFillAuthCall = struct {
		caller string
		opts   browser.FillAuthCodeOptions
	}{caller: caller, opts: opts}
	return f.fillAuthRes, f.fillAuthErr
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

	endpoint, tok, err := srv.IssueThreadToken("thread-1")
	if err != nil {
		t.Fatalf("IssueThreadToken: %v", err)
	}

	// Reserved caller name cannot be issued to internal thread.
	if _, _, err := srv.IssueThreadToken(CallerExternalMCP); err == nil {
		t.Fatal("expected error issuing token for reserved external-mcp threadId")
	}

	// Missing auth -> 401.
	resp, _ := postRPC(t, endpoint, "", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing auth status = %d, want 401", resp.StatusCode)
	}
	if resp.Header.Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("missing WWW-Authenticate Bearer header")
	}

	// Wrong token -> 401.
	badTok, _ := GenerateToken()
	resp, _ = postRPC(t, endpoint, badTok, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", resp.StatusCode)
	}

	// DNS-rebinding Host guard -> 403.
	req, _ := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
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
	req, _ = http.NewRequest(http.MethodPost, endpoint, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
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
	req, _ = http.NewRequest(http.MethodPost, endpoint, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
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
	req, _ = http.NewRequest(http.MethodGet, endpoint, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", resp.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodDelete, endpoint, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", resp.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodPost, strings.TrimSuffix(endpoint, "/mcp")+"/other", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown path status = %d, want 404", resp.StatusCode)
	}

	// Unsupported media type -> 415.
	req, _ = http.NewRequest(http.MethodPost, endpoint, strings.NewReader(`{}`))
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
	resp, _ = postRPC(t, endpoint, tok, big)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413", resp.StatusCode)
	}

	// Notification -> 202.
	resp, _ = postRPC(t, endpoint, tok, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("notification status = %d, want 202", resp.StatusCode)
	}

	// Batch JSON-RPC request.
	resp, batchRaw := postRPC(t, endpoint, tok, []map[string]any{
		{"jsonrpc": "2.0", "id": 10, "method": "ping"},
		{"jsonrpc": "2.0", "method": "notifications/initialized"},
		{"jsonrpc": "2.0", "id": 11, "method": "unknown/method"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("batch status = %d, want 200", resp.StatusCode)
	}
	var batchResp []rpcResponse
	if err := json.Unmarshal(batchRaw, &batchResp); err != nil {
		t.Fatalf("unmarshal batch: %v", err)
	}
	if len(batchResp) != 2 || batchResp[1].Error == nil || batchResp[1].Error.Code != codeMethodNotFound {
		t.Fatalf("unexpected batch response: %+v", batchResp)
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
		resp, data := postRPC(t, endpoint, tok, map[string]any{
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
					Name    string `json:"name"`
					Version string `json:"version"`
				} `json:"serverInfo"`
			} `json:"result"`
		}
		if err := json.Unmarshal(data, &out); err != nil {
			t.Fatalf("unmarshal initialize: %v", err)
		}
		if out.Result.ProtocolVersion != tc.want {
			t.Fatalf("negotiated version = %q, want %q", out.Result.ProtocolVersion, tc.want)
		}
		if out.Result.ServerInfo.Name != ServerName || out.Result.ServerInfo.Version != ServerVersion {
			t.Fatalf("serverInfo = %+v, want %s/%s", out.Result.ServerInfo, ServerName, ServerVersion)
		}
		for _, word := range []string{"Chromium", "@eN", "snapshotEpoch", "browser_fill_login", "browser_fill_auth_code", "human_required", "Resume Agent", "CAPTCHA"} {
			if !strings.Contains(out.Result.Instructions, word) {
				t.Fatalf("instructions missing %q", word)
			}
		}
		for _, legacy := range []string{"Mozilla", "Servo", "SpiderMonkey"} {
			if strings.Contains(out.Result.Instructions, legacy) {
				t.Fatalf("instructions should not mention legacy engine term %q", legacy)
			}
		}
	}

	// tools/list contains exact 12 tools; fill tools MUST NOT expose a url parameter.
	_, data := postRPC(t, endpoint, tok, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	var listResp struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				InputSchema struct {
					Properties           map[string]any `json:"properties"`
					AdditionalProperties *bool          `json:"additionalProperties"`
				} `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &listResp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	gotNames := make([]string, 0, len(listResp.Result.Tools))
	for _, tool := range listResp.Result.Tools {
		gotNames = append(gotNames, tool.Name)
		if tool.Name == ToolBrowserFillLogin || tool.Name == ToolBrowserFillAuthCode {
			if _, hasURL := tool.InputSchema.Properties["url"]; hasURL {
				t.Fatalf("%s schema MUST NOT declare a url property", tool.Name)
			}
			if tool.InputSchema.AdditionalProperties == nil || *tool.InputSchema.AdditionalProperties {
				t.Fatalf("%s schema MUST set additionalProperties: false", tool.Name)
			}
		}
	}
	wantNames := []string{
		ToolBrowserOpen,
		ToolBrowserNavigate,
		ToolBrowserSnapshot,
		ToolBrowserClick,
		ToolBrowserType,
		ToolBrowserScroll,
		ToolBrowserScreenshot,
		ToolBrowserConsole,
		ToolBrowserNetwork,
		ToolBrowserEval,
		ToolBrowserFillLogin,
		ToolBrowserFillAuthCode,
	}
	if !slices.Equal(gotNames, wantNames) {
		t.Fatalf("tools/list = %v, want %v", gotNames, wantNames)
	}

	// Revoke token -> 401.
	srv.RevokeThreadToken("thread-1")
	resp, _ = postRPC(t, endpoint, tok, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "ping"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked token status = %d, want 401", resp.StatusCode)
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
	inURL, inTok, err := srv.IssueThreadToken("t1")
	if err != nil {
		t.Fatalf("IssueThreadToken after enable: %v", err)
	}

	// Invalid port / token rejected.
	extTok1, _ := GenerateToken()
	if _, err := srv.StartExternal(80, extTok1); err == nil {
		t.Fatal("expected error for port 80")
	}
	if _, err := srv.StartExternal(freePort(t), "short"); err == nil {
		t.Fatal("expected error for invalid token")
	}

	// Start external on free port.
	port := freePort(t)
	extURL, err := srv.StartExternal(port, extTok1)
	if err != nil {
		t.Fatalf("StartExternal: %v", err)
	}
	if !strings.HasPrefix(extURL, "http://127.0.0.1:") {
		t.Fatalf("external URL must bind 127.0.0.1, got %q", extURL)
	}

	// Cross-mode token rejection!
	resp, _ := postRPC(t, extURL, inTok, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("internal token accepted on external listener: %d", resp.StatusCode)
	}
	resp, _ = postRPC(t, inURL, extTok1, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("external token accepted on internal listener: %d", resp.StatusCode)
	}

	// Disable internal -> stops internal listener & revokes internal token.
	if err := srv.SetInternalEnabled(false); err != nil {
		t.Fatalf("SetInternalEnabled(false): %v", err)
	}
	if srv.InternalEnabled() || srv.InternalURL() != "" {
		t.Fatal("expected internal stopped after disable")
	}

	// Rotate external token in place.
	resp, _ = postRPC(t, extURL, extTok1, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("extTok1 ping status = %d, want 200", resp.StatusCode)
	}
	extTok2, _ := GenerateToken()
	if err := srv.SetExternalToken(extTok2); err != nil {
		t.Fatalf("SetExternalToken: %v", err)
	}
	resp, _ = postRPC(t, extURL, extTok1, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "ping"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("rotated old token status = %d, want 401", resp.StatusCode)
	}
	resp, _ = postRPC(t, extURL, extTok2, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "ping"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("new token ping status = %d, want 200", resp.StatusCode)
	}

	// Failing to bind an occupied port leaves previous external listener running.
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen blocker: %v", err)
	}
	defer blocker.Close()
	if _, err := srv.StartExternal(blocker.Addr().(*net.TCPAddr).Port, extTok2); err == nil {
		t.Fatal("expected error binding occupied port")
	}
	if !srv.ExternalRunning() || srv.ExternalPort() != port {
		t.Fatalf("expected previous listener on port %d to remain running", port)
	}

	// Stop external and verify Close idempotency.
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

func TestServerAllToolsAndValidation(t *testing.T) {
	fakePNG := []byte("\x89PNG\r\n\x1a\nfakedata")
	fb := &fakeBackend{
		openRes:       browser.TabInfo{TabID: "tab-1", CommittedURL: "https://example.com", SnapshotEpoch: 1},
		navRes:        browser.NavigateResult{TabID: "tab-1", Status: "ok", CommittedURL: "https://example.com/login", SnapshotEpoch: 2},
		snapRes:       browser.SnapshotResult{TabID: "tab-1", SnapshotEpoch: 2, TreeText: "@e1 button \"Sign in\""},
		scrollRes:     browser.ScrollResult{TabID: "tab-1", ScrollY: 600, MaxScrollY: 1200},
		screenshotRes: browser.ScreenshotResult{TabID: "tab-1", MIMEType: "image/png", PNG: fakePNG, Width: 1280, Height: 800, MaskedRects: 2},
		consoleRes:    []browser.ConsoleEntry{{Seq: 1, Level: "info", Text: "ready"}},
		networkRes:    browser.NetworkResult{TabID: "tab-1", Action: "list", Entries: []browser.NetworkEntry{{RequestID: "r1", Method: "GET", Status: 200}}},
		evalRes:       browser.EvalOutcome{Value: "ok", Type: "string", IsolatedWorld: true},
		fillLoginRes:  browser.FillLoginResult{Filled: true, CredentialID: "cred-1", MatchedDomain: "example.com", Submitted: true},
		fillAuthRes:   browser.FillAuthCodeResult{Filled: true, CredentialID: "auth-1", ExpiresInSeconds: 22, Submitted: false},
	}

	srv, err := Start(fb, Options{InternalEnabled: true})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = srv.Close() }()

	inURL, inTok, err := srv.IssueThreadToken("thread-browser")
	if err != nil {
		t.Fatalf("IssueThreadToken: %v", err)
	}
	extPort := freePort(t)
	extTok, _ := GenerateToken()
	extURL, err := srv.StartExternal(extPort, extTok)
	if err != nil {
		t.Fatalf("StartExternal: %v", err)
	}

	call := func(endpoint, token, name string, args map[string]any) (callToolResult, *rpcError) {
		_, data := postRPC(t, endpoint, token, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": args},
		})
		return decodeCallResult(t, data)
	}

	// 1. browser_open (openPane defaults to true)
	res, rpcErr := call(inURL, inTok, ToolBrowserOpen, map[string]any{"url": "https://example.com"})
	if rpcErr != nil || res.IsError {
		t.Fatalf("browser_open failed: rpcErr=%v res=%+v", rpcErr, res)
	}
	if fb.lastOpenOpts.Profile != "ephemeral" || fb.lastOpenOpts.OpenPane == nil || !*fb.lastOpenOpts.OpenPane {
		t.Fatalf("unexpected open opts: %+v", fb.lastOpenOpts)
	}

	// 2. browser_navigate
	res, rpcErr = call(inURL, inTok, ToolBrowserNavigate, map[string]any{"tabId": "tab-1", "action": "goto", "url": "https://example.com/login"})
	if rpcErr != nil || res.IsError || fb.lastNavOpts.Action != browser.NavGoto {
		t.Fatalf("browser_navigate failed: rpcErr=%v res=%+v opts=%+v", rpcErr, res, fb.lastNavOpts)
	}

	// 3. browser_snapshot (defaults mode="interactive", maxNodes=400)
	res, rpcErr = call(inURL, inTok, ToolBrowserSnapshot, map[string]any{"tabId": "tab-1"})
	if rpcErr != nil || res.IsError || fb.lastSnapOpts.Mode != "interactive" || fb.lastSnapOpts.MaxNodes != 400 {
		t.Fatalf("browser_snapshot failed: rpcErr=%v res=%+v opts=%+v", rpcErr, res, fb.lastSnapOpts)
	}

	// 4. browser_click
	res, rpcErr = call(inURL, inTok, ToolBrowserClick, map[string]any{"tabId": "tab-1", "ref": "@e1", "snapshotEpoch": 2})
	if rpcErr != nil || res.IsError || fb.lastClickOpts.Button != "left" || fb.lastClickOpts.ClickCount != 1 {
		t.Fatalf("browser_click failed: rpcErr=%v res=%+v opts=%+v", rpcErr, res, fb.lastClickOpts)
	}

	// 5. browser_type (defaults clearFirst=true)
	res, rpcErr = call(inURL, inTok, ToolBrowserType, map[string]any{"tabId": "tab-1", "ref": "@e2", "snapshotEpoch": 2, "text": "hello", "submit": true})
	if rpcErr != nil || res.IsError || fb.lastTypeOpts.ClearFirst == nil || !*fb.lastTypeOpts.ClearFirst || !fb.lastTypeOpts.Submit {
		t.Fatalf("browser_type failed: rpcErr=%v res=%+v opts=%+v", rpcErr, res, fb.lastTypeOpts)
	}

	// 6. browser_scroll (defaults direction="down", amountPx=600)
	res, rpcErr = call(inURL, inTok, ToolBrowserScroll, map[string]any{"tabId": "tab-1"})
	if rpcErr != nil || res.IsError || fb.lastScrollOpts.Direction != "down" || fb.lastScrollOpts.AmountPx != 600 {
		t.Fatalf("browser_scroll failed: rpcErr=%v res=%+v opts=%+v", rpcErr, res, fb.lastScrollOpts)
	}

	// 7. browser_screenshot (MUST force ForAgent=true even when maskSecrets=false!)
	res, rpcErr = call(inURL, inTok, ToolBrowserScreenshot, map[string]any{"tabId": "tab-1", "maskSecrets": false})
	if rpcErr != nil || res.IsError {
		t.Fatalf("browser_screenshot failed: rpcErr=%v res=%+v", rpcErr, res)
	}
	if !fb.lastScreenshotOpts.ForAgent || !fb.lastScreenshotOpts.MaskSecrets {
		t.Fatalf("screenshot MUST enforce ForAgent=true and MaskSecrets=true, got %+v", fb.lastScreenshotOpts)
	}
	if len(res.Content) != 2 {
		t.Fatalf("expected 2 content blocks (image + text), got %d", len(res.Content))
	}
	if res.Content[0].Type != "image" || res.Content[0].MimeType != "image/png" {
		t.Fatalf("unexpected image content block: %+v", res.Content[0])
	}
	decodedPNG, err := base64.StdEncoding.DecodeString(res.Content[0].Data)
	if err != nil || !bytes.Equal(decodedPNG, fakePNG) {
		t.Fatalf("decoded image block mismatch: err=%v len=%d", err, len(decodedPNG))
	}
	if res.Content[1].Type != "text" {
		t.Fatalf("expected text metadata block, got %+v", res.Content[1])
	}
	var shotMeta map[string]any
	if err := json.Unmarshal([]byte(res.Content[1].Text), &shotMeta); err != nil {
		t.Fatalf("unmarshal screenshot metadata: %v", err)
	}
	if shotMeta["tabId"] != "tab-1" || shotMeta["width"] != float64(1280) || shotMeta["height"] != float64(800) || shotMeta["maskedRects"] != float64(2) {
		t.Fatalf("unexpected screenshot metadata: %+v", shotMeta)
	}

	// 8. browser_console
	res, rpcErr = call(inURL, inTok, ToolBrowserConsole, map[string]any{"tabId": "tab-1", "level": "warn", "limit": 50})
	if rpcErr != nil || res.IsError || fb.lastConsoleOpts.Level != "warn" || fb.lastConsoleOpts.Limit != 50 {
		t.Fatalf("browser_console failed: rpcErr=%v res=%+v opts=%+v", rpcErr, res, fb.lastConsoleOpts)
	}

	// 9. browser_network
	res, rpcErr = call(inURL, inTok, ToolBrowserNetwork, map[string]any{"tabId": "tab-1", "action": "list"})
	if rpcErr != nil || res.IsError || fb.lastNetworkOpts.Limit != 100 {
		t.Fatalf("browser_network failed: rpcErr=%v res=%+v opts=%+v", rpcErr, res, fb.lastNetworkOpts)
	}

	// 10. browser_eval (defaults isolatedWorld=true)
	res, rpcErr = call(inURL, inTok, ToolBrowserEval, map[string]any{"tabId": "tab-1", "expression": "document.title"})
	if rpcErr != nil || res.IsError || !fb.lastEvalIsolated {
		t.Fatalf("browser_eval failed: rpcErr=%v res=%+v isolated=%v", rpcErr, res, fb.lastEvalIsolated)
	}

	// 11. browser_fill_login (internal caller)
	res, rpcErr = call(inURL, inTok, ToolBrowserFillLogin, map[string]any{
		"tabId": "tab-1", "usernameRef": "@e1", "passwordRef": "@e2", "snapshotEpoch": 2, "submitRef": "@e3",
	})
	if rpcErr != nil || res.IsError || fb.lastFillLoginCall.caller != "thread-browser" {
		t.Fatalf("browser_fill_login failed: rpcErr=%v res=%+v call=%+v", rpcErr, res, fb.lastFillLoginCall)
	}

	// 12. browser_fill_auth_code (external caller gets CallerExternalMCP)
	res, rpcErr = call(extURL, extTok, ToolBrowserFillAuthCode, map[string]any{
		"tabId": "tab-1", "codeRef": "@e4", "snapshotEpoch": 2, "minRemainingSeconds": 5,
	})
	if rpcErr != nil || res.IsError || fb.lastFillAuthCall.caller != CallerExternalMCP || fb.lastFillAuthCall.opts.MinRemainingSeconds != 5 {
		t.Fatalf("browser_fill_auth_code failed: rpcErr=%v res=%+v call=%+v", rpcErr, res, fb.lastFillAuthCall)
	}

	// ERR_STALE_SNAPSHOT surfacing.
	fb.clickErr = browser.ErrStaleSnapshot
	res, rpcErr = call(inURL, inTok, ToolBrowserClick, map[string]any{"tabId": "tab-1", "ref": "@e1", "snapshotEpoch": 1})
	if rpcErr != nil || !res.IsError || !strings.Contains(res.Content[0].Text, "ERR_STALE_SNAPSHOT") {
		t.Fatalf("expected ERR_STALE_SNAPSHOT result, got rpcErr=%v res=%+v", rpcErr, res)
	}
	fb.clickErr = nil

	// ErrHumanRequired surfacing (error path).
	fb.navErr = fmt.Errorf("%w: cloudflare_turnstile", browser.ErrHumanRequired)
	res, rpcErr = call(inURL, inTok, ToolBrowserNavigate, map[string]any{"tabId": "tab-1", "action": "goto", "url": "https://example.com"})
	if rpcErr != nil || !res.IsError || !strings.Contains(res.Content[0].Text, `"status":"human_required"`) || !strings.Contains(res.Content[0].Text, "Resume Agent") {
		t.Fatalf("expected human_required error result, got rpcErr=%v res=%+v", rpcErr, res)
	}
	fb.navErr = nil

	// NavigateResult{Status: "human_required"} surfacing (result path from browser.Manager).
	fb.navRes = browser.NavigateResult{TabID: "tab-1", Status: "human_required", HumanChallenge: "recaptcha_v2"}
	res, rpcErr = call(inURL, inTok, ToolBrowserNavigate, map[string]any{"tabId": "tab-1", "action": "goto", "url": "https://example.com"})
	if rpcErr != nil || !res.IsError || !strings.Contains(res.Content[0].Text, `"status":"human_required"`) || !strings.Contains(res.Content[0].Text, "recaptcha_v2") {
		t.Fatalf("expected human_required navigate result, got rpcErr=%v res=%+v", rpcErr, res)
	}

	// SnapshotResult{HumanRequired: true} surfacing.
	fb.snapRes = browser.SnapshotResult{TabID: "tab-1", HumanRequired: true, HumanReason: "hcaptcha"}
	res, rpcErr = call(inURL, inTok, ToolBrowserSnapshot, map[string]any{"tabId": "tab-1"})
	if rpcErr != nil || !res.IsError || !strings.Contains(res.Content[0].Text, `"status":"human_required"`) || !strings.Contains(res.Content[0].Text, "hcaptcha") {
		t.Fatalf("expected human_required snapshot result, got rpcErr=%v res=%+v", rpcErr, res)
	}

	// Strict validation failures (including url injection into fill tools!).
	invalidCalls := []map[string]any{
		{"name": ToolBrowserOpen, "arguments": map[string]any{"profile": "invalid"}},
		{"name": ToolBrowserOpen, "arguments": map[string]any{"unknown": true}},
		{"name": ToolBrowserNavigate, "arguments": map[string]any{"tabId": "tab-1", "action": "goto"}},
		{"name": ToolBrowserNavigate, "arguments": map[string]any{"tabId": "tab-1", "action": "bogus"}},
		{"name": ToolBrowserSnapshot, "arguments": map[string]any{"tabId": "tab-1", "mode": "html"}},
		{"name": ToolBrowserClick, "arguments": map[string]any{"tabId": "tab-1", "ref": "@e1"}}, // missing snapshotEpoch
		{"name": ToolBrowserType, "arguments": map[string]any{"tabId": "tab-1", "ref": "@e1", "text": "x"}},
		{"name": ToolBrowserScroll, "arguments": map[string]any{"tabId": "tab-1", "direction": "diagonal"}},
		{"name": ToolBrowserConsole, "arguments": map[string]any{"tabId": "tab-1", "level": "debug"}},
		{"name": ToolBrowserNetwork, "arguments": map[string]any{"tabId": "tab-1", "action": "detail"}}, // missing requestId
		{"name": ToolBrowserEval, "arguments": map[string]any{"tabId": "tab-1"}},
		{"name": ToolBrowserFillLogin, "arguments": map[string]any{"tabId": "tab-1", "usernameRef": "@e1", "passwordRef": "@e2", "snapshotEpoch": 1, "url": "https://github.com"}},
		{"name": ToolBrowserFillAuthCode, "arguments": map[string]any{"tabId": "tab-1", "codeRef": "@e4", "snapshotEpoch": 1, "url": "https://github.com"}},
		{"name": "unknown_tool", "arguments": map[string]any{}},
	}
	for i, params := range invalidCalls {
		_, data := postRPC(t, inURL, inTok, map[string]any{"jsonrpc": "2.0", "id": 100 + i, "method": "tools/call", "params": params})
		_, rpcErr := decodeCallResult(t, data)
		if rpcErr == nil || rpcErr.Code != codeInvalidParams {
			t.Fatalf("case %d (%v): want codeInvalidParams, got %+v", i, params["name"], rpcErr)
		}
	}
}

func TestEndToEndZeroLeakWithRealManager(t *testing.T) {
	st, err := vault.NewStore("", vault.NewMemoryKeyProvider())
	if err != nil {
		t.Fatalf("vault.NewStore: %v", err)
	}
	totpSeed := "JBSWY3DPEHPK3PXP"
	authSum, err := st.Upsert(vault.CredentialInput{
		Name:    "GitHub 2FA",
		Kind:    vault.KindAuthCode,
		Domains: []string{"github.com"},
		Seed:    totpSeed,
		Digits:  6,
		Period:  30,
	})
	if err != nil {
		t.Fatalf("upsert auth_code: %v", err)
	}
	secretPW := "McpZ3roL3ak!Pass#99"
	if _, err := st.Upsert(vault.CredentialInput{
		Name:             "GitHub Login",
		Kind:             vault.KindPassword,
		Domains:          []string{"github.com"},
		Username:         "octocat@example.com",
		Password:         secretPW,
		LinkedAuthCodeID: authSum.ID,
		AllowAgentRead:   false, // blind autofill MUST still work
	}); err != nil {
		t.Fatalf("upsert password: %v", err)
	}

	mock := browser.NewMockEngineDriver()
	var submitted map[uint64]string
	mock.RegisterPage(browser.MockPage{
		URL:   "https://github.com/login",
		Title: "Sign in to GitHub",
		Nodes: []browser.RawDOMNode{
			{BackendNodeID: 10, Tag: "input", InputType: "email", Name: "login", Autocomplete: "username", Visible: true, Rect: browser.Rect{X: 20, Y: 20, Width: 200, Height: 30}},
			{BackendNodeID: 11, Tag: "input", InputType: "password", Name: "password", Autocomplete: "current-password", Visible: true, Rect: browser.Rect{X: 20, Y: 70, Width: 200, Height: 30}},
			{BackendNodeID: 12, Tag: "button", Label: "Sign in", Visible: true, Rect: browser.Rect{X: 20, Y: 120, Width: 100, Height: 30}},
			{BackendNodeID: 13, Tag: "input", InputType: "text", Name: "otp", Autocomplete: "one-time-code", Visible: true, Rect: browser.Rect{X: 20, Y: 170, Width: 120, Height: 30}},
		},
		OnSubmit: func(_ string, vals map[uint64]string) {
			submitted = vals
		},
		OnEval: func(_, _ string, _ bool) browser.EvalOutcome {
			return browser.EvalOutcome{
				Value: "raw=" + secretPW + "&url=" + url.QueryEscape(secretPW) + "&b64=" + base64.StdEncoding.EncodeToString([]byte(secretPW)),
				Type:  "string",
			}
		},
	})

	mgr := browser.NewManager(browser.ManagerConfig{
		Vault:  st,
		Driver: mock,
	})
	defer func() { _ = mgr.Close() }()

	srv, err := Start(mgr, Options{InternalEnabled: true})
	if err != nil {
		t.Fatalf("browsermcp.Start: %v", err)
	}
	defer func() { _ = srv.Close() }()

	endpoint, tok, err := srv.IssueThreadToken("adv-thread")
	if err != nil {
		t.Fatalf("IssueThreadToken: %v", err)
	}

	call := func(name string, args map[string]any) (callToolResult, []byte, *rpcError) {
		_, raw := postRPC(t, endpoint, tok, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": args},
		})
		res, rpcErr := decodeCallResult(t, raw)
		return res, raw, rpcErr
	}

	assertNoLeak := func(label string, raw []byte) {
		t.Helper()
		s := string(raw)
		for _, forbidden := range []string{
			secretPW,
			url.QueryEscape(secretPW),
			base64.StdEncoding.EncodeToString([]byte(secretPW)),
			base64.RawStdEncoding.EncodeToString([]byte(secretPW)),
			totpSeed,
		} {
			if strings.Contains(s, forbidden) {
				t.Fatalf("%s LEAKED forbidden value %q in MCP response: %s", label, forbidden, s)
			}
		}
	}

	// Open tab and navigate.
	openRes, raw, rpcErr := call(ToolBrowserOpen, map[string]any{"url": "https://github.com/login"})
	if rpcErr != nil || openRes.IsError {
		t.Fatalf("browser_open failed: rpcErr=%v res=%+v", rpcErr, openRes)
	}
	assertNoLeak("browser_open", raw)
	tabInfo := openRes.StructuredContent.(map[string]any)
	tabID := tabInfo["tabId"].(string)

	// Snapshot to get @eN refs and epoch.
	snapRes, raw, rpcErr := call(ToolBrowserSnapshot, map[string]any{"tabId": tabID})
	if rpcErr != nil || snapRes.IsError {
		t.Fatalf("browser_snapshot failed: rpcErr=%v res=%+v", rpcErr, snapRes)
	}
	assertNoLeak("browser_snapshot_before", raw)
	var snap browser.SnapshotResult
	if err := json.Unmarshal([]byte(snapRes.Content[0].Text), &snap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	var userRef, passRef, btnRef, otpRef string
	for _, r := range snap.Refs {
		switch r.Name {
		case "login":
			userRef = r.Ref
		case "password":
			passRef = r.Ref
		case "otp":
			otpRef = r.Ref
		default:
			if r.Tag == "button" {
				btnRef = r.Ref
			}
		}
	}
	if userRef == "" || passRef == "" || btnRef == "" || otpRef == "" {
		t.Fatalf("missing expected refs in snapshot: %+v", snap.Refs)
	}

	// Reject agent-supplied url in browser_fill_login.
	_, _, rpcErr = call(ToolBrowserFillLogin, map[string]any{
		"tabId": tabID, "usernameRef": userRef, "passwordRef": passRef,
		"snapshotEpoch": snap.SnapshotEpoch, "url": "https://evil.example.com",
	})
	if rpcErr == nil || rpcErr.Code != codeInvalidParams {
		t.Fatalf("expected url arg rejection in browser_fill_login, got %+v", rpcErr)
	}

	// Stale snapshotEpoch rejected with ERR_STALE_SNAPSHOT.
	staleRes, _, rpcErr := call(ToolBrowserClick, map[string]any{
		"tabId": tabID, "ref": btnRef, "snapshotEpoch": snap.SnapshotEpoch + 99,
	})
	if rpcErr != nil || !staleRes.IsError || !strings.Contains(staleRes.Content[0].Text, "ERR_STALE_SNAPSHOT") {
		t.Fatalf("expected ERR_STALE_SNAPSHOT, got rpcErr=%v res=%+v", rpcErr, staleRes)
	}

	// Blind fill login + submit!
	fillRes, raw, rpcErr := call(ToolBrowserFillLogin, map[string]any{
		"tabId": tabID, "usernameRef": userRef, "passwordRef": passRef,
		"snapshotEpoch": snap.SnapshotEpoch, "submitRef": btnRef,
	})
	if rpcErr != nil || fillRes.IsError {
		t.Fatalf("browser_fill_login failed: rpcErr=%v res=%+v", rpcErr, fillRes)
	}
	assertNoLeak("browser_fill_login", raw)
	if submitted[10] != "octocat@example.com" || submitted[11] != secretPW {
		t.Fatalf("real credentials not delivered to form submit: %+v", submitted)
	}

	// Blind fill 2FA auth code (never leaks seed or code!).
	tBefore := time.Now()
	authRes, raw, rpcErr := call(ToolBrowserFillAuthCode, map[string]any{
		"tabId": tabID, "codeRef": otpRef, "snapshotEpoch": snap.SnapshotEpoch, "submitRef": btnRef,
	})
	tAfter := time.Now()
	if rpcErr != nil || authRes.IsError {
		t.Fatalf("browser_fill_auth_code failed: rpcErr=%v res=%+v", rpcErr, authRes)
	}
	expectedBefore, _, err := vault.GenerateTOTP(totpSeed, 6, 30, "SHA1", tBefore)
	if err != nil {
		t.Fatalf("GenerateTOTP(before): %v", err)
	}
	expectedAfter, _, err := vault.GenerateTOTP(totpSeed, 6, 30, "SHA1", tAfter)
	if err != nil {
		t.Fatalf("GenerateTOTP(after): %v", err)
	}
	assertNoLeak("browser_fill_auth_code", raw)
	if strings.Contains(string(raw), expectedBefore) || strings.Contains(string(raw), expectedAfter) {
		t.Fatalf("browser_fill_auth_code LEAKED generated TOTP code (%q/%q) in MCP response: %s", expectedBefore, expectedAfter, string(raw))
	}
	if submitted[13] != expectedBefore && submitted[13] != expectedAfter {
		t.Fatalf("TOTP code not delivered on submit: got %q want %q or %q", submitted[13], expectedBefore, expectedAfter)
	}

	// Hostile page flips password input type to "text" ("show password")!
	mock.FlipInputType(tabID, 11, "text")

	// Snapshot after flip MUST still redact tainted field!
	snapAfter, raw, rpcErr := call(ToolBrowserSnapshot, map[string]any{"tabId": tabID})
	if rpcErr != nil || snapAfter.IsError {
		t.Fatalf("browser_snapshot after flip failed: rpcErr=%v res=%+v", rpcErr, snapAfter)
	}
	assertNoLeak("browser_snapshot_after_flip", raw)
	if !strings.Contains(snapAfter.Content[0].Text, "[REDACTED:vault]") {
		t.Fatalf("expected [REDACTED:vault] after type=text flip, got %s", snapAfter.Content[0].Text)
	}

	// Hostile eval trying raw + url + base64 exfiltration MUST be scrubbed!
	evalRes, raw, rpcErr := call(ToolBrowserEval, map[string]any{"tabId": tabID, "expression": "document.querySelector('[name=password]').value"})
	if rpcErr != nil || evalRes.IsError {
		t.Fatalf("browser_eval failed: rpcErr=%v res=%+v", rpcErr, evalRes)
	}
	assertNoLeak("browser_eval", raw)

	// Hostile console & network logs MUST be scrubbed!
	mock.EmitEvent(browser.EngineEvent{
		Kind:  "console",
		TabID: tabID,
		Level: "error",
		Text:  "pw=" + secretPW + " b64=" + base64.StdEncoding.EncodeToString([]byte(secretPW)),
	})
	mock.EmitEvent(browser.EngineEvent{
		Kind:      "network_request",
		TabID:     tabID,
		RequestID: "req-leak",
		Method:    "POST",
		URL:       "https://github.com/session?p=" + url.QueryEscape(secretPW),
		Body:      "password=" + secretPW,
	})
	time.Sleep(50 * time.Millisecond)

	_, raw, rpcErr = call(ToolBrowserConsole, map[string]any{"tabId": tabID})
	if rpcErr != nil {
		t.Fatalf("browser_console failed: %v", rpcErr)
	}
	assertNoLeak("browser_console", raw)

	_, raw, rpcErr = call(ToolBrowserNetwork, map[string]any{"tabId": tabID, "action": "detail", "requestId": "req-leak"})
	if rpcErr != nil {
		t.Fatalf("browser_network detail failed: %v", rpcErr)
	}
	assertNoLeak("browser_network", raw)

	// Screenshot with maskSecrets=false MUST still return masked PNG image block!
	shotRes, raw, rpcErr := call(ToolBrowserScreenshot, map[string]any{"tabId": tabID, "maskSecrets": false})
	if rpcErr != nil || shotRes.IsError {
		t.Fatalf("browser_screenshot failed: rpcErr=%v res=%+v", rpcErr, shotRes)
	}
	assertNoLeak("browser_screenshot", raw)
	if len(shotRes.Content) != 2 || shotRes.Content[0].Type != "image" || shotRes.Content[0].MimeType != "image/png" {
		t.Fatalf("expected image+text screenshot blocks, got %+v", shotRes.Content)
	}
	pngBytes, err := base64.StdEncoding.DecodeString(shotRes.Content[0].Data)
	if err != nil {
		t.Fatalf("decode screenshot base64: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("decode screenshot PNG: %v", err)
	}
	// Verify center of password rect (x=20..220, y=70..100) is masked opaque #111318 (17, 19, 24).
	r, g, b, _ := img.At(120, 85).RGBA()
	if uint8(r>>8) != 0x11 || uint8(g>>8) != 0x13 || uint8(b>>8) != 0x18 {
		t.Fatalf("expected masked pixel #111318 inside password rect, got #%02x%02x%02x", uint8(r>>8), uint8(g>>8), uint8(b>>8))
	}
	var shotMeta map[string]any
	if err := json.Unmarshal([]byte(shotRes.Content[1].Text), &shotMeta); err != nil {
		t.Fatalf("unmarshal screenshot meta: %v", err)
	}
	if int(shotMeta["maskedRects"].(float64)) < 1 {
		t.Fatalf("expected maskedRects >= 1, got %+v", shotMeta)
	}
}
