// Package cefhost provides a thin, cross-platform Go + CEF C-API desktop host
// supporting multi-window Views shells and in-pane embedded Chromium browser overlays.
//
// Build with -tags cef to link the dynamic CEF C bridge; without -tags cef a pure-Go
// stub is compiled so unit tests run everywhere with zero C headers or SDK downloads.
package cefhost

import "math"

// Rect is a window rectangle in DIP coordinates.
type Rect struct {
	X      int
	Y      int
	Width  int
	Height int
}

// Display describes one physical monitor's usable work area in DIP coordinates.
type Display struct {
	ID      int64
	X       int
	Y       int
	Width   int
	Height  int
	Primary bool
}

// Config configures the CEF desktop host runtime.
type Config struct {
	AppName          string
	CEFFrameworkPath string
	FrameworkDirPath string
	MainBundlePath   string
	SubprocessPath   string
	RootCachePath    string
	MainURL          string
	MainTitle        string
	MainBounds       *Rect
	MainMinWidth     int
	MainMinHeight    int
	ShellRPCPort     int
	BackgroundColor  uint32
	Frameless        bool
}

// Callbacks receives lifecycle, window, navigation, CDP, and resource-guard events from CEF.
type Callbacks struct {
	OnStarted             func()
	OnWindowClosing       func(windowID string)
	OnWindowBoundsChanged func(windowID string, x, y, width, height int, displayID int64)
	OnDevToolsMessage     func(tabID string, rawJSON []byte)
	OnNavigation          func(tabID, rawURL, title string)
	OnTabClosed           func(tabID string)
	OnBeforeResourceLoad  func(tabID, rawURL, method string, isNavigation bool) (blocked bool)
	OnLog                 func(msg string)
}

// ZoomScaleToLevel converts a linear UI zoom scale (e.g. 1.0, 1.2) to Chromium's logarithmic zoom level.
func ZoomScaleToLevel(scale float64) float64 {
	if scale <= 0 || math.IsNaN(scale) || math.IsInf(scale, 0) {
		return 0
	}
	if math.Abs(scale-1.0) < 1e-6 {
		return 0
	}
	return math.Log(scale) / math.Log(1.2)
}
