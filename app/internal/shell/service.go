package shell

// AppService is the Go service bound to the frontend. Its Wails binding names are
// "apex/app/internal/shell.AppService.<Method>"; an error rejects the frontend promise with its message.
type AppService struct {
	windows    *WindowManager
	dir        string // where the workspace is resolved from
	store      *StateStore
	mcpStore   *MCPStore
	workspaces *WorkspaceRegistry
	emitter    Emitter
}

func NewAppService(windows *WindowManager, dir string) *AppService {
	return &AppService{windows: windows, dir: dir, store: NewStateStore(""), mcpStore: NewMCPStore("")}
}

// SetMCPStore attaches the persistent global MCP server store.
func (s *AppService) SetMCPStore(store *MCPStore) {
	if store != nil {
		s.mcpStore = store
	}
}

// SetStateStore attaches the persistent StateStore, WorkspaceRegistry (for activeWorkspaceId), and Emitter (for
// broadcasting EventUIPrefsChanged across windows).
func (s *AppService) SetStateStore(store *StateStore, workspaces *WorkspaceRegistry, emitter Emitter) {
	if store != nil {
		s.store = store
	}
	s.workspaces = workspaces
	s.emitter = emitter
}

// GetWorkspaceInfo returns the apex paths of the workspace, as `apex where --json` reports them.
func (s *AppService) GetWorkspaceInfo() (WorkspaceInfo, error) { return Workspace(s.dir) }

// ListWindows returns the open windows, main first.
func (s *AppService) ListWindows() []WindowInfo { return s.windows.List() }

// SpawnSecondaryWindow opens a secondary window; an empty title becomes "Window <id>".
func (s *AppService) SpawnSecondaryWindow(title string) (WindowInfo, error) {
	return s.windows.Spawn(title)
}

// OpenSettingsWindow opens the singleton Settings window, or focuses it and navigates to tab when already open.
func (s *AppService) OpenSettingsWindow(tab string) (WindowInfo, error) {
	return s.windows.OpenSettingsWindow(tab)
}

// FocusWindow brings a window to the front.
func (s *AppService) FocusWindow(id string) error { return s.windows.Focus(id) }

// WindowController is optionally implemented by the native window host for frameless OS chrome controls.
type WindowController interface {
	MinimizeWindow(id string) error
	ToggleMaximizeWindow(id string) error
	Quit()
}

// MinimizeWindow minimizes the native window with id (e.g. "main" or a secondary/detached window id).
func (s *AppService) MinimizeWindow(id string) error {
	if id == "" {
		id = MainID
	}
	if wc, ok := s.emitter.(WindowController); ok {
		return wc.MinimizeWindow(id)
	}
	return nil
}

// ToggleMaximizeWindow maximizes or restores the native window with id.
func (s *AppService) ToggleMaximizeWindow(id string) error {
	if id == "" {
		id = MainID
	}
	if wc, ok := s.emitter.(WindowController); ok {
		return wc.ToggleMaximizeWindow(id)
	}
	return nil
}

// QuitApp shuts down all windows and quits the desktop application cleanly.
func (s *AppService) QuitApp() {
	if wc, ok := s.emitter.(WindowController); ok {
		wc.Quit()
	}
}

// CloseWindow closes a secondary window; on a detached window it re-docks the thread. The main window is refused.
func (s *AppService) CloseWindow(id string) error { return s.windows.Close(id) }

// DetachThread pops a thread out into its own window and returns it. Detaching an already-detached thread focuses
// its window instead of opening another.
func (s *AppService) DetachThread(threadID string) (WindowInfo, error) {
	return s.windows.DetachThread(threadID)
}

// RedockThread closes a thread's detached window and focuses the main window; the thread keeps running. A thread
// that is not detached is left alone.
func (s *AppService) RedockThread(threadID string) error { return s.windows.RedockThread(threadID) }

// FocusThreadWindow brings a thread's detached window to the front.
func (s *AppService) FocusThreadWindow(threadID string) error {
	return s.windows.FocusThreadWindow(threadID)
}

// GetUIState returns the persisted active workspace ID, layout JSON, and UI preferences.
func (s *AppService) GetUIState() UIState {
	var activeID string
	if s.workspaces != nil {
		activeID = s.workspaces.ActiveID()
	}
	return s.store.UIState(activeID)
}

// SaveLayout validates and persists the main window's pane layout JSON.
func (s *AppService) SaveLayout(layoutJSON string) error {
	return s.store.SaveLayout(layoutJSON)
}

// SaveWindowLayout validates and persists a secondary or detached window's pane layout JSON.
func (s *AppService) SaveWindowLayout(windowID, layoutJSON string) error {
	return s.store.SaveWindowLayout(windowID, layoutJSON)
}

// ListMCPServers returns all configured global MCP servers.
func (s *AppService) ListMCPServers() []GlobalMCPServer {
	return s.mcpStore.List()
}

// SaveMCPServer creates or updates a global MCP server and broadcasts EventMCPServersChanged.
func (s *AppService) SaveMCPServer(srv GlobalMCPServer) ([]GlobalMCPServer, error) {
	list, err := s.mcpStore.Save(srv)
	if err != nil {
		return nil, err
	}
	if s.emitter != nil {
		s.emitter.Emit(EventMCPServersChanged, list)
	}
	return list, nil
}

// ToggleMCPServer enables or disables a global MCP server and broadcasts EventMCPServersChanged.
func (s *AppService) ToggleMCPServer(id string, enabled bool) ([]GlobalMCPServer, error) {
	list, err := s.mcpStore.SetEnabled(id, enabled)
	if err != nil {
		return nil, err
	}
	if s.emitter != nil {
		s.emitter.Emit(EventMCPServersChanged, list)
	}
	return list, nil
}

// DeleteMCPServer removes a global MCP server and broadcasts EventMCPServersChanged.
func (s *AppService) DeleteMCPServer(id string) ([]GlobalMCPServer, error) {
	list, err := s.mcpStore.Delete(id)
	if err != nil {
		return nil, err
	}
	if s.emitter != nil {
		s.emitter.Emit(EventMCPServersChanged, list)
	}
	return list, nil
}

// ZoomApplier is optionally implemented by the native window host to apply WebView zoom across all open windows.
type ZoomApplier interface {
	SetAllZoom(scale float64)
}

// SaveUIPrefs validates, persists, applies native WebView zoom, and broadcasts UI preferences to all open windows.
func (s *AppService) SaveUIPrefs(prefs UIPrefs) error {
	if err := s.store.SaveUIPrefs(prefs); err != nil {
		return err
	}
	normalized := normalizeUIPrefs(prefs)
	if z, ok := s.emitter.(ZoomApplier); ok {
		z.SetAllZoom(normalized.UIScale)
	}
	if s.emitter != nil {
		s.emitter.Emit(EventUIPrefsChanged, normalized)
	}
	return nil
}

// ServiceShutdown stops re-dock churn while windows are torn down and flushes window bounds and UI state. Wails calls
// it; it is not bound.
func (s *AppService) ServiceShutdown() error {
	s.windows.Shutdown()
	if s.store != nil {
		_ = s.store.Flush()
	}
	return nil
}
