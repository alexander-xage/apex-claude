package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"apex/app/internal/acp"
	"apex/app/internal/acp/acptest"
	"apex/app/internal/mcpbroker"
)

type cp5Recorder struct {
	recorder
	apexMu sync.Mutex
	apex   []ApexChangedEvent
}

func (r *cp5Recorder) Emit(event string, data any) {
	if event == EventApexChanged {
		r.apexMu.Lock()
		r.apex = append(r.apex, data.(ApexChangedEvent))
		r.apexMu.Unlock()
		return
	}
	r.recorder.Emit(event, data)
}

func (r *cp5Recorder) apexEvents() []ApexChangedEvent {
	r.apexMu.Lock()
	defer r.apexMu.Unlock()
	return slices.Clone(r.apex)
}

func cp5Lookup(id string) (acp.AgentConfig, error) {
	var env []string
	name, badge := "Fake", "FAK"
	switch id {
	case "", "fake":
		id = "fake"
	case "fake2":
		name, badge = "Fake Two", "FK2"
	case "nomcp":
		name, badge = "No MCP", "NMC"
		env = []string{acptest.EnvNoMCPHTTP + "=1"}
	case "slow":
		name, badge = "Slow Init", "SLW"
		env = []string{acptest.EnvSlowInitMs + "=120"}
	case "slow-authfail":
		name, badge = "Slow AuthFail", "SAF"
		env = []string{acptest.EnvSlowInitMs + "=120", acptest.EnvAuthFail + "=1"}
	case "hang":
		env = []string{acptest.EnvHangInit + "=1"}
	case "authfail":
		env = []string{acptest.EnvAuthFail + "=1"}
	default:
		return acp.AgentConfig{}, fmt.Errorf("%w: %q", acp.ErrUnknownAgent, id)
	}
	return acp.AgentConfig{
		ID:      id,
		Name:    name,
		Badge:   badge,
		Command: acptest.Command(),
		Args:    acptest.Args(),
		Env:     acptest.Env(env...),
	}, nil
}

func initGitRepo(t *testing.T, enableWorkers bool) string {
	t.Helper()
	isolateGit(t)
	dir, err := canonicalDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gitT(t, dir, "init", "-b", "feat/apexcode")
	writeT(t, filepath.Join(dir, "README.md"), "# test\n")
	writeT(t, filepath.Join(dir, ".agents", "skills", "orch", "SKILL.md"), orchSkill)
	if enableWorkers {
		if err := os.MkdirAll(filepath.Join(dir, ".apex", "workers"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeT(t, filepath.Join(dir, ".apex", "workers", ".gitignore"), "*\n")
	}
	gitT(t, dir, "add", ".")
	gitT(t, dir, "commit", "-m", "chore: initial commit")
	return dir
}

func newCP5Env(t *testing.T, repoDir string) (*SessionManager, *ApexService, *WorkspaceRegistry, *cp5Recorder) {
	t.Helper()
	rec := &cp5Recorder{}
	reg := NewWorkspaceRegistry(rec)
	if _, err := reg.Add(AddWorkspaceRequest{Name: "ws", Roots: []string{repoDir}}); err != nil {
		t.Fatal(err)
	}
	apexSvc := newApexService(rec, reg, time.Hour)
	t.Cleanup(func() { _ = apexSvc.ServiceShutdown() })

	m := NewSessionManager(rec, reg)
	m.lookup = cp5Lookup
	m.SetApex(apexSvc)
	if err := m.StartMCPBroker(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Shutdown)
	return m, apexSvc, reg, rec
}

func mcpPrompt(name string, args any) string {
	b, err := json.Marshal(map[string]any{
		"name":      name,
		"arguments": args,
	})
	if err != nil {
		panic(err)
	}
	return acptest.PrefixMCPCall + string(b)
}

func allAgentText(snap SessionSnapshot) string {
	var b strings.Builder
	for _, ev := range snap.Events {
		if ev.Kind == EvAgentChunk {
			b.WriteString(ev.Text)
			b.WriteString("\n")
		}
	}
	return b.String()
}

func lastAgentChunk(snap SessionSnapshot) string {
	for i := len(snap.Events) - 1; i >= 0; i-- {
		if snap.Events[i].Kind == EvAgentChunk {
			return snap.Events[i].Text
		}
	}
	return ""
}

func decodeMCPToolText[T any](t *testing.T, chunk string) (T, bool) {
	t.Helper()
	var zero T
	idx := strings.LastIndex(chunk, "mcp-result:")
	if idx < 0 {
		t.Fatalf("expected mcp-result: in chunk, got %q", chunk)
	}
	raw := chunk[idx+len("mcp-result:"):]
	var callRes struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal([]byte(raw), &callRes); err != nil {
		t.Fatalf("unmarshal callToolResult %q: %v", raw, err)
	}
	if len(callRes.Content) == 0 {
		t.Fatalf("empty tool content in %q", raw)
	}
	if callRes.IsError {
		return zero, true
	}
	var out T
	if err := json.Unmarshal([]byte(callRes.Content[0].Text), &out); err != nil {
		t.Fatalf("unmarshal structured tool payload %q: %v", callRes.Content[0].Text, err)
	}
	return out, false
}

func extractMCPErrorText(t *testing.T, chunk string) string {
	t.Helper()
	idx := strings.LastIndex(chunk, "mcp-result:")
	if idx < 0 {
		t.Fatalf("expected mcp-result: in chunk, got %q", chunk)
	}
	raw := chunk[idx+len("mcp-result:"):]
	var callRes struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal([]byte(raw), &callRes); err != nil {
		t.Fatalf("unmarshal error result %q: %v", raw, err)
	}
	if !callRes.IsError || len(callRes.Content) == 0 {
		t.Fatalf("expected isError:true tool result, got %q", raw)
	}
	return callRes.Content[0].Text
}

// TestCP5ExitGateDelegateWorkerOverRealHTTPMCPAndAutoWakeup exercises the full CP5 exit gate over the real localhost
// HTTP MCP listener and per-thread bearer token injected into ACP session/new:
//  1. Fake Orchestrator runs Streamable HTTP MCP handshake + tools/list over 127.0.0.1:<port>/mcp.
//  2. Orchestrator calls delegate_worker over HTTP MCP -> spawns real apex git worktree + child worker ACP process.
//  3. Orchestrator finishes its turn and parks in StateIdle while the worker runs in its isolated worktree.
//  4. Worker commits real work in its worktree, finishes its turn, and automatically wakes the idle Orchestrator via
//     session/prompt with a structured A2A completion summary (and zero duplicate user_message events).
func TestCP5ExitGateDelegateWorkerOverRealHTTPMCPAndAutoWakeup(t *testing.T) {
	repoDir := initGitRepo(t, true)
	m, _, _, rec := newCP5Env(t, repoDir)

	if !strings.HasPrefix(m.MCPBrokerAddr(), "127.0.0.1:") {
		t.Fatalf("broker addr = %q", m.MCPBrokerAddr())
	}

	orch := createThread(t, m, CreateThreadRequest{WorkspaceID: "w1", Harness: "fake", Title: "Orchestrator"})
	waitThreadState(t, m, orch.ThreadID, StateIdle)

	// Turn 1: full Streamable HTTP MCP handshake (initialize, notifications/initialized -> 202, ping, tools/list).
	if err := m.SendPrompt(orch.ThreadID, acptest.PromptMCPHandshake); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, &rec.recorder, orch.ThreadID, 1)
	snap1, err := m.Snapshot(orch.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	wantTools := "mcp-tools:list_sessions,send_message,launch_thread,spawn_subagent,spawn_internal_subagent,delegate_worker,worker_status,get_app_state,configure_settings,manage_app_window,manage_mcp_servers,read_apexcode_guide,open_file"
	if got := lastAgentChunk(snap1); got != wantTools {
		t.Fatalf("handshake tools = %q, want %q", got, wantTools)
	}

	// Turn 2: Orchestrator calls delegate_worker over real HTTP MCP. The worker blocks on gateFile so Orchestrator
	// finishes Turn 2 and returns to StateIdle first.
	gateFile := filepath.Join(t.TempDir(), "worker-release")
	brief := acptest.PrefixWaitFile + gateFile + ":oauth middleware verified"
	if err := m.SendPrompt(orch.ThreadID, mcpPrompt("delegate_worker", map[string]any{
		"slug":    "oauth",
		"brief":   brief,
		"harness": "fake2",
		"item":    "006",
	})); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, &rec.recorder, orch.ThreadID, 2)
	orchIdleSnap := waitThreadState(t, m, orch.ThreadID, StateIdle)
	if orchIdleSnap.Role != RoleOrchestrator {
		t.Fatalf("orchestrator role = %q, want %q", orchIdleSnap.Role, RoleOrchestrator)
	}

	delRes, isErr := decodeMCPToolText[mcpbroker.DelegateWorkerResult](t, lastAgentChunk(orchIdleSnap))
	if isErr {
		t.Fatalf("delegate_worker failed: %s", lastAgentChunk(orchIdleSnap))
	}
	if delRes.WorkerID != "001" || delRes.ParentThreadID != orch.ThreadID || delRes.Branch != "apex/001-oauth" ||
		delRes.RepoPath != repoDir || delRes.Harness != "fake2" {
		t.Fatalf("unexpected delegate_worker result: %+v", delRes)
	}

	// Verify real worktree on disk, roster relationship DTOs, and EventApexChanged emission.
	if fi, err := os.Stat(delRes.WorktreePath); err != nil || !fi.IsDir() {
		t.Fatalf("worktree %s missing: %v", delRes.WorktreePath, err)
	}
	if !slices.Contains(rec.apexEvents(), ApexChangedEvent{RepoPath: repoDir, Scope: ScopeWorkers}) {
		t.Fatalf("expected EventApexChanged for workers, got %+v", rec.apexEvents())
	}
	workerSnap, err := m.Snapshot(delRes.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if workerSnap.ParentThreadID != orch.ThreadID || workerSnap.WorkerID != "001" ||
		workerSnap.WorkerRepoPath != repoDir || workerSnap.Role != RoleWorker {
		t.Fatalf("worker snapshot DTO mismatch: %+v", workerSnap)
	}

	// Wait until worker is actively running its brief, commit a real change in its worktree, and check worker_status.
	waitUntil(t, "worker streaming waiting chunk", func() bool {
		s, sErr := m.Snapshot(delRes.ThreadID)
		return sErr == nil && strings.Contains(lastAgentChunk(s), "waiting")
	})
	writeT(t, filepath.Join(delRes.WorktreePath, "oauth.go"), "package auth\n")
	gitT(t, delRes.WorktreePath, "add", "oauth.go")
	gitT(t, delRes.WorktreePath, "commit", "-m", "feat(auth): add oauth middleware")

	wsRes, err := m.WorkerStatus(context.Background(), orch.ThreadID, mcpbroker.WorkerStatusArgs{WorkerID: "1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(wsRes.Workers) != 1 || wsRes.Workers[0].WorkerID != "001" || wsRes.Workers[0].Ahead != 1 || wsRes.Workers[0].Dirty != 0 {
		t.Fatalf("worker_status before release = %+v", wsRes)
	}

	// Release the worker: it finishes its turn and automatically wakes the idle Orchestrator via session/prompt (Turn 3)!
	if err := os.WriteFile(gateFile, []byte("go"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, &rec.recorder, delRes.ThreadID, 1)
	waitThreadTurns(t, m, &rec.recorder, orch.ThreadID, 3)

	finalOrch, err := m.Snapshot(orch.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	lastChunk := lastAgentChunk(finalOrch)
	for _, wantSub := range []string{
		"echo: [A2A message from worker 001 (oauth) (threadId: " + delRes.ThreadID + ")]",
		"Branch: apex/001-oauth (ahead 1, dirty 0)",
		"oauth middleware verified",
	} {
		if !strings.Contains(lastChunk, wantSub) {
			t.Fatalf("orchestrator wakeup turn missing %q in %q", wantSub, lastChunk)
		}
	}

	// Confirm a2a_message events are in both ring buffers and NO user_message was emitted for the A2A wakeup.
	userMsgs := 0
	var incomingReport *SessionEvent
	for i := range finalOrch.Events {
		ev := &finalOrch.Events[i]
		if ev.Kind == EvUserMessage {
			userMsgs++
		}
		if ev.Kind == EvA2AMessage && ev.A2ADirection == A2AIncoming && ev.A2AFromThreadID == delRes.ThreadID {
			incomingReport = ev
		}
	}
	if userMsgs != 2 { // only Turn 1 and Turn 2 operator SendPrompt calls
		t.Fatalf("expected exactly 2 user_message events on orchestrator, got %d", userMsgs)
	}
	if incomingReport == nil || incomingReport.A2AToThreadID != orch.ThreadID ||
		!strings.Contains(incomingReport.A2ASummary, "worker 001 (oauth) completed") {
		t.Fatalf("missing or malformed incoming A2A report on orchestrator: %+v", incomingReport)
	}

	finalWorker, err := m.Snapshot(delRes.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	hasOutgoing := false
	for _, ev := range finalWorker.Events {
		if ev.Kind == EvA2AMessage && ev.A2ADirection == A2AOutgoing && ev.A2AToThreadID == orch.ThreadID {
			hasOutgoing = true
		}
		if ev.Kind == EvUserMessage {
			t.Fatalf("worker stream should have zero user_message events, found %+v", ev)
		}
	}
	if !hasOutgoing {
		t.Fatalf("worker stream missing outgoing A2A completion event: %+v", finalWorker.Events)
	}
}

// TestTopLevelA2AExchangeIdleWakeupAndBusyFIFOQueueing verifies two top-level threads discovering each other with
// list_sessions and exchanging live A2A messages over real HTTP MCP in both idle-wakeup and busy-turn FIFO queueing
// modes, plus simultaneous bidirectional sends under -race.
func TestTopLevelA2AExchangeIdleWakeupAndBusyFIFOQueueing(t *testing.T) {
	repoDir := initGitRepo(t, false)
	m, _, _, rec := newCP5Env(t, repoDir)

	backend := createThread(t, m, CreateThreadRequest{WorkspaceID: "w1", Harness: "fake", Title: "Backend"})
	frontend := createThread(t, m, CreateThreadRequest{WorkspaceID: "w1", Harness: "fake2", Title: "Frontend"})
	waitThreadState(t, m, backend.ThreadID, StateIdle)
	waitThreadState(t, m, frontend.ThreadID, StateIdle)

	// 1. Backend calls list_sessions over real HTTP MCP.
	if err := m.SendPrompt(backend.ThreadID, mcpPrompt("list_sessions", map[string]any{"workspaceId": "w1"})); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, &rec.recorder, backend.ThreadID, 1)
	bSnap, _ := m.Snapshot(backend.ThreadID)
	lsRes, isErr := decodeMCPToolText[mcpbroker.ListSessionsResult](t, lastAgentChunk(bSnap))
	if isErr || lsRes.CallerThreadID != backend.ThreadID || len(lsRes.Sessions) != 2 {
		t.Fatalf("list_sessions = %+v isErr=%v", lsRes, isErr)
	}

	// 2. Idle wakeup: Backend messages idle "Frontend" by unique title over real HTTP MCP.
	if err := m.SendPrompt(backend.ThreadID, mcpPrompt("send_message", map[string]any{
		"to":   "Frontend",
		"body": "API schema v2 is ready\nCheck /users endpoint",
	})); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, &rec.recorder, backend.ThreadID, 2)
	waitThreadTurns(t, m, &rec.recorder, frontend.ThreadID, 1)

	bSnap, _ = m.Snapshot(backend.ThreadID)
	sendRes, isErr := decodeMCPToolText[mcpbroker.SendMessageResult](t, lastAgentChunk(bSnap))
	if isErr || !sendRes.Delivered || sendRes.Delivery != "woken" || sendRes.ToThreadID != frontend.ThreadID {
		t.Fatalf("idle send_message = %+v isErr=%v", sendRes, isErr)
	}

	fSnap, _ := m.Snapshot(frontend.ThreadID)
	if !strings.Contains(lastAgentChunk(fSnap), "API schema v2 is ready") {
		t.Fatalf("frontend did not wake with A2A prompt: %q", lastAgentChunk(fSnap))
	}
	for _, ev := range fSnap.Events {
		if ev.Kind == EvUserMessage {
			t.Fatalf("unexpected user_message on A2A-woken frontend: %+v", ev)
		}
	}

	// 3. Busy-turn FIFO queueing: hold Frontend busy, send 3 A2A messages from Backend over real HTTP MCP, then release.
	busyGate := filepath.Join(t.TempDir(), "frontend-busy")
	if err := m.SendPrompt(frontend.ThreadID, acptest.PrefixWaitFile+busyGate+":busy-turn-done"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "frontend running busy turn", func() bool {
		s, _ := m.Snapshot(frontend.ThreadID)
		return s.State == StateRunning && strings.Contains(lastAgentChunk(s), "waiting")
	})

	for i := 1; i <= 3; i++ {
		msgText := fmt.Sprintf("fifo-payload-%d", i)
		if err := m.SendPrompt(backend.ThreadID, mcpPrompt("send_message", map[string]any{
			"to":      frontend.ThreadID,
			"summary": fmt.Sprintf("item-%d", i),
			"body":    msgText,
		})); err != nil {
			t.Fatal(err)
		}
		waitThreadTurns(t, m, &rec.recorder, backend.ThreadID, 2+i)
		bs, _ := m.Snapshot(backend.ThreadID)
		sr, isErr := decodeMCPToolText[mcpbroker.SendMessageResult](t, lastAgentChunk(bs))
		if isErr || sr.Delivery != "queued" || sr.QueueDepth != i {
			t.Fatalf("queued send %d = %+v isErr=%v", i, sr, isErr)
		}
	}

	// Incoming a2a_message banners are already recorded in Frontend's ring buffer before the busy turn ends.
	midSnap, _ := m.Snapshot(frontend.ThreadID)
	incomingCount := 0
	for _, ev := range midSnap.Events {
		if ev.Kind == EvA2AMessage && ev.A2ADirection == A2AIncoming {
			incomingCount++
		}
	}
	if incomingCount != 4 { // 1 from idle wakeup + 3 queued
		t.Fatalf("expected 4 incoming a2a_message events while busy, got %d", incomingCount)
	}

	// Release Frontend's busy turn: it must drain all 3 queued messages automatically in strict FIFO order (turns 2..5).
	if err := os.WriteFile(busyGate, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, &rec.recorder, frontend.ThreadID, 5)

	fAfter, _ := m.Snapshot(frontend.ThreadID)
	fullStream := allAgentText(fAfter)
	i1 := strings.Index(fullStream, "fifo-payload-1")
	i2 := strings.Index(fullStream, "fifo-payload-2")
	i3 := strings.Index(fullStream, "fifo-payload-3")
	if i1 < 0 || i2 <= i1 || i3 <= i2 {
		t.Fatalf("FIFO order violated in frontend stream: i1=%d i2=%d i3=%d stream=%q", i1, i2, i3, fullStream)
	}

	// 4. Simultaneous bidirectional SendMessage calls must never deadlock under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(n int) {
			defer wg.Done()
			_, _ = m.SendMessage(context.Background(), backend.ThreadID, mcpbroker.SendMessageArgs{
				To:   frontend.ThreadID,
				Body: fmt.Sprintf("b->f %d", n),
			})
		}(i)
		go func(n int) {
			defer wg.Done()
			_, _ = m.SendMessage(context.Background(), frontend.ThreadID, mcpbroker.SendMessageArgs{
				To:   backend.ThreadID,
				Body: fmt.Sprintf("f->b %d", n),
			})
		}(i)
	}
	wg.Wait()
	waitThreadState(t, m, backend.ThreadID, StateIdle)
	waitThreadState(t, m, frontend.ThreadID, StateIdle)
}

// TestACPCapabilityGateSkipsInjectionAndEmitsVisibleNotice verifies Condition 1: agents without mcpCapabilities.http
// receive mcpServers:[] and a visible system notice.
func TestACPCapabilityGateSkipsInjectionAndEmitsVisibleNotice(t *testing.T) {
	repoDir := initGitRepo(t, false)
	m, _, _, rec := newCP5Env(t, repoDir)

	th := createThread(t, m, CreateThreadRequest{WorkspaceID: "w1", Harness: "nomcp", Title: "LegacyAgent"})
	snap := waitThreadState(t, m, th.ThreadID, StateIdle)

	hasNotice := false
	for _, ev := range snap.Events {
		if ev.Kind == EvSystem && strings.Contains(ev.Message, "mcpCapabilities.http") {
			hasNotice = true
		}
	}
	if !hasNotice {
		t.Fatalf("expected visible system notice when mcpCapabilities.http is absent, got %+v", snap.Events)
	}

	if err := m.SendPrompt(th.ThreadID, acptest.PromptInspectMCP); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, &rec.recorder, th.ThreadID, 1)
	snap, _ = m.Snapshot(th.ThreadID)
	if got := lastAgentChunk(snap); got != "[]" {
		t.Fatalf("wire mcpServers for non-HTTP-capable agent = %q, want []", got)
	}
}

// TestStateStartingQueueingFailedHandshakeAndInboxCap64 verifies Condition 4:
//   - A2A messages sent while recipient is StateStarting drain automatically once the handshake completes.
//   - Failed handshake clears the inbox so a subsequent restart does not run stale messages.
//   - Inbox rejects message #65 with ErrA2AInboxFull, and Stop/Close clears queued messages cleanly.
func TestStateStartingQueueingFailedHandshakeAndInboxCap64(t *testing.T) {
	repoDir := initGitRepo(t, false)
	m, _, _, rec := newCP5Env(t, repoDir)

	sender := createThread(t, m, CreateThreadRequest{WorkspaceID: "w1", Harness: "fake", Title: "Sender"})
	waitThreadState(t, m, sender.ThreadID, StateIdle)

	// 1. Queue while StateStarting -> drains as soon as handshake finishes.
	slow := createThread(t, m, CreateThreadRequest{WorkspaceID: "w1", Harness: "slow", Title: "SlowPeer"})
	if slow.State != StateStarting {
		t.Fatalf("expected StateStarting immediately after CreateThread, got %s", slow.State)
	}
	res, err := m.SendMessage(context.Background(), sender.ThreadID, mcpbroker.SendMessageArgs{
		To:   slow.ThreadID,
		Body: "hello during starting",
	})
	if err != nil || res.Delivery != "queued" || res.QueueDepth != 1 {
		t.Fatalf("SendMessage during StateStarting = %+v, err=%v", res, err)
	}
	waitThreadTurns(t, m, &rec.recorder, slow.ThreadID, 1)
	slowSnap, _ := m.Snapshot(slow.ThreadID)
	if !strings.Contains(lastAgentChunk(slowSnap), "hello during starting") {
		t.Fatalf("queued message did not drain after handshake: %q", lastAgentChunk(slowSnap))
	}

	// 2. Failed handshake clears inbox.
	doomed := createThread(t, m, CreateThreadRequest{WorkspaceID: "w1", Harness: "slow-authfail", Title: "DoomedPeer"})
	if _, err := m.SendMessage(context.Background(), sender.ThreadID, mcpbroker.SendMessageArgs{
		To:   doomed.ThreadID,
		Body: "should be dropped on failed handshake",
	}); err != nil {
		t.Fatal(err)
	}
	waitThreadState(t, m, doomed.ThreadID, StateError)
	// Switch doomed's harness to fake and restart: stale inbox message must NOT run.
	doomedThread, _ := m.get(doomed.ThreadID)
	doomedThread.mu.Lock()
	doomedThread.harness = "fake"
	doomedThread.mu.Unlock()
	if _, err := m.RestartThread(doomed.ThreadID); err != nil {
		t.Fatal(err)
	}
	restartedSnap := waitThreadState(t, m, doomed.ThreadID, StateIdle)
	if lastAgentChunk(restartedSnap) != "" {
		t.Fatalf("stale message ran after failed handshake restart: %q", lastAgentChunk(restartedSnap))
	}

	// 3. Inbox bound at 64 + clean Stop while 64 messages are queued.
	holdGate := filepath.Join(t.TempDir(), "cap-gate")
	if err := m.SendPrompt(slow.ThreadID, acptest.PrefixWaitFile+holdGate+":held"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "slow thread running", func() bool {
		s, _ := m.Snapshot(slow.ThreadID)
		return s.State == StateRunning
	})

	for i := 1; i <= maxA2AInbox; i++ {
		r, sErr := m.SendMessage(context.Background(), sender.ThreadID, mcpbroker.SendMessageArgs{
			To:   slow.ThreadID,
			Body: fmt.Sprintf("msg-%d", i),
		})
		if sErr != nil || r.QueueDepth != i {
			t.Fatalf("queue #%d failed: %+v err=%v", i, r, sErr)
		}
	}
	senderBefore65, _ := m.Snapshot(sender.ThreadID)
	if _, err := m.SendMessage(context.Background(), sender.ThreadID, mcpbroker.SendMessageArgs{
		To:   slow.ThreadID,
		Body: "msg-65-overflow",
	}); !errors.Is(err, ErrA2AInboxFull) {
		t.Fatalf("65th message err = %v, want ErrA2AInboxFull", err)
	}
	senderAfter65, _ := m.Snapshot(sender.ThreadID)
	if len(senderAfter65.Events) != len(senderBefore65.Events) {
		t.Fatalf("rejected 65th message mutated sender stream")
	}

	// StopThread while 64 messages are queued clears the inbox cleanly.
	if err := m.StopThread(slow.ThreadID); err != nil {
		t.Fatal(err)
	}
	waitThreadState(t, m, slow.ThreadID, StateStopped)
	if _, err := m.RestartThread(slow.ThreadID); err != nil {
		t.Fatal(err)
	}
	afterStopRestart := waitThreadState(t, m, slow.ThreadID, StateIdle)
	if lastAgentChunk(afterStopRestart) != "" {
		t.Fatalf("queued messages survived StopThread: %q", lastAgentChunk(afterStopRestart))
	}

	// CloseThread while messages are queued also cancels and removes the thread cleanly with zero drained turns.
	closeGate := filepath.Join(t.TempDir(), "close-gate")
	if err := m.SendPrompt(slow.ThreadID, acptest.PrefixWaitFile+closeGate+":closing"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "slow thread running before CloseThread", func() bool {
		s, _ := m.Snapshot(slow.ThreadID)
		return s.State == StateRunning
	})
	for i := 1; i <= 3; i++ {
		if _, err := m.SendMessage(context.Background(), sender.ThreadID, mcpbroker.SendMessageArgs{
			To:   slow.ThreadID,
			Body: fmt.Sprintf("drop-on-close-%d", i),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.CloseThread(slow.ThreadID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Snapshot(slow.ThreadID); !errors.Is(err, ErrUnknownThread) {
		t.Fatalf("Snapshot after CloseThread = %v, want ErrUnknownThread", err)
	}
}

// TestAutoReportGuardsNoPingPongSentToParentNoOpAndStop verifies Condition 5:
//   - Parent send_message to worker after initial delegation does NOT trigger a second auto-report (no ping-pong).
//   - Worker explicitly calling send_message to parent during its delegated turn suppresses duplicate auto-report.
//   - Pure no-op worker turn (no output, 0 ahead, 0 dirty) does NOT auto-report.
//   - Worker stopped mid-turn does NOT auto-report.
func TestAutoReportGuardsNoPingPongSentToParentNoOpAndStop(t *testing.T) {
	repoDir := initGitRepo(t, true)
	m, _, _, rec := newCP5Env(t, repoDir)

	orch := createThread(t, m, CreateThreadRequest{WorkspaceID: "w1", Harness: "fake", Title: "Orch"})
	waitThreadState(t, m, orch.ThreadID, StateIdle)

	// 1. Initial delegation wakes parent once; parent follow-up send_message to worker must NOT ping-pong back.
	w1, err := m.DelegateWorker(context.Background(), orch.ThreadID, mcpbroker.DelegateWorkerArgs{
		Slug:  "pingpong",
		Brief: "initial work done",
	})
	if err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, &rec.recorder, w1.ThreadID, 1)
	waitThreadTurns(t, m, &rec.recorder, orch.ThreadID, 1) // auto-report woke Orch (turn 1)

	// Now Orch sends a follow-up A2A message to w1. w1 wakes (turn 2) and echoes, and must NOT auto-report back to Orch.
	if _, err := m.SendMessage(context.Background(), orch.ThreadID, mcpbroker.SendMessageArgs{
		To:   w1.ThreadID,
		Body: "thanks worker 1",
	}); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, &rec.recorder, w1.ThreadID, 2)
	time.Sleep(80 * time.Millisecond)
	orchSnap, _ := m.Snapshot(orch.ThreadID)
	orchTurns := 0
	for _, ev := range rec.threadEvents(orch.ThreadID) {
		if ev.Kind == EvTurnComplete {
			orchTurns++
		}
	}
	if orchTurns != 1 || orchSnap.State != StateIdle {
		t.Fatalf("follow-up send_message caused auto-report ping-pong: orchTurns=%d state=%s", orchTurns, orchSnap.State)
	}

	// 2. sentToParent suppression: worker explicitly calls send_message to parent during its delegated turn.
	explicitBrief := mcpPrompt("send_message", map[string]any{
		"to":   orch.ThreadID,
		"body": "explicit report from worker 2",
	})
	w2, err := m.DelegateWorker(context.Background(), orch.ThreadID, mcpbroker.DelegateWorkerArgs{
		Slug:  "explicit",
		Brief: explicitBrief,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, &rec.recorder, w2.ThreadID, 1)
	waitThreadTurns(t, m, &rec.recorder, orch.ThreadID, 2) // woken by explicit send_message
	time.Sleep(80 * time.Millisecond)

	orchSnap, _ = m.Snapshot(orch.ThreadID)
	fromW2 := 0
	for _, ev := range orchSnap.Events {
		if ev.Kind == EvA2AMessage && ev.A2ADirection == A2AIncoming && ev.A2AFromThreadID == w2.ThreadID {
			fromW2++
		}
	}
	if fromW2 != 1 {
		t.Fatalf("sentToParent failed to suppress duplicate auto-report: got %d incoming messages from w2", fromW2)
	}

	// 3. No-op worker turn (PromptNoop: empty output, 0 commits, 0 dirty files) must NOT auto-report.
	w3, err := m.DelegateWorker(context.Background(), orch.ThreadID, mcpbroker.DelegateWorkerArgs{
		Slug:  "noop-worker",
		Brief: acptest.PromptNoop,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, &rec.recorder, w3.ThreadID, 1)
	time.Sleep(80 * time.Millisecond)
	orchSnap, _ = m.Snapshot(orch.ThreadID)
	for _, ev := range orchSnap.Events {
		if ev.Kind == EvA2AMessage && ev.A2ADirection == A2AIncoming && ev.A2AFromThreadID == w3.ThreadID {
			t.Fatalf("no-op worker turn should not auto-report, found %+v", ev)
		}
	}

	// 4. Stopped worker mid-turn must NOT auto-report.
	stopGate := filepath.Join(t.TempDir(), "stop-worker")
	w4, err := m.DelegateWorker(context.Background(), orch.ThreadID, mcpbroker.DelegateWorkerArgs{
		Slug:  "stopped-worker",
		Brief: acptest.PrefixWaitFile + stopGate + ":never",
	})
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "w4 running", func() bool {
		s, _ := m.Snapshot(w4.ThreadID)
		return s.State == StateRunning
	})
	if err := m.StopThread(w4.ThreadID); err != nil {
		t.Fatal(err)
	}
	waitThreadState(t, m, w4.ThreadID, StateStopped)
	time.Sleep(80 * time.Millisecond)
	orchSnap, _ = m.Snapshot(orch.ThreadID)
	for _, ev := range orchSnap.Events {
		if ev.Kind == EvA2AMessage && ev.A2ADirection == A2AIncoming && ev.A2AFromThreadID == w4.ThreadID {
			t.Fatalf("stopped worker should not auto-report, found %+v", ev)
		}
	}
}

// TestMonoHarnessGuardValidationFailedHandshakeAndWorkerLimits verifies Conditions 6, 7, 8, and 9:
//   - Mono-harness repo refuses delegate_worker before creating .apex/workers.
//   - Invalid slug and repoPath outside workspace are refused cleanly.
//   - Failed child ACP handshake after wm.Spawn removes the ghost thread, keeps worktree on disk, and includes workerId.
//   - Delegated workers (role=worker) cannot call delegate_worker, and live workers per parent are capped at 8.
func TestMonoHarnessGuardValidationFailedHandshakeAndWorkerLimits(t *testing.T) {
	// 1. Mono-harness guard (Condition 7): .apex/workers MUST remain absent.
	monoDir := initGitRepo(t, false)
	mMono, _, _, recMono := newCP5Env(t, monoDir)
	orchMono := createThread(t, mMono, CreateThreadRequest{WorkspaceID: "w1", Harness: "fake", Title: "MonoOrch"})
	waitThreadState(t, mMono, orchMono.ThreadID, StateIdle)

	if err := mMono.SendPrompt(orchMono.ThreadID, mcpPrompt("delegate_worker", map[string]any{
		"slug":  "mono-attempt",
		"brief": "should be refused",
	})); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, mMono, &recMono.recorder, orchMono.ThreadID, 1)
	monoSnap, _ := mMono.Snapshot(orchMono.ThreadID)
	errMsg := extractMCPErrorText(t, lastAgentChunk(monoSnap))
	if !strings.Contains(errMsg, "[workers-disabled]") {
		t.Fatalf("expected [workers-disabled], got %q", errMsg)
	}
	if _, statErr := os.Stat(filepath.Join(monoDir, ".apex", "workers")); !os.IsNotExist(statErr) {
		t.Fatalf(".apex/workers was created in mono-harness repo! statErr=%v", statErr)
	}

	// 2. Input validation, failed handshake, recursion refusal, and per-parent cap on a multi-harness repo.
	repoDir := initGitRepo(t, true)
	m, _, _, rec := newCP5Env(t, repoDir)
	orch := createThread(t, m, CreateThreadRequest{WorkspaceID: "w1", Harness: "fake", Title: "Orch"})
	waitThreadState(t, m, orch.ThreadID, StateIdle)

	// Bad slug (Condition 9).
	if _, err := m.DelegateWorker(context.Background(), orch.ThreadID, mcpbroker.DelegateWorkerArgs{
		Slug:  "../Bad_Slug",
		Brief: "test",
	}); err == nil || !strings.Contains(err.Error(), "[usage]") {
		t.Fatalf("bad slug err = %v, want [usage]", err)
	}

	// repoPath outside workspace (Condition 9).
	outsideDir := initGitRepo(t, true)
	if _, err := m.DelegateWorker(context.Background(), orch.ThreadID, mcpbroker.DelegateWorkerArgs{
		Slug:     "escape",
		Brief:    "test",
		RepoPath: outsideDir,
	}); err == nil || !strings.Contains(err.Error(), "[outside-workspace]") {
		t.Fatalf("outside workspace err = %v, want [outside-workspace]", err)
	}

	// Failed child handshake after wm.Spawn (Condition 8): error includes workerId "001", worktree remains, no ghost thread.
	_, err := m.DelegateWorker(context.Background(), orch.ThreadID, mcpbroker.DelegateWorkerArgs{
		Slug:    "authfail-worker",
		Brief:   "do something",
		Harness: "authfail",
	})
	if err == nil || !strings.Contains(err.Error(), "001") {
		t.Fatalf("failed handshake err = %v, want error naming worker 001", err)
	}
	if fi, statErr := os.Stat(filepath.Join(repoDir, ".apex", "workers", "001")); statErr != nil || !fi.IsDir() {
		t.Fatalf("expected worktree 001 to remain for apex to manage: %v", statErr)
	}
	if roster := m.Roster(); len(roster.Threads) != 1 || roster.Threads[0].ThreadID != orch.ThreadID {
		t.Fatalf("ghost thread left behind after failed child handshake: %+v", roster.Threads)
	}

	// Worker recursion refusal (Condition 6): a role=worker thread calling delegate_worker over HTTP MCP is refused.
	child1, err := m.DelegateWorker(context.Background(), orch.ThreadID, mcpbroker.DelegateWorkerArgs{
		Slug:  "nested-attempt",
		Brief: mcpPrompt("delegate_worker", map[string]any{"slug": "grandchild", "brief": "nope"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, &rec.recorder, child1.ThreadID, 1)
	c1Snap, _ := m.Snapshot(child1.ThreadID)
	recErrText := extractMCPErrorText(t, lastAgentChunk(c1Snap))
	if !strings.Contains(recErrText, ErrWorkerCannotDelegate.Error()) {
		t.Fatalf("worker recursion err = %q, want %q", recErrText, ErrWorkerCannotDelegate.Error())
	}

	// Live workers per parent cap (Condition 6): child1 is #1; spawn #2..#8, then #9 must fail with ErrTooManyWorkers.
	for i := 2; i <= maxWorkersPerParent; i++ {
		if _, err := m.DelegateWorker(context.Background(), orch.ThreadID, mcpbroker.DelegateWorkerArgs{
			Slug:  fmt.Sprintf("live-%d", i),
			Brief: "ok",
		}); err != nil {
			t.Fatalf("worker #%d failed unexpectedly: %v", i, err)
		}
	}
	if _, err := m.DelegateWorker(context.Background(), orch.ThreadID, mcpbroker.DelegateWorkerArgs{
		Slug:  "live-overflow",
		Brief: "overflow",
	}); !errors.Is(err, ErrTooManyWorkers) {
		t.Fatalf("9th live worker err = %v, want ErrTooManyWorkers", err)
	}
}

// TestServiceShutdownWithInFlightDelegateWorkerIsPromptAndIdempotent verifies Condition 3 on SessionService:
// ServiceShutdown unblocks an in-flight HTTP MCP tools/call, revokes tokens, closes the TCP port, and is idempotent.
func TestServiceShutdownWithInFlightDelegateWorkerIsPromptAndIdempotent(t *testing.T) {
	repoDir := initGitRepo(t, true)
	rec := &cp5Recorder{}
	reg := NewWorkspaceRegistry(rec)
	if _, err := reg.Add(AddWorkspaceRequest{Name: "ws", Roots: []string{repoDir}}); err != nil {
		t.Fatal(err)
	}
	m := NewSessionManager(rec, reg)
	m.lookup = cp5Lookup
	if err := m.StartMCPBroker(); err != nil {
		t.Fatal(err)
	}
	svc := NewSessionService(m)
	addr := m.MCPBrokerAddr()
	url := m.MCPBrokerURL()

	orch, err := svc.CreateThread(CreateThreadRequest{WorkspaceID: "w1", Harness: "fake", Title: "Orch"})
	if err != nil {
		t.Fatal(err)
	}
	waitThreadState(t, m, orch.ThreadID, StateIdle)

	// Issue a real HTTP POST tools/call (delegate_worker with harness "hang" so child initialize blocks indefinitely).
	srvDesc, err := m.issueMCPServer(orch.ThreadID)
	if err != nil || srvDesc == nil {
		t.Fatalf("issueMCPServer: %v", err)
	}
	authVal := srvDesc.Headers[0].Value

	callDone := make(chan struct{})
	go func() {
		defer close(callDone)
		reqBody := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"delegate_worker","arguments":{"slug":"hung","brief":"hi","harness":"hang"}}}`
		req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(reqBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", authVal)
		resp, doErr := http.DefaultClient.Do(req)
		if doErr == nil {
			_ = resp.Body.Close()
		}
	}()

	// Wait until the hung worker worktree 001 has been spawned and its ACP handshake is actively blocking.
	waitUntil(t, "hung child thread starting", func() bool {
		_, statErr := os.Stat(filepath.Join(repoDir, ".apex", "workers", "001"))
		return statErr == nil
	})

	start := time.Now()
	if err := svc.ServiceShutdown(); err != nil {
		t.Fatalf("first ServiceShutdown: %v", err)
	}
	if err := svc.ServiceShutdown(); err != nil {
		t.Fatalf("second ServiceShutdown (idempotency): %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("ServiceShutdown took %v with in-flight tools/call", elapsed)
	}

	select {
	case <-callDone:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight HTTP tools/call did not unblock on ServiceShutdown")
	}

	if conn, dialErr := net.DialTimeout("tcp", addr, 200*time.Millisecond); dialErr == nil {
		_ = conn.Close()
		t.Fatalf("MCP broker port %s still open after ServiceShutdown", addr)
	}
}
