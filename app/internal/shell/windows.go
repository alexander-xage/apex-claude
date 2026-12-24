// Package shell holds ApexCode's window and workspace logic. It never imports Wails: the native side is reached only
// through Host, so everything here is testable without a WebView.
package shell

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"sync"
)

// Kind tells the frontend which shell to render.
type Kind string

const (
	KindMain      Kind = "main"
	KindSecondary Kind = "secondary"
	KindDetached  Kind = "detached" // hosts one thread; WindowInfo.ThreadID names it
	KindSettings  Kind = "settings" // singleton native Settings window
)

// MainID is the id (and Wails window name) of the main window.
const MainID = "main"

// SettingsWindowID is the singleton id (and native window name) of the Settings window.
const SettingsWindowID = "settings"

const (
	// EventWindowsChanged carries the full []WindowInfo roster whenever a window opens, closes or is retitled. It is
	// the source of truth for which threads are detached.
	EventWindowsChanged = "windows:changed"
	// EventWindowRedocked carries a RedockEvent when a detached window goes away, after the EventWindowsChanged that
	// drops it.
	EventWindowRedocked = "window:redocked"
	// EventSettingsNavigate asks the already-open Settings window to switch to a specific tab (payload {"tab": ...}).
	EventSettingsNavigate = "settings:navigate"
)

// Detached window geometry, in DIP.
const (
	detachedWidth     = 900
	detachedHeight    = 600
	detachedMinWidth  = 480
	detachedMinHeight = 320
)

// Settings window geometry, in DIP.
const (
	settingsWidth     = 960
	settingsHeight    = 680
	settingsMinWidth  = 640
	settingsMinHeight = 460
	settingsTitle     = "Settings — ApexCode"
)

var (
	ErrMainWindow    = errors.New("the main window cannot be closed from the roster")
	ErrUnknownWindow = errors.New("unknown window")
	ErrNotDetached   = errors.New("thread not detached")
	ErrDetachAborted = errors.New("detach aborted: the thread was re-docked or closed while its window opened")
	ErrNoThreads     = errors.New("no thread registry")
)

// WindowInfo is one entry of the window roster, as the frontend sees it.
type WindowInfo struct {
	ID       string `json:"id"`
	Kind     Kind   `json:"kind"`
	Title    string `json:"title"`
	ThreadID string `json:"threadId,omitempty"` // set only on detached windows
}

// RedockReason says why a detached window went away.
type RedockReason string

const (
	RedockExplicit   RedockReason = "redock"     // RedockThread, or CloseWindow on a detached window
	RedockClosed     RedockReason = "closed"     // the OS close button
	RedockTerminated RedockReason = "terminated" // CloseThread removed the thread
	RedockArchived   RedockReason = "archived"   // ArchiveThread dismissed the thread from the active roster
)

// RedockEvent is the payload of EventWindowRedocked.
type RedockEvent struct {
	ThreadID string       `json:"threadId"`
	WindowID string       `json:"windowId"`
	Reason   RedockReason `json:"reason"`
}

// WindowSpec is what Host needs to open a native window. Bounds, when set, is the placement to restore; the host
// fits it to the current screens (FitBounds) and otherwise centers a Width x Height window.
type WindowSpec struct {
	ID        string // also the native window name
	Title     string
	URL       string
	Width     int
	Height    int
	MinWidth  int
	MinHeight int
	Bounds    *Bounds
}

// Host is the native window system. The Wails adapter in package main implements it; tests use a fake.
// WindowManager never calls OpenWindow, CloseWindow or FocusWindow while holding a lock, so those may call back into
// the manager synchronously (a native close firing Closed, for instance). SetWindowTitle is called under titleMu
// (and no other lock) and, like Emit, must not call back.
type Host interface {
	OpenWindow(spec WindowSpec) error
	CloseWindow(id string) error
	FocusWindow(id string) error
	SetWindowTitle(id, title string) error
	Emit(event string, data any)
}

// ThreadLookup resolves a thread's current title; an unknown thread is an error. SessionManager implements it.
type ThreadLookup interface {
	ThreadTitle(id string) (string, error)
}

// SecondaryURL is the frontend route of a secondary window.
func SecondaryURL(id string) string {
	return "/?" + url.Values{"window": {string(KindSecondary)}, "id": {id}}.Encode()
}

// DetachedURL is the frontend route of a detached thread window.
func DetachedURL(id, threadID string) string {
	return "/?" + url.Values{"window": {string(KindDetached)}, "id": {id}, "threadId": {threadID}}.Encode()
}

// SettingsURL is the frontend route of the dedicated singleton Settings window.
func SettingsURL(tab string) string {
	base := "/?window=" + string(KindSettings) + "&id=" + SettingsWindowID
	if tab != "" {
		base += "&tab=" + url.QueryEscape(tab)
	}
	return base
}

// DetachedTitle is a detached window's native title.
func DetachedTitle(threadTitle string) string { return threadTitle + " — ApexCode" }

// window is one roster entry. opening is set from registration until OpenWindow has returned; nothing native is
// done to an opening window (DetachThread itself reconciles once the open returns). renamed records that
// ThreadRenamed set the title, which then wins over the title DetachThread looked up.
type window struct {
	info    WindowInfo
	bounds  *Bounds
	opening bool
	renamed bool
}

// WindowManager owns the roster of open windows and the binding of detached windows to threads (at most one window
// per thread). The main window is always present. Closing or re-docking a detached window never touches the
// thread: only SessionManager's CloseThread ends one, and it tells the manager through ThreadClosed.
//
// Locking: mu guards the roster and is never held across a Host, ThreadLookup or BoundsStore call that can block.
// emitMu serializes emits so the last event always carries the newest roster (emitMu -> mu). titleMu serializes
// native retitles so the newest title always lands last (titleMu -> mu). BoundsStore's own lock is taken only with
// mu released.
type WindowManager struct {
	host Host

	emitMu  sync.Mutex
	titleMu sync.Mutex

	mu             sync.Mutex
	threads        ThreadLookup
	store          *BoundsStore
	onWindowClosed func(id string)
	seq            int
	order          []string
	windows        map[string]*window
	byThread       map[string]string // threadId -> detached window id
	threadBounds   map[string]Bounds // last bounds of each thread's window, this run only
	closedThread   map[string]bool   // tombstones: thread ids are never reused, so a closed one never detaches
	shuttingDown   bool
}

func NewWindowManager(host Host, mainTitle string) *WindowManager {
	return &WindowManager{
		host:         host,
		store:        NewBoundsStore(""),
		order:        []string{MainID},
		windows:      map[string]*window{MainID: {info: WindowInfo{ID: MainID, Kind: KindMain, Title: mainTitle}}},
		byThread:     map[string]string{},
		threadBounds: map[string]Bounds{},
		closedThread: map[string]bool{},
	}
}

// SetThreads connects the thread registry DetachThread validates against. Call it before the app runs.
func (m *WindowManager) SetThreads(l ThreadLookup) {
	m.mu.Lock()
	m.threads = l
	m.mu.Unlock()
}

// SetBoundsStore replaces the default in-memory bounds store. Call it before the app runs.
func (m *WindowManager) SetBoundsStore(s *BoundsStore) {
	m.mu.Lock()
	m.store = s
	m.mu.Unlock()
}

// SetWindowClosedHandler registers a callback invoked when a non-main window is closed by the user (not on Shutdown).
func (m *WindowManager) SetWindowClosedHandler(fn func(id string)) {
	m.mu.Lock()
	m.onWindowClosed = fn
	m.mu.Unlock()
}

// MainBounds returns the saved bounds of the main window, or nil if none were saved.
func (m *WindowManager) MainBounds() *Bounds {
	m.mu.Lock()
	store := m.store
	m.mu.Unlock()
	if store == nil {
		return nil
	}
	if b, ok := store.MainBounds(); ok {
		return &b
	}
	return nil
}

func (m *WindowManager) openWindowsSnapshotLocked() []SavedWindow {
	out := make([]SavedWindow, 0, len(m.order))
	for _, id := range m.order {
		if id == MainID {
			continue
		}
		w := m.windows[id]
		if w == nil || w.opening || w.info.Kind == KindSettings {
			continue
		}
		sw := SavedWindow{
			ID:       w.info.ID,
			Kind:     w.info.Kind,
			Title:    w.info.Title,
			ThreadID: w.info.ThreadID,
		}
		if w.bounds != nil && w.bounds.valid() {
			b := *w.bounds
			sw.Bounds = &b
		}
		out = append(out, sw)
	}
	return out
}

func (m *WindowManager) persistOpenWindows() {
	m.mu.Lock()
	if m.shuttingDown || m.store == nil {
		m.mu.Unlock()
		return
	}
	snap := m.openWindowsSnapshotLocked()
	store := m.store
	m.mu.Unlock()
	store.PutOpenWindows(snap)
}

func (m *WindowManager) notifyWindowClosed(id string) {
	m.mu.Lock()
	fn := m.onWindowClosed
	shuttingDown := m.shuttingDown
	m.mu.Unlock()
	if !shuttingDown && fn != nil {
		fn(id)
	}
}

func (m *WindowManager) reserveIDLocked(preferred string) string {
	if preferred != "" && preferred != MainID {
		if _, exists := m.windows[preferred]; !exists {
			if len(preferred) > 1 && preferred[0] == 'w' {
				if n, err := strconv.Atoi(preferred[1:]); err == nil && n > m.seq {
					m.seq = n
				}
			}
			return preferred
		}
	}
	return m.nextIDLocked()
}

// RestoreOpenWindows re-opens secondary and detached windows saved from the previous run. Stale detached windows
// whose threads no longer exist are skipped.
func (m *WindowManager) RestoreOpenWindows() {
	m.mu.Lock()
	if m.shuttingDown || m.store == nil {
		m.mu.Unlock()
		return
	}
	saved := m.store.OpenWindows()
	threads := m.threads
	m.mu.Unlock()
	if len(saved) == 0 {
		return
	}

	restoredAny := false
	for _, sw := range saved {
		var bounds *Bounds
		if sw.Bounds != nil && sw.Bounds.valid() {
			b := *sw.Bounds
			bounds = &b
		}
		switch sw.Kind {
		case KindSecondary:
			m.mu.Lock()
			if m.shuttingDown {
				m.mu.Unlock()
				return
			}
			id := m.reserveIDLocked(sw.ID)
			title := sw.Title
			if title == "" {
				title = "Window " + id
			}
			w := &window{info: WindowInfo{ID: id, Kind: KindSecondary, Title: title}, bounds: bounds}
			m.addLocked(w)
			m.mu.Unlock()

			spec := WindowSpec{
				ID: id, Title: title, URL: SecondaryURL(id),
				Width: detachedWidth, Height: detachedHeight, MinWidth: detachedMinWidth, MinHeight: detachedMinHeight,
				Bounds: bounds,
			}
			if err := m.host.OpenWindow(spec); err != nil {
				m.forgetEntry(id, w)
				continue
			}
			restoredAny = true

		case KindDetached:
			if sw.ThreadID == "" || threads == nil {
				continue
			}
			title, err := threads.ThreadTitle(sw.ThreadID)
			if err != nil {
				continue
			}
			m.mu.Lock()
			if m.shuttingDown || m.closedThread[sw.ThreadID] {
				m.mu.Unlock()
				continue
			}
			if _, exists := m.byThread[sw.ThreadID]; exists {
				m.mu.Unlock()
				continue
			}
			id := m.reserveIDLocked(sw.ID)
			w := &window{
				info:    WindowInfo{ID: id, Kind: KindDetached, Title: title, ThreadID: sw.ThreadID},
				bounds:  bounds,
				opening: true,
			}
			m.addLocked(w)
			if bounds != nil {
				m.threadBounds[sw.ThreadID] = *bounds
			}
			m.mu.Unlock()

			spec := WindowSpec{
				ID: id, Title: DetachedTitle(title), URL: DetachedURL(id, sw.ThreadID),
				Width: detachedWidth, Height: detachedHeight, MinWidth: detachedMinWidth, MinHeight: detachedMinHeight,
				Bounds: bounds,
			}
			if err := m.host.OpenWindow(spec); err != nil {
				m.forgetEntry(id, w)
				continue
			}
			m.mu.Lock()
			still := m.windows[id] == w && !m.shuttingDown
			if still {
				w.opening = false
			}
			m.mu.Unlock()
			if !still {
				m.forgetEntry(id, w)
				_ = m.host.CloseWindow(id)
				continue
			}
			restoredAny = true
		}
	}

	m.persistOpenWindows()
	if restoredAny {
		m.emit()
	}
}

// List returns the roster, main window first, then the others in the order they opened.
func (m *WindowManager) List() []WindowInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listLocked()
}

func (m *WindowManager) listLocked() []WindowInfo {
	out := make([]WindowInfo, 0, len(m.order))
	for _, id := range m.order {
		out = append(out, m.windows[id].info)
	}
	return out
}

// nextIDLocked allocates a window id: "w1", "w2", ...; never reused.
func (m *WindowManager) nextIDLocked() string {
	m.seq++
	return "w" + strconv.Itoa(m.seq)
}

func (m *WindowManager) addLocked(w *window) {
	m.windows[w.info.ID] = w
	m.order = append(m.order, w.info.ID)
	if w.info.ThreadID != "" {
		m.byThread[w.info.ThreadID] = w.info.ID
	}
}

// Spawn opens a secondary window. An empty title becomes "Window <id>".
func (m *WindowManager) Spawn(title string) (WindowInfo, error) {
	m.mu.Lock()
	if m.shuttingDown {
		m.mu.Unlock()
		return WindowInfo{}, ErrShuttingDown
	}
	id := m.nextIDLocked()
	if title == "" {
		title = "Window " + id
	}
	w := &window{info: WindowInfo{ID: id, Kind: KindSecondary, Title: title}}
	m.addLocked(w)
	m.mu.Unlock()

	if err := m.host.OpenWindow(WindowSpec{ID: id, Title: title, URL: SecondaryURL(id), Width: 900, Height: 600, MinWidth: detachedMinWidth, MinHeight: detachedMinHeight}); err != nil {
		m.forget(id)
		return WindowInfo{}, fmt.Errorf("open window %s: %w", id, err)
	}
	m.persistOpenWindows()
	m.emit()
	return w.info, nil
}

// OpenSettingsWindow opens the dedicated singleton Settings window. If it is already open (and not opening), it
// focuses the existing window and emits EventSettingsNavigate when tab is non-empty. Focus is only requested here
// because opening Settings is an explicit user action.
func (m *WindowManager) OpenSettingsWindow(tab string) (WindowInfo, error) {
	m.mu.Lock()
	if m.shuttingDown {
		m.mu.Unlock()
		return WindowInfo{}, ErrShuttingDown
	}
	if w, ok := m.windows[SettingsWindowID]; ok {
		info, opening := w.info, w.opening
		m.mu.Unlock()
		if opening {
			return info, nil
		}
		if err := m.host.FocusWindow(SettingsWindowID); err != nil {
			return info, fmt.Errorf("focus window %s: %w", SettingsWindowID, err)
		}
		if tab != "" {
			m.emitSettingsNavigate(tab)
		}
		return info, nil
	}
	w := &window{
		info:    WindowInfo{ID: SettingsWindowID, Kind: KindSettings, Title: settingsTitle},
		opening: true,
	}
	m.addLocked(w)
	m.mu.Unlock()

	spec := WindowSpec{
		ID:        SettingsWindowID,
		Title:     settingsTitle,
		URL:       SettingsURL(tab),
		Width:     settingsWidth,
		Height:    settingsHeight,
		MinWidth:  settingsMinWidth,
		MinHeight: settingsMinHeight,
	}
	if err := m.host.OpenWindow(spec); err != nil {
		m.forgetEntry(SettingsWindowID, w)
		return WindowInfo{}, fmt.Errorf("open window %s: %w", SettingsWindowID, err)
	}

	m.mu.Lock()
	still := m.windows[SettingsWindowID] == w && !m.shuttingDown
	if still {
		w.opening = false
	}
	info := w.info
	m.mu.Unlock()
	if !still {
		m.forgetEntry(SettingsWindowID, w)
		_ = m.host.CloseWindow(SettingsWindowID)
		return WindowInfo{}, ErrShuttingDown
	}
	m.emit()
	return info, nil
}

// DetachThread opens a window bound to a thread and returns it. It is idempotent: when the thread already has a
// window (or one is still opening) it focuses that window and returns it, never opening a second. The window
// restores the bounds the thread's window had last this run, else the bounds last used on any screen.
func (m *WindowManager) DetachThread(threadID string) (WindowInfo, error) {
	m.mu.Lock()
	threads := m.threads
	m.mu.Unlock()
	if threads == nil {
		return WindowInfo{}, ErrNoThreads
	}
	if _, err := threads.ThreadTitle(threadID); err != nil {
		return WindowInfo{}, err
	}

	m.mu.Lock()
	switch {
	case m.shuttingDown:
		m.mu.Unlock()
		return WindowInfo{}, ErrShuttingDown
	case m.closedThread[threadID]:
		m.mu.Unlock()
		return WindowInfo{}, fmt.Errorf("%w: %q", ErrUnknownThread, threadID)
	}
	if id, ok := m.byThread[threadID]; ok {
		w := m.windows[id]
		info, opening := w.info, w.opening
		m.mu.Unlock()
		if opening { // the detach in flight focuses it as it opens
			return info, nil
		}
		if err := m.host.FocusWindow(id); err != nil {
			return info, fmt.Errorf("focus window %s: %w", id, err)
		}
		return info, nil
	}
	id := m.nextIDLocked()
	w := &window{info: WindowInfo{ID: id, Kind: KindDetached, ThreadID: threadID}, opening: true}
	m.addLocked(w)
	var bounds *Bounds
	if b, ok := m.threadBounds[threadID]; ok {
		bounds = &b
	}
	store := m.store
	m.mu.Unlock()
	if bounds == nil {
		if b, ok := store.Last(); ok {
			bounds = &b
		}
	}

	// Look the title up again now that the window is registered: a rename from here on reaches ThreadRenamed and
	// marks the entry, so the title can only be stale until the reconcile below.
	title, err := threads.ThreadTitle(threadID)
	if err != nil {
		m.forgetEntry(id, w)
		return WindowInfo{}, err
	}
	m.mu.Lock()
	if !w.renamed {
		w.info.Title = title
	}
	title = w.info.Title
	m.mu.Unlock()

	spec := WindowSpec{
		ID: id, Title: DetachedTitle(title), URL: DetachedURL(id, threadID),
		Width: detachedWidth, Height: detachedHeight, MinWidth: detachedMinWidth, MinHeight: detachedMinHeight,
		Bounds: bounds,
	}
	if err := m.host.OpenWindow(spec); err != nil {
		m.forgetEntry(id, w)
		return WindowInfo{}, fmt.Errorf("open window %s: %w", id, err)
	}

	// Reconcile: a re-dock, terminate or shutdown that ran while the window opened removed the entry and left the
	// native window to us.
	m.mu.Lock()
	still := m.windows[id] == w && !m.shuttingDown
	if still {
		w.opening = false
	}
	info, retitle := w.info, w.info.Title != title
	m.mu.Unlock()
	if !still {
		m.forgetEntry(id, w)
		_ = m.host.CloseWindow(id) // its native close reaches Closed, which finds nothing
		return WindowInfo{}, ErrDetachAborted
	}
	if retitle {
		m.syncTitle(id)
	}
	m.persistOpenWindows()
	m.emit()
	return info, nil
}

// RedockThread closes a thread's detached window and focuses the main window; the thread keeps running. With no
// window for the thread it does nothing.
func (m *WindowManager) RedockThread(threadID string) error {
	m.mu.Lock()
	id, ok := m.byThread[threadID]
	var w *window
	if ok {
		w = m.removeLocked(id)
	}
	m.mu.Unlock()
	if !ok {
		return nil
	}
	m.finishRedock(w, RedockExplicit)
	return nil
}

// FocusThreadWindow brings a thread's detached window to the front.
func (m *WindowManager) FocusThreadWindow(threadID string) error {
	m.mu.Lock()
	id, ok := m.byThread[threadID]
	opening := ok && m.windows[id].opening
	m.mu.Unlock()
	switch {
	case !ok:
		return fmt.Errorf("%w: %q", ErrNotDetached, threadID)
	case opening:
		return nil
	}
	return m.host.FocusWindow(id)
}

// Close closes a window from the app side; on a detached window it is RedockThread. The native close that follows
// reaches Closed and is a no-op.
func (m *WindowManager) Close(id string) error {
	if id == MainID {
		return ErrMainWindow
	}
	m.mu.Lock()
	w := m.removeLocked(id)
	m.mu.Unlock()
	if w == nil {
		return fmt.Errorf("%w: %q", ErrUnknownWindow, id)
	}
	if w.info.Kind == KindDetached {
		m.finishRedock(w, RedockExplicit)
		return nil
	}
	m.persistOpenWindows()
	m.notifyWindowClosed(id)
	err := m.host.CloseWindow(id)
	m.emit()
	if err != nil {
		return fmt.Errorf("close window %s: %w", id, err)
	}
	return nil
}

// Closed records that a window was closed natively (the OS close button). It is idempotent and ignores the main
// window, whose close quits the app, and everything after Shutdown. A detached window re-docks its thread.
func (m *WindowManager) Closed(id string) {
	if id == MainID {
		return
	}
	m.mu.Lock()
	var w *window
	if !m.shuttingDown {
		w = m.removeLocked(id)
	}
	store := m.store
	m.mu.Unlock()
	if w == nil {
		return
	}
	m.persistOpenWindows()
	m.notifyWindowClosed(id)
	m.emit()
	if w.info.Kind == KindDetached {
		store.FlushSoon()
		m.emitRedock(w, RedockClosed)
	}
}

// Focus brings a window to the front.
func (m *WindowManager) Focus(id string) error {
	m.mu.Lock()
	_, ok := m.windows[id]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownWindow, id)
	}
	return m.host.FocusWindow(id)
}

// ThreadClosed is SessionManager's notice that a thread left the roster: its window, if any, closes with reason
// "terminated", and the thread can never detach again.
func (m *WindowManager) ThreadClosed(threadID string) {
	m.mu.Lock()
	m.closedThread[threadID] = true
	delete(m.threadBounds, threadID)
	id, ok := m.byThread[threadID]
	var w *window
	if ok && !m.shuttingDown {
		w = m.removeLocked(id)
	}
	m.mu.Unlock()
	if w == nil {
		return
	}
	if !w.opening { // an opening window is closed by DetachThread's reconcile
		_ = m.host.CloseWindow(id)
	}
	m.persistOpenWindows()
	m.notifyWindowClosed(id)
	m.emit()
	m.emitRedock(w, RedockTerminated)
}

// ThreadArchived is SessionManager's notice that a thread was archived: its detached window, if any, closes with
// reason "archived", without tombstoning the thread ID so it can detach again if unarchived later.
func (m *WindowManager) ThreadArchived(threadID string) {
	m.mu.Lock()
	id, ok := m.byThread[threadID]
	var w *window
	if ok && !m.shuttingDown {
		w = m.removeLocked(id)
	}
	m.mu.Unlock()
	if w == nil {
		return
	}
	if !w.opening {
		_ = m.host.CloseWindow(id)
	}
	m.persistOpenWindows()
	m.notifyWindowClosed(id)
	m.emit()
	m.emitRedock(w, RedockArchived)
}

// ThreadRenamed is SessionManager's notice that a thread was retitled: its window, if any, follows.
func (m *WindowManager) ThreadRenamed(threadID, title string) {
	m.mu.Lock()
	id, ok := m.byThread[threadID]
	if ok {
		w := m.windows[id]
		w.info.Title = title
		w.renamed = true
	}
	m.mu.Unlock()
	if !ok {
		return
	}
	m.syncTitle(id)
	m.persistOpenWindows()
	m.emit()
}

// BoundsChanged records a window's new bounds (the host reports moves and resizes for main, secondary, and detached
// windows). It only touches memory and arms the store's debounce timer, so it never waits on the disk.
func (m *WindowManager) BoundsChanged(id string, b Bounds) {
	if !b.valid() {
		return
	}
	m.mu.Lock()
	w, ok := m.windows[id]
	if !ok || m.shuttingDown {
		m.mu.Unlock()
		return
	}
	store := m.store
	kind := w.info.Kind
	var snap []SavedWindow
	switch kind {
	case KindMain:
		cp := b
		w.bounds = &cp
	case KindDetached:
		cp := b
		w.bounds = &cp
		m.threadBounds[w.info.ThreadID] = b
		snap = m.openWindowsSnapshotLocked()
	case KindSecondary:
		cp := b
		w.bounds = &cp
		snap = m.openWindowsSnapshotLocked()
	}
	m.mu.Unlock()

	if store == nil {
		return
	}
	switch kind {
	case KindMain:
		store.PutMain(b)
	case KindDetached:
		store.Put(b)
		store.PutOpenWindows(snap)
	case KindSecondary:
		store.PutOpenWindows(snap)
	}
}

// Shutdown is the app quitting: later native closes are ignored (no re-dock events while windows are torn down),
// new windows are refused, and the bounds store is flushed once and stopped. It is idempotent.
func (m *WindowManager) Shutdown() {
	m.mu.Lock()
	if m.shuttingDown {
		m.mu.Unlock()
		return
	}
	m.shuttingDown = true
	store := m.store
	m.mu.Unlock()
	store.Close()
}

// syncTitle pushes a detached window's current title to the native window. titleMu makes concurrent pushes land in
// order, each reading the newest title, so the last one to land is never stale.
func (m *WindowManager) syncTitle(id string) {
	m.titleMu.Lock()
	defer m.titleMu.Unlock()
	m.mu.Lock()
	w, ok := m.windows[id]
	var title string
	if ok {
		ok = !w.opening
		title = w.info.Title
	}
	m.mu.Unlock()
	if ok {
		_ = m.host.SetWindowTitle(id, DetachedTitle(title))
	}
}

// finishRedock closes a detached window that was already removed from the roster, then announces it.
func (m *WindowManager) finishRedock(w *window, reason RedockReason) {
	if !w.opening { // an opening window is closed by DetachThread's reconcile
		_ = m.host.CloseWindow(w.info.ID) // a window already gone natively needs nothing more
	}
	m.persistOpenWindows()
	m.notifyWindowClosed(w.info.ID)
	m.mu.Lock()
	store := m.store
	m.mu.Unlock()
	store.FlushSoon()
	m.emit()
	m.emitRedock(w, reason)
	if reason == RedockExplicit {
		_ = m.host.FocusWindow(MainID)
	}
}

// removeLocked drops a non-main window from the roster and returns it, or nil when it was not there.
func (m *WindowManager) removeLocked(id string) *window {
	w, ok := m.windows[id]
	if !ok || id == MainID {
		return nil
	}
	delete(m.windows, id)
	for i, o := range m.order {
		if o == id {
			m.order = append(m.order[:i], m.order[i+1:]...)
			break
		}
	}
	if t := w.info.ThreadID; t != "" && m.byThread[t] == id {
		delete(m.byThread, t)
	}
	return w
}

// forget drops a window from the roster and reports whether it was there.
func (m *WindowManager) forget(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.removeLocked(id) != nil
}

// forgetEntry drops id only if it is still the entry w; a never-announced window needs no emit.
func (m *WindowManager) forgetEntry(id string, w *window) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.windows[id] == w {
		m.removeLocked(id)
	}
}

func (m *WindowManager) emit() {
	m.emitMu.Lock()
	defer m.emitMu.Unlock()
	m.host.Emit(EventWindowsChanged, m.List())
}

func (m *WindowManager) emitRedock(w *window, reason RedockReason) {
	m.emitMu.Lock()
	defer m.emitMu.Unlock()
	m.host.Emit(EventWindowRedocked, RedockEvent{ThreadID: w.info.ThreadID, WindowID: w.info.ID, Reason: reason})
}

func (m *WindowManager) emitSettingsNavigate(tab string) {
	m.emitMu.Lock()
	defer m.emitMu.Unlock()
	m.host.Emit(EventSettingsNavigate, map[string]string{"tab": tab})
}
