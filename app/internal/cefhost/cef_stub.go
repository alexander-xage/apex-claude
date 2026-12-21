//go:build !cef

package cefhost

import "errors"

var errUnavailable = errors.New("cefhost: built without -tags cef")

// Host is a pure-Go stub compiled when -tags cef is not set.
type Host struct {
	cb Callbacks
}

// New creates a stub Host instance.
func New(cb Callbacks) *Host { return &Host{cb: cb} }

// IsAvailable reports whether the CEF runtime bridge was compiled in.
func IsAvailable() bool { return false }

// SetCallbacks stores callbacks on the stub Host.
func (h *Host) SetCallbacks(cb Callbacks) { h.cb = cb }

// Run returns an error indicating the binary was built without -tags cef.
func (h *Host) Run(cfg Config) error { return errUnavailable }

// Quit is a no-op on the stub Host.
func (h *Host) Quit() {}

// OpenWindow returns errUnavailable on the stub Host.
func (h *Host) OpenWindow(id, title, url string, bounds Rect, minW, minH int, hasPos bool) error {
	return errUnavailable
}

// CloseWindow returns errUnavailable on the stub Host.
func (h *Host) CloseWindow(id string) error { return errUnavailable }

// FocusWindow returns errUnavailable on the stub Host.
func (h *Host) FocusWindow(id string) error { return errUnavailable }

// SetWindowTitle returns errUnavailable on the stub Host.
func (h *Host) SetWindowTitle(id, title string) error { return errUnavailable }

// MinimizeWindow returns errUnavailable on the stub Host.
func (h *Host) MinimizeWindow(id string) error { return errUnavailable }

// ToggleMaximizeWindow returns errUnavailable on the stub Host.
func (h *Host) ToggleMaximizeWindow(id string) error { return errUnavailable }

// SetWindowBounds returns errUnavailable on the stub Host.
func (h *Host) SetWindowBounds(id string, bounds Rect, hasPos bool) error { return errUnavailable }

// GetDisplays returns nil on the stub Host.
func (h *Host) GetDisplays() []Display { return nil }

// SetAllZoom is a no-op on the stub Host.
func (h *Host) SetAllZoom(scale float64) {}

// ExecJS returns errUnavailable on the stub Host.
func (h *Host) ExecJS(windowID, script string) error { return errUnavailable }

// PickFolder returns errUnavailable on the stub Host.
func (h *Host) PickFolder(title string) (string, error) { return "", errUnavailable }

// CreateEmbeddedTab returns errUnavailable on the stub Host.
func (h *Host) CreateEmbeddedTab(tabID, windowID, cachePath, initialURL string, x, y, w, hgt int, visible bool) error {
	return errUnavailable
}

// SyncEmbeddedBounds returns errUnavailable on the stub Host.
func (h *Host) SyncEmbeddedBounds(tabID, windowID string, x, y, w, hgt int, visible bool) error {
	return errUnavailable
}

// CloseEmbeddedTab returns errUnavailable on the stub Host.
func (h *Host) CloseEmbeddedTab(tabID string) error { return errUnavailable }

// FocusEmbeddedTab returns errUnavailable on the stub Host.
func (h *Host) FocusEmbeddedTab(tabID string) error { return errUnavailable }

// ToggleDevTools returns errUnavailable on the stub Host.
func (h *Host) ToggleDevTools(tabID string) error { return errUnavailable }

// SendDevToolsMessage returns errUnavailable on the stub Host.
func (h *Host) SendDevToolsMessage(tabID string, rawJSON []byte) error { return errUnavailable }
