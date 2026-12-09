package main

import (
	"fmt"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"apex/app/internal/shell"
)

// wailsHost is shell.Host over the Wails v3 window and event APIs. It is the only code that touches native windows.
type wailsHost struct {
	app     *application.App
	windows *shell.WindowManager // set after construction; receives native closes
}

func (h *wailsHost) OpenWindow(spec shell.WindowSpec) error {
	w := h.app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             spec.ID,
		Title:            spec.Title,
		Width:            spec.Width,
		Height:           spec.Height,
		URL:              spec.URL,
		BackgroundColour: background,
	})
	// The OS close button reaches the roster here; an app-side Close lands here too and is a no-op.
	w.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) { h.windows.Closed(spec.ID) })
	return nil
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

func (h *wailsHost) Emit(event string, data any) { h.app.Event.Emit(event, data) }
