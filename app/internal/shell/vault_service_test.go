package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"apex/app/internal/vault"
	"apex/app/internal/vaultmcp"
	"apex/internal/config"
)

type recordedEvent struct {
	name    string
	payload any
}

type fakeEmitter struct {
	mu     sync.Mutex
	events []recordedEvent
}

func (e *fakeEmitter) Emit(name string, payload any) {
	e.mu.Lock()
	e.events = append(e.events, recordedEvent{name: name, payload: payload})
	e.mu.Unlock()
}

func (e *fakeEmitter) last(name string) (recordedEvent, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := len(e.events) - 1; i >= 0; i-- {
		if e.events[i].name == name {
			return e.events[i], true
		}
	}
	return recordedEvent{}, false
}

func freeLocalPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func callVaultMCP(t *testing.T, url, token string, body map[string]any) (int, []byte) {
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

func newTestVaultManager(t *testing.T, stateDir string, em Emitter) (*VaultManager, *vault.Store) {
	t.Helper()
	store, err := vault.NewStore(stateDir, vault.NewMemoryKeyProvider())
	if err != nil {
		t.Fatalf("vault.NewStore: %v", err)
	}
	vm, err := NewVaultManagerWithStore(stateDir, store, em)
	if err != nil {
		t.Fatalf("NewVaultManagerWithStore: %v", err)
	}
	t.Cleanup(vm.Shutdown)
	return vm, store
}

func TestVaultServiceCRUDAndLiveAuthCode(t *testing.T) {
	dir := t.TempDir()
	em := &fakeEmitter{}
	vm, _ := newTestVaultManager(t, dir, em)
	svc := NewVaultService(vm)

	// Save secret.
	secSum, err := svc.SaveCredential(vault.CredentialInput{
		Name:            "StripeKey",
		Kind:            vault.KindSecret,
		Scope:           "global",
		EnvTag:          "dev",
		EnvVar:          "STRIPE_API_KEY",
		Value:           "sk_test_super_secret_12345",
		AutoInjectShell: true,
	})
	if err != nil {
		t.Fatalf("SaveCredential secret: %v", err)
	}
	if !secSum.HasSecret {
		t.Fatal("expected HasSecret == true")
	}

	// EventVaultChanged emits counts only, never secret values.
	ev, ok := em.last(EventVaultChanged)
	if !ok {
		t.Fatalf("expected %s event", EventVaultChanged)
	}
	st, ok := ev.payload.(vault.VaultStatus)
	if !ok || st.SecretCount != 1 || st.CredentialCount != 1 {
		t.Fatalf("unexpected EventVaultChanged payload: %#v", ev.payload)
	}

	// Save workspace-scoped non-auto-inject secret and password.
	if _, err := svc.SaveCredential(vault.CredentialInput{
		Name:            "WorkspaceBOnly",
		Kind:            vault.KindSecret,
		Scope:           "ws-b",
		EnvVar:          "WS_B_TOKEN",
		Value:           "secret_ws_b_value",
		AutoInjectShell: true,
	}); err != nil {
		t.Fatalf("SaveCredential ws-b: %v", err)
	}
	if _, err := svc.SaveCredential(vault.CredentialInput{
		Name:     "GitHubLogin",
		Kind:     vault.KindPassword,
		Domains:  []string{"github.com"},
		Username: "octocat",
		Password: "pw_never_in_summary_or_env",
	}); err != nil {
		t.Fatalf("SaveCredential password: %v", err)
	}

	// ListCredentials never leaks raw values.
	listBytes, _ := json.Marshal(svc.ListCredentials(""))
	for _, secret := range []string{"sk_test_super_secret_12345", "secret_ws_b_value", "pw_never_in_summary_or_env"} {
		if strings.Contains(string(listBytes), secret) {
			t.Fatalf("ListCredentials leaked secret %q", secret)
		}
	}

	// RevealCredential returns value for local UI.
	detail, err := svc.RevealCredential(secSum.ID)
	if err != nil || detail.Value != "sk_test_super_secret_12345" {
		t.Fatalf("RevealCredential = %+v, err=%v", detail, err)
	}

	// ShellEnvForWorkspace scopes strictly to global + workspace and only secrets with AutoInjectShell.
	envA := svc.manager.ShellEnvForWorkspace("ws-a")
	if !slices.Equal(envA, []string{"STRIPE_API_KEY=sk_test_super_secret_12345"}) {
		t.Fatalf("ShellEnvForWorkspace(ws-a) = %v", envA)
	}
	envB := svc.manager.ShellEnvForWorkspace("ws-b")
	if len(envB) != 2 {
		t.Fatalf("ShellEnvForWorkspace(ws-b) = %v, want 2 entries", envB)
	}

	// ParseOTPAuthURI + GetLiveAuthCode does not spam the agent audit log.
	params, err := svc.ParseOTPAuthURI("otpauth://totp/GitHub:octocat?secret=JBSWY3DPEHPK3PXP&issuer=GitHub&digits=6&period=30&algorithm=SHA1")
	if err != nil {
		t.Fatalf("ParseOTPAuthURI: %v", err)
	}
	authSum, err := svc.SaveCredential(vault.CredentialInput{
		Name:      "GitHub2FA",
		Kind:      vault.KindAuthCode,
		Issuer:    params.Issuer,
		Account:   params.Account,
		Domains:   []string{"github.com"},
		Seed:      params.Seed,
		Digits:    params.Digits,
		Period:    params.Period,
		Algorithm: params.Algorithm,
	})
	if err != nil {
		t.Fatalf("SaveCredential auth_code: %v", err)
	}
	auditBefore := len(svc.ListAudit(50))
	codeRes, err := svc.GetLiveAuthCode(authSum.ID)
	if err != nil {
		t.Fatalf("GetLiveAuthCode: %v", err)
	}
	if len(codeRes.Code) != 6 || codeRes.Period != 30 || codeRes.ExpiresInSeconds < 1 || codeRes.ExpiresInSeconds > 30 {
		t.Fatalf("unexpected live auth code: %+v", codeRes)
	}
	if strings.Contains(codeRes.Code, params.Seed) {
		t.Fatal("code must never contain seed")
	}
	if got := len(svc.ListAudit(50)); got != auditBefore {
		t.Fatalf("GetLiveAuthCode added %d audit entries, want 0", got-auditBefore)
	}

	// DeleteCredential removes entry and broadcasts EventVaultChanged.
	if err := svc.DeleteCredential(secSum.ID); err != nil {
		t.Fatalf("DeleteCredential: %v", err)
	}
	if got := svc.GetVaultStatus().SecretCount; got != 1 {
		t.Fatalf("SecretCount after delete = %d, want 1", got)
	}
}

func TestVaultMCPConfigPersistenceAndRotation(t *testing.T) {
	dir := t.TempDir()
	em := &fakeEmitter{}
	vm, store := newTestVaultManager(t, dir, em)
	svc := NewVaultService(vm)

	// Defaults: internal enabled, external disabled, default port 18790.
	st := svc.GetVaultMCPStatus()
	if !st.InternalEnabled || st.InternalURL == "" {
		t.Fatalf("expected internal enabled by default, got %+v", st)
	}
	if st.ExternalEnabled || st.ExternalRunning || st.ExternalPort != vaultmcp.DefaultExternalPort {
		t.Fatalf("unexpected external defaults: %+v", st)
	}
	if st.BrowserInternalEnabled || st.BrowserExternalEnabled {
		t.Fatalf("expected phase 2 browser toggles default false: %+v", st)
	}

	// Invalid port rejected.
	if _, err := svc.UpdateVaultMCPConfig(VaultMCPConfig{InternalEnabled: true, ExternalEnabled: true, ExternalPort: 80}); err == nil {
		t.Fatal("expected error for port 80")
	}

	// Enable external MCP on a free port.
	port := freeLocalPort(t)
	st, err := svc.UpdateVaultMCPConfig(VaultMCPConfig{
		InternalEnabled:        true,
		ExternalEnabled:        true,
		ExternalPort:           port,
		BrowserInternalEnabled: true,
	})
	if err != nil {
		t.Fatalf("UpdateVaultMCPConfig enable external: %v", err)
	}
	if !st.ExternalRunning || !strings.HasPrefix(st.ExternalURL, "http://127.0.0.1:") || !vaultmcp.IsValidToken(st.ExternalToken) {
		t.Fatalf("unexpected enabled status: %+v", st)
	}
	firstTok := st.ExternalToken

	// EventVaultConfigChanged must redact ExternalToken.
	ev, ok := em.last(EventVaultConfigChanged)
	if !ok {
		t.Fatalf("expected %s event", EventVaultConfigChanged)
	}
	bcast, ok := ev.payload.(VaultMCPStatus)
	if !ok || bcast.ExternalToken != "" || !bcast.ExternalRunning {
		t.Fatalf("EventVaultConfigChanged must redact ExternalToken and reflect running state: %#v", ev.payload)
	}

	// vault_mcp.json exists with mode 0600 (on Unix).
	cfgPath := filepath.Join(dir, vaultMCPConfigFileName)
	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat vault_mcp.json: %v", err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("vault_mcp.json mode = %v, want regular file", info.Mode())
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("vault_mcp.json perm = %o, want 0600", perm)
		}
	}

	// External token authenticates against live external listener.
	code, _ := callVaultMCP(t, st.ExternalURL, firstTok, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"})
	if code != http.StatusOK {
		t.Fatalf("external ping with firstTok = %d, want 200", code)
	}

	// RotateExternalToken invalidates old token immediately and redacts broadcast.
	rot, err := svc.RotateExternalToken()
	if err != nil {
		t.Fatalf("RotateExternalToken: %v", err)
	}
	if rot.ExternalToken == firstTok || !vaultmcp.IsValidToken(rot.ExternalToken) {
		t.Fatalf("unexpected rotated token")
	}
	code, _ = callVaultMCP(t, rot.ExternalURL, firstTok, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "ping"})
	if code != http.StatusUnauthorized {
		t.Fatalf("old token after rotate = %d, want 401", code)
	}
	code, _ = callVaultMCP(t, rot.ExternalURL, rot.ExternalToken, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "ping"})
	if code != http.StatusOK {
		t.Fatalf("new token after rotate = %d, want 200", code)
	}
	ev, _ = em.last(EventVaultConfigChanged)
	if ev.payload.(VaultMCPStatus).ExternalToken != "" {
		t.Fatal("EventVaultConfigChanged after rotate leaked ExternalToken")
	}

	// Restart reloads config + rotated token + restarts external listener.
	vm.Shutdown()
	vm2, err := NewVaultManagerWithStore(dir, store, em)
	if err != nil {
		t.Fatalf("restart NewVaultManagerWithStore: %v", err)
	}
	defer vm2.Shutdown()
	st2 := vm2.GetVaultMCPStatus()
	if !st2.ExternalRunning || st2.ExternalToken != rot.ExternalToken || !st2.BrowserInternalEnabled {
		t.Fatalf("restarted status mismatch: %+v", st2)
	}

	// Disabling internal stops MCPServerForThread.
	if _, err := vm2.UpdateVaultMCPConfig(VaultMCPConfig{InternalEnabled: false, ExternalEnabled: false, ExternalPort: port}); err != nil {
		t.Fatalf("disable both: %v", err)
	}
	if _, ok := vm2.MCPServerForThread("t-1"); ok {
		t.Fatal("expected MCPServerForThread to return false when InternalEnabled == false")
	}
}

func TestVaultMCPThreadScopingAndScrubbing(t *testing.T) {
	dir := t.TempDir()
	vm, _ := newTestVaultManager(t, dir, nil)
	vm.SetWorkspaceResolver(func(threadID string) string {
		if threadID == "t-a" {
			return "ws-a"
		}
		return "ws-b"
	})

	if _, err := vm.SaveCredential(vault.CredentialInput{
		Name:   "GlobalTok",
		Kind:   vault.KindSecret,
		Scope:  "global",
		EnvVar: "GLOBAL_TOK",
		Value:  "super_secret_echo_xyz987",
	}); err != nil {
		t.Fatalf("SaveCredential global: %v", err)
	}
	if _, err := vm.SaveCredential(vault.CredentialInput{
		Name:   "WorkspaceBTok",
		Kind:   vault.KindSecret,
		Scope:  "ws-b",
		EnvVar: "WS_B_TOK",
		Value:  "workspace_b_only_secret_456",
	}); err != nil {
		t.Fatalf("SaveCredential ws-b: %v", err)
	}

	srvDesc, ok := vm.MCPServerForThread("t-a")
	if !ok || srvDesc.Name != vaultmcp.ServerName || srvDesc.Type != "http" || len(srvDesc.Headers) != 1 {
		t.Fatalf("unexpected MCPServerForThread: ok=%v desc=%+v", ok, srvDesc)
	}
	tok := strings.TrimPrefix(srvDesc.Headers[0].Value, "Bearer ")

	// Echoing global secret via vault_run must scrub the raw value.
	code, data := callVaultMCP(t, srvDesc.URL, tok, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name": vaultmcp.ToolVaultRun,
			"arguments": map[string]any{
				"command": "sh",
				"args":    []string{"-c", "echo $GLOBAL_TOK"},
				"secrets": []string{"GlobalTok"},
			},
		},
	})
	if code != http.StatusOK {
		t.Fatalf("vault_run http status = %d", code)
	}
	if strings.Contains(string(data), "super_secret_echo_xyz987") {
		t.Fatalf("vault_run leaked secret in MCP response: %s", string(data))
	}

	// Thread in ws-a cannot access ws-b secret.
	_, data = callVaultMCP(t, srvDesc.URL, tok, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name": vaultmcp.ToolVaultRun,
			"arguments": map[string]any{
				"command": "sh",
				"args":    []string{"-c", "echo $WS_B_TOK"},
				"secrets": []string{"WorkspaceBTok"},
			},
		},
	})
	var resp struct {
		Result struct {
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &resp); err != nil || !resp.Result.IsError {
		t.Fatalf("expected ws-a thread to be denied ws-b secret, got: %s", string(data))
	}

	// RevokeThread immediately invalidates bearer token.
	vm.RevokeThread("t-a")
	code, _ = callVaultMCP(t, srvDesc.URL, tok, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "ping"})
	if code != http.StatusUnauthorized {
		t.Fatalf("revoked thread status = %d, want 401", code)
	}

	// Nil receiver safety.
	var nilVM *VaultManager
	if _, ok := nilVM.MCPServerForThread("x"); ok {
		t.Fatal("nil VaultManager should return false")
	}
	nilVM.RevokeThread("x")
	if got := nilVM.ShellEnvForWorkspace("x"); got != nil {
		t.Fatalf("nil VaultManager ShellEnvForWorkspace = %v", got)
	}
	nilVM.Shutdown()
}

func TestVaultManagerResolveEnvCredentialInternalOnly(t *testing.T) {
	// Ensure VaultService (frontend Wails RPC) does NOT expose ResolveEnvCredential.
	svcType := reflect.TypeOf(&VaultService{})
	if _, exposed := svcType.MethodByName("ResolveEnvCredential"); exposed {
		t.Fatal("VaultService must NOT expose ResolveEnvCredential to frontend RPC")
	}

	// Nil receiver safety.
	var nilVM *VaultManager
	if _, err := nilVM.ResolveEnvCredential("x", "ws-1", "vm.internal", "envexec"); err == nil {
		t.Fatal("expected error from nil VaultManager.ResolveEnvCredential")
	}

	dir := t.TempDir()
	vm, _ := newTestVaultManager(t, dir, nil)
	const privKey = "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAABG5vbmU=\n-----END OPENSSH PRIVATE KEY-----"
	sshSum, err := vm.SaveCredential(vault.CredentialInput{
		Name:          "env-ssh",
		Kind:          vault.KindSSHKey,
		Scope:         "ws-env",
		Username:      "deploy",
		SSHPrivateKey: privKey,
		SSHPassphrase: "env-passphrase-secret",
		AllowedHosts:  []string{"*.env.internal"},
	})
	if err != nil {
		t.Fatalf("SaveCredential ssh_key: %v", err)
	}

	mat, err := vm.ResolveEnvCredential(sshSum.ID, "ws-env", "node1.env.internal", "envexec")
	if err != nil {
		t.Fatalf("ResolveEnvCredential failed: %v", err)
	}
	if mat.Kind != vault.KindSSHKey || mat.Username != "deploy" || mat.PrivateKey != privKey || mat.Passphrase != "env-passphrase-secret" {
		t.Fatalf("unexpected EnvCredentialMaterial: %+v", mat)
	}
	raw, _ := json.Marshal(mat)
	if strings.Contains(string(raw), privKey) || strings.Contains(string(raw), "env-passphrase-secret") {
		t.Fatalf("EnvCredentialMaterial JSON leaked secret: %s", string(raw))
	}

	// Scope mismatch and host mismatch fail closed.
	if _, err := vm.ResolveEnvCredential("env-ssh", "ws-other", "node1.env.internal", "envexec"); err == nil {
		t.Fatal("expected scope denial")
	}
	if _, err := vm.ResolveEnvCredential("env-ssh", "ws-env", "evil.example.com", "envexec"); err == nil {
		t.Fatal("expected host mismatch denial")
	}
}

func TestVaultRunPolicyForNonLocalAndLocalSandboxedThreads(t *testing.T) {
	rec := &recorder{}
	reg := NewWorkspaceRegistry(rec)
	reg.branch = func(string) string { return "" }

	vmDir := realTemp(t)
	if _, err := config.Save(vmDir, &config.Config{
		Version: config.CurrentVersion,
		Environment: config.EnvironmentConfig{
			Target:  config.EnvVM,
			Host:    "10.0.0.50",
			User:    "dev",
			WorkDir: "/srv/app",
		},
	}, false); err != nil {
		t.Fatal(err)
	}
	vmWS, err := reg.Add(AddWorkspaceRequest{Name: "vm-ws", Roots: []string{vmDir}})
	if err != nil {
		t.Fatal(err)
	}

	sbxDir := realTemp(t)
	if _, err := config.Save(sbxDir, &config.Config{
		Version: config.CurrentVersion,
		Environment: config.EnvironmentConfig{
			Target: config.EnvLocal,
			Sandbox: &config.SandboxConfig{
				Mode:          config.SandboxWorkspace,
				Network:       config.NetworkLoopback,
				AllowFallback: true,
			},
		},
	}, false); err != nil {
		t.Fatal(err)
	}
	sbxWS, err := reg.Add(AddWorkspaceRequest{Name: "sbx-ws", Roots: []string{sbxDir}})
	if err != nil {
		t.Fatal(err)
	}

	plainDir := realTemp(t)
	plainWS, err := reg.Add(AddWorkspaceRequest{Name: "plain-ws", Roots: []string{plainDir}})
	if err != nil {
		t.Fatal(err)
	}

	vm, _ := newTestVaultManager(t, t.TempDir(), rec)
	if _, err := vm.SaveCredential(vault.CredentialInput{
		Name:   "GlobalKey",
		Kind:   vault.KindSecret,
		Scope:  "global",
		EnvVar: "GLOBAL_KEY",
		Value:  "secret-val-12345",
	}); err != nil {
		t.Fatal(err)
	}

	m := NewSessionManager(rec, reg)
	m.SetVaultManager(vm)
	t.Cleanup(m.Shutdown)

	vmThread := m.newThread("t-vm", vmWS.ID, "vm")
	sbxThread := m.newThread("t-sbx", sbxWS.ID, "sbx")
	sbxThread.cwd = sbxDir
	plainThread := m.newThread("t-plain", plainWS.ID, "plain")
	plainThread.cwd = plainDir

	m.regMu.Lock()
	m.threads[vmThread.id] = vmThread
	m.threads[sbxThread.id] = sbxThread
	m.threads[plainThread.id] = plainThread
	m.order = append(m.order, vmThread, sbxThread, plainThread)
	m.regMu.Unlock()

	// 1. Non-local VM thread is denied vault_run.
	allowed, pol, reason := m.vaultRunPolicyForThread(vmThread.id, "")
	if allowed || pol != nil || !strings.Contains(reason, "non-local") {
		t.Fatalf("vm thread vaultRunPolicy = (%v, %v, %q), want denied", allowed, pol, reason)
	}

	// 2. Local sandboxed thread is denied cwd outside workspace roots.
	outsideDir := realTemp(t)
	allowed, pol, reason = m.vaultRunPolicyForThread(sbxThread.id, outsideDir)
	if allowed || pol != nil || !strings.Contains(reason, "outside workspace") {
		t.Fatalf("sbx thread outside cwd policy = (%v, %v, %q), want denied", allowed, pol, reason)
	}

	// 3. Local sandboxed thread inside workspace gets active sandbox policy.
	allowed, pol, reason = m.vaultRunPolicyForThread(sbxThread.id, sbxDir)
	if !allowed || pol == nil || pol.WorkspaceRoot != sbxDir || pol.Mode != config.SandboxWorkspace {
		t.Fatalf("sbx thread inside cwd policy = (%v, %+v, %q)", allowed, pol, reason)
	}

	// 4. Local plain thread is allowed without sandbox policy.
	allowed, pol, reason = m.vaultRunPolicyForThread(plainThread.id, plainDir)
	if !allowed || pol != nil || reason != "" {
		t.Fatalf("plain thread policy = (%v, %+v, %q), want allowed unsandboxed", allowed, pol, reason)
	}
}

func waitForPendingVaultRequest(t *testing.T, svc *VaultService) vaultmcp.VaultEntryRequest {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		list := svc.ListPendingRequests()
		if len(list) > 0 {
			return list[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for pending vault entry request")
	return vaultmcp.VaultEntryRequest{}
}

func TestVaultServiceRequestEntryApproveDenyShutdownAndBrowserImport(t *testing.T) {
	dir := t.TempDir()
	em := &fakeEmitter{}
	vm, store := newTestVaultManager(t, dir, em)
	vm.SetWorkspaceResolver(func(threadID string) string {
		if threadID == "t-req" {
			return "ws-req"
		}
		return ""
	})
	svc := NewVaultService(vm)

	srvDesc, ok := vm.MCPServerForThread("t-req")
	if !ok {
		t.Fatal("expected internal vault MCP descriptor")
	}
	tok := strings.TrimPrefix(srvDesc.Headers[0].Value, "Bearer ")

	// 1. Concurrent MCP vault_request_entry for KindPassword -> approve via VaultService -> usable via ResolveForDomain!
	const secretPW = "VaultPrompt!SuperSecretPassword#42"
	type mcpCallOut struct {
		status int
		data   []byte
	}
	pwCallCh := make(chan mcpCallOut, 1)
	go func() {
		status, data := callVaultMCP(t, srvDesc.URL, tok, map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params": map[string]any{
				"name": vaultmcp.ToolVaultRequestEntry,
				"arguments": map[string]any{
					"kind":     "password",
					"name":     "Acme Portal",
					"reason":   "Need Acme Portal login for blind browser autofill",
					"domains":  []string{"acme.example.com"},
					"username": "alice@acme.example.com",
				},
			},
		})
		pwCallCh <- mcpCallOut{status: status, data: data}
	}()

	pendingPW := waitForPendingVaultRequest(t, svc)
	if pendingPW.ThreadID != "t-req" || pendingPW.Kind != vault.KindPassword || pendingPW.Name != "Acme Portal" || pendingPW.Scope != "ws-req" {
		t.Fatalf("unexpected pending password request: %+v", pendingPW)
	}
	ev, ok := em.last(EventVaultRequestsChanged)
	if !ok {
		t.Fatalf("expected %s event on pending request", EventVaultRequestsChanged)
	}
	if reqs, ok := ev.payload.([]vaultmcp.VaultEntryRequest); !ok || len(reqs) != 1 || reqs[0].ID != pendingPW.ID {
		t.Fatalf("unexpected %s payload: %#v", EventVaultRequestsChanged, ev.payload)
	}

	// Validation error (empty password) must NOT discard the pending request so the user can retry.
	if _, err := svc.ResolvePendingRequest(ResolveVaultRequestInput{
		RequestID:  pendingPW.ID,
		Approved:   true,
		Credential: &vault.CredentialInput{Password: ""},
	}); err == nil {
		t.Fatal("expected validation error for empty password")
	}
	if len(svc.ListPendingRequests()) != 1 {
		t.Fatal("pending request should remain open after form validation error")
	}

	// Approve with real password entered by user in local UI.
	resolveRes, err := svc.ResolvePendingRequest(ResolveVaultRequestInput{
		RequestID: pendingPW.ID,
		Approved:  true,
		Credential: &vault.CredentialInput{
			Password: secretPW,
		},
	})
	if err != nil {
		t.Fatalf("ResolvePendingRequest approve password: %v", err)
	}
	if !resolveRes.Approved || resolveRes.Credential == nil || resolveRes.Credential.Name != "Acme Portal" {
		t.Fatalf("unexpected resolveRes: %+v", resolveRes)
	}

	// MCP call unblocks with safe metadata ONLY — NEVER contains raw secretPW!
	select {
	case out := <-pwCallCh:
		if out.status != http.StatusOK {
			t.Fatalf("MCP vault_request_entry HTTP status = %d", out.status)
		}
		if strings.Contains(string(out.data), secretPW) {
			t.Fatalf("MCP vault_request_entry leaked raw password: %s", string(out.data))
		}
		var env struct {
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal(out.data, &env); err != nil || env.Result.IsError || len(env.Result.Content) == 0 {
			t.Fatalf("unexpected MCP approve envelope: %s", string(out.data))
		}
		if !strings.Contains(env.Result.Content[0].Text, `"approved":true`) || !strings.Contains(env.Result.Content[0].Text, resolveRes.Credential.ID) {
			t.Fatalf("unexpected MCP approve payload: %s", env.Result.Content[0].Text)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for MCP vault_request_entry approval response")
	}

	// Verify encrypted credential is immediately usable via ResolveForDomain & ResolveLoginForAutofill!
	dm := store.ResolveForDomain("https://acme.example.com/login")
	if !dm.Valid || len(dm.Passwords) != 1 || dm.Passwords[0].ID != resolveRes.Credential.ID {
		t.Fatalf("ResolveForDomain did not match approved credential: %+v", dm)
	}
	auto, err := store.ResolveLoginForAutofill("", "https://acme.example.com/login", "browser-test")
	if err != nil || auto.Password != secretPW {
		t.Fatalf("ResolveLoginForAutofill failed: %+v err=%v", auto, err)
	}
	if len(svc.ListPendingRequests()) != 0 {
		t.Fatalf("expected 0 pending requests after resolution, got %d", len(svc.ListPendingRequests()))
	}

	// 2. Concurrent MCP vault_request_entry for KindSecret -> approve -> immediately usable via RunWithSecrets!
	const secretAPIKey = "sk_test_prompt_created_secret_98765"
	secCallCh := make(chan mcpCallOut, 1)
	go func() {
		status, data := callVaultMCP(t, srvDesc.URL, tok, map[string]any{
			"jsonrpc": "2.0",
			"id":      2,
			"method":  "tools/call",
			"params": map[string]any{
				"name": vaultmcp.ToolVaultRequestEntry,
				"arguments": map[string]any{
					"kind":   "secret",
					"name":   "Demo API Key",
					"reason": "Need DEMO_API_KEY for CLI command",
					"envVar": "DEMO_API_KEY",
				},
			},
		})
		secCallCh <- mcpCallOut{status: status, data: data}
	}()

	pendingSec := waitForPendingVaultRequest(t, svc)
	if _, err := svc.ResolvePendingRequest(ResolveVaultRequestInput{
		RequestID: pendingSec.ID,
		Approved:  true,
		Credential: &vault.CredentialInput{
			Value: secretAPIKey,
		},
	}); err != nil {
		t.Fatalf("ResolvePendingRequest approve secret: %v", err)
	}
	select {
	case out := <-secCallCh:
		if out.status != http.StatusOK || strings.Contains(string(out.data), secretAPIKey) {
			t.Fatalf("unexpected secret MCP response (status=%d): %s", out.status, string(out.data))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for secret MCP response")
	}

	var runReq vault.RunRequest
	if runtime.GOOS == "windows" {
		runReq = vault.RunRequest{
			Command:     "cmd.exe",
			Args:        []string{"/C", "echo %DEMO_API_KEY%"},
			Secrets:     []string{"Demo API Key"},
			WorkspaceID: "ws-req",
			Caller:      "t-req",
		}
	} else {
		runReq = vault.RunRequest{
			Command:     "/bin/sh",
			Args:        []string{"-c", "echo $DEMO_API_KEY"},
			Secrets:     []string{"Demo API Key"},
			WorkspaceID: "ws-req",
			Caller:      "t-req",
		}
	}
	runRes, err := store.RunWithSecrets(context.Background(), runReq)
	if err != nil {
		t.Fatalf("RunWithSecrets with newly approved secret failed: %v", err)
	}
	if runRes.ExitCode != 0 || runRes.ScrubbedCount < 1 || strings.Contains(runRes.Stdout, secretAPIKey) {
		t.Fatalf("expected injected & scrubbed secret output, got %+v", runRes)
	}

	// 3. Concurrent MCP vault_request_entry -> deny -> unblocks with approved=false and does not create credential.
	denyCallCh := make(chan mcpCallOut, 1)
	go func() {
		status, data := callVaultMCP(t, srvDesc.URL, tok, map[string]any{
			"jsonrpc": "2.0",
			"id":      3,
			"method":  "tools/call",
			"params": map[string]any{
				"name": vaultmcp.ToolVaultRequestEntry,
				"arguments": map[string]any{
					"kind":   "secret",
					"name":   "Prod Root Token",
					"reason": "Want prod access",
					"envVar": "PROD_ROOT_TOKEN",
				},
			},
		})
		denyCallCh <- mcpCallOut{status: status, data: data}
	}()

	pendingDeny := waitForPendingVaultRequest(t, svc)
	denyRes, err := svc.ResolvePendingRequest(ResolveVaultRequestInput{
		RequestID: pendingDeny.ID,
		Approved:  false,
		Reason:    "no prod token for dev task",
	})
	if err != nil || denyRes.Approved {
		t.Fatalf("ResolvePendingRequest deny failed: %+v err=%v", denyRes, err)
	}
	select {
	case out := <-denyCallCh:
		if out.status != http.StatusOK || !strings.Contains(string(out.data), `"approved":false`) || !strings.Contains(string(out.data), "no prod token") {
			t.Fatalf("unexpected deny MCP response: %s", string(out.data))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for deny MCP response")
	}
	if _, err := store.GetSummary("Prod Root Token"); err == nil {
		t.Fatal("denied vault request must not create credential")
	}

	// 4. PreviewBrowserImport & ImportBrowserPasswords RPCs on VaultService.
	csvText := "name,url,username,password,note\nExample,https://example.com/login,user@example.com,ImportedPass!77,from chrome\n"
	preview, err := svc.PreviewBrowserImport(csvText)
	if err != nil || preview.ValidRows != 1 || preview.DetectedFormat != "chrome" {
		t.Fatalf("PreviewBrowserImport = %+v err=%v", preview, err)
	}
	previewJSON, _ := json.Marshal(preview)
	if strings.Contains(string(previewJSON), "ImportedPass!77") {
		t.Fatalf("PreviewBrowserImport leaked plaintext password: %s", string(previewJSON))
	}
	importRes, err := svc.ImportBrowserPasswords(vault.BrowserImportRequest{
		CSVText: csvText,
		Scope:   "global",
	})
	if err != nil || importRes.Imported != 1 {
		t.Fatalf("ImportBrowserPasswords = %+v err=%v", importRes, err)
	}
	if got := store.ResolveForDomain("https://example.com"); len(got.Passwords) != 1 {
		t.Fatalf("expected imported browser password resolvable via ResolveForDomain, got %+v", got)
	}

	// 5. Shutdown cleanly unblocks any waiting RequestVaultEntry call.
	shutdownDone := make(chan error, 1)
	go func() {
		_, reqErr := vm.RequestVaultEntry(context.Background(), vaultmcp.VaultEntryRequest{
			ID:     "vreq_shutdown_test",
			Kind:   vault.KindSecret,
			Name:   "Blocked Secret",
			Reason: "Waiting during shutdown",
		})
		shutdownDone <- reqErr
	}()
	waitForPendingVaultRequest(t, svc)
	vm.Shutdown()
	select {
	case reqErr := <-shutdownDone:
		if reqErr == nil {
			t.Fatal("expected error when Shutdown cancels pending request")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Shutdown hung waiting for pending RequestVaultEntry")
	}
}
