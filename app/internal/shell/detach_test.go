package shell

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"apex/app/internal/acp/acptest"
)

// fakeThreads is a ThreadLookup over a title map. onLookup, when set, runs after each lookup has read its answer.
type fakeThreads struct {
	mu       sync.Mutex
	titles   map[string]string
	calls    int
	onLookup func(id string, call int)
}

func (f *fakeThreads) ThreadTitle(id string) (string, error) {
	f.mu.Lock()
	f.calls++
	call, hook := f.calls, f.onLookup
	title, ok := f.titles[id]
	f.mu.Unlock()
	if hook != nil {
		hook(id, call)
	}
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownThread, id)
	}
	return title, nil
}

func (f *fakeThreads) set(id, title string) {
	f.mu.Lock()
	f.titles[id] = title
	f.mu.Unlock()
}

func newDetachFixture(t *testing.T) (*WindowManager, *fakeHost, *fakeThreads) {
	t.Helper()
	h := &fakeHost{}
	m := NewWindowManager(h, "ApexCode")
	threads := &fakeThreads{titles: map[string]string{"t1": "Alpha", "t2": "Beta"}}
	m.SetThreads(threads)
	return m, h, threads
}

// hostCalls is a copy of what a fakeHost recorded.
type hostCalls struct {
	opened  []WindowSpec
	closed  []string
	focused []string
	titles  []string
	events  [][]WindowInfo
	redocks []RedockEvent
}

func (h *fakeHost) snapshot() hostCalls {
	h.mu.Lock()
	defer h.mu.Unlock()
	return hostCalls{
		opened: slices.Clone(h.opened), closed: slices.Clone(h.closed), focused: slices.Clone(h.focused),
		titles: slices.Clone(h.titles), events: slices.Clone(h.events), redocks: slices.Clone(h.redocks),
	}
}

func detachedThreads(ws []WindowInfo) []string {
	var out []string
	for _, w := range ws {
		if w.Kind == KindDetached {
			out = append(out, w.ThreadID)
		}
	}
	return out
}

func TestDetachOpensRoutedWindowAndIsIdempotent(t *testing.T) {
	m, h, _ := newDetachFixture(t)
	w, err := m.DetachThread("t1")
	if err != nil {
		t.Fatal(err)
	}
	if w != (WindowInfo{ID: "w1", Kind: KindDetached, Title: "Alpha", ThreadID: "t1"}) {
		t.Fatalf("detach = %+v", w)
	}
	s := h.snapshot()
	if len(s.opened) != 1 {
		t.Fatalf("opened = %+v", s.opened)
	}
	spec := s.opened[0]
	if spec.URL != "/?id=w1&threadId=t1&window=detached" || spec.Title != "Alpha — ApexCode" || spec.ID != "w1" ||
		spec.Width != detachedWidth || spec.Height != detachedHeight || spec.MinWidth != detachedMinWidth ||
		spec.MinHeight != detachedMinHeight || spec.Bounds != nil {
		t.Fatalf("spec = %+v", spec)
	}
	if got := detachedThreads(h.lastEvent()); !slices.Equal(got, []string{"t1"}) {
		t.Fatalf("windows:changed detached = %v", got)
	}

	// Detaching again focuses the same window and opens nothing.
	again, err := m.DetachThread("t1")
	if err != nil || again != w {
		t.Fatalf("second detach = %+v, %v", again, err)
	}
	s = h.snapshot()
	if len(s.opened) != 1 || !slices.Equal(s.focused, []string{"w1"}) || len(s.events) != 1 {
		t.Fatalf("second detach reached host: opened %d focused %v events %d", len(s.opened), s.focused, len(s.events))
	}
	if err := m.FocusThreadWindow("t1"); err != nil {
		t.Fatal(err)
	}
	if err := m.FocusThreadWindow("t2"); !errors.Is(err, ErrNotDetached) {
		t.Fatalf("focus undetached = %v", err)
	}
	if _, err := m.DetachThread("t9"); !errors.Is(err, ErrUnknownThread) {
		t.Fatalf("detach unknown = %v", err)
	}
	if got := ids(m.List()); !slices.Equal(got, []string{"main", "w1"}) {
		t.Fatalf("roster = %v", got)
	}
}

func TestConcurrentDetachOpensOneWindow(t *testing.T) {
	m, h, _ := newDetachFixture(t)
	release := make(chan struct{})
	h.openHook = func(WindowSpec) { <-release } // hold the first open so the rest see it opening
	const n = 32
	var wg sync.WaitGroup
	results := make([]WindowInfo, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w, err := m.DetachThread("t1")
			if err != nil {
				t.Error(err)
			}
			results[i] = w
		}()
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	s := h.snapshot()
	if len(s.opened) != 1 {
		t.Fatalf("opened %d windows, want 1", len(s.opened))
	}
	for _, r := range results {
		if r.ID != "w1" || r.ThreadID != "t1" {
			t.Fatalf("result = %+v", r)
		}
	}
	if got := detachedThreads(m.List()); !slices.Equal(got, []string{"t1"}) {
		t.Fatalf("detached = %v", got)
	}
}

func TestRedockClosesWindowAndFocusesMain(t *testing.T) {
	m, h, _ := newDetachFixture(t)
	h.reenter = m // the native close re-enters Closed from inside CloseWindow
	w, _ := m.DetachThread("t1")
	before := len(h.snapshot().events)
	if err := m.RedockThread("t1"); err != nil {
		t.Fatal(err)
	}
	s := h.snapshot()
	if !slices.Equal(s.closed, []string{w.ID}) {
		t.Fatalf("closed = %v", s.closed)
	}
	if got := len(s.events) - before; got != 1 {
		t.Fatalf("redock emitted %d windows:changed, want 1", got)
	}
	if want := []RedockEvent{{ThreadID: "t1", WindowID: w.ID, Reason: RedockExplicit}}; !slices.Equal(s.redocks, want) {
		t.Fatalf("redocks = %+v", s.redocks)
	}
	if !slices.Equal(s.focused, []string{MainID}) {
		t.Fatalf("focused = %v", s.focused)
	}
	if got := detachedThreads(h.lastEvent()); len(got) != 0 {
		t.Fatalf("still detached: %v", got)
	}
	// A second re-dock and a stray native close are no-ops.
	if err := m.RedockThread("t1"); err != nil {
		t.Fatal(err)
	}
	m.Closed(w.ID)
	if s2 := h.snapshot(); len(s2.redocks) != 1 || len(s2.events) != len(s.events) || len(s2.closed) != 1 {
		t.Fatalf("no-op redock reached host: %+v", s2)
	}
	// Detaching again opens a fresh window.
	w2, err := m.DetachThread("t1")
	if err != nil || w2.ID == w.ID {
		t.Fatalf("re-detach = %+v, %v", w2, err)
	}
	// CloseWindow on a detached window is a re-dock.
	if err := m.Close(w2.ID); err != nil {
		t.Fatal(err)
	}
	if s3 := h.snapshot(); len(s3.redocks) != 2 || s3.redocks[1] != (RedockEvent{ThreadID: "t1", WindowID: w2.ID, Reason: RedockExplicit}) {
		t.Fatalf("redocks after CloseWindow = %+v", s3.redocks)
	}
}

func TestOSCloseRedocksSilently(t *testing.T) {
	m, h, _ := newDetachFixture(t)
	w, _ := m.DetachThread("t2")
	m.Closed(w.ID)
	m.Closed(w.ID)
	s := h.snapshot()
	if want := []RedockEvent{{ThreadID: "t2", WindowID: w.ID, Reason: RedockClosed}}; !slices.Equal(s.redocks, want) {
		t.Fatalf("redocks = %+v", s.redocks)
	}
	if len(s.closed) != 0 || len(s.focused) != 0 {
		t.Fatalf("OS close called back into host: closed %v focused %v", s.closed, s.focused)
	}
	if got := detachedThreads(m.List()); len(got) != 0 {
		t.Fatalf("detached after close = %v", got)
	}
}

func TestThreadClosedClosesWindowAndTombstones(t *testing.T) {
	m, h, _ := newDetachFixture(t)
	h.reenter = m
	w, _ := m.DetachThread("t1")
	m.ThreadClosed("t1")
	s := h.snapshot()
	if !slices.Equal(s.closed, []string{w.ID}) {
		t.Fatalf("closed = %v", s.closed)
	}
	if want := []RedockEvent{{ThreadID: "t1", WindowID: w.ID, Reason: RedockTerminated}}; !slices.Equal(s.redocks, want) {
		t.Fatalf("redocks = %+v", s.redocks)
	}
	if len(s.focused) != 0 {
		t.Fatalf("terminate focused %v", s.focused)
	}
	// Even if the lookup still answered, a closed thread never detaches again.
	if _, err := m.DetachThread("t1"); !errors.Is(err, ErrUnknownThread) {
		t.Fatalf("detach closed thread = %v", err)
	}
	m.ThreadClosed("t2") // not detached: nothing native
	if s2 := h.snapshot(); len(s2.closed) != 1 || len(s2.redocks) != 1 {
		t.Fatalf("closing an undetached thread reached host: %+v", s2)
	}
}

func TestRenameRetitlesDetachedWindow(t *testing.T) {
	m, h, _ := newDetachFixture(t)
	w, _ := m.DetachThread("t1")
	m.ThreadRenamed("t1", "Gamma")
	m.ThreadRenamed("t2", "ignored") // not detached
	s := h.snapshot()
	if !slices.Equal(s.titles, []string{w.ID + "=Gamma — ApexCode"}) {
		t.Fatalf("titles = %v", s.titles)
	}
	if got := h.lastEvent(); got[1].Title != "Gamma" {
		t.Fatalf("roster title = %+v", got)
	}
}

// A rename landing between DetachThread's validation and its registration is not lost.
func TestRenameBeforeRegistrationIsPickedUp(t *testing.T) {
	m, h, threads := newDetachFixture(t)
	threads.onLookup = func(id string, call int) {
		if call == 1 {
			threads.set(id, "Renamed")
			m.ThreadRenamed(id, "Renamed") // finds no window yet
		}
	}
	w, err := m.DetachThread("t1")
	if err != nil {
		t.Fatal(err)
	}
	if s := h.snapshot(); w.Title != "Renamed" || s.opened[0].Title != "Renamed — ApexCode" {
		t.Fatalf("detach = %+v, spec %+v", w, s.opened[0])
	}
}

// A rename while the window is opening is applied once the open returns, so the native title ends current.
func TestRenameWhileOpeningEndsCurrent(t *testing.T) {
	m, h, _ := newDetachFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	h.openHook = func(WindowSpec) { close(entered); <-release }
	done := make(chan WindowInfo)
	go func() {
		w, err := m.DetachThread("t1")
		if err != nil {
			t.Error(err)
		}
		done <- w
	}()
	<-entered
	m.ThreadRenamed("t1", "Late")
	close(release)
	w := <-done
	s := h.snapshot()
	if w.Title != "Late" || len(s.titles) == 0 || s.titles[len(s.titles)-1] != "w1=Late — ApexCode" {
		t.Fatalf("detach = %+v, titles %v", w, s.titles)
	}
}

// CloseThread racing an open: the window that opens late is closed, never orphaned.
func TestThreadClosedWhileOpeningLeavesNoOrphan(t *testing.T) {
	for _, race := range []struct {
		name   string
		reason RedockReason
		run    func(m *WindowManager)
	}{
		{"terminate", RedockTerminated, func(m *WindowManager) { m.ThreadClosed("t1") }},
		{"redock", RedockExplicit, func(m *WindowManager) { _ = m.RedockThread("t1") }},
		{"shutdown", "", func(m *WindowManager) { m.Shutdown() }},
	} {
		t.Run(race.name, func(t *testing.T) {
			m, h, _ := newDetachFixture(t)
			h.reenter = m
			entered, release := make(chan struct{}), make(chan struct{})
			h.openHook = func(WindowSpec) { close(entered); <-release }
			errc := make(chan error)
			go func() {
				_, err := m.DetachThread("t1")
				errc <- err
			}()
			<-entered
			race.run(m)
			if s := h.snapshot(); len(s.closed) != 0 {
				t.Fatalf("closed a window that was still opening: %v", s.closed)
			}
			close(release)
			if err := <-errc; !errors.Is(err, ErrDetachAborted) {
				t.Fatalf("detach err = %v", err)
			}
			s := h.snapshot()
			if !slices.Equal(s.closed, []string{"w1"}) {
				t.Fatalf("closed = %v, want the late window closed once", s.closed)
			}
			if got := ids(m.List()); !slices.Equal(got, []string{"main"}) {
				t.Fatalf("roster = %v", got)
			}
			if race.reason != "" && (len(s.redocks) != 1 || s.redocks[0].Reason != race.reason) {
				t.Fatalf("redocks = %+v", s.redocks)
			}
		})
	}
}

func TestDetachOpenFailureLeavesRosterUnchanged(t *testing.T) {
	m, h, _ := newDetachFixture(t)
	h.openErr = errors.New("no display")
	if _, err := m.DetachThread("t1"); err == nil {
		t.Fatal("detach succeeded with a failing host")
	}
	if got := ids(m.List()); !slices.Equal(got, []string{"main"}) || len(h.snapshot().events) != 0 {
		t.Fatalf("roster = %v events %d", got, len(h.events))
	}
	h.openErr = nil
	if _, err := m.DetachThread("t1"); err != nil {
		t.Fatalf("detach after failure = %v", err)
	}
}

func TestShutdownSilencesTeardown(t *testing.T) {
	m, h, _ := newDetachFixture(t)
	path := t.TempDir() + "/windows.json"
	store := NewBoundsStore(path)
	store.delay = time.Hour // only Shutdown's flush writes
	m.SetBoundsStore(store)
	w, _ := m.DetachThread("t1")
	m.BoundsChanged(w.ID, Bounds{X: 10, Y: 20, Width: 800, Height: 500, ScreenID: "s1"})
	before := h.snapshot()
	m.Shutdown()
	m.Shutdown()
	m.Closed(w.ID) // the app tearing windows down
	m.BoundsChanged(w.ID, Bounds{X: 1, Y: 1, Width: 640, Height: 480, ScreenID: "s1"})
	s := h.snapshot()
	if len(s.events) != len(before.events) || len(s.redocks) != 0 {
		t.Fatalf("teardown emitted: events %d->%d redocks %+v", len(before.events), len(s.events), s.redocks)
	}
	if _, err := m.DetachThread("t2"); !errors.Is(err, ErrShuttingDown) {
		t.Fatalf("detach after shutdown = %v", err)
	}
	if _, err := m.Spawn(""); !errors.Is(err, ErrShuttingDown) {
		t.Fatalf("spawn after shutdown = %v", err)
	}
	got, ok := NewBoundsStore(path).Last()
	if !ok || got != (Bounds{X: 10, Y: 20, Width: 800, Height: 500, ScreenID: "s1"}) {
		t.Fatalf("flushed bounds = %+v, %v", got, ok)
	}
}

func TestDetachRestoresBounds(t *testing.T) {
	m, h, _ := newDetachFixture(t)
	path := t.TempDir() + "/windows.json"
	m.SetBoundsStore(NewBoundsStore(path))
	w, _ := m.DetachThread("t1")
	b1 := Bounds{X: 40, Y: 50, Width: 700, Height: 450, ScreenID: "s2"}
	m.BoundsChanged(w.ID, Bounds{X: 1, Y: 1, Width: 0, Height: 450, ScreenID: "s2"}) // invalid: ignored
	m.BoundsChanged(w.ID, b1)
	m.BoundsChanged("w99", Bounds{X: 9, Y: 9, Width: 999, Height: 999, ScreenID: "s9"}) // unknown window: ignored
	_ = m.RedockThread("t1")

	// The same thread comes back where it was.
	w, _ = m.DetachThread("t1")
	if spec := h.snapshot().opened[1]; spec.Bounds == nil || *spec.Bounds != b1 {
		t.Fatalf("re-detach bounds = %+v", spec.Bounds)
	}
	// Another thread's window moves; a thread never detached before opens where any window was last.
	b2 := Bounds{X: 5, Y: 6, Width: 640, Height: 480, ScreenID: "s1"}
	m.BoundsChanged(w.ID, b2)
	if _, err := m.DetachThread("t2"); err != nil {
		t.Fatal(err)
	}
	if spec := h.snapshot().opened[2]; spec.Bounds == nil || *spec.Bounds != b2 {
		t.Fatalf("new-thread bounds = %+v", spec.Bounds)
	}
	// A closed thread's bounds are forgotten; the file keeps the per-screen ones across a restart.
	m.ThreadClosed("t1")
	m.Shutdown()
	store := NewBoundsStore(path)
	if b, ok := store.Screen("s2"); !ok || b != b1 {
		t.Fatalf("persisted s2 = %+v, %v", b, ok)
	}
	if b, ok := store.Last(); !ok || b != b2 {
		t.Fatalf("persisted last = %+v, %v", b, ok)
	}
}

// Run with -race: every entry point at once, with re-entrant native closes. Finishing at all proves there is no
// lock-order deadlock; the final roster and last event must agree.
func TestWindowLockOrderStress(t *testing.T) {
	m, h, threads := newDetachFixture(t)
	h.reenter = m
	for i := range 8 {
		threads.set(fmt.Sprint("x", i), fmt.Sprint("X", i))
	}
	done := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		for i := range 8 {
			id := fmt.Sprint("x", i)
			for j := range 4 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for k := range 50 {
						switch (j + k) % 7 {
						case 0, 1:
							_, _ = m.DetachThread(id)
						case 2:
							_ = m.RedockThread(id)
						case 3:
							for _, w := range m.List() {
								if w.ThreadID == id {
									m.Closed(w.ID)
									m.BoundsChanged(w.ID, Bounds{X: k, Y: k, Width: 600, Height: 400, ScreenID: "s"})
								}
							}
						case 4:
							m.ThreadRenamed(id, fmt.Sprint("R", k))
						case 5:
							_ = m.FocusThreadWindow(id)
						case 6:
							_, _ = m.Spawn("")
							for _, w := range m.List() {
								if w.Kind == KindSecondary {
									_ = m.Close(w.ID)
								}
							}
						}
					}
				}()
			}
		}
		wg.Wait()
		for i := range 8 {
			m.ThreadClosed(fmt.Sprint("x", i))
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("deadlock: window operations never finished")
	}
	for _, w := range m.List() {
		if w.Kind == KindDetached {
			t.Fatalf("detached window left after every thread closed: %+v", w)
		}
	}
	if got, want := ids(h.lastEvent()), ids(m.List()); !slices.Equal(got, want) {
		t.Fatalf("last event %v, roster %v", got, want)
	}
}

func TestAppServiceDetachDelegates(t *testing.T) {
	m, h, _ := newDetachFixture(t)
	s := NewAppService(m, t.TempDir())
	w, err := s.DetachThread("t1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FocusThreadWindow("t1"); err != nil {
		t.Fatal(err)
	}
	if err := s.RedockThread("t1"); err != nil {
		t.Fatal(err)
	}
	if err := s.FocusThreadWindow("t1"); !errors.Is(err, ErrNotDetached) {
		t.Fatalf("focus after redock = %v", err)
	}
	if err := s.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	if s := h.snapshot(); len(s.redocks) != 1 || s.redocks[0].WindowID != w.ID {
		t.Fatalf("redocks = %+v", s.redocks)
	}
}

func TestDetachWithoutThreadRegistry(t *testing.T) {
	m := NewWindowManager(&fakeHost{}, "ApexCode")
	if _, err := m.DetachThread("t1"); !errors.Is(err, ErrNoThreads) {
		t.Fatalf("detach = %v", err)
	}
}

func TestRedockEventJSONKeys(t *testing.T) {
	assertJSONKeys(t, RedockEvent{ThreadID: "t1", WindowID: "w1", Reason: RedockClosed}, `{"threadId":"t1","windowId":"w1","reason":"closed"}`)
	assertJSONKeys(t, WindowInfo{ID: "w1", Kind: KindDetached, Title: "A", ThreadID: "t1"}, `{"id":"w1","kind":"detached","title":"A","threadId":"t1"}`)
	assertJSONKeys(t, WindowInfo{ID: "main", Kind: KindMain, Title: "A"}, `{"id":"main","kind":"main","title":"A"}`)
	assertJSONKeys(t, Bounds{X: -1, Y: 2, Width: 3, Height: 4, ScreenID: "s"}, `{"x":-1,"y":2,"width":3,"height":4,"screenId":"s"}`)
}

// --- Integration with SessionManager: windows follow threads, threads never follow windows. ---

func newWiredSessions(t *testing.T) (*SessionManager, *recorder, *WindowManager, *fakeHost) {
	t.Helper()
	m, _, rec := newTestSessions(t)
	h := &fakeHost{}
	wm := NewWindowManager(h, "ApexCode")
	h.reenter = wm
	wm.SetThreads(m)
	m.SetObserver(wm)
	return m, rec, wm, h
}

// The CP3 exit gate in miniature: detach mid-turn with a permission pending, answer it while detached, re-dock by
// the OS close button, and keep going, all on one agent process with a gap-free event stream.
func TestDetachMidTurnIsLossless(t *testing.T) {
	m, rec, wm, _ := newWiredSessions(t)
	id := createThread(t, m, CreateThreadRequest{}).ThreadID
	waitThreadState(t, m, id, StateIdle)
	th, _ := m.get(id)
	th.mu.Lock()
	client, sid := th.client, th.sessionID
	th.mu.Unlock()

	if err := m.SendPrompt(id, acptest.PromptPermission); err != nil {
		t.Fatal(err)
	}
	snap := waitThreadState(t, m, id, StateWaitingPermission)
	w, err := wm.DetachThread(id)
	if err != nil {
		t.Fatal(err)
	}
	// A detached window hydrating now sees the pending permission and can answer it.
	hydrated, _ := m.Snapshot(id)
	if len(hydrated.PendingPermissions) != 1 || hydrated.LastSeq < snap.LastSeq {
		t.Fatalf("hydration snapshot = %+v", hydrated)
	}
	reqID := hydrated.PendingPermissions[0].RequestID
	if err := m.RespondPermission(id, PermissionResponse{RequestID: reqID, OptionID: "allow-once", Outcome: "selected"}); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, rec, id, 1)

	wm.Closed(w.ID) // OS close: re-dock
	if err := m.SendPrompt(id, acptest.PromptStream); err != nil {
		t.Fatal(err)
	}
	waitThreadTurns(t, m, rec, id, 2)
	if _, err := wm.DetachThread(id); err != nil {
		t.Fatal(err)
	}
	if err := wm.RedockThread(id); err != nil {
		t.Fatal(err)
	}

	th.mu.Lock()
	sameClient, sameSession, state := th.client == client, th.sessionID == sid, th.state
	th.mu.Unlock()
	if !sameClient || !sameSession || state != StateIdle {
		t.Fatalf("agent disturbed by detach/re-dock: sameClient %v sameSession %v state %s", sameClient, sameSession, state)
	}
	evs := rec.threadEvents(id)
	for i, ev := range evs {
		if ev.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d: stream has a gap", i, ev.Seq)
		}
		if ev.Kind == EvState && (ev.State == StateStopped || ev.State == StateStarting) && i > 2 {
			t.Fatalf("agent restarted mid-session: %+v", ev)
		}
	}
	final, _ := m.Snapshot(id)
	if final.LastSeq != int64(len(evs)) {
		t.Fatalf("snapshot lastSeq %d, emitted %d", final.LastSeq, len(evs))
	}
}

func TestCloseThreadClosesDetachedWindow(t *testing.T) {
	m, _, wm, h := newWiredSessions(t)
	id := createThread(t, m, CreateThreadRequest{Title: "Docs"}).ThreadID
	waitThreadState(t, m, id, StateIdle)
	w, err := wm.DetachThread(id)
	if err != nil {
		t.Fatal(err)
	}
	if w.Title != "Docs" {
		t.Fatalf("title = %q", w.Title)
	}
	if err := m.RenameThread(id, "Docs v2"); err != nil {
		t.Fatal(err)
	}
	if s := h.snapshot(); !slices.Equal(s.titles, []string{w.ID + "=Docs v2 — ApexCode"}) {
		t.Fatalf("titles = %v", s.titles)
	}
	if err := m.StopThread(id); err != nil { // stopping keeps the window
		t.Fatal(err)
	}
	if got := detachedThreads(wm.List()); !slices.Equal(got, []string{id}) {
		t.Fatalf("detached after stop = %v", got)
	}
	if err := m.CloseThread(id); err != nil {
		t.Fatal(err)
	}
	s := h.snapshot()
	if !slices.Equal(s.closed, []string{w.ID}) || len(s.redocks) != 1 || s.redocks[0].Reason != RedockTerminated {
		t.Fatalf("closed %v redocks %+v", s.closed, s.redocks)
	}
	if _, err := wm.DetachThread(id); !errors.Is(err, ErrUnknownThread) {
		t.Fatalf("detach closed thread = %v", err)
	}
}

// CloseThread racing DetachThread on real threads: whatever the interleaving, no window outlives its thread.
func TestCloseThreadRacingDetach(t *testing.T) {
	m, _, wm, h := newWiredSessions(t)
	for range 8 {
		id := createThread(t, m, CreateThreadRequest{}).ThreadID
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); _, _ = wm.DetachThread(id) }()
		go func() { defer wg.Done(); _ = m.CloseThread(id) }()
		wg.Wait()
	}
	if got := detachedThreads(wm.List()); len(got) != 0 {
		t.Fatalf("orphan detached windows: %v", got)
	}
	s := h.snapshot()
	opened := map[string]bool{}
	for _, o := range s.opened {
		opened[o.ID] = true
	}
	for _, c := range s.closed {
		delete(opened, c)
	}
	if len(opened) != 0 {
		t.Fatalf("native windows opened and never closed: %v", opened)
	}
}
