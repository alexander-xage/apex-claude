package shell

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"apex/app/internal/acp"
	"apex/app/internal/acp/acptest"
	"apex/app/internal/browser"
	"apex/app/internal/browsermcp"
	"apex/app/internal/vault"
)

func callBrowserMCP(t *testing.T, url, token string, body map[string]any) (int, []byte) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("http post: %v", err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func newTestBrowserManager(t *testing.T, stateDir string, vm *VaultManager, driver browser.EngineDriver, em Emitter) *BrowserManager {
	t.Helper()
	bm, err := NewBrowserManagerWithDriver(stateDir, vm, driver, em)
	if err != nil {
		t.Fatalf("NewBrowserManagerWithDriver: %v", err)
	}
	t.Cleanup(bm.Shutdown)
	return bm
}

func TestVaultManagerStoreGetter(t *testing.T) {
	var nilVM *VaultManager
	if nilVM.Store() != nil {
		t.Fatal("nil VaultManager.Store() must return nil")
	}
	vm, store := newTestVaultManager(t, t.TempDir(), nil)
	if vm.Store() != store {
		t.Fatal("VaultManager.Store() did not return underlying *vault.Store")
	}
}

func TestBrowserMCPConfigPersistenceSeedRedactionAndRotation(t *testing.T) {
	dir := t.TempDir()
	em := &fakeEmitter{}

	// Seed legacy toggles in vault_mcp.json before browser_mcp.json exists.
	vm, _ := newTestVaultManager(t, dir, em)
	if _, err := vm.UpdateVaultMCPConfig(VaultMCPConfig{
		InternalEnabled:        true,
		ExternalEnabled:        false,
		ExternalPort:           freeLocalPort(t),
		BrowserInternalEnabled: true,
		BrowserExternalEnabled: false,
	}); err != nil {
		t.Fatalf("UpdateVaultMCPConfig seed: %v", err)
	}

	driver := browser.NewMockEngineDriver()
	bm := newTestBrowserManager(t, dir, vm, driver, em)
	svc := NewBrowserService(bm)

	// Initial state seeded from vault_mcp.json when browser_mcp.json does not exist yet.
	st := svc.GetBrowserMCPStatus()
	if !st.InternalEnabled || st.InternalURL == "" {
		t.Fatalf("expected InternalEnabled seeded true from vault_mcp.json, got %+v", st)
	}
	if st.ExternalEnabled || st.ExternalRunning || st.ExternalPort != browsermcp.DefaultExternalPort {
		t.Fatalf("unexpected external defaults: %+v", st)
	}
	if st.Engine != "auto" || st.ActiveEngine != "mock" {
		t.Fatalf("unexpected engine status: %+v", st)
	}

	// Reject invalid port and unsupported engine.
	if _, err := svc.UpdateBrowserMCPConfig(BrowserMCPConfig{
		InternalEnabled: true,
		ExternalEnabled: true,
		ExternalPort:    80,
		Engine:          "auto",
	}); err == nil {
		t.Fatal("expected error for port 80")
	}
	if _, err := svc.UpdateBrowserMCPConfig(BrowserMCPConfig{
		InternalEnabled: true,
		ExternalEnabled: false,
		ExternalPort:    browsermcp.DefaultExternalPort,
		Engine:          "webkit",
	}); err == nil {
		t.Fatal("expected error for unsupported engine")
	}

	// Legacy "servo" engine upgrades silently to "auto".
	st, err := svc.UpdateBrowserMCPConfig(BrowserMCPConfig{
		InternalEnabled: true,
		ExternalEnabled: false,
		ExternalPort:    browsermcp.DefaultExternalPort,
		Engine:          "servo",
	})
	if err != nil {
		t.Fatalf("UpdateBrowserMCPConfig legacy servo: %v", err)
	}
	if st.Engine != "auto" {
		t.Fatalf("legacy servo engine = %q, want auto", st.Engine)
	}

	// Explicit "chromium" engine is accepted and preserved, and status mirrors ChromiumBinary.
	st, err = svc.UpdateBrowserMCPConfig(BrowserMCPConfig{
		InternalEnabled: true,
		ExternalEnabled: false,
		ExternalPort:    browsermcp.DefaultExternalPort,
		Engine:          "chromium",
	})
	if err != nil {
		t.Fatalf("UpdateBrowserMCPConfig chromium: %v", err)
	}
	if st.Engine != "chromium" {
		t.Fatalf("chromium engine = %q, want chromium", st.Engine)
	}
	if engSt := svc.GetBrowserStatus(); st.ChromiumBinary != engSt.ChromiumBinary || st.GeckoBinary != engSt.GeckoBinary {
		t.Fatalf("status binaries mismatch: mcp=%+v browser=%+v", st, engSt)
	}

	// Enable external MCP on a free port with gecko fallback override.
	port := freeLocalPort(t)
	st, err = svc.UpdateBrowserMCPConfig(BrowserMCPConfig{
		InternalEnabled:  true,
		ExternalEnabled:  true,
		ExternalPort:     port,
		Engine:           "gecko",
		CustomBinaryPath: "/opt/custom/firefox",
	})
	if err != nil {
		t.Fatalf("UpdateBrowserMCPConfig enable external: %v", err)
	}
	if !st.ExternalRunning || !strings.HasPrefix(st.ExternalURL, "http://127.0.0.1:") || !browsermcp.IsValidToken(st.ExternalToken) {
		t.Fatalf("unexpected enabled browser MCP status: %+v", st)
	}
	if st.Engine != "gecko" || st.CustomBinaryPath != "/opt/custom/firefox" {
		t.Fatalf("engine config not preserved: %+v", st)
	}
	firstTok := st.ExternalToken

	// EventBrowserConfigChanged MUST strip ExternalToken.
	ev, ok := em.last(EventBrowserConfigChanged)
	if !ok {
		t.Fatalf("expected %s event", EventBrowserConfigChanged)
	}
	bcast, ok := ev.payload.(BrowserMCPStatus)
	if !ok || bcast.ExternalToken != "" || !bcast.ExternalRunning || bcast.ExternalPort != port {
		t.Fatalf("EventBrowserConfigChanged must strip ExternalToken and keep running status: %#v", ev.payload)
	}

	// browser_mcp.json exists with strict 0600 permissions (on Unix).
	cfgPath := filepath.Join(dir, browserMCPConfigFileName)
	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat browser_mcp.json: %v", err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("browser_mcp.json mode = %v, want regular file", info.Mode())
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("browser_mcp.json perm = %o, want 0600", perm)
		}
	}

	// External token authenticates against live external browser MCP listener.
	code, _ := callBrowserMCP(t, st.ExternalURL, firstTok, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"})
	if code != http.StatusOK {
		t.Fatalf("external browser ping with firstTok = %d, want 200", code)
	}

	// RotateBrowserExternalToken invalidates old token immediately and redacts broadcast.
	rot, err := svc.RotateBrowserExternalToken()
	if err != nil {
		t.Fatalf("RotateBrowserExternalToken: %v", err)
	}
	if rot.ExternalToken == firstTok || !browsermcp.IsValidToken(rot.ExternalToken) {
		t.Fatalf("unexpected rotated browser token")
	}
	code, _ = callBrowserMCP(t, rot.ExternalURL, firstTok, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "ping"})
	if code != http.StatusUnauthorized {
		t.Fatalf("old browser token after rotate = %d, want 401", code)
	}
	code, _ = callBrowserMCP(t, rot.ExternalURL, rot.ExternalToken, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "ping"})
	if code != http.StatusOK {
		t.Fatalf("new browser token after rotate = %d, want 200", code)
	}
	ev, _ = em.last(EventBrowserConfigChanged)
	if ev.payload.(BrowserMCPStatus).ExternalToken != "" {
		t.Fatal("EventBrowserConfigChanged after rotate leaked ExternalToken")
	}

	// Restart reloads browser_mcp.json (taking precedence over vault_mcp.json) + rotated token + external listener.
	bm.Shutdown()
	bm2 := newTestBrowserManager(t, dir, vm, browser.NewMockEngineDriver(), em)
	st2 := bm2.GetBrowserMCPStatus()
	if !st2.ExternalRunning || st2.ExternalToken != rot.ExternalToken || st2.Engine != "gecko" || st2.CustomBinaryPath != "/opt/custom/firefox" {
		t.Fatalf("restarted browser status mismatch: %+v", st2)
	}

	// Disabling internal stops MCPServerForThread.
	if _, err := bm2.UpdateBrowserMCPConfig(BrowserMCPConfig{
		InternalEnabled: false,
		ExternalEnabled: false,
		ExternalPort:    port,
		Engine:          "auto",
	}); err != nil {
		t.Fatalf("disable both: %v", err)
	}
	if _, ok := bm2.MCPServerForThread("t-1"); ok {
		t.Fatal("expected MCPServerForThread to return false when InternalEnabled == false")
	}

	// Pre-existing legacy browser_mcp.json with engine="servo" loads cleanly as "auto".
	legacyDir := t.TempDir()
	legacyRaw := `{"version":1,"config":{"internalEnabled":true,"externalEnabled":false,"externalPort":18791,"engine":"servo"}}`
	if err := os.WriteFile(filepath.Join(legacyDir, browserMCPConfigFileName), []byte(legacyRaw), 0o600); err != nil {
		t.Fatalf("write legacy browser_mcp.json: %v", err)
	}
	bmLegacy := newTestBrowserManager(t, legacyDir, nil, browser.NewMockEngineDriver(), em)
	stLegacy := bmLegacy.GetBrowserMCPStatus()
	if stLegacy.Engine != "auto" || !stLegacy.InternalEnabled {
		t.Fatalf("legacy browser_mcp.json upgrade mismatch: %+v", stLegacy)
	}
}

func TestBrowserMCPThreadTokenLifecycleAndSessionInjection(t *testing.T) {
	dir := t.TempDir()
	em := &fakeEmitter{}
	driver := browser.NewMockEngineDriver()
	bm := newTestBrowserManager(t, dir, nil, driver, em)

	// Disabled by default -> MCPServerForThread returns false.
	if _, ok := bm.MCPServerForThread("t-disabled"); ok {
		t.Fatal("expected MCPServerForThread false when internalEnabled == false")
	}

	// Enable internal MCP.
	if _, err := bm.UpdateBrowserMCPConfig(BrowserMCPConfig{
		InternalEnabled: true,
		ExternalEnabled: false,
		ExternalPort:    browsermcp.DefaultExternalPort,
		Engine:          "auto",
	}); err != nil {
		t.Fatalf("enable internal: %v", err)
	}

	desc, ok := bm.MCPServerForThread("t-browser-1")
	if !ok || desc.Name != browsermcp.ServerName || desc.Type != "http" || len(desc.Headers) != 1 {
		t.Fatalf("unexpected MCPServerForThread: ok=%v desc=%+v", ok, desc)
	}
	tok := strings.TrimPrefix(desc.Headers[0].Value, "Bearer ")

	// Verify token works and triggers browser:open via browser_open tool call.
	driver.RegisterPage(browser.MockPage{
		URL:   "https://example.com/",
		Title: "Example Home",
	})
	code, body := callBrowserMCP(t, desc.URL, tok, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name": browsermcp.ToolBrowserOpen,
			"arguments": map[string]any{
				"url": "https://example.com/",
			},
		},
	})
	if code != http.StatusOK {
		t.Fatalf("browser_open http status = %d body=%s", code, string(body))
	}
	openEv, ok := em.last(EventBrowserOpen)
	if !ok {
		t.Fatalf("expected %s event from MCP browser_open", EventBrowserOpen)
	}
	if oe, ok := openEv.payload.(browser.OpenPaneEvent); !ok || oe.URL != "https://example.com/" || oe.Title != "Example Home" {
		t.Fatalf("unexpected EventBrowserOpen payload: %#v", openEv.payload)
	}

	// RevokeThread invalidates token immediately.
	bm.RevokeThread("t-browser-1")
	code, _ = callBrowserMCP(t, desc.URL, tok, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "ping"})
	if code != http.StatusUnauthorized {
		t.Fatalf("revoked thread browser token status = %d, want 401", code)
	}

	// End-to-end SessionManager wiring: ACP thread receives "apexcode-browser" when internalEnabled == true,
	// and its token is revoked on StopThread.
	repoDir := initGitRepo(t, false)
	sm, _, _, rec := newCP5Env(t, repoDir)
	sm.SetBrowserManager(bm)

	th := createThread(t, sm, CreateThreadRequest{WorkspaceID: "w1", Harness: "fake", Title: "BrowserAgent"})
	waitThreadState(t, sm, th.ThreadID, StateIdle)

	if err := sm.SendPrompt(th.ThreadID, acptest.PromptInspectMCP); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, sm, &rec.recorder, th.ThreadID, 1)
	snap, err := sm.Snapshot(th.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	var injected []acp.McpServer
	if err := json.Unmarshal([]byte(lastAgentChunk(snap)), &injected); err != nil {
		t.Fatalf("unmarshal injected mcpServers %q: %v", lastAgentChunk(snap), err)
	}
	var browserSrv *acp.McpServer
	for i := range injected {
		if injected[i].Name == browsermcp.ServerName {
			browserSrv = &injected[i]
			break
		}
	}
	if browserSrv == nil || browserSrv.Type != "http" || len(browserSrv.Headers) != 1 {
		t.Fatalf("expected %q injected into ACP session, got %+v", browsermcp.ServerName, injected)
	}
	threadTok := strings.TrimPrefix(browserSrv.Headers[0].Value, "Bearer ")
	code, _ = callBrowserMCP(t, browserSrv.URL, threadTok, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "ping"})
	if code != http.StatusOK {
		t.Fatalf("live ACP thread browser token status = %d, want 200", code)
	}

	// StopThread revokes the thread's browser MCP token.
	if err := sm.StopThread(th.ThreadID); err != nil {
		t.Fatal(err)
	}
	waitThreadState(t, sm, th.ThreadID, StateStopped)
	code, _ = callBrowserMCP(t, browserSrv.URL, threadTok, map[string]any{"jsonrpc": "2.0", "id": 4, "method": "ping"})
	if code != http.StatusUnauthorized {
		t.Fatalf("browser token after StopThread = %d, want 401", code)
	}
}

func TestBrowserServiceEndToEndRPCsAndEvents(t *testing.T) {
	dir := t.TempDir()
	em := &fakeEmitter{}
	vm, _ := newTestVaultManager(t, dir, em)

	// Store password (AllowAgentRead=false) + linked TOTP auth_code in Vault for login.example.com.
	authSum, err := vm.SaveCredential(vault.CredentialInput{
		Name:      "Example2FA",
		Kind:      vault.KindAuthCode,
		Issuer:    "Example",
		Account:   "alice@example.com",
		Domains:   []string{"login.example.com"},
		Seed:      "JBSWY3DPEHPK3PXP",
		Digits:    6,
		Period:    30,
		Algorithm: "SHA1",
	})
	if err != nil {
		t.Fatalf("SaveCredential auth_code: %v", err)
	}
	pwSum, err := vm.SaveCredential(vault.CredentialInput{
		Name:             "ExampleLogin",
		Kind:             vault.KindPassword,
		Domains:          []string{"login.example.com"},
		Username:         "alice@example.com",
		Password:         "SuperSecretUI_Pass!99",
		LinkedAuthCodeID: authSum.ID,
		AllowAgentRead:   false,
	})
	if err != nil {
		t.Fatalf("SaveCredential password: %v", err)
	}

	driver := browser.NewMockEngineDriver()
	driver.RegisterPage(browser.MockPage{
		URL:   "https://login.example.com/signin",
		Title: "Example Sign In",
		Nodes: []browser.RawDOMNode{
			{
				BackendNodeID: 10,
				Tag:           "input",
				Role:          "textbox",
				Name:          "username",
				InputType:     "email",
				Visible:       true,
				Interactive:   true,
				Rect:          browser.Rect{X: 10, Y: 10, Width: 200, Height: 30},
			},
			{
				BackendNodeID: 11,
				Tag:           "input",
				Role:          "textbox",
				Name:          "password",
				InputType:     "password",
				Visible:       true,
				Interactive:   true,
				Rect:          browser.Rect{X: 10, Y: 50, Width: 200, Height: 30},
			},
			{
				BackendNodeID: 12,
				Tag:           "input",
				Role:          "textbox",
				Name:          "totp",
				Autocomplete:  "one-time-code",
				InputType:     "text",
				Visible:       true,
				Interactive:   true,
				Rect:          browser.Rect{X: 10, Y: 90, Width: 200, Height: 30},
			},
		},
	})
	driver.RegisterPage(browser.MockPage{
		URL:          "https://login.example.com/challenge",
		Title:        "Verify Human",
		HasTurnstile: true,
	})

	bm := newTestBrowserManager(t, dir, vm, driver, em)
	svc := NewBrowserService(bm)

	// GetBrowserStatus.
	engSt := svc.GetBrowserStatus()
	if engSt.ActiveEngine != "mock" || engSt.OpenTabs != 0 {
		t.Fatalf("initial GetBrowserStatus = %+v", engSt)
	}

	// OpenTab (UI RPC).
	tab, err := svc.OpenTab("https://login.example.com/signin", "ephemeral")
	if err != nil {
		t.Fatalf("OpenTab: %v", err)
	}
	if tab.TabID == "" || tab.CommittedURL != "https://login.example.com/signin" || tab.Title != "Example Sign In" {
		t.Fatalf("unexpected OpenTab info: %+v", tab)
	}

	// ListTabs & EventBrowserChanged.
	tabs := svc.ListTabs()
	if len(tabs) != 1 || tabs[0].TabID != tab.TabID {
		t.Fatalf("ListTabs = %+v", tabs)
	}
	if ev, ok := em.last(EventBrowserChanged); !ok {
		t.Fatalf("expected %s event", EventBrowserChanged)
	} else if evTabs, ok := ev.payload.([]browser.TabInfo); !ok || len(evTabs) != 1 {
		t.Fatalf("unexpected EventBrowserChanged payload: %#v", ev.payload)
	}

	// GetSnapshot.
	snap, err := svc.GetSnapshot(tab.TabID, "interactive")
	if err != nil {
		t.Fatalf("GetSnapshot: %v", err)
	}
	if len(snap.Refs) < 3 {
		t.Fatalf("expected >= 3 refs, got %+v", snap.Refs)
	}

	// FillVaultLoginUI & FillVaultAuthCodeUI (blind autofill wired through VaultManager.Store()).
	loginRes, err := svc.FillVaultLoginUI(tab.TabID, pwSum.ID)
	if err != nil {
		t.Fatalf("FillVaultLoginUI: %v", err)
	}
	if !loginRes.Filled || loginRes.CredentialID != pwSum.ID || loginRes.MatchedDomain != "login.example.com" {
		t.Fatalf("unexpected FillVaultLoginUI result: %+v", loginRes)
	}
	authRes, err := svc.FillVaultAuthCodeUI(tab.TabID, authSum.ID)
	if err != nil {
		t.Fatalf("FillVaultAuthCodeUI: %v", err)
	}
	if !authRes.Filled || authRes.CredentialID != authSum.ID || authRes.ExpiresInSeconds < 1 {
		t.Fatalf("unexpected FillVaultAuthCodeUI result: %+v", authRes)
	}

	// Inject console & network events through MockEngineDriver and verify GetConsole / GetNetwork scrub secrets.
	driver.EmitEvent(browser.EngineEvent{
		Kind:  "console",
		TabID: tab.TabID,
		Level: "info",
		Text:  "loaded page with SuperSecretUI_Pass!99",
	})
	driver.EmitEvent(browser.EngineEvent{
		Kind:      "network_request",
		TabID:     tab.TabID,
		RequestID: "req-1",
		Method:    "POST",
		URL:       "https://login.example.com/api/session",
	})
	driver.EmitEvent(browser.EngineEvent{
		Kind:        "network_response",
		TabID:       tab.TabID,
		RequestID:   "req-1",
		Method:      "POST",
		URL:         "https://login.example.com/api/session",
		Status:      200,
		ContentType: "application/json",
	})

	deadline := time.Now().Add(2 * time.Second)
	var consoleEntries []browser.ConsoleEntry
	var networkEntries []browser.NetworkEntry
	for time.Now().Before(deadline) {
		consoleEntries, err = svc.GetConsole(tab.TabID, 50)
		if err != nil {
			t.Fatalf("GetConsole: %v", err)
		}
		networkEntries, err = svc.GetNetwork(tab.TabID, 50)
		if err != nil {
			t.Fatalf("GetNetwork: %v", err)
		}
		if len(consoleEntries) > 0 && len(networkEntries) > 0 && networkEntries[0].Status == 200 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(consoleEntries) == 0 || strings.Contains(consoleEntries[0].Text, "SuperSecretUI_Pass!99") {
		t.Fatalf("GetConsole missing or leaked secret: %+v", consoleEntries)
	}
	if len(networkEntries) == 0 || networkEntries[0].Status != 200 {
		t.Fatalf("GetNetwork = %+v", networkEntries)
	}

	// SetInputMode, SetNativeWindowVisible, and on-demand redacted CaptureScreenshot.
	tab, err = svc.SetInputMode(tab.TabID, "human")
	if err != nil || tab.InputMode != browser.InputModeHuman {
		t.Fatalf("SetInputMode(human) = %+v, err=%v", tab, err)
	}
	if err := svc.SetNativeWindowVisible(tab.TabID, true); err != nil {
		t.Fatalf("SetNativeWindowVisible: %v", err)
	}
	shot, err := svc.CaptureScreenshot(tab.TabID)
	if err != nil {
		t.Fatalf("CaptureScreenshot: %v", err)
	}
	if shot.TabID != tab.TabID || shot.MIMEType != "image/png" || shot.Width <= 0 || shot.Height <= 0 || shot.DataBase64 == "" {
		t.Fatalf("unexpected CaptureScreenshot result: %+v", shot)
	}
	if shot.MaskedRects < 1 {
		t.Fatalf("expected CaptureScreenshot to mask password/tainted rects, got MaskedRects=%d", shot.MaskedRects)
	}
	pngBytes, err := base64.StdEncoding.DecodeString(shot.DataBase64)
	if err != nil {
		t.Fatalf("decode CaptureScreenshot dataBase64: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("png.Decode CaptureScreenshot: %v", err)
	}
	// Password input rect is (x=10..210, y=50..80); verify center pixel is masked #111318.
	r, g, b, _ := img.At(110, 65).RGBA()
	if uint8(r>>8) != 0x11 || uint8(g>>8) != 0x13 || uint8(b>>8) != 0x18 {
		t.Fatalf("expected masked pixel #111318 inside password rect, got #%02x%02x%02x", uint8(r>>8), uint8(g>>8), uint8(b>>8))
	}
	shotJSON, err := json.Marshal(shot)
	if err != nil {
		t.Fatalf("marshal CaptureScreenshot result: %v", err)
	}
	if !strings.Contains(string(shotJSON), `"dataBase64":"`) || !strings.Contains(string(shotJSON), `"maskedRects":`) {
		t.Fatalf("CaptureScreenshot JSON missing wire fields: %s", string(shotJSON))
	}

	// Navigate to CAPTCHA challenge -> status="human_required" + EventBrowserHumanRequired + ResumeAgent.
	navRes, err := svc.Navigate(tab.TabID, "goto", "https://login.example.com/challenge")
	if err != nil || navRes.Status != "human_required" || navRes.HumanChallenge == "" {
		t.Fatalf("expected human_required on challenge page, got res=%+v err=%v", navRes, err)
	}
	if ev, ok := em.last(EventBrowserHumanRequired); !ok {
		t.Fatalf("expected %s event", EventBrowserHumanRequired)
	} else if hr, ok := ev.payload.(browser.HumanRequiredEvent); !ok || hr.TabID != tab.TabID || hr.Reason == "" {
		t.Fatalf("unexpected EventBrowserHumanRequired payload: %#v", ev.payload)
	}
	resumed, err := svc.ResumeAgent(tab.TabID)
	if err != nil || resumed.State != browser.StateActive || resumed.InputMode != browser.InputModeAgent {
		t.Fatalf("ResumeAgent = %+v, err=%v", resumed, err)
	}

	// CloseTab + ServiceShutdown.
	if err := svc.CloseTab(tab.TabID); err != nil {
		t.Fatalf("CloseTab: %v", err)
	}
	if got := svc.ListTabs(); len(got) != 0 {
		t.Fatalf("ListTabs after CloseTab = %+v, want empty", got)
	}
	if err := svc.ServiceShutdown(); err != nil {
		t.Fatalf("ServiceShutdown: %v", err)
	}

	// Nil-receiver safety.
	var nilBM *BrowserManager
	if _, ok := nilBM.MCPServerForThread("x"); ok {
		t.Fatal("nil BrowserManager.MCPServerForThread must return false")
	}
	nilBM.RevokeThread("x")
	if got := nilBM.ListTabs(); len(got) != 0 {
		t.Fatalf("nil BrowserManager.ListTabs = %+v", got)
	}
	if _, err := nilBM.CaptureScreenshot("tab-1"); err == nil {
		t.Fatal("nil BrowserManager.CaptureScreenshot must return error")
	}
	if err := nilBM.SyncEmbeddedBounds("tab-1", "main", 0, 0, 100, 100, true); err == nil {
		t.Fatal("nil BrowserManager.SyncEmbeddedBounds must return error")
	}
	if err := nilBM.ToggleDevTools("tab-1"); err == nil {
		t.Fatal("nil BrowserManager.ToggleDevTools must return error")
	}
	nilBM.Shutdown()
}

type fakeShellCEFBackend struct {
	cb         browser.CEFCallbacks
	lastBounds browser.EmbeddedBounds
	lastWinID  string
	lastTabID  string
	devTools   []string
	closed     []string
}

func (f *fakeShellCEFBackend) SetCallbacks(cb browser.CEFCallbacks) { f.cb = cb }
func (f *fakeShellCEFBackend) CreateEmbeddedTab(_ context.Context, _, _, _, _ string, _ browser.EmbeddedBounds) error {
	return nil
}
func (f *fakeShellCEFBackend) SyncEmbeddedBounds(tabID, windowID string, bounds browser.EmbeddedBounds) error {
	f.lastTabID = tabID
	f.lastWinID = windowID
	f.lastBounds = bounds
	return nil
}
func (f *fakeShellCEFBackend) CloseEmbeddedTab(_ context.Context, tabID string) error {
	f.closed = append(f.closed, tabID)
	return nil
}
func (f *fakeShellCEFBackend) FocusEmbeddedTab(string) error { return nil }
func (f *fakeShellCEFBackend) ToggleDevTools(tabID string) error {
	f.devTools = append(f.devTools, tabID)
	return nil
}
func (f *fakeShellCEFBackend) SendDevToolsMessage(tabID string, rawJSON []byte) error {
	var cmd struct {
		ID     uint64 `json:"id"`
		Method string `json:"method"`
	}
	_ = json.Unmarshal(rawJSON, &cmd)
	resp := map[string]any{"id": cmd.ID, "result": map[string]any{}}
	if cmd.Method == "Page.getFrameTree" {
		resp["result"] = map[string]any{
			"frameTree": map[string]any{
				"frame": map[string]any{
					"id":             "f1",
					"url":            "about:blank",
					"securityOrigin": "null",
				},
			},
		}
	} else if cmd.Method == "Page.createIsolatedWorld" {
		resp["result"] = map[string]any{"executionContextId": 10}
	}
	out, _ := json.Marshal(resp)
	if f.cb.OnDevToolsMessage != nil {
		go f.cb.OnDevToolsMessage(tabID, out)
	}
	return nil
}

func TestBrowserServiceEmbeddedCEFAndBlockedRPCPort(t *testing.T) {
	dir := t.TempDir()
	em := &fakeEmitter{}
	be := &fakeShellCEFBackend{}
	rpcPort := 54321

	bm, err := NewBrowserManagerWithCEF(dir, nil, be, []int{rpcPort}, em)
	if err != nil {
		t.Fatalf("NewBrowserManagerWithCEF: %v", err)
	}
	t.Cleanup(bm.Shutdown)
	svc := NewBrowserService(bm)

	// EmbeddedCEF flag exposed on both EngineStatus and BrowserMCPStatus.
	if eng := svc.GetBrowserStatus(); !eng.EmbeddedCEF {
		t.Fatalf("expected EngineStatus.EmbeddedCEF=true, got %+v", eng)
	}
	mcpSt := svc.GetBrowserMCPStatus()
	if !mcpSt.EmbeddedCEF {
		t.Fatalf("expected BrowserMCPStatus.EmbeddedCEF=true, got %+v", mcpSt)
	}

	// Explicit "cef" engine preference is accepted and persisted.
	updated, err := svc.UpdateBrowserMCPConfig(BrowserMCPConfig{
		InternalEnabled: false,
		ExternalEnabled: false,
		ExternalPort:    browsermcp.DefaultExternalPort,
		Engine:          "cef",
	})
	if err != nil {
		t.Fatalf("UpdateBrowserMCPConfig(cef): %v", err)
	}
	if updated.Engine != "cef" || !updated.EmbeddedCEF {
		t.Fatalf("unexpected updated CEF config status: %+v", updated)
	}

	// Opening a tab marks Embedded=true and ActiveEngine="chromium-cef".
	tab, err := svc.OpenTab("", "ephemeral")
	if err != nil {
		t.Fatalf("OpenTab: %v", err)
	}
	if !tab.Embedded || tab.Engine != "chromium-cef" || tab.NativeWindowOpen {
		t.Fatalf("unexpected embedded tab info: %+v", tab)
	}
	if svc.GetBrowserStatus().ActiveEngine != "chromium-cef" {
		t.Fatalf("expected ActiveEngine=chromium-cef, got %+v", svc.GetBrowserStatus())
	}

	// SyncEmbeddedBounds & ToggleDevTools route cleanly to the CEFBackend.
	if err := svc.SyncEmbeddedBounds(tab.TabID, "main", 20, 60, 800, 600, true); err != nil {
		t.Fatalf("SyncEmbeddedBounds: %v", err)
	}
	if be.lastTabID != tab.TabID || be.lastWinID != "main" || be.lastBounds.Width != 800 || be.lastBounds.Height != 600 || !be.lastBounds.Visible {
		t.Fatalf("unexpected SyncEmbeddedBounds state: tab=%s win=%s bounds=%+v", be.lastTabID, be.lastWinID, be.lastBounds)
	}
	if err := svc.ToggleDevTools(tab.TabID); err != nil {
		t.Fatalf("ToggleDevTools: %v", err)
	}
	if len(be.devTools) != 1 || be.devTools[0] != tab.TabID {
		t.Fatalf("unexpected devTools log: %+v", be.devTools)
	}

	// Blocked loopback RPC port enforced at the C resource-load hook.
	if blocked, reason := be.cb.OnBeforeResourceLoad(tab.TabID, "http://127.0.0.1:54321/rpc", "POST", false); !blocked || reason == "" {
		t.Fatalf("expected loopback RPC port %d to be blocked, got (%v, %q)", rpcPort, blocked, reason)
	}
}
