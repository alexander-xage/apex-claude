package shell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"apex/app/internal/mcpbroker"
)

// SetAppService attaches AppService so the in-process MCP broker can inspect and configure ApexCode settings,
// windows, workspaces, and global MCP servers.
func (m *SessionManager) SetAppService(appSvc *AppService) {
	m.regMu.Lock()
	m.appSvc = appSvc
	m.regMu.Unlock()
}

func (m *SessionManager) appService() *AppService {
	m.regMu.RLock()
	svc := m.appSvc
	m.regMu.RUnlock()
	return svc
}

func redactMCPServers(in []GlobalMCPServer) []GlobalMCPServer {
	out := make([]GlobalMCPServer, len(in))
	for i, srv := range in {
		cp := cloneGlobalMCPServer(srv)
		if len(cp.Env) > 0 {
			for k := range cp.Env {
				cp.Env[k] = "***"
			}
		}
		if len(cp.Headers) > 0 {
			for k := range cp.Headers {
				cp.Headers[k] = "***"
			}
		}
		out[i] = cp
	}
	return out
}

// GetAppState implements mcpbroker.Backend.
func (m *SessionManager) GetAppState(_ context.Context, callerThreadID string) (mcpbroker.AppStateResult, error) {
	if _, err := m.get(callerThreadID); err != nil {
		return mcpbroker.AppStateResult{}, err
	}

	m.regMu.RLock()
	appSvc := m.appSvc
	store := m.store
	mcpStore := m.mcpStore
	harnesses := m.harnesses
	m.regMu.RUnlock()

	var (
		stateDir   string
		guidePath  string
		activeWS   string
		uiPrefs    UIPrefs = DefaultUIPrefs()
		wsEntries  []WorkspaceEntry
		winList    []WindowInfo
		mcpList    []GlobalMCPServer
		harnessOut []ManagedHarnessStatus
		modelsOut  *ModelRepositorySnapshot
	)
	if store != nil {
		stateDir = store.Dir()
		if stateDir != "" {
			guidePath = filepath.Join(stateDir, AppGuideFilename)
		}
		uiPrefs = store.UIState("").Prefs
	}
	if m.workspaces != nil {
		activeWS = m.workspaces.ActiveID()
		wsEntries = m.workspaces.List()
	}
	if appSvc != nil {
		if appSvc.windows != nil {
			winList = appSvc.windows.List()
		}
		if appSvc.store != nil {
			uiPrefs = appSvc.store.UIState(activeWS).Prefs
			if stateDir == "" && appSvc.store.Dir() != "" {
				stateDir = appSvc.store.Dir()
				guidePath = filepath.Join(stateDir, AppGuideFilename)
			}
		}
		if appSvc.mcpStore != nil {
			mcpList = redactMCPServers(appSvc.mcpStore.List())
		}
	} else if mcpStore != nil {
		mcpList = redactMCPServers(mcpStore.List())
	}
	if harnesses != nil {
		harnessOut = harnesses.ListHarnesses()
		snap := harnesses.ListModels()
		modelsOut = &snap
	}

	return mcpbroker.AppStateResult{
		StateDir:          stateDir,
		GuidePath:         guidePath,
		ActiveWorkspaceID: activeWS,
		UIPrefs:           uiPrefs,
		Workspaces:        wsEntries,
		Windows:           winList,
		MCPServers:        mcpList,
		Harnesses:         harnessOut,
		Models:            modelsOut,
	}, nil
}

// ConfigureSettings implements mcpbroker.Backend. It merges provided fields onto the current UIPrefs, validates,
// persists, updates native zoom, and broadcasts EventUIPrefsChanged across all open windows.
func (m *SessionManager) ConfigureSettings(_ context.Context, callerThreadID string, args mcpbroker.ConfigureSettingsArgs) (mcpbroker.ConfigureSettingsResult, error) {
	caller, err := m.get(callerThreadID)
	if err != nil {
		return mcpbroker.ConfigureSettingsResult{}, err
	}
	if isolated, _, _, _ := m.threadIsolationContext(caller); isolated {
		return mcpbroker.ConfigureSettingsResult{}, errors.New("configure_settings is denied for sandboxed or non-local threads")
	}

	appSvc := m.appService()
	m.regMu.RLock()
	store := m.store
	m.regMu.RUnlock()
	if appSvc != nil && appSvc.store != nil {
		store = appSvc.store
	}
	if store == nil {
		return mcpbroker.ConfigureSettingsResult{}, errors.New("settings store is not available")
	}

	cur := store.UIState("").Prefs
	next := normalizeUIPrefs(cur)

	if args.Theme != nil {
		next.Theme = strings.TrimSpace(*args.Theme)
	}
	if args.FontSize != nil {
		next.FontSize = *args.FontSize
	}
	if args.UIScale != nil {
		next.UIScale = *args.UIScale
	}
	if args.ShowSystemLogs != nil {
		next.ShowSystemLogs = *args.ShowSystemLogs
	}
	if args.DefaultHarness != nil {
		next.DefaultHarness = strings.TrimSpace(*args.DefaultHarness)
	}
	if args.LeftSidebarCollapsed != nil {
		next.LeftSidebarCollapsed = *args.LeftSidebarCollapsed
	}
	if args.RightSidebarCollapsed != nil {
		next.RightSidebarCollapsed = *args.RightSidebarCollapsed
	}
	if args.SidebarPlacement != nil {
		p := next.SidebarPlacement
		if args.SidebarPlacement.Workspaces != nil {
			p.Workspaces = strings.TrimSpace(*args.SidebarPlacement.Workspaces)
		}
		if args.SidebarPlacement.Threads != nil {
			p.Threads = strings.TrimSpace(*args.SidebarPlacement.Threads)
		}
		if args.SidebarPlacement.Apex != nil {
			p.Apex = strings.TrimSpace(*args.SidebarPlacement.Apex)
		}
		if args.SidebarPlacement.Windows != nil {
			p.Windows = strings.TrimSpace(*args.SidebarPlacement.Windows)
		}
		next.SidebarPlacement = normalizeSidebarPlacement(p)
	}
	if len(args.ACPPrefs) > 0 {
		merged := map[string]ACPUIPrefs{}
		for k, v := range next.ACPPrefs {
			merged[k] = v
		}
		for k, patch := range args.ACPPrefs {
			id := strings.TrimSpace(k)
			if id == "" {
				continue
			}
			entry := merged[id]
			if patch.DefaultModel != nil {
				entry.DefaultModel = strings.TrimSpace(*patch.DefaultModel)
			}
			if patch.DefaultEffort != nil {
				entry.DefaultEffort = NormalizeEffort(*patch.DefaultEffort)
			}
			if patch.ShowThoughts != nil {
				b := *patch.ShowThoughts
				entry.ShowThoughts = &b
			}
			if patch.AutoExpandTools != nil {
				entry.AutoExpandTools = *patch.AutoExpandTools
			}
			if patch.MidRunDelivery != nil {
				entry.MidRunDelivery = normalizeMidRunDelivery(*patch.MidRunDelivery)
			}
			merged[id] = entry
		}
		next.ACPPrefs = normalizeACPPrefs(merged)
	}

	if appSvc != nil {
		if err := appSvc.SaveUIPrefs(next); err != nil {
			return mcpbroker.ConfigureSettingsResult{}, err
		}
	} else {
		if err := store.SaveUIPrefs(next); err != nil {
			return mcpbroker.ConfigureSettingsResult{}, err
		}
	}

	return mcpbroker.ConfigureSettingsResult{
		UIPrefs: store.UIState("").Prefs,
	}, nil
}

// ManageAppWindow implements mcpbroker.Backend.
func (m *SessionManager) ManageAppWindow(_ context.Context, callerThreadID string, args mcpbroker.ManageAppWindowArgs) (mcpbroker.ManageAppWindowResult, error) {
	if _, err := m.get(callerThreadID); err != nil {
		return mcpbroker.ManageAppWindowResult{}, err
	}
	action := strings.ToLower(strings.TrimSpace(args.Action))
	appSvc := m.appService()

	switch action {
	case "spawn_secondary":
		if appSvc == nil || appSvc.windows == nil {
			return mcpbroker.ManageAppWindowResult{}, errors.New("window manager is not available")
		}
		win, err := appSvc.SpawnSecondaryWindow(strings.TrimSpace(args.Title))
		if err != nil {
			return mcpbroker.ManageAppWindowResult{}, err
		}
		return mcpbroker.ManageAppWindowResult{Action: action, OK: true, Window: win}, nil

	case "focus_window":
		if appSvc == nil || appSvc.windows == nil {
			return mcpbroker.ManageAppWindowResult{}, errors.New("window manager is not available")
		}
		id := strings.TrimSpace(args.WindowID)
		if id == "" {
			return mcpbroker.ManageAppWindowResult{}, errors.New("focus_window requires windowId")
		}
		if err := appSvc.FocusWindow(id); err != nil {
			return mcpbroker.ManageAppWindowResult{}, err
		}
		return mcpbroker.ManageAppWindowResult{Action: action, OK: true}, nil

	case "close_window":
		if appSvc == nil || appSvc.windows == nil {
			return mcpbroker.ManageAppWindowResult{}, errors.New("window manager is not available")
		}
		id := strings.TrimSpace(args.WindowID)
		if id == "" {
			return mcpbroker.ManageAppWindowResult{}, errors.New("close_window requires windowId")
		}
		if err := appSvc.CloseWindow(id); err != nil {
			return mcpbroker.ManageAppWindowResult{}, err
		}
		return mcpbroker.ManageAppWindowResult{Action: action, OK: true}, nil

	case "detach_thread":
		if appSvc == nil || appSvc.windows == nil {
			return mcpbroker.ManageAppWindowResult{}, errors.New("window manager is not available")
		}
		tid := strings.TrimSpace(args.ThreadID)
		if tid == "" {
			return mcpbroker.ManageAppWindowResult{}, errors.New("detach_thread requires threadId")
		}
		win, err := appSvc.DetachThread(tid)
		if err != nil {
			return mcpbroker.ManageAppWindowResult{}, err
		}
		return mcpbroker.ManageAppWindowResult{Action: action, OK: true, Window: win}, nil

	case "redock_thread":
		if appSvc == nil || appSvc.windows == nil {
			return mcpbroker.ManageAppWindowResult{}, errors.New("window manager is not available")
		}
		tid := strings.TrimSpace(args.ThreadID)
		if tid == "" {
			return mcpbroker.ManageAppWindowResult{}, errors.New("redock_thread requires threadId")
		}
		if err := appSvc.RedockThread(tid); err != nil {
			return mcpbroker.ManageAppWindowResult{}, err
		}
		return mcpbroker.ManageAppWindowResult{Action: action, OK: true}, nil

	case "set_active_workspace":
		if m.workspaces == nil {
			return mcpbroker.ManageAppWindowResult{}, errors.New("workspace registry is not available")
		}
		wsID := strings.TrimSpace(args.WorkspaceID)
		if wsID == "" {
			return mcpbroker.ManageAppWindowResult{}, errors.New("set_active_workspace requires workspaceId")
		}
		if err := m.workspaces.SetActive(wsID); err != nil {
			return mcpbroker.ManageAppWindowResult{}, err
		}
		return mcpbroker.ManageAppWindowResult{Action: action, OK: true, ActiveWorkspaceID: wsID}, nil

	default:
		return mcpbroker.ManageAppWindowResult{}, fmt.Errorf("unknown manage_app_window action %q", args.Action)
	}
}

// ManageMCPServers implements mcpbroker.Backend.
func (m *SessionManager) ManageMCPServers(_ context.Context, callerThreadID string, args mcpbroker.ManageMCPServersArgs) (mcpbroker.ManageMCPServersResult, error) {
	caller, err := m.get(callerThreadID)
	if err != nil {
		return mcpbroker.ManageMCPServersResult{}, err
	}
	appSvc := m.appService()
	m.regMu.RLock()
	mcpStore := m.mcpStore
	m.regMu.RUnlock()
	if appSvc != nil && appSvc.mcpStore != nil {
		mcpStore = appSvc.mcpStore
	}
	if mcpStore == nil {
		return mcpbroker.ManageMCPServersResult{}, errors.New("global MCP server store is not available")
	}

	action := strings.ToLower(strings.TrimSpace(args.Action))
	if action == "save" || action == "toggle" || action == "delete" {
		if isolated, _, _, _ := m.threadIsolationContext(caller); isolated {
			return mcpbroker.ManageMCPServersResult{}, errors.New("manage_mcp_servers mutations are denied for sandboxed or non-local threads")
		}
	}
	switch action {
	case "list":
		return mcpbroker.ManageMCPServersResult{
			Action:  action,
			Servers: redactMCPServers(mcpStore.List()),
		}, nil

	case "save":
		enabled := true
		if args.Enabled != nil {
			enabled = *args.Enabled
		}
		srv := GlobalMCPServer{
			ID:        strings.TrimSpace(args.ID),
			Name:      strings.TrimSpace(args.Name),
			Transport: strings.TrimSpace(args.Transport),
			Enabled:   enabled,
			Command:   strings.TrimSpace(args.Command),
			Args:      args.Args,
			Env:       args.Env,
			URL:       strings.TrimSpace(args.URL),
			Headers:   args.Headers,
		}
		var (
			list []GlobalMCPServer
			err  error
		)
		if appSvc != nil {
			list, err = appSvc.SaveMCPServer(srv)
		} else {
			list, err = mcpStore.Save(srv)
		}
		if err != nil {
			return mcpbroker.ManageMCPServersResult{}, err
		}
		return mcpbroker.ManageMCPServersResult{Action: action, Servers: redactMCPServers(list)}, nil

	case "toggle":
		id := strings.TrimSpace(args.ID)
		if id == "" || args.Enabled == nil {
			return mcpbroker.ManageMCPServersResult{}, errors.New("toggle requires id and enabled")
		}
		var (
			list []GlobalMCPServer
			err  error
		)
		if appSvc != nil {
			list, err = appSvc.ToggleMCPServer(id, *args.Enabled)
		} else {
			list, err = mcpStore.SetEnabled(id, *args.Enabled)
		}
		if err != nil {
			return mcpbroker.ManageMCPServersResult{}, err
		}
		return mcpbroker.ManageMCPServersResult{Action: action, Servers: redactMCPServers(list)}, nil

	case "delete":
		id := strings.TrimSpace(args.ID)
		if id == "" {
			return mcpbroker.ManageMCPServersResult{}, errors.New("delete requires id")
		}
		var (
			list []GlobalMCPServer
			err  error
		)
		if appSvc != nil {
			list, err = appSvc.DeleteMCPServer(id)
		} else {
			list, err = mcpStore.Delete(id)
		}
		if err != nil {
			return mcpbroker.ManageMCPServersResult{}, err
		}
		return mcpbroker.ManageMCPServersResult{Action: action, Servers: redactMCPServers(list)}, nil

	default:
		return mcpbroker.ManageMCPServersResult{}, fmt.Errorf("unknown manage_mcp_servers action %q", args.Action)
	}
}

// ReadApexCodeGuide implements mcpbroker.Backend as a passive on-demand guide reader.
func (m *SessionManager) ReadApexCodeGuide(_ context.Context, callerThreadID string, args mcpbroker.ReadApexCodeGuideArgs) (mcpbroker.ReadApexCodeGuideResult, error) {
	if _, err := m.get(callerThreadID); err != nil {
		return mcpbroker.ReadApexCodeGuideResult{}, err
	}
	topic, content := ApexCodeGuide(args.Topic)
	var guidePath string
	m.regMu.RLock()
	st := m.store
	m.regMu.RUnlock()
	if st != nil && st.Dir() != "" {
		guidePath = filepath.Join(st.Dir(), AppGuideFilename)
	}
	return mcpbroker.ReadApexCodeGuideResult{
		Topic:     topic,
		Topics:    append([]string(nil), AppGuideTopics...),
		GuidePath: guidePath,
		Content:   content,
	}, nil
}

// OpenFile implements mcpbroker.Backend. It resolves path (relative to the caller thread's cwd when not absolute),
// verifies that it exists, and emits EventOpenFile so ApexCode opens it in a File Browser tab.
func (m *SessionManager) OpenFile(_ context.Context, callerThreadID string, args mcpbroker.OpenFileArgs) (mcpbroker.OpenFileResult, error) {
	th, err := m.get(callerThreadID)
	if err != nil {
		return mcpbroker.OpenFileResult{}, err
	}
	baseCwd := th.info().Cwd
	if isolated, _, callerWS, _ := m.threadIsolationContext(th); isolated {
		if callerWS == "" || m.workspaces == nil {
			return mcpbroker.OpenFileResult{}, errors.New("open_file denied: isolated thread has no workspace roots")
		}
		roots, rerr := m.workspaces.roots(callerWS)
		if rerr != nil {
			return mcpbroker.OpenFileResult{}, rerr
		}
		if cerr := checkPathWithinWorkspaceRoots(args.Path, baseCwd, roots); cerr != nil {
			return mcpbroker.OpenFileResult{}, cerr
		}
	}
	return m.OpenFileInUI(args.Path, baseCwd, args.Mode, args.Title, callerThreadID)
}

func checkPathWithinWorkspaceRoots(rawPath, baseCwd string, roots []string) error {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return errors.New("open_file requires non-empty path")
	}
	candidate := trimmed
	if !filepath.IsAbs(candidate) && candidate != "~" && !strings.HasPrefix(candidate, "~/") && !strings.HasPrefix(candidate, `~\`) {
		if base := strings.TrimSpace(baseCwd); base != "" {
			candidate = filepath.Join(base, candidate)
		}
	}
	resolved, err := expandCleanPath(candidate)
	if err != nil {
		return err
	}
	realPath, err := filepath.EvalSymlinks(resolved)
	if err != nil {
		return fmt.Errorf("open_file stat %q: %w", resolved, err)
	}
	for _, r := range roots {
		canonRoot, rerr := canonicalDir(r)
		if rerr != nil {
			continue
		}
		rel, relErr := filepath.Rel(canonRoot, realPath)
		if relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return nil
		}
	}
	return fmt.Errorf("%w: %s", ErrCwdOutsideWorkspace, rawPath)
}

// OpenFileInUI resolves rawPath (relative to baseCwd when not absolute) and emits EventOpenFile to the UI.
func (m *SessionManager) OpenFileInUI(rawPath, baseCwd, rawMode, rawTitle, threadID string) (mcpbroker.OpenFileResult, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return mcpbroker.OpenFileResult{}, errors.New("open_file requires non-empty path")
	}
	mode := strings.ToLower(strings.TrimSpace(rawMode))
	if mode == "" {
		mode = "tab"
	}
	if mode != "tab" && mode != "split" {
		return mcpbroker.OpenFileResult{}, fmt.Errorf("invalid mode %q: must be \"tab\" or \"split\"", rawMode)
	}

	candidate := trimmed
	if !filepath.IsAbs(candidate) && candidate != "~" && !strings.HasPrefix(candidate, "~/") && !strings.HasPrefix(candidate, `~\`) {
		if base := strings.TrimSpace(baseCwd); base != "" {
			candidate = filepath.Join(base, candidate)
		}
	}
	resolved, err := expandCleanPath(candidate)
	if err != nil {
		return mcpbroker.OpenFileResult{}, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return mcpbroker.OpenFileResult{}, fmt.Errorf("open_file stat %q: %w", resolved, err)
	}

	rootPath := resolved
	filePath := ""
	isDir := info.IsDir()
	if !isDir {
		rootPath = filepath.Dir(resolved)
		filePath = resolved
	}

	if m.emitter != nil {
		m.emitter.Emit(EventOpenFile, OpenFileEvent{
			RootPath: rootPath,
			FilePath: filePath,
			Title:    strings.TrimSpace(rawTitle),
			Mode:     mode,
			ThreadID: threadID,
		})
	}

	return mcpbroker.OpenFileResult{
		OK:       true,
		Path:     resolved,
		RootPath: rootPath,
		IsDir:    isDir,
		Mode:     mode,
	}, nil
}
