package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"apex/app/internal/acp"
	"apex/app/internal/acp/acptest"
)

type cp6Recorder struct {
	recorder
	uiMu    sync.Mutex
	uiPrefs []UIPrefs
}

func (r *cp6Recorder) Emit(event string, data any) {
	if event == EventUIPrefsChanged {
		r.uiMu.Lock()
		r.uiPrefs = append(r.uiPrefs, data.(UIPrefs))
		r.uiMu.Unlock()
		return
	}
	r.recorder.Emit(event, data)
}

func (r *cp6Recorder) prefsEvents() []UIPrefs {
	r.uiMu.Lock()
	defer r.uiMu.Unlock()
	out := make([]UIPrefs, len(r.uiPrefs))
	copy(out, r.uiPrefs)
	return out
}

func TestCP6ExitGatePersistenceRestartAndResumeRoundTrip(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "ApexCode")
	wsRoot1 := t.TempDir()
	wsRoot2 := t.TempDir()
	wsRoot3 := t.TempDir()

	makeLookup := func(fallbackSessionID string) func(string) (acp.AgentConfig, error) {
		return func(id string) (acp.AgentConfig, error) {
			switch id {
			case "", "loadable":
				return acp.AgentConfig{
					ID:      "loadable",
					Name:    "Loadable Agent",
					Badge:   "LDA",
					Command: acptest.Command(),
					Args:    acptest.Args(),
					Env: acptest.Env(
						acptest.EnvLoadSession+"=1",
						acptest.EnvLoadSessionReplay+"=1",
						acptest.EnvNewSessionID+"=sess-load-1",
					),
				}, nil
			case "fallback":
				return acp.AgentConfig{
					ID:      "fallback",
					Name:    "Fallback Agent",
					Badge:   "FBA",
					Command: acptest.Command(),
					Args:    acptest.Args(),
					Env: acptest.Env(
						acptest.EnvNewSessionID + "=" + fallbackSessionID,
					),
				}, nil
			default:
				return acp.AgentConfig{}, fmt.Errorf("%w: %q", acp.ErrUnknownAgent, id)
			}
		}
	}

	layoutBlob := `{"root":{"kind":"split","id":"s1","direction":"horizontal","ratio":0.5,"first":{"kind":"leaf","id":"p1","tabs":["t1"],"activeTabId":"t1"},"second":{"kind":"leaf","id":"p2","tabs":["t2"],"activeTabId":"t2"}},"activePaneId":"p1","zoomedPaneId":null,"nextId":3}`

	var t1LastSeqBeforeQuit int64

	// --- Run 1: create workspaces, threads, stream turns, close t3, save layout & prefs, shut down ---
	{
		store1 := newStateStore(stateDir, t.Logf)
		rec1 := &cp6Recorder{}
		ws1 := NewWorkspaceRegistry(rec1)
		ws1.branch = func(string) string { return "feat/apexcode" }
		if restored := ws1.AttachStore(store1); restored {
			t.Fatal("expected empty store on first launch")
		}

		sessions1 := NewSessionManager(rec1, ws1)
		sessions1.lookup = makeLookup("sess-fb-1")
		sessions1.branch = func(string) string { return "feat/apexcode" }
		sessions1.AttachStore(store1)
		if err := sessions1.StartMCPBroker(); err != nil {
			t.Fatal(err)
		}

		win1 := NewWindowManager(&fakeHost{}, "ApexCode")
		win1.SetThreads(sessions1)
		sessions1.SetObserver(win1)

		appSvc1 := NewAppService(win1, wsRoot1)
		appSvc1.SetStateStore(store1, ws1, rec1)
		sessSvc1 := NewSessionService(sessions1)
		wsSvc1 := NewWorkspaceService(ws1, sessions1)

		w1, err := wsSvc1.AddWorkspace(AddWorkspaceRequest{Name: "core-stack", Roots: []string{wsRoot1}})
		if err != nil || w1.ID != "w1" {
			t.Fatalf("AddWorkspace w1 = %+v, %v", w1, err)
		}
		w2, err := wsSvc1.AddWorkspace(AddWorkspaceRequest{Name: "research", Roots: []string{wsRoot2}})
		if err != nil || w2.ID != "w2" {
			t.Fatalf("AddWorkspace w2 = %+v, %v", w2, err)
		}
		if err := wsSvc1.PinWorkspace("w2", true); err != nil {
			t.Fatal(err)
		}
		if err := wsSvc1.SetActiveWorkspace("w2"); err != nil {
			t.Fatal(err)
		}

		th1, err := sessSvc1.CreateThread(CreateThreadRequest{WorkspaceID: "w1", Harness: "loadable", Title: "Orchestrator"})
		if err != nil || th1.ThreadID != "t1" {
			t.Fatalf("CreateThread t1 = %+v, %v", th1, err)
		}
		th2, err := sessSvc1.CreateThread(CreateThreadRequest{WorkspaceID: "w2", Harness: "fallback", Title: "Notes"})
		if err != nil || th2.ThreadID != "t2" {
			t.Fatalf("CreateThread t2 = %+v, %v", th2, err)
		}
		th3, err := sessSvc1.CreateThread(CreateThreadRequest{WorkspaceID: "w2", Harness: "fallback", Title: "Ephemeral"})
		if err != nil || th3.ThreadID != "t3" {
			t.Fatalf("CreateThread t3 = %+v, %v", th3, err)
		}

		waitThreadState(t, sessions1, "t1", StateIdle)
		waitThreadState(t, sessions1, "t2", StateIdle)
		waitThreadState(t, sessions1, "t3", StateIdle)

		if err := sessSvc1.SendPrompt("t1", acptest.PromptStream); err != nil {
			t.Fatal(err)
		}
		waitThreadTurns(t, sessions1, &rec1.recorder, "t1", 1)
		if err := sessSvc1.SendPrompt("t1", acptest.PromptTool); err != nil {
			t.Fatal(err)
		}
		waitThreadTurns(t, sessions1, &rec1.recorder, "t1", 2)
		if err := sessSvc1.SendPrompt("t1", "turn one before quit"); err != nil {
			t.Fatal(err)
		}
		waitThreadTurns(t, sessions1, &rec1.recorder, "t1", 3)

		if err := sessSvc1.SendPrompt("t2", "fallback turn before quit"); err != nil {
			t.Fatal(err)
		}
		waitThreadTurns(t, sessions1, &rec1.recorder, "t2", 1)

		// Close t3 before quitting: its transcript must be removed and its ID never reused on relaunch.
		if err := sessSvc1.CloseThread("t3"); err != nil {
			t.Fatal(err)
		}

		if err := appSvc1.SaveLayout(layoutBlob); err != nil {
			t.Fatal(err)
		}
		wantPrefs := DefaultUIPrefs()
		wantPrefs.Theme = ThemeHighContrast
		wantPrefs.FontSize = 15
		wantPrefs.UIScale = 1.5
		wantPrefs.ACPPrefs = map[string]ACPUIPrefs{
			"claude": {DefaultModel: "claude-sonnet-4-6", DefaultEffort: "high", AutoExpandTools: true},
		}
		if err := appSvc1.SaveUIPrefs(wantPrefs); err != nil {
			t.Fatal(err)
		}
		if gotPrefs := rec1.prefsEvents(); len(gotPrefs) != 1 || !reflect.DeepEqual(gotPrefs[0], wantPrefs) {
			t.Fatalf("expected EventUIPrefsChanged emission, got %+v", gotPrefs)
		}

		snap1, err := sessSvc1.GetThreadSnapshot("t1")
		if err != nil {
			t.Fatal(err)
		}
		t1LastSeqBeforeQuit = snap1.LastSeq

		// Simulate Wails ServiceShutdown across services + store close.
		_ = appSvc1.ServiceShutdown()
		_ = sessSvc1.ServiceShutdown()
		_ = wsSvc1.ServiceShutdown()
		store1.Close()

		if _, err := os.Stat(filepath.Join(stateDir, "transcripts", "t3.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("closed thread t3 transcript still exists: err=%v", err)
		}
	}

	// --- Run 2: fresh services on the same stateDir restore everything and resume seamlessly ---
	store2 := newStateStore(stateDir, t.Logf)
	t.Cleanup(store2.Close)

	rec2 := &cp6Recorder{}
	ws2 := NewWorkspaceRegistry(rec2)
	ws2.branch = func(string) string { return "feat/apexcode" }
	if restored := ws2.AttachStore(store2); !restored {
		t.Fatal("expected workspaces to restore from stateDir")
	}

	sessions2 := NewSessionManager(rec2, ws2)
	sessions2.lookup = makeLookup("sess-fb-2")
	sessions2.branch = func(string) string { return "feat/apexcode" }
	sessions2.AttachStore(store2)
	if err := sessions2.StartMCPBroker(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sessions2.Shutdown)

	win2 := NewWindowManager(&fakeHost{}, "ApexCode")
	win2.SetThreads(sessions2)
	sessions2.SetObserver(win2)

	appSvc2 := NewAppService(win2, wsRoot1)
	appSvc2.SetStateStore(store2, ws2, rec2)
	sessSvc2 := NewSessionService(sessions2)
	wsSvc2 := NewWorkspaceService(ws2, sessions2)

	// 1. Verify workspaces (pinned w2 first, then w1) and activeWorkspaceId.
	wsList := wsSvc2.ListWorkspaces()
	if len(wsList) != 2 || wsList[0].ID != "w2" || !wsList[0].Pinned || wsList[0].Name != "research" ||
		wsList[1].ID != "w1" || wsList[1].Name != "core-stack" {
		t.Fatalf("restored workspaces = %+v", wsList)
	}
	if got := wsSvc2.GetActiveWorkspace(); got != "w2" {
		t.Fatalf("restored active workspace = %q, want w2", got)
	}

	// 2. Verify UIState (activeWorkspaceId, layoutJson, prefs).
	ui := appSvc2.GetUIState()
	if ui.ActiveWorkspaceID != "w2" || ui.LayoutJSON != layoutBlob || ui.Prefs.Theme != ThemeHighContrast || ui.Prefs.FontSize != 15 || ui.Prefs.UIScale != 1.5 {
		t.Fatalf("restored UIState = %+v", ui)
	}

	// 3. Verify thread roster & stopped scrollback snapshots before resuming.
	roster := sessSvc2.ListThreads()
	if len(roster.Threads) != 2 || roster.Threads[0].ThreadID != "t1" || roster.Threads[1].ThreadID != "t2" {
		t.Fatalf("restored roster = %+v", roster)
	}
	for _, th := range roster.Threads {
		if th.State != StateStopped || th.SessionID != "" {
			t.Fatalf("restored thread should start stopped with empty live sessionId: %+v", th)
		}
	}

	snapT1, err := sessSvc2.GetThreadSnapshot("t1")
	if err != nil {
		t.Fatal(err)
	}
	if snapT1.State != StateStopped || snapT1.LastSeq < t1LastSeqBeforeQuit || len(snapT1.PendingPermissions) != 0 {
		t.Fatalf("restored t1 snapshot meta = %+v (beforeQuit=%d)", snapT1, t1LastSeqBeforeQuit)
	}
	for _, needle := range []string{"Thinking hard", "Hello world[image]", "Edit main.go", "turn one before quit", "echo: turn one before quit"} {
		if !snapshotContains(snapT1, needle) {
			t.Fatalf("restored t1 scrollback missing %q: %+v", needle, snapT1.Events)
		}
	}

	snapT2, err := sessSvc2.GetThreadSnapshot("t2")
	if err != nil {
		t.Fatal(err)
	}
	if !snapshotContains(snapT2, "echo: fallback turn before quit") {
		t.Fatalf("restored t2 scrollback missing prior turn: %+v", snapT2.Events)
	}

	// 4. Resume t1 (loadSession: true) -> calls session/load with sess-load-1, suppresses replay chunks, continues turn.
	preResumeSeqT1 := snapT1.LastSeq
	if info, err := sessSvc2.ResumeThread("t1"); err != nil || info.ThreadID != "t1" {
		t.Fatalf("ResumeThread t1 = %+v, %v", info, err)
	}
	resumedT1 := waitThreadState(t, sessions2, "t1", StateIdle)
	if resumedT1.SessionID != "sess-load-1" || resumedT1.PermissionMode != "plan" {
		t.Fatalf("resumed t1 expected session/load sess-load-1 & mode=plan, got %+v", resumedT1)
	}
	for _, ev := range rec2.threadEvents("t1") {
		if ev.Kind == EvClear {
			t.Fatal("ResumeThread t1 emitted EvClear, which would wipe frontend scrollback")
		}
		if ev.Seq <= preResumeSeqT1 {
			t.Fatalf("post-resume event seq %d <= preResumeSeq %d", ev.Seq, preResumeSeqT1)
		}
	}
	if snapshotContains(resumedT1, "replayed assistant chunk") || snapshotContains(resumedT1, "replayed thought") || snapshotContains(resumedT1, "Replayed tool") {
		t.Fatalf("session/load replay notifications leaked into restored scrollback: %+v", resumedT1.Events)
	}
	if !snapshotContainsSystem(resumedT1, "session resumed:") {
		t.Fatalf("missing session resumed notice: %+v", resumedT1.Events)
	}

	if err := sessSvc2.SendPrompt("t1", acptest.PromptInspectSession); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, sessions2, &rec2.recorder, "t1", 1)
	if err := sessSvc2.SendPrompt("t1", "turn two after resume"); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, sessions2, &rec2.recorder, "t1", 2)

	afterTurnT1, _ := sessSvc2.GetThreadSnapshot("t1")
	for _, needle := range []string{"echo: turn one before quit", "session=sess-load-1", "echo: turn two after resume"} {
		if !snapshotContains(afterTurnT1, needle) {
			t.Fatalf("t1 post-resume scrollback missing %q: %+v", needle, afterTurnT1.Events)
		}
	}

	// 5. Resume t2 (loadSession: false) -> falls back to session/new (sess-fb-2), emits fallback notice, keeps scrollback.
	if info, err := sessSvc2.ResumeThread("t2"); err != nil || info.ThreadID != "t2" {
		t.Fatalf("ResumeThread t2 = %+v, %v", info, err)
	}
	resumedT2 := waitThreadState(t, sessions2, "t2", StateIdle)
	if resumedT2.SessionID != "sess-fb-2" {
		t.Fatalf("resumed t2 expected new fallback sessionId sess-fb-2, got %+v", resumedT2)
	}
	for _, ev := range rec2.threadEvents("t2") {
		if ev.Kind == EvClear {
			t.Fatal("ResumeThread t2 fallback emitted EvClear")
		}
	}
	if !snapshotContainsSystem(resumedT2, "does not support session/load") {
		t.Fatalf("expected fallback system notice on t2, got %+v", resumedT2.Events)
	}
	if err := sessSvc2.SendPrompt("t2", acptest.PromptInspectSession); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, sessions2, &rec2.recorder, "t2", 1)
	afterTurnT2, _ := sessSvc2.GetThreadSnapshot("t2")
	for _, needle := range []string{"echo: fallback turn before quit", "session=sess-fb-2"} {
		if !snapshotContains(afterTurnT2, needle) {
			t.Fatalf("t2 post-fallback scrollback missing %q: %+v", needle, afterTurnT2.Events)
		}
	}

	// 6. Monotonic workspace & thread IDs: must advance past w2 and closed t3 (producing w3 and t4).
	w3, err := wsSvc2.AddWorkspace(AddWorkspaceRequest{Name: "third", Roots: []string{wsRoot3}})
	if err != nil || w3.ID != "w3" {
		t.Fatalf("expected monotonic workspace ID w3, got %+v, %v", w3, err)
	}
	th4, err := sessSvc2.CreateThread(CreateThreadRequest{WorkspaceID: "w3", Harness: "fallback", Title: "After Restart"})
	if err != nil || th4.ThreadID != "t4" {
		t.Fatalf("expected monotonic thread ID t4 (> closed t3), got %+v, %v", th4, err)
	}
	waitThreadState(t, sessions2, "t4", StateIdle)
}

func TestResumeFallbackAfterPartialReplayErrorRecoveryAndRestartEvClear(t *testing.T) {
	rec := &recorder{}
	reg := NewWorkspaceRegistry(rec)
	reg.branch = func(string) string { return "feat/test" }
	root := t.TempDir()
	if _, err := reg.Add(AddWorkspaceRequest{Name: "ws", Roots: []string{root}}); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	failLoad := false
	hangInit := false

	m := NewSessionManager(rec, reg)
	m.branch = func(string) string { return "feat/test" }
	m.lookup = func(id string) (acp.AgentConfig, error) {
		mu.Lock()
		fl, hi := failLoad, hangInit
		mu.Unlock()
		env := []string{
			acptest.EnvLoadSession + "=1",
			acptest.EnvLoadSessionReplay + "=1",
		}
		if fl {
			env = append(env, acptest.EnvLoadSessionFail+"=1", acptest.EnvNewSessionID+"=recovered-sess-2")
		} else {
			env = append(env, acptest.EnvNewSessionID+"=initial-sess-1")
		}
		if hi {
			env = append(env, acptest.EnvHangInit+"=1")
		}
		return acp.AgentConfig{
			ID:      "dynamic",
			Name:    "Dynamic Fake",
			Badge:   "DYN",
			Command: acptest.Command(),
			Args:    acptest.Args(),
			Env:     acptest.Env(env...),
		}, nil
	}
	t.Cleanup(m.Shutdown)

	// Unknown thread rejected on ResumeThread.
	if _, err := m.ResumeThread("t99"); !errors.Is(err, ErrUnknownThread) {
		t.Fatalf("unknown ResumeThread err = %v", err)
	}

	th := createThread(t, m, CreateThreadRequest{Harness: "dynamic"})
	waitThreadState(t, m, th.ThreadID, StateIdle)

	// ResumeThread rejected while idle.
	if _, err := m.ResumeThread(th.ThreadID); !errors.Is(err, ErrSessionActive) {
		t.Fatalf("active ResumeThread err = %v", err)
	}

	if err := m.SendPrompt(th.ThreadID, "important context"); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, rec, th.ThreadID, 1)

	// Crash mid-turn -> thread lands in StateError, retaining lastSessionID ("initial-sess-1") and scrollback.
	if err := m.SendPrompt(th.ThreadID, acptest.PromptCrash); err != nil {
		t.Fatal(err)
	}
	waitThreadState(t, m, th.ThreadID, StateError)

	// Abort a hanging ResumeThread with StopThread: must preserve lastSessionID & scrollback for retry.
	mu.Lock()
	hangInit = true
	mu.Unlock()
	if _, err := m.ResumeThread(th.ThreadID); err != nil {
		t.Fatal(err)
	}
	waitThreadState(t, m, th.ThreadID, StateStarting)
	if err := m.StopThread(th.ThreadID); err != nil {
		t.Fatal(err)
	}
	waitThreadState(t, m, th.ThreadID, StateStopped)

	// Now enable partial-replay-then-fail on session/load: agent streams replay chunks + mode="plan", then errors -32602.
	// ResumeThread must suppress all partial replay frames, scrub mode="plan", and fall back cleanly to session/new.
	mu.Lock()
	hangInit = false
	failLoad = true
	mu.Unlock()

	if _, err := m.ResumeThread(th.ThreadID); err != nil {
		t.Fatal(err)
	}
	snap := waitThreadState(t, m, th.ThreadID, StateIdle)
	if snap.SessionID != "recovered-sess-2" {
		t.Fatalf("expected fallback sessionId recovered-sess-2, got %+v", snap)
	}
	if snap.PermissionMode != "default" {
		t.Fatalf("partial replay mode leaked into fallback session: mode=%q, want default", snap.PermissionMode)
	}
	if snapshotContains(snap, "replayed assistant chunk") || snapshotContains(snap, "Replayed tool") {
		t.Fatalf("partial replay leaked into history on failed session/load: %+v", snap.Events)
	}
	if !snapshotContains(snap, "echo: important context") {
		t.Fatalf("original scrollback lost during partial-replay fallback: %+v", snap.Events)
	}
	if !snapshotContainsSystem(snap, "prior session initial-sess-1 could not be loaded") {
		t.Fatalf("missing partial-replay fallback notice: %+v", snap.Events)
	}

	// Verify RestartThread (unlike ResumeThread) emits EvClear before StateStarting and wipes history.
	if err := m.StopThread(th.ThreadID); err != nil {
		t.Fatal(err)
	}
	waitThreadState(t, m, th.ThreadID, StateStopped)
	beforeRestartCount := len(rec.threadEvents(th.ThreadID))
	if _, err := m.RestartThread(th.ThreadID); err != nil {
		t.Fatal(err)
	}
	restarted := waitThreadState(t, m, th.ThreadID, StateIdle)
	if snapshotContains(restarted, "echo: important context") {
		t.Fatalf("RestartThread kept prior history: %+v", restarted.Events)
	}
	postEvents := rec.threadEvents(th.ThreadID)[beforeRestartCount:]
	if len(postEvents) < 2 || postEvents[0].Kind != EvClear || postEvents[1].Kind != EvState || postEvents[1].State != StateStarting {
		t.Fatalf("expected RestartThread to emit EvClear then EvState(starting), got %+v", postEvents)
	}
}

func TestSessionServiceCheckHarnessHealthJSONContract(t *testing.T) {
	m, _, _ := newTestSessions(t)
	m.health = func(context.Context) []acp.HarnessHealth {
		return []acp.HarnessHealth{
			{ID: "agy", Name: "Antigravity", Badge: "AGY", Status: acp.HealthReady, Path: "/usr/local/bin/agy", Version: "agy 1.2.0", Detail: "ready"},
			{ID: "codex", Name: "Codex", Badge: "CDX", Status: acp.HealthMissing, Detail: "codex-acp not found"},
		}
	}
	svc := NewSessionService(m)
	got := svc.CheckHarnessHealth()
	if len(got) != 2 || got[0].Status != HealthReady || got[1].Status != HealthMissing {
		t.Fatalf("CheckHarnessHealth = %+v", got)
	}
	raw, err := json.Marshal(got[0])
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"id", "name", "badge", "status", "path", "version", "detail"} {
		if _, ok := obj[key]; !ok {
			t.Fatalf("HarnessHealth JSON missing key %q: %s", key, string(raw))
		}
	}
}

func snapshotContains(s SessionSnapshot, substr string) bool {
	for _, ev := range s.Events {
		if strings.Contains(ev.Text, substr) || strings.Contains(ev.Title, substr) || strings.Contains(ev.Message, substr) {
			return true
		}
	}
	return false
}

func snapshotContainsSystem(s SessionSnapshot, substr string) bool {
	for _, ev := range s.Events {
		if ev.Kind == EvSystem && strings.Contains(ev.Message, substr) {
			return true
		}
	}
	return false
}
