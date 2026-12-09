package shell

// SessionService is the CP1 single-session ACP service bound to the frontend. Its Wails binding names are
// "apex/app/internal/shell.SessionService.<Method>"; an error rejects the frontend promise with its message. Live
// updates arrive as EventSession events.
type SessionService struct {
	m *SessionManager
}

func NewSessionService(m *SessionManager) *SessionService { return &SessionService{m: m} }

// StartSession launches a harness (default agy) in cwd (default the workspace root) and returns once the session is
// idle. It is refused unless the session is stopped or in error.
func (s *SessionService) StartSession(req StartSessionRequest) (SessionSnapshot, error) {
	return s.m.Start(req)
}

// StopSession ends the session and its agent process. The history stays.
func (s *SessionService) StopSession() error {
	s.m.Stop()
	return nil
}

// SendPrompt starts a turn. It is refused unless the session is idle.
func (s *SessionService) SendPrompt(text string) error { return s.m.SendPrompt(text) }

// CancelTurn cancels the running turn; with none running it does nothing.
func (s *SessionService) CancelTurn() error { return s.m.CancelTurn() }

// RespondPermission answers a pending permission request with one of its options.
func (s *SessionService) RespondPermission(req PermissionResponse) error {
	return s.m.RespondPermission(req)
}

// GetSessionSnapshot returns the status, pending permissions and compacted history.
func (s *SessionService) GetSessionSnapshot() SessionSnapshot { return s.m.Snapshot() }

// ClearEvents empties the history.
func (s *SessionService) ClearEvents() { s.m.ClearEvents() }

// ListAgents lists the harnesses StartSession accepts.
func (s *SessionService) ListAgents() []AgentInfo { return s.m.Agents() }

// ServiceShutdown ends the agent process when the app quits. Wails calls it; it is not bound.
func (s *SessionService) ServiceShutdown() error {
	s.m.Stop()
	return nil
}
