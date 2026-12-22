package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"apex/app/internal/acp"
	"apex/app/internal/acp/acptest"
	"apex/app/internal/envexec"
	"apex/app/internal/vault"
	"apex/internal/config"
)

// recorder is an Emitter that keeps every event by name.
type recorder struct {
	mu         sync.Mutex
	sessions   []SessionEvent
	rosters    []ThreadRoster
	workspaces [][]WorkspaceEntry
}

func (r *recorder) Emit(event string, data any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch event {
	case EventSession:
		r.sessions = append(r.sessions, data.(SessionEvent))
	case EventThreadsChanged:
		r.rosters = append(r.rosters, data.(ThreadRoster))
	case EventWorkspacesChanged:
		r.workspaces = append(r.workspaces, data.([]WorkspaceEntry))
	}
}

func (r *recorder) threadEvents(id string) []SessionEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []SessionEvent
	for _, ev := range r.sessions {
		if ev.ThreadID == id {
			out = append(out, ev)
		}
	}
	return out
}

func (r *recorder) allRosters() []ThreadRoster {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.rosters)
}

// Fake harnesses: "fake" and "fake2" stream normally (two names, for mixed-harness rosters), "hang" never answers
// initialize, "authfail" fails session/new.
func fakeLookup(id string) (acp.AgentConfig, error) {
	var env []string
	name, badge := "Fake", "FAK"
	switch id {
	case "", "fake":
		id = "fake"
	case "fake2":
		name, badge = "Fake Two", "FK2"
	case "hang":
		env = []string{acptest.EnvHangInit + "=1"}
	case "authfail":
		env = []string{acptest.EnvAuthFail + "=1"}
	default:
		return acp.AgentConfig{}, fmt.Errorf("%w: %q", acp.ErrUnknownAgent, id)
	}
	return acp.AgentConfig{ID: id, Name: name, Badge: badge, Command: acptest.Command(), Args: acptest.Args(),
		Env: acptest.Env(env...)}, nil
}

// newTestSessions makes a manager over a registry holding workspace w1, a plain temp directory.
func newTestSessions(t *testing.T) (*SessionManager, *WorkspaceRegistry, *recorder) {
	t.Helper()
	rec := &recorder{}
	reg := NewWorkspaceRegistry(rec)
	reg.branch = func(string) string { return "" }
	if _, err := reg.Add(AddWorkspaceRequest{Name: "one", Roots: []string{t.TempDir()}}); err != nil {
		t.Fatal(err)
	}
	m := NewSessionManager(rec, reg)
	m.lookup = fakeLookup
	m.branch = func(string) string { return "feat/test" }
	t.Cleanup(m.Shutdown)
	return m, reg, rec
}

func createThread(t *testing.T, m *SessionManager, req CreateThreadRequest) ThreadInfo {
	t.Helper()
	if req.WorkspaceID == "" {
		req.WorkspaceID = "w1"
	}
	info, err := m.CreateThread(req)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func waitThreadState(t *testing.T, m *SessionManager, id string, s RunState) SessionSnapshot {
	t.Helper()
	var snap SessionSnapshot
	waitUntil(t, id+" "+string(s), func() bool {
		var err error
		snap, err = m.Snapshot(id)
		return err == nil && snap.State == s
	})
	return snap
}

// waitThreadTurns waits for a thread's n-th turn_complete and then for idle; it returns the last turn_complete.
func waitThreadTurns(t *testing.T, m *SessionManager, rec *recorder, id string, n int) SessionEvent {
	t.Helper()
	var last SessionEvent
	waitUntil(t, fmt.Sprintf("%s turn %d", id, n), func() bool {
		count := 0
		for _, ev := range rec.threadEvents(id) {
			if ev.Kind == EvTurnComplete {
				count++
				last = ev
			}
		}
		return count >= n
	})
	waitThreadState(t, m, id, StateIdle)
	return last
}

func snapshotText(s SessionSnapshot) string {
	var b strings.Builder
	for _, ev := range s.Events {
		b.WriteString(ev.Text + ev.Title + ev.Message + "|")
	}
	return b.String()
}

func TestFourThreadsStreamIndependently(t *testing.T) {
	m, reg, rec := newTestSessions(t)
	w2, err := reg.Add(AddWorkspaceRequest{Name: "two", Roots: []string{t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i, h := range []string{"fake", "fake2", "fake", "fake2"} {
		ws := "w1"
		if i%2 == 1 {
			ws = w2.ID
		}
		info := createThread(t, m, CreateThreadRequest{WorkspaceID: ws, Harness: h})
		if info.State != StateStarting || info.ThreadID != "t"+strconv.Itoa(i+1) || info.WorkspaceID != ws || info.Harness != h {
			t.Fatalf("created %+v", info)
		}
		ids = append(ids, info.ThreadID)
	}
	for _, id := range ids {
		waitThreadState(t, m, id, StateIdle)
	}

	// Every thread runs a stream turn, a tool turn and three echo turns at the same time as the others.
	const echoes = 3
	var wg sync.WaitGroup
	errs := make(chan error, len(ids))
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			turns := []string{acptest.PromptStream, acptest.PromptTool}
			for i := range echoes {
				turns = append(turns, fmt.Sprintf("msg-%s-%d", id, i))
			}
			for n, p := range turns {
				if err := m.SendPrompt(id, p); err != nil {
					errs <- fmt.Errorf("%s turn %d: %w", id, n, err)
					return
				}
				deadline := time.Now().Add(15 * time.Second)
				for {
					count := 0
					for _, ev := range rec.threadEvents(id) {
						if ev.Kind == EvTurnComplete {
							count++
						}
					}
					s, _ := m.Snapshot(id)
					if count == n+1 && s.State == StateIdle {
						break
					}
					if time.Now().After(deadline) {
						errs <- fmt.Errorf("%s turn %d never ended", id, n)
						return
					}
					time.Sleep(2 * time.Millisecond)
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	for _, id := range ids {
		evs := rec.threadEvents(id)
		// Per-thread seq: 1, 2, 3, ... in emit order, so threads never interleave in each other's sequence.
		for i, ev := range evs {
			if ev.Seq != int64(i+1) {
				t.Fatalf("%s: event %d has seq %d", id, i, ev.Seq)
			}
		}
		snap, err := m.Snapshot(id)
		if err != nil {
			t.Fatal(err)
		}
		if snap.ThreadID != id || snap.LastSeq != evs[len(evs)-1].Seq || snap.State != StateIdle {
			t.Fatalf("%s snapshot = %+v", id, snap)
		}
		text := snapshotText(snap)
		for i := range echoes {
			if !strings.Contains(text, fmt.Sprintf("echo: msg-%s-%d", id, i)) {
				t.Fatalf("%s lacks its echo %d: %s", id, i, text)
			}
		}
		if !strings.Contains(text, "Hello world") || !strings.Contains(text, "Edit main.go") {
			t.Fatalf("%s lacks its stream/tool turns: %s", id, text)
		}
		for _, other := range ids {
			if other != id && strings.Contains(text, "msg-"+other+"-") {
				t.Fatalf("%s history holds %s's messages: %s", id, other, text)
			}
		}
		if got, want := reduce(snap.Events), reduce(evs); !equalBlocks(got, want) {
			t.Fatalf("%s replay diverged from its live stream", id)
		}
	}
}

func TestPerThreadPermissionCancelStopCrashIsolation(t *testing.T) {
	m, _, rec := newTestSessions(t)
	var ids []string
	for range 4 {
		ids = append(ids, createThread(t, m, CreateThreadRequest{}).ThreadID)
	}
	for _, id := range ids {
		waitThreadState(t, m, id, StateIdle)
	}
	perm, hang, stream, crash := ids[0], ids[1], ids[2], ids[3]
	for id, p := range map[string]string{perm: acptest.PromptPermission, hang: acptest.PromptHang, crash: acptest.PromptCrash} {
		if err := m.SendPrompt(id, p); err != nil {
			t.Fatal(err)
		}
	}
	snap := waitThreadState(t, m, perm, StateWaitingPermission)
	waitUntil(t, "hang working", func() bool { s, _ := m.Snapshot(hang); return historyHasText(s, "working") })
	waitThreadState(t, m, crash, StateError)

	// Request ids are per thread: perm's "p1" is unknown to the others.
	reqID := snap.PendingPermissions[0].RequestID
	if err := m.RespondPermission(hang, PermissionResponse{RequestID: reqID, OptionID: "allow-once"}); !errors.Is(err, ErrUnknownPermission) {
		t.Fatalf("cross-thread respond err = %v", err)
	}
	// Cancelling hang ends only hang's turn.
	if err := m.CancelTurn(hang); err != nil {
		t.Fatal(err)
	}
	if end := waitThreadTurns(t, m, rec, hang, 1); end.StopReason != "cancelled" {
		t.Fatalf("hang stopReason = %q", end.StopReason)
	}
	if s, _ := m.Snapshot(perm); s.State != StateWaitingPermission || len(s.PendingPermissions) != 1 {
		t.Fatalf("perm disturbed by hang's cancel: %+v", s)
	}
	// stream keeps working while perm waits and crash is dead.
	if err := m.SendPrompt(stream, acptest.PromptStream); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, rec, stream, 1)
	// Answering perm finishes its turn alone.
	if err := m.RespondPermission(perm, PermissionResponse{RequestID: reqID, OptionID: "allow-once", Outcome: "selected"}); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, rec, perm, 1)
	// Stopping perm leaves the others' states alone.
	if err := m.SendPrompt(perm, acptest.PromptPermission); err != nil {
		t.Fatal(err)
	}
	waitThreadState(t, m, perm, StateWaitingPermission)
	if err := m.StopThread(perm); err != nil {
		t.Fatal(err)
	}
	want := map[string]RunState{perm: StateStopped, hang: StateIdle, stream: StateIdle, crash: StateError}
	for id, st := range want {
		if s, _ := m.Snapshot(id); s.State != st {
			t.Fatalf("%s state = %s, want %s", id, s.State, st)
		}
	}
	// No thread's events carry another thread's permission or crash.
	for _, id := range []string{hang, stream} {
		for _, ev := range rec.threadEvents(id) {
			if ev.Kind == EvPermissionRequest || ev.Kind == EvError {
				t.Fatalf("%s saw %s", id, ev.Kind)
			}
		}
	}
	// The roster reflects every thread's own state.
	roster := m.Roster()
	for _, ti := range roster.Threads {
		if ti.State != want[ti.ThreadID] {
			t.Fatalf("roster %s = %s, want %s", ti.ThreadID, ti.State, want[ti.ThreadID])
		}
	}
	if crashInfo := roster.Threads[3]; !strings.Contains(crashInfo.Error, "boom") {
		t.Fatalf("crash roster entry = %+v", crashInfo)
	}
}

func TestCreateThreadValidationAndDefaults(t *testing.T) {
	m, reg, rec := newTestSessions(t)
	root := reg.List()[0].Roots[0]
	if _, err := m.CreateThread(CreateThreadRequest{WorkspaceID: "w1", Harness: "nope"}); !errors.Is(err, acp.ErrUnknownAgent) {
		t.Fatalf("unknown harness err = %v", err)
	}
	if _, err := m.CreateThread(CreateThreadRequest{WorkspaceID: "w9"}); !errors.Is(err, ErrUnknownWorkspace) {
		t.Fatalf("unknown workspace err = %v", err)
	}
	if _, err := m.CreateThread(CreateThreadRequest{WorkspaceID: "w1", Cwd: t.TempDir()}); !errors.Is(err, ErrCwdOutsideWorkspace) {
		t.Fatalf("outside cwd err = %v", err)
	}
	if _, err := m.CreateThread(CreateThreadRequest{WorkspaceID: "w1", Cwd: filepath.Join(root, "..", filepath.Base(root)+"x")}); err == nil {
		t.Fatal("sibling cwd accepted")
	}
	if _, err := m.CreateThread(CreateThreadRequest{WorkspaceID: "w1", Cwd: "relative"}); err == nil {
		t.Fatal("relative cwd accepted")
	}
	if n := len(m.Roster().Threads); n != 0 {
		t.Fatalf("rejected creates left %d threads", n)
	}
	sub := filepath.Join(root, "pkg", "sub")
	mkdir(t, sub)
	a := createThread(t, m, CreateThreadRequest{Cwd: sub})
	b := createThread(t, m, CreateThreadRequest{Title: "  my thread  ", Harness: "fake2"})
	wantDefaultTitle := "one"
	if a.ThreadID != "t1" || a.Title != wantDefaultTitle || a.Cwd != sub || a.CreatedAt == "" || a.Branch != "feat/test" {
		t.Fatalf("a = %+v", a)
	}
	if b.ThreadID != "t2" || b.Title != "my thread" || b.Cwd != root || b.Harness != "fake2" {
		t.Fatalf("b = %+v", b)
	}
	snap := waitThreadState(t, m, a.ThreadID, StateIdle)
	if snap.ThreadID != "t1" || snap.WorkspaceID != "w1" || snap.Title != wantDefaultTitle || snap.Cwd != sub {
		t.Fatalf("snapshot = %+v", snap)
	}
	for _, ev := range rec.threadEvents("t1") {
		if ev.ThreadID != "t1" {
			t.Fatalf("event without its thread id: %+v", ev)
		}
	}
	// Ids are never reused.
	if err := m.CloseThread("t2"); err != nil {
		t.Fatal(err)
	}
	if c := createThread(t, m, CreateThreadRequest{}); c.ThreadID != "t3" {
		t.Fatalf("reused id: %+v", c)
	}
}

func TestUnknownThreadIsRejectedEverywhere(t *testing.T) {
	m, _, _ := newTestSessions(t)
	checks := map[string]error{
		"restart":  func() error { _, err := m.RestartThread("t9"); return err }(),
		"stop":     m.StopThread("t9"),
		"close":    m.CloseThread("t9"),
		"rename":   m.RenameThread("t9", "x"),
		"prompt":   m.SendPrompt("t9", "x"),
		"cancel":   m.CancelTurn("t9"),
		"respond":  m.RespondPermission("t9", PermissionResponse{RequestID: "p1", OptionID: "allow-once"}),
		"clear":    m.ClearEvents("t9"),
		"snapshot": func() error { _, err := m.Snapshot("t9"); return err }(),
	}
	for name, err := range checks {
		if !errors.Is(err, ErrUnknownThread) {
			t.Errorf("%s err = %v", name, err)
		}
	}
}

func TestRosterVersionsRenameAndClose(t *testing.T) {
	m, _, rec := newTestSessions(t)
	if r := m.Roster(); r.Version != 0 || r.Threads == nil || len(r.Threads) != 0 {
		t.Fatalf("empty roster = %+v", r)
	}
	a := createThread(t, m, CreateThreadRequest{})
	b := createThread(t, m, CreateThreadRequest{Harness: "fake2"})
	waitThreadState(t, m, a.ThreadID, StateIdle)
	waitThreadState(t, m, b.ThreadID, StateIdle)
	if err := m.RenameThread(a.ThreadID, "   "); !errors.Is(err, ErrEmptyTitle) {
		t.Fatalf("empty rename err = %v", err)
	}
	if err := m.RenameThread(a.ThreadID, "renamed"); err != nil {
		t.Fatal(err)
	}
	if err := m.CloseThread(b.ThreadID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Snapshot(b.ThreadID); !errors.Is(err, ErrUnknownThread) {
		t.Fatalf("snapshot of closed thread err = %v", err)
	}
	rosters := rec.allRosters()
	for i := 1; i < len(rosters); i++ {
		if rosters[i].Version != rosters[i-1].Version+1 {
			t.Fatalf("roster versions out of order: %d after %d", rosters[i].Version, rosters[i-1].Version)
		}
	}
	last := rosters[len(rosters)-1]
	if cur := m.Roster(); cur.Version != last.Version {
		t.Fatalf("ListThreads version %d, last emitted %d", cur.Version, last.Version)
	}
	if len(last.Threads) != 1 || last.Threads[0].ThreadID != a.ThreadID || last.Threads[0].Title != "renamed" ||
		last.Threads[0].State != StateIdle {
		t.Fatalf("final roster = %+v", last)
	}
	// Some roster showed each thread starting and then idle.
	seen := map[string]bool{}
	for _, r := range rosters {
		for _, ti := range r.Threads {
			seen[ti.ThreadID+":"+string(ti.State)] = true
		}
	}
	for _, k := range []string{"t1:starting", "t1:idle", "t2:starting", "t2:idle"} {
		if !seen[k] {
			t.Fatalf("no roster with %s: %v", k, seen)
		}
	}
}

func TestRestartThread(t *testing.T) {
	m, _, rec := newTestSessions(t)
	a := createThread(t, m, CreateThreadRequest{})
	waitThreadState(t, m, a.ThreadID, StateIdle)
	if _, err := m.RestartThread(a.ThreadID); !errors.Is(err, ErrSessionActive) {
		t.Fatalf("restart while idle err = %v", err)
	}
	if err := m.SendPrompt(a.ThreadID, "before"); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, rec, a.ThreadID, 1)
	if err := m.StopThread(a.ThreadID); err != nil {
		t.Fatal(err)
	}
	if s, _ := m.Snapshot(a.ThreadID); s.State != StateStopped || !historyHasText(s, "echo: before") {
		t.Fatalf("stopped snapshot = %+v", s)
	}
	info, err := m.RestartThread(a.ThreadID)
	if err != nil || info.ThreadID != a.ThreadID || info.State != StateStarting || info.Cwd != a.Cwd {
		t.Fatalf("restart = %+v, %v", info, err)
	}
	snap := waitThreadState(t, m, a.ThreadID, StateIdle)
	if historyHasText(snap, "echo: before") {
		t.Fatal("restart kept the old history")
	}

	// A failed start ends in error with the thread still in the roster; restart is allowed from error.
	f := createThread(t, m, CreateThreadRequest{Harness: "authfail"})
	snap = waitThreadState(t, m, f.ThreadID, StateError)
	if !strings.Contains(snap.Error, "authentication") {
		t.Fatalf("authfail snapshot = %+v", snap)
	}
	if _, err := m.RestartThread(f.ThreadID); err != nil {
		t.Fatal(err)
	}
	waitThreadState(t, m, f.ThreadID, StateError)
}

func TestCloseDuringStartingLeavesNoChild(t *testing.T) {
	m, _, _ := newTestSessions(t)
	before := liveChildren(t)
	info := createThread(t, m, CreateThreadRequest{Harness: "hang"})
	waitUntil(t, "agent spawned", func() bool {
		m.regMu.RLock()
		th := m.threads[info.ThreadID]
		m.regMu.RUnlock()
		th.mu.Lock()
		defer th.mu.Unlock()
		return th.client != nil
	})
	if err := m.CloseThread(info.ThreadID); err != nil {
		t.Fatal(err)
	}
	waitStarts(t, m)
	if r := m.Roster(); len(r.Threads) != 0 {
		t.Fatalf("roster after close = %+v", r)
	}
	if after := liveChildren(t); after > before {
		t.Fatalf("children: %d before, %d after close", before, after)
	}
}

func TestCreateThreadRacingShutdown(t *testing.T) {
	before := liveChildren(t)
	total := 0
	for round := range 5 {
		m, _, _ := newTestSessions(t)
		var wg sync.WaitGroup
		var mu sync.Mutex
		var created []ThreadInfo
		firstCreated := make(chan struct{}, 1)
		for i := range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				h := "fake"
				if i%2 == 1 {
					h = "hang"
				}
				info, err := m.CreateThread(CreateThreadRequest{WorkspaceID: "w1", Harness: h})
				if err != nil {
					if !errors.Is(err, ErrShuttingDown) && !errors.Is(err, ErrThreadClosed) {
						t.Errorf("round %d create err = %v", round, err)
					}
					return
				}
				mu.Lock()
				created = append(created, info)
				mu.Unlock()
				select {
				case firstCreated <- struct{}{}:
				default:
				}
			}()
		}
		if round == 4 && total == 0 {
			// Ensure at least one CreateThread wins the race before Shutdown even on slower process startup (e.g. Windows),
			// while the remaining concurrent CreateThread calls (including "hang") still race Shutdown.
			select {
			case <-firstCreated:
			case <-time.After(3 * time.Second):
			}
		} else {
			time.Sleep(time.Duration(round) * 5 * time.Millisecond)
		}
		m.Shutdown()
		wg.Wait()
		m.Shutdown() // idempotent
		if _, err := m.CreateThread(CreateThreadRequest{WorkspaceID: "w1"}); !errors.Is(err, ErrShuttingDown) {
			t.Fatalf("create after shutdown err = %v", err)
		}
		total += len(created)
		m.regMu.RLock()
		threads := slices.Clone(m.order)
		m.regMu.RUnlock()
		for _, th := range threads {
			th.mu.Lock()
			st, client := th.state, th.client
			th.mu.Unlock()
			if st != StateStopped || client != nil {
				t.Fatalf("round %d: %s left %s with client %v", round, th.id, st, client != nil)
			}
		}
	}
	if after := liveChildren(t); after > before {
		t.Fatalf("children: %d before, %d after shutdowns", before, after)
	}
	if total == 0 {
		t.Fatal("no create ever beat Shutdown; the race was not exercised")
	}
}

func TestCreateThreadRacingRemoveWorkspace(t *testing.T) {
	m, reg, _ := newTestSessions(t)
	for i := range 20 {
		ws, err := reg.Add(AddWorkspaceRequest{Roots: []string{t.TempDir()}})
		if err != nil {
			t.Fatal(err)
		}
		var info ThreadInfo
		var createErr, removeErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			info, createErr = m.CreateThread(CreateThreadRequest{WorkspaceID: ws.ID, Harness: "hang"})
		}()
		go func() { defer wg.Done(); removeErr = m.RemoveWorkspace(ws.ID) }()
		wg.Wait()
		switch {
		case createErr == nil && errors.Is(removeErr, ErrWorkspaceInUse):
			// The thread won: the workspace stays until its threads are closed.
			if !reg.has(ws.ID) {
				t.Fatalf("round %d: workspace removed under a live thread", i)
			}
			if err := m.CloseThread(info.ThreadID); err != nil {
				t.Fatal(err)
			}
			if err := m.RemoveWorkspace(ws.ID); err != nil {
				t.Fatalf("round %d: remove after close = %v", i, err)
			}
		case removeErr == nil && errors.Is(createErr, ErrUnknownWorkspace):
		default:
			t.Fatalf("round %d: create err %v, remove err %v", i, createErr, removeErr)
		}
		if reg.has(ws.ID) {
			t.Fatalf("round %d: workspace survived", i)
		}
	}
	if r := m.Roster(); len(r.Threads) != 0 {
		t.Fatalf("roster = %+v", r)
	}
}

func TestThreadCap(t *testing.T) {
	m, _, _ := newTestSessions(t)
	for range maxThreads {
		createThread(t, m, CreateThreadRequest{Harness: "hang"})
	}
	if _, err := m.CreateThread(CreateThreadRequest{WorkspaceID: "w1", Harness: "hang"}); !errors.Is(err, ErrTooManyThreads) {
		t.Fatalf("over-cap err = %v", err)
	}
	// Stopped threads still count; closing one frees a slot.
	if err := m.StopThread("t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateThread(CreateThreadRequest{WorkspaceID: "w1", Harness: "hang"}); !errors.Is(err, ErrTooManyThreads) {
		t.Fatalf("over-cap with a stopped thread err = %v", err)
	}
	if err := m.CloseThread("t1"); err != nil {
		t.Fatal(err)
	}
	if info := createThread(t, m, CreateThreadRequest{Harness: "hang"}); info.ThreadID != "t"+strconv.Itoa(maxThreads+1) {
		t.Fatalf("after close = %+v", info)
	}
}

func TestAgentsReportsAvailability(t *testing.T) {
	m, _, _ := newTestSessions(t)
	m.agents = func() []acp.AgentConfig {
		return []acp.AgentConfig{{ID: "fake", Name: "Fake", Badge: "FAK"}, {ID: "nope", Name: "Nope", Badge: "NOP"}}
	}
	agents := m.Agents()
	if len(agents) != 2 || !agents[0].Available || agents[0].Badge != "FAK" || agents[0].Detail != acptest.Command() {
		t.Fatalf("available agent = %+v", agents)
	}
	if agents[1].Available || !strings.Contains(agents[1].Detail, "unknown agent") {
		t.Fatalf("missing agent = %+v", agents[1])
	}
	// The real registry lists every harness preset.
	var ids []string
	for _, a := range NewSessionManager(&recorder{}, NewWorkspaceRegistry(&recorder{})).Agents() {
		ids = append(ids, a.ID+"/"+a.Badge)
	}
	if got := strings.Join(ids, ","); got != "agy/AGY,claude/CLD,codex/CDX" {
		t.Fatalf("registry agents = %s", got)
	}
}

func TestThreadDTOJSONKeys(t *testing.T) {
	b, _ := json.Marshal(ThreadRoster{Version: 2, Threads: []ThreadInfo{{ThreadID: "t1", WorkspaceID: "w1", State: StateIdle}}})
	for _, key := range []string{`"version":2`, `"threads":[`, `"threadId":"t1"`, `"workspaceId":"w1"`, `"state":"idle"`,
		`"title":""`, `"harness":""`, `"cwd":""`, `"branch":""`, `"sessionId":""`, `"model":""`, `"error":""`, `"createdAt":""`} {
		if !strings.Contains(string(b), key) {
			t.Fatalf("roster json %s lacks %s", b, key)
		}
	}
	b, _ = json.Marshal(SessionEvent{ThreadID: "t3", Seq: 1, Kind: EvSystem})
	if !strings.Contains(string(b), `"threadId":"t3"`) {
		t.Fatalf("event json %s", b)
	}
	b, _ = json.Marshal(AgentInfo{ID: "agy", Badge: "AGY"})
	for _, key := range []string{`"badge":"AGY"`, `"available":false`, `"detail":""`} {
		if !strings.Contains(string(b), key) {
			t.Fatalf("agent json %s lacks %s", b, key)
		}
	}
}

func TestSessionServiceDelegates(t *testing.T) {
	m, reg, _ := newTestSessions(t)
	s := NewSessionService(m)
	ws := NewWorkspaceService(reg, m)
	info, err := s.CreateThread(CreateThreadRequest{WorkspaceID: "w1"})
	if err != nil {
		t.Fatal(err)
	}
	waitThreadState(t, m, info.ThreadID, StateIdle)
	if r := s.ListThreads(); len(r.Threads) != 1 {
		t.Fatalf("ListThreads = %+v", r)
	}
	if err := ws.RemoveWorkspace("w1"); !errors.Is(err, ErrWorkspaceInUse) {
		t.Fatalf("remove in use err = %v", err)
	}
	if snap, err := s.GetThreadSnapshot(info.ThreadID); err != nil || snap.State != StateIdle {
		t.Fatalf("snapshot = %+v, %v", snap, err)
	}
	if err := s.CloseThread(info.ThreadID); err != nil {
		t.Fatal(err)
	}
	if err := ws.RemoveWorkspace("w1"); err != nil {
		t.Fatal(err)
	}
	if got := ws.ListWorkspaces(); len(got) != 0 {
		t.Fatalf("workspaces = %+v", got)
	}
	if err := s.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
}

// waitStarts waits for every start goroutine to finish.
func waitStarts(t *testing.T, m *SessionManager) {
	t.Helper()
	done := make(chan struct{})
	go func() { m.starts.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("start goroutines never finished")
	}
}

// liveChildren counts this process's child processes, unreaped ones included (Linux only; elsewhere it returns 0).
func liveChildren(t *testing.T) int {
	t.Helper()
	if runtime.GOOS != "linux" {
		return 0
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	self := strconv.Itoa(os.Getpid())
	n := 0
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
		if err != nil {
			continue
		}
		// pid (comm) state ppid ...; comm may hold spaces, so split after the last ')'.
		s := string(stat)
		fields := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
		if len(fields) >= 2 && fields[1] == self { // zombies count too: an unreaped child is a leak
			n++
		}
	}
	return n
}

func TestCreateThreadUsesStaticConfigDefaults(t *testing.T) {
	m, reg, _ := newTestSessions(t)
	roots, err := reg.roots("w1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := config.Save(roots[0], &config.Config{
		Version: config.CurrentVersion,
		Defaults: config.DefaultsConfig{
			Harness: "fake2",
			Model:   "cfg-model",
			Effort:  "high",
		},
	}, false); err != nil {
		t.Fatal(err)
	}

	// Empty harness/model/effort inherit from static config.
	// Note: acptest reports session model "fake-pro", so verify requestedModel on the thread alongside harness & effort.
	t1, err := m.CreateThread(CreateThreadRequest{WorkspaceID: "w1"})
	if err != nil {
		t.Fatal(err)
	}
	waitThreadState(t, m, t1.ThreadID, StateIdle)
	th1, err := m.get(t1.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	gotModel1, gotEffort1 := th1.getModelAndEffort()
	s1, err := m.Snapshot(t1.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if s1.Harness != "fake2" || gotModel1 != "cfg-model" || gotEffort1 != "high" || s1.Effort != "high" {
		t.Fatalf("expected static config defaults applied, got harness=%q reqModel=%q effort=%q snapEffort=%q", s1.Harness, gotModel1, gotEffort1, s1.Effort)
	}

	// Explicit request fields override static config defaults.
	t2, err := m.CreateThread(CreateThreadRequest{
		WorkspaceID: "w1",
		Harness:     "fake",
		Model:       "override-model",
		Effort:      "low",
	})
	if err != nil {
		t.Fatal(err)
	}
	waitThreadState(t, m, t2.ThreadID, StateIdle)
	th2, err := m.get(t2.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	gotModel2, gotEffort2 := th2.getModelAndEffort()
	s2, err := m.Snapshot(t2.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if s2.Harness != "fake" || gotModel2 != "override-model" || gotEffort2 != "low" || s2.Effort != "low" {
		t.Fatalf("expected explicit overrides preserved, got harness=%q reqModel=%q effort=%q snapEffort=%q", s2.Harness, gotModel2, gotEffort2, s2.Effort)
	}
}

func TestSessionManagerEnvIntegrationRemoteFilesPersistenceAndVaultIsolation(t *testing.T) {
	stateDir := t.TempDir()
	store := NewStateStore(stateDir)
	t.Cleanup(store.Close)

	rec := &recorder{}
	reg := NewWorkspaceRegistry(rec)
	reg.branch = func(string) string { return "" }
	reg.AttachStore(store)

	wsDir := realTemp(t)
	if _, err := config.Save(wsDir, &config.Config{
		Version: config.CurrentVersion,
		Environment: config.EnvironmentConfig{
			Target:  config.EnvVM,
			Host:    "10.0.0.9",
			User:    "dev",
			WorkDir: "/remote/only/project",
		},
	}, false); err != nil {
		t.Fatal(err)
	}
	ws, err := reg.Add(AddWorkspaceRequest{Name: "remote-vm", Roots: []string{wsDir}})
	if err != nil {
		t.Fatal(err)
	}
	if ws.EnvTarget != config.EnvVM || ws.EnvSummary != "vm (dev@10.0.0.9)" {
		t.Fatalf("WorkspaceEntry env metadata = target:%q summary:%q", ws.EnvTarget, ws.EnvSummary)
	}

	// Set up an in-memory vault with an auto-inject shell secret to confirm it is NOT leaked directly into
	// host wrapper agent.Env when workspace target is non-local.
	vStore, err := vault.NewStore(t.TempDir(), vault.NewMemoryKeyProvider())
	if err != nil {
		t.Fatal(err)
	}
	vMgr, err := NewVaultManagerWithStore("", vStore, rec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(vMgr.Shutdown)
	if _, err := vMgr.SaveCredential(vault.CredentialInput{
		Name:            "db-key",
		Kind:            vault.KindSecret,
		Scope:           ws.ID,
		EnvVar:          "REMOTE_ONLY_SECRET",
		Value:           "super-secret-value",
		AutoInjectShell: true,
	}); err != nil {
		t.Fatal(err)
	}

	runner := &stubEnvRunner{
		bins: map[string]string{"ssh": "/usr/bin/ssh"},
		runFn: func(ctx context.Context, name string, args []string, dir string, env []string, maxOutput int) (envexec.ExecResult, error) {
			joined := strings.Join(args, " ")
			if strings.Contains(joined, "find ") {
				return envexec.ExecResult{Stdout: "src/server.go\nREADME.md\n"}, nil
			}
			return envexec.ExecResult{}, nil
		},
	}
	envMgr := envexec.NewManagerWithRunner(stateDir, vMgr, rec, runner, "darwin")
	t.Cleanup(envMgr.Shutdown)

	m := NewSessionManager(rec, reg)
	m.AttachStore(store)
	m.lookup = fakeLookup
	m.branch = func(string) string { return "" }
	m.SetVaultManager(vMgr)
	m.SetEnvManager(envMgr)
	t.Cleanup(m.Shutdown)
	if err := m.StartMCPBroker(); err != nil {
		t.Fatal(err)
	}

	// Verify collectHostMCPPorts gathers both broker and vault internal loopback ports.
	ports := m.collectHostMCPPorts()
	if len(ports) < 2 {
		t.Fatalf("expected >=2 loopback MCP ports (broker + vault), got %v", ports)
	}

	// Verify thread lookup for a non-local workspace does NOT inject vaultShellEnv directly into agent.Env.
	th := m.newThread("t99", ws.ID, "remote")
	cfg, err := th.lookup("fake")
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range cfg.Env {
		if strings.HasPrefix(kv, "REMOTE_ONLY_SECRET=") {
			t.Fatalf("vaultShellEnv must NOT be injected directly into host agent.Env for non-local workspace: %v", cfg.Env)
		}
	}

	// Verify ListFiles remote fallback when guestCwd does not map to a host directory.
	th.mu.Lock()
	th.cwd = wsDir
	th.envTarget = config.EnvVM
	th.envSummary = "vm (dev@10.0.0.9)"
	th.guestCwd = "/remote/only/project"
	th.mu.Unlock()
	matches, err := th.ListFiles("server")
	if err != nil {
		t.Fatalf("remote ListFiles: %v", err)
	}
	if len(matches) != 1 || matches[0].Path != "src/server.go" || matches[0].Dir != "src" {
		t.Fatalf("remote ListFiles matches = %+v", matches)
	}

	// Verify EnvTarget / EnvSummary / GuestCwd persist through StateStore and restore cleanly on AttachStore.
	m.regMu.Lock()
	m.threads[th.id] = th
	m.order = append(m.order, th)
	m.nextID = 99
	m.regMu.Unlock()
	store.MarkThreadsDirty()
	if err := store.Flush(); err != nil {
		t.Fatal(err)
	}

	m2 := NewSessionManager(rec, reg)
	m2.AttachStore(store)
	t.Cleanup(m2.Shutdown)
	restored, err := m2.Snapshot("t99")
	if err != nil {
		t.Fatalf("restored snapshot: %v", err)
	}
	if restored.EnvTarget != config.EnvVM || restored.EnvSummary != "vm (dev@10.0.0.9)" || restored.GuestCwd != "/remote/only/project" {
		t.Fatalf("restored env metadata mismatch: %+v", restored)
	}
}

func TestResolveAgentForNonLocalWorkspaceGuestFallbackAndEnvStrip(t *testing.T) {
	rec := &recorder{}
	reg := NewWorkspaceRegistry(rec)
	reg.branch = func(string) string { return "" }

	vmDir := realTemp(t)
	if _, err := config.Save(vmDir, &config.Config{
		Version: config.CurrentVersion,
		Environment: config.EnvironmentConfig{
			Target:  config.EnvVM,
			Host:    "10.0.0.10",
			User:    "dev",
			WorkDir: "/srv/remote",
		},
	}, false); err != nil {
		t.Fatal(err)
	}
	vmWS, err := reg.Add(AddWorkspaceRequest{Name: "vm", Roots: []string{vmDir}})
	if err != nil {
		t.Fatal(err)
	}
	localWS, err := reg.Add(AddWorkspaceRequest{Name: "local", Roots: []string{realTemp(t)}})
	if err != nil {
		t.Fatal(err)
	}

	runner := &stubEnvRunner{
		bins: map[string]string{"ssh": "/usr/bin/ssh"},
		runFn: func(ctx context.Context, name string, args []string, dir string, env []string, maxOutput int) (envexec.ExecResult, error) {
			if strings.Contains(strings.Join(args, " "), "/srv/remote/src/app.go") {
				return envexec.ExecResult{Stdout: "12\t1700000000\npackage app\n"}, nil
			}
			return envexec.ExecResult{}, nil
		},
	}
	envMgr := envexec.NewManagerWithRunner(t.TempDir(), nil, rec, runner, "darwin")
	t.Cleanup(envMgr.Shutdown)

	// 1. Uninstalled host harness via HarnessManager: fails on local workspace, succeeds with guest fallback
	// (including account API key, without host config dir) on non-local workspace, and still rejects unknown IDs.
	hm := NewHarnessManager(t.TempDir(), rec)
	acc, err := hm.AddAccount("claude", "Work")
	if err != nil {
		t.Fatal(err)
	}
	if err := hm.SetAccountAPIKey("claude", acc.ID, "sk-ant-guest-key"); err != nil {
		t.Fatal(err)
	}

	m := NewSessionManager(rec, reg)
	m.SetHarnessManager(hm)
	m.SetEnvManager(envMgr)
	t.Cleanup(m.Shutdown)

	if _, err := m.resolveAgentForWorkspace(localWS.ID, "claude", acc.ID); !errors.Is(err, ErrHarnessNotInstalled) {
		t.Fatalf("local workspace uninstalled harness err = %v, want ErrHarnessNotInstalled", err)
	}
	guestCfg, err := m.resolveAgentForWorkspace(vmWS.ID, "claude", acc.ID)
	if err != nil {
		t.Fatalf("non-local guest fallback failed: %v", err)
	}
	if guestCfg.ID != "claude" || guestCfg.Command != "claude" {
		t.Fatalf("guestCfg = %+v", guestCfg)
	}
	hasAPIKey := false
	for _, kv := range guestCfg.Env {
		if kv == "ANTHROPIC_API_KEY=sk-ant-guest-key" {
			hasAPIKey = true
		}
		if strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") || strings.HasPrefix(kv, "CODEX_HOME=") || strings.HasPrefix(kv, "XDG_CONFIG_HOME=") {
			t.Fatalf("host account dir leaked into guest env: %v", guestCfg.Env)
		}
	}
	if !hasAPIKey {
		t.Fatalf("expected account API key in guest env, got %v", guestCfg.Env)
	}
	if _, err := m.resolveAgentForWorkspace(vmWS.ID, "bogus-harness", ""); !errors.Is(err, acp.ErrUnknownAgent) && !errors.Is(err, ErrUnknownHarness) {
		t.Fatalf("unknown harness err = %v, want ErrUnknownAgent/ErrUnknownHarness", err)
	}

	// 2. When host harness DOES resolve with host config dirs, non-local strips CLAUDE_CONFIG_DIR/CODEX_HOME/XDG_CONFIG_HOME
	// while preserving explicit API keys; local preserves them.
	m2 := NewSessionManager(rec, reg)
	m2.SetEnvManager(envMgr)
	m2.lookup = func(id string) (acp.AgentConfig, error) {
		return acp.AgentConfig{
			ID:      "claude",
			Name:    "Claude",
			Command: "/Users/host/bin/claude",
			Env: []string{
				"CLAUDE_CONFIG_DIR=/Users/host/.claude",
				"CODEX_HOME=/Users/host/.codex",
				"XDG_CONFIG_HOME=/Users/host/.config",
				"ANTHROPIC_API_KEY=sk-keep",
			},
		}, nil
	}
	t.Cleanup(m2.Shutdown)

	vmResolved, err := m2.resolveAgentForWorkspace(vmWS.ID, "claude", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(vmResolved.Env) != 1 || vmResolved.Env[0] != "ANTHROPIC_API_KEY=sk-keep" {
		t.Fatalf("non-local env should strip host config dirs only, got %v", vmResolved.Env)
	}
	localResolved, err := m2.resolveAgentForWorkspace(localWS.ID, "claude", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(localResolved.Env) != 4 {
		t.Fatalf("local env should preserve host config dirs, got %v", localResolved.Env)
	}

	// 3. SessionManager-wired thread.remoteReadFile reads guest files and rejects traversal.
	th := m2.newThread("t77", vmWS.ID, "vm-thread")
	absPath, data, trunc, err := th.remoteReadFile(context.Background(), "/srv/remote", "src/app.go", 1024)
	if err != nil || absPath != "/srv/remote/src/app.go" || string(data) != "package app\n" || trunc {
		t.Fatalf("remoteReadFile = %q %q %v err=%v", absPath, string(data), trunc, err)
	}
	if _, _, _, err := th.remoteReadFile(context.Background(), "/srv/remote", "../etc/passwd", 1024); err == nil {
		t.Fatal("expected remoteReadFile to reject escaping guest cwd")
	}
}

func TestSessionManagerLocalSandboxedWorkspaceRoutingVaultAndPersistence(t *testing.T) {
	stateDir := t.TempDir()
	store := NewStateStore(stateDir)
	t.Cleanup(store.Close)

	rec := &recorder{}
	reg := NewWorkspaceRegistry(rec)
	reg.branch = func(string) string { return "main" }
	reg.AttachStore(store)

	// 1. Local workspace with sandbox.mode = "workspace" and AllowFallback = true (for portable fake-agent run).
	sbxDir := realTemp(t)
	if _, err := config.Save(sbxDir, &config.Config{
		Version: config.CurrentVersion,
		Environment: config.EnvironmentConfig{
			Target: config.EnvLocal,
			Sandbox: &config.SandboxConfig{
				Mode:          config.SandboxWorkspace,
				AllowFallback: true,
			},
		},
	}, false); err != nil {
		t.Fatal(err)
	}
	sbxWS, err := reg.Add(AddWorkspaceRequest{Name: "local-sbx", Roots: []string{sbxDir}})
	if err != nil {
		t.Fatal(err)
	}
	if sbxWS.SandboxMode != config.SandboxWorkspace {
		t.Fatalf("WorkspaceEntry.SandboxMode = %q, want %q", sbxWS.SandboxMode, config.SandboxWorkspace)
	}

	// 2. Local workspace with sandbox.mode = "off" should NOT route through env launch.
	offDir := realTemp(t)
	if _, err := config.Save(offDir, &config.Config{
		Version: config.CurrentVersion,
		Environment: config.EnvironmentConfig{
			Target:  config.EnvLocal,
			Sandbox: &config.SandboxConfig{Mode: config.SandboxOff},
		},
	}, false); err != nil {
		t.Fatal(err)
	}
	offWS, err := reg.Add(AddWorkspaceRequest{Name: "local-off", Roots: []string{offDir}})
	if err != nil {
		t.Fatal(err)
	}
	if offWS.SandboxMode != "" {
		t.Fatalf("WorkspaceEntry.SandboxMode for off = %q, want empty", offWS.SandboxMode)
	}

	// Vault secret scoped to sbxWS: must NOT be injected directly in t.lookup, MUST pass via PrepareACPLaunch.
	vStore, err := vault.NewStore(t.TempDir(), vault.NewMemoryKeyProvider())
	if err != nil {
		t.Fatal(err)
	}
	vMgr, err := NewVaultManagerWithStore("", vStore, rec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(vMgr.Shutdown)
	if _, err := vMgr.SaveCredential(vault.CredentialInput{
		Name:            "sbx-token",
		Kind:            vault.KindSecret,
		Scope:           sbxWS.ID,
		EnvVar:          "SANDBOX_VAULT_TOKEN",
		Value:           "top-secret-local-sbx",
		AutoInjectShell: true,
	}); err != nil {
		t.Fatal(err)
	}

	// Runner without OS sandbox binary + AllowFallback=true exercises real sandbox.PrepareFor (process-isolation)
	// end-to-end with the fake ACP test binary on every host OS.
	envMgr := envexec.NewManagerWithRunner(stateDir, vMgr, rec, &stubEnvRunner{}, "darwin")
	t.Cleanup(envMgr.Shutdown)

	m := NewSessionManager(rec, reg)
	m.AttachStore(store)
	m.lookup = fakeLookup
	m.branch = func(string) string { return "main" }
	m.SetVaultManager(vMgr)
	m.SetEnvManager(envMgr)
	t.Cleanup(m.Shutdown)

	if !m.workspaceNeedsEnvLaunch(sbxWS.ID) {
		t.Fatal("workspaceNeedsEnvLaunch(sbxWS) = false, want true")
	}
	if m.workspaceNeedsEnvLaunch(offWS.ID) {
		t.Fatal("workspaceNeedsEnvLaunch(offWS) = true, want false")
	}

	// Confirm t.lookup does NOT inject vaultShellEnv directly into host agent.Env for a local sandboxed workspace.
	probeThread := m.newThread("t-probe", sbxWS.ID, "probe")
	lookedUp, err := probeThread.lookup("fake")
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range lookedUp.Env {
		if strings.HasPrefix(kv, "SANDBOX_VAULT_TOKEN=") {
			t.Fatalf("vaultShellEnv should pass through PrepareACPLaunch for local sandboxed workspace, not direct lookup: %v", lookedUp.Env)
		}
	}

	// Confirm t.prepareLaunch invokes envMgr.PrepareACPLaunch and passes vaultEnv through sandbox scrubbing.
	prepSpec, err := probeThread.prepareLaunch(context.Background(), lookedUp, sbxDir)
	if err != nil {
		t.Fatalf("probeThread.prepareLaunch: %v", err)
	}
	if prepSpec.SandboxMode != config.SandboxWorkspace || prepSpec.SandboxBackend == "" {
		t.Fatalf("prepareLaunch sandbox fields = mode:%q backend:%q", prepSpec.SandboxMode, prepSpec.SandboxBackend)
	}
	if prepSpec.AgentConfig.OnCleanup == nil {
		t.Fatal("expected non-nil OnCleanup from sandboxed PrepareACPLaunch")
	}
	hasVaultToken := false
	for _, kv := range prepSpec.AgentConfig.Env {
		if kv == "SANDBOX_VAULT_TOKEN=top-secret-local-sbx" {
			hasVaultToken = true
		}
	}
	if !hasVaultToken {
		t.Fatalf("expected vaultShellEnv passed through PrepareACPLaunch into scrubbed env, got %v", prepSpec.AgentConfig.Env)
	}
	prepSpec.AgentConfig.OnCleanup()

	// End-to-end thread start on local sandboxed workspace: verifies ThreadInfo, SessionSnapshot, EvState,
	// EvSystem sandbox notice, StateStore persistence across AttachStore, and clean Stop.
	created := createThread(t, m, CreateThreadRequest{WorkspaceID: sbxWS.ID, Harness: "fake"})
	waitThreadState(t, m, created.ThreadID, StateIdle)

	snap, err := m.Snapshot(created.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if snap.EnvTarget != "" || snap.SandboxMode != config.SandboxWorkspace || snap.SandboxBackend == "" {
		t.Fatalf("snap sandbox fields = envTarget:%q mode:%q backend:%q", snap.EnvTarget, snap.SandboxMode, snap.SandboxBackend)
	}

	var foundInfo bool
	for _, ti := range m.Roster().Threads {
		if ti.ThreadID == created.ThreadID {
			foundInfo = true
			if ti.SandboxMode != config.SandboxWorkspace || ti.SandboxBackend != snap.SandboxBackend {
				t.Fatalf("ThreadInfo sandbox fields = mode:%q backend:%q", ti.SandboxMode, ti.SandboxBackend)
			}
		}
	}
	if !foundInfo {
		t.Fatalf("thread %s missing from roster", created.ThreadID)
	}

	var foundStateEv, foundSandboxNotice bool
	for _, ev := range rec.threadEvents(created.ThreadID) {
		if ev.Kind == EvState && ev.State == StateIdle && ev.SandboxMode == config.SandboxWorkspace && ev.SandboxBackend == snap.SandboxBackend {
			foundStateEv = true
		}
		if ev.Kind == EvSystem && strings.HasPrefix(ev.Message, "sandbox active: workspace (") {
			foundSandboxNotice = true
		}
	}
	if !foundStateEv {
		t.Fatal("expected EvState with SandboxMode and SandboxBackend")
	}
	if !foundSandboxNotice {
		t.Fatal("expected EvSystem sandbox active notice")
	}

	if err := m.StopThread(created.ThreadID); err != nil {
		t.Fatal(err)
	}
	if err := store.Flush(); err != nil {
		t.Fatal(err)
	}

	// Reload into a fresh SessionManager and verify SandboxMode / SandboxBackend survive StateStore reload.
	m2 := NewSessionManager(rec, reg)
	m2.AttachStore(store)
	t.Cleanup(m2.Shutdown)
	restored, err := m2.Snapshot(created.ThreadID)
	if err != nil {
		t.Fatalf("restored snapshot: %v", err)
	}
	if restored.SandboxMode != config.SandboxWorkspace || restored.SandboxBackend != snap.SandboxBackend {
		t.Fatalf("restored sandbox fields = mode:%q backend:%q, want mode:%q backend:%q",
			restored.SandboxMode, restored.SandboxBackend, config.SandboxWorkspace, snap.SandboxBackend)
	}
}
