package shell

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

// fakeHost records native calls. With reenter set, CloseWindow fires Closed synchronously, the way a native close
// event could arrive while WindowManager.Close is still running. openHook, when set, runs inside OpenWindow with no
// lock held (to block an open while something races it).
type fakeHost struct {
	mu       sync.Mutex
	opened   []WindowSpec
	closed   []string
	focused  []string
	titles   []string // "id=title" per SetWindowTitle
	events    [][]WindowInfo
	redocks   []RedockEvent
	navEvents []map[string]string
	openErr   error
	reenter  *WindowManager
	openHook func(spec WindowSpec)
}

func (h *fakeHost) OpenWindow(spec WindowSpec) error {
	h.mu.Lock()
	hook := h.openHook
	h.mu.Unlock()
	if hook != nil {
		hook(spec)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.openErr != nil {
		return h.openErr
	}
	h.opened = append(h.opened, spec)
	return nil
}

func (h *fakeHost) CloseWindow(id string) error {
	h.mu.Lock()
	h.closed = append(h.closed, id)
	m := h.reenter
	h.mu.Unlock()
	if m != nil {
		m.Closed(id)
	}
	return nil
}

func (h *fakeHost) FocusWindow(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.focused = append(h.focused, id)
	return nil
}

func (h *fakeHost) SetWindowTitle(id, title string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.titles = append(h.titles, id+"="+title)
	return nil
}

func (h *fakeHost) Emit(event string, data any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch event {
	case EventWindowsChanged:
		h.events = append(h.events, data.([]WindowInfo))
	case EventWindowRedocked:
		h.redocks = append(h.redocks, data.(RedockEvent))
	case EventSettingsNavigate:
		h.navEvents = append(h.navEvents, data.(map[string]string))
	default:
		panic("unexpected event " + event)
	}
}

func (h *fakeHost) lastEvent() []WindowInfo {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.events) == 0 {
		return nil
	}
	return h.events[len(h.events)-1]
}

func ids(ws []WindowInfo) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = w.ID
	}
	return out
}

func TestNewManagerListsMainOnly(t *testing.T) {
	m := NewWindowManager(&fakeHost{}, "ApexCode")
	got := m.List()
	want := []WindowInfo{{ID: MainID, Kind: KindMain, Title: "ApexCode"}}
	if !slices.Equal(got, want) {
		t.Fatalf("List() = %v, want %v", got, want)
	}
}

func TestSpawnOpensRoutedWindowAndEmits(t *testing.T) {
	h := &fakeHost{}
	m := NewWindowManager(h, "ApexCode")
	w1, err := m.Spawn("")
	if err != nil {
		t.Fatal(err)
	}
	w2, err := m.Spawn("Logs")
	if err != nil {
		t.Fatal(err)
	}
	if w1 != (WindowInfo{ID: "w1", Kind: KindSecondary, Title: "Window w1"}) {
		t.Errorf("first spawn = %+v", w1)
	}
	if w2 != (WindowInfo{ID: "w2", Kind: KindSecondary, Title: "Logs"}) {
		t.Errorf("second spawn = %+v", w2)
	}
	if len(h.opened) != 2 || h.opened[0].URL != "/?id=w1&window=secondary" || h.opened[1].ID != "w2" {
		t.Errorf("opened = %+v", h.opened)
	}
	if got := ids(h.lastEvent()); !slices.Equal(got, []string{"main", "w1", "w2"}) {
		t.Errorf("last event roster = %v", got)
	}
	if len(h.events) != 2 {
		t.Errorf("events = %d, want 2", len(h.events))
	}
}

func TestSpawnFailureLeavesRosterUnchanged(t *testing.T) {
	h := &fakeHost{openErr: errors.New("no display")}
	m := NewWindowManager(h, "ApexCode")
	if _, err := m.Spawn("x"); err == nil {
		t.Fatal("Spawn succeeded with a failing host")
	}
	if got := ids(m.List()); !slices.Equal(got, []string{"main"}) {
		t.Errorf("roster after failed spawn = %v", got)
	}
	if len(h.events) != 0 {
		t.Errorf("failed spawn emitted %d events", len(h.events))
	}
}

func TestCloseRules(t *testing.T) {
	h := &fakeHost{}
	m := NewWindowManager(h, "ApexCode")
	if err := m.Close(MainID); !errors.Is(err, ErrMainWindow) {
		t.Errorf("Close(main) = %v, want ErrMainWindow", err)
	}
	if err := m.Close("w9"); !errors.Is(err, ErrUnknownWindow) {
		t.Errorf("Close(unknown) = %v, want ErrUnknownWindow", err)
	}
	if err := m.Focus("w9"); !errors.Is(err, ErrUnknownWindow) {
		t.Errorf("Focus(unknown) = %v, want ErrUnknownWindow", err)
	}
	if len(h.closed)+len(h.focused)+len(h.events) != 0 {
		t.Errorf("rejected calls reached the host: %+v", h)
	}
	w, _ := m.Spawn("")
	if err := m.Focus(w.ID); err != nil || !slices.Equal(h.focused, []string{"w1"}) {
		t.Errorf("Focus = %v, focused %v", err, h.focused)
	}
	if err := m.Close(w.ID); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(h.closed, []string{"w1"}) {
		t.Errorf("closed = %v", h.closed)
	}
	if got := ids(h.lastEvent()); !slices.Equal(got, []string{"main"}) {
		t.Errorf("roster after close = %v", got)
	}
	if err := m.Close(w.ID); !errors.Is(err, ErrUnknownWindow) {
		t.Errorf("second Close = %v, want ErrUnknownWindow", err)
	}
}

func TestClosedIsIdempotentAndIgnoresMain(t *testing.T) {
	h := &fakeHost{}
	m := NewWindowManager(h, "ApexCode")
	w, _ := m.Spawn("")
	before := len(h.events)
	m.Closed(w.ID)
	m.Closed(w.ID)
	m.Closed("w42")
	m.Closed(MainID)
	if got := len(h.events) - before; got != 1 {
		t.Errorf("Closed emitted %d events, want 1", got)
	}
	if got := ids(m.List()); !slices.Equal(got, []string{"main"}) {
		t.Errorf("roster = %v", got)
	}
}

// A native close event re-entering Closed during Close must neither deadlock nor emit twice.
func TestCloseReentrantNativeClose(t *testing.T) {
	h := &fakeHost{}
	m := NewWindowManager(h, "ApexCode")
	h.reenter = m
	w, _ := m.Spawn("")
	before := len(h.events)
	if err := m.Close(w.ID); err != nil {
		t.Fatal(err)
	}
	if got := len(h.events) - before; got != 1 {
		t.Errorf("Close with re-entrant Closed emitted %d events, want 1", got)
	}
	if got := ids(m.List()); !slices.Equal(got, []string{"main"}) {
		t.Errorf("roster = %v", got)
	}
}

// Run with -race: concurrent spawns, closes and native closes keep the roster consistent, and the last event
// matches the final roster.
func TestConcurrentLifecycle(t *testing.T) {
	h := &fakeHost{}
	m := NewWindowManager(h, "ApexCode")
	h.reenter = m
	const n = 64
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w, err := m.Spawn(fmt.Sprint("t", i))
			if err != nil {
				t.Error(err)
				return
			}
			_ = m.Focus(w.ID)
			_ = m.List()
			if i%2 == 0 {
				_ = m.Close(w.ID)
			}
			m.Closed(w.ID)
			_ = m.Close(w.ID) // already gone: ErrUnknownWindow, no panic
		}()
	}
	wg.Wait()
	if got := ids(m.List()); !slices.Equal(got, []string{"main"}) {
		t.Errorf("final roster = %v", got)
	}
	if got := ids(h.lastEvent()); !slices.Equal(got, []string{"main"}) {
		t.Errorf("last event roster = %v", got)
	}
	if len(h.opened) != n {
		t.Errorf("opened %d windows, want %d", len(h.opened), n)
	}
}

func TestAppServiceDelegates(t *testing.T) {
	h := &fakeHost{}
	s := NewAppService(NewWindowManager(h, "ApexCode"), t.TempDir())
	w, err := s.SpawnSecondaryWindow("")
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(s.ListWindows()); !slices.Equal(got, []string{"main", w.ID}) {
		t.Errorf("ListWindows = %v", got)
	}
	if err := s.FocusWindow(w.ID); err != nil {
		t.Error(err)
	}
	if err := s.CloseWindow(MainID); !errors.Is(err, ErrMainWindow) {
		t.Errorf("CloseWindow(main) = %v", err)
	}
	if err := s.CloseWindow(w.ID); err != nil {
		t.Error(err)
	}
	if _, err := s.GetWorkspaceInfo(); err != nil {
		t.Error(err)
	}
}

type fakeThreadLookup map[string]string

func (f fakeThreadLookup) ThreadTitle(id string) (string, error) {
	if title, ok := f[id]; ok {
		return title, nil
	}
	return "", ErrUnknownThread
}

func TestWindowManagerRestoreAcrossRestart(t *testing.T) {
	boundsPath := filepath.Join(t.TempDir(), "windows.json")

	// Session 1: resize main, spawn secondary, detach two threads, move them, then shut down.
	h1 := &fakeHost{}
	m1 := NewWindowManager(h1, "ApexCode")
	m1.SetBoundsStore(NewBoundsStore(boundsPath))
	m1.SetThreads(fakeThreadLookup{"t1": "Alpha", "t2": "Beta"})
	var closedCallbacks []string
	m1.SetWindowClosedHandler(func(id string) { closedCallbacks = append(closedCallbacks, id) })

	mainB := Bounds{X: 25, Y: 35, Width: 1500, Height: 920, ScreenID: "P"}
	secB := Bounds{X: 100, Y: 120, Width: 950, Height: 650, ScreenID: "P"}
	detB := Bounds{X: 220, Y: 140, Width: 880, Height: 610, ScreenID: "S"}

	m1.BoundsChanged(MainID, mainB)
	sec, err := m1.Spawn("Extra")
	if err != nil {
		t.Fatal(err)
	}
	m1.BoundsChanged(sec.ID, secB)
	det1, err := m1.DetachThread("t1")
	if err != nil {
		t.Fatal(err)
	}
	m1.BoundsChanged(det1.ID, detB)
	if _, err := m1.DetachThread("t2"); err != nil {
		t.Fatal(err)
	}
	// Shutdown must preserve the open windows list and must not trigger user-close callbacks.
	m1.Shutdown()
	if len(closedCallbacks) != 0 {
		t.Fatalf("Shutdown triggered closed callbacks: %v", closedCallbacks)
	}

	// Session 2: t1 still exists, t2 was archived/deleted; restore main bounds + open windows.
	h2 := &fakeHost{}
	m2 := NewWindowManager(h2, "ApexCode")
	m2.SetBoundsStore(NewBoundsStore(boundsPath))
	m2.SetThreads(fakeThreadLookup{"t1": "Alpha Renamed"})
	t.Cleanup(m2.Shutdown)

	gotMain := m2.MainBounds()
	if gotMain == nil || *gotMain != mainB {
		t.Fatalf("restored MainBounds = %+v, want %+v", gotMain, mainB)
	}
	m2.RestoreOpenWindows()
	if got := ids(m2.List()); !slices.Equal(got, []string{"main", sec.ID, det1.ID}) {
		t.Fatalf("restored roster = %v, want [main %s %s]", got, sec.ID, det1.ID)
	}
	if len(h2.opened) != 2 {
		t.Fatalf("opened %d windows, want 2", len(h2.opened))
	}
	if h2.opened[0].Bounds == nil || *h2.opened[0].Bounds != secB {
		t.Fatalf("restored secondary bounds = %+v, want %+v", h2.opened[0].Bounds, secB)
	}
	if h2.opened[1].Bounds == nil || *h2.opened[1].Bounds != detB || h2.opened[1].Title != DetachedTitle("Alpha Renamed") {
		t.Fatalf("restored detached spec = %+v", h2.opened[1])
	}
	// Next spawned window must not collide with restored IDs.
	wNext, err := m2.Spawn("New")
	if err != nil {
		t.Fatal(err)
	}
	if wNext.ID == sec.ID || wNext.ID == det1.ID {
		t.Fatalf("spawned window collided with restored ID: %s", wNext.ID)
	}
	// User-initiated close fires the closed handler.
	var userClosed []string
	m2.SetWindowClosedHandler(func(id string) { userClosed = append(userClosed, id) })
	if err := m2.Close(sec.ID); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(userClosed, []string{sec.ID}) {
		t.Fatalf("userClosed = %v, want [%s]", userClosed, sec.ID)
	}
}

func TestSettingsURL(t *testing.T) {
	if got := SettingsURL(""); got != "/?window=settings&id=settings" {
		t.Errorf("SettingsURL(\"\") = %q, want %q", got, "/?window=settings&id=settings")
	}
	if got := SettingsURL("vault"); got != "/?window=settings&id=settings&tab=vault" {
		t.Errorf("SettingsURL(\"vault\") = %q, want %q", got, "/?window=settings&id=settings&tab=vault")
	}
	if got := SettingsURL("a b&c"); got != "/?window=settings&id=settings&tab=a+b%26c" {
		t.Errorf("SettingsURL(\"a b&c\") = %q, want %q", got, "/?window=settings&id=settings&tab=a+b%26c")
	}
}

func TestOpenSettingsWindowSingletonAndReopen(t *testing.T) {
	h := &fakeHost{}
	m := NewWindowManager(h, "ApexCode")

	// Open for the first time with a tab.
	info1, err := m.OpenSettingsWindow("vault")
	if err != nil {
		t.Fatal(err)
	}
	wantInfo := WindowInfo{ID: SettingsWindowID, Kind: KindSettings, Title: "Settings — ApexCode"}
	if info1 != wantInfo {
		t.Fatalf("OpenSettingsWindow = %+v, want %+v", info1, wantInfo)
	}
	if len(h.opened) != 1 {
		t.Fatalf("opened count = %d, want 1", len(h.opened))
	}
	wantSpec := WindowSpec{
		ID:        SettingsWindowID,
		Title:     "Settings — ApexCode",
		URL:       "/?window=settings&id=settings&tab=vault",
		Width:     960,
		Height:    680,
		MinWidth:  640,
		MinHeight: 460,
	}
	if h.opened[0] != wantSpec {
		t.Fatalf("opened spec = %+v, want %+v", h.opened[0], wantSpec)
	}
	if got := ids(h.lastEvent()); !slices.Equal(got, []string{MainID, SettingsWindowID}) {
		t.Fatalf("roster event = %v", got)
	}
	if len(h.navEvents) != 0 {
		t.Fatalf("unexpected nav events on initial open: %v", h.navEvents)
	}

	// Second call while open focuses and emits settings:navigate when tab != "".
	info2, err := m.OpenSettingsWindow("mcp")
	if err != nil {
		t.Fatal(err)
	}
	if info2 != wantInfo {
		t.Fatalf("second OpenSettingsWindow = %+v, want %+v", info2, wantInfo)
	}
	if len(h.opened) != 1 {
		t.Fatalf("singleton opened a second window: %+v", h.opened)
	}
	if !slices.Equal(h.focused, []string{SettingsWindowID}) {
		t.Fatalf("focused = %v, want [%s]", h.focused, SettingsWindowID)
	}
	if len(h.navEvents) != 1 || h.navEvents[0]["tab"] != "mcp" {
		t.Fatalf("navEvents = %v, want [{tab:mcp}]", h.navEvents)
	}

	// Call with empty tab focuses without emitting settings:navigate.
	if _, err := m.OpenSettingsWindow(""); err != nil {
		t.Fatal(err)
	}
	if len(h.focused) != 2 || h.focused[1] != SettingsWindowID {
		t.Fatalf("focused = %v, want two focuses on %s", h.focused, SettingsWindowID)
	}
	if len(h.navEvents) != 1 {
		t.Fatalf("empty tab should not emit settings:navigate, got %v", h.navEvents)
	}

	// Close from app side, then reopen without a tab.
	if err := m.Close(SettingsWindowID); err != nil {
		t.Fatal(err)
	}
	if got := ids(m.List()); !slices.Equal(got, []string{MainID}) {
		t.Fatalf("roster after close = %v", got)
	}
	if _, err := m.OpenSettingsWindow(""); err != nil {
		t.Fatal(err)
	}
	if len(h.opened) != 2 || h.opened[1].URL != "/?window=settings&id=settings" {
		t.Fatalf("reopened spec = %+v", h.opened)
	}

	// Native OS close also allows clean reopen.
	m.Closed(SettingsWindowID)
	if got := ids(m.List()); !slices.Equal(got, []string{MainID}) {
		t.Fatalf("roster after native close = %v", got)
	}
	if _, err := m.OpenSettingsWindow("general"); err != nil {
		t.Fatal(err)
	}
	if len(h.opened) != 3 || h.opened[2].URL != "/?window=settings&id=settings&tab=general" {
		t.Fatalf("reopened after native close spec = %+v", h.opened)
	}
}

func TestOpenSettingsWindowNotPersistedAcrossRestart(t *testing.T) {
	boundsPath := filepath.Join(t.TempDir(), "windows.json")

	h1 := &fakeHost{}
	m1 := NewWindowManager(h1, "ApexCode")
	m1.SetBoundsStore(NewBoundsStore(boundsPath))

	sec, err := m1.Spawn("Extra")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m1.OpenSettingsWindow("voice"); err != nil {
		t.Fatal(err)
	}
	m1.BoundsChanged(SettingsWindowID, Bounds{X: 10, Y: 20, Width: 1000, Height: 700, ScreenID: "P"})
	m1.Shutdown()

	h2 := &fakeHost{}
	m2 := NewWindowManager(h2, "ApexCode")
	m2.SetBoundsStore(NewBoundsStore(boundsPath))
	t.Cleanup(m2.Shutdown)

	m2.RestoreOpenWindows()
	if got := ids(m2.List()); !slices.Equal(got, []string{MainID, sec.ID}) {
		t.Fatalf("restored roster = %v, want [%s %s] (settings must not persist)", got, MainID, sec.ID)
	}
	if len(h2.opened) != 1 || h2.opened[0].ID != sec.ID {
		t.Fatalf("restored opened = %+v, want only %s", h2.opened, sec.ID)
	}
}

func TestOpenSettingsWindowFailureAndShutdown(t *testing.T) {
	h := &fakeHost{openErr: errors.New("no display")}
	m := NewWindowManager(h, "ApexCode")
	if _, err := m.OpenSettingsWindow("general"); err == nil {
		t.Fatal("expected error when host.OpenWindow fails")
	}
	if got := ids(m.List()); !slices.Equal(got, []string{MainID}) {
		t.Fatalf("roster after failed settings open = %v", got)
	}
	if len(h.events) != 0 {
		t.Fatalf("failed open emitted %d events", len(h.events))
	}

	m.Shutdown()
	if _, err := m.OpenSettingsWindow("general"); !errors.Is(err, ErrShuttingDown) {
		t.Fatalf("OpenSettingsWindow after Shutdown = %v, want ErrShuttingDown", err)
	}
}

func TestOpenSettingsWindowConcurrentWhileOpening(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	h := &fakeHost{
		openHook: func(spec WindowSpec) {
			close(entered)
			<-release
		},
	}
	m := NewWindowManager(h, "ApexCode")

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := m.OpenSettingsWindow("general"); err != nil {
			t.Errorf("first OpenSettingsWindow: %v", err)
		}
	}()

	<-entered
	info, err := m.OpenSettingsWindow("mcp")
	if err != nil {
		t.Fatalf("concurrent OpenSettingsWindow: %v", err)
	}
	if info.ID != SettingsWindowID || info.Kind != KindSettings {
		t.Fatalf("concurrent info = %+v", info)
	}
	close(release)
	wg.Wait()

	if len(h.opened) != 1 {
		t.Fatalf("expected 1 OpenWindow call, got %d", len(h.opened))
	}
}

func TestAppServiceOpenSettingsWindowDelegate(t *testing.T) {
	h := &fakeHost{}
	s := NewAppService(NewWindowManager(h, "ApexCode"), t.TempDir())
	w, err := s.OpenSettingsWindow("appearance")
	if err != nil {
		t.Fatal(err)
	}
	if w.ID != SettingsWindowID || w.Kind != KindSettings {
		t.Fatalf("OpenSettingsWindow delegate = %+v", w)
	}
	if len(h.opened) != 1 || h.opened[0].URL != "/?window=settings&id=settings&tab=appearance" {
		t.Fatalf("opened = %+v", h.opened)
	}
}
