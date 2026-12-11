package main

import (
	"fmt"
	"runtime"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"apex/app/internal/shell"
)

// wailsHost is shell.Host over the Wails v3 window, screen and event APIs. It is the only code that touches native
// windows.
type wailsHost struct {
	app     *application.App
	windows *shell.WindowManager // set after construction; receives native closes and bounds changes
	zoomMu  sync.Mutex
	zoom    float64
}

func (h *wailsHost) SetZoomValue(scale float64) {
	if scale < shell.MinUIScale || scale > shell.MaxUIScale {
		scale = shell.DefaultUIScale
	}
	h.zoomMu.Lock()
	h.zoom = scale
	h.zoomMu.Unlock()
}

func (h *wailsHost) currentZoom() float64 {
	h.zoomMu.Lock()
	defer h.zoomMu.Unlock()
	if h.zoom < shell.MinUIScale || h.zoom > shell.MaxUIScale {
		return shell.DefaultUIScale
	}
	return h.zoom
}

// SetAllZoom updates the active zoom factor and applies it natively to every open WebView window.
func (h *wailsHost) SetAllZoom(scale float64) {
	h.SetZoomValue(scale)
	if h.app == nil {
		return
	}
	z := h.currentZoom()
	for _, w := range h.app.Window.GetAll() {
		if w != nil {
			w.SetZoom(z)
		}
	}
}

func (h *wailsHost) OpenWindow(spec shell.WindowSpec) error {
	p := shell.FitBounds(spec.Bounds, h.screens(), spec.Width, spec.Height, spec.MinWidth, spec.MinHeight)
	opts := application.WebviewWindowOptions{
		Name:               spec.ID,
		Title:              spec.Title,
		Width:              p.Width,
		Height:             p.Height,
		MinWidth:           spec.MinWidth,
		MinHeight:          spec.MinHeight,
		URL:                spec.URL,
		BackgroundColour:   background,
		Frameless:          runtime.GOOS == "linux" || runtime.GOOS == "windows",
		InitialPosition:    application.WindowCentered,
		Zoom:               h.currentZoom(),
		ZoomControlEnabled: false,
		Mac: application.MacWindow{
			TitleBar:                     application.MacTitleBarHiddenInsetUnified,
			DisableEscapeExitsFullscreen: true,
		},
	}
	if s := h.screen(p.ScreenID); s != nil {
		// With Screen set, WindowXY positions relative to that screen's work area and WindowCentered centers on it.
		opts.Screen = s
		if !p.Centered {
			opts.InitialPosition, opts.X, opts.Y = application.WindowXY, p.X, p.Y
		}
	}
	w := h.app.Window.NewWithOptions(opts)
	// The OS close button reaches the roster here; an app-side Close lands here too and is a no-op.
	w.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) { h.windows.Closed(spec.ID) })
	h.AttachWindowBounds(w, spec.ID)
	return nil
}

// AttachWindowBounds subscribes to move and resize events for any window (main, secondary, or detached).
func (h *wailsHost) AttachWindowBounds(w application.Window, id string) {
	// Listeners run on their own goroutines, so reading the bounds here never blocks the UI thread.
	record := func(*application.WindowEvent) { h.recordBounds(w, id) }
	w.OnWindowEvent(events.Common.WindowDidMove, record)
	w.OnWindowEvent(events.Common.WindowDidResize, record)
}

// RestoreMainBounds repositions and resizes the main window once native screens are available.
func (h *wailsHost) RestoreMainBounds(w application.Window, saved *shell.Bounds, defW, defH, minW, minH int) {
	if w == nil || saved == nil {
		return
	}
	p := shell.FitBounds(saved, h.screens(), defW, defH, minW, minH)
	w.SetSize(p.Width, p.Height)
	if !p.Centered {
		if s := h.screen(p.ScreenID); s != nil {
			w.SetPosition(s.WorkArea.X+p.X, s.WorkArea.Y+p.Y)
		}
	}
}

func (h *wailsHost) recordBounds(w application.Window, id string) {
	s, err := w.GetScreen()
	if err != nil || s == nil {
		return
	}
	r := w.Bounds()
	h.windows.BoundsChanged(id, shell.RelativeBounds(shell.Rect{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height}, area(s)))
}

func (h *wailsHost) screens() []shell.ScreenArea {
	var out []shell.ScreenArea
	for _, s := range h.app.Screen.GetAll() {
		if s != nil {
			out = append(out, area(s))
		}
	}
	return out
}

func (h *wailsHost) screen(id string) *application.Screen {
	if id == "" {
		return nil
	}
	return h.app.Screen.GetByID(id)
}

func area(s *application.Screen) shell.ScreenArea {
	wa := s.WorkArea
	return shell.ScreenArea{ID: s.ID, WorkArea: shell.Rect{X: wa.X, Y: wa.Y, Width: wa.Width, Height: wa.Height}, Primary: s.IsPrimary}
}

func (h *wailsHost) CloseWindow(id string) error {
	w, ok := h.app.Window.GetByName(id)
	if !ok {
		return fmt.Errorf("no native window %q", id)
	}
	w.Close()
	return nil
}

func (h *wailsHost) FocusWindow(id string) error {
	w, ok := h.app.Window.GetByName(id)
	if !ok {
		return fmt.Errorf("no native window %q", id)
	}
	w.Show()
	w.Focus()
	return nil
}

func (h *wailsHost) SetWindowTitle(id, title string) error {
	w, ok := h.app.Window.GetByName(id)
	if !ok {
		return fmt.Errorf("no native window %q", id)
	}
	w.SetTitle(title)
	return nil
}

func (h *wailsHost) MinimizeWindow(id string) error {
	if h.app == nil {
		return fmt.Errorf("application not initialized")
	}
	w, ok := h.app.Window.GetByName(id)
	if !ok {
		return fmt.Errorf("no native window %q", id)
	}
	w.Minimise()
	return nil
}

func (h *wailsHost) ToggleMaximizeWindow(id string) error {
	if h.app == nil {
		return fmt.Errorf("application not initialized")
	}
	w, ok := h.app.Window.GetByName(id)
	if !ok {
		return fmt.Errorf("no native window %q", id)
	}
	w.ToggleMaximise()
	return nil
}

func (h *wailsHost) Quit() {
	if h.windows != nil {
		h.windows.Shutdown()
	}
	if h.app != nil {
		h.app.Quit()
	}
}

// ExecJS executes JavaScript inside the target WebView window (used by Canary automated testing hooks).
func (h *wailsHost) ExecJS(windowID, script string) error {
	if h.app == nil {
		return fmt.Errorf("application not initialized")
	}
	if windowID == "" {
		windowID = shell.MainID
	}
	w, ok := h.app.Window.GetByName(windowID)
	if !ok {
		return fmt.Errorf("no native window %q", windowID)
	}
	wv, ok := w.(*application.WebviewWindow)
	if !ok {
		return fmt.Errorf("window %q does not support ExecJS", windowID)
	}
	wv.ExecJS(script)
	return nil
}

func (h *wailsHost) Emit(event string, data any) { h.app.Event.Emit(event, data) }

func (h *wailsHost) PickFolder(title string) (string, error) {
	if h.app == nil {
		return "", fmt.Errorf("application not initialized")
	}
	return h.app.Dialog.OpenFile().
		SetTitle(title).
		CanChooseDirectories(true).
		CanChooseFiles(false).
		PromptForSingleSelection()
}
