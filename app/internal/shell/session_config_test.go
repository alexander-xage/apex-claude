package shell

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"apex/app/internal/acp"
	"apex/app/internal/acp/acptest"
)

func TestMergeConfigOptionModels(t *testing.T) {
	opts := []acp.ConfigOption{
		{
			ID:           "model",
			Category:     "model",
			Type:         "select",
			CurrentValue: "gpt-5-codex",
			Options: []acp.ConfigOptionValue{
				{Value: "gpt-5-codex", Name: "GPT-5 Codex"},
				{Value: "o3", Name: "o3"},
			},
		},
		{
			ID:           "thought_level",
			Category:     "thought_level",
			Type:         "select",
			CurrentValue: "medium",
			Options: []acp.ConfigOptionValue{
				{Value: "low", Name: "Low"},
				{Value: "medium", Name: "Medium"},
				{Value: "high", Name: "High"},
			},
		},
	}
	merged := mergeConfigOptionModels(nil, opts)
	if merged == nil {
		t.Fatal("expected non-nil merged model state")
	}
	if merged.CurrentModelID != "gpt-5-codex" {
		t.Fatalf("currentModelId = %q, want gpt-5-codex", merged.CurrentModelID)
	}
	scanned, current := scanACPModels(merged, "2026-12-15T00:00:00Z")
	if current != "gpt-5-codex" {
		t.Fatalf("scanned current = %q, want gpt-5-codex", current)
	}
	if len(scanned) != 2 {
		t.Fatalf("scanned models len = %d, want 2 (%+v)", len(scanned), scanned)
	}
	if len(scanned[0].Efforts) != 3 {
		t.Fatalf("expected 3 efforts folded on first model, got %+v", scanned[0].Efforts)
	}
}

func TestManagedHarnessPackagesUseAgentClientProtocolScope(t *testing.T) {
	claude, ok := specByID("claude")
	if !ok || claude.installKind != "claude-sdk" || claude.npmPackage != "@anthropic-ai/claude-agent-sdk" {
		t.Fatalf("claude spec = %+v", claude)
	}
	codex, ok := specByID("codex")
	if !ok || codex.npmPackage != "@agentclientprotocol/codex-acp" {
		t.Fatalf("codex spec = %+v", codex)
	}
}

func TestSyncFromConfigOptionsAndMergeIgnoresUltracode(t *testing.T) {
	opts := []acp.ConfigOption{
		{
			ID:           "model",
			Category:     "model",
			Type:         "select",
			CurrentValue: "claude-opus-4",
			Options: []acp.ConfigOptionValue{
				{Value: "claude-opus-4", Name: "Opus 4"},
			},
		},
		{
			ID:           "ultracode",
			Category:     "ultracode",
			Type:         "select",
			CurrentValue: "on",
			Options: []acp.ConfigOptionValue{
				{Value: "off", Name: "Off"},
				{Value: "on", Name: "On"},
			},
		},
	}
	merged := mergeConfigOptionModels(nil, opts)
	if merged == nil || len(merged.AvailableModels) != 1 || merged.AvailableModels[0].ModelID != "claude-opus-4" {
		t.Fatalf("unexpected merged models: %+v", merged)
	}

	th, _ := newTestThread(t)
	for _, tc := range []struct {
		val  string
		want bool
	}{
		{"on", true},
		{"ON", true},
		{"true", true},
		{"1", true},
		{"off", false},
		{"false", false},
		{"0", false},
	} {
		th.mu.Lock()
		th.configOptions = []ConfigOption{{ID: "ultracode", Category: "ultracode", Type: "select", CurrentValue: tc.val}}
		th.syncFromConfigOptionsLocked()
		got := th.ultracode
		th.mu.Unlock()
		if got != tc.want {
			t.Fatalf("syncFromConfigOptionsLocked(%q): ultracode = %v, want %v", tc.val, got, tc.want)
		}
	}
}

func TestSetUltracodeLiveAndStopped(t *testing.T) {
	dir := t.TempDir()
	wsDir := t.TempDir()
	log := &eventLog{}
	ws := NewWorkspaceRegistry(log)
	entry, err := ws.Add(AddWorkspaceRequest{Name: "Test", Roots: []string{wsDir}})
	if err != nil {
		t.Fatal(err)
	}
	store := NewStateStore(dir)
	mgr := NewSessionManager(log, ws)
	mgr.lookup = func(id string) (acp.AgentConfig, error) {
		switch id {
		case "claude":
			return acp.AgentConfig{
				ID:      "claude",
				Name:    "Claude",
				Command: acptest.Command(),
				Args:    acptest.Args(),
				Env:     []string{"APEX_TEST_CUSTOM_AGENT=1", "APEX_TEST_CUSTOM_ULTRACODE=1", "GORACE=atexit_sleep_ms=0"},
			}, nil
		case "codex":
			return acp.AgentConfig{
				ID:      "codex",
				Name:    "Codex",
				Command: acptest.Command(),
				Args:    acptest.Args(),
				Env:     []string{"APEX_TEST_CUSTOM_AGENT=1", "GORACE=atexit_sleep_ms=0"},
			}, nil
		default:
			return acp.AgentConfig{}, acp.ErrUnknownAgent
		}
	}
	mgr.branch = func(string) string { return "main" }
	mgr.AttachStore(store)
	t.Cleanup(mgr.Shutdown)

	// Claude thread starts with Ultracode=true even though fake agent defaults to "off".
	claudeInfo, err := mgr.CreateThread(CreateThreadRequest{
		WorkspaceID: entry.ID,
		Harness:     "claude",
		Ultracode:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	claudeThread, err := mgr.get(claudeInfo.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	snap := waitState(t, claudeThread, StateIdle)
	if !snap.Ultracode {
		t.Fatalf("expected initial snapshot Ultracode=true, got false")
	}
	var ucVal string
	for _, o := range snap.ConfigOptions {
		if o.ID == "ultracode" {
			ucVal = o.CurrentValue
		}
	}
	if ucVal != "on" {
		t.Fatalf("initial ultracode configOption = %q, want on", ucVal)
	}
	if err := claudeThread.SendPrompt("init"); err != nil {
		t.Fatal(err)
	}
	snap = waitState(t, claudeThread, StateIdle)
	rpcSeq, _ := lastTurnPayload(t, snap)
	if len(rpcSeq) == 0 || rpcSeq[0] != "set_config_option:ultracode=on" {
		t.Fatalf("expected initial finish() to sync ultracode=on, got rpcSeq=%v", rpcSeq)
	}

	// Toggle OFF live.
	if err := mgr.SetUltracode(claudeInfo.ThreadID, false); err != nil {
		t.Fatalf("SetUltracode(false): %v", err)
	}
	snap = claudeThread.Snapshot()
	if snap.Ultracode {
		t.Fatalf("snapshot Ultracode = true after SetUltracode(false)")
	}
	if !hasThreadInfoUltracode(mgr.Roster(), claudeInfo.ThreadID, false) {
		t.Fatalf("roster ThreadInfo.Ultracode = true after SetUltracode(false)")
	}
	evs := log.all()
	var sawOffState, sawOffNotice bool
	for _, ev := range evs {
		if ev.ThreadID != claudeInfo.ThreadID {
			continue
		}
		if ev.Kind == EvSystem && ev.Message == "ultracode: off" {
			sawOffNotice = true
		}
		if ev.Kind == EvState && !ev.Ultracode && ev.State == StateIdle {
			sawOffState = true
		}
	}
	if !sawOffNotice || !sawOffState {
		t.Fatalf("expected ultracode off notice & state event (notice=%v state=%v)", sawOffNotice, sawOffState)
	}

	// Toggle ON live and verify RPC reached agent.
	if err := mgr.SetUltracode(claudeInfo.ThreadID, true); err != nil {
		t.Fatalf("SetUltracode(true): %v", err)
	}
	if err := claudeThread.SendPrompt("after-on"); err != nil {
		t.Fatal(err)
	}
	snap = waitState(t, claudeThread, StateIdle)
	rpcSeq, _ = lastTurnPayload(t, snap)
	wantTail := []string{"set_config_option:ultracode=on", "set_config_option:ultracode=off", "set_config_option:ultracode=on"}
	if strings.Join(rpcSeq, ",") != strings.Join(wantTail, ",") {
		t.Fatalf("rpcSeq = %v, want %v", rpcSeq, wantTail)
	}

	// Verify persistence on threads.json and reload.
	if err := store.Flush(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "threads.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tf threadsFile
	if err := json.Unmarshal(raw, &tf); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, pt := range tf.Threads {
		if pt.ThreadID == claudeInfo.ThreadID {
			found = true
			if !pt.Ultracode {
				t.Fatalf("persisted threads.json Ultracode = false, want true")
			}
		}
	}
	if !found {
		t.Fatalf("thread %s missing from threads.json", claudeInfo.ThreadID)
	}

	// Stop thread and toggle OFF while stopped.
	if err := mgr.StopThread(claudeInfo.ThreadID); err != nil {
		t.Fatal(err)
	}
	waitState(t, claudeThread, StateStopped)
	if err := mgr.SetUltracode(claudeInfo.ThreadID, false); err != nil {
		t.Fatalf("SetUltracode(false) on stopped thread: %v", err)
	}
	if snap := claudeThread.Snapshot(); snap.Ultracode {
		t.Fatalf("stopped snapshot Ultracode = true, want false")
	}
	if !hasThreadInfoUltracode(mgr.Roster(), claudeInfo.ThreadID, false) {
		t.Fatalf("stopped roster ThreadInfo.Ultracode = true, want false")
	}

	// Also verify reload restores persisted true/false flag.
	if err := store.Flush(); err != nil {
		t.Fatal(err)
	}
	mgr2 := NewSessionManager(&eventLog{}, ws)
	mgr2.branch = func(string) string { return "main" }
	mgr2.AttachStore(NewStateStore(dir))
	if !hasThreadInfoUltracode(mgr2.Roster(), claudeInfo.ThreadID, false) {
		t.Fatalf("reloaded ThreadInfo.Ultracode = true, want false")
	}

	// Non-Claude thread must return an error.
	codexInfo, err := mgr.CreateThread(CreateThreadRequest{
		WorkspaceID: entry.ID,
		Harness:     "codex",
	})
	if err != nil {
		t.Fatal(err)
	}
	codexThread, err := mgr.get(codexInfo.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, codexThread, StateIdle)
	if err := mgr.SetUltracode(codexInfo.ThreadID, true); err == nil {
		t.Fatalf("expected error from SetUltracode on non-Claude thread, got nil")
	}
}

func hasThreadInfoUltracode(roster ThreadRoster, id string, want bool) bool {
	for _, ti := range roster.Threads {
		if ti.ThreadID == id {
			return ti.Ultracode == want
		}
	}
	return false
}

func TestClaudeSDKACPBridgeConfigOptionsAndUltracode(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	bridgeSrc, err := os.ReadFile("claude_sdk_acp.mjs")
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	sdkDir := filepath.Join(tmp, "node_modules", "@anthropic-ai", "claude-agent-sdk")
	if err := os.MkdirAll(sdkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sdkDir, "package.json"), []byte(`{"name":"@anthropic-ai/claude-agent-sdk","type":"module","exports":"./index.mjs"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	stubSDK := `
export function query({ prompt, options }) {
  if (options?.strictMcpConfig) {
    return {
      async supportedModels() {
        return [
          { value: 'default', resolvedModel: 'claude-sonnet-4-5', displayName: 'Sonnet', description: 'Sonnet 4.5 · Default' },
          { value: 'sonnet', resolvedModel: 'claude-sonnet-4-5', displayName: 'Sonnet', description: 'Sonnet 4.5 · Fast' },
          { value: 'opus', resolvedModel: 'claude-opus-4-5', displayName: 'Opus', description: 'Opus 4.5 · Deep' },
        ];
      },
      close() {},
    };
  }
  async function* run() {
    if (prompt && typeof prompt[Symbol.asyncIterator] === 'function') {
      await prompt[Symbol.asyncIterator]().next();
    }
    yield { type: 'system', subtype: 'init', session_id: 'sdk-sess-1' };
    yield {
      type: 'assistant',
      message: {
        content: [{ type: 'text', text: JSON.stringify({ model: options.model || '', effort: options.effort || '', permissionMode: options.permissionMode || '', settings: options.settings || null }) }],
      },
    };
    yield { type: 'result', session_id: 'sdk-sess-1', is_error: false };
  }
  return run();
}
`
	if err := os.WriteFile(filepath.Join(sdkDir, "index.mjs"), []byte(stubSDK), 0o644); err != nil {
		t.Fatal(err)
	}
	bridgePath := filepath.Join(tmp, "claude_sdk_acp.mjs")
	if err := os.WriteFile(bridgePath, bridgeSrc, 0o644); err != nil {
		t.Fatal(err)
	}

	handler := &noopCaptureHandler{}
	client, err := acp.Start(acp.AgentConfig{
		ID:      "claude",
		Command: nodePath,
		Args:    []string{bridgePath},
		Env:     []string{"APEXCODE_CLAUDE_ULTRACODE=1"},
	}, tmp, handler)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	ctx := context.Background()
	if _, err := client.Initialize(ctx, ClientInfo); err != nil {
		t.Fatal(err)
	}
	sess, err := client.NewSession(ctx, tmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(sess.ConfigOptions) != 4 {
		t.Fatalf("session/new configOptions len = %d, want 4 (%+v)", len(sess.ConfigOptions), sess.ConfigOptions)
	}
	ucOpt := findConfigOption(sess.ConfigOptions, "ultracode")
	if ucOpt == nil || ucOpt.CurrentValue != "on" {
		t.Fatalf("initial ultracode option = %+v, want on", ucOpt)
	}

	// session/set_model updates model.
	if err := client.SetModel(ctx, sess.SessionID, "claude-opus-4-5"); err != nil {
		t.Fatal(err)
	}
	// session/set_config_option updates effort & returns configOptions.
	opts, err := client.SetConfigOption(ctx, sess.SessionID, "thought_level", "high")
	if err != nil {
		t.Fatal(err)
	}
	if m := findConfigOption(opts, "model"); m == nil || m.CurrentValue != "claude-opus-4-5" {
		t.Fatalf("model after set_model = %+v, want claude-opus-4-5", m)
	}
	if e := findConfigOption(opts, "thought_level"); e == nil || e.CurrentValue != "high" {
		t.Fatalf("thought_level = %+v, want high", e)
	}

	// Prompt with ultracode=on.
	handler.reset()
	if _, err := client.Prompt(ctx, sess.SessionID, []acp.ContentBlock{acp.TextBlock("hi")}); err != nil {
		t.Fatal(err)
	}
	var got1 struct {
		Model    string         `json:"model"`
		Effort   string         `json:"effort"`
		Settings map[string]any `json:"settings"`
	}
	text1 := handler.text()
	if err := json.Unmarshal([]byte(text1), &got1); err != nil {
		t.Fatalf("unmarshal prompt 1 output %q: %v", text1, err)
	}
	if got1.Model != "claude-opus-4-5" || got1.Effort != "high" || got1.Settings["ultracode"] != true {
		t.Fatalf("prompt 1 options = %+v", got1)
	}

	// Turn ultracode OFF explicitly -> must pass settings.ultracode=false.
	opts, err = client.SetConfigOption(ctx, sess.SessionID, "ultracode", "off")
	if err != nil {
		t.Fatal(err)
	}
	if uc := findConfigOption(opts, "ultracode"); uc == nil || uc.CurrentValue != "off" {
		t.Fatalf("ultracode after off = %+v", uc)
	}
	handler.reset()
	if _, err := client.Prompt(ctx, sess.SessionID, []acp.ContentBlock{acp.TextBlock("bye")}); err != nil {
		t.Fatal(err)
	}
	var got2 struct {
		Settings map[string]any `json:"settings"`
	}
	text2 := handler.text()
	if err := json.Unmarshal([]byte(text2), &got2); err != nil {
		t.Fatalf("unmarshal prompt 2 output %q: %v", text2, err)
	}
	if got2.Settings == nil || got2.Settings["ultracode"] != false {
		t.Fatalf("prompt 2 settings = %+v, want ultracode:false", got2.Settings)
	}

	// session/load returns configOptions too.
	loaded, err := client.LoadSession(ctx, "sdk-sess-1", tmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.ConfigOptions) != 4 {
		t.Fatalf("session/load configOptions len = %d, want 4 (%+v)", len(loaded.ConfigOptions), loaded.ConfigOptions)
	}
}

type noopCaptureHandler struct {
	mu     sync.Mutex
	chunks []string
}

func (h *noopCaptureHandler) reset() {
	h.mu.Lock()
	h.chunks = nil
	h.mu.Unlock()
}

func (h *noopCaptureHandler) text() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.chunks, "")
}

func (h *noopCaptureHandler) SessionUpdate(n acp.SessionNotification) {
	if n.Update.Kind == acp.UpdateAgentMessageChunk {
		if s := n.Update.Chunk.Display(); s != "" {
			h.mu.Lock()
			h.chunks = append(h.chunks, s)
			h.mu.Unlock()
		}
	}
}

func (h *noopCaptureHandler) RequestPermission(context.Context, acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	return acp.RequestPermissionResponse{Outcome: acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}}, nil
}
