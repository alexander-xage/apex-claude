package shell

// AppService is the Go service bound to the frontend. Its Wails binding names are
// "apex/app/internal/shell.AppService.<Method>"; an error rejects the frontend promise with its message.
type AppService struct {
	windows *WindowManager
	dir     string // where the workspace is resolved from
}

func NewAppService(windows *WindowManager, dir string) *AppService {
	return &AppService{windows: windows, dir: dir}
}

// GetWorkspaceInfo returns the apex paths of the workspace, as `apex where --json` reports them.
func (s *AppService) GetWorkspaceInfo() (WorkspaceInfo, error) { return Workspace(s.dir) }

// ListWindows returns the open windows, main first.
func (s *AppService) ListWindows() []WindowInfo { return s.windows.List() }

// SpawnSecondaryWindow opens a secondary window; an empty title becomes "Window <id>".
func (s *AppService) SpawnSecondaryWindow(title string) (WindowInfo, error) {
	return s.windows.Spawn(title)
}

// FocusWindow brings a window to the front.
func (s *AppService) FocusWindow(id string) error { return s.windows.Focus(id) }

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

// ServiceShutdown stops re-dock churn while windows are torn down and saves window bounds. Wails calls it; it is
// not bound.
func (s *AppService) ServiceShutdown() error {
	s.windows.Shutdown()
	return nil
}
