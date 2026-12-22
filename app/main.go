// Command apexcode is the ApexCode desktop shell: a cross-platform Go + CEF C-API app
// whose Go side serves an authenticated loopback RPC/WebSocket API and imports apex's own packages.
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

	"apex/app/internal/acp"
	"apex/app/internal/cefhost"
	"apex/app/internal/envexec"
	"apex/app/internal/rpcserver"
	"apex/app/internal/shell"
	"apex/app/internal/vault"
	"apex/app/internal/voice"
)

// The frontend build output. frontend/dist/.gitkeep is tracked so this compiles before the first npm build.
//
//go:embed all:frontend/dist
var assets embed.FS

const (
	backgroundARGB = 0xFF0D0E10
	title          = "ApexCode"
)

func main() {
	// CEF / AppKit UI loop MUST run on the process main OS thread.
	runtime.LockOSThread()

	// Never inherit ambient provider API keys (e.g. ANTHROPIC_API_KEY, OPENAI_API_KEY, GEMINI_API_KEY)
	// from the user's shell or launchd environment.
	acp.ScrubAmbientAPIKeyEnv()

	dist, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		log.Fatal(err)
	}
	dir := workspaceDir()

	rpcSrv, err := rpcserver.New(dist)
	if err != nil {
		log.Fatalf("apexcode: starting loopback rpc server: %v", err)
	}
	defer rpcSrv.Close()

	stateDir := strings.TrimSpace(os.Getenv("APEXCODE_STATE_DIR"))
	if stateDir == "" {
		stateDir = shell.DefaultStateDir()
	}
	cefCacheDir := filepath.Join(stateDir, "cef-cache")
	if err := os.MkdirAll(cefCacheDir, 0700); err != nil {
		log.Printf("apexcode: creating cef cache dir: %v", err)
	} else if resolved, rErr := filepath.EvalSymlinks(cefCacheDir); rErr == nil && resolved != "" {
		cefCacheDir = resolved
	}

	stateStore := shell.NewStateStore(stateDir)
	defer stateStore.Close()
	mcpStore := shell.NewMCPStore(stateDir)

	appTitle := shell.AppDisplayName()
	host := newCEFShellHost(rpcSrv, cefCacheDir)
	windows := shell.NewWindowManager(host, appTitle)
	host.windows = windows

	workspaces := shell.NewWorkspaceRegistry(host)
	_ = workspaces.AttachStore(stateStore)
	var seedDirs []string
	if dir != "" {
		seedDirs = append(seedDirs, dir)
	}
	for _, rawDir := range filepath.SplitList(os.Getenv("APEXCODE_WORKSPACES")) {
		if trimmed := strings.TrimSpace(rawDir); trimmed != "" {
			seedDirs = append(seedDirs, trimmed)
		}
	}
	if len(seedDirs) > 0 {
		if err := workspaces.Seed(seedDirs...); err != nil {
			log.Printf("apexcode: seeding workspaces: %v", err)
		}
	}

	apex := shell.NewApexService(host, workspaces)
	harnesses := shell.NewHarnessManager(stateDir, host)
	if discInterval := initialModelDiscoveryInterval(); discInterval > 0 {
		harnesses.StartModelDiscovery(discInterval)
	}

	var (
		vaultManager *shell.VaultManager
		vaultErr     error
	)
	if env := strings.TrimSpace(os.Getenv("APEXCODE_VAULT_EPHEMERAL")); env == "1" || strings.EqualFold(env, "true") {
		var memStore *vault.Store
		memStore, vaultErr = vault.NewStore(stateDir, vault.NewMemoryKeyProvider())
		if vaultErr == nil {
			vaultManager, vaultErr = shell.NewVaultManagerWithStore(stateDir, memStore, host)
		}
	} else {
		vaultManager, vaultErr = shell.NewVaultManager(stateDir, host)
	}
	if vaultErr != nil {
		log.Printf("apexcode: vault unavailable (continuing without vault): %v", vaultErr)
	} else {
		vaultManager.SetWorkspaceRootsResolver(func() []vault.DotEnvScanRoot {
			wsList := workspaces.List()
			roots := make([]vault.DotEnvScanRoot, 0, len(wsList))
			for _, ws := range wsList {
				for _, r := range ws.Roots {
					if trimmed := strings.TrimSpace(r); trimmed != "" {
						roots = append(roots, vault.DotEnvScanRoot{
							WorkspaceID:   ws.ID,
							WorkspaceName: ws.Name,
							RootPath:      trimmed,
						})
					}
				}
			}
			return roots
		})
		defer vaultManager.Shutdown()
	}

	// Pass the loopback RPC port so embedded browser tabs are strictly blocked at both
	// CEF's C-level resource guard and CDP Fetch.enable from touching the shell API.
	blockedPorts := []int{rpcSrv.Port()}
	var cefBackend *cefShellHost
	if cefhost.IsAvailable() {
		cefBackend = host
	}
	browserManager, browserErr := shell.NewBrowserManagerWithCEF(stateDir, vaultManager, cefBackend, blockedPorts, host)
	if browserErr != nil {
		log.Printf("apexcode: browser unavailable (continuing without browser): %v", browserErr)
	} else {
		defer browserManager.Shutdown()
	}

	var envCreds envexec.CredentialResolver
	if vaultManager != nil {
		envCreds = vaultManager
	}
	envMgr := envexec.NewManager(stateDir, envCreds, host)

	sessions := shell.NewSessionManager(host, workspaces)
	sessions.AttachStore(stateStore)
	sessions.SetApex(apex)
	sessions.SetHarnessManager(harnesses)
	sessions.SetMCPStore(mcpStore)
	sessions.SetVaultManager(vaultManager)
	sessions.SetBrowserManager(browserManager)
	sessions.SetEnvManager(envMgr)
	shell.InstallCommsSkill()
	shell.InstallAppGuide(stateDir)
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
	wsService.SetEnvManager(envMgr)

	vaultService := shell.NewVaultService(vaultManager)
	browserService := shell.NewBrowserService(browserManager)
	sessionService := shell.NewSessionService(sessions)
	harnessService := shell.NewHarnessService(harnesses)
	envService := shell.NewEnvService(envMgr, workspaces, sessions)
	voiceMgr := voice.NewManager(stateDir, host)
	voiceService := shell.NewVoiceService(voiceMgr)

	// Register all 9 shell services on the authenticated loopback RPC server.
	services := []struct {
		fqn string
		svc any
	}{
		{"apex/app/internal/shell.AppService", appService},
		{"apex/app/internal/shell.VaultService", vaultService},
		{"apex/app/internal/shell.BrowserService", browserService},
		{"apex/app/internal/shell.SessionService", sessionService},
		{"apex/app/internal/shell.WorkspaceService", wsService},
		{"apex/app/internal/shell.ApexService", apex},
		{"apex/app/internal/shell.HarnessService", harnessService},
		{"apex/app/internal/shell.EnvService", envService},
		{"apex/app/internal/shell.VoiceService", voiceService},
	}
	for _, entry := range services {
		if err := rpcSrv.RegisterService(entry.fqn, entry.svc); err != nil {
			log.Fatalf("apexcode: registering %s: %v", entry.fqn, err)
		}
	}

	// Shut down all services cleanly on exit (previously called by Wails v3).
	defer func() {
		windows.Shutdown()
		_ = appService.ServiceShutdown()
		_ = voiceService.ServiceShutdown()
		_ = browserService.ServiceShutdown()
		_ = vaultService.ServiceShutdown()
		_ = sessionService.ServiceShutdown()
		_ = envService.ServiceShutdown()
		_ = wsService.ServiceShutdown()
		_ = apex.ServiceShutdown()
		_ = harnessService.ServiceShutdown()
	}()

	initialZoom := initialUIScale(stateStore.UIState("").Prefs.UIScale)
	host.SetZoomValue(initialZoom)

	mainSavedBounds := windows.MainBounds()
	mainPlacement := shell.FitBounds(mainSavedBounds, nil, 1280, 800, 640, 400)

	var restoreOnce sync.Once
	host.SetOnStarted(func() {
		restoreOnce.Do(func() {
			if initialZoom != shell.DefaultUIScale {
				host.SetAllZoom(initialZoom)
			}
			host.RestoreMainBounds(mainSavedBounds, 1280, 800, 640, 400)
			windows.RestoreOpenWindows()
		})
	})

	if shell.CanaryHooksEnabled() {
		ch, cErr := shell.StartCanaryHooks(shell.CanaryHooksConfig{
			StateDir:   stateDir,
			Port:       shell.CanaryHooksPort(),
			AppService: appService,
			Sessions:   sessions,
			Workspaces: workspaces,
			Harnesses:  harnesses,
			Vault:      vaultManager,
			Browser:    browserManager,
			Voice:      voiceService,
			JSExec:     host,
			Quit:       host.Quit,
		})
		if cErr != nil {
			log.Printf("apexcode: starting canary hooks: %v", cErr)
		} else {
			defer ch.Close()
		}
	}

	runErr := host.Run(cefhost.Config{
		AppName:         appTitle,
		RootCachePath:   cefCacheDir,
		MainURL:         rpcSrv.URL() + "/",
		MainTitle:       appTitle,
		MainBounds:      &cefhost.Rect{Width: mainPlacement.Width, Height: mainPlacement.Height},
		MainMinWidth:    640,
		MainMinHeight:   400,
		ShellRPCPort:    rpcSrv.Port(),
		BackgroundColor: backgroundARGB,
		Frameless:       true,
	})
	if runErr != nil {
		log.Fatal(runErr)
	}
}

// workspaceDir returns the explicitly requested workspace directory from $APEXCODE_WORKSPACE.
// It intentionally never falls back to os.Getwd() so launching ApexCode or ApexCode Canary
// from a shortcut, terminal, or home folder never auto-creates an unwanted workspace.
func workspaceDir() string {
	dir := strings.TrimSpace(os.Getenv("APEXCODE_WORKSPACE"))
	if dir == "" {
		return ""
	}
	clean := filepath.Clean(dir)
	if clean == filepath.Dir(clean) {
		return ""
	}
	return clean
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
