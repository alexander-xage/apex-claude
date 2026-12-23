package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"apex/app/internal/acp"
)

type agySwarmTestEmitter struct {
	mu     sync.Mutex
	events []AgySwarmSnapshot
	ch     chan AgySwarmSnapshot
}

func newAgySwarmTestEmitter() *agySwarmTestEmitter {
	return &agySwarmTestEmitter{ch: make(chan AgySwarmSnapshot, 32)}
}

func (e *agySwarmTestEmitter) Emit(event string, data any) {
	if event != EventAgySwarmChanged {
		return
	}
	snap, ok := data.(AgySwarmSnapshot)
	if !ok {
		return
	}
	e.mu.Lock()
	e.events = append(e.events, snap)
	e.mu.Unlock()
	select {
	case e.ch <- snap:
	default:
	}
}

func (e *agySwarmTestEmitter) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.events)
}

func waitSwarmEvent(t *testing.T, ch <-chan AgySwarmSnapshot, timeout time.Duration) AgySwarmSnapshot {
	t.Helper()
	select {
	case snap := <-ch:
		return snap
	case <-time.After(timeout):
		t.Fatalf("timed out after %v waiting for %s", timeout, EventAgySwarmChanged)
		return AgySwarmSnapshot{}
	}
}

func newTestSwarmManager(emitter Emitter, appDataDirs ...string) *SessionManager {
	m := NewSessionManager(emitter, NewWorkspaceRegistry(emitter))
	m.agySwarmAppDataDirs = appDataDirs
	return m
}

func attachTestThread(m *SessionManager, id, harness, sessionID string, archived bool) *thread {
	t := m.newThread(id, "", id)
	t.harness = harness
	t.sessionID = sessionID
	t.archived = archived
	m.regMu.Lock()
	m.threads[id] = t
	m.order = append(m.order, t)
	m.regMu.Unlock()
	return t
}

func writeSwarmFile(t *testing.T, dir, name string, content []byte) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, content, 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	return p
}

func TestGetAgySwarmParseSortMentionsAndScreenshots(t *testing.T) {
	appData := t.TempDir()
	sessionID := "sess-104"
	swarmDir := filepath.Join(appData, "brain", sessionID, ".system_generated", "swarm")

	coordCID := "conv-coord"
	worker1CID := "conv-w1"
	worker2CID := "conv-w2"

	// Valid screenshot inside worker-1's brain dir.
	validPNG := []byte("\x89PNG\r\n\x1a\nfake-png-bytes")
	w1BrainDir := filepath.Join(appData, "brain", worker1CID)
	validShotPath := writeSwarmFile(t, w1BrainDir, "screen.png", validPNG)

	// Disallowed screenshot outside brain dir.
	outsideShotPath := writeSwarmFile(t, t.TempDir(), "secret.png", validPNG)

	// Disallowed symlink inside worker-1's brain dir pointing outside.
	symlinkShotPath := filepath.Join(w1BrainDir, "escape.png")
	hasSymlink := false
	var symlinkErr error
	if err := os.Symlink(outsideShotPath, symlinkShotPath); err == nil {
		hasSymlink = true
	} else {
		var errno syscall.Errno
		if runtime.GOOS == "windows" && ((errors.As(err, &errno) && errno == 1314) || strings.Contains(strings.ToLower(err.Error()), "privilege")) {
			symlinkErr = err
		} else {
			t.Fatalf("symlink: %v", err)
		}
	}

	// Disallowed traversal path inside post text.
	traversalPath := filepath.Join(w1BrainDir, "..", "..", "secret.png")

	// Disallowed non-image extension inside worker-1's brain dir.
	txtPath := writeSwarmFile(t, w1BrainDir, "notes.txt", []byte("nope"))

	// Oversized valid image inside worker-1's brain dir (> 2 MiB -> kept without DataURL).
	bigShotPath := writeSwarmFile(t, w1BrainDir, "huge.png", bytes.Repeat([]byte{0x41}, agySwarmMaxScreenshotBytes+1))

	writeSwarmFile(t, swarmDir, "swarm.json", []byte(`{
		"version": 1,
		"backend": "local",
		"swarm_id": "swarm-uuid-1",
		"created_at": "2026-12-17T19:41:22Z"
	}`))

	writeSwarmFile(t, swarmDir, "members.json", []byte(fmt.Sprintf(`{
		"title": "Native Swarm Reader",
		"members": {
			"z-killed": {
				"conversation_id": "conv-zk",
				"role": "worker",
				"desired_state": "KILLED",
				"phase": "KILLED",
				"wake_mode": "working",
				"killed": true,
				"model": "gemini-4-neon"
			},
			"alpha-stopped": {
				"conversation_id": "conv-as",
				"role": "worker",
				"desired_state": "STOPPED",
				"phase": "RUNNING",
				"wake_mode": "mentions"
			},
			"worker-2": {
				"conversation_id": %q,
				"role": "worker",
				"desired_state": "RUNNING",
				"phase": "RUNNING",
				"wake_mode": "mentions",
				"wait_since": 3,
				"last_read_seq": 3,
				"model": "gemini-4-helium"
			},
			"worker-1": {
				"conversation_id": %q,
				"role": "worker",
				"desired_state": "RUNNING",
				"phase": "RUNNING",
				"wake_mode": "working",
				"applied_model": "gemini-4-neon-xhigh",
				"desired_model": "gemini-4-neon-xhigh",
				"workspace_mode": "share"
			},
			"beta-work": {
				"conversation_id": "conv-bw",
				"role": "worker",
				"desired_state": "RUNNING",
				"phase": "RUNNING",
				"wake_mode": "working"
			},
			"coordinator": {
				"conversation_id": %q,
				"role": "coordinator",
				"desired_state": "RUNNING",
				"phase": "RUNNING",
				"wake_mode": "mentions",
				"wait_since": 10,
				"last_read_seq": 10
			}
		}
	}`, worker2CID, worker1CID, coordCID)))

	writeSwarmFile(t, swarmDir, "plan.json", []byte(`{
		"goal": { "title": "Ship reader", "line": "Parse swarm state cleanly" },
		"tasks": { "worker-1": "Backend reader", "worker-2": "Frontend pane" },
		"threads": [{ "id": "t-1", "title": "Core", "goal": "Go + TS", "tasks": ["worker-1", "worker-2"] }]
	}`))

	shotLines := []string{
		"Done with UI check. Email me at user@example.com or a.b@worker-2; ping @all and @worker-2 and @worker and café@worker-1 and (@coordinator).",
		"Screenshot: " + validShotPath + " | Main panel",
		"Screenshot: " + outsideShotPath + " | Should reject outside",
	}
	if hasSymlink {
		shotLines = append(shotLines, "Screenshot: "+symlinkShotPath+" | Should reject symlink")
	}
	shotLines = append(shotLines,
		"Screenshot: "+traversalPath+" | Should reject traversal",
		"Screenshot: "+txtPath+" | Should reject txt",
		"Screenshot: "+bigShotPath+" | Oversized valid path",
	)
	boardLines := []string{
		// Deliberately out of seq order and includes a malformed partial line.
		mustJSON(t, map[string]any{
			"seq":   2,
			"agent": "worker-1",
			"time":  "2026-12-17 19:42:00",
			"text":  strings.Join(shotLines, "\n"),
		}),
		`{"seq":999, "agent":"broken`, // malformed line must be skipped
		mustJSON(t, map[string]any{
			"seq":        1,
			"agent":      "coordinator",
			"time":       "2026-12-17 19:41:30",
			"kind":       "brief",
			"channel":    "main",
			"request_id": "req-1",
			"text":       "@worker @all please start on @worker-1 and @worker-1",
		}),
	}
	writeSwarmFile(t, swarmDir, "board.jsonl", []byte(strings.Join(boardLines, "\n")+"\n"))

	em := newAgySwarmTestEmitter()
	m := newTestSwarmManager(em, appData)
	attachTestThread(m, "t1", "agy", sessionID, false)

	snap, err := m.GetAgySwarm("t1")
	if err != nil {
		t.Fatalf("GetAgySwarm: %v", err)
	}
	if !snap.Exists || !snap.Live {
		t.Fatalf("expected Exists=true Live=true, got %+v", snap)
	}
	if snap.SwarmID != "swarm-uuid-1" || snap.Title != "Native Swarm Reader" || snap.Backend != "local" {
		t.Fatalf("unexpected header metadata: %+v", snap)
	}
	if snap.WorkingCount != 2 || snap.WaitingCount != 2 || snap.StoppedCount != 1 || snap.KilledCount != 1 {
		t.Fatalf("unexpected counts: w=%d wait=%d stop=%d kill=%d",
			snap.WorkingCount, snap.WaitingCount, snap.StoppedCount, snap.KilledCount)
	}

	gotNames := make([]string, len(snap.Members))
	for i, mem := range snap.Members {
		gotNames[i] = mem.Name + ":" + mem.State
	}
	wantNames := []string{
		"coordinator:waiting",
		"beta-work:working",
		"worker-1:working",
		"worker-2:waiting",
		"alpha-stopped:stopped",
		"z-killed:killed",
	}
	if !reflect.DeepEqual(gotNames, wantNames) {
		t.Fatalf("member sort/state mismatch:\ngot:  %v\nwant: %v", gotNames, wantNames)
	}

	// Verify plan and member task/post stats.
	if snap.Plan == nil || snap.Plan.Goal == nil || snap.Plan.Goal.Title != "Ship reader" {
		t.Fatalf("unexpected plan: %+v", snap.Plan)
	}
	w1 := snap.Members[2]
	if w1.Task != "Backend reader" || w1.LastPostSeq != 2 || w1.LastPostTime != "2026-12-17 19:42:00" {
		t.Fatalf("unexpected worker-1 metadata: %+v", w1)
	}
	if !strings.HasPrefix(w1.LastPostSnippet, "Done with UI check.") {
		t.Fatalf("unexpected worker-1 snippet: %q", w1.LastPostSnippet)
	}

	// Verify post sorting and mentions.
	if snap.PostCount != 2 || len(snap.Posts) != 2 {
		t.Fatalf("expected 2 posts, got count=%d len=%d", snap.PostCount, len(snap.Posts))
	}
	if snap.Posts[0].Seq != 1 || snap.Posts[1].Seq != 2 {
		t.Fatalf("posts not sorted ascending by seq: %+v", snap.Posts)
	}
	wantM0 := []string{"worker", "all", "worker-1"}
	if !reflect.DeepEqual(snap.Posts[0].Mentions, wantM0) {
		t.Fatalf("post 0 mentions mismatch: got %v want %v", snap.Posts[0].Mentions, wantM0)
	}
	wantM1 := []string{"all", "worker-2", "worker", "coordinator"}
	if !reflect.DeepEqual(snap.Posts[1].Mentions, wantM1) {
		t.Fatalf("post 1 mentions mismatch: got %v want %v", snap.Posts[1].Mentions, wantM1)
	}

	// Verify screenshot validation.
	if len(snap.Screenshots) != 2 {
		t.Fatalf("expected 2 valid screenshots (1 embedded, 1 oversized empty dataUrl), got %d: %+v", len(snap.Screenshots), snap.Screenshots)
	}
	if snap.Screenshots[0].Caption != "Main panel" || !strings.HasPrefix(snap.Screenshots[0].DataURL, "data:image/png;base64,") {
		t.Fatalf("unexpected first screenshot: %+v", snap.Screenshots[0])
	}
	if snap.Screenshots[1].Caption != "Oversized valid path" || snap.Screenshots[1].DataURL != "" {
		t.Fatalf("expected oversized screenshot with empty DataURL, got %+v", snap.Screenshots[1])
	}
	if !hasSymlink {
		t.Run("symlink_screenshot_rejected", func(t *testing.T) {
			t.Skipf("skipping symlink escape assertion on Windows without symlink privilege: %v", symlinkErr)
		})
	}
}

func TestGetAgySwarmNonAgyAndPostCap(t *testing.T) {
	appData := t.TempDir()
	em := newAgySwarmTestEmitter()
	m := newTestSwarmManager(em, appData)
	attachTestThread(m, "claude-1", "claude", "sess-c", false)

	snap, err := m.GetAgySwarm("claude-1")
	if err != nil {
		t.Fatalf("unexpected error for non-agy thread: %v", err)
	}
	if snap.Exists {
		t.Fatalf("expected Exists=false for non-agy thread, got %+v", snap)
	}

	// Verify >500 posts caps snapshot.Posts to last 500 while preserving PostCount and LastPostSeq.
	sessionID := "sess-big"
	swarmDir := filepath.Join(appData, "brain", sessionID, ".system_generated", "swarm")
	writeSwarmFile(t, swarmDir, "members.json", []byte(`{
		"title": "Big Board",
		"members": {
			"coordinator": { "conversation_id": "c1", "role": "coordinator", "phase": "RUNNING", "wake_mode": "mentions" }
		}
	}`))
	var buf bytes.Buffer
	for i := 1; i <= 525; i++ {
		fmt.Fprintf(&buf, `{"seq":%d,"agent":"coordinator","text":"msg %d","time":"t%d"}`+"\n", i, i, i)
	}
	writeSwarmFile(t, swarmDir, "board.jsonl", buf.Bytes())
	attachTestThread(m, "agy-big", "agy", sessionID, false)

	bigSnap, err := m.GetAgySwarm("agy-big")
	if err != nil {
		t.Fatalf("GetAgySwarm(agy-big): %v", err)
	}
	if bigSnap.PostCount != 525 || len(bigSnap.Posts) != 500 {
		t.Fatalf("expected PostCount=525 len(Posts)=500, got %d / %d", bigSnap.PostCount, len(bigSnap.Posts))
	}
	if bigSnap.Posts[0].Seq != 26 || bigSnap.Posts[499].Seq != 525 {
		t.Fatalf("unexpected post window: first=%d last=%d", bigSnap.Posts[0].Seq, bigSnap.Posts[499].Seq)
	}
	if bigSnap.Members[0].LastPostSeq != 525 {
		t.Fatalf("expected LastPostSeq=525, got %d", bigSnap.Members[0].LastPostSeq)
	}
	if bigSnap.Live {
		t.Fatalf("expected Live=false when only coordinator is waiting")
	}
}

func TestListAgySwarmsOrderAndArchiveFilter(t *testing.T) {
	appData := t.TempDir()
	em := newAgySwarmTestEmitter()
	m := newTestSwarmManager(em, appData)

	mk := func(tid, sid, createdAt string, live, archived bool) {
		swarmDir := filepath.Join(appData, "brain", sid, ".system_generated", "swarm")
		writeSwarmFile(t, swarmDir, "swarm.json", []byte(fmt.Sprintf(`{"swarm_id":%q,"created_at":%q}`, sid, createdAt)))
		wake := "mentions"
		if live {
			wake = "working"
		}
		writeSwarmFile(t, swarmDir, "members.json", []byte(fmt.Sprintf(`{"title":%q,"members":{"coordinator":{"conversation_id":"c","role":"coordinator","phase":"RUNNING","wake_mode":%q}}}`, sid, wake)))
		attachTestThread(m, tid, "agy", sid, archived)
	}
	mk("t-old-done", "s-old", "2026-12-10T00:00:00Z", false, false)
	mk("t-new-done", "s-new", "2026-12-15T00:00:00Z", false, false)
	mk("t-live", "s-live", "2026-12-01T00:00:00Z", true, false)
	mk("t-arch", "s-arch", "2026-12-18T00:00:00Z", true, true)
	attachTestThread(m, "t-claude", "claude", "s-claude", false)

	list := m.ListAgySwarms()
	got := make([]string, len(list))
	for i, s := range list {
		got[i] = s.ThreadID
	}
	want := []string{"t-live", "t-new-done", "t-old-done"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListAgySwarms mismatch: got %v want %v", got, want)
	}
}

func TestGetAgySwarmMemberLogLargeLinesAndValidation(t *testing.T) {
	appData := t.TempDir()
	sessionID := "sess-log"
	swarmDir := filepath.Join(appData, "brain", sessionID, ".system_generated", "swarm")
	writeSwarmFile(t, swarmDir, "members.json", []byte(`{
		"title": "Logs",
		"members": {
			"worker-1": { "conversation_id": "conv-log-1", "role": "worker", "phase": "RUNNING", "wake_mode": "working" },
			"evil": { "conversation_id": "../escape", "role": "worker", "phase": "RUNNING", "wake_mode": "working" }
		}
	}`))

	longText := strings.Repeat("x", 200_000)
	var buf bytes.Buffer
	for i := 1; i <= 75; i++ {
		content := fmt.Sprintf("step %d", i)
		if i == 75 {
			content = longText
		}
		fmt.Fprintln(&buf, mustJSON(t, map[string]any{
			"step_index": i,
			"type":       "PLANNER_RESPONSE",
			"status":     "DONE",
			"created_at": "2026-12-17T20:00:00Z",
			"model":      "gemini-4-helium",
			"content":    content,
			"tool_calls": []map[string]string{{"name": "read_file"}, {"name": "edit_file"}},
		}))
	}
	logDir := filepath.Join(appData, "brain", "conv-log-1", ".system_generated", "logs")
	writeSwarmFile(t, logDir, "transcript.jsonl", buf.Bytes())

	em := newAgySwarmTestEmitter()
	m := newTestSwarmManager(em, appData)
	attachTestThread(m, "t1", "agy", sessionID, false)

	entries, err := m.GetAgySwarmMemberLog("t1", "worker-1")
	if err != nil {
		t.Fatalf("GetAgySwarmMemberLog: %v", err)
	}
	if len(entries) != 60 {
		t.Fatalf("expected 60 entries, got %d", len(entries))
	}
	if entries[0].StepIndex != 16 || entries[59].StepIndex != 75 {
		t.Fatalf("unexpected step range: first=%d last=%d", entries[0].StepIndex, entries[59].StepIndex)
	}
	if utf8.RuneCountInString(entries[59].Content) != 1200 {
		t.Fatalf("expected truncated content of 1200 runes, got %d", utf8.RuneCountInString(entries[59].Content))
	}
	if !reflect.DeepEqual(entries[59].ToolNames, []string{"read_file", "edit_file"}) {
		t.Fatalf("unexpected tool names: %v", entries[59].ToolNames)
	}

	if _, err := m.GetAgySwarmMemberLog("t1", "evil"); err == nil {
		t.Fatalf("expected error for invalid conversation_id with path traversal")
	}

	// Direct native subagent transcript lookup by conversationId (outside /swarm).
	directEntries, err := m.GetAgyConversationLog("t1", "conv-log-1")
	if err != nil {
		t.Fatalf("GetAgyConversationLog: %v", err)
	}
	if len(directEntries) != 75 {
		t.Fatalf("expected 75 direct entries, got %d", len(directEntries))
	}
	if _, err := m.GetAgyConversationLog("t1", "../escape"); err == nil {
		t.Fatalf("expected error for path-traversal conversationId")
	}
}

func TestSwarmWatcherEmitsOnChangeAndStopsOnShutdown(t *testing.T) {
	appData := t.TempDir()
	sessionID := "sess-watch"
	swarmDir := filepath.Join(appData, "brain", sessionID, ".system_generated", "swarm")
	em := newAgySwarmTestEmitter()
	m := newTestSwarmManager(em, appData)
	attachTestThread(m, "t-watch", "agy", sessionID, false)

	m.StartSwarmWatcher(20 * time.Millisecond)

	// No swarm exists yet -> should not emit.
	select {
	case snap := <-em.ch:
		t.Fatalf("unexpected initial emit without swarm: %+v", snap)
	case <-time.After(70 * time.Millisecond):
	}

	// Create swarm files -> should emit Exists=true.
	writeSwarmFile(t, swarmDir, "members.json", []byte(`{
		"title": "Watch Test",
		"members": {
			"coordinator": { "conversation_id": "c1", "role": "coordinator", "phase": "RUNNING", "wake_mode": "mentions" }
		}
	}`))
	writeSwarmFile(t, swarmDir, "board.jsonl", []byte(`{"seq":1,"agent":"coordinator","text":"hello"}`+"\n"))

	first := waitSwarmEvent(t, em.ch, 2*time.Second)
	if !first.Exists || first.PostCount != 1 {
		t.Fatalf("unexpected first watcher snapshot: %+v", first)
	}

	// Wait briefly without changes -> should not spam duplicates.
	time.Sleep(80 * time.Millisecond)
	if c := em.count(); c != 1 {
		t.Fatalf("expected exactly 1 emit before update, got %d", c)
	}

	// Append to board.jsonl -> should emit again with PostCount=2.
	boardPath := filepath.Join(swarmDir, "board.jsonl")
	f, err := os.OpenFile(boardPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open board.jsonl: %v", err)
	}
	if _, err := f.WriteString(`{"seq":2,"agent":"coordinator","text":"world"}` + "\n"); err != nil {
		_ = f.Close()
		t.Fatalf("append board.jsonl: %v", err)
	}
	_ = f.Close()

	second := waitSwarmEvent(t, em.ch, 2*time.Second)
	if second.PostCount != 2 {
		t.Fatalf("expected PostCount=2 on second emit, got %d", second.PostCount)
	}

	// Shutdown must stop the watcher goroutine cleanly.
	done := make(chan struct{})
	go func() {
		m.Shutdown()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Shutdown hung waiting for swarm watcher")
	}
}

func TestSwarmWatcherNotifyHintTriggersImmediateEmit(t *testing.T) {
	appData := t.TempDir()
	sessionID := "sess-hint"
	swarmDir := filepath.Join(appData, "brain", sessionID, ".system_generated", "swarm")
	em := newAgySwarmTestEmitter()
	m := newTestSwarmManager(em, appData)
	th := attachTestThread(m, "t-hint", "agy", sessionID, false)
	defer m.Shutdown()

	m.StartSwarmWatcher(10 * time.Second)

	writeSwarmFile(t, swarmDir, "swarm.json", []byte(`{
		"version": 1,
		"backend": "local",
		"swarm_id": "swarm-hint-1",
		"created_at": "2026-12-18T15:00:00Z"
	}`))

	start := time.Now()
	m.NotifySwarmHint()
	snap := waitSwarmEvent(t, em.ch, 500*time.Millisecond)
	elapsed := time.Since(start)
	if elapsed >= 500*time.Millisecond {
		t.Fatalf("expected immediate emit (<500ms), got %v", elapsed)
	}
	if !snap.Exists || snap.SwarmID != "swarm-hint-1" || snap.ThreadID != "t-hint" {
		t.Fatalf("unexpected hinted swarm snapshot: %+v", snap)
	}

	// Verify thread.onUpdate triggers the wake callback for matching agy tool calls and ignores non-matching ones.
	titleRead := "read_file"
	th.onUpdate(th.gen, acp.SessionNotification{
		SessionID: sessionID,
		Update: acp.SessionUpdate{
			Kind: acp.UpdateToolCall,
			ToolCall: &acp.ToolCallUpdate{
				ToolCallID: "tc-read",
				Title:      &titleRead,
			},
		},
	})
	select {
	case <-m.swarmWake:
		t.Fatal("unexpected swarmWake for non-swarm tool call")
	default:
	}

	writeSwarmFile(t, swarmDir, "board.jsonl", []byte(`{"seq":1,"agent":"coordinator","text":"instant"}`+"\n"))
	titlePost := "post_message"
	start = time.Now()
	th.onUpdate(th.gen, acp.SessionNotification{
		SessionID: sessionID,
		Update: acp.SessionUpdate{
			Kind: acp.UpdateToolCallUpdate,
			ToolCall: &acp.ToolCallUpdate{
				ToolCallID: "tc-1",
				Title:      &titlePost,
			},
		},
	})
	updated := waitSwarmEvent(t, em.ch, 500*time.Millisecond)
	if time.Since(start) >= 500*time.Millisecond {
		t.Fatalf("expected tool_call_update wake (<500ms), got %v", time.Since(start))
	}
	if updated.PostCount != 1 {
		t.Fatalf("expected PostCount=1 after tool hint wake, got %d", updated.PostCount)
	}
}

func TestAgyAppDataDirsUsesHarnessManagerAccount(t *testing.T) {
	root := t.TempDir()
	em := newAgySwarmTestEmitter()
	hm := NewHarnessManager(root, em)
	accDir := filepath.Join(root, "harnesses", "accounts", "agy", "acc-1")
	hm.mu.Lock()
	hm.accounts = []persistedAccount{{ID: "acc-1", Harness: "agy", Label: "Work"}}
	hm.activeAccounts["agy"] = "acc-1"
	hm.mu.Unlock()

	m := NewSessionManager(em, NewWorkspaceRegistry(em))
	m.SetHarnessManager(hm)

	dirs := m.agyAppDataDirs("")
	wantFirst := filepath.Join(accDir, "antigravity-cli")
	if len(dirs) == 0 || dirs[0] != wantFirst {
		t.Fatalf("expected first dir %q, got %v", wantFirst, dirs)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return string(b)
}
