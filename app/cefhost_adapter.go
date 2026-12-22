package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"apex/app/internal/browser"
	"apex/app/internal/cefhost"
	"apex/app/internal/rpcserver"
	"apex/app/internal/shell"
)

// cefShellHost adapts cefhost.Host + rpcserver.Server to shell.Host, shell.WindowController,
// shell.ZoomController, shell.FolderPicker, shell.JSExecutor, and browser.CEFBackend.
type cefShellHost struct {
	cef           *cefhost.Host
	rpc           *rpcserver.Server
	windows       *shell.WindowManager // set after construction
	rootCachePath string

	zoomMu sync.Mutex
	zoom   float64

	cbMu    sync.RWMutex
	browser browser.CEFCallbacks
}

func newCEFShellHost(rpc *rpcserver.Server, rootCachePath string) *cefShellHost {
	h := &cefShellHost{
		rpc:           rpc,
		rootCachePath: rootCachePath,
		zoom:          shell.DefaultUIScale,
	}
	h.cef = cefhost.New(cefhost.Callbacks{
		OnWindowClosing:       h.onWindowClosing,
		OnWindowBoundsChanged: h.onWindowBoundsChanged,
		OnDevToolsMessage:     h.onDevToolsMessage,
		OnNavigation:          h.onNavigation,
		OnTabClosed:           h.onTabClosed,
		OnBeforeResourceLoad:  h.onBeforeResourceLoad,
	})
	return h
}

func (h *cefShellHost) SetOnStarted(fn func()) {
	cb := cefhost.Callbacks{
		OnStarted:             fn,
		OnWindowClosing:       h.onWindowClosing,
		OnWindowBoundsChanged: h.onWindowBoundsChanged,
		OnDevToolsMessage:     h.onDevToolsMessage,
		OnNavigation:          h.onNavigation,
		OnTabClosed:           h.onTabClosed,
		OnBeforeResourceLoad:  h.onBeforeResourceLoad,
	}
	h.cef.SetCallbacks(cb)
}

func (h *cefShellHost) Run(cfg cefhost.Config) error {
	return h.cef.Run(cfg)
}

// --- shell.Host ---

func (h *cefShellHost) screens() []shell.ScreenArea {
	displays := h.cef.GetDisplays()
	if len(displays) == 0 {
		return nil
	}
	out := make([]shell.ScreenArea, 0, len(displays))
	for _, d := range displays {
		out = append(out, shell.ScreenArea{
			ID:       fmt.Sprintf("%d", d.ID),
			WorkArea: shell.Rect{X: d.X, Y: d.Y, Width: d.Width, Height: d.Height},
			Primary:  d.Primary,
		})
	}
	return out
}

func (h *cefShellHost) screenByID(id string) (shell.ScreenArea, bool) {
	for _, s := range h.screens() {
		if s.ID == id {
			return s, true
		}
	}
	return shell.ScreenArea{}, false
}

func (h *cefShellHost) OpenWindow(spec shell.WindowSpec) error {
	screens := h.screens()
	p := shell.FitBounds(spec.Bounds, screens, spec.Width, spec.Height, spec.MinWidth, spec.MinHeight)
	bounds := cefhost.Rect{Width: p.Width, Height: p.Height}
	hasPos := false
	if !p.Centered {
		if s, ok := h.screenByID(p.ScreenID); ok {
			bounds.X = s.WorkArea.X + p.X
			bounds.Y = s.WorkArea.Y + p.Y
			hasPos = true
		}
	}
	targetURL := h.rpc.URL() + spec.URL
	return h.cef.OpenWindow(spec.ID, spec.Title, targetURL, bounds, spec.MinWidth, spec.MinHeight, hasPos)
}

func (h *cefShellHost) RestoreMainBounds(saved *shell.Bounds, defW, defH, minW, minH int) {
	if saved == nil {
		return
	}
	p := shell.FitBounds(saved, h.screens(), defW, defH, minW, minH)
	bounds := cefhost.Rect{Width: p.Width, Height: p.Height}
	hasPos := false
	if !p.Centered {
		if s, ok := h.screenByID(p.ScreenID); ok {
			bounds.X = s.WorkArea.X + p.X
			bounds.Y = s.WorkArea.Y + p.Y
			hasPos = true
		}
	}
	_ = h.cef.SetWindowBounds(shell.MainID, bounds, hasPos)
}

func (h *cefShellHost) CloseWindow(id string) error {
	return h.cef.CloseWindow(id)
}

func (h *cefShellHost) FocusWindow(id string) error {
	return h.cef.FocusWindow(id)
}

func (h *cefShellHost) SetWindowTitle(id, title string) error {
	return h.cef.SetWindowTitle(id, title)
}

func (h *cefShellHost) MinimizeWindow(id string) error {
	return h.cef.MinimizeWindow(id)
}

func (h *cefShellHost) ToggleMaximizeWindow(id string) error {
	return h.cef.ToggleMaximizeWindow(id)
}

func (h *cefShellHost) SetZoomValue(scale float64) {
	if scale < shell.MinUIScale || scale > shell.MaxUIScale {
		scale = shell.DefaultUIScale
	}
	h.zoomMu.Lock()
	h.zoom = scale
	h.zoomMu.Unlock()
}

func (h *cefShellHost) SetAllZoom(scale float64) {
	h.SetZoomValue(scale)
	h.zoomMu.Lock()
	z := h.zoom
	h.zoomMu.Unlock()
	h.cef.SetAllZoom(z)
}

func (h *cefShellHost) Emit(event string, data any) {
	if h.rpc != nil {
		h.rpc.Emit(event, data)
	}
}

func (h *cefShellHost) ExecJS(windowID, script string) error {
	if windowID == "" {
		windowID = shell.MainID
	}
	return h.cef.ExecJS(windowID, script)
}

func (h *cefShellHost) PickFolder(title string) (string, error) {
	return h.cef.PickFolder(title)
}

func (h *cefShellHost) Quit() {
	if h.windows != nil {
		h.windows.Shutdown()
	}
	h.cef.Quit()
}

// --- Window callbacks ---

func (h *cefShellHost) onWindowClosing(windowID string) {
	if h.windows == nil {
		return
	}
	if windowID == shell.MainID || windowID == "" {
		h.windows.Shutdown()
		h.cef.Quit()
		return
	}
	h.windows.Closed(windowID)
}

func (h *cefShellHost) onWindowBoundsChanged(windowID string, x, y, w, hgt int, displayID int64) {
	if h.windows == nil {
		return
	}
	if windowID == "" {
		windowID = shell.MainID
	}
	s, ok := h.screenByID(fmt.Sprintf("%d", displayID))
	if !ok {
		screens := h.screens()
		if len(screens) == 0 {
			return
		}
		s = screens[0]
	}
	h.windows.BoundsChanged(windowID, shell.RelativeBounds(shell.Rect{X: x, Y: y, Width: w, Height: hgt}, s))
}

// --- browser.CEFBackend ---

func (h *cefShellHost) SetCallbacks(cb browser.CEFCallbacks) {
	h.cbMu.Lock()
	h.browser = cb
	h.cbMu.Unlock()
}

func (h *cefShellHost) CreateEmbeddedTab(_ context.Context, tabID, windowID, profile, initialURL string, bounds browser.EmbeddedBounds) error {
	if windowID == "" {
		windowID = shell.MainID
	}
	cachePath := ""
	if profile == "workspace" && h.rootCachePath != "" {
		// CEF Chrome-runtime requires per-profile cache_path to be a direct child of root_cache_path.
		cachePath = filepath.Join(h.rootCachePath, "workspace-profile")
		if err := os.MkdirAll(cachePath, 0700); err != nil {
			return fmt.Errorf("create workspace cef profile dir: %w", err)
		}
		if resolved, err := filepath.EvalSymlinks(cachePath); err == nil && resolved != "" {
			cachePath = resolved
		}
	}
	return h.cef.CreateEmbeddedTab(tabID, windowID, cachePath, initialURL,
		bounds.X, bounds.Y, bounds.Width, bounds.Height, bounds.Visible)
}

func (h *cefShellHost) SyncEmbeddedBounds(tabID, windowID string, bounds browser.EmbeddedBounds) error {
	if windowID == "" {
		windowID = shell.MainID
	}
	return h.cef.SyncEmbeddedBounds(tabID, windowID,
		bounds.X, bounds.Y, bounds.Width, bounds.Height, bounds.Visible)
}

func (h *cefShellHost) CloseEmbeddedTab(_ context.Context, tabID string) error {
	return h.cef.CloseEmbeddedTab(tabID)
}

func (h *cefShellHost) FocusEmbeddedTab(tabID string) error {
	return h.cef.FocusEmbeddedTab(tabID)
}

func (h *cefShellHost) ToggleDevTools(tabID string) error {
	return h.cef.ToggleDevTools(tabID)
}

func (h *cefShellHost) SendDevToolsMessage(tabID string, rawJSON []byte) error {
	return h.cef.SendDevToolsMessage(tabID, rawJSON)
}

func (h *cefShellHost) onDevToolsMessage(tabID string, rawJSON []byte) {
	h.cbMu.RLock()
	fn := h.browser.OnDevToolsMessage
	h.cbMu.RUnlock()
	if fn != nil {
		fn(tabID, rawJSON)
	}
}

func (h *cefShellHost) onNavigation(tabID, rawURL, title string) {
	h.cbMu.RLock()
	fn := h.browser.OnNavigation
	h.cbMu.RUnlock()
	if fn != nil {
		fn(tabID, rawURL, title)
	}
}

func (h *cefShellHost) onTabClosed(tabID string) {
	h.cbMu.RLock()
	fn := h.browser.OnTabClosed
	h.cbMu.RUnlock()
	if fn != nil {
		fn(tabID)
	}
}

func (h *cefShellHost) onBeforeResourceLoad(tabID, rawURL, method string, isNavigation bool) bool {
	h.cbMu.RLock()
	fn := h.browser.OnBeforeResourceLoad
	h.cbMu.RUnlock()
	if fn == nil {
		return false
	}
	blocked, _ := fn(tabID, rawURL, method, isNavigation)
	return blocked
}
