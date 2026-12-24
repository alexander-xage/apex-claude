package shell

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTranscriptArchive_NoLossPastHotRingCompressOnArchiveAndPageBack(t *testing.T) {
	stateDir := t.TempDir()
	wsDir := t.TempDir()

	store := newStateStore(stateDir, t.Logf)
	t.Cleanup(store.Close)

	em := &fakeEmitter{}
	ws := NewWorkspaceRegistry(em)
	ws.branch = func(string) string { return "" }
	ws.AttachStore(store)
	entry, err := ws.Add(AddWorkspaceRequest{Roots: []string{wsDir}})
	if err != nil {
		t.Fatalf("ws.Add: %v", err)
	}

	sm := NewSessionManager(em, ws)
	sm.branch = func(string) string { return "" }
	sm.AttachStore(store)
	t.Cleanup(sm.Shutdown)

	// Register a thread directly with a tiny in-memory hot ring so we exercise eviction into disk archive fast.
	th := sm.newThread("t1", entry.ID, "Long Session")
	th.cwd, th.dir = wsDir, wsDir
	th.ring = newEventRingWithCaps(10, 8<<10) // tiny 10-event / 8 KiB hot ring
	sm.regMu.Lock()
	sm.nextID = 1
	sm.threads["t1"] = th
	sm.order = append(sm.order, th)
	sm.regMu.Unlock()
	store.MarkThreadCreated("t1")

	// Emit 25 user+assistant turns (50 events > 10 hot ring cap).
	for i := 1; i <= 25; i++ {
		iCopy := i
		th.update(func() []SessionEvent {
			return []SessionEvent{
				{Kind: EvUserMessage, Text: fmt.Sprintf("user prompt #%d", iCopy)},
				{Kind: EvAgentChunk, Text: fmt.Sprintf("assistant reply #%d", iCopy)},
			}
		})
	}
	if err := store.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	// Snapshot must report HasEarlierHistory=true and Truncated=false (nothing lost!).
	snap, err := sm.Snapshot("t1")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.Truncated {
		t.Fatalf("expected Truncated=false when backed by full archive; got true")
	}
	if !snap.HasEarlierHistory {
		t.Fatalf("expected HasEarlierHistory=true after hot ring rotation")
	}
	if len(snap.Events) == 0 || snap.Events[0].Seq <= 1 {
		t.Fatalf("expected hot tail to start after seq 1, got len=%d first=%+v", len(snap.Events), snap.Events)
	}

	// Verify active archive lives at transcripts/t1.jsonl.
	if _, err := os.Stat(filepath.Join(stateDir, "transcripts", "t1.jsonl")); err != nil {
		t.Fatalf("expected t1.jsonl on disk: %v", err)
	}

	// LoadThreadHistory must page cleanly back to seq=1 without losing a single message!
	var collected []SessionEvent
	cursor := snap.Events[0].Seq
	for {
		page, err := sm.LoadThreadHistory("t1", cursor, 15)
		if err != nil {
			t.Fatalf("LoadThreadHistory(beforeSeq=%d): %v", cursor, err)
		}
		if page.TotalCount != 50 {
			t.Fatalf("TotalCount = %d, want 50", page.TotalCount)
		}
		collected = append(page.Events, collected...)
		if !page.HasMore {
			break
		}
		cursor = page.OldestSeq
	}
	all := append(collected, snap.Events...)
	if len(all) != 50 {
		t.Fatalf("reconstructed full history len = %d, want 50", len(all))
	}
	if all[0].Text != "user prompt #1" || all[49].Text != "assistant reply #25" {
		t.Fatalf("boundary mismatch: first=%q last=%q", all[0].Text, all[49].Text)
	}

	// Archiving compresses t1.jsonl -> t1.jsonl.gz, removes t1.jsonl, and clears RAM hot ring.
	if err := sm.ArchiveThread("t1"); err != nil {
		t.Fatalf("ArchiveThread: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "transcripts", "t1.jsonl.gz")); err != nil {
		t.Fatalf("expected compressed t1.jsonl.gz after ArchiveThread: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "transcripts", "t1.jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected uncompressed t1.jsonl removed after ArchiveThread; err=%v", err)
	}
	if !th.isLazyEvents() {
		t.Fatalf("expected archived thread ring evicted to lazy disk state")
	}

	// Restart into a fresh SessionManager and verify archived thread stays lazy on startup,
	// then hydrates full history transparently on Snapshot / LoadThreadHistory!
	store.Close()
	store2 := newStateStore(stateDir, t.Logf)
	t.Cleanup(store2.Close)
	ws2 := NewWorkspaceRegistry(em)
	ws2.branch = func(string) string { return "" }
	ws2.AttachStore(store2)
	sm2 := NewSessionManager(em, ws2)
	sm2.branch = func(string) string { return "" }
	sm2.AttachStore(store2)
	t.Cleanup(sm2.Shutdown)

	reloaded, err := sm2.get("t1")
	if err != nil {
		t.Fatalf("reloaded t1 missing: %v", err)
	}
	if !reloaded.isLazyEvents() {
		t.Fatalf("expected archived thread t1 to stay lazy (zero RAM) on startup")
	}

	// Hydrate via Snapshot and verify all 50 events load cleanly from .jsonl.gz.
	snap2, err := sm2.Snapshot("t1")
	if err != nil {
		t.Fatalf("Snapshot after restart: %v", err)
	}
	if snap2.Truncated || len(snap2.Events) != 50 {
		t.Fatalf("Snapshot from .jsonl.gz = len %d truncated=%v, want 50 false", len(snap2.Events), snap2.Truncated)
	}
	if snap2.Events[0].Text != "user prompt #1" || snap2.Events[49].Text != "assistant reply #25" {
		t.Fatalf("hydrated .jsonl.gz boundary mismatch: first=%q last=%q", snap2.Events[0].Text, snap2.Events[49].Text)
	}
}

func TestTranscriptArchive_SelfPrunesArchivedThreadsAfterSixMonths(t *testing.T) {
	stateDir := t.TempDir()
	wsDir := t.TempDir()

	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	store := newStateStore(stateDir, t.Logf)
	em := &fakeEmitter{}
	ws := NewWorkspaceRegistry(em)
	ws.branch = func(string) string { return "" }
	ws.AttachStore(store)
	entry, err := ws.Add(AddWorkspaceRequest{Roots: []string{wsDir}})
	if err != nil {
		t.Fatalf("ws.Add: %v", err)
	}

	sm := NewSessionManager(em, ws)
	sm.now = func() time.Time { return now }
	sm.branch = func(string) string { return "" }
	sm.AttachStore(store)

	addThread := func(id, title string, archived bool, archivedAt time.Time) *thread {
		th := sm.newThread(id, entry.ID, title)
		th.cwd, th.dir = wsDir, wsDir
		th.archived = archived
		if archived {
			th.archivedAt = archivedAt.UTC().Format(time.RFC3339)
		}
		th.createdAt = archivedAt.UTC().Format(time.RFC3339)
		th.lastActiveAt = archivedAt.UTC()
		sm.regMu.Lock()
		sm.nextID++
		sm.threads[id] = th
		sm.order = append(sm.order, th)
		sm.regMu.Unlock()
		th.update(func() []SessionEvent {
			return []SessionEvent{{Kind: EvUserMessage, Text: "msg for " + id}}
		})
		store.MarkThreadTranscriptDirty(id)
		return th
	}

	// t1: archived 185 days ago (> 6 months) -> MUST be pruned!
	addThread("t1", "Old Archived", true, now.Add(-185*24*time.Hour))
	// t2: archived 170 days ago (< 6 months) -> MUST be kept!
	addThread("t2", "Recent Archived", true, now.Add(-170*24*time.Hour))
	// t3: active (non-archived) 250 days old -> MUST NEVER be auto-pruned!
	addThread("t3", "Old Active", false, now.Add(-250*24*time.Hour))

	if err := store.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	_ = store.CompressTranscript("t1")
	_ = store.CompressTranscript("t2")

	// Live periodic prune sweep removes only t1.
	pruned := sm.PruneExpiredArchivedThreads()
	if pruned != 1 {
		t.Fatalf("PruneExpiredArchivedThreads = %d, want 1", pruned)
	}
	if err := store.Flush(); err != nil {
		t.Fatalf("Flush after prune: %v", err)
	}
	if _, err := sm.get("t1"); err == nil {
		t.Fatalf("expected expired archived thread t1 pruned")
	}
	if _, err := sm.get("t2"); err != nil {
		t.Fatalf("expected recent archived thread t2 retained: %v", err)
	}
	if _, err := sm.get("t3"); err != nil {
		t.Fatalf("expected active thread t3 retained: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "transcripts", "t1.jsonl.gz")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected pruned t1.jsonl.gz deleted; err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "transcripts", "t2.jsonl.gz")); err != nil {
		t.Fatalf("expected retained t2.jsonl.gz on disk: %v", err)
	}

	// Advance clock by 20 days (t2 is now 190 days old > 180 days) and reopen on startup -> AttachStore self-prunes t2!
	sm.Shutdown()
	store.Close()

	store2 := newStateStore(stateDir, t.Logf)
	t.Cleanup(store2.Close)
	ws2 := NewWorkspaceRegistry(em)
	ws2.branch = func(string) string { return "" }
	ws2.AttachStore(store2)
	sm2 := NewSessionManager(em, ws2)
	sm2.now = func() time.Time { return now.Add(20 * 24 * time.Hour) }
	sm2.branch = func(string) string { return "" }
	sm2.AttachStore(store2)
	t.Cleanup(sm2.Shutdown)

	if _, err := sm2.get("t2"); err == nil {
		t.Fatalf("expected AttachStore startup prune to remove now-expired t2")
	}
	if _, err := sm2.get("t3"); err != nil {
		t.Fatalf("expected active thread t3 to survive startup prune: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "transcripts", "t2.jsonl.gz")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected startup-pruned t2.jsonl.gz removed; err=%v", err)
	}
	// Verify legacy .json migration compatibility: write a legacy t9.json and confirm readTranscriptArchive loads it.
	legacy := `{"version":1,"threadId":"t9","lastSeq":2,"truncated":false,"events":[{"threadId":"t9","seq":1,"kind":"user_message","text":"legacy hi"}]}`
	if err := os.WriteFile(filepath.Join(stateDir, "transcripts", "t9.json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	evs, legacyTrunc, found, err := readTranscriptArchive(filepath.Join(stateDir, "transcripts"), "t9")
	if err != nil || !found || legacyTrunc || len(evs) != 1 || !strings.Contains(evs[0].Text, "legacy hi") {
		t.Fatalf("legacy readTranscriptArchive = (%+v, trunc=%v, found=%v, err=%v)", evs, legacyTrunc, found, err)
	}
}
