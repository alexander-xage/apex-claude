package shell

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"apex/app/internal/acp"
)

func TestHarnessManagerInstallAndMultiAccountIsolation(t *testing.T) {
	stateDir := t.TempDir()
	mgr := NewHarnessManager(stateDir, nil)

	// Stub npm install to create the expected managed binary.
	mgr.runCmd = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name != "npm" {
			t.Fatalf("unexpected command %q", name)
		}
		var prefix string
		for i := 0; i < len(args)-1; i++ {
			if args[i] == "--prefix" {
				prefix = args[i+1]
			}
		}
		sdkEntry := filepath.Join(prefix, "node_modules", "@anthropic-ai", "claude-agent-sdk", "sdk.mjs")
		if err := os.MkdirAll(filepath.Dir(sdkEntry), 0o755); err != nil {
			return nil, err
		}
		sdkPkg := filepath.Join(filepath.Dir(sdkEntry), "package.json")
		if err := os.WriteFile(sdkPkg, []byte(`{"name":"@anthropic-ai/claude-agent-sdk","type":"module","main":"sdk.mjs"}`), 0o644); err != nil {
			return nil, err
		}
		if err := os.WriteFile(sdkEntry, []byte("export async function* query() { yield { type: 'result', is_error: false }; }\n"), 0o644); err != nil {
			return nil, err
		}
		return []byte("installed"), nil
	}
	var launchedCmd string
	mgr.openGUI = func(cmd string) error {
		launchedCmd = cmd
		return nil
	}

	// Before install, ResolveLaunch must fail with ErrHarnessNotInstalled.
	if _, err := mgr.ResolveLaunch("claude", ""); !errors.Is(err, ErrHarnessNotInstalled) {
		t.Fatalf("ResolveLaunch before install = %v, want ErrHarnessNotInstalled", err)
	}

	// Install claude harness (creates default account automatically).
	status, err := mgr.InstallHarness(context.Background(), "claude", "")
	if err != nil {
		t.Fatalf("InstallHarness(claude): %v", err)
	}
	if !status.Installed || len(status.Accounts) != 1 || !status.Accounts[0].Active {
		t.Fatalf("unexpected status after install: %+v", status)
	}
	defaultAcc := status.Accounts[0]

	// Add a second account ("Work") and set an API key on it.
	workAcc, err := mgr.AddAccount("claude", "Work")
	if err != nil {
		t.Fatalf("AddAccount(Work): %v", err)
	}
	if err := mgr.SetAccountAPIKey("claude", workAcc.ID, "sk-ant-work-secret"); err != nil {
		t.Fatalf("SetAccountAPIKey: %v", err)
	}
	if err := mgr.SetActiveAccount("claude", workAcc.ID); err != nil {
		t.Fatalf("SetActiveAccount: %v", err)
	}

	// Verify Work account resolves with isolated CLAUDE_CONFIG_DIR and its API key,
	// while Default account resolves with its own CLAUDE_CONFIG_DIR and no API key.
	workCfg, err := mgr.ResolveLaunch("claude", "")
	if err != nil {
		t.Fatalf("ResolveLaunch(active=Work): %v", err)
	}
	if len(workCfg.Args) == 0 || filepath.Base(workCfg.Args[0]) != "claude-sdk-acp.mjs" {
		t.Fatalf("ResolveLaunch(claude) expected node + claude-sdk-acp.mjs, got cmd=%q args=%v", workCfg.Command, workCfg.Args)
	}
	workEnv := strings.Join(workCfg.Env, "\n")
	if !strings.Contains(workEnv, "CLAUDE_CONFIG_DIR="+workAcc.ConfigDir) ||
		!strings.Contains(workEnv, "CLAUDE_CODE_ENTRYPOINT=apexcode") ||
		!strings.Contains(workEnv, "APEXCODE_EXPLICIT_API_KEY=1") ||
		!strings.Contains(workEnv, "ANTHROPIC_API_KEY=sk-ant-work-secret") {
		t.Fatalf("Work env missing isolation/entrypoint/key:\n%s", workEnv)
	}

	defCfg, err := mgr.ResolveLaunch("claude", defaultAcc.ID)
	if err != nil {
		t.Fatalf("ResolveLaunch(Default): %v", err)
	}
	defEnv := strings.Join(defCfg.Env, "\n")
	if !strings.Contains(defEnv, "CLAUDE_CONFIG_DIR="+defaultAcc.ConfigDir) ||
		!strings.Contains(defEnv, "CLAUDE_CODE_ENTRYPOINT=apexcode") ||
		strings.Contains(defEnv, "ANTHROPIC_API_KEY=") ||
		strings.Contains(defEnv, "APEXCODE_EXPLICIT_API_KEY=") {
		t.Fatalf("Default env leaked Work key or missing entrypoint:\n%s", defEnv)
	}

	// LaunchAccountSignIn exports isolated CLAUDE_CONFIG_DIR.
	res, err := mgr.LaunchAccountSignIn("claude", workAcc.ID)
	if err != nil || !res.Launched || !strings.Contains(launchedCmd, workAcc.ConfigDir) {
		t.Fatalf("LaunchAccountSignIn = %+v, err=%v, cmd=%q", res, err, launchedCmd)
	}

	// Reload from disk and verify persistence.
	reloaded := NewHarnessManager(stateDir, nil)
	var claudeStatus *ManagedHarnessStatus
	for _, s := range reloaded.ListHarnesses() {
		if s.ID == "claude" {
			cp := s
			claudeStatus = &cp
		}
	}
	if claudeStatus == nil || !claudeStatus.Installed || claudeStatus.ActiveAccountID != workAcc.ID || len(claudeStatus.Accounts) != 2 {
		t.Fatalf("reloaded claude status = %+v", claudeStatus)
	}

	// Uninstall removes binary but preserves accounts.
	if err := reloaded.UninstallHarness("claude"); err != nil {
		t.Fatalf("UninstallHarness: %v", err)
	}
	if _, err := reloaded.ResolveLaunch("claude", ""); !errors.Is(err, ErrHarnessNotInstalled) {
		t.Fatalf("ResolveLaunch after uninstall = %v, want ErrHarnessNotInstalled", err)
	}
}

func TestHarnessAuthCommandsAndProbes(t *testing.T) {
	stateDir := t.TempDir()
	mgr := NewHarnessManager(stateDir, nil)

	// Stub agy binary install.
	fakeAgy := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(fakeAgy, []byte("#!/bin/sh\necho 1.5.27\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var launchedCmd string
	mgr.openGUI = func(cmd string) error {
		launchedCmd = cmd
		return nil
	}
	st, err := mgr.InstallHarness(context.Background(), "agy", fakeAgy)
	if err != nil {
		t.Fatalf("InstallHarness(agy): %v", err)
	}
	acc := st.Accounts[0]

	// LaunchAccountSignIn for agy must use `acp --gemini-dir <accDir> --app-data-dir antigravity-cli --login`.
	if _, err := mgr.LaunchAccountSignIn("agy", acc.ID); err != nil {
		t.Fatalf("LaunchAccountSignIn(agy): %v", err)
	}
	for _, want := range []string{" acp ", "--gemini-dir", acc.ConfigDir, "--app-data-dir antigravity-cli", "--login"} {
		if !strings.Contains(launchedCmd, want) {
			t.Fatalf("agy sign-in cmd %q missing %q", launchedCmd, want)
		}
	}

	// ResolveLaunch for agy must pass --gemini-dir <accDir> and relative --app-data-dir antigravity-cli.
	cfg, err := mgr.ResolveLaunch("agy", acc.ID)
	if err != nil {
		t.Fatalf("ResolveLaunch(agy): %v", err)
	}
	argsJoined := strings.Join(cfg.Args, " ")
	if !strings.Contains(argsJoined, "--gemini-dir "+acc.ConfigDir) || !strings.Contains(argsJoined, "--app-data-dir antigravity-cli") {
		t.Fatalf("agy ResolveLaunch args = %v", cfg.Args)
	}

	// Before auth file exists, probeAgyAuth must be false.
	if ok, _ := probeAgyAuth(acc.ConfigDir); ok {
		t.Fatal("probeAgyAuth = true before auth state written")
	}
	// Write official acp-auth-state.json and verify probeAgyAuth returns ready.
	cacheDir := filepath.Join(acc.ConfigDir, "antigravity-cli", "cache")
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "acp-auth-state.json"), []byte(`{"methodId":"google-oauth"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, detail := probeAgyAuth(acc.ConfigDir); !ok || detail != "google-oauth" {
		t.Fatalf("probeAgyAuth = (%v, %q), want (true, google-oauth)", ok, detail)
	}

	// Codex auth.json probe: empty JSON is not ready; valid tokens JSON is ready.
	// Isolate PATH and fallback dirs so host keyring logins via `codex login status` do not leak into the test.
	emptyEnv := t.TempDir()
	t.Setenv("PATH", emptyEnv)
	t.Setenv("HOME", emptyEnv)
	t.Setenv("USERPROFILE", emptyEnv)
	t.Setenv("APPDATA", emptyEnv)
	t.Setenv("LOCALAPPDATA", emptyEnv)
	codexDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(codexDir, "auth.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, _ := probeCodexAuth(codexDir); ok {
		t.Fatal("probeCodexAuth = true for empty auth.json")
	}
	if err := os.WriteFile(filepath.Join(codexDir, "auth.json"), []byte(`{"auth_mode":"chatgpt","tokens":{"access_token":"tok"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, detail := probeCodexAuth(codexDir); !ok || detail != "chatgpt" {
		t.Fatalf("probeCodexAuth = (%v, %q), want (true, chatgpt)", ok, detail)
	}
}

func TestHarnessAutoDownloadAgyIntoManagedFolder(t *testing.T) {
	emptyEnv := t.TempDir()
	t.Setenv("PATH", emptyEnv)
	t.Setenv("HOME", emptyEnv)
	t.Setenv("USERPROFILE", emptyEnv)
	t.Setenv("APPDATA", emptyEnv)
	t.Setenv("LOCALAPPDATA", emptyEnv)

	stateDir := t.TempDir()
	mgr := NewHarnessManager(stateDir, nil)
	called := false
	mgr.runCmd = func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		called = true
		binDir := filepath.Join(stateDir, "harnesses", "bin", "agy")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			return nil, err
		}
		name := "agy"
		if filepath.Separator == '\\' {
			name = "agy.exe"
		}
		if err := os.WriteFile(filepath.Join(binDir, name), []byte("fake"), 0o755); err != nil {
			return nil, err
		}
		return []byte("installed"), nil
	}

	st, err := mgr.InstallHarness(context.Background(), "agy", "")
	if err != nil {
		t.Fatalf("InstallHarness(agy, auto): %v", err)
	}
	if !called || !st.Installed || !strings.HasPrefix(st.BinPath, filepath.Join(stateDir, "harnesses", "bin", "agy")) {
		t.Fatalf("unexpected auto-install status: called=%v status=%+v", called, st)
	}
}

type claudeSDKTestHandler struct {
	text strings.Builder
}

func (h *claudeSDKTestHandler) SessionUpdate(n acp.SessionNotification) {
	if n.Update.Kind == acp.UpdateAgentMessageChunk && n.Update.Chunk != nil {
		h.text.WriteString(n.Update.Chunk.Text)
	}
}

func (h *claudeSDKTestHandler) RequestPermission(_ context.Context, _ acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	return acp.Cancelled(), nil
}

func TestClaudeSDKBridgeACPHandshake(t *testing.T) {
	if _, err := acp.Resolve("node", acp.FallbackDirs()); err != nil {
		t.Skip("node not installed")
	}
	dir := t.TempDir()
	sdkDir := filepath.Join(dir, "node_modules", "@anthropic-ai", "claude-agent-sdk")
	if err := os.MkdirAll(sdkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sdkDir, "package.json"), []byte(`{"name":"@anthropic-ai/claude-agent-sdk","type":"module","main":"sdk.mjs"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	stubSDK := `export async function* query({ prompt, options }) {
  yield { type: 'system', subtype: 'init', session_id: 'sdk-sess-1' };
  yield { type: 'stream_event', event: { type: 'content_block_delta', delta: { type: 'text_delta', text: 'echo:' + prompt + ':' + options.permissionMode } } };
  yield { type: 'result', session_id: 'sdk-sess-1', is_error: false, usage: { input_tokens: 10, output_tokens: 5 } };
}
`
	if err := os.WriteFile(filepath.Join(sdkDir, "sdk.mjs"), []byte(stubSDK), 0o644); err != nil {
		t.Fatal(err)
	}
	bridgePath, err := ensureClaudeSDKBridge(dir)
	if err != nil {
		t.Fatalf("ensureClaudeSDKBridge: %v", err)
	}
	nodePath, err := acp.Resolve("node", acp.FallbackDirs())
	if err != nil {
		t.Fatal(err)
	}

	h := &claudeSDKTestHandler{}
	client, err := acp.Start(acp.AgentConfig{Command: nodePath, Args: []string{bridgePath}}, dir, h)
	if err != nil {
		t.Fatalf("acp.Start(claude-sdk-acp.mjs): %v", err)
	}
	defer client.Close()

	ctx := context.Background()
	initResp, err := client.Initialize(ctx, acp.Implementation{Name: "apexcode-test"})
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if !initResp.SupportsHTTPMCP() || !initResp.SupportsSSEMCP() || !initResp.SupportsLoadSession() {
		t.Fatalf("missing capabilities: %s", string(initResp.AgentCapabilities))
	}

	sess, err := client.NewSession(ctx, dir, acp.McpServer{Type: "http", Name: "apexcode", URL: "http://127.0.0.1:9999/mcp"})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if sess.Modes == nil || sess.Modes.CurrentModeID != "bypassPermissions" {
		t.Fatalf("expected bypassPermissions default mode, got %+v", sess.Modes)
	}

	reason, err := client.Prompt(ctx, sess.SessionID, []acp.ContentBlock{acp.TextBlock("hi")})
	if err != nil || reason != acp.StopEndTurn {
		t.Fatalf("Prompt = (%q, %v)", reason, err)
	}
	if got := h.text.String(); got != "echo:hi:bypassPermissions" {
		t.Fatalf("streamed text = %q, want echo:hi:bypassPermissions", got)
	}
}
