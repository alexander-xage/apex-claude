package mcpbroker_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"apex/app/internal/mcpbroker"
)

type stubBackend struct {
	mu       sync.Mutex
	callers  []string
	blockCh  chan struct{} // closed when a blocking call enters
	errToRet error
	nudges   map[string][]string
}

func (s *stubBackend) DrainSteerNudge(threadID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.nudges) == 0 {
		return nil
	}
	out := s.nudges[threadID]
	delete(s.nudges, threadID)
	return out
}

func (s *stubBackend) record(caller string) {
	s.mu.Lock()
	s.callers = append(s.callers, caller)
	s.mu.Unlock()
}

func (s *stubBackend) ListSessions(ctx context.Context, caller string, args mcpbroker.ListSessionsArgs) (mcpbroker.ListSessionsResult, error) {
	s.record("list:" + caller)
	if s.blockCh != nil {
		close(s.blockCh)
		<-ctx.Done()
		return mcpbroker.ListSessionsResult{}, ctx.Err()
	}
	if s.errToRet != nil {
		return mcpbroker.ListSessionsResult{}, s.errToRet
	}
	return mcpbroker.ListSessionsResult{
		CallerThreadID: caller,
		Sessions: []mcpbroker.SessionSummary{
			{ThreadID: caller, Title: "Orch", WorkspaceID: args.WorkspaceID, Harness: "agy", State: "running", Cwd: "/repo"},
		},
	}, nil
}

func (s *stubBackend) SendMessage(_ context.Context, caller string, args mcpbroker.SendMessageArgs) (mcpbroker.SendMessageResult, error) {
	s.record("send:" + caller)
	if s.errToRet != nil {
		return mcpbroker.SendMessageResult{}, s.errToRet
	}
	return mcpbroker.SendMessageResult{
		Delivered:    true,
		Delivery:     "woken",
		FromThreadID: caller,
		ToThreadID:   args.To,
		ToTitle:      "Peer",
	}, nil
}

func (s *stubBackend) LaunchThread(_ context.Context, caller string, args mcpbroker.LaunchThreadArgs) (mcpbroker.LaunchThreadResult, error) {
	s.record("launch:" + caller)
	if s.errToRet != nil {
		return mcpbroker.LaunchThreadResult{}, s.errToRet
	}
	return mcpbroker.LaunchThreadResult{
		ThreadID:    "t10",
		Title:       args.Title,
		WorkspaceID: args.WorkspaceID,
		Harness:     args.Harness,
		Cwd:         "/repo",
		State:       "idle",
	}, nil
}

func (s *stubBackend) SpawnSubagent(_ context.Context, caller string, args mcpbroker.SpawnSubagentArgs) (mcpbroker.SpawnSubagentResult, error) {
	s.record("subagent:" + caller)
	if s.errToRet != nil {
		return mcpbroker.SpawnSubagentResult{}, s.errToRet
	}
	return mcpbroker.SpawnSubagentResult{
		ThreadID:       "t11",
		ParentThreadID: caller,
		Title:          args.Title,
		Harness:        args.Harness,
		Cwd:            "/repo",
		Mode:           "cross-acp",
		State:          "running",
	}, nil
}

func (s *stubBackend) SpawnInternalSubagent(_ context.Context, caller string, args mcpbroker.SpawnSubagentArgs) (mcpbroker.SpawnSubagentResult, error) {
	s.record("internal_subagent:" + caller)
	if s.errToRet != nil {
		return mcpbroker.SpawnSubagentResult{}, s.errToRet
	}
	return mcpbroker.SpawnSubagentResult{
		ThreadID:       "t12",
		ParentThreadID: caller,
		Title:          args.Title,
		Harness:        "agy",
		Cwd:            "/repo",
		Mode:           "internal",
		State:          "running",
	}, nil
}

func (s *stubBackend) DelegateWorker(_ context.Context, caller string, args mcpbroker.DelegateWorkerArgs) (mcpbroker.DelegateWorkerResult, error) {
	s.record("delegate:" + caller)
	if s.errToRet != nil {
		return mcpbroker.DelegateWorkerResult{}, s.errToRet
	}
	return mcpbroker.DelegateWorkerResult{
		WorkerID:       "001",
		ThreadID:       "t2",
		ParentThreadID: caller,
		Title:          "worker 001 (" + args.Slug + ")",
		Harness:        "claude",
		Branch:         "apex/001-" + args.Slug,
		Base:           "feat/apexcode",
		WorktreePath:   "/repo/.apex/workers/001",
		RepoPath:       "/repo",
		State:          "running",
	}, nil
}

func (s *stubBackend) WorkerStatus(_ context.Context, caller string, _ mcpbroker.WorkerStatusArgs) (mcpbroker.WorkerStatusResult, error) {
	s.record("status:" + caller)
	if s.errToRet != nil {
		return mcpbroker.WorkerStatusResult{}, s.errToRet
	}
	return mcpbroker.WorkerStatusResult{
		Workers: []mcpbroker.DelegatedWorkerStatus{
			{WorkerID: "001", ThreadID: "t2", State: "idle", WorkerState: "active", Branch: "apex/001-x", Ahead: 1, Dirty: 0, LastOutput: "ok"},
		},
	}, nil
}

func (s *stubBackend) GetAppState(_ context.Context, caller string) (mcpbroker.AppStateResult, error) {
	s.record("app_state:" + caller)
	if s.errToRet != nil {
		return mcpbroker.AppStateResult{}, s.errToRet
	}
	return mcpbroker.AppStateResult{ActiveWorkspaceID: "w1"}, nil
}

func (s *stubBackend) ConfigureSettings(_ context.Context, caller string, _ mcpbroker.ConfigureSettingsArgs) (mcpbroker.ConfigureSettingsResult, error) {
	s.record("configure:" + caller)
	if s.errToRet != nil {
		return mcpbroker.ConfigureSettingsResult{}, s.errToRet
	}
	return mcpbroker.ConfigureSettingsResult{UIPrefs: map[string]any{"theme": "dark-tui"}}, nil
}

func (s *stubBackend) ManageAppWindow(_ context.Context, caller string, args mcpbroker.ManageAppWindowArgs) (mcpbroker.ManageAppWindowResult, error) {
	s.record("window:" + caller)
	if s.errToRet != nil {
		return mcpbroker.ManageAppWindowResult{}, s.errToRet
	}
	return mcpbroker.ManageAppWindowResult{Action: args.Action, OK: true}, nil
}

func (s *stubBackend) ManageMCPServers(_ context.Context, caller string, args mcpbroker.ManageMCPServersArgs) (mcpbroker.ManageMCPServersResult, error) {
	s.record("mcp:" + caller)
	if s.errToRet != nil {
		return mcpbroker.ManageMCPServersResult{}, s.errToRet
	}
	return mcpbroker.ManageMCPServersResult{Action: args.Action, Servers: []any{}}, nil
}

func (s *stubBackend) ReadApexCodeGuide(_ context.Context, caller string, args mcpbroker.ReadApexCodeGuideArgs) (mcpbroker.ReadApexCodeGuideResult, error) {
	s.record("guide:" + caller)
	if s.errToRet != nil {
		return mcpbroker.ReadApexCodeGuideResult{}, s.errToRet
	}
	return mcpbroker.ReadApexCodeGuideResult{Topic: args.Topic, Content: "# Guide"}, nil
}

func (s *stubBackend) OpenFile(_ context.Context, caller string, args mcpbroker.OpenFileArgs) (mcpbroker.OpenFileResult, error) {
	s.record("open_file:" + caller + ":" + args.Path)
	if s.errToRet != nil {
		return mcpbroker.OpenFileResult{}, s.errToRet
	}
	mode := args.Mode
	if mode == "" {
		mode = "tab"
	}
	return mcpbroker.OpenFileResult{OK: true, Path: args.Path, RootPath: "/tmp", Mode: mode}, nil
}

func startStubBroker(t *testing.T, sb *stubBackend) *mcpbroker.Broker {
	t.Helper()
	b, err := mcpbroker.Start(sb)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func doReq(t *testing.T, method, url, token, host, origin string, body []byte) (int, []byte, http.Header) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	if host != "" {
		req.Host = host
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, raw, resp.Header
}

func TestAuthHostAndOriginSecurityGuards(t *testing.T) {
	sb := &stubBackend{}
	b := startStubBroker(t, sb)
	if !strings.HasPrefix(b.Addr(), "127.0.0.1:") {
		t.Fatalf("broker bound to non-loopback addr %q", b.Addr())
	}

	tok1, err := b.IssueToken("t1")
	if err != nil {
		t.Fatal(err)
	}
	ping := []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)

	t.Run("401 with missing token regardless of Host or Origin", func(t *testing.T) {
		code, _, hdr := doReq(t, http.MethodPost, b.URL(), "", "evil.example.com", "https://evil.example.com", ping)
		if code != http.StatusUnauthorized || hdr.Get("WWW-Authenticate") != "Bearer" {
			t.Fatalf("got HTTP %d www-auth=%q, want 401 Bearer", code, hdr.Get("WWW-Authenticate"))
		}
	})

	t.Run("401 with bad or malformed token regardless of Host", func(t *testing.T) {
		bad := "Bearer " + strings.Repeat("a", 64)
		code, _, _ := doReq(t, http.MethodPost, b.URL(), bad, "evil.example.com:8080", "", ping)
		if code != http.StatusUnauthorized {
			t.Fatalf("got HTTP %d, want 401", code)
		}
		code, _, _ = doReq(t, http.MethodPost, b.URL(), "Basic dXNlcjpwYXNz", "", "", ping)
		if code != http.StatusUnauthorized {
			t.Fatalf("got HTTP %d, want 401", code)
		}
	})

	t.Run("401 with revoked or rotated token", func(t *testing.T) {
		tok2, err := b.IssueToken("t2")
		if err != nil {
			t.Fatal(err)
		}
		b.RevokeThread("t2")
		code, _, _ := doReq(t, http.MethodPost, b.URL(), "Bearer "+tok2, "", "", ping)
		if code != http.StatusUnauthorized {
			t.Fatalf("revoked token got HTTP %d, want 401", code)
		}

		// Rotating t1's token revokes the previous t1 token.
		oldTok1 := tok1
		tok1, err = b.IssueToken("t1")
		if err != nil {
			t.Fatal(err)
		}
		code, _, _ = doReq(t, http.MethodPost, b.URL(), "Bearer "+oldTok1, "", "", ping)
		if code != http.StatusUnauthorized {
			t.Fatalf("rotated old token got HTTP %d, want 401", code)
		}
	})

	t.Run("403 with foreign Host", func(t *testing.T) {
		for _, badHost := range []string{"evil.example.com", "evil.example.com:8080", "192.168.1.5:9000", "127.0.0.1:"} {
			code, _, _ := doReq(t, http.MethodPost, b.URL(), "Bearer "+tok1, badHost, "", ping)
			if code != http.StatusForbidden {
				t.Fatalf("Host %q got HTTP %d, want 403", badHost, code)
			}
		}
	})

	t.Run("403 with foreign Origin", func(t *testing.T) {
		for _, badOrigin := range []string{"https://evil.example.com", "http://192.168.1.1:3000", "null", "file:///tmp/a.html"} {
			code, _, _ := doReq(t, http.MethodPost, b.URL(), "Bearer "+tok1, "", badOrigin, ping)
			if code != http.StatusForbidden {
				t.Fatalf("Origin %q got HTTP %d, want 403", badOrigin, code)
			}
		}
	})

	t.Run("200 with localhost Host variants and localhost Origins", func(t *testing.T) {
		_, port, _ := net.SplitHostPort(b.Addr())
		for _, okHost := range []string{"127.0.0.1:" + port, "127.0.0.1", "localhost:" + port, "LOCALHOST"} {
			code, _, _ := doReq(t, http.MethodPost, b.URL(), "Bearer "+tok1, okHost, "http://localhost:5173", ping)
			if code != http.StatusOK {
				t.Fatalf("Host %q got HTTP %d, want 200", okHost, code)
			}
		}
	})
}

func TestStreamableHTTPProtocolAndToolDispatch(t *testing.T) {
	sb := &stubBackend{}
	b := startStubBroker(t, sb)
	tokA, _ := b.IssueToken("t1")
	tokB, _ := b.IssueToken("t9")

	// 1. initialize version negotiation
	code, raw, _ := doReq(t, http.MethodPost, b.URL(), "Bearer "+tokA, "", "",
		[]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`))
	if code != http.StatusOK || !strings.Contains(string(raw), `"protocolVersion":"2025-03-26"`) {
		t.Fatalf("initialize: code=%d body=%s", code, string(raw))
	}

	// 2. notifications/initialized -> 202 Accepted with empty body
	code, raw, _ = doReq(t, http.MethodPost, b.URL(), "Bearer "+tokA, "", "",
		[]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	if code != http.StatusAccepted || len(raw) != 0 {
		t.Fatalf("notifications/initialized: code=%d body=%q", code, string(raw))
	}

	// 3. GET /mcp -> 405 Method Not Allowed, DELETE /mcp -> 204 No Content
	code, _, hdr := doReq(t, http.MethodGet, b.URL(), "Bearer "+tokA, "", "", nil)
	if code != http.StatusMethodNotAllowed || !strings.Contains(hdr.Get("Allow"), "POST") {
		t.Fatalf("GET /mcp: code=%d allow=%q", code, hdr.Get("Allow"))
	}
	code, _, _ = doReq(t, http.MethodDelete, b.URL(), "Bearer "+tokA, "", "", nil)
	if code != http.StatusNoContent {
		t.Fatalf("DELETE /mcp: code=%d, want 204", code)
	}

	// 4. tools/list lists all 4 CP5 tools
	code, raw, _ = doReq(t, http.MethodPost, b.URL(), "Bearer "+tokA, "", "",
		[]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	if code != http.StatusOK {
		t.Fatalf("tools/list HTTP %d", code)
	}
	for _, tool := range []string{
		"list_sessions", "send_message", "launch_thread", "spawn_subagent", "spawn_internal_subagent",
		"delegate_worker", "worker_status", "get_app_state", "configure_settings", "manage_app_window",
		"manage_mcp_servers", "read_apexcode_guide",
	} {
		if !strings.Contains(string(raw), `"`+tool+`"`) {
			t.Fatalf("tools/list missing %s: %s", tool, string(raw))
		}
	}

	// 5. tools/call binds callerThreadID from token (t1 vs t9), not from arguments
	for _, tc := range []struct {
		tok  string
		body string
		want string
	}{
		{"Bearer " + tokA, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_sessions","arguments":{"workspaceId":"w1"}}}`, `"callerThreadId":"t1"`},
		{"Bearer " + tokB, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"send_message","arguments":{"to":"t1","body":"hi"}}}`, `"fromThreadId":"t9"`},
		{"Bearer " + tokA, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"delegate_worker","arguments":{"slug":"auth","brief":"do it"}}}`, `"parentThreadId":"t1"`},
		{"Bearer " + tokA, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"worker_status"}}`, `"workerId":"001"`},
	} {
		code, raw, _ = doReq(t, http.MethodPost, b.URL(), tc.tok, "", "", []byte(tc.body))
		if code != http.StatusOK || !strings.Contains(string(raw), tc.want) {
			t.Fatalf("call %s -> code=%d body=%s", tc.body, code, string(raw))
		}
	}

	// 6. Domain errors become MCP tool results with isError:true; unknown tools/fields become JSON-RPC -32602.
	sb.errToRet = errors.New("[workers-disabled] mono-harness repo")
	code, raw, _ = doReq(t, http.MethodPost, b.URL(), "Bearer "+tokA, "", "",
		[]byte(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"delegate_worker","arguments":{"slug":"x","brief":"y"}}}`))
	if code != http.StatusOK || !strings.Contains(string(raw), `"isError":true`) || !strings.Contains(string(raw), "workers-disabled") {
		t.Fatalf("domain error: code=%d body=%s", code, string(raw))
	}
	sb.errToRet = nil

	code, raw, _ = doReq(t, http.MethodPost, b.URL(), "Bearer "+tokA, "", "",
		[]byte(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"send_message","arguments":{"to":"t2","body":"hi","bogus":1}}}`))
	var errResp struct {
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &errResp)
	if code != http.StatusOK || errResp.Error == nil || errResp.Error.Code != -32602 {
		t.Fatalf("unknown field should return -32602: code=%d body=%s", code, string(raw))
	}
}

func TestShutdownUnblocksInFlightToolCallAndClosesPortIdempotently(t *testing.T) {
	sb := &stubBackend{blockCh: make(chan struct{})}
	b, err := mcpbroker.Start(sb)
	if err != nil {
		t.Fatal(err)
	}
	addr := b.Addr()
	tok, err := b.IssueToken("t1")
	if err != nil {
		t.Fatal(err)
	}

	reqDone := make(chan struct{})
	go func() {
		defer close(reqDone)
		req, _ := http.NewRequest(http.MethodPost, b.URL(),
			strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_sessions"}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
	}()

	// Wait until the handler is actively blocked inside tools/call.
	select {
	case <-sb.blockCh:
	case <-time.After(5 * time.Second):
		t.Fatal("tools/call never entered backend")
	}

	start := time.Now()
	if err := b.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	// Idempotent second & concurrent closes.
	if err := b.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Close took too long (%v) with blocked tools/call", elapsed)
	}

	select {
	case <-reqDone:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight HTTP request did not finish after Close")
	}

	// Issuing tokens after Close is refused, and the TCP port is closed.
	if _, err := b.IssueToken("t2"); !errors.Is(err, mcpbroker.ErrBrokerClosed) {
		t.Fatalf("IssueToken after Close = %v, want ErrBrokerClosed", err)
	}
	if conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond); err == nil {
		_ = conn.Close()
		t.Fatalf("port %s still accepting connections after Close", addr)
	}
}

func TestSteerNudgeAppendedToToolCallResult(t *testing.T) {
	sb := &stubBackend{
		nudges: map[string][]string{
			"t-steer": {"keep the legacy API", "add unit tests too"},
		},
	}
	b, err := mcpbroker.Start(sb)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })

	tok, err := b.IssueToken("t-steer")
	if err != nil {
		t.Fatalf("IssueToken: %v", err)
	}

	req, _ := http.NewRequest(http.MethodPost, b.URL(),
		strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"list_sessions"}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	var rpcResp struct {
		Result struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &rpcResp); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, body)
	}
	if len(rpcResp.Result.Content) != 2 {
		t.Fatalf("expected 2 content blocks (tool result + steer nudge), got %d: %+v", len(rpcResp.Result.Content), rpcResp.Result.Content)
	}
	nudgeText := rpcResp.Result.Content[1].Text
	if !strings.Contains(nudgeText, "<user_steer_nudge>") ||
		!strings.Contains(nudgeText, "keep the legacy API") ||
		!strings.Contains(nudgeText, "add unit tests too") {
		t.Fatalf("unexpected steer nudge block: %q", nudgeText)
	}
}
