//go:build cef && windows

package cefhost

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

func init() {
	runtime.LockOSThread()
}

const loadWithAlteredSearchPath = 0x00000008

var (
	kernel32DLL     = syscall.NewLazyDLL("kernel32.dll")
	procLoadLibExW  = kernel32DLL.NewProc("LoadLibraryExW")
	procLoadLibW    = kernel32DLL.NewProc("LoadLibraryW")
	activeMu        sync.RWMutex
	activeHost      *Host
	bridgeOnce      sync.Once
	bridgeErr       error
	bridgeDLL       *syscall.DLL
	bridgePath      string
	winCallbacksRef cCefhostCallbacks // package-level root so syscall callbacks are never GC'd

	pSetCallbacks        *syscall.Proc
	pRun                 *syscall.Proc
	pQuit                *syscall.Proc
	pOpenWindow          *syscall.Proc
	pCloseWindow         *syscall.Proc
	pFocusWindow         *syscall.Proc
	pSetWindowTitle      *syscall.Proc
	pMinimizeWindow      *syscall.Proc
	pToggleMaximize      *syscall.Proc
	pSetWindowBounds     *syscall.Proc
	pGetDisplays         *syscall.Proc
	pSetAllZoomPtr       *syscall.Proc
	pExecJS              *syscall.Proc
	pPickFolder          *syscall.Proc
	pFree                *syscall.Proc
	pCreateEmbeddedTab   *syscall.Proc
	pSyncEmbeddedBounds  *syscall.Proc
	pCloseEmbeddedTab    *syscall.Proc
	pFocusEmbeddedTab    *syscall.Proc
	pToggleDevTools      *syscall.Proc
	pSendDevToolsMessage *syscall.Proc
	pIsBlockedShellURL   *syscall.Proc
)

// cCefhostConfig MUST match C struct cefhost_config_t in bridge.h byte-for-byte.
type cCefhostConfig struct {
	appName          *byte
	cefFrameworkPath *byte
	frameworkDirPath *byte
	mainBundlePath   *byte
	subprocessPath   *byte
	rootCachePath    *byte
	mainURL          *byte
	mainTitle        *byte
	mainX            int32
	mainY            int32
	mainWidth        int32
	mainHeight       int32
	mainMinWidth     int32
	mainMinHeight    int32
	mainHasPos       int32
	shellRPCPort     int32
	backgroundColor  uint32
	frameless        int32
	argc             int32
	argv             **byte
}

// cCefhostDisplay MUST match C struct cefhost_display_t in bridge.h byte-for-byte.
type cCefhostDisplay struct {
	id        int64
	x         int32
	y         int32
	width     int32
	height    int32
	isPrimary int32
}

// cCefhostCallbacks MUST match C struct cefhost_callbacks_t in bridge.h byte-for-byte.
type cCefhostCallbacks struct {
	onStarted            uintptr
	onWindowClosing      uintptr
	onWindowBoundsChange uintptr
	onDevToolsMessage    uintptr
	onNavigation         uintptr
	onTabClosed          uintptr
	onBeforeResourceLoad uintptr
	onLog                uintptr
}

func loadDLLPath(path string) (syscall.Handle, error) {
	absPath, err := filepath.Abs(path)
	if err == nil {
		path = absPath
	}
	wpath, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	h, _, callErr := procLoadLibExW.Call(uintptr(unsafe.Pointer(wpath)), 0, loadWithAlteredSearchPath)
	runtime.KeepAlive(wpath)
	if h == 0 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return 0, callErr
		}
		return 0, fmt.Errorf("LoadLibraryExW(%q) failed", path)
	}
	return syscall.Handle(h), nil
}

func loadDLLName(name string) (syscall.Handle, error) {
	wname, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	h, _, callErr := procLoadLibW.Call(uintptr(unsafe.Pointer(wname)))
	runtime.KeepAlive(wname)
	if h == 0 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return 0, callErr
		}
		return 0, fmt.Errorf("LoadLibraryW(%q) failed", name)
	}
	return syscall.Handle(h), nil
}

func loadBridgeDLL() (*syscall.DLL, string, error) {
	var candidates []string
	if exe, err := os.Executable(); err == nil && exe != "" {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(exeDir, "apexcode-cef.dll"))
		if envPath := strings.TrimSpace(os.Getenv("APEXCODE_CEF_DLL")); envPath != "" {
			candidates = append(candidates, envPath)
		}
		candidates = append(candidates, filepath.Join(exeDir, "..", "bin", "apexcode-cef.dll"))
	} else if envPath := strings.TrimSpace(os.Getenv("APEXCODE_CEF_DLL")); envPath != "" {
		candidates = append(candidates, envPath)
	}

	var attempts []string
	for _, cand := range candidates {
		if cand == "" {
			continue
		}
		absCand, err := filepath.Abs(cand)
		if err == nil {
			cand = absCand
		}
		if _, err := os.Stat(cand); err != nil {
			attempts = append(attempts, fmt.Sprintf("%s (not found)", cand))
			continue
		}
		h, err := loadDLLPath(cand)
		if err == nil {
			return &syscall.DLL{Name: cand, Handle: h}, cand, nil
		}
		attempts = append(attempts, fmt.Sprintf("%s (%v)", cand, err))
	}

	if h, err := loadDLLName("apexcode-cef.dll"); err == nil {
		return &syscall.DLL{Name: "apexcode-cef.dll", Handle: h}, "apexcode-cef.dll", nil
	} else {
		attempts = append(attempts, fmt.Sprintf("PATH:apexcode-cef.dll (%v)", err))
	}

	return nil, "", fmt.Errorf("cefhost: failed to load apexcode-cef.dll (tried %s)", strings.Join(attempts, "; "))
}

func ensureBridge() error {
	bridgeOnce.Do(func() {
		dll, path, err := loadBridgeDLL()
		if err != nil {
			bridgeErr = err
			return
		}
		find := func(name string) (*syscall.Proc, error) {
			p, err := dll.FindProc(name)
			if err != nil {
				return nil, fmt.Errorf("cefhost: %s missing symbol %s: %w", path, name, err)
			}
			return p, nil
		}

		syms := []struct {
			name string
			dst  **syscall.Proc
		}{
			{"cefhost_set_callbacks", &pSetCallbacks},
			{"cefhost_run", &pRun},
			{"cefhost_quit", &pQuit},
			{"cefhost_open_window", &pOpenWindow},
			{"cefhost_close_window", &pCloseWindow},
			{"cefhost_focus_window", &pFocusWindow},
			{"cefhost_set_window_title", &pSetWindowTitle},
			{"cefhost_minimize_window", &pMinimizeWindow},
			{"cefhost_toggle_maximize_window", &pToggleMaximize},
			{"cefhost_set_window_bounds", &pSetWindowBounds},
			{"cefhost_get_displays", &pGetDisplays},
			{"cefhost_set_all_zoom_ptr", &pSetAllZoomPtr},
			{"cefhost_exec_js", &pExecJS},
			{"cefhost_pick_folder", &pPickFolder},
			{"cefhost_free", &pFree},
			{"cefhost_create_embedded_tab", &pCreateEmbeddedTab},
			{"cefhost_sync_embedded_bounds", &pSyncEmbeddedBounds},
			{"cefhost_close_embedded_tab", &pCloseEmbeddedTab},
			{"cefhost_focus_embedded_tab", &pFocusEmbeddedTab},
			{"cefhost_toggle_devtools", &pToggleDevTools},
			{"cefhost_send_devtools_message", &pSendDevToolsMessage},
			{"cefhost_is_blocked_shell_url", &pIsBlockedShellURL},
		}
		for _, s := range syms {
			p, err := find(s.name)
			if err != nil {
				bridgeErr = err
				return
			}
			*s.dst = p
		}

		winCallbacksRef = cCefhostCallbacks{
			onStarted:            syscall.NewCallback(cbOnStarted),
			onWindowClosing:      syscall.NewCallback(cbOnWindowClosing),
			onWindowBoundsChange: syscall.NewCallback(cbOnWindowBoundsChanged),
			onDevToolsMessage:    syscall.NewCallback(cbOnDevToolsMessage),
			onNavigation:         syscall.NewCallback(cbOnNavigation),
			onTabClosed:          syscall.NewCallback(cbOnTabClosed),
			onBeforeResourceLoad: syscall.NewCallback(cbOnBeforeResourceLoad),
			onLog:                syscall.NewCallback(cbOnLog),
		}
		_, _, _ = pSetCallbacks.Call(uintptr(unsafe.Pointer(&winCallbacksRef)))
		bridgeDLL = dll
		bridgePath = path
	})
	return bridgeErr
}

// cPtr interprets a non-Go C pointer received over the Windows DLL boundary.
func cPtr(u uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&u))
}

func cStringBytes(s string) []byte {
	b := make([]byte, len(s)+1)
	copy(b, s)
	return b
}

func cStrPtr(b []byte) uintptr {
	return uintptr(unsafe.Pointer(&b[0]))
}

func cInt(v int) uintptr {
	return uintptr(uint32(int32(v)))
}

func cBool(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}

func goStringFromPtr(ptr uintptr) string {
	if ptr == 0 {
		return ""
	}
	base := cPtr(ptr)
	n := 0
	for *(*byte)(unsafe.Add(base, n)) != 0 {
		n++
	}
	if n == 0 {
		return ""
	}
	return string(unsafe.Slice((*byte)(base), n))
}

func goBytesFromPtr(ptr uintptr, length int) []byte {
	if ptr == 0 || length <= 0 {
		return nil
	}
	src := unsafe.Slice((*byte)(cPtr(ptr)), length)
	out := make([]byte, length)
	copy(out, src)
	return out
}

func isBlockedShellURL(rawURL string, shellRPCPort int) (bool, error) {
	if err := ensureBridge(); err != nil {
		return false, err
	}
	cURL := cStringBytes(rawURL)
	r1, _, _ := pIsBlockedShellURL.Call(cStrPtr(cURL), cInt(shellRPCPort))
	runtime.KeepAlive(cURL)
	return int32(r1) != 0, nil
}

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

// Run loads apexcode-cef.dll + CEF, initializes the desktop host, opens the main window, and
// runs the message loop until Quit is called. It MUST be called on the main OS thread.
func (h *Host) Run(cfg Config) error {
	runtime.LockOSThread()
	if err := ensureBridge(); err != nil {
		return err
	}
	activeMu.Lock()
	activeHost = h
	activeMu.Unlock()

	cAppName := cStringBytes(cfg.AppName)
	cFWPath := cStringBytes(cfg.CEFFrameworkPath)
	cFWDir := cStringBytes(cfg.FrameworkDirPath)
	cBundle := cStringBytes(cfg.MainBundlePath)
	cSubproc := cStringBytes(cfg.SubprocessPath)
	cCache := cStringBytes(cfg.RootCachePath)
	cURL := cStringBytes(cfg.MainURL)
	cTitle := cStringBytes(cfg.MainTitle)

	ccfg := cCefhostConfig{
		appName:          &cAppName[0],
		cefFrameworkPath: &cFWPath[0],
		frameworkDirPath: &cFWDir[0],
		mainBundlePath:   &cBundle[0],
		subprocessPath:   &cSubproc[0],
		rootCachePath:    &cCache[0],
		mainURL:          &cURL[0],
		mainTitle:        &cTitle[0],
		mainWidth:        1280,
		mainHeight:       800,
		mainMinWidth:     int32(cfg.MainMinWidth),
		mainMinHeight:    int32(cfg.MainMinHeight),
		shellRPCPort:     int32(cfg.ShellRPCPort),
		backgroundColor:  cfg.BackgroundColor,
	}
	if cfg.Frameless {
		ccfg.frameless = 1
	}
	if cfg.MainBounds != nil {
		ccfg.mainX = int32(cfg.MainBounds.X)
		ccfg.mainY = int32(cfg.MainBounds.Y)
		if cfg.MainBounds.Width > 0 {
			ccfg.mainWidth = int32(cfg.MainBounds.Width)
		}
		if cfg.MainBounds.Height > 0 {
			ccfg.mainHeight = int32(cfg.MainBounds.Height)
		}
		if cfg.MainBounds.X != 0 || cfg.MainBounds.Y != 0 {
			ccfg.mainHasPos = 1
		}
	}

	r1, _, _ := pRun.Call(uintptr(unsafe.Pointer(&ccfg)))
	runtime.KeepAlive(cAppName)
	runtime.KeepAlive(cFWPath)
	runtime.KeepAlive(cFWDir)
	runtime.KeepAlive(cBundle)
	runtime.KeepAlive(cSubproc)
	runtime.KeepAlive(cCache)
	runtime.KeepAlive(cURL)
	runtime.KeepAlive(cTitle)
	runtime.KeepAlive(&ccfg)

	if rc := int(int32(r1)); rc != 0 {
		return fmt.Errorf("cefhost exited with code %d", rc)
	}
	return nil
}

// Quit initiates graceful CEF shutdown and exits the message loop.
func (h *Host) Quit() {
	if bridgeDLL == nil || pQuit == nil {
		return
	}
	_, _, _ = pQuit.Call()
}

// OpenWindow creates a top-level shell window on TID_UI.
func (h *Host) OpenWindow(id, title, url string, bounds Rect, minW, minH int, hasPos bool) error {
	if err := ensureBridge(); err != nil {
		return err
	}
	cID := cStringBytes(id)
	cTitle := cStringBytes(title)
	cURL := cStringBytes(url)
	r1, _, _ := pOpenWindow.Call(
		cStrPtr(cID), cStrPtr(cTitle), cStrPtr(cURL),
		cInt(bounds.X), cInt(bounds.Y), cInt(bounds.Width), cInt(bounds.Height),
		cInt(minW), cInt(minH), cBool(hasPos),
	)
	runtime.KeepAlive(cID)
	runtime.KeepAlive(cTitle)
	runtime.KeepAlive(cURL)
	if int32(r1) != 0 {
		return fmt.Errorf("failed to open window %q", id)
	}
	return nil
}

// CloseWindow closes the window with id on TID_UI.
func (h *Host) CloseWindow(id string) error {
	if err := ensureBridge(); err != nil {
		return err
	}
	cID := cStringBytes(id)
	r1, _, _ := pCloseWindow.Call(cStrPtr(cID))
	runtime.KeepAlive(cID)
	if int32(r1) != 0 {
		return fmt.Errorf("failed to close window %q", id)
	}
	return nil
}

// FocusWindow activates and raises the window with id on TID_UI.
func (h *Host) FocusWindow(id string) error {
	if err := ensureBridge(); err != nil {
		return err
	}
	cID := cStringBytes(id)
	r1, _, _ := pFocusWindow.Call(cStrPtr(cID))
	runtime.KeepAlive(cID)
	if int32(r1) != 0 {
		return fmt.Errorf("failed to focus window %q", id)
	}
	return nil
}

// SetWindowTitle updates the native window title on TID_UI.
func (h *Host) SetWindowTitle(id, title string) error {
	if err := ensureBridge(); err != nil {
		return err
	}
	cID := cStringBytes(id)
	cTitle := cStringBytes(title)
	r1, _, _ := pSetWindowTitle.Call(cStrPtr(cID), cStrPtr(cTitle))
	runtime.KeepAlive(cID)
	runtime.KeepAlive(cTitle)
	if int32(r1) != 0 {
		return fmt.Errorf("failed to set title for window %q", id)
	}
	return nil
}

// MinimizeWindow minimizes the native window on TID_UI.
func (h *Host) MinimizeWindow(id string) error {
	if err := ensureBridge(); err != nil {
		return err
	}
	cID := cStringBytes(id)
	r1, _, _ := pMinimizeWindow.Call(cStrPtr(cID))
	runtime.KeepAlive(cID)
	if int32(r1) != 0 {
		return fmt.Errorf("failed to minimize window %q", id)
	}
	return nil
}

// ToggleMaximizeWindow toggles maximized state on TID_UI.
func (h *Host) ToggleMaximizeWindow(id string) error {
	if err := ensureBridge(); err != nil {
		return err
	}
	cID := cStringBytes(id)
	r1, _, _ := pToggleMaximize.Call(cStrPtr(cID))
	runtime.KeepAlive(cID)
	if int32(r1) != 0 {
		return fmt.Errorf("failed to toggle maximize for window %q", id)
	}
	return nil
}

// SetWindowBounds repositions and/or resizes the window on TID_UI.
func (h *Host) SetWindowBounds(id string, bounds Rect, hasPos bool) error {
	if err := ensureBridge(); err != nil {
		return err
	}
	cID := cStringBytes(id)
	r1, _, _ := pSetWindowBounds.Call(
		cStrPtr(cID),
		cInt(bounds.X), cInt(bounds.Y), cInt(bounds.Width), cInt(bounds.Height),
		cBool(hasPos),
	)
	runtime.KeepAlive(cID)
	if int32(r1) != 0 {
		return fmt.Errorf("failed to set bounds for window %q", id)
	}
	return nil
}

// GetDisplays returns all connected displays' work areas in DIP coordinates.
func (h *Host) GetDisplays() []Display {
	if err := ensureBridge(); err != nil {
		return nil
	}
	const maxDisplays = 16
	var raw [maxDisplays]cCefhostDisplay
	r1, _, _ := pGetDisplays.Call(uintptr(unsafe.Pointer(&raw[0])), maxDisplays)
	runtime.KeepAlive(&raw)
	n := int(int32(r1))
	if n <= 0 {
		return nil
	}
	if n > maxDisplays {
		n = maxDisplays
	}
	out := make([]Display, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, Display{
			ID:      raw[i].id,
			X:       int(raw[i].x),
			Y:       int(raw[i].y),
			Width:   int(raw[i].width),
			Height:  int(raw[i].height),
			Primary: raw[i].isPrimary != 0,
		})
	}
	return out
}

// SetAllZoom applies a linear zoom scale across all open shell windows.
func (h *Host) SetAllZoom(scale float64) {
	if err := ensureBridge(); err != nil {
		return
	}
	z := ZoomScaleToLevel(scale)
	_, _, _ = pSetAllZoomPtr.Call(uintptr(unsafe.Pointer(&z)))
	runtime.KeepAlive(&z)
}

// ExecJS executes JavaScript in the main frame of windowID.
func (h *Host) ExecJS(windowID, script string) error {
	if err := ensureBridge(); err != nil {
		return err
	}
	cID := cStringBytes(windowID)
	cScript := cStringBytes(script)
	r1, _, _ := pExecJS.Call(cStrPtr(cID), cStrPtr(cScript))
	runtime.KeepAlive(cID)
	runtime.KeepAlive(cScript)
	if int32(r1) != 0 {
		return fmt.Errorf("failed to execute JS in window %q", windowID)
	}
	return nil
}

// PickFolder opens the native OS folder chooser and returns the selected directory path.
func (h *Host) PickFolder(title string) (string, error) {
	if err := ensureBridge(); err != nil {
		return "", err
	}
	cTitle := cStringBytes(title)
	r1, _, _ := pPickFolder.Call(cStrPtr(cTitle))
	runtime.KeepAlive(cTitle)
	if r1 == 0 {
		return "", nil
	}
	res := goStringFromPtr(r1)
	_, _, _ = pFree.Call(r1)
	return res, nil
}

// CreateEmbeddedTab attaches an isolated Chromium BrowserView overlay inside windowID.
func (h *Host) CreateEmbeddedTab(tabID, windowID, cachePath, initialURL string, x, y, w, hgt int, visible bool) error {
	if err := ensureBridge(); err != nil {
		return err
	}
	cTab := cStringBytes(tabID)
	cWin := cStringBytes(windowID)
	cCache := cStringBytes(cachePath)
	cURL := cStringBytes(initialURL)
	r1, _, _ := pCreateEmbeddedTab.Call(
		cStrPtr(cTab), cStrPtr(cWin), cStrPtr(cCache), cStrPtr(cURL),
		cInt(x), cInt(y), cInt(w), cInt(hgt), cBool(visible),
	)
	runtime.KeepAlive(cTab)
	runtime.KeepAlive(cWin)
	runtime.KeepAlive(cCache)
	runtime.KeepAlive(cURL)
	if int32(r1) != 0 {
		return fmt.Errorf("failed to create embedded tab %q", tabID)
	}
	return nil
}

// SyncEmbeddedBounds updates an embedded tab overlay's DIP bounds and visibility.
func (h *Host) SyncEmbeddedBounds(tabID, windowID string, x, y, w, hgt int, visible bool) error {
	if err := ensureBridge(); err != nil {
		return err
	}
	cTab := cStringBytes(tabID)
	cWin := cStringBytes(windowID)
	r1, _, _ := pSyncEmbeddedBounds.Call(
		cStrPtr(cTab), cStrPtr(cWin),
		cInt(x), cInt(y), cInt(w), cInt(hgt), cBool(visible),
	)
	runtime.KeepAlive(cTab)
	runtime.KeepAlive(cWin)
	if int32(r1) != 0 {
		return fmt.Errorf("failed to sync bounds for embedded tab %q", tabID)
	}
	return nil
}

// CloseEmbeddedTab destroys the overlay and closes the embedded Chromium browser.
func (h *Host) CloseEmbeddedTab(tabID string) error {
	if err := ensureBridge(); err != nil {
		return err
	}
	cTab := cStringBytes(tabID)
	r1, _, _ := pCloseEmbeddedTab.Call(cStrPtr(cTab))
	runtime.KeepAlive(cTab)
	if int32(r1) != 0 {
		return fmt.Errorf("failed to close embedded tab %q", tabID)
	}
	return nil
}

// FocusEmbeddedTab shows and focuses the embedded Chromium browser.
func (h *Host) FocusEmbeddedTab(tabID string) error {
	if err := ensureBridge(); err != nil {
		return err
	}
	cTab := cStringBytes(tabID)
	r1, _, _ := pFocusEmbeddedTab.Call(cStrPtr(cTab))
	runtime.KeepAlive(cTab)
	if int32(r1) != 0 {
		return fmt.Errorf("failed to focus embedded tab %q", tabID)
	}
	return nil
}

// ToggleDevTools opens or closes DevTools for the embedded tab.
func (h *Host) ToggleDevTools(tabID string) error {
	if err := ensureBridge(); err != nil {
		return err
	}
	cTab := cStringBytes(tabID)
	r1, _, _ := pToggleDevTools.Call(cStrPtr(cTab))
	runtime.KeepAlive(cTab)
	if int32(r1) != 0 {
		return fmt.Errorf("failed to toggle devtools for tab %q", tabID)
	}
	return nil
}

// SendDevToolsMessage sends a raw UTF-8 CDP JSON message to the embedded browser on TID_UI.
func (h *Host) SendDevToolsMessage(tabID string, rawJSON []byte) error {
	if len(rawJSON) == 0 {
		return nil
	}
	if err := ensureBridge(); err != nil {
		return err
	}
	cTab := cStringBytes(tabID)
	r1, _, _ := pSendDevToolsMessage.Call(
		cStrPtr(cTab),
		uintptr(unsafe.Pointer(&rawJSON[0])),
		uintptr(len(rawJSON)),
	)
	runtime.KeepAlive(cTab)
	runtime.KeepAlive(rawJSON)
	if int32(r1) != 0 {
		return fmt.Errorf("failed to send CDP message to tab %q", tabID)
	}
	return nil
}

func cbOnStarted() uintptr {
	cb := currentCallbacks()
	if cb.OnStarted != nil {
		go cb.OnStarted()
	}
	return 0
}

func cbOnWindowClosing(windowID uintptr) uintptr {
	id := goStringFromPtr(windowID)
	cb := currentCallbacks()
	if cb.OnWindowClosing != nil {
		go cb.OnWindowClosing(id)
	}
	return 0
}

func cbOnWindowBoundsChanged(windowID, x, y, w, h, displayID uintptr) uintptr {
	id := goStringFromPtr(windowID)
	cb := currentCallbacks()
	if cb.OnWindowBoundsChanged != nil {
		go cb.OnWindowBoundsChanged(id, int(int32(x)), int(int32(y)), int(int32(w)), int(int32(h)), int64(displayID))
	}
	return 0
}

func cbOnDevToolsMessage(tabID, data, length uintptr) uintptr {
	n := int(int32(length))
	if n <= 0 || data == 0 {
		return 0
	}
	id := goStringFromPtr(tabID)
	payload := goBytesFromPtr(data, n) // copy synchronously before CEF reuses buffer
	cb := currentCallbacks()
	if cb.OnDevToolsMessage != nil {
		go cb.OnDevToolsMessage(id, payload)
	}
	return 0
}

func cbOnNavigation(tabID, rawURL, title uintptr) uintptr {
	id := goStringFromPtr(tabID)
	u := goStringFromPtr(rawURL)
	t := goStringFromPtr(title)
	cb := currentCallbacks()
	if cb.OnNavigation != nil {
		go cb.OnNavigation(id, u, t)
	}
	return 0
}

func cbOnTabClosed(tabID uintptr) uintptr {
	id := goStringFromPtr(tabID)
	cb := currentCallbacks()
	if cb.OnTabClosed != nil {
		go cb.OnTabClosed(id)
	}
	return 0
}

func cbOnBeforeResourceLoad(tabID, rawURL, method, isNav uintptr) uintptr {
	cb := currentCallbacks()
	if cb.OnBeforeResourceLoad == nil {
		return 0
	}
	// MUST return synchronously on TID_IO without touching TID_UI.
	if cb.OnBeforeResourceLoad(
		goStringFromPtr(tabID),
		goStringFromPtr(rawURL),
		goStringFromPtr(method),
		int32(isNav) != 0,
	) {
		return 1
	}
	return 0
}

func cbOnLog(msg uintptr) uintptr {
	text := goStringFromPtr(msg)
	cb := currentCallbacks()
	if cb.OnLog != nil {
		cb.OnLog(text)
		return 0
	}
	log.Printf("apexcode: %s", text)
	return 0
}
