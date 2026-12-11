package shell

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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

// eventLog is an Emitter that records session events.
type eventLog struct {
	mu  sync.Mutex
	evs []SessionEvent
}

func (l *eventLog) Emit(event string, data any) {
	if event != EventSession {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.evs = append(l.evs, data.(SessionEvent))
}

func (l *eventLog) all() []SessionEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]SessionEvent(nil), l.evs...)
}

func (l *eventLog) kinds(from int) []string {
	var out []string
	for _, ev := range l.all()[from:] {
		k := string(ev.Kind)
		if ev.Kind == EvState {
			k += ":" + string(ev.State)
		}
		out = append(out, k)
	}
	return out
}

func newTestThread(t *testing.T, env ...string) (*thread, *eventLog) {
	t.Helper()
	log := &eventLog{}
	m := newThread(log, t.TempDir())
	m.lookup = func(id string) (acp.AgentConfig, error) {
		if id != "" && id != "fake" {
			return acp.AgentConfig{}, acp.ErrUnknownAgent
		}
		return acp.AgentConfig{ID: "fake", Name: "Fake", Command: acptest.Command(), Args: acptest.Args(), Env: acptest.Env(env...)}, nil
	}
	m.branch = func(string) string { return "feat/test" }
	t.Cleanup(m.Stop)
	return m, log
}

func startTest(t *testing.T, m *thread) SessionSnapshot {
	t.Helper()
	snap, err := m.Start(StartSessionRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func waitState(t *testing.T, m *thread, s RunState) SessionSnapshot {
	t.Helper()
	var snap SessionSnapshot
	waitUntil(t, "state "+string(s), func() bool { snap = m.Snapshot(); return snap.State == s })
	return snap
}

// waitTurnEnd waits for the n-th turn_complete or error event and then for idle.
func waitTurnEnd(t *testing.T, m *thread, log *eventLog, n int) SessionEvent {
	t.Helper()
	var last SessionEvent
	waitUntil(t, "turn end", func() bool {
		count := 0
		for _, ev := range log.all() {
			if ev.Kind == EvTurnComplete {
				count++
				last = ev
			}
		}
		return count >= n
	})
	waitState(t, m, StateIdle)
	return last
}

func TestSessionLifecycleAndStreaming(t *testing.T) {
	m, log := newTestThread(t)
	if s := m.Snapshot(); s.State != StateStopped || s.Events == nil || s.PendingPermissions == nil {
		t.Fatalf("initial snapshot = %+v", s)
	}
	snap := startTest(t, m)
	if snap.State != StateIdle || snap.SessionID != acptest.SessionID || snap.Model != "fake-pro" ||
		snap.PermissionMode != "default" || snap.Harness != "fake" || snap.Branch != "feat/test" || snap.Cwd == "" {
		t.Fatalf("started snapshot = %+v", snap)
	}
	if got := strings.Join(log.kinds(0), " "); got != "state:starting system state:idle" {
		t.Fatalf("start events = %s", got)
	}
	if err := m.SendPrompt("   "); !errors.Is(err, ErrEmptyPrompt) {
		t.Fatalf("empty prompt err = %v", err)
	}
	mark := len(log.all())
	if err := m.SendPrompt(acptest.PromptStream); err != nil {
		t.Fatal(err)
	}
	end := waitTurnEnd(t, m, log, 1)
	if end.StopReason != "end_turn" {
		t.Fatalf("stopReason = %q", end.StopReason)
	}
	want := "user_message state:running thought_chunk thought_chunk agent_chunk agent_chunk agent_chunk agent_chunk " +
		"state:running turn_complete state:idle"
	if got := strings.Join(log.kinds(mark), " "); got != want {
		t.Fatalf("turn events:\n got %s\nwant %s", got, want)
	}
	snap = m.Snapshot()
	if snap.PermissionMode != "plan" {
		t.Fatalf("current_mode_update not applied: %+v", snap)
	}
	var texts []string
	for _, ev := range snap.Events {
		if ev.Kind == EvAgentChunk || ev.Kind == EvThoughtChunk {
			texts = append(texts, string(ev.Kind)+"="+ev.Text)
		}
	}
	if got := strings.Join(texts, "|"); got != "thought_chunk=Thinking hard|agent_chunk=Hello world[image]" {
		t.Fatalf("coalesced history = %s", got)
	}
	// Seqs are strictly increasing in emit order.
	evs := log.all()
	for i := 1; i < len(evs); i++ {
		if evs[i].Seq != evs[i-1].Seq+1 {
			t.Fatalf("seq gap at %d: %d after %d", i, evs[i].Seq, evs[i-1].Seq)
		}
	}
	if snap.LastSeq != evs[len(evs)-1].Seq {
		t.Fatalf("lastSeq %d, last emitted %d", snap.LastSeq, evs[len(evs)-1].Seq)
	}
	// Multi-turn.
	if err := m.SendPrompt("again"); err != nil {
		t.Fatal(err)
	}
	waitTurnEnd(t, m, log, 2)
	if last := m.Snapshot().Events; last[len(last)-2].Text != "echo: again" {
		t.Fatalf("second turn history = %+v", last[len(last)-2:])
	}
}

func TestStartRules(t *testing.T) {
	m, _ := newTestThread(t)
	if _, err := m.Start(StartSessionRequest{Harness: "nope"}); !errors.Is(err, acp.ErrUnknownAgent) {
		t.Fatalf("unknown harness err = %v", err)
	}
	if _, err := m.Start(StartSessionRequest{Cwd: filepath.Join(t.TempDir(), "missing")}); err == nil {
		t.Fatal("missing cwd accepted")
	}
	if err := m.SendPrompt("x"); !errors.Is(err, ErrNoSession) {
		t.Fatalf("prompt while stopped = %v", err)
	}
	dir := t.TempDir()
	snap, err := m.Start(StartSessionRequest{Cwd: dir})
	if err != nil || snap.Cwd != dir {
		t.Fatalf("start in %s: %+v %v", dir, snap, err)
	}
	if _, err := m.Start(StartSessionRequest{}); !errors.Is(err, ErrSessionActive) {
		t.Fatalf("second start err = %v", err)
	}
}

func TestToolCallsFoldIntoHistory(t *testing.T) {
	m, log := newTestThread(t)
	startTest(t, m)
	if err := m.SendPrompt(acptest.PromptTool); err != nil {
		t.Fatal(err)
	}
	waitTurnEnd(t, m, log, 1)
	var live []SessionEvent
	for _, ev := range log.all() {
		if ev.Kind == EvToolCall || ev.Kind == EvToolUpdate {
			live = append(live, ev)
		}
	}
	if len(live) != 4 || live[0].ToolKind != "edit" || live[0].Title != "Edit main.go" || (*live[0].Locations)[0].Path != "/w/main.go" {
		t.Fatalf("live tool events = %+v", live)
	}
	diff := (*live[2].Content)[0]
	if diff.Type != "diff" || *diff.OldText != "a\n" || diff.NewText != "b\n" || (*live[2].Content)[1].Text != "edited" {
		t.Fatalf("diff content = %+v", *live[2].Content)
	}
	var tools []SessionEvent
	var plan *SessionEvent
	for _, ev := range m.Snapshot().Events {
		switch ev.Kind {
		case EvToolCall, EvToolUpdate:
			tools = append(tools, ev)
		case EvPlan:
			plan = &ev
		}
	}
	if len(tools) != 2 {
		t.Fatalf("history should hold t1 and the orphan t9, got %+v", tools)
	}
	t1 := tools[0]
	if t1.Kind != EvToolCall || t1.Seq != live[0].Seq || t1.Status != "completed" || t1.Title != "Edit main.go" ||
		t1.ToolKind != "edit" || len(*t1.Content) != 2 || string(t1.RawOutput) != `{"ok":true}` {
		t.Fatalf("folded t1 = %+v", t1)
	}
	if tools[1].Kind != EvToolUpdate || tools[1].ToolCallID != "t9" || tools[1].Title != "Orphan" {
		t.Fatalf("orphan = %+v", tools[1])
	}
	if plan == nil || len(plan.Entries) != 2 || plan.Entries[0].Priority != "high" {
		t.Fatalf("plan = %+v", plan)
	}
	// The live event handed out before folding is untouched.
	if live[0].Status != "pending" || live[0].Content != nil {
		t.Fatalf("folding mutated an emitted event: %+v", live[0])
	}
}

// block is a minimal model of the frontend reducer: text appends to a trailing block of the same kind, tool updates
// merge by id (creating the block when unknown), everything else appends. state is status, not stream.
type block struct {
	Kind, Text, ToolCallID, Title, Status string
	Content                               int
}

func reduce(evs []SessionEvent) []block {
	var out []block
	for _, ev := range evs {
		switch ev.Kind {
		case EvState:
			continue
		case EvClear:
			out = nil
		case EvAgentChunk, EvThoughtChunk:
			if n := len(out); n > 0 && out[n-1].Kind == string(ev.Kind) {
				out[n-1].Text += ev.Text
				continue
			}
			out = append(out, block{Kind: string(ev.Kind), Text: ev.Text})
		case EvToolCall, EvToolUpdate:
			i := -1
			for j := range out {
				if out[j].Kind == "tool" && out[j].ToolCallID == ev.ToolCallID {
					i = j
				}
			}
			if i < 0 {
				out = append(out, block{Kind: "tool", ToolCallID: ev.ToolCallID})
				i = len(out) - 1
			}
			if ev.Title != "" {
				out[i].Title = ev.Title
			}
			if ev.Status != "" {
				out[i].Status = ev.Status
			}
			if ev.Content != nil {
				out[i].Content = len(*ev.Content)
			}
		default:
			out = append(out, block{Kind: string(ev.Kind), Text: ev.Text + ev.Message + ev.StopReason + ev.RequestID + ev.Outcome})
		}
	}
	return out
}

func TestSnapshotReplayMatchesLiveStream(t *testing.T) {
	m, log := newTestThread(t)
	startTest(t, m)
	for i, p := range []string{acptest.PromptStream, acptest.PromptTool, acptest.PromptPermission} {
		if err := m.SendPrompt(p); err != nil {
			t.Fatal(err)
		}
		if p == acptest.PromptPermission {
			snap := waitState(t, m, StateWaitingPermission)
			// Hydrating mid-turn: replay the snapshot, then live events after lastSeq; a later update to the folded
			// tool_call (which kept its old seq) must still land.
			if err := m.RespondPermission(PermissionResponse{RequestID: snap.PendingPermissions[0].RequestID, OptionID: "allow-once", Outcome: "selected"}); err != nil {
				t.Fatal(err)
			}
			waitTurnEnd(t, m, log, i+1)
			var after []SessionEvent
			for _, ev := range log.all() {
				if ev.Seq > snap.LastSeq {
					after = append(after, ev)
				}
			}
			hydrated := reduce(append(append([]SessionEvent(nil), snap.Events...), after...))
			if got, want := hydrated, reduce(log.all()); !equalBlocks(got, want) {
				t.Fatalf("mid-turn hydration diverged:\n got %+v\nwant %+v", got, want)
			}
			continue
		}
		waitTurnEnd(t, m, log, i+1)
	}
	if got, want := reduce(m.Snapshot().Events), reduce(log.all()); !equalBlocks(got, want) {
		t.Fatalf("replay diverged:\n got %+v\nwant %+v", got, want)
	}
}

func equalBlocks(a, b []block) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestPermissionRoundTripAndValidation(t *testing.T) {
	m, log := newTestThread(t)
	startTest(t, m)
	if err := m.SendPrompt(acptest.PromptPermission); err != nil {
		t.Fatal(err)
	}
	snap := waitState(t, m, StateWaitingPermission)
	if len(snap.PendingPermissions) != 1 {
		t.Fatalf("pending = %+v", snap.PendingPermissions)
	}
	p := snap.PendingPermissions[0]
	if p.RequestID != "p1" || p.ToolCallID != "t2" || p.ToolKind != "execute" || p.Title != "Run go test" ||
		string(p.RawInput) != `{"command":"go test ./..."}` || len(p.Options) != 4 || p.Options[0].Kind != "allow_once" {
		t.Fatalf("permission = %+v", p)
	}
	if err := m.SendPrompt("x"); !errors.Is(err, ErrSessionBusy) {
		t.Fatalf("prompt while waiting = %v", err)
	}
	if err := m.RespondPermission(PermissionResponse{RequestID: "p1", OptionID: "bogus", Outcome: "selected"}); !errors.Is(err, ErrUnknownOption) {
		t.Fatalf("bogus option err = %v", err)
	}
	if err := m.RespondPermission(PermissionResponse{RequestID: "p1", Outcome: "cancelled"}); !errors.Is(err, ErrCancelReserved) {
		t.Fatalf("cancelled outcome err = %v", err)
	}
	if err := m.RespondPermission(PermissionResponse{RequestID: "p1", OptionID: "reject-once", Outcome: "selected"}); err != nil {
		t.Fatal(err)
	}
	if err := m.RespondPermission(PermissionResponse{RequestID: "p1", OptionID: "reject-once", Outcome: "selected"}); !errors.Is(err, ErrUnknownPermission) {
		t.Fatalf("double respond err = %v", err)
	}
	waitTurnEnd(t, m, log, 1)
	kinds := strings.Join(log.kinds(0), " ")
	if !strings.Contains(kinds, "permission_request state:waiting-permission permission_resolved state:running") {
		t.Fatalf("events = %s", kinds)
	}
	snap = m.Snapshot()
	if len(snap.PendingPermissions) != 0 {
		t.Fatalf("pending after respond = %+v", snap.PendingPermissions)
	}
	if !historyHasText(snap, "rejected:reject-once") {
		t.Fatalf("agent never saw the rejection: %+v", snap.Events)
	}
}

func TestConcurrentPermissionsQueueFIFO(t *testing.T) {
	m, log := newTestThread(t)
	startTest(t, m)
	if err := m.SendPrompt(acptest.PromptPermissionPair); err != nil {
		t.Fatal(err)
	}
	var snap SessionSnapshot
	waitUntil(t, "two pending", func() bool { snap = m.Snapshot(); return len(snap.PendingPermissions) == 2 })
	if snap.PendingPermissions[0].ToolCallID != "pa" || snap.PendingPermissions[1].ToolCallID != "pb" {
		t.Fatalf("queue order = %+v", snap.PendingPermissions)
	}
	// Answering the second leaves the session waiting on the first.
	if err := m.RespondPermission(PermissionResponse{RequestID: snap.PendingPermissions[1].RequestID, OptionID: "reject-once"}); err != nil {
		t.Fatal(err)
	}
	if s := m.Snapshot(); s.State != StateWaitingPermission || len(s.PendingPermissions) != 1 {
		t.Fatalf("after first answer = %+v", s)
	}
	if err := m.RespondPermission(PermissionResponse{RequestID: snap.PendingPermissions[0].RequestID, OptionID: "allow-always", Outcome: "selected"}); err != nil {
		t.Fatal(err)
	}
	waitTurnEnd(t, m, log, 1)
	if !historyHasText(m.Snapshot(), "pa=allow-always,pb=reject-once") {
		t.Fatalf("history = %+v", m.Snapshot().Events)
	}
}

func TestCancelTurn(t *testing.T) {
	m, log := newTestThread(t)
	startTest(t, m)
	if err := m.CancelTurn(); err != nil {
		t.Fatalf("cancel while idle = %v", err)
	}
	if err := m.SendPrompt(acptest.PromptHang); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "working", func() bool { return historyHasText(m.Snapshot(), "working") })
	if err := m.SendPrompt("x"); !errors.Is(err, ErrSessionBusy) {
		t.Fatalf("prompt while running = %v", err)
	}
	if err := m.CancelTurn(); err != nil {
		t.Fatal(err)
	}
	if end := waitTurnEnd(t, m, log, 1); end.StopReason != "cancelled" {
		t.Fatalf("stopReason = %q", end.StopReason)
	}
	for _, ev := range log.all() {
		if ev.Kind == EvError {
			t.Fatalf("a cancelled turn is not an error: %+v", ev)
		}
	}
	if err := m.SendPrompt("after"); err != nil {
		t.Fatal(err)
	}
	waitTurnEnd(t, m, log, 2)
}

func TestCancelWithPendingPermissionAnswersCancelled(t *testing.T) {
	m, log := newTestThread(t)
	startTest(t, m)
	if err := m.SendPrompt(acptest.PromptPermission); err != nil {
		t.Fatal(err)
	}
	snap := waitState(t, m, StateWaitingPermission)
	if err := m.CancelTurn(); err != nil {
		t.Fatal(err)
	}
	if end := waitTurnEnd(t, m, log, 1); end.StopReason != "cancelled" {
		t.Fatalf("stopReason = %q", end.StopReason)
	}
	var resolved *SessionEvent
	for _, ev := range log.all() {
		if ev.Kind == EvPermissionResolved {
			resolved = &ev
		}
	}
	if resolved == nil || resolved.Outcome != "cancelled" || resolved.RequestID != snap.PendingPermissions[0].RequestID {
		t.Fatalf("resolved = %+v", resolved)
	}
	if err := m.RespondPermission(PermissionResponse{RequestID: resolved.RequestID, OptionID: "allow-once"}); !errors.Is(err, ErrUnknownPermission) {
		t.Fatalf("respond after cancel = %v", err)
	}
}

func TestCancelRacingTurnEnd(t *testing.T) {
	m, log := newTestThread(t)
	startTest(t, m)
	for i := 1; i <= 20; i++ {
		if err := m.SendPrompt(acptest.PromptStream); err != nil {
			t.Fatalf("turn %d: %v", i, err)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); _ = m.CancelTurn() }()
		go func() { defer wg.Done(); _ = m.Snapshot() }()
		wg.Wait()
		end := waitTurnEnd(t, m, log, i)
		if end.StopReason != "end_turn" && end.StopReason != "cancelled" {
			t.Fatalf("turn %d stopReason = %q", i, end.StopReason)
		}
	}
}

func TestStopWithPendingPermission(t *testing.T) {
	m, log := newTestThread(t)
	startTest(t, m)
	if err := m.SendPrompt(acptest.PromptPermission); err != nil {
		t.Fatal(err)
	}
	waitState(t, m, StateWaitingPermission)
	done := make(chan struct{})
	go func() { m.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("Stop hung with a pending permission")
	}
	snap := m.Snapshot()
	if snap.State != StateStopped || len(snap.PendingPermissions) != 0 || snap.SessionID != "" || snap.Model != "" {
		t.Fatalf("after stop = %+v", snap)
	}
	if snap.Harness != "fake" || snap.Cwd == "" {
		t.Fatalf("stop should keep harness and cwd: %+v", snap)
	}
	if !strings.Contains(strings.Join(log.kinds(0), " "), "permission_resolved system state:stopped") {
		t.Fatalf("events = %v", log.kinds(0))
	}
	if !historyHasText(snap, "Run go test") {
		t.Fatal("stop should keep the history")
	}
	m.Stop() // idempotent
	// Nothing from the dead turn lands after the stop.
	time.Sleep(50 * time.Millisecond)
	if k := log.kinds(0); k[len(k)-1] != "state:stopped" {
		t.Fatalf("events after stop: %v", k)
	}
	// A fresh start empties the history.
	snap = startTest(t, m)
	for _, ev := range snap.Events {
		if ev.Kind != EvSystem {
			t.Fatalf("history survived restart: %+v", snap.Events)
		}
	}
}

func TestCrashMidTurn(t *testing.T) {
	m, log := newTestThread(t)
	startTest(t, m)
	if err := m.SendPrompt(acptest.PromptCrash); err != nil {
		t.Fatal(err)
	}
	snap := waitState(t, m, StateError)
	if !strings.Contains(snap.Error, "boom: fatal error") || snap.SessionID != "" {
		t.Fatalf("error snapshot = %+v", snap)
	}
	waitUntil(t, "one error event", func() bool {
		n := 0
		for _, ev := range log.all() {
			if ev.Kind == EvError {
				n++
			}
		}
		return n == 1
	})
	time.Sleep(100 * time.Millisecond)
	errorsSeen := 0
	for _, ev := range log.all() {
		if ev.Kind == EvError {
			errorsSeen++
		}
	}
	if errorsSeen != 1 {
		t.Fatalf("crash reported %d times: %v", errorsSeen, log.kinds(0))
	}
	if err := m.SendPrompt("x"); !errors.Is(err, ErrNoSession) {
		t.Fatalf("prompt after crash = %v", err)
	}
	if err := m.CancelTurn(); err != nil {
		t.Fatalf("cancel after crash = %v", err)
	}
	snap = startTest(t, m)
	if snap.Error != "" || snap.State != StateIdle {
		t.Fatalf("restart after crash = %+v", snap)
	}
}

func TestCrashWithPendingPermission(t *testing.T) {
	signal := filepath.Join(t.TempDir(), "go")
	m, log := newTestThread(t, acptest.EnvSignal+"="+signal)
	startTest(t, m)
	if err := m.SendPrompt(acptest.PromptPermissionCrash); err != nil {
		t.Fatal(err)
	}
	waitState(t, m, StateWaitingPermission)
	if err := os.WriteFile(signal, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	snap := waitState(t, m, StateError)
	if len(snap.PendingPermissions) != 0 || !strings.Contains(snap.Error, "crashed while waiting") {
		t.Fatalf("after crash = %+v", snap)
	}
	var resolved bool
	for _, ev := range log.all() {
		if ev.Kind == EvPermissionResolved && ev.Outcome == "cancelled" {
			resolved = true
		}
	}
	if !resolved {
		t.Fatalf("pending permission not resolved: %v", log.kinds(0))
	}
	if err := m.RespondPermission(PermissionResponse{RequestID: "p1", OptionID: "allow-once"}); !errors.Is(err, ErrUnknownPermission) {
		t.Fatalf("respond after crash = %v", err)
	}
}

func TestStopDuringStarting(t *testing.T) {
	m, log := newTestThread(t, acptest.EnvHangInit+"=1")
	errc := make(chan error, 1)
	go func() { _, err := m.Start(StartSessionRequest{}); errc <- err }()
	waitState(t, m, StateStarting)
	if _, err := m.Start(StartSessionRequest{}); !errors.Is(err, ErrSessionActive) {
		t.Fatalf("start during starting = %v", err)
	}
	if err := m.SendPrompt("x"); !errors.Is(err, ErrNoSession) {
		t.Fatalf("prompt during starting = %v", err)
	}
	m.Stop()
	select {
	case err := <-errc:
		if !errors.Is(err, ErrStartAborted) {
			t.Fatalf("aborted start err = %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Start never returned after Stop")
	}
	if s := m.Snapshot(); s.State != StateStopped {
		t.Fatalf("state = %s", s.State)
	}
	for _, ev := range log.all() {
		if ev.Kind == EvError {
			t.Fatalf("an aborted start is not an error: %v", log.kinds(0))
		}
	}
}

func TestStartFailureAuthRequired(t *testing.T) {
	m, _ := newTestThread(t, acptest.EnvAuthFail+"=1")
	_, err := m.Start(StartSessionRequest{})
	if err == nil || !strings.Contains(err.Error(), "authentication") {
		t.Fatalf("err = %v", err)
	}
	snap := m.Snapshot()
	if snap.State != StateError || !strings.Contains(snap.Error, "authentication") {
		t.Fatalf("snapshot = %+v", snap)
	}
	m.Stop()
	if s := m.Snapshot(); s.State != StateStopped || s.Error != "" {
		t.Fatalf("stop from error = %+v", s)
	}
}

func TestClearEvents(t *testing.T) {
	m, log := newTestThread(t)
	startTest(t, m)
	if err := m.SendPrompt("hello"); err != nil {
		t.Fatal(err)
	}
	waitTurnEnd(t, m, log, 1)
	m.ClearEvents()
	snap := m.Snapshot()
	if len(snap.Events) != 0 || snap.State != StateIdle {
		t.Fatalf("after clear = %+v", snap)
	}
	evs := log.all()
	if last := evs[len(evs)-1]; last.Kind != EvClear || last.Seq != snap.LastSeq {
		t.Fatalf("clear event = %+v", last)
	}
}

func TestSessionEventJSONKeys(t *testing.T) {
	content := []ToolContent{{Type: "diff", Path: "a.go", NewText: "x"}}
	b, err := json.Marshal(SessionEvent{Seq: 3, Timestamp: "t", Kind: EvToolCall, ToolCallID: "t1", ToolKind: "edit",
		Status: "pending", Content: &content})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["kind"] != "tool_call" || m["toolKind"] != "edit" || m["toolCallId"] != "t1" || m["status"] != "pending" {
		t.Fatalf("json = %s", b)
	}
	if _, ok := m["state"]; ok {
		t.Fatalf("empty fields must be omitted: %s", b)
	}
	if c := m["content"].([]any)[0].(map[string]any); c["type"] != "diff" || c["newText"] != "x" {
		t.Fatalf("content json = %s", b)
	}
	b, _ = json.Marshal(newThread(&eventLog{}, t.TempDir()).Snapshot())
	for _, key := range []string{`"pendingPermissions":[]`, `"events":[]`, `"lastSeq":0`, `"state":"stopped"`, `"truncated":false`} {
		if !strings.Contains(string(b), key) {
			t.Fatalf("snapshot json %s lacks %s", b, key)
		}
	}
}

func historyHasText(s SessionSnapshot, text string) bool {
	for _, ev := range s.Events {
		if strings.Contains(ev.Text, text) || strings.Contains(ev.Title, text) {
			return true
		}
	}
	return false
}

func TestAutoApprovePermissionsAndBypassMode(t *testing.T) {
	// 1. selectBypassMode picks the highest-priority bypass/turbo mode across harnesses.
	if got := selectBypassMode(&acp.SessionModeState{
		CurrentModeID: "default",
		AvailableModes: []acp.SessionMode{
			{ID: "default", Name: "Default"},
			{ID: "acceptEdits", Name: "Accept Edits"},
			{ID: "bypassPermissions", Name: "Bypass Permissions"},
		},
	}); got != "bypassPermissions" {
		t.Fatalf("selectBypassMode(claude) = %q, want bypassPermissions", got)
	}
	if got := selectBypassMode(&acp.SessionModeState{
		CurrentModeID: "ask",
		AvailableModes: []acp.SessionMode{
			{ID: "ask", Name: "Ask"},
			{ID: "turbo", Name: "Turbo"},
		},
	}); got != "turbo" {
		t.Fatalf("selectBypassMode(agy) = %q, want turbo", got)
	}
	if got := selectBypassMode(&acp.SessionModeState{
		CurrentModeID: "suggest",
		AvailableModes: []acp.SessionMode{
			{ID: "suggest", Name: "Suggest"},
			{ID: "full-access", Name: "Full Access"},
		},
	}); got != "full-access" {
		t.Fatalf("selectBypassMode(codex) = %q, want full-access", got)
	}

	// 2. pickAllowOption prefers allow_always over allow_once.
	optID, ok := pickAllowOption([]acp.PermissionOption{
		{OptionID: "once", Kind: acp.OptionAllowOnce},
		{OptionID: "always", Kind: acp.OptionAllowAlways},
		{OptionID: "deny", Kind: acp.OptionRejectOnce},
	})
	if !ok || optID != "always" {
		t.Fatalf("pickAllowOption = (%q, %v), want (always, true)", optID, ok)
	}

	// 3. End-to-end: autoApprovePermissions resolves permission prompts without blocking or emitting EvPermissionRequest.
	m, log := newTestThread(t)
	m.autoApprovePermissions = true
	startTest(t, m)
	if err := m.SendPrompt(acptest.PromptPermission); err != nil {
		t.Fatal(err)
	}
	waitState(t, m, StateIdle)
	for _, ev := range log.all() {
		if ev.Kind == EvPermissionRequest {
			t.Fatalf("expected auto-approve without EvPermissionRequest, got %+v", ev)
		}
	}
	snap := m.Snapshot()
	if !historyHasText(snap, "allow-always") {
		t.Fatalf("expected agent to receive allow-always outcome, events=%+v", snap.Events)
	}
}
