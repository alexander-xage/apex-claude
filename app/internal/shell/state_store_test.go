package shell

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStateStoreUIValidationPermsAndRoundTrip(t *testing.T) {
	base := filepath.Join(t.TempDir(), "ApexCode")
	s := newStateStore(base, t.Logf)
	t.Cleanup(s.Close)

	// Default state before any writes.
	ui := s.UIState("w1")
	if ui.ActiveWorkspaceID != "w1" || ui.LayoutJSON != "" || ui.Prefs.Theme != ThemeDarkTUI || ui.Prefs.FontSize != DefaultFontSize {
		t.Fatalf("default UIState = %+v", ui)
	}

	// Reject invalid themes, font sizes, and layout blobs.
	if err := s.SaveUIPrefs(UIPrefs{Theme: "neon-pink", FontSize: 13}); !errors.Is(err, ErrInvalidTheme) {
		t.Fatalf("expected ErrInvalidTheme, got %v", err)
	}
	for _, badSize := range []int{0, 10, 19, 99} {
		if err := s.SaveUIPrefs(UIPrefs{Theme: ThemeDarkTUI, FontSize: badSize}); !errors.Is(err, ErrInvalidFontSize) {
			t.Fatalf("size %d: expected ErrInvalidFontSize, got %v", badSize, err)
		}
	}
	for _, badLayout := range []string{"not-json", "[]", "123", `"str"`, "{" + strings.Repeat(`"a":1,`, 60_000) + `"z":2}`} {
		if err := s.SaveLayout(badLayout); err == nil {
			t.Fatalf("accepted invalid layout of len %d", len(badLayout))
		}
	}

	// Accept all supported themes including midnight-black and curated palettes.
	for _, theme := range ValidThemes() {
		if err := s.SaveUIPrefs(UIPrefs{Theme: theme, FontSize: 13}); err != nil {
			t.Fatalf("theme %q rejected: %v", theme, err)
		}
	}

	// Valid UI layout & prefs + workspaces + threads + transcripts.
	layoutJSON := `{"root":{"kind":"leaf","id":"p1","tabs":["t1"],"activeTabId":"t1"},"activePaneId":"p1","zoomedPaneId":null,"nextId":2}`
	if err := s.SaveLayout(layoutJSON); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveUIPrefs(UIPrefs{Theme: ThemeHighContrast, FontSize: 16}); err != nil {
		t.Fatal(err)
	}

	s.SetWorkspacesProvider(func() workspacesFile {
		return workspacesFile{
			NextID:            2,
			ActiveWorkspaceID: "w2",
			Workspaces: []persistedWorkspace{
				{ID: "w1", Name: "alpha", Roots: []string{"/tmp/alpha"}, Pinned: true},
				{ID: "w2", Name: "beta", Roots: []string{"/tmp/beta"}, Pinned: false},
			},
		}
	})
	s.SetSessionProviders(
		func() threadsFile {
			return threadsFile{
				NextID: 3,
				Threads: []persistedThread{
					{ThreadID: "t1", Title: "Orch", WorkspaceID: "w1", Harness: "agy", Cwd: "/tmp/alpha", SessionID: "s-1", CreatedAt: "2026-01-01T00:00:00Z", LastSeq: 2},
				},
			}
		},
		func(id string) (transcriptFile, bool) {
			if id != "t1" {
				return transcriptFile{}, false
			}
			return transcriptFile{
				ThreadID: "t1",
				LastSeq:  2,
				Events: []SessionEvent{
					{ThreadID: "t1", Seq: 1, Kind: EvUserMessage, Text: "hello"},
					{ThreadID: "t1", Seq: 2, Kind: EvAgentChunk, Text: "world"},
				},
			}, true
		},
	)

	s.MarkWorkspacesDirty()
	s.MarkThreadTranscriptDirty("t1")
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	// Check permissions (0700 dirs, 0600 files) and zero leftover temp files on unix.
	if runtime.GOOS != "windows" {
		for _, dir := range []string{base, filepath.Join(base, "transcripts")} {
			fi, err := os.Stat(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got := fi.Mode().Perm(); got != 0o700 {
				t.Fatalf("dir %s perm = %04o, want 0700", dir, got)
			}
		}
		for _, file := range []string{
			filepath.Join(base, "ui_state.json"),
			filepath.Join(base, "workspaces.json"),
			filepath.Join(base, "threads.json"),
			filepath.Join(base, "transcripts", "t1.json"),
		} {
			fi, err := os.Stat(file)
			if err != nil {
				t.Fatal(err)
			}
			if got := fi.Mode().Perm(); got != 0o600 {
				t.Fatalf("file %s perm = %04o, want 0600", file, got)
			}
		}
	}
	entries, _ := os.ReadDir(base)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".state-") {
			t.Fatalf("leftover temp file in %s: %s", base, e.Name())
		}
	}

	// Reopen on same directory and verify round-trip.
	s2 := newStateStore(base, t.Logf)
	t.Cleanup(s2.Close)

	wf, ok := s2.LoadWorkspaces()
	if !ok || wf.NextID != 2 || wf.ActiveWorkspaceID != "w2" || len(wf.Workspaces) != 2 || !wf.Workspaces[0].Pinned {
		t.Fatalf("reloaded workspaces = %+v, ok=%v", wf, ok)
	}
	ui2 := s2.UIState(wf.ActiveWorkspaceID)
	if ui2.ActiveWorkspaceID != "w2" || ui2.Prefs.Theme != ThemeHighContrast || ui2.Prefs.FontSize != 16 || !strings.Contains(ui2.LayoutJSON, `"activeTabId":"t1"`) {
		t.Fatalf("reloaded UIState = %+v", ui2)
	}
	nextID, loadedThreads, ok := s2.LoadThreads()
	if !ok || nextID != 3 || len(loadedThreads) != 1 || loadedThreads[0].Meta.SessionID != "s-1" || len(loadedThreads[0].Events) != 2 {
		t.Fatalf("reloaded threads: nextID=%d ok=%v threads=%+v", nextID, ok, loadedThreads)
	}

	// Clearing layout with "" persists empty layoutJson cleanly.
	if err := s2.SaveLayout("   "); err != nil {
		t.Fatal(err)
	}
	if err := s2.Flush(); err != nil {
		t.Fatal(err)
	}
	s3 := newStateStore(base, t.Logf)
	t.Cleanup(s3.Close)
	if got := s3.UIState("w2").LayoutJSON; got != "" {
		t.Fatalf("expected cleared layoutJson, got %q", got)
	}
}

func TestStateStoreTranscriptScanAdvancesNextIDAndCapsLargeTranscripts(t *testing.T) {
	base := t.TempDir()
	trDir := filepath.Join(base, "transcripts")
	if err := os.MkdirAll(trDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Simulate crash inside debounce window: transcripts/t9.json exists on disk while threads.json only recorded nextId=2.
	if err := os.WriteFile(filepath.Join(trDir, "t9.json"), []byte(`{"version":1,"threadId":"t9","events":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "threads.json"), []byte(`{"version":1,"nextId":2,"threads":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	s := newStateStore(base, t.Logf)
	t.Cleanup(s.Close)
	nextID, threads, ok := s.LoadThreads()
	if !ok || nextID != 9 || len(threads) != 0 {
		t.Fatalf("LoadThreads = nextID:%d len:%d ok:%v, want nextID=9", nextID, len(threads), ok)
	}

	// Write six 1-MiB chunks (6 MiB > 4 MiB write cap): oldest events trim cleanly with truncated=true and reload under 8 MiB read cap.
	bigChunk := strings.Repeat("x", 1<<20)
	events := make([]SessionEvent, 6)
	for i := range events {
		events[i] = SessionEvent{ThreadID: "t10", Seq: int64(i + 1), Kind: EvAgentChunk, Text: bigChunk}
	}
	s.SetSessionProviders(
		func() threadsFile {
			return threadsFile{
				NextID:  10,
				Threads: []persistedThread{{ThreadID: "t10", Title: "Big", WorkspaceID: "w1", Harness: "agy", Cwd: base, LastSeq: 6}},
			}
		},
		func(id string) (transcriptFile, bool) {
			return transcriptFile{ThreadID: id, LastSeq: 6, Events: events}, id == "t10"
		},
	)
	s.MarkThreadTranscriptDirty("t10")
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	s2 := newStateStore(base, t.Logf)
	t.Cleanup(s2.Close)
	next2, loaded, ok := s2.LoadThreads()
	if !ok || next2 != 10 || len(loaded) != 1 {
		t.Fatalf("reloaded big transcript: next=%d len=%d ok=%v", next2, len(loaded), ok)
	}
	if !loaded[0].Truncated || len(loaded[0].Events) == 0 || len(loaded[0].Events) >= 6 {
		t.Fatalf("expected byte-capped truncated events (1..5), got truncated=%v len=%d", loaded[0].Truncated, len(loaded[0].Events))
	}
	// Newest event (Seq 6) must be kept.
	if last := loaded[0].Events[len(loaded[0].Events)-1]; last.Seq != 6 {
		t.Fatalf("newest seq = %d, want 6", last.Seq)
	}
}

func TestStateStoreCorruptOversizedAndUnwritableFallbacks(t *testing.T) {
	base := t.TempDir()
	// Write corrupt ui_state.json, oversized workspaces.json, valid threads.json with one corrupt transcript and one valid transcript.
	if err := os.WriteFile(filepath.Join(base, "ui_state.json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	oversized := bytes.Repeat([]byte(" "), maxWorkspacesFileBytes+16)
	if err := os.WriteFile(filepath.Join(base, "workspaces.json"), oversized, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "transcripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "threads.json"), []byte(`{
		"version": 1,
		"nextId": 2,
		"threads": [
			{"threadId":"t1","title":"Good","workspaceId":"w1","harness":"agy","cwd":"/tmp","lastSeq":1},
			{"threadId":"t2","title":"CorruptTr","workspaceId":"w1","harness":"agy","cwd":"/tmp","lastSeq":3}
		]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "transcripts", "t1.json"), []byte(`{
		"version": 1,
		"threadId": "t1",
		"lastSeq": 1,
		"events": [{"threadId":"t1","seq":1,"kind":"user_message","text":"intact"}]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "transcripts", "t2.json"), []byte(`{"version":999}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var logs []string
	logf := func(format string, args ...any) {
		mu.Lock()
		logs = append(logs, format)
		mu.Unlock()
	}

	s := newStateStore(base, logf)
	t.Cleanup(s.Close)

	if _, ok := s.LoadWorkspaces(); ok {
		t.Fatal("expected oversized workspaces.json to be rejected")
	}
	if ui := s.UIState(""); !reflect.DeepEqual(ui.Prefs, DefaultUIPrefs()) || ui.LayoutJSON != "" {
		t.Fatalf("corrupt ui_state did not fall back to defaults: %+v", ui)
	}
	nextID, threads, ok := s.LoadThreads()
	if !ok || nextID != 2 || len(threads) != 2 {
		t.Fatalf("LoadThreads = %d, %+v, %v", nextID, threads, ok)
	}
	if len(threads[0].Events) != 1 || threads[0].Events[0].Text != "intact" {
		t.Fatalf("t1 transcript lost: %+v", threads[0])
	}
	if len(threads[1].Events) != 0 || !threads[1].Truncated || threads[1].Meta.LastSeq != 3 {
		t.Fatalf("t2 corrupt transcript should degrade cleanly to empty+truncated: %+v", threads[1])
	}

	// Unwritable path fallback: place a regular file where the state directory wants to be so MkdirAll fails.
	blockerFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockerFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	var writeLogs int
	unwritable := newStateStore(filepath.Join(blockerFile, "sub"), func(format string, _ ...any) {
		if strings.Contains(format, "saving UI state") {
			mu.Lock()
			writeLogs++
			mu.Unlock()
		}
	})
	unwritable.delay = 10 * time.Millisecond
	t.Cleanup(unwritable.Close)

	if err := unwritable.SaveUIPrefs(UIPrefs{Theme: ThemeLightTUI, FontSize: 15}); err != nil {
		t.Fatalf("in-memory SaveUIPrefs should succeed on unwritable disk: %v", err)
	}
	_ = unwritable.Flush()
	_ = unwritable.Flush()
	if got := unwritable.UIState("w1"); got.Prefs.Theme != ThemeLightTUI || got.Prefs.FontSize != 15 {
		t.Fatalf("in-memory UIState lost after failed disk flush: %+v", got)
	}
	mu.Lock()
	count := writeLogs
	mu.Unlock()
	if count != 1 {
		t.Fatalf("write failure logged %d times, want logOnce (1)", count)
	}
}

func TestStateStoreWindowLayoutsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s := NewStateStore(dir)
	if err := s.SaveLayout(`{"version":2,"tabs":[{"id":"tab-1"}]}`); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveWindowLayout("w1", `{"version":2,"tabs":[{"id":"tab-9"}]}`); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveWindowLayout("w2", `{"version":2,"tabs":[{"id":"tab-10"}]}`); err != nil {
		t.Fatal(err)
	}
	s.DeleteWindowLayout("w2")
	s.Close()

	reloaded := NewStateStore(dir)
	t.Cleanup(reloaded.Close)
	ui := reloaded.UIState("")
	if ui.LayoutJSON != `{"version":2,"tabs":[{"id":"tab-1"}]}` {
		t.Fatalf("main LayoutJSON = %q", ui.LayoutJSON)
	}
	if len(ui.WindowLayouts) != 1 || ui.WindowLayouts["w1"] != `{"version":2,"tabs":[{"id":"tab-9"}]}` {
		t.Fatalf("WindowLayouts = %+v", ui.WindowLayouts)
	}
}

func TestStateStoreDirectoryPrefsValidationAndNormalization(t *testing.T) {
	base := t.TempDir()
	s := newStateStore(base, t.Logf)
	t.Cleanup(s.Close)

	validProjects := filepath.Join(base, "projects")
	validOffload := filepath.Join(base, "offload")

	// Reject invalid directory preferences.
	for _, bad := range []string{"relative/dir", "projects", "/", string(filepath.Separator), "/tmp/bad\x00dir", "/tmp/bad\nline"} {
		if err := s.SaveUIPrefs(UIPrefs{Theme: ThemeDarkTUI, FontSize: 13, DefaultProjectsDir: bad}); !errors.Is(err, ErrInvalidDefaultProjectsDir) {
			t.Fatalf("DefaultProjectsDir=%q: expected ErrInvalidDefaultProjectsDir, got %v", bad, err)
		}
		if err := s.SaveUIPrefs(UIPrefs{Theme: ThemeDarkTUI, FontSize: 13, DefaultOffloadRoot: bad}); !errors.Is(err, ErrInvalidDefaultOffloadRoot) {
			t.Fatalf("DefaultOffloadRoot=%q: expected ErrInvalidDefaultOffloadRoot, got %v", bad, err)
		}
	}

	// Accept valid paths with whitespace / redundant slashes and round-trip cleaned values.
	if err := s.SaveUIPrefs(UIPrefs{
		Theme:              ThemeDarkTUI,
		FontSize:           13,
		DefaultProjectsDir: "  " + validProjects + string(filepath.Separator) + "sub" + string(filepath.Separator) + ".." + "  ",
		DefaultOffloadRoot: "  " + validOffload + string(filepath.Separator) + "  ",
	}); err != nil {
		t.Fatalf("SaveUIPrefs valid dirs failed: %v", err)
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	reloaded := newStateStore(base, t.Logf)
	t.Cleanup(reloaded.Close)
	prefs := reloaded.UIState("").Prefs
	if prefs.DefaultProjectsDir != validProjects {
		t.Fatalf("DefaultProjectsDir = %q, want %q", prefs.DefaultProjectsDir, validProjects)
	}
	if prefs.DefaultOffloadRoot != validOffload {
		t.Fatalf("DefaultOffloadRoot = %q, want %q", prefs.DefaultOffloadRoot, validOffload)
	}

	// Corrupt persisted directory prefs normalize to empty on load instead of failing.
	corruptDir := t.TempDir()
	raw := `{"version":1,"prefs":{"theme":"dark-tui","fontSize":13,"defaultProjectsDir":"relative","defaultOffloadRoot":"/"}}`
	if err := os.WriteFile(filepath.Join(corruptDir, "ui_state.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	sCorrupt := newStateStore(corruptDir, t.Logf)
	t.Cleanup(sCorrupt.Close)
	cp := sCorrupt.UIState("").Prefs
	if cp.DefaultProjectsDir != "" || cp.DefaultOffloadRoot != "" {
		t.Fatalf("expected invalid persisted dir prefs cleared, got %+v", cp)
	}
}
