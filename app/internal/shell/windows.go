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
)

// MainID is the id (and Wails window name) of the main window.
const MainID = "main"

// EventWindowsChanged carries the full []WindowInfo roster whenever a window opens or closes.
const EventWindowsChanged = "windows:changed"

var (
	ErrMainWindow    = errors.New("the main window cannot be closed from the roster")
	ErrUnknownWindow = errors.New("unknown window")
)

// WindowInfo is one entry of the window roster, as the frontend sees it.
type WindowInfo struct {
	ID    string `json:"id"`
	Kind  Kind   `json:"kind"`
	Title string `json:"title"`
}

// WindowSpec is what Host needs to open a native window.
type WindowSpec struct {
	ID     string // also the native window name
	Title  string
	URL    string
	Width  int
	Height int
}

// Host is the native window system. The Wails adapter in package main implements it; tests use a fake.
// WindowManager never calls OpenWindow, CloseWindow or FocusWindow while holding a lock, so those may call back into
// the manager synchronously (a native close firing Closed, for instance). Emit must not call back.
type Host interface {
	OpenWindow(spec WindowSpec) error
	CloseWindow(id string) error
	FocusWindow(id string) error
	Emit(event string, data any)
}

// SecondaryURL is the frontend route of a secondary window.
func SecondaryURL(id string) string {
	return "/?" + url.Values{"window": {string(KindSecondary)}, "id": {id}}.Encode()
}

// WindowManager owns the roster of open windows. The main window is always present.
type WindowManager struct {
	host Host

	emitMu sync.Mutex // serialises emits so the last event always carries the newest roster

	mu      sync.Mutex
	seq     int
	order   []string
	windows map[string]WindowInfo
}

func NewWindowManager(host Host, mainTitle string) *WindowManager {
	return &WindowManager{
		host:    host,
		order:   []string{MainID},
		windows: map[string]WindowInfo{MainID: {ID: MainID, Kind: KindMain, Title: mainTitle}},
	}
}

// List returns the roster, main window first, then secondaries in the order they opened.
func (m *WindowManager) List() []WindowInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listLocked()
}

func (m *WindowManager) listLocked() []WindowInfo {
	out := make([]WindowInfo, 0, len(m.order))
	for _, id := range m.order {
		out = append(out, m.windows[id])
	}
	return out
}

// Spawn opens a secondary window. An empty title becomes "Window <id>".
func (m *WindowManager) Spawn(title string) (WindowInfo, error) {
	m.mu.Lock()
	m.seq++
	id := "w" + strconv.Itoa(m.seq)
	if title == "" {
		title = "Window " + id
	}
	w := WindowInfo{ID: id, Kind: KindSecondary, Title: title}
	m.windows[id] = w
	m.order = append(m.order, id)
	m.mu.Unlock()

	if err := m.host.OpenWindow(WindowSpec{ID: id, Title: title, URL: SecondaryURL(id), Width: 900, Height: 600}); err != nil {
		m.forget(id)
		return WindowInfo{}, fmt.Errorf("open window %s: %w", id, err)
	}
	m.emit()
	return w, nil
}

// Close closes a secondary window from the app side. The native close that follows reaches Closed and is a no-op.
func (m *WindowManager) Close(id string) error {
	if id == MainID {
		return ErrMainWindow
	}
	if !m.forget(id) {
		return fmt.Errorf("%w: %q", ErrUnknownWindow, id)
	}
	err := m.host.CloseWindow(id)
	m.emit()
	if err != nil {
		return fmt.Errorf("close window %s: %w", id, err)
	}
	return nil
}

// Closed records that a window was closed natively (the OS close button). It is idempotent and ignores the main
// window, whose close quits the app.
func (m *WindowManager) Closed(id string) {
	if id == MainID {
		return
	}
	if m.forget(id) {
		m.emit()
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

// forget drops a secondary window from the roster and reports whether it was there.
func (m *WindowManager) forget(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.windows[id]; !ok || id == MainID {
		return false
	}
	delete(m.windows, id)
	for i, o := range m.order {
		if o == id {
			m.order = append(m.order[:i], m.order[i+1:]...)
			break
		}
	}
	return true
}

func (m *WindowManager) emit() {
	m.emitMu.Lock()
	defer m.emitMu.Unlock()
	m.host.Emit(EventWindowsChanged, m.List())
}
