package shell

// WorkspaceService is the workspace registry bound to the frontend. Its Wails binding names are
// "apex/app/internal/shell.WorkspaceService.<Method>"; an error rejects the frontend promise with its message.
// Changes also arrive as EventWorkspacesChanged.
type WorkspaceService struct {
	reg      *WorkspaceRegistry
	sessions *SessionManager
}

func NewWorkspaceService(reg *WorkspaceRegistry, sessions *SessionManager) *WorkspaceService {
	return &WorkspaceService{reg: reg, sessions: sessions}
}

// ListWorkspaces returns the workspaces, pinned first.
func (s *WorkspaceService) ListWorkspaces() []WorkspaceEntry { return s.reg.List() }

// AddWorkspace registers a single repo, several repos or a plain directory.
func (s *WorkspaceService) AddWorkspace(req AddWorkspaceRequest) (WorkspaceEntry, error) {
	return s.reg.Add(req)
}

// RemoveWorkspace unregisters a workspace; it is refused while any thread belongs to it.
func (s *WorkspaceService) RemoveWorkspace(id string) error { return s.sessions.RemoveWorkspace(id) }

// PinWorkspace pins or unpins a workspace.
func (s *WorkspaceService) PinWorkspace(id string, pinned bool) error { return s.reg.Pin(id, pinned) }

// RenameWorkspace renames a workspace.
func (s *WorkspaceService) RenameWorkspace(id, name string) error { return s.reg.Rename(id, name) }

// GetActiveWorkspace returns the persisted active workspace id, or "" when none exists.
func (s *WorkspaceService) GetActiveWorkspace() string { return s.reg.ActiveID() }

// SetActiveWorkspace records id as the active workspace and persists it.
func (s *WorkspaceService) SetActiveWorkspace(id string) error { return s.reg.SetActive(id) }

// ServiceShutdown flushes pending workspace persistence when the app quits. Wails calls it; it is not bound.
func (s *WorkspaceService) ServiceShutdown() error {
	s.reg.mu.Lock()
	st := s.reg.store
	s.reg.mu.Unlock()
	if st != nil {
		_ = st.Flush()
	}
	return nil
}
