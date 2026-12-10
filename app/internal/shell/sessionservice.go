package shell

import "context"

// SessionService is the multi-thread ACP service bound to the frontend. Its Wails binding names are
// "apex/app/internal/shell.SessionService.<Method>"; an error rejects the frontend promise with its message. Every
// thread-scoped method takes the threadId first. Live updates arrive as EventSession (per thread) and
// EventThreadsChanged (the roster).
type SessionService struct {
	m *SessionManager
}

func NewSessionService(m *SessionManager) *SessionService { return &SessionService{m: m} }

// ListAgents lists the harnesses CreateThread accepts and whether each is installed.
func (s *SessionService) ListAgents() []AgentInfo { return s.m.Agents() }

// CheckHarnessHealth probes registered harnesses concurrently for binary resolution, version, and non-intrusive auth
// readiness hints.
func (s *SessionService) CheckHarnessHealth() []HarnessHealth {
	return s.m.CheckHarnessHealth(context.Background())
}

// ListThreads returns the roster and its current version.
func (s *SessionService) ListThreads() ThreadRoster { return s.m.Roster() }

// CreateThread launches a new top-level thread in a workspace and returns at once with it starting.
func (s *SessionService) CreateThread(req CreateThreadRequest) (ThreadInfo, error) {
	return s.m.CreateThread(req)
}

// RestartThread starts a stopped or failed thread again, with an empty history; it returns at once.
func (s *SessionService) RestartThread(threadID string) (ThreadInfo, error) {
	return s.m.RestartThread(threadID)
}

// ResumeThread starts a stopped or failed thread again while keeping its scrollback history; it uses ACP session/load
// when supported and falls back cleanly to session/new otherwise.
func (s *SessionService) ResumeThread(threadID string) (ThreadInfo, error) {
	return s.m.ResumeThread(threadID)
}

// StopThread ends a thread's agent process; the thread and its history stay.
func (s *SessionService) StopThread(threadID string) error { return s.m.StopThread(threadID) }

// ArchiveThread stops a thread's agent process and dismisses it from the active sidebar roster while keeping its
// transcript and scratch directory for later restoration.
func (s *SessionService) ArchiveThread(threadID string) error { return s.m.ArchiveThread(threadID) }

// UnarchiveThread restores an archived thread back into the active roster in stopped state.
func (s *SessionService) UnarchiveThread(threadID string) (ThreadInfo, error) {
	return s.m.UnarchiveThread(threadID)
}

// CloseThread stops a thread and permanently removes it from the roster, deleting its transcript and scratch dir.
func (s *SessionService) CloseThread(threadID string) error { return s.m.CloseThread(threadID) }

// RenameThread retitles a thread.
func (s *SessionService) RenameThread(threadID, title string) error {
	return s.m.RenameThread(threadID, title)
}

// SendPrompt starts a turn. It is refused unless the thread is idle.
func (s *SessionService) SendPrompt(threadID, text string) error {
	return s.m.SendPrompt(threadID, text)
}

// CancelTurn cancels the thread's running turn; with none running it does nothing.
func (s *SessionService) CancelTurn(threadID string) error { return s.m.CancelTurn(threadID) }

// RespondPermission answers one of the thread's pending permission requests.
func (s *SessionService) RespondPermission(threadID string, resp PermissionResponse) error {
	return s.m.RespondPermission(threadID, resp)
}

// GetThreadSnapshot returns the thread's status, pending permissions and compacted history.
func (s *SessionService) GetThreadSnapshot(threadID string) (SessionSnapshot, error) {
	return s.m.Snapshot(threadID)
}

// ClearEvents empties the thread's history.
func (s *SessionService) ClearEvents(threadID string) error { return s.m.ClearEvents(threadID) }

// ServiceShutdown ends every agent process when the app quits. Wails calls it; it is not bound.
func (s *SessionService) ServiceShutdown() error {
	s.m.Shutdown()
	return nil
}
