//go:build cef && !windows

package cefhost

/*
#cgo darwin CFLAGS: -mmacosx-version-min=13.0
#cgo darwin LDFLAGS: -framework Cocoa -framework AppKit -ldl -mmacosx-version-min=13.0
#cgo linux LDFLAGS: -ldl -lpthread
#cgo windows LDFLAGS: -lole32 -luuid -lws2_32 -luser32 -lshell32 -ldwmapi -lgdi32
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"fmt"
	"log"
	"os"
	"runtime"
	"sync"
	"unsafe"
)

func init() {
	runtime.LockOSThread()
}

var (
	activeMu   sync.RWMutex
	activeHost *Host
)

func currentCallbacks() Callbacks {
	activeMu.RLock()
	h := activeHost
	activeMu.RUnlock()
	if h == nil {
		return Callbacks{}
	}
	h.cbMu.RLock()
	cb := h.cb
	h.cbMu.RUnlock()
	return cb
}

// Host owns the CEF runtime bridge and dispatches window and embedded-tab operations to TID_UI.
type Host struct {
	cbMu sync.RWMutex
	cb   Callbacks
}

// New creates a new CEF Host instance.
func New(cb Callbacks) *Host {
	h := &Host{cb: cb}
	activeMu.Lock()
	activeHost = h
	activeMu.Unlock()
	return h
}

// IsAvailable reports whether the CEF runtime bridge was compiled in.
func IsAvailable() bool { return true }

// SetCallbacks replaces the active callback handlers atomically.
func (h *Host) SetCallbacks(cb Callbacks) {
	h.cbMu.Lock()
	h.cb = cb
	h.cbMu.Unlock()
}

// Run loads CEF, initializes the desktop host, opens the main window, and runs the message loop
// until Quit is called. It MUST be called on the main OS thread.
func (h *Host) Run(cfg Config) error {
	runtime.LockOSThread()
	activeMu.Lock()
	activeHost = h
	activeMu.Unlock()

	cAppName := C.CString(cfg.AppName)
	cFWPath := C.CString(cfg.CEFFrameworkPath)
	cFWDir := C.CString(cfg.FrameworkDirPath)
	cBundle := C.CString(cfg.MainBundlePath)
	cSubproc := C.CString(cfg.SubprocessPath)
	cCache := C.CString(cfg.RootCachePath)
	cURL := C.CString(cfg.MainURL)
	cTitle := C.CString(cfg.MainTitle)
	defer C.free(unsafe.Pointer(cAppName))
	defer C.free(unsafe.Pointer(cFWPath))
	defer C.free(unsafe.Pointer(cFWDir))
	defer C.free(unsafe.Pointer(cBundle))
	defer C.free(unsafe.Pointer(cSubproc))
	defer C.free(unsafe.Pointer(cCache))
	defer C.free(unsafe.Pointer(cURL))
	defer C.free(unsafe.Pointer(cTitle))

	ccfg := C.cefhost_config_t{
		app_name:           cAppName,
		cef_framework_path: cFWPath,
		framework_dir_path: cFWDir,
		main_bundle_path:   cBundle,
		subprocess_path:    cSubproc,
		root_cache_path:    cCache,
		main_url:           cURL,
		main_title:         cTitle,
		main_width:         1280,
		main_height:        800,
		main_min_width:     C.int(cfg.MainMinWidth),
		main_min_height:    C.int(cfg.MainMinHeight),
		shell_rpc_port:     C.int(cfg.ShellRPCPort),
		background_color:   C.uint32_t(cfg.BackgroundColor),
	}
	if cfg.Frameless {
		ccfg.frameless = 1
	}
	if cfg.MainBounds != nil {
		ccfg.main_x = C.int(cfg.MainBounds.X)
		ccfg.main_y = C.int(cfg.MainBounds.Y)
		if cfg.MainBounds.Width > 0 {
			ccfg.main_width = C.int(cfg.MainBounds.Width)
		}
		if cfg.MainBounds.Height > 0 {
			ccfg.main_height = C.int(cfg.MainBounds.Height)
		}
		if cfg.MainBounds.X != 0 || cfg.MainBounds.Y != 0 {
			ccfg.main_has_pos = 1
		}
	}

	args := os.Args
	if len(args) > 0 {
		ptrSize := unsafe.Sizeof((*C.char)(nil))
		rawArgv := C.malloc(C.size_t(len(args)) * C.size_t(ptrSize))
		if rawArgv != nil {
			defer C.free(rawArgv)
			cArgv := unsafe.Slice((**C.char)(rawArgv), len(args))
			for i, a := range args {
				cs := C.CString(a)
				cArgv[i] = cs
				defer C.free(unsafe.Pointer(cs))
			}
			ccfg.argc = C.int(len(args))
			ccfg.argv = (**C.char)(rawArgv)
		}
	}

	rc := int(C.cefhost_run(&ccfg))
	if rc != 0 {
		return fmt.Errorf("cefhost exited with code %d", rc)
	}
	return nil
}

// Quit initiates graceful CEF shutdown and exits the message loop.
func (h *Host) Quit() {
	C.cefhost_quit()
}

// OpenWindow creates a top-level shell window on TID_UI.
func (h *Host) OpenWindow(id, title, url string, bounds Rect, minW, minH int, hasPos bool) error {
	cID := C.CString(id)
	cTitle := C.CString(title)
	cURL := C.CString(url)
	defer C.free(unsafe.Pointer(cID))
	defer C.free(unsafe.Pointer(cTitle))
	defer C.free(unsafe.Pointer(cURL))
	hp := C.int(0)
	if hasPos {
		hp = 1
	}
	if C.cefhost_open_window(cID, cTitle, cURL,
		C.int(bounds.X), C.int(bounds.Y), C.int(bounds.Width), C.int(bounds.Height),
		C.int(minW), C.int(minH), hp) != 0 {
		return fmt.Errorf("failed to open window %q", id)
	}
	return nil
}

// CloseWindow closes the window with id on TID_UI.
func (h *Host) CloseWindow(id string) error {
	cID := C.CString(id)
	defer C.free(unsafe.Pointer(cID))
	if C.cefhost_close_window(cID) != 0 {
		return fmt.Errorf("failed to close window %q", id)
	}
	return nil
}

// FocusWindow activates and raises the window with id on TID_UI.
func (h *Host) FocusWindow(id string) error {
	cID := C.CString(id)
	defer C.free(unsafe.Pointer(cID))
	if C.cefhost_focus_window(cID) != 0 {
		return fmt.Errorf("failed to focus window %q", id)
	}
	return nil
}

// SetWindowTitle updates the native window title on TID_UI.
func (h *Host) SetWindowTitle(id, title string) error {
	cID := C.CString(id)
	cTitle := C.CString(title)
	defer C.free(unsafe.Pointer(cID))
	defer C.free(unsafe.Pointer(cTitle))
	if C.cefhost_set_window_title(cID, cTitle) != 0 {
		return fmt.Errorf("failed to set title for window %q", id)
	}
	return nil
}

// MinimizeWindow minimizes the native window on TID_UI.
func (h *Host) MinimizeWindow(id string) error {
	cID := C.CString(id)
	defer C.free(unsafe.Pointer(cID))
	if C.cefhost_minimize_window(cID) != 0 {
		return fmt.Errorf("failed to minimize window %q", id)
	}
	return nil
}

// ToggleMaximizeWindow toggles maximized state on TID_UI.
func (h *Host) ToggleMaximizeWindow(id string) error {
	cID := C.CString(id)
	defer C.free(unsafe.Pointer(cID))
	if C.cefhost_toggle_maximize_window(cID) != 0 {
		return fmt.Errorf("failed to toggle maximize for window %q", id)
	}
	return nil
}

// SetWindowBounds repositions and/or resizes the window on TID_UI.
func (h *Host) SetWindowBounds(id string, bounds Rect, hasPos bool) error {
	cID := C.CString(id)
	defer C.free(unsafe.Pointer(cID))
	hp := C.int(0)
	if hasPos {
		hp = 1
	}
	if C.cefhost_set_window_bounds(cID, C.int(bounds.X), C.int(bounds.Y),
		C.int(bounds.Width), C.int(bounds.Height), hp) != 0 {
		return fmt.Errorf("failed to set bounds for window %q", id)
	}
	return nil
}

// GetDisplays returns all connected displays' work areas in DIP coordinates.
func (h *Host) GetDisplays() []Display {
	const maxDisplays = 16
	var raw [maxDisplays]C.cefhost_display_t
	n := int(C.cefhost_get_displays(&raw[0], maxDisplays))
	if n <= 0 {
		return nil
	}
	out := make([]Display, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, Display{
			ID:      int64(raw[i].id),
			X:       int(raw[i].x),
			Y:       int(raw[i].y),
			Width:   int(raw[i].width),
			Height:  int(raw[i].height),
			Primary: raw[i].is_primary != 0,
		})
	}
	return out
}

// SetAllZoom applies a linear zoom scale across all open shell windows.
func (h *Host) SetAllZoom(scale float64) {
	C.cefhost_set_all_zoom(C.double(ZoomScaleToLevel(scale)))
}

// ExecJS executes JavaScript in the main frame of windowID.
func (h *Host) ExecJS(windowID, script string) error {
	cID := C.CString(windowID)
	cScript := C.CString(script)
	defer C.free(unsafe.Pointer(cID))
	defer C.free(unsafe.Pointer(cScript))
	if C.cefhost_exec_js(cID, cScript) != 0 {
		return fmt.Errorf("failed to execute JS in window %q", windowID)
	}
	return nil
}

// PickFolder opens the native OS folder chooser and returns the selected directory path.
func (h *Host) PickFolder(title string) (string, error) {
	cTitle := C.CString(title)
	defer C.free(unsafe.Pointer(cTitle))
	res := C.cefhost_pick_folder(cTitle)
	if res == nil {
		return "", nil
	}
	defer C.free(unsafe.Pointer(res))
	return C.GoString(res), nil
}

// CreateEmbeddedTab attaches an isolated Chromium BrowserView overlay inside windowID.
func (h *Host) CreateEmbeddedTab(tabID, windowID, cachePath, initialURL string, x, y, w, hgt int, visible bool) error {
	cTab := C.CString(tabID)
	cWin := C.CString(windowID)
	cCache := C.CString(cachePath)
	cURL := C.CString(initialURL)
	defer C.free(unsafe.Pointer(cTab))
	defer C.free(unsafe.Pointer(cWin))
	defer C.free(unsafe.Pointer(cCache))
	defer C.free(unsafe.Pointer(cURL))
	vis := C.int(0)
	if visible {
		vis = 1
	}
	if C.cefhost_create_embedded_tab(cTab, cWin, cCache, cURL,
		C.int(x), C.int(y), C.int(w), C.int(hgt), vis) != 0 {
		return fmt.Errorf("failed to create embedded tab %q", tabID)
	}
	return nil
}

// SyncEmbeddedBounds updates an embedded tab overlay's DIP bounds and visibility.
func (h *Host) SyncEmbeddedBounds(tabID, windowID string, x, y, w, hgt int, visible bool) error {
	cTab := C.CString(tabID)
	cWin := C.CString(windowID)
	defer C.free(unsafe.Pointer(cTab))
	defer C.free(unsafe.Pointer(cWin))
	vis := C.int(0)
	if visible {
		vis = 1
	}
	if C.cefhost_sync_embedded_bounds(cTab, cWin, C.int(x), C.int(y), C.int(w), C.int(hgt), vis) != 0 {
		return fmt.Errorf("failed to sync bounds for embedded tab %q", tabID)
	}
	return nil
}

// CloseEmbeddedTab destroys the overlay and closes the embedded Chromium browser.
func (h *Host) CloseEmbeddedTab(tabID string) error {
	cTab := C.CString(tabID)
	defer C.free(unsafe.Pointer(cTab))
	if C.cefhost_close_embedded_tab(cTab) != 0 {
		return fmt.Errorf("failed to close embedded tab %q", tabID)
	}
	return nil
}

// FocusEmbeddedTab shows and focuses the embedded Chromium browser.
func (h *Host) FocusEmbeddedTab(tabID string) error {
	cTab := C.CString(tabID)
	defer C.free(unsafe.Pointer(cTab))
	if C.cefhost_focus_embedded_tab(cTab) != 0 {
		return fmt.Errorf("failed to focus embedded tab %q", tabID)
	}
	return nil
}

// ToggleDevTools opens or closes DevTools for the embedded tab.
func (h *Host) ToggleDevTools(tabID string) error {
	cTab := C.CString(tabID)
	defer C.free(unsafe.Pointer(cTab))
	if C.cefhost_toggle_devtools(cTab) != 0 {
		return fmt.Errorf("failed to toggle devtools for tab %q", tabID)
	}
	return nil
}

// SendDevToolsMessage sends a raw UTF-8 CDP JSON message to the embedded browser on TID_UI.
func (h *Host) SendDevToolsMessage(tabID string, rawJSON []byte) error {
	if len(rawJSON) == 0 {
		return nil
	}
	cTab := C.CString(tabID)
	defer C.free(unsafe.Pointer(cTab))
	if C.cefhost_send_devtools_message(cTab, unsafe.Pointer(&rawJSON[0]), C.size_t(len(rawJSON))) != 0 {
		return fmt.Errorf("failed to send CDP message to tab %q", tabID)
	}
	return nil
}

//export goCEFOnStarted
func goCEFOnStarted() {
	cb := currentCallbacks()
	if cb.OnStarted != nil {
		go cb.OnStarted()
	}
}

//export goCEFOnWindowClosing
func goCEFOnWindowClosing(windowID *C.char) {
	id := C.GoString(windowID)
	cb := currentCallbacks()
	if cb.OnWindowClosing != nil {
		go cb.OnWindowClosing(id)
	}
}

//export goCEFOnWindowBoundsChanged
func goCEFOnWindowBoundsChanged(windowID *C.char, x, y, w, h C.int, displayID C.int64_t) {
	id := C.GoString(windowID)
	cb := currentCallbacks()
	if cb.OnWindowBoundsChanged != nil {
		go cb.OnWindowBoundsChanged(id, int(x), int(y), int(w), int(h), int64(displayID))
	}
}

//export goCEFOnDevToolsMessage
func goCEFOnDevToolsMessage(tabID *C.char, data unsafe.Pointer, length C.int) {
	if length <= 0 || data == nil {
		return
	}
	id := C.GoString(tabID)
	payload := C.GoBytes(data, length) // copy synchronously before CEF reuses buffer
	cb := currentCallbacks()
	if cb.OnDevToolsMessage != nil {
		go cb.OnDevToolsMessage(id, payload)
	}
}

//export goCEFOnNavigation
func goCEFOnNavigation(tabID, url, title *C.char) {
	id := C.GoString(tabID)
	u := C.GoString(url)
	t := C.GoString(title)
	cb := currentCallbacks()
	if cb.OnNavigation != nil {
		go cb.OnNavigation(id, u, t)
	}
}

//export goCEFOnTabClosed
func goCEFOnTabClosed(tabID *C.char) {
	id := C.GoString(tabID)
	cb := currentCallbacks()
	if cb.OnTabClosed != nil {
		go cb.OnTabClosed(id)
	}
}

//export goCEFOnBeforeResourceLoad
func goCEFOnBeforeResourceLoad(tabID, url, method *C.char, isNav C.int) C.int {
	cb := currentCallbacks()
	if cb.OnBeforeResourceLoad == nil {
		return 0
	}
	// MUST return synchronously on TID_IO without touching TID_UI.
	if cb.OnBeforeResourceLoad(C.GoString(tabID), C.GoString(url), C.GoString(method), isNav != 0) {
		return 1
	}
	return 0
}

//export goCEFLog
func goCEFLog(msg *C.char) {
	text := C.GoString(msg)
	cb := currentCallbacks()
	if cb.OnLog != nil {
		cb.OnLog(text)
		return
	}
	log.Printf("apexcode: %s", text)
}
