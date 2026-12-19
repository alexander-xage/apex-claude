// Command apexcode is the ApexCode desktop shell: a Wails v3 app whose Go side imports apex's own packages.
package main

import (
	"embed"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"apex/app/internal/acp"
	"apex/app/internal/browser"
	"apex/app/internal/shell"
	"apex/app/internal/vault"
)

// The frontend build output. frontend/dist/.gitkeep is tracked so this compiles before the first npm build.
//
//go:embed all:frontend/dist
var assets embed.FS

var background = application.NewRGB(13, 14, 16)

const title = "ApexCode"

func init() {
	application.RegisterEvent[[]shell.WindowInfo](shell.EventWindowsChanged)
	application.RegisterEvent[shell.RedockEvent](shell.EventWindowRedocked)
	application.RegisterEvent[shell.SessionEvent](shell.EventSession)
	application.RegisterEvent[shell.ThreadRoster](shell.EventThreadsChanged)
	application.RegisterEvent[[]shell.WorkspaceEntry](shell.EventWorkspacesChanged)
	application.RegisterEvent[shell.ApexChangedEvent](shell.EventApexChanged)
	application.RegisterEvent[shell.UIPrefs](shell.EventUIPrefsChanged)
	application.RegisterEvent[[]shell.ManagedHarnessStatus](shell.EventHarnessesChanged)
	application.RegisterEvent[shell.ModelRepositorySnapshot](shell.EventModelsChanged)
	application.RegisterEvent[[]shell.GlobalMCPServer](shell.EventMCPServersChanged)
	application.RegisterEvent[shell.OpenFileEvent](shell.EventOpenFile)
	application.RegisterEvent[shell.AgySwarmSnapshot](shell.EventAgySwarmChanged)
	application.RegisterEvent[vault.VaultStatus](shell.EventVaultChanged)
	application.RegisterEvent[shell.VaultMCPStatus](shell.EventVaultConfigChanged)
	application.RegisterEvent[[]browser.TabInfo](shell.EventBrowserChanged)
	application.RegisterEvent[browser.OpenPaneEvent](shell.EventBrowserOpen)
	application.RegisterEvent[browser.HumanRequiredEvent](shell.EventBrowserHumanRequired)
	application.RegisterEvent[shell.BrowserMCPStatus](shell.EventBrowserConfigChanged)
}

func main() {
	// Never inherit ambient provider API keys (e.g. ANTHROPIC_API_KEY, OPENAI_API_KEY, GEMINI_API_KEY)
	// from the user's shell or launchd environment.
	acp.ScrubAmbientAPIKeyEnv()

	dist, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		log.Fatal(err)
	}
	dir, err := workspaceDir()
	if err != nil {
		log.Fatal(err)
	}

	stateStore := shell.NewStateStore(shell.DefaultStateDir())
	defer stateStore.Close()
	mcpStore := shell.NewMCPStore(shell.DefaultStateDir())

	appTitle := shell.AppDisplayName()
	host := &wailsHost{}
	windows := shell.NewWindowManager(host, appTitle)
	host.windows = windows
	workspaces := shell.NewWorkspaceRegistry(host)
	restoredWorkspaces := workspaces.AttachStore(stateStore)
	var seedDirs []string
	if dir != "" && (os.Getenv("APEXCODE_WORKSPACE") != "" || !restoredWorkspaces) {
		seedDirs = append(seedDirs, dir)
	}
	seedDirs = append(seedDirs, filepath.SplitList(os.Getenv("APEXCODE_WORKSPACES"))...)
	if err := workspaces.Seed(seedDirs...); err != nil {
		log.Printf("apexcode: seeding workspaces: %v", err)
	}
	apex := shell.NewApexService(host, workspaces)
	harnesses := shell.NewHarnessManager(shell.DefaultStateDir(), host)
	if discInterval := initialModelDiscoveryInterval(); discInterval > 0 {
		harnesses.StartModelDiscovery(discInterval)
	}
	vaultManager, vaultErr := shell.NewVaultManager(shell.DefaultStateDir(), host)
	if vaultErr != nil {
		log.Printf("apexcode: vault unavailable (continuing without vault): %v", vaultErr)
	} else {
		defer vaultManager.Shutdown()
	}
	browserManager, browserErr := shell.NewBrowserManager(shell.DefaultStateDir(), vaultManager, host)
	if browserErr != nil {
		log.Printf("apexcode: browser unavailable (continuing without browser): %v", browserErr)
	} else {
		defer browserManager.Shutdown()
	}
	sessions := shell.NewSessionManager(host, workspaces)
	sessions.AttachStore(stateStore)
	sessions.SetApex(apex)
	sessions.SetHarnessManager(harnesses)
	sessions.SetMCPStore(mcpStore)
	sessions.SetVaultManager(vaultManager)
	sessions.SetBrowserManager(browserManager)
	shell.InstallCommsSkill()
	shell.InstallAppGuide(shell.DefaultStateDir())
	sessions.SetCommsInstructions(shell.CommsSessionPreamble())
	sessions.SetAutoApprovePermissions(true)
	if idleTimeout := initialIdleTimeout(); idleTimeout > 0 {
		sessions.StartIdleReaper(idleTimeout, time.Minute)
	}
	sessions.StartSwarmWatcher(time.Second)
	if err := sessions.StartMCPBroker(); err != nil {
		log.Fatal(err)
	}
	// Windows follow threads (CloseThread closes a detached window, RenameThread retitles it); threads never follow
	// windows, so closing or re-docking a window leaves the agent running.
	windows.SetThreads(sessions)
	windows.SetBoundsStore(shell.NewBoundsStore(shell.DefaultBoundsPath()))
	windows.SetWindowClosedHandler(stateStore.DeleteWindowLayout)
	sessions.SetObserver(windows)

	appService := shell.NewAppService(windows, dir)
	appService.SetStateStore(stateStore, workspaces, host)
	appService.SetMCPStore(mcpStore)
	sessions.SetAppService(appService)
	wsService := shell.NewWorkspaceService(workspaces, sessions)
	wsService.SetFolderPicker(host)

	app := application.New(application.Options{
		Name:        appTitle,
		Description: "Native desktop shell for Apex",
		Services: []application.Service{
			application.NewService(appService),
			application.NewService(shell.NewVaultService(vaultManager)),
			application.NewService(shell.NewBrowserService(browserManager)),
			application.NewService(shell.NewSessionService(sessions)),
			application.NewService(wsService),
			application.NewService(apex),
			application.NewService(shell.NewHarnessService(harnesses)),
		},
		Assets: application.AssetOptions{Handler: application.AssetFileServerFS(dist)},
		Mac:    application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
	})
	host.app = app

	initialZoom := initialUIScale(stateStore.UIState("").Prefs.UIScale)
	host.SetZoomValue(initialZoom)

	mainSavedBounds := windows.MainBounds()
	mainPlacement := shell.FitBounds(mainSavedBounds, nil, 1280, 800, 640, 400)

	mainWindow := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:               shell.MainID,
		Title:              appTitle,
		Width:              mainPlacement.Width,
		Height:             mainPlacement.Height,
		MinWidth:           640,
		MinHeight:          400,
		URL:                "/",
		BackgroundColour:   background,
		Frameless:          runtime.GOOS == "linux" || runtime.GOOS == "windows",
		Zoom:               initialZoom,
		ZoomControlEnabled: false,
		Mac: application.MacWindow{
			TitleBar:                     application.MacTitleBarHiddenInsetUnified,
			DisableEscapeExitsFullscreen: true,
		},
	})
	host.AttachWindowBounds(mainWindow, shell.MainID)
	// Secondary and detached windows are subscribers of the main window's app; closing main quits the app (agents
	// are stopped by SessionService.ServiceShutdown). Shutdown first, so tearing down detached windows does not
	// re-dock them one by one.
	mainWindow.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) {
		windows.Shutdown()
		app.Quit()
	})

	var restoreOnce sync.Once
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		restoreOnce.Do(func() {
			go func() {
				host.RestoreMainBounds(mainWindow, mainSavedBounds, 1280, 800, 640, 400)
				windows.RestoreOpenWindows()
			}()
		})
	})

	var canaryHooks *shell.CanaryHooks
	if shell.CanaryHooksEnabled() {
		ch, cErr := shell.StartCanaryHooks(shell.CanaryHooksConfig{
			StateDir:   shell.DefaultStateDir(),
			Port:       shell.CanaryHooksPort(),
			AppService: appService,
			Sessions:   sessions,
			Workspaces: workspaces,
			Harnesses:  harnesses,
			JSExec:     host,
			Quit:       host.Quit,
		})
		if cErr != nil {
			log.Printf("apexcode: starting canary hooks: %v", cErr)
		} else {
			canaryHooks = ch
			defer canaryHooks.Close()
		}
	}

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

// workspaceDir is the default workspace's directory: $APEXCODE_WORKSPACE, else the working directory
// (ignoring filesystem root such as "/" when launched as a macOS .app bundle).
func workspaceDir() (string, error) {
	if dir := os.Getenv("APEXCODE_WORKSPACE"); dir != "" {
		return dir, nil
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", nil
	}
	clean := filepath.Clean(dir)
	if clean == filepath.Dir(clean) {
		return "", nil
	}
	return clean, nil
}

// initialUIScale returns $APEXCODE_UI_SCALE when set and valid, else the persisted scale (default 1.0).
func initialUIScale(persisted float64) float64 {
	if raw := os.Getenv("APEXCODE_UI_SCALE"); raw != "" {
		if v, err := strconv.ParseFloat(raw, 64); err == nil && v >= shell.MinUIScale && v <= shell.MaxUIScale {
			return v
		}
	}
	if persisted >= shell.MinUIScale && persisted <= shell.MaxUIScale {
		return persisted
	}
	return shell.DefaultUIScale
}

// initialIdleTimeout returns $APEXCODE_IDLE_TIMEOUT when set (e.g. "15m", "0" to disable), else 30m.
func initialIdleTimeout() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("APEXCODE_IDLE_TIMEOUT")); raw != "" {
		if raw == "0" || strings.EqualFold(raw, "off") || strings.EqualFold(raw, "false") {
			return 0
		}
		if d, err := time.ParseDuration(raw); err == nil && d >= 0 {
			return d
		}
	}
	return 30 * time.Minute
}

// initialModelDiscoveryInterval returns $APEXCODE_MODEL_DISCOVERY_INTERVAL when set (e.g. "10m", "0" to disable), else 15m.
func initialModelDiscoveryInterval() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("APEXCODE_MODEL_DISCOVERY_INTERVAL")); raw != "" {
		if raw == "0" || strings.EqualFold(raw, "off") || strings.EqualFold(raw, "false") {
			return 0
		}
		if d, err := time.ParseDuration(raw); err == nil && d >= 0 {
			return d
		}
	}
	return 15 * time.Minute
}
