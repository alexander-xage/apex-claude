package shell

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"apex/app/internal/acp"
	"apex/app/internal/acp/acptest"
	"apex/app/internal/mcpbroker"
)

type fakeTimer struct {
	delay time.Duration
	ch    chan time.Time
}

type fakeRecoveryClock struct {
	mu     sync.Mutex
	cur    time.Time
	timers []fakeTimer
}

func newFakeRecoveryClock() *fakeRecoveryClock {
	return &fakeRecoveryClock{cur: time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)}
}

func (c *fakeRecoveryClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cur
}

func (c *fakeRecoveryClock) advance(d time.Duration) {
	c.mu.Lock()
	c.cur = c.cur.Add(d)
	c.mu.Unlock()
}

func (c *fakeRecoveryClock) after(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	c.mu.Lock()
	c.timers = append(c.timers, fakeTimer{delay: d, ch: ch})
	c.mu.Unlock()
	return ch
}

func (c *fakeRecoveryClock) pendingCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

func (c *fakeRecoveryClock) recordedDelays() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]time.Duration, len(c.timers))
	for i, tm := range c.timers {
		out[i] = tm.delay
	}
	return out
}

func (c *fakeRecoveryClock) fireTimer(idx int) {
	c.mu.Lock()
	tm := c.timers[idx]
	now := c.cur.Add(tm.delay)
	c.cur = now
	c.mu.Unlock()
	select {
	case tm.ch <- now:
	default:
	}
}

func TestLiveThreadChunkSplitting32KiBUTF8AndReplay(t *testing.T) {
	m, log := newTestThread(t)
	startTest(t, m)

	// Multi-byte UTF-8 prompt > 96 KiB so the echoed chunk spans multiple 32 KiB splits across rune boundaries.
	multiUTF8 := strings.Repeat("αβγ🚀日本語-0123456789\n", 4200)
	mark := len(log.all())
	if err := m.SendPrompt(multiUTF8); err != nil {
		t.Fatal(err)
	}
	waitTurnEnd(t, m, log, 1)

	liveTurn := log.all()[mark:]
	var chunkEvents []SessionEvent
	for i, ev := range liveTurn {
		if i > 0 && ev.Seq != liveTurn[i-1].Seq+1 {
			t.Fatalf("non-contiguous seq in split stream: %d after %d", ev.Seq, liveTurn[i-1].Seq)
		}
		if ev.Kind == EvAgentChunk {
			chunkEvents = append(chunkEvents, ev)
			if len(ev.Text) == 0 || len(ev.Text) > maxCoalescedChunkBytes {
				t.Fatalf("live split chunk len=%d outside (0, %d]", len(ev.Text), maxCoalescedChunkBytes)
			}
			if !utf8.ValidString(ev.Text) {
				t.Fatal("live split chunk broke UTF-8 boundary")
			}
		}
	}
	if len(chunkEvents) < 3 {
		t.Fatalf("expected >=3 split live agent_chunk events, got %d", len(chunkEvents))
	}

	snap := m.Snapshot()
	if snap.Truncated {
		t.Fatal("unexpected truncation under 4 MiB")
	}
	var snapChunks []SessionEvent
	for _, ev := range snap.Events {
		if ev.Kind == EvAgentChunk {
			snapChunks = append(snapChunks, ev)
		}
	}
	if len(snapChunks) != len(chunkEvents) {
		t.Fatalf("stored chunk count %d != broadcast live chunk count %d", len(snapChunks), len(chunkEvents))
	}
	for i := range chunkEvents {
		if snapChunks[i].Seq != chunkEvents[i].Seq || snapChunks[i].Text != chunkEvents[i].Text {
			t.Fatalf("chunk %d mismatch between live and stored ring", i)
		}
	}

	// Verify reduce() equivalence between live stream, stored snapshot, and unsplit single-chunk representation.
	gotLive := reduce(log.all())
	gotSnap := reduce(snap.Events)
	if !equalBlocks(gotLive, gotSnap) {
		t.Fatal("reduce(snapshot) diverged from reduce(live)")
	}
	wantText := "echo: " + multiUTF8
	foundAssistant := false
	for _, b := range gotSnap {
		if b.Kind == string(EvAgentChunk) && b.Text == wantText {
			foundAssistant = true
		}
	}
	if !foundAssistant {
		t.Fatal("rejoined assistant block text did not match full unsplit output")
	}
}

func TestCrashRecoveryPreservesScrollbackCancelsPermissionsAndDrainsQueuedA2A(t *testing.T) {
	clk := newFakeRecoveryClock()
	sigFile := filepath.Join(t.TempDir(), "crash-now")

	var mu sync.Mutex
	loadSupported := true
	loadFail := false
	newSessionID := "sess-1"

	m, _, rec := newTestSessions(t)
	m.now = clk.now
	m.after = clk.after
	m.lookup = func(id string) (acp.AgentConfig, error) {
		mu.Lock()
		ls, lf, sid := loadSupported, loadFail, newSessionID
		mu.Unlock()
		env := []string{
			acptest.EnvSignal + "=" + sigFile,
			acptest.EnvNewSessionID + "=" + sid,
		}
		if ls {
			env = append(env, acptest.EnvLoadSession+"=1", acptest.EnvLoadSessionReplay+"=1")
		}
		if lf {
			env = append(env, acptest.EnvLoadSessionFail+"=1")
		}
		return acp.AgentConfig{
			ID: "fake", Name: "Fake", Badge: "FAK",
			Command: acptest.Command(), Args: acptest.Args(), Env: acptest.Env(env...),
		}, nil
	}

	sender := createThread(t, m, CreateThreadRequest{Title: "Sender"})
	target := createThread(t, m, CreateThreadRequest{Title: "Target"})
	waitThreadState(t, m, sender.ThreadID, StateIdle)
	initSnap := waitThreadState(t, m, target.ThreadID, StateIdle)
	if initSnap.SessionID != "sess-1" {
		t.Fatalf("initial sessionId = %q", initSnap.SessionID)
	}

	// Build scrollback before crash.
	if err := m.SendPrompt(target.ThreadID, "keep-this-scrollback"); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, rec, target.ThreadID, 1)

	// Enter waiting-permission, queue 2 A2A messages while busy, then trigger unexpected crash.
	if err := m.SendPrompt(target.ThreadID, acptest.PromptPermissionCrash); err != nil {
		t.Fatal(err)
	}
	permSnap := waitThreadState(t, m, target.ThreadID, StateWaitingPermission)
	if len(permSnap.PendingPermissions) != 1 {
		t.Fatalf("expected 1 pending permission, got %+v", permSnap.PendingPermissions)
	}

	for _, msg := range []string{"a2a-before-crash-1", "a2a-before-crash-2"} {
		res, err := m.SendMessage(context.Background(), sender.ThreadID, mcpbroker.SendMessageArgs{
			To:   target.ThreadID,
			Body: msg,
		})
		if err != nil || res.Delivery != "queued" {
			t.Fatalf("queueing A2A before crash: res=%+v err=%v", res, err)
		}
	}

	// Crash child process unexpectedly while permission is pending.
	if err := os.WriteFile(sigFile, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}

	var errSnap SessionSnapshot
	waitUntil(t, "recovering backoff state", func() bool {
		errSnap, _ = m.Snapshot(target.ThreadID)
		return errSnap.State == StateError && errSnap.Recovering && errSnap.CrashCount == 1
	})
	if len(errSnap.PendingPermissions) != 0 {
		t.Fatalf("pending permissions not cleared on crash: %+v", errSnap.PendingPermissions)
	}
	if delays := clk.recordedDelays(); len(delays) != 1 || delays[0] != 1*time.Second {
		t.Fatalf("expected 1s first backoff, got %v", delays)
	}

	// Verify roster also carries Recovering=true, CrashCount=1.
	roster := m.Roster()
	foundRoster := false
	for _, info := range roster.Threads {
		if info.ThreadID == target.ThreadID {
			foundRoster = info.Recovering && info.CrashCount == 1 && info.State == StateError
		}
	}
	if !foundRoster {
		t.Fatalf("roster missing recovery fields: %+v", roster)
	}

	// Queue a 3rd A2A message while target is in recovering backoff wait.
	res3, err := m.SendMessage(context.Background(), sender.ThreadID, mcpbroker.SendMessageArgs{
		To:   target.ThreadID,
		Body: "a2a-during-backoff-3",
	})
	if err != nil || res3.Delivery != "queued" || res3.QueueDepth != 3 {
		t.Fatalf("queueing A2A during recovery backoff: res=%+v err=%v", res3, err)
	}

	// Fire 1s backoff timer -> target recovers via session/load ("sess-1"), suppresses duplicate replay, and drains
	// all 3 queued A2A messages in strict FIFO order!
	clk.fireTimer(0)
	// Turn 1 was "keep-this-scrollback"; turns 2, 3, 4 are the 3 drained A2A turns.
	waitThreadTurns(t, m, rec, target.ThreadID, 4)
	recSnap := waitThreadState(t, m, target.ThreadID, StateIdle)

	if recSnap.Recovering || recSnap.CrashCount != 0 || recSnap.SessionID != "sess-1" {
		t.Fatalf("recovered snapshot = %+v", recSnap)
	}
	fullText := snapshotText(recSnap)
	if !strings.Contains(fullText, "echo: keep-this-scrollback") {
		t.Fatalf("scrollback lost across crash recovery: %s", fullText)
	}
	if strings.Contains(fullText, "replayed assistant chunk") {
		t.Fatalf("session/load replay duplicated into preserved scrollback: %s", fullText)
	}
	i1 := strings.Index(fullText, "a2a-before-crash-1")
	i2 := strings.Index(fullText, "a2a-before-crash-2")
	i3 := strings.Index(fullText, "a2a-during-backoff-3")
	if i1 < 0 || i2 <= i1 || i3 <= i2 {
		t.Fatalf("queued A2A messages did not drain in FIFO order (%d, %d, %d): %s", i1, i2, i3, fullText)
	}

	// Crash #2 with session/load failing (-32602): verify clean fallback to session/new ("sess-fallback-2").
	mu.Lock()
	loadFail = true
	newSessionID = "sess-fallback-2"
	mu.Unlock()
	if err := m.SendPrompt(target.ThreadID, acptest.PromptCrash); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "second crash backoff", func() bool {
		s, _ := m.Snapshot(target.ThreadID)
		return s.State == StateError && s.Recovering && s.CrashCount == 2 && clk.pendingCount() == 2
	})
	if delays := clk.recordedDelays(); delays[1] != 2*time.Second {
		t.Fatalf("expected 2s second backoff, got %v", delays)
	}
	clk.fireTimer(1)
	fbSnap := waitThreadState(t, m, target.ThreadID, StateIdle)
	if fbSnap.SessionID != "sess-fallback-2" || fbSnap.Recovering || fbSnap.CrashCount != 0 {
		t.Fatalf("fallback recovery snapshot = %+v", fbSnap)
	}
	if !strings.Contains(snapshotText(fbSnap), "prior session sess-1 could not be loaded") {
		t.Fatalf("missing fallback system notice: %+v", fbSnap.Events)
	}
}

func TestCrashRecoveryStopCloseAndShutdownCancelImmediatelyWithZeroGoroutineLeaks(t *testing.T) {
	// Warm up one thread start/stop so runtime background pools settle before measuring baseline goroutines.
	{
		warmM, _, _ := newTestSessions(t)
		th := createThread(t, warmM, CreateThreadRequest{})
		waitThreadState(t, warmM, th.ThreadID, StateIdle)
		warmM.Shutdown()
	}
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	baseGoroutines := runtime.NumGoroutine()

	clk := newFakeRecoveryClock()
	var mu sync.Mutex
	hangOnRecovery := false

	rec := &recorder{}
	reg := NewWorkspaceRegistry(rec)
	reg.branch = func(string) string { return "" }
	if _, err := reg.Add(AddWorkspaceRequest{Name: "ws", Roots: []string{t.TempDir()}}); err != nil {
		t.Fatal(err)
	}
	m := NewSessionManager(rec, reg)
	m.now = clk.now
	m.after = clk.after
	m.branch = func(string) string { return "feat/test" }
	m.lookup = func(id string) (acp.AgentConfig, error) {
		mu.Lock()
		hang := hangOnRecovery
		mu.Unlock()
		var env []string
		if hang {
			env = append(env, acptest.EnvHangInit+"=1")
		}
		return acp.AgentConfig{
			ID: "fake", Name: "Fake", Badge: "FAK",
			Command: acptest.Command(), Args: acptest.Args(), Env: acptest.Env(env...),
		}, nil
	}

	sender := createThread(t, m, CreateThreadRequest{Title: "Sender"})
	tStop := createThread(t, m, CreateThreadRequest{Title: "ToStop"})
	tClose := createThread(t, m, CreateThreadRequest{Title: "ToClose"})
	tShut := createThread(t, m, CreateThreadRequest{Title: "ToShutdown"})
	for _, id := range []string{sender.ThreadID, tStop.ThreadID, tClose.ThreadID, tShut.ThreadID} {
		waitThreadState(t, m, id, StateIdle)
	}

	// 1. StopThread during backoff with a queued A2A message: cancels immediately, logs dropped A2A, never restarts.
	for _, id := range []string{tStop.ThreadID, tClose.ThreadID, tShut.ThreadID} {
		if err := m.SendPrompt(id, acptest.PromptCrash); err != nil {
			t.Fatal(err)
		}
	}
	waitUntil(t, "all 3 threads in backoff", func() bool { return clk.pendingCount() == 3 })

	if _, err := m.SendMessage(context.Background(), sender.ThreadID, mcpbroker.SendMessageArgs{
		To:   tStop.ThreadID,
		Body: "must-not-vanish-silently",
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.StopThread(tStop.ThreadID); err != nil {
		t.Fatal(err)
	}
	stoppedSnap, err := m.Snapshot(tStop.ThreadID)
	if err != nil || stoppedSnap.State != StateStopped || stoppedSnap.Recovering || stoppedSnap.CrashCount != 0 {
		t.Fatalf("after StopThread during backoff: %+v err=%v", stoppedSnap, err)
	}
	if !strings.Contains(snapshotText(stoppedSnap), "dropped 1 queued A2A message(s): session stopped") {
		t.Fatalf("queued A2A message lost without system notice on StopThread: %+v", stoppedSnap.Events)
	}

	// 2. CloseThread during backoff: removes thread and cancels timer.
	if err := m.CloseThread(tClose.ThreadID); err != nil {
		t.Fatal(err)
	}

	// 3. Fire all 3 timers: tStop and tClose must NOT restart; tShut enters a hanging recovery handshake, then Shutdown
	// aborts it cleanly.
	mu.Lock()
	hangOnRecovery = true
	mu.Unlock()
	for i := 0; i < 3; i++ {
		clk.fireTimer(i)
	}
	waitUntil(t, "tShut in active recovery starting", func() bool {
		s, sErr := m.Snapshot(tShut.ThreadID)
		return sErr == nil && s.State == StateStarting && s.Recovering
	})
	if s, _ := m.Snapshot(tStop.ThreadID); s.State != StateStopped {
		t.Fatalf("tStop restarted after StopThread: %+v", s)
	}

	m.Shutdown()

	waitUntil(t, "goroutines return to baseline", func() bool {
		runtime.GC()
		// Allow tiny +2 runtime jitter from GC/finalizer goroutines.
		return runtime.NumGoroutine() <= baseGoroutines+2
	})
}

func TestCrashRecoveryAuthErrorNeverRetriesAndAbortsActiveRecovery(t *testing.T) {
	clk := newFakeRecoveryClock()
	var mu sync.Mutex
	authFail := true

	m, _, _ := newTestSessions(t)
	m.now = clk.now
	m.after = clk.after
	m.lookup = func(id string) (acp.AgentConfig, error) {
		mu.Lock()
		af := authFail
		mu.Unlock()
		var env []string
		if af {
			env = append(env, acptest.EnvAuthFail+"=1")
		}
		return acp.AgentConfig{
			ID: "fake", Name: "Fake", Badge: "FAK",
			Command: acptest.Command(), Args: acptest.Args(), Env: acptest.Env(env...),
		}, nil
	}

	// 1. Initial start failure with CodeAuthRequired must NOT trigger auto-recovery.
	t1 := createThread(t, m, CreateThreadRequest{Title: "InitialAuthFail"})
	s1 := waitThreadState(t, m, t1.ThreadID, StateError)
	if s1.Recovering || s1.CrashCount != 0 || clk.pendingCount() != 0 {
		t.Fatalf("initial auth failure must not schedule recovery: snap=%+v timers=%d", s1, clk.pendingCount())
	}

	// 2. Live session crashes, then auth expires before Attempt 1 runs -> Attempt 1 hits CodeAuthRequired and aborts
	// recovery immediately without scheduling Attempt 2.
	mu.Lock()
	authFail = false
	mu.Unlock()
	sender := createThread(t, m, CreateThreadRequest{Title: "Sender"})
	t2 := createThread(t, m, CreateThreadRequest{Title: "MidAuthFail"})
	waitThreadState(t, m, sender.ThreadID, StateIdle)
	waitThreadState(t, m, t2.ThreadID, StateIdle)

	if err := m.SendPrompt(t2.ThreadID, acptest.PromptCrash); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "t2 in backoff", func() bool { return clk.pendingCount() == 1 })
	if _, err := m.SendMessage(context.Background(), sender.ThreadID, mcpbroker.SendMessageArgs{
		To:   t2.ThreadID,
		Body: "queued-before-auth-abort",
	}); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	authFail = true
	mu.Unlock()
	clk.fireTimer(0)

	var aborted SessionSnapshot
	waitUntil(t, "t2 recovery aborted on auth error", func() bool {
		aborted, _ = m.Snapshot(t2.ThreadID)
		return aborted.State == StateError && !aborted.Recovering
	})
	if aborted.CrashCount != 1 || clk.pendingCount() != 1 {
		t.Fatalf("expected auth error to abort recovery after attempt 1: snap=%+v timers=%d", aborted, clk.pendingCount())
	}
	txt := snapshotText(aborted)
	if !strings.Contains(txt, "auto-recovery aborted: harness requires authentication") ||
		!strings.Contains(txt, "dropped 1 queued A2A message(s)") {
		t.Fatalf("missing auth abort or dropped A2A notice: %s", txt)
	}
}

func TestCrashRecoveryRetryCapExponentialBackoffAndRollingWindow(t *testing.T) {
	clk := newFakeRecoveryClock()
	var mu sync.Mutex
	failStartBin := false

	sigFile := filepath.Join(t.TempDir(), "crash4")
	m, _, _ := newTestSessions(t)
	m.now = clk.now
	m.after = clk.after
	m.lookup = func(id string) (acp.AgentConfig, error) {
		mu.Lock()
		bad := failStartBin
		mu.Unlock()
		cmd := acptest.Command()
		if bad {
			cmd = filepath.Join(t.TempDir(), "missing-binary")
		}
		return acp.AgentConfig{
			ID: "fake", Name: "Fake", Badge: "FAK",
			Command: cmd, Args: acptest.Args(),
			Env: acptest.Env(acptest.EnvSignal + "=" + sigFile),
		}, nil
	}

	sender := createThread(t, m, CreateThreadRequest{Title: "Sender"})
	th := createThread(t, m, CreateThreadRequest{Title: "Flaky"})
	waitThreadState(t, m, sender.ThreadID, StateIdle)
	waitThreadState(t, m, th.ThreadID, StateIdle)

	// Crash 1 -> Attempt 1/3 scheduled (1s).
	if err := m.SendPrompt(th.ThreadID, acptest.PromptCrash); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "attempt 1 scheduled", func() bool { return clk.pendingCount() == 1 })
	clk.fireTimer(0) // recovers to StateIdle
	waitThreadState(t, m, th.ThreadID, StateIdle)

	// Advance 10s (inside 60s window) -> Crash 2 -> Attempt 2/3 scheduled (2s).
	// Make Attempt 2's handshake fail so it immediately chains into Attempt 3/3 (4s)!
	clk.advance(10 * time.Second)
	mu.Lock()
	failStartBin = true
	mu.Unlock()
	if err := m.SendPrompt(th.ThreadID, acptest.PromptCrash); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "attempt 2 scheduled", func() bool { return clk.pendingCount() == 2 })
	clk.fireTimer(1) // Attempt 2 fails handshake -> schedules Attempt 3/3 (4s)
	waitUntil(t, "attempt 3 scheduled", func() bool { return clk.pendingCount() == 3 })

	s3, _ := m.Snapshot(th.ThreadID)
	if !s3.Recovering || s3.CrashCount != 3 || s3.State != StateError {
		t.Fatalf("attempt 3 state = %+v", s3)
	}
	wantDelays := []time.Duration{1 * time.Second, 2 * time.Second, 4 * time.Second}
	if got := clk.recordedDelays(); len(got) != 3 || got[0] != wantDelays[0] || got[1] != wantDelays[1] || got[2] != wantDelays[2] {
		t.Fatalf("backoff schedule = %v, want %v", got, wantDelays)
	}

	// Restore binary so Attempt 3 recovers, then crash 5s later (still inside 60s window!) -> EXHAUSTED!
	mu.Lock()
	failStartBin = false
	mu.Unlock()
	clk.fireTimer(2)
	waitThreadState(t, m, th.ThreadID, StateIdle)

	clk.advance(5 * time.Second)
	// Queue an A2A message during a busy turn that crashes on the 4th crash -> must be logged as dropped on exhaustion.
	if err := m.SendPrompt(th.ThreadID, acptest.PromptPermissionCrash); err != nil {
		t.Fatal(err)
	}
	waitThreadState(t, m, th.ThreadID, StateWaitingPermission)
	if _, err := m.SendMessage(context.Background(), sender.ThreadID, mcpbroker.SendMessageArgs{
		To:   th.ThreadID,
		Body: "queued-at-exhaustion",
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sigFile, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	var exhausted SessionSnapshot
	waitUntil(t, "recovery exhausted", func() bool {
		exhausted, _ = m.Snapshot(th.ThreadID)
		return exhausted.State == StateError && !exhausted.Recovering && exhausted.CrashCount == 3
	})
	if clk.pendingCount() != 3 {
		t.Fatalf("exhausted supervisor must not schedule a 4th timer, got %d", clk.pendingCount())
	}
	exText := snapshotText(exhausted)
	if !strings.Contains(exText, "auto-recovery exhausted after 3 attempts") ||
		!strings.Contains(exText, "dropped 1 queued A2A message(s): auto-recovery exhausted") {
		t.Fatalf("missing exhaustion or dropped-A2A notice: %s", exText)
	}

	// Manual ResumeThread recovers cleanly; advancing >60s past rolling window resets retry budget back to 1/3 (1s).
	if _, err := m.ResumeThread(th.ThreadID); err != nil {
		t.Fatal(err)
	}
	waitThreadState(t, m, th.ThreadID, StateIdle)

	clk.advance(65 * time.Second)
	if err := m.SendPrompt(th.ThreadID, acptest.PromptCrash); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "fresh window attempt 1 scheduled", func() bool { return clk.pendingCount() == 4 })
	freshSnap, _ := m.Snapshot(th.ThreadID)
	if !freshSnap.Recovering || freshSnap.CrashCount != 1 || clk.recordedDelays()[3] != 1*time.Second {
		t.Fatalf("rolling window did not reset to attempt 1 (1s): snap=%+v delays=%v", freshSnap, clk.recordedDelays())
	}
}

func TestManualResumeRacingAutoRecoveryBackoffAndHandshake(t *testing.T) {
	clk := newFakeRecoveryClock()
	var mu sync.Mutex
	hangInit := false

	m, _, rec := newTestSessions(t)
	m.now = clk.now
	m.after = clk.after
	m.lookup = func(id string) (acp.AgentConfig, error) {
		mu.Lock()
		h := hangInit
		mu.Unlock()
		env := []string{acptest.EnvLoadSession + "=1"}
		if h {
			env = append(env, acptest.EnvHangInit+"=1")
		}
		return acp.AgentConfig{
			ID: "fake", Name: "Fake", Badge: "FAK",
			Command: acptest.Command(), Args: acptest.Args(), Env: acptest.Env(env...),
		}, nil
	}

	th := createThread(t, m, CreateThreadRequest{Title: "Racer"})
	waitThreadState(t, m, th.ThreadID, StateIdle)
	if err := m.SendPrompt(th.ThreadID, "race-history"); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, rec, th.ThreadID, 1)

	// 1. Manual ResumeThread during backoff wait supersedes timer immediately.
	if err := m.SendPrompt(th.ThreadID, acptest.PromptCrash); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "in backoff 1", func() bool { return clk.pendingCount() == 1 })

	info, err := m.ResumeThread(th.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if info.Recovering || info.CrashCount != 0 {
		t.Fatalf("manual ResumeThread must clear recovery flags immediately: %+v", info)
	}
	waitThreadState(t, m, th.ThreadID, StateIdle)
	// Firing the stale backoff timer now is a complete no-op.
	clk.fireTimer(0)
	if s, _ := m.Snapshot(th.ThreadID); s.State != StateIdle || s.Recovering {
		t.Fatalf("stale backoff timer disturbed resumed session: %+v", s)
	}

	// 2. Manual ResumeThread racing an ALREADY IN-FLIGHT auto-recovery handshake (StateStarting && Recovering).
	if err := m.SendPrompt(th.ThreadID, acptest.PromptCrash); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "in backoff 2", func() bool { return clk.pendingCount() == 2 })
	mu.Lock()
	hangInit = true
	mu.Unlock()
	clk.fireTimer(1)
	waitUntil(t, "auto-recovery actively starting", func() bool {
		s, _ := m.Snapshot(th.ThreadID)
		return s.State == StateStarting && s.Recovering
	})

	// Unhang future spawns and call manual ResumeThread while auto-recovery is stuck in StateStarting!
	mu.Lock()
	hangInit = false
	mu.Unlock()
	if _, err := m.ResumeThread(th.ThreadID); err != nil {
		t.Fatalf("manual ResumeThread racing active auto-recovery failed: %v", err)
	}
	finalSnap := waitThreadState(t, m, th.ThreadID, StateIdle)
	if finalSnap.Recovering || finalSnap.CrashCount != 0 || !strings.Contains(snapshotText(finalSnap), "echo: race-history") {
		t.Fatalf("manual ResumeThread racing active auto-recovery lost history or flags: %+v", finalSnap)
	}
}
