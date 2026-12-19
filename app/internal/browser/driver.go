package browser

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// EngineDriver is the 14-method seam separating ApexCode's pure-Go browser
// control plane from out-of-process Mozilla-lineage engine workers (Servo or Gecko BiDi).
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

// LiveFrame is a fast viewport frame for the local UI canvas WebSocket stream.
type LiveFrame struct {
	Data      []byte
	Format    string // "jpeg" or "png"
	Width     int
	Height    int
	DPR       float64
	Seq       uint64
	Unchanged bool
}

// LiveFrameReader is optionally implemented by EngineDriver backends that support fast
// JPEG encoding and/or sequence-based unchanged-frame short-circuiting for 60 fps UI streaming.
type LiveFrameReader interface {
	ReadLiveFrame(ctx context.Context, tab TabHandle, lastSeq uint64, quality int) (LiveFrame, error)
}

// Resizer is optionally implemented by EngineDriver backends that support live viewport resizing.
type Resizer interface {
	ResizeViewport(ctx context.Context, tab TabHandle, width, height int) error
}

// EngineConfig configures engine discovery and instantiation.
type EngineConfig struct {
	Engine       string // "auto" | "servo" | "gecko" | "mock"
	StateDir     string
	CustomBinary string
	Profile      string // "ephemeral" | "workspace"
	Headless     bool
	// CheckOutbound is an optional callback invoked for cross-origin exfiltration checks.
	CheckOutbound func(tabID, url, method, body string, headers map[string]string) (blocked bool, reason string)
}

// DiscoveredEngines reports installed Mozilla-family engine binaries found on the host.
type DiscoveredEngines struct {
	ServoBinary string
	GeckoBinary string
	Available   []string
}

// DiscoverEngines locates apex-servo-worker and Mozilla Gecko binaries (Firefox Developer Edition,
// Firefox, LibreWolf, Waterfox, Camoufox) across standard paths, env overrides, and customBinary.
func DiscoverEngines(stateDir, customBinary string) DiscoveredEngines {
	var res DiscoveredEngines
	seen := make(map[string]bool)
	addAvail := func(name string) {
		if !seen[name] {
			seen[name] = true
			res.Available = append(res.Available, name)
		}
	}

	custom := strings.TrimSpace(customBinary)
	if custom != "" && isExecutableFile(custom) {
		base := strings.ToLower(filepath.Base(custom))
		if strings.Contains(base, "servo") {
			res.ServoBinary = custom
			addAvail("servo")
		} else {
			res.GeckoBinary = custom
			addAvail("gecko")
		}
	}

	// Discover apex-servo-worker.
	if res.ServoBinary == "" {
		servoCandidates := []string{}
		if env := strings.TrimSpace(os.Getenv("APEXCODE_SERVO_BIN")); env != "" {
			servoCandidates = append(servoCandidates, env)
		}
		if exe, err := os.Executable(); err == nil {
			exeDir := filepath.Dir(exe)
			servoCandidates = append(servoCandidates,
				filepath.Join(exeDir, "apex-servo-worker"),
				filepath.Join(exeDir, "..", "Helpers", "apex-servo-worker"),
				filepath.Join(exeDir, "..", "..", "bin", "apex-servo-worker"),
			)
		}
		servoCandidates = append(servoCandidates, filepath.Join("bin", "apex-servo-worker"))
		if strings.TrimSpace(stateDir) != "" {
			servoCandidates = append(servoCandidates,
				filepath.Join(stateDir, "engines", "apex-servo-worker"),
			)
			if matches, err := filepath.Glob(filepath.Join(stateDir, "engines", "servo-*", "apex-servo-worker")); err == nil {
				servoCandidates = append(servoCandidates, matches...)
			}
		}
		if p, err := exec.LookPath("apex-servo-worker"); err == nil {
			servoCandidates = append(servoCandidates, p)
		}
		for _, c := range servoCandidates {
			if isExecutableFile(c) {
				res.ServoBinary = c
				addAvail("servo")
				break
			}
		}
	}

	// Discover Mozilla Gecko binaries.
	if res.GeckoBinary == "" {
		geckoCandidates := []string{}
		if env := strings.TrimSpace(os.Getenv("APEXCODE_GECKO_BIN")); env != "" {
			geckoCandidates = append(geckoCandidates, env)
		}
		if runtime.GOOS == "darwin" {
			geckoCandidates = append(geckoCandidates,
				"/Applications/Firefox Developer Edition.app/Contents/MacOS/firefox",
				"/Applications/Firefox.app/Contents/MacOS/firefox",
				"/Applications/LibreWolf.app/Contents/MacOS/librewolf",
				"/Applications/Waterfox.app/Contents/MacOS/waterfox",
				"/Applications/Camoufox.app/Contents/MacOS/camoufox",
			)
		}
		for _, bin := range []string{"firefox", "librewolf", "waterfox", "camoufox"} {
			if p, err := exec.LookPath(bin); err == nil {
				geckoCandidates = append(geckoCandidates, p)
			}
		}
		for _, c := range geckoCandidates {
			if isExecutableFile(c) {
				res.GeckoBinary = c
				addAvail("gecko")
				break
			}
		}
	}

	return res
}

// NewEngineDriver constructs an EngineDriver based on cfg.Engine:
// "auto" prefers Servo if apex-servo-worker is available, else Gecko BiDi;
// "servo", "gecko", and "mock" select explicitly.
func NewEngineDriver(cfg EngineConfig) (EngineDriver, error) {
	mode := strings.ToLower(strings.TrimSpace(cfg.Engine))
	if mode == "" {
		mode = "auto"
	}

	switch mode {
	case "mock":
		return NewMockEngineDriver(), nil
	case "servo":
		disc := DiscoverEngines(cfg.StateDir, cfg.CustomBinary)
		if disc.ServoBinary == "" {
			return nil, fmt.Errorf("%w: apex-servo-worker binary not found", ErrEngineUnavailable)
		}
		return NewServoDriver(ServoDriverConfig{
			BinaryPath:    disc.ServoBinary,
			StateDir:      cfg.StateDir,
			Profile:       cfg.Profile,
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
		disc := DiscoverEngines(cfg.StateDir, cfg.CustomBinary)
		if disc.ServoBinary != "" {
			return NewServoDriver(ServoDriverConfig{
				BinaryPath:    disc.ServoBinary,
				StateDir:      cfg.StateDir,
				Profile:       cfg.Profile,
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
		return nil, fmt.Errorf("%w: no Mozilla engine found (install Firefox or build apex-servo-worker)", ErrEngineUnavailable)
	default:
		return nil, fmt.Errorf("%w: unknown engine %q (expected auto, servo, gecko, or mock)", ErrEngineUnavailable, mode)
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
