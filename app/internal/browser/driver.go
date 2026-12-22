package browser

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// EngineDriver is the 14-method seam separating ApexCode's pure-Go browser
// control plane from out-of-process browser runtimes (managed Chromium over CDP or Gecko BiDi).
type EngineDriver interface {
	CreateTab(ctx context.Context, opts TabOptions) (TabHandle, error)
	CloseTab(ctx context.Context, tab TabHandle) error
	Navigate(ctx context.Context, tab TabHandle, act NavAction, rawURL string, wait WaitUntil) (CommittedNav, error)
	CommittedState(ctx context.Context, tab TabHandle) (FrameOriginState, error)
	CaptureDOMAndAX(ctx context.Context, tab TabHandle, opts SnapshotOpts) (RawDOMSnapshot, error)
	DispatchInput(ctx context.Context, tab TabHandle, ev TrustedInputEvent) error
	FillSecretField(ctx context.Context, tab TabHandle, backendNodeID uint64, secret string, submit bool) error
	EvalJS(ctx context.Context, tab TabHandle, expr string, isolatedWorld bool) (EvalOutcome, error)
	ReadFrame(ctx context.Context, tab TabHandle) (FrameBufferView, error)
	SetNativeWindowVisible(ctx context.Context, tab TabHandle, visible bool) error
	ConfigureNetwork(ctx context.Context, tab TabHandle, rules NetworkPolicy) error
	Events() <-chan EngineEvent
	Close() error
	EngineName() string
}

// EmbeddedController is optionally implemented by EngineDrivers that render
// directly inside the host shell window as a native overlay view.
type EmbeddedController interface {
	SyncEmbeddedBounds(tab TabHandle, windowID string, bounds EmbeddedBounds) error
	ToggleDevTools(tab TabHandle) error
	IsEmbedded() bool
}

// EngineConfig configures engine discovery and instantiation.
type EngineConfig struct {
	Engine       string // "auto" | "cef" | "chromium" | "gecko" | "mock" (legacy "servo" maps to "auto")
	StateDir     string
	CustomBinary string
	Profile      string // "ephemeral" | "workspace"
	Headless     bool
	// CEFBackend enables in-process embedded Chromium tabs via CEF when non-nil.
	CEFBackend CEFBackend
	// BlockedLoopbackPorts lists host loopback ports (such as ApexCode's RPC server)
	// that embedded browser tabs must never reach.
	BlockedLoopbackPorts []int
	// CheckOutbound is an optional callback invoked for cross-origin exfiltration checks.
	CheckOutbound func(tabID, url, method, body string, headers map[string]string) (blocked bool, reason string)
}

// DiscoveredEngines reports installed Chromium- and Gecko-family browser binaries found on the host.
type DiscoveredEngines struct {
	ChromiumBinary string
	GeckoBinary    string
	Available      []string
}

func isGeckoBinaryName(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	return strings.Contains(base, "firefox") ||
		strings.Contains(base, "gecko") ||
		strings.Contains(base, "librewolf") ||
		strings.Contains(base, "waterfox") ||
		strings.Contains(base, "camoufox")
}

// DiscoverEngines locates Chromium (CDP) and optional Gecko (BiDi) browser binaries
// across customBinary, environment overrides, Playwright caches, standard OS paths, and PATH.
// Chromium is discovered first.
func DiscoverEngines(_ string, customBinary string) DiscoveredEngines {
	var res DiscoveredEngines
	seen := make(map[string]bool)
	addAvail := func(name string) {
		if !seen[name] {
			seen[name] = true
			res.Available = append(res.Available, name)
		}
	}

	// 1) Explicit custom binary override.
	custom := strings.TrimSpace(customBinary)
	if custom != "" && isExecutableFile(custom) {
		if isGeckoBinaryName(custom) {
			res.GeckoBinary = custom
		} else {
			res.ChromiumBinary = custom
		}
	}

	appendEnvPath := func(dst []string, envKey string, elems ...string) []string {
		if base := strings.TrimSpace(os.Getenv(envKey)); base != "" {
			return append(dst, filepath.Join(append([]string{base}, elems...)...))
		}
		return dst
	}

	// Discover Chromium first.
	if res.ChromiumBinary == "" {
		chromiumCandidates := []string{}
		// 2) APEXCODE_CHROMIUM_BIN env var.
		if env := strings.TrimSpace(os.Getenv("APEXCODE_CHROMIUM_BIN")); env != "" {
			chromiumCandidates = append(chromiumCandidates, env)
		}
		// 3) Playwright cached Chromium (macOS ~/Library/Caches, Linux ~/.cache, Windows %LOCALAPPDATA%).
		var pwRoots []string
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			pwRoots = append(pwRoots, filepath.Join(home, "Library", "Caches", "ms-playwright", "chromium-*"))
			if runtime.GOOS == "linux" {
				pwRoots = append(pwRoots, filepath.Join(home, ".cache", "ms-playwright", "chromium-*"))
			}
		}
		if runtime.GOOS == "windows" {
			pwRoots = appendEnvPath(pwRoots, "LOCALAPPDATA", "ms-playwright", "chromium-*")
		}
		if len(pwRoots) > 0 {
			relBins := []string{
				filepath.Join("chrome-mac-arm64", "Google Chrome for Testing.app", "Contents", "MacOS", "Google Chrome for Testing"),
				filepath.Join("chrome-mac", "Chromium.app", "Contents", "MacOS", "Chromium"),
				filepath.Join("chrome-linux", "chrome"),
				filepath.Join("chrome-win", "chrome.exe"),
				filepath.Join("chrome-win64", "chrome.exe"),
			}
			for _, root := range pwRoots {
				if matches, err := filepath.Glob(root); err == nil {
					// Prefer newest revision when multiple chromium-* directories exist.
					sort.Sort(sort.Reverse(sort.StringSlice(matches)))
					for _, dir := range matches {
						for _, rel := range relBins {
							chromiumCandidates = append(chromiumCandidates, filepath.Join(dir, rel))
						}
					}
				}
			}
		}
		// 4) Standard OS applications.
		switch runtime.GOOS {
		case "darwin":
			chromiumCandidates = append(chromiumCandidates,
				"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
				"/Applications/Chromium.app/Contents/MacOS/Chromium",
				"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
				"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
				"/Applications/Arc.app/Contents/MacOS/Arc",
			)
		case "windows":
			chromiumCandidates = appendEnvPath(chromiumCandidates, "ProgramFiles", "Google", "Chrome", "Application", "chrome.exe")
			chromiumCandidates = appendEnvPath(chromiumCandidates, "ProgramFiles(x86)", "Google", "Chrome", "Application", "chrome.exe")
			chromiumCandidates = appendEnvPath(chromiumCandidates, "LocalAppData", "Google", "Chrome", "Application", "chrome.exe")
			chromiumCandidates = appendEnvPath(chromiumCandidates, "ProgramFiles(x86)", "Microsoft", "Edge", "Application", "msedge.exe")
			chromiumCandidates = appendEnvPath(chromiumCandidates, "ProgramFiles", "Microsoft", "Edge", "Application", "msedge.exe")
			chromiumCandidates = appendEnvPath(chromiumCandidates, "ProgramFiles", "BraveSoftware", "Brave-Browser", "Application", "brave.exe")
			chromiumCandidates = appendEnvPath(chromiumCandidates, "LocalAppData", "BraveSoftware", "Brave-Browser", "Application", "brave.exe")
			chromiumCandidates = appendEnvPath(chromiumCandidates, "LocalAppData", "Chromium", "Application", "chrome.exe")
			chromiumCandidates = appendEnvPath(chromiumCandidates, "ProgramFiles", "Chromium", "Application", "chrome.exe")
		}
		// 5) PATH lookup.
		for _, bin := range []string{
			"chromium",
			"chromium-browser",
			"google-chrome",
			"google-chrome-stable",
			"brave-browser",
			"msedge",
			"chrome",
		} {
			if p, err := exec.LookPath(bin); err == nil {
				chromiumCandidates = append(chromiumCandidates, p)
			}
		}
		for _, c := range chromiumCandidates {
			if isExecutableFile(c) {
				res.ChromiumBinary = c
				break
			}
		}
	}
	if res.ChromiumBinary != "" {
		addAvail("chromium")
	}

	// Discover Mozilla Gecko binaries as fallback/optional runtime.
	if res.GeckoBinary == "" {
		geckoCandidates := []string{}
		if env := strings.TrimSpace(os.Getenv("APEXCODE_GECKO_BIN")); env != "" {
			geckoCandidates = append(geckoCandidates, env)
		}
		switch runtime.GOOS {
		case "darwin":
			geckoCandidates = append(geckoCandidates,
				"/Applications/Firefox Developer Edition.app/Contents/MacOS/firefox",
				"/Applications/Firefox.app/Contents/MacOS/firefox",
				"/Applications/LibreWolf.app/Contents/MacOS/librewolf",
				"/Applications/Waterfox.app/Contents/MacOS/waterfox",
				"/Applications/Camoufox.app/Contents/MacOS/camoufox",
			)
		case "windows":
			geckoCandidates = appendEnvPath(geckoCandidates, "ProgramFiles", "Mozilla Firefox", "firefox.exe")
			geckoCandidates = appendEnvPath(geckoCandidates, "ProgramFiles(x86)", "Mozilla Firefox", "firefox.exe")
			geckoCandidates = appendEnvPath(geckoCandidates, "LocalAppData", "Mozilla Firefox", "firefox.exe")
		}
		for _, bin := range []string{"firefox", "librewolf", "waterfox", "camoufox"} {
			if p, err := exec.LookPath(bin); err == nil {
				geckoCandidates = append(geckoCandidates, p)
			}
		}
		for _, c := range geckoCandidates {
			if isExecutableFile(c) {
				res.GeckoBinary = c
				break
			}
		}
	}
	if res.GeckoBinary != "" {
		addAvail("gecko")
	}

	return res
}

// normalizeEngineMode maps legacy "servo" and empty strings to "auto".
func normalizeEngineMode(engine string) string {
	mode := strings.ToLower(strings.TrimSpace(engine))
	if mode == "" || mode == "servo" {
		return "auto"
	}
	return mode
}

// NewEngineDriver constructs an EngineDriver based on cfg.Engine:
// "auto" prefers embedded Chromium (CEF) when cfg.CEFBackend != nil, then external Chromium (CDP),
// then Gecko BiDi; "cef", "chromium", "gecko", and "mock" select explicitly.
// Legacy "servo" maps silently to "auto".
func NewEngineDriver(cfg EngineConfig) (EngineDriver, error) {
	mode := normalizeEngineMode(cfg.Engine)

	switch mode {
	case "mock":
		return NewMockEngineDriver(), nil
	case "cef":
		if cfg.CEFBackend == nil {
			return nil, fmt.Errorf("%w: embedded CEF backend is unavailable", ErrEngineUnavailable)
		}
		return NewChromiumCEFDriver(CEFDriverConfig{
			Backend:       cfg.CEFBackend,
			BlockedPorts:  cfg.BlockedLoopbackPorts,
			CheckOutbound: cfg.CheckOutbound,
		})
	case "chromium":
		if cfg.CEFBackend != nil {
			return NewChromiumCEFDriver(CEFDriverConfig{
				Backend:       cfg.CEFBackend,
				BlockedPorts:  cfg.BlockedLoopbackPorts,
				CheckOutbound: cfg.CheckOutbound,
			})
		}
		disc := DiscoverEngines(cfg.StateDir, cfg.CustomBinary)
		if disc.ChromiumBinary == "" {
			return nil, fmt.Errorf("%w: no Chromium binary found (install Chrome/Chromium/Playwright or set APEXCODE_CHROMIUM_BIN)", ErrEngineUnavailable)
		}
		return NewChromiumCDPDriver(ChromiumDriverConfig{
			BinaryPath:    disc.ChromiumBinary,
			StateDir:      cfg.StateDir,
			Profile:       cfg.Profile,
			Headless:      cfg.Headless,
			CheckOutbound: cfg.CheckOutbound,
		})
	case "gecko":
		disc := DiscoverEngines(cfg.StateDir, cfg.CustomBinary)
		if disc.GeckoBinary == "" {
			return nil, fmt.Errorf("%w: no Mozilla Gecko binary found (install Firefox or set APEXCODE_GECKO_BIN)", ErrEngineUnavailable)
		}
		return NewGeckoBiDiDriver(GeckoDriverConfig{
			BinaryPath:    disc.GeckoBinary,
			StateDir:      cfg.StateDir,
			Profile:       cfg.Profile,
			Headless:      true,
			CheckOutbound: cfg.CheckOutbound,
		})
	case "auto":
		if cfg.CEFBackend != nil {
			return NewChromiumCEFDriver(CEFDriverConfig{
				Backend:       cfg.CEFBackend,
				BlockedPorts:  cfg.BlockedLoopbackPorts,
				CheckOutbound: cfg.CheckOutbound,
			})
		}
		disc := DiscoverEngines(cfg.StateDir, cfg.CustomBinary)
		if disc.ChromiumBinary != "" {
			return NewChromiumCDPDriver(ChromiumDriverConfig{
				BinaryPath:    disc.ChromiumBinary,
				StateDir:      cfg.StateDir,
				Profile:       cfg.Profile,
				Headless:      cfg.Headless,
				CheckOutbound: cfg.CheckOutbound,
			})
		}
		if disc.GeckoBinary != "" {
			return NewGeckoBiDiDriver(GeckoDriverConfig{
				BinaryPath:    disc.GeckoBinary,
				StateDir:      cfg.StateDir,
				Profile:       cfg.Profile,
				Headless:      true,
				CheckOutbound: cfg.CheckOutbound,
			})
		}
		return nil, fmt.Errorf("%w: no browser engine found (install Chrome/Chromium or Firefox)", ErrEngineUnavailable)
	default:
		return nil, fmt.Errorf("%w: unknown engine %q (expected auto, cef, chromium, gecko, or mock)", ErrEngineUnavailable, mode)
	}
}

func isExecutableFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}
