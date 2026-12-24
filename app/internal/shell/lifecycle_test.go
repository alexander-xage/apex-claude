package shell

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"apex/app/internal/acp"
	"apex/app/internal/acp/acptest"
)

func testLifecycleLookup(id string) (acp.AgentConfig, error) {
	return acp.AgentConfig{
		ID:      "fake",
		Name:    "Fake",
		Badge:   "FAK",
		Command: acptest.Command(),
		Args:    acptest.Args(),
		Env:     acptest.Env(acptest.EnvLoadSession + "=1"),
	}, nil
}

func TestThreadIdentityScratchAndMetadataPersistence(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "ApexCode")
	wsRoot := t.TempDir()

	// Seed a persisted projectless dir (t42) before startup to verify nextID advancement + preservation (never GC'd).
	persistedDir := filepath.Join(stateDir, "projectless", "t42")
	if err := os.MkdirAll(persistedDir, 0o700); err != nil {
		t.Fatalf("mkdir persisted projectless: %v", err)
	}
	if err := os.WriteFile(filepath.Join(persistedDir, "notes.md"), []byte("# keep me\n"), 0o600); err != nil {
		t.Fatalf("write persisted projectless note: %v", err)
	}

	var projectlessPath string
	{
		st := newStateStore(stateDir, t.Logf)
		rec := &recorder{}
		ws := NewWorkspaceRegistry(rec)
		ws.branch = func(string) string { return "main" }
		ws.AttachStore(st)
		wEntry, err := ws.Add(AddWorkspaceRequest{Name: "repo", Roots: []string{wsRoot}})
		if err != nil {
			t.Fatalf("add workspace: %v", err)
		}

		sm := NewSessionManager(rec, ws)
		sm.lookup = testLifecycleLookup
		sm.branch = func(string) string { return "main" }
		sm.AttachStore(st)

		// Persisted t42 directory MUST stay intact on AttachStore, while nextID advances past 42.
		if _, err := os.Stat(filepath.Join(persistedDir, "notes.md")); err != nil {
			t.Fatalf("expected persisted projectless dir %s to remain intact, err=%v", persistedDir, err)
		}

		// Create a workspace thread with explicit account, model/effort, and rename it.
		wsThread, err := sm.CreateThread(CreateThreadRequest{
			WorkspaceID: wEntry.ID,
			Harness:     "fake",
			AccountID:   "acc-work",
			Model:       "claude-sonnet-4-6:high",
		})
		if err != nil {
			t.Fatalf("CreateThread workspace: %v", err)
		}
		if wsThread.ThreadID != "t43" {
			t.Fatalf("expected threadId t43 (past orphan t42), got %q", wsThread.ThreadID)
		}
		if wsThread.Title != "repo" || wsThread.TitleSource != TitleSourceDefault {
			t.Fatalf("expected default workspace title \"repo\" (TitleSourceDefault), got %q (%q)", wsThread.Title, wsThread.TitleSource)
		}
		waitThreadState(t, sm, wsThread.ThreadID, StateIdle)

		if err := sm.RenameThread(wsThread.ThreadID, "Pinned Name"); err != nil {
			t.Fatalf("RenameThread: %v", err)
		}

		// Create a projectless thread (stored in <stateDir>/projectless/<threadId>).
		scThread, err := sm.CreateThread(CreateThreadRequest{
			Scratch:   true,
			Harness:   "fake",
			AccountID: "acc-personal",
			Model:     "o3",
			Effort:    "xhigh",
			Title:     "Knowledge Work",
		})
		if err != nil {
			t.Fatalf("CreateThread projectless: %v", err)
		}
		if !scThread.Scratch || scThread.WorkspaceID != "" || scThread.TitleSource != TitleSourceUser {
			t.Fatalf("unexpected projectless thread info: %+v", scThread)
		}
		projectlessPath = scThread.Cwd
		wantProjectlessPath := filepath.Join(stateDir, "projectless", scThread.ThreadID)
		if filepath.Clean(projectlessPath) != filepath.Clean(wantProjectlessPath) {
			t.Fatalf("projectless cwd = %q, want %q", projectlessPath, wantProjectlessPath)
		}
		if _, err := os.Stat(projectlessPath); err != nil {
			t.Fatalf("projectless dir missing: %v", err)
		}
		if err := os.WriteFile(filepath.Join(projectlessPath, "research.md"), []byte("findings\n"), 0o600); err != nil {
			t.Fatalf("write research.md: %v", err)
		}
		waitThreadState(t, sm, scThread.ThreadID, StateIdle)

		sm.Shutdown()
		st.Close()
	}

	// --- Run 2: restart and verify scratch thread, account, model, effort, and titleSource survive ---
	{
		st := newStateStore(stateDir, t.Logf)
		rec := &recorder{}
		ws := NewWorkspaceRegistry(rec)
		ws.branch = func(string) string { return "main" }
		ws.AttachStore(st)

		sm := NewSessionManager(rec, ws)
		sm.lookup = testLifecycleLookup
		sm.branch = func(string) string { return "main" }
		sm.AttachStore(st)
		defer func() {
			sm.Shutdown()
			st.Close()
		}()

		roster := sm.Roster()
		if len(roster.Threads) != 2 {
			t.Fatalf("expected 2 restored threads (workspace + scratch), got %d: %+v", len(roster.Threads), roster.Threads)
		}

		var gotWS, gotScratch *ThreadInfo
		for i := range roster.Threads {
			if roster.Threads[i].Scratch {
				gotScratch = &roster.Threads[i]
			} else {
				gotWS = &roster.Threads[i]
			}
		}
		if gotWS == nil || gotScratch == nil {
			t.Fatalf("missing restored thread: ws=%v scratch=%v", gotWS, gotScratch)
		}
		if gotWS.Title != "Pinned Name" || gotWS.TitleSource != TitleSourceUser {
			t.Fatalf("expected user-renamed title preserved, got %q (%q)", gotWS.Title, gotWS.TitleSource)
		}
		if gotWS.AccountID != "acc-work" || gotWS.Effort != "high" {
			t.Fatalf("expected account/effort restored, got account=%q effort=%q", gotWS.AccountID, gotWS.Effort)
		}
		// Verify agent session_info_update cannot overwrite user-renamed title after restart.
		rawWS, err := sm.get(gotWS.ThreadID)
		if err != nil {
			t.Fatalf("get ws thread: %v", err)
		}
		rawWS.onUpdate(rawWS.gen, acp.SessionNotification{
			Update: acp.SessionUpdate{Kind: acp.UpdateSessionInfo, SessionTitle: "Agent Auto Title"},
		})
		if title, _ := sm.ThreadTitle(gotWS.ThreadID); title != "Pinned Name" {
			t.Fatalf("user-renamed title was overwritten after restart: got %q", title)
		}

		if gotScratch.Title != "Knowledge Work" || gotScratch.AccountID != "acc-personal" || gotScratch.Effort != "xhigh" || gotScratch.Model != "o3" {
			t.Fatalf("projectless metadata mismatch: %+v", gotScratch)
		}
		if _, err := os.Stat(filepath.Join(projectlessPath, "research.md")); err != nil {
			t.Fatalf("projectless dir should survive restart: %v", err)
		}

		// CloseThread on a projectless thread MUST preserve its per-session folder on disk.
		if err := sm.CloseThread(gotScratch.ThreadID); err != nil {
			t.Fatalf("CloseThread projectless: %v", err)
		}
		if _, err := os.Stat(filepath.Join(projectlessPath, "research.md")); err != nil {
			t.Fatalf("expected projectless dir %s to persist after CloseThread, err=%v", projectlessPath, err)
		}
	}
}

func TestArchiveUnarchiveDetachedAndWorkspaceRemoval(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "ApexCode")
	wsRoot := t.TempDir()

	st := newStateStore(stateDir, t.Logf)
	rec := &recorder{}
	host := &fakeHost{}
	wm := NewWindowManager(host, "ApexCode")
	ws := NewWorkspaceRegistry(rec)
	ws.branch = func(string) string { return "main" }
	ws.AttachStore(st)
	wEntry, err := ws.Add(AddWorkspaceRequest{Name: "repo", Roots: []string{wsRoot}})
	if err != nil {
		t.Fatalf("add workspace: %v", err)
	}

	sm := NewSessionManager(rec, ws)
	sm.lookup = testLifecycleLookup
	sm.branch = func(string) string { return "main" }
	sm.AttachStore(st)
	wm.SetThreads(sm)
	sm.SetObserver(wm)
	defer func() {
		sm.Shutdown()
		st.Close()
	}()

	ti, err := sm.CreateThread(CreateThreadRequest{WorkspaceID: wEntry.ID, Harness: "fake"})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	waitThreadState(t, sm, ti.ThreadID, StateIdle)

	// Detach thread into floating window.
	if _, err := wm.DetachThread(ti.ThreadID); err != nil {
		t.Fatalf("DetachThread: %v", err)
	}

	// Workspace cannot be removed while an active thread exists.
	if err := sm.RemoveWorkspace(wEntry.ID); !errors.Is(err, ErrWorkspaceInUse) {
		t.Fatalf("expected ErrWorkspaceInUse, got %v", err)
	}

	// ArchiveThread stops the agent, closes the detached window with RedockArchived, and keeps transcript.
	if err := sm.ArchiveThread(ti.ThreadID); err != nil {
		t.Fatalf("ArchiveThread: %v", err)
	}
	if snap, err := sm.Snapshot(ti.ThreadID); err != nil || !snap.Archived || snap.State != StateStopped {
		t.Fatalf("unexpected archived snapshot: err=%v snap=%+v", err, snap)
	}
	if _, err := sm.ResumeThread(ti.ThreadID); !errors.Is(err, ErrThreadArchived) {
		t.Fatalf("expected ErrThreadArchived on ResumeThread, got %v", err)
	}
	if err := sm.SendPrompt(ti.ThreadID, "hi"); !errors.Is(err, ErrThreadArchived) {
		t.Fatalf("expected ErrThreadArchived on SendPrompt, got %v", err)
	}

	// Workspace CAN now be removed because only archived threads remain.
	if err := sm.RemoveWorkspace(wEntry.ID); err != nil {
		t.Fatalf("RemoveWorkspace after archiving threads: %v", err)
	}

	// UnarchiveThread restores thread to active roster and allows re-detaching (not tombstoned!).
	restored, err := sm.UnarchiveThread(ti.ThreadID)
	if err != nil {
		t.Fatalf("UnarchiveThread: %v", err)
	}
	if restored.Archived || restored.ArchivedAt != "" || restored.State != StateStopped {
		t.Fatalf("unexpected unarchived info: %+v", restored)
	}
	if _, err := wm.DetachThread(ti.ThreadID); err != nil {
		t.Fatalf("DetachThread after unarchive should succeed (not tombstoned): %v", err)
	}
}

func TestIdleSubprocessReaper(t *testing.T) {
	wsRoot := t.TempDir()
	rec := &recorder{}
	ws := NewWorkspaceRegistry(rec)
	ws.branch = func(string) string { return "main" }
	wEntry, err := ws.Add(AddWorkspaceRequest{Name: "repo", Roots: []string{wsRoot}})
	if err != nil {
		t.Fatalf("add workspace: %v", err)
	}

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	sm := NewSessionManager(rec, ws)
	sm.lookup = testLifecycleLookup
	sm.branch = func(string) string { return "main" }
	sm.now = func() time.Time { return now }
	defer sm.Shutdown()

	t1, err := sm.CreateThread(CreateThreadRequest{WorkspaceID: wEntry.ID, Harness: "fake"})
	if err != nil {
		t.Fatalf("CreateThread t1: %v", err)
	}
	waitThreadState(t, sm, t1.ThreadID, StateIdle)

	// Advance clock by 10m: below 30m threshold -> nothing reaped.
	now = now.Add(10 * time.Minute)
	if n := sm.ReapIdle(30 * time.Minute); n != 0 {
		t.Fatalf("expected 0 reaped at 10m, got %d", n)
	}

	// Create t2 at T+10m; advance to T+35m -> t1 (35m idle) reaped, t2 (25m idle) stays idle.
	t2, err := sm.CreateThread(CreateThreadRequest{WorkspaceID: wEntry.ID, Harness: "fake"})
	if err != nil {
		t.Fatalf("CreateThread t2: %v", err)
	}
	waitThreadState(t, sm, t2.ThreadID, StateIdle)

	now = now.Add(25 * time.Minute)
	if n := sm.ReapIdle(30 * time.Minute); n != 1 {
		t.Fatalf("expected 1 reaped at T+35m, got %d", n)
	}
	snap1, _ := sm.Snapshot(t1.ThreadID)
	snap2, _ := sm.Snapshot(t2.ThreadID)
	if snap1.State != StateStopped {
		t.Fatalf("expected t1 stopped by idle reaper, got %q", snap1.State)
	}
	if snap2.State != StateIdle {
		t.Fatalf("expected t2 still idle, got %q", snap2.State)
	}
}
