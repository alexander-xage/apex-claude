package acp_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"apex/app/internal/acp"
	"apex/app/internal/acp/acptest"
)

func TestMain(m *testing.M) {
	acptest.Intercept()
	os.Exit(m.Run())
}

func fakeAgent(env ...string) acp.AgentConfig {
	return acp.AgentConfig{ID: "fake", Name: "Fake", Command: acptest.Command(), Args: acptest.Args(), Env: acptest.Env(env...)}
}

// handler records updates and answers permission requests with answer.
type handler struct {
	mu      sync.Mutex
	updates []acp.SessionUpdate
	perms   []acp.RequestPermissionRequest
	answer  func(acp.RequestPermissionRequest) acp.RequestPermissionResponse
	permCh  chan struct{}
}

func (h *handler) SessionUpdate(n acp.SessionNotification) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.updates = append(h.updates, n.Update)
}

func (h *handler) RequestPermission(ctx context.Context, req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	h.mu.Lock()
	h.perms = append(h.perms, req)
	h.mu.Unlock()
	if h.permCh != nil {
		h.permCh <- struct{}{}
	}
	if h.answer == nil {
		<-ctx.Done()
		return acp.Cancelled(), nil
	}
	return h.answer(req), nil
}

func (h *handler) snapshot() []acp.SessionUpdate {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]acp.SessionUpdate(nil), h.updates...)
}

func (h *handler) text() string {
	var b strings.Builder
	for _, u := range h.snapshot() {
		if u.Kind == acp.UpdateAgentMessageChunk {
			b.WriteString(u.Chunk.Display())
		}
	}
	return b.String()
}

// session starts the fake agent and opens a session.
func session(t *testing.T, h acp.Handler, env ...string) *acp.Client {
	t.Helper()
	c, err := acp.Start(fakeAgent(env...), t.TempDir(), h)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	init, err := c.Initialize(ctx, acp.Implementation{Name: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if init.AgentInfo == nil || init.AgentInfo.Name != "Fake ACP Agent" {
		t.Fatalf("agentInfo = %+v", init.AgentInfo)
	}
	sess, err := c.NewSession(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if sess.SessionID != acptest.SessionID || sess.Models.CurrentModelID != "fake-pro" || sess.Modes.CurrentModeID != "default" {
		t.Fatalf("session = %+v", sess)
	}
	return c
}

func prompt(t *testing.T, c *acp.Client, text string) acp.StopReason {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reason, err := c.Prompt(ctx, acptest.SessionID, []acp.ContentBlock{acp.TextBlock(text)})
	if err != nil {
		t.Fatal(err)
	}
	return reason
}

func TestStreamingChunksArriveInOrderBeforeTurnEnds(t *testing.T) {
	h := &handler{}
	c := session(t, h)
	if r := prompt(t, c, acptest.PromptStream); r != acp.StopEndTurn {
		t.Fatalf("stopReason = %q", r)
	}
	var kinds []string
	for _, u := range h.snapshot() {
		kinds = append(kinds, u.Kind)
	}
	want := "agent_thought_chunk agent_thought_chunk agent_message_chunk agent_message_chunk available_commands_update " +
		"user_message_chunk some_future_kind agent_message_chunk agent_message_chunk current_mode_update"
	if got := strings.Join(kinds, " "); got != want {
		t.Fatalf("kinds:\n got %s\nwant %s", got, want)
	}
	if got := h.text(); got != "Hello world[image]" {
		t.Fatalf("text = %q", got)
	}
	ups := h.snapshot()
	if ups[0].Chunk.Text != "Thinking " || ups[9].CurrentModeID != "plan" || len(ups[6].Raw) == 0 {
		t.Fatalf("decoded wrong: %+v / %+v / %+v", ups[0], ups[9], ups[6])
	}
	// Multi-turn on one session.
	if r := prompt(t, c, "hi"); r != acp.StopEndTurn || !strings.HasSuffix(h.text(), "echo: hi") {
		t.Fatalf("second turn: %q %q", r, h.text())
	}
}

func TestToolCallsUpdatesDiffsAndPlanDecode(t *testing.T) {
	h := &handler{}
	c := session(t, h)
	prompt(t, c, acptest.PromptTool)
	ups := h.snapshot()
	if len(ups) != 6 {
		t.Fatalf("got %d updates", len(ups))
	}
	call := ups[0].ToolCall
	if ups[0].Kind != acp.UpdateToolCall || call.ToolCallID != "t1" || *call.Title != "Edit main.go" || *call.Kind != "edit" ||
		*call.Status != "pending" || (*call.Locations)[0].Path != "/w/main.go" || *(*call.Locations)[0].Line != 3 ||
		string(call.RawInput) != `{"path":"/w/main.go"}` {
		t.Fatalf("tool_call = %+v", call)
	}
	if u := ups[1].ToolCall; u.Title != nil || u.Content != nil || *u.Status != "in_progress" {
		t.Fatalf("partial update decoded absent fields: %+v", u)
	}
	done := ups[2].ToolCall
	content := *done.Content
	if *done.Status != "completed" || content[0].Type != "diff" || content[0].Path != "/w/main.go" ||
		*content[0].OldText != "a\n" || content[0].NewText != "b\n" || content[1].Content.Display() != "edited" ||
		string(done.RawOutput) != `{"ok":true}` {
		t.Fatalf("completed update = %+v", done)
	}
	if ups[3].ToolCall.ToolCallID != "t9" {
		t.Fatalf("orphan update = %+v", ups[3].ToolCall)
	}
	if p := ups[4].Plan; len(p) != 2 || p[0].Content != "step one" || p[0].Priority != "high" || p[1].Status != "pending" {
		t.Fatalf("plan = %+v", p)
	}
}

func TestOneMebibyteChunk(t *testing.T) {
	h := &handler{}
	c := session(t, h)
	prompt(t, c, acptest.PromptBig)
	if n := len(h.text()); n != acptest.BigSize {
		t.Fatalf("chunk length = %d, want %d", n, acptest.BigSize)
	}
}

func TestPermissionRoundTrip(t *testing.T) {
	for _, tc := range []struct{ option, want string }{
		{"allow-once", "allowed:allow-once"},
		{"allow-always", "allowed:allow-always"},
		{"reject-once", "rejected:reject-once"},
	} {
		t.Run(tc.option, func(t *testing.T) {
			h := &handler{answer: func(acp.RequestPermissionRequest) acp.RequestPermissionResponse { return acp.Selected(tc.option) }}
			c := session(t, h)
			if r := prompt(t, c, acptest.PromptPermission); r != acp.StopEndTurn {
				t.Fatalf("stopReason = %q", r)
			}
			if got := h.text(); got != tc.want {
				t.Fatalf("text = %q, want %q", got, tc.want)
			}
			req := h.perms[0]
			if req.SessionID != acptest.SessionID || req.ToolCall.ToolCallID != "t2" || len(req.Options) != 4 ||
				req.Options[1].Kind != acp.OptionAllowAlways || req.Options[2].OptionID != "reject-once" {
				t.Fatalf("permission request = %+v", req)
			}
		})
	}
}

func TestCancelEndsTurnWithCancelled(t *testing.T) {
	h := &handler{}
	c := session(t, h)
	res := make(chan acp.StopReason, 1)
	go func() { res <- prompt(t, c, acptest.PromptHang) }()
	waitFor(t, func() bool { return h.text() == "working" })
	if err := c.Cancel(acptest.SessionID); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-res:
		if r != acp.StopCancelled {
			t.Fatalf("stopReason = %q", r)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("turn never ended")
	}
}

func TestCancelledPermissionCancelsTurn(t *testing.T) {
	h := &handler{answer: func(acp.RequestPermissionRequest) acp.RequestPermissionResponse { return acp.Cancelled() }}
	c := session(t, h)
	if r := prompt(t, c, acptest.PromptPermission); r != acp.StopCancelled {
		t.Fatalf("stopReason = %q", r)
	}
}

func TestCrashMidTurnFailsPromptWithExitReason(t *testing.T) {
	h := &handler{}
	c := session(t, h)
	_, err := c.Prompt(context.Background(), acptest.SessionID, []acp.ContentBlock{acp.TextBlock(acptest.PromptCrash)})
	if !errors.Is(err, acp.ErrClosed) {
		t.Fatalf("err = %v, want ErrClosed", err)
	}
	select {
	case <-c.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("Done never closed")
	}
	if err := c.ExitErr(); err == nil || !strings.Contains(err.Error(), "exit status 3") {
		t.Fatalf("exit err = %v", err)
	}
	if r := c.ExitReason(); !strings.Contains(r, "boom: fatal error") {
		t.Fatalf("exit reason = %q", r)
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Fatalf("prompt error lacks the exit reason: %v", err)
	}
}

func TestCrashWhileAskingPermissionCancelsHandlerCtx(t *testing.T) {
	signal := t.TempDir() + "/go"
	h := &handler{permCh: make(chan struct{}, 1)} // nil answer: blocks on ctx
	c := session(t, h, acptest.EnvSignal+"="+signal)
	errc := make(chan error, 1)
	go func() {
		_, err := c.Prompt(context.Background(), acptest.SessionID, []acp.ContentBlock{acp.TextBlock(acptest.PromptPermissionCrash)})
		errc <- err
	}()
	<-h.permCh
	if err := os.WriteFile(signal, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := <-errc; !errors.Is(err, acp.ErrClosed) {
		t.Fatalf("err = %v", err)
	}
	<-c.Done()
}

func TestAuthRequiredIsExplained(t *testing.T) {
	c, err := acp.Start(fakeAgent(acptest.EnvAuthFail+"=1"), t.TempDir(), &handler{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()
	if _, err := c.Initialize(ctx, acp.Implementation{Name: "test"}); err != nil {
		t.Fatal(err)
	}
	_, err = c.NewSession(ctx, t.TempDir())
	var rpcErr *acp.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != acp.CodeAuthRequired || !strings.Contains(err.Error(), "authentication") {
		t.Fatalf("err = %v", err)
	}
}

func TestCloseIsGracefulAndIdempotent(t *testing.T) {
	c := session(t, &handler{})
	start := time.Now()
	c.Close()
	c.Close()
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("graceful close took %v", d)
	}
	if err := c.ExitErr(); err != nil {
		t.Fatalf("exit err = %v", err)
	}
	if _, err := c.Prompt(context.Background(), acptest.SessionID, nil); !errors.Is(err, acp.ErrClosed) {
		t.Fatalf("prompt after close = %v", err)
	}
}

func TestCloseKillsStubbornAgent(t *testing.T) {
	defer acp.SetShutdownTimings(100*time.Millisecond, 100*time.Millisecond, 500*time.Millisecond)()
	c := session(t, &handler{}, acptest.EnvStubborn+"=1")
	done := make(chan struct{})
	go func() { c.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Close never returned for an agent ignoring EOF and SIGTERM")
	}
	err := c.ExitErr()
	if err == nil {
		t.Fatal("exit err = nil, want terminated process error")
	}
	if runtime.GOOS != "windows" && !strings.Contains(err.Error(), "killed") {
		t.Fatalf("exit err = %v, want killed", err)
	}
}

func TestStartFailsForMissingBinary(t *testing.T) {
	_, err := acp.Start(acp.AgentConfig{Command: "/nonexistent/agent"}, t.TempDir(), &handler{})
	if err == nil {
		t.Fatal("want error")
	}
}

func TestStartOnCleanupRunsOnce(t *testing.T) {
	t.Run("empty command", func(t *testing.T) {
		var mu sync.Mutex
		calls := 0
		cfg := acp.AgentConfig{
			OnCleanup: func() {
				mu.Lock()
				calls++
				mu.Unlock()
			},
		}
		if _, err := acp.Start(cfg, t.TempDir(), &handler{}); err == nil {
			t.Fatal("expected error for empty command")
		}
		mu.Lock()
		got := calls
		mu.Unlock()
		if got != 1 {
			t.Fatalf("OnCleanup calls = %d, want 1", got)
		}
	})

	t.Run("missing binary", func(t *testing.T) {
		var mu sync.Mutex
		calls := 0
		cfg := acp.AgentConfig{
			Command: "/nonexistent/agent-cleanup-test",
			OnCleanup: func() {
				mu.Lock()
				calls++
				mu.Unlock()
			},
		}
		if _, err := acp.Start(cfg, t.TempDir(), &handler{}); err == nil {
			t.Fatal("expected error for missing binary")
		}
		mu.Lock()
		got := calls
		mu.Unlock()
		if got != 1 {
			t.Fatalf("OnCleanup calls = %d, want 1", got)
		}
	})

	t.Run("graceful close completes cleanup before return", func(t *testing.T) {
		var mu sync.Mutex
		calls := 0
		done := make(chan struct{}, 1)
		cfg := fakeAgent()
		cfg.OnCleanup = func() {
			time.Sleep(20 * time.Millisecond)
			mu.Lock()
			calls++
			mu.Unlock()
			done <- struct{}{}
		}
		c, err := acp.Start(cfg, t.TempDir(), &handler{})
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
		c.Close()
		select {
		case <-done:
		default:
			t.Fatal("OnCleanup had not completed when Close returned")
		}
		mu.Lock()
		got := calls
		mu.Unlock()
		if got != 1 {
			t.Fatalf("OnCleanup calls = %d, want 1", got)
		}
	})

	t.Run("crash exit completes cleanup before Done closes", func(t *testing.T) {
		var mu sync.Mutex
		calls := 0
		cfg := fakeAgent()
		cfg.OnCleanup = func() {
			time.Sleep(20 * time.Millisecond)
			mu.Lock()
			calls++
			mu.Unlock()
		}
		c, err := acp.Start(cfg, t.TempDir(), &handler{})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := c.Initialize(ctx, acp.Implementation{Name: "test"}); err != nil {
			t.Fatal(err)
		}
		if _, err := c.NewSession(ctx, t.TempDir()); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Prompt(ctx, acptest.SessionID, []acp.ContentBlock{acp.TextBlock(acptest.PromptCrash)}); !errors.Is(err, acp.ErrClosed) {
			t.Fatalf("err = %v, want ErrClosed", err)
		}
		<-c.Done()
		mu.Lock()
		got := calls
		mu.Unlock()
		if got != 1 {
			t.Fatalf("OnCleanup calls = %d, want 1", got)
		}
	})
}

func TestNewSessionMCPWireFormatAndCapabilities(t *testing.T) {
	t.Run("advertises http mcp and serializes exact wire keys without null", func(t *testing.T) {
		h := &handler{}
		c, err := acp.Start(fakeAgent(), t.TempDir(), h)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		init, err := c.Initialize(ctx, acp.Implementation{Name: "test"})
		if err != nil {
			t.Fatal(err)
		}
		if !init.SupportsHTTPMCP() {
			t.Fatalf("expected SupportsHTTPMCP() == true, caps=%s", string(init.AgentCapabilities))
		}
		_, err = c.NewSession(ctx, t.TempDir(),
			acp.McpServer{
				Type: "http",
				Name: "apexcode",
				URL:  "http://127.0.0.1:43210/mcp",
				Headers: []acp.HTTPHeader{
					{Name: "Authorization", Value: "Bearer secret-tok"},
				},
			},
			acp.McpServer{
				Type:    "http",
				Name:    "noheaders",
				URL:     "http://127.0.0.1:43210/other",
				Headers: nil,
			},
		)
		if err != nil {
			t.Fatal(err)
		}
		prompt(t, c, acptest.PromptInspectMCP)
		want := `[{"type":"http","name":"apexcode","url":"http://127.0.0.1:43210/mcp","headers":[{"name":"Authorization","value":"Bearer secret-tok"}]},{"type":"http","name":"noheaders","url":"http://127.0.0.1:43210/other","headers":[]}]`
		if got := h.text(); got != want {
			t.Fatalf("wire mcpServers:\n got %s\nwant %s", got, want)
		}
	})

	t.Run("empty mcpServers marshals as empty array and EnvNoMCPHTTP disables capability", func(t *testing.T) {
		h := &handler{}
		c, err := acp.Start(fakeAgent(acptest.EnvNoMCPHTTP+"=1"), t.TempDir(), h)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		init, err := c.Initialize(ctx, acp.Implementation{Name: "test"})
		if err != nil {
			t.Fatal(err)
		}
		if init.SupportsHTTPMCP() {
			t.Fatalf("expected SupportsHTTPMCP() == false, caps=%s", string(init.AgentCapabilities))
		}
		if _, err := c.NewSession(ctx, t.TempDir()); err != nil {
			t.Fatal(err)
		}
		prompt(t, c, acptest.PromptInspectMCP)
		if got := h.text(); got != "[]" {
			t.Fatalf("wire mcpServers = %s, want []", got)
		}
	})
}

func TestLoadSessionCapabilityAndWireContract(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{``, false},
		{`invalid`, false},
		{`{"loadSession":false}`, false},
		{`{"loadSession":true}`, true},
		{`{"load_session":true}`, true},
	}
	for _, tc := range cases {
		got := (acp.InitializeResponse{AgentCapabilities: json.RawMessage(tc.raw)}).SupportsLoadSession()
		if got != tc.want {
			t.Fatalf("SupportsLoadSession(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}

	t.Run("loads prior session with MCP servers and runs turn", func(t *testing.T) {
		h := &handler{}
		c, err := acp.Start(fakeAgent(acptest.EnvLoadSession+"=1", acptest.EnvLoadSessionReplay+"=1"), t.TempDir(), h)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		init, err := c.Initialize(ctx, acp.Implementation{Name: "test"})
		if err != nil {
			t.Fatal(err)
		}
		if !init.SupportsLoadSession() {
			t.Fatalf("expected SupportsLoadSession() == true, caps=%s", string(init.AgentCapabilities))
		}
		if _, err := c.LoadSession(ctx, "  ", t.TempDir()); err == nil {
			t.Fatal("expected empty sessionId to be rejected")
		}
		loaded, err := c.LoadSession(ctx, "prior-sess-42", t.TempDir(), acp.McpServer{
			Type:    "http",
			Name:    "apexcode",
			URL:     "http://127.0.0.1:43210/mcp",
			Headers: nil,
		})
		if err != nil {
			t.Fatal(err)
		}
		if loaded.SessionID != "prior-sess-42" || loaded.Models == nil || loaded.Models.CurrentModelID != "fake-pro" {
			t.Fatalf("loaded = %+v", loaded)
		}
		if !strings.Contains(h.text(), "replayed assistant chunk") {
			t.Fatalf("expected replay chunk before LoadSession returned, got %q", h.text())
		}
		reason, err := c.Prompt(ctx, loaded.SessionID, []acp.ContentBlock{acp.TextBlock(acptest.PromptInspectSession)})
		if err != nil || reason != acp.StopEndTurn || !strings.HasSuffix(h.text(), "session=prior-sess-42") {
			t.Fatalf("prompt after load = %v, %v, text=%q", reason, err, h.text())
		}
	})

	t.Run("auth required on session/load wraps guidance", func(t *testing.T) {
		c, err := acp.Start(fakeAgent(acptest.EnvLoadSession+"=1", acptest.EnvAuthFail+"=1"), t.TempDir(), &handler{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := c.Initialize(ctx, acp.Implementation{Name: "test"}); err != nil {
			t.Fatal(err)
		}
		_, err = c.LoadSession(ctx, "prior-sess-42", t.TempDir())
		var rpcErr *acp.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != acp.CodeAuthRequired || !strings.Contains(err.Error(), "authentication") {
			t.Fatalf("err = %v", err)
		}
	})
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition never held")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
