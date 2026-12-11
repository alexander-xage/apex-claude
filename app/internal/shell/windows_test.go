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
	events   [][]WindowInfo
	redocks  []RedockEvent
	openErr  error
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
