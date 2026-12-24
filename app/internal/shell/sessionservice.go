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
// transcript and projectless session directory for later restoration.
func (s *SessionService) ArchiveThread(threadID string) error { return s.m.ArchiveThread(threadID) }

// UnarchiveThread restores an archived thread back into the active roster in stopped state.
func (s *SessionService) UnarchiveThread(threadID string) (ThreadInfo, error) {
	return s.m.UnarchiveThread(threadID)
}

// CloseThread stops a thread and permanently removes it from the roster, deleting its transcript while preserving
// any persisted projectless session directory on disk.
func (s *SessionService) CloseThread(threadID string) error { return s.m.CloseThread(threadID) }

// RenameThread retitles a thread.
func (s *SessionService) RenameThread(threadID, title string) error {
	return s.m.RenameThread(threadID, title)
}

// SendPrompt starts a turn. It is refused unless the thread is idle.
func (s *SessionService) SendPrompt(threadID, text string) error {
	return s.m.SendPrompt(threadID, text)
}

// SendPromptWithFiles starts a turn with attached workspace file paths embedded as ACP resource blocks.
func (s *SessionService) SendPromptWithFiles(threadID, text string, files []string) error {
	return s.m.SendPromptWithFiles(threadID, text, files)
}

// SubmitPrompt sends a prompt immediately when idle, or queues (soft), steers (hard),
// or cancels immediately (interrupt) when the thread is busy.
func (s *SessionService) SubmitPrompt(threadID, text string, files []string, mode PromptDeliveryMode) (SubmitPromptResult, error) {
	return s.m.SubmitPrompt(threadID, text, files, mode)
}

// RunShellCommand executes a user-initiated `!` shell command in the thread's current working directory.
func (s *SessionService) RunShellCommand(threadID, command string) (ShellCommandResult, error) {
	return s.m.RunShellCommand(threadID, command)
}

// CancelShellCommand aborts a running `!` shell command (or all running shell commands when toolCallID is empty).
func (s *SessionService) CancelShellCommand(threadID, toolCallID string) error {
	return s.m.CancelShellCommand(threadID, toolCallID)
}

// UpdateQueuedPrompt promotes or demotes a queued prompt's delivery mode (soft | hard | interrupt).
func (s *SessionService) UpdateQueuedPrompt(threadID, queueID string, mode PromptDeliveryMode) error {
	return s.m.UpdateQueuedPrompt(threadID, queueID, mode)
}

// RemoveQueuedPrompt removes one queued prompt by ID and returns its contents.
func (s *SessionService) RemoveQueuedPrompt(threadID, queueID string) (QueuedPromptItem, error) {
	return s.m.RemoveQueuedPrompt(threadID, queueID)
}

// ClearPromptQueue removes all queued prompts on a thread.
func (s *SessionService) ClearPromptQueue(threadID string) error {
	return s.m.ClearPromptQueue(threadID)
}

// ResumePromptQueue unpauses the prompt queue and immediately starts the next prompt if idle.
func (s *SessionService) ResumePromptQueue(threadID string) error {
	return s.m.ResumePromptQueue(threadID)
}

// ListThreadFiles searches files inside the thread's cwd for @file autocomplete.
func (s *SessionService) ListThreadFiles(threadID, query string) ([]FileMatch, error) {
	return s.m.ListThreadFiles(threadID, query)
}

// CancelTurn cancels the thread's running turn; with none running it does nothing.
func (s *SessionService) CancelTurn(threadID string) error { return s.m.CancelTurn(threadID) }

// RespondPermission answers one of the thread's pending permission requests.
func (s *SessionService) RespondPermission(threadID string, resp PermissionResponse) error {
	return s.m.RespondPermission(threadID, resp)
}

// SetMode switches the active thread's ACP permission/operation mode.
func (s *SessionService) SetMode(threadID, modeID string) error {
	return s.m.SetMode(threadID, modeID)
}

// SetModel switches the active thread's ACP model.
func (s *SessionService) SetModel(threadID, modelID string) error {
	return s.m.SetModel(threadID, modelID)
}

// SetConfigOption updates one ACP session config option (e.g. model, thought_level, mode).
func (s *SessionService) SetConfigOption(threadID, configID, value string) error {
	return s.m.SetConfigOption(threadID, configID, value)
}

// SetUltracode toggles Claude Ultracode mode on a thread.
func (s *SessionService) SetUltracode(threadID string, enabled bool) error {
	return s.m.SetUltracode(threadID, enabled)
}

// GetThreadSnapshot returns the thread's status, pending permissions and compacted history.
func (s *SessionService) GetThreadSnapshot(threadID string) (SessionSnapshot, error) {
	return s.m.Snapshot(threadID)
}

// LoadThreadHistory returns one page of older archived events (seq < beforeSeq) from a thread's full archive.
func (s *SessionService) LoadThreadHistory(threadID string, beforeSeq int64, limit int) (ThreadHistoryPage, error) {
	return s.m.LoadThreadHistory(threadID, beforeSeq, limit)
}

// GetAgySwarm returns the parsed native Antigravity /swarm state for a thread.
func (s *SessionService) GetAgySwarm(threadID string) (AgySwarmSnapshot, error) {
	return s.m.GetAgySwarm(threadID)
}

// ListAgySwarms returns snapshots for every non-archived agy thread with an on-disk swarm.
func (s *SessionService) ListAgySwarms() []AgySwarmSnapshot {
	return s.m.ListAgySwarms()
}

// GetAgySwarmMemberLog returns the last 60 steps from a swarm member's transcript.jsonl.
func (s *SessionService) GetAgySwarmMemberLog(threadID, memberName string) ([]AgySwarmLogEntry, error) {
	return s.m.GetAgySwarmMemberLog(threadID, memberName)
}

// GetAgyConversationLog returns recent steps from a native Antigravity subagent's transcript.jsonl.
func (s *SessionService) GetAgyConversationLog(threadID, conversationID string) ([]AgySwarmLogEntry, error) {
	return s.m.GetAgyConversationLog(threadID, conversationID)
}

// ClearEvents empties the thread's history.
func (s *SessionService) ClearEvents(threadID string) error { return s.m.ClearEvents(threadID) }

// ServiceShutdown ends every agent process when the app quits. Wails calls it; it is not bound.
func (s *SessionService) ServiceShutdown() error {
	s.m.Shutdown()
	return nil
}
