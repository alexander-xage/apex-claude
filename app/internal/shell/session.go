package shell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"apex/app/internal/acp"
)

// Session errors; the frontend sees their messages as promise rejections.
var (
	ErrSessionActive     = errors.New("session already started")
	ErrNoSession         = errors.New("no active session")
	ErrSessionBusy       = errors.New("session busy")
	ErrEmptyPrompt       = errors.New("empty prompt")
	ErrUnknownPermission = errors.New("unknown permission request")
	ErrUnknownOption     = errors.New("unknown permission option")
	ErrCancelReserved    = errors.New("the cancelled outcome is reserved for CancelTurn")
	ErrStartAborted      = errors.New("session stopped while starting")
)

// Emitter delivers an event to the frontend. It must not block for long and must not call back into the manager.
// Host satisfies it.
type Emitter interface {
	Emit(event string, data any)
}

// ClientInfo is what ApexCode tells agents in initialize.
var ClientInfo = acp.Implementation{Name: "apexcode", Title: "ApexCode", Version: "0.1.0-dev"}

// handshakeTimeout bounds initialize plus session/new.
var handshakeTimeout = 2 * time.Minute

// SessionManager owns CP1's single ACP session: the agent process, the run state, pending permission requests and
// the compacted event history.
//
// Locking: emitMu is always taken before mu, and only around state changes, so events are emitted in seq order.
// Neither lock is ever held across a Client call, which may block on the agent; the agent's notifications arrive on
// the read goroutine and need both locks. gen increments whenever the current client is abandoned (Stop, a failed
// start, a crash), so callbacks and turn results from an abandoned client are dropped.
type SessionManager struct {
	emitter Emitter
	dir     string // default cwd
	lookup  func(id string) (acp.AgentConfig, error)
	branch  func(dir string) string
	now     func() time.Time

	emitMu sync.Mutex
	mu     sync.Mutex

	seq         int64
	ring        *eventRing
	gen         uint64
	state       RunState
	harness     string
	cwd         string
	branchName  string
	sessionID   string
	model       string
	mode        string
	errMsg      string
	client      *acp.Client
	startCancel context.CancelFunc
	pending     []*pendingPermission // FIFO
	permSeq     int
	cancelling  bool // CancelTurn ran during the current turn
}

type pendingPermission struct {
	req PermissionRequest
	ch  chan acp.RequestPermissionResponse // buffered; receives exactly one reply
}

// NewSessionManager makes a stopped manager whose sessions default to dir.
func NewSessionManager(emitter Emitter, dir string) *SessionManager {
	return &SessionManager{
		emitter: emitter,
		dir:     dir,
		lookup:  acp.Lookup,
		branch:  gitBranch,
		now:     time.Now,
		ring:    newEventRing(ringCap),
		state:   StateStopped,
	}
}

// update runs fn under both locks; fn changes state and returns the events that describe the change, which are
// stamped, recorded and emitted in order before update returns.
func (m *SessionManager) update(fn func() []SessionEvent) {
	m.emitMu.Lock()
	defer m.emitMu.Unlock()
	m.mu.Lock()
	evs := fn()
	ts := m.now().UTC().Format(time.RFC3339Nano)
	for i := range evs {
		m.seq++
		evs[i].Seq, evs[i].Timestamp = m.seq, ts
		if evs[i].SessionID == "" {
			evs[i].SessionID = m.sessionID
		}
		m.ring.add(evs[i])
	}
	m.mu.Unlock()
	for _, ev := range evs {
		m.emitter.Emit(EventSession, ev)
	}
}

func (m *SessionManager) stateEventLocked() SessionEvent {
	return SessionEvent{
		Kind: EvState, State: m.state, Harness: m.harness, Model: m.model, Branch: m.branchName, Cwd: m.cwd,
		PermissionMode: m.mode, Error: m.errMsg,
	}
}

// Snapshot returns the status, pending permissions and compacted history.
func (m *SessionManager) Snapshot() SessionSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	perms := make([]PermissionRequest, 0, len(m.pending))
	for _, p := range m.pending {
		perms = append(perms, p.req)
	}
	return SessionSnapshot{
		SessionID: m.sessionID, State: m.state, Harness: m.harness, Model: m.model, Branch: m.branchName, Cwd: m.cwd,
		PermissionMode: m.mode, Error: m.errMsg, LastSeq: m.seq, Truncated: m.ring.truncated,
		PendingPermissions: perms, Events: m.ring.snapshot(),
	}
}

// Agents lists the registry harnesses and whether each one's binary resolves.
func (m *SessionManager) Agents() []AgentInfo {
	var out []AgentInfo
	for _, a := range acp.Agents() {
		_, err := m.lookup(a.ID)
		out = append(out, AgentInfo{ID: a.ID, Name: a.Name, Available: err == nil})
	}
	return out
}

// Start launches the harness and completes initialize and session/new. It is allowed from stopped or error, empties
// the history, and blocks until the session is idle or has failed. Stop aborts it.
func (m *SessionManager) Start(req StartSessionRequest) (SessionSnapshot, error) {
	cfg, err := m.lookup(req.Harness)
	if err != nil {
		return SessionSnapshot{}, err
	}
	cwd, err := m.resolveCwd(req.Cwd)
	if err != nil {
		return SessionSnapshot{}, err
	}
	branch := m.branch(cwd)
	harness := cfg.ID
	if harness == "" {
		harness = req.Harness
	}

	ctx, cancel := context.WithTimeout(context.Background(), handshakeTimeout)
	defer cancel()
	var gen uint64
	m.update(func() []SessionEvent {
		if m.state != StateStopped && m.state != StateError {
			err = ErrSessionActive
			return nil
		}
		m.gen++
		gen = m.gen
		m.ring.reset()
		m.state, m.harness, m.cwd, m.branchName = StateStarting, harness, cwd, branch
		m.sessionID, m.model, m.mode, m.errMsg = "", "", "", ""
		m.startCancel = cancel
		return []SessionEvent{m.stateEventLocked()}
	})
	if err != nil {
		return SessionSnapshot{}, err
	}

	client, err := acp.Start(cfg, cwd, &sessionHandler{m: m, gen: gen})
	if err != nil {
		return SessionSnapshot{}, m.failStart(gen, nil, err)
	}
	m.mu.Lock()
	attached := m.gen == gen
	if attached {
		m.client = client
	}
	m.mu.Unlock()
	if !attached {
		client.Close()
		return SessionSnapshot{}, ErrStartAborted
	}
	go m.watch(gen, client)

	init, err := client.Initialize(ctx, ClientInfo)
	if err != nil {
		return SessionSnapshot{}, m.failStart(gen, client, err)
	}
	sess, err := client.NewSession(ctx, cwd)
	if err != nil {
		return SessionSnapshot{}, m.failStart(gen, client, err)
	}

	agent := harness
	if init.AgentInfo != nil {
		agent = strings.TrimSpace(init.AgentInfo.Name + " " + init.AgentInfo.Version)
	}
	m.update(func() []SessionEvent {
		if m.gen != gen {
			err = ErrStartAborted
			return nil
		}
		m.startCancel = nil
		m.state, m.sessionID = StateIdle, sess.SessionID
		if sess.Models != nil {
			m.model = sess.Models.CurrentModelID
		}
		if sess.Modes != nil {
			m.mode = sess.Modes.CurrentModeID
		}
		return []SessionEvent{
			{Kind: EvSystem, Message: fmt.Sprintf("session started: %s in %s", agent, cwd)},
			m.stateEventLocked(),
		}
	})
	if err != nil {
		return SessionSnapshot{}, err
	}
	return m.Snapshot(), nil
}

// failStart reports a start failure, then ends the client. If the start was already abandoned, by Stop or by the
// exit watcher (which has reported the crash), it only returns the reason.
func (m *SessionManager) failStart(gen uint64, client *acp.Client, cause error) error {
	err := cause
	m.update(func() []SessionEvent {
		if m.gen != gen {
			if m.state == StateStopped {
				err = ErrStartAborted
			}
			return nil
		}
		m.gen++
		m.client, m.startCancel = nil, nil
		m.state, m.errMsg = StateError, cause.Error()
		return []SessionEvent{{Kind: EvError, Message: "start failed: " + cause.Error()}, m.stateEventLocked()}
	})
	if client != nil {
		client.Close()
	}
	return err
}

// watch turns an unexpected agent exit into the error state.
func (m *SessionManager) watch(gen uint64, c *acp.Client) {
	<-c.Done()
	if c.Closing() {
		return
	}
	reason := c.ExitReason()
	var resolved []*pendingPermission
	m.update(func() []SessionEvent {
		if m.gen != gen {
			return nil
		}
		m.gen++
		m.client, m.startCancel = nil, nil
		evs := m.dropPendingLocked(&resolved)
		m.state, m.errMsg = StateError, "agent exited ("+reason+")"
		m.sessionID, m.model, m.mode, m.cancelling = "", "", "", false
		return append(evs, SessionEvent{Kind: EvError, Message: m.errMsg}, m.stateEventLocked())
	})
	replyCancelled(resolved)
}

// Stop ends the session: it aborts a start, answers pending permissions as cancelled and ends the agent process.
// The history stays until the next Start or ClearEvents. Stopping a stopped session does nothing.
func (m *SessionManager) Stop() {
	var client *acp.Client
	var cancelStart context.CancelFunc
	var resolved []*pendingPermission
	m.update(func() []SessionEvent {
		if m.state == StateStopped {
			return nil
		}
		m.gen++
		client, cancelStart = m.client, m.startCancel
		m.client, m.startCancel = nil, nil
		evs := m.dropPendingLocked(&resolved)
		m.state = StateStopped
		m.sessionID, m.model, m.mode, m.errMsg, m.cancelling = "", "", "", "", false
		return append(evs, SessionEvent{Kind: EvSystem, Message: "session stopped"}, m.stateEventLocked())
	})
	if cancelStart != nil {
		cancelStart()
	}
	replyCancelled(resolved)
	if client != nil {
		client.Close()
	}
}

// SendPrompt starts a turn with text and returns once it is accepted; the turn streams as events.
func (m *SessionManager) SendPrompt(text string) error {
	if strings.TrimSpace(text) == "" {
		return ErrEmptyPrompt
	}
	var (
		err    error
		client *acp.Client
		sid    string
		gen    uint64
	)
	m.update(func() []SessionEvent {
		switch m.state {
		case StateIdle:
		case StateRunning, StateWaitingPermission:
			err = ErrSessionBusy
			return nil
		default:
			err = ErrNoSession
			return nil
		}
		m.state, m.cancelling = StateRunning, false
		client, sid, gen = m.client, m.sessionID, m.gen
		return []SessionEvent{{Kind: EvUserMessage, Text: text}, m.stateEventLocked()}
	})
	if err != nil {
		return err
	}
	go m.runTurn(gen, client, sid, text)
	return nil
}

func (m *SessionManager) runTurn(gen uint64, client *acp.Client, sid, text string) {
	reason, err := client.Prompt(context.Background(), sid, []acp.ContentBlock{acp.TextBlock(text)})
	dead := err != nil && errors.Is(err, acp.ErrClosed)
	if dead {
		// The agent is going away; give the exit watcher the chance to report why.
		select {
		case <-client.Done():
		case <-time.After(3 * time.Second):
		}
	}
	var resolved []*pendingPermission
	abandon := false
	m.update(func() []SessionEvent {
		if m.gen != gen {
			return nil
		}
		evs := m.dropPendingLocked(&resolved)
		m.cancelling = false
		switch {
		case dead:
			m.gen++
			m.client, abandon = nil, true
			m.state, m.errMsg = StateError, err.Error()
			m.sessionID, m.model, m.mode = "", "", ""
			evs = append(evs, SessionEvent{Kind: EvError, Message: err.Error()})
		case err != nil:
			m.state = StateIdle
			evs = append(evs, SessionEvent{Kind: EvError, Message: err.Error()})
		default:
			m.state = StateIdle
			evs = append(evs, SessionEvent{Kind: EvTurnComplete, StopReason: string(reason)})
		}
		return append(evs, m.stateEventLocked())
	})
	replyCancelled(resolved)
	if abandon {
		client.Close()
	}
}

// CancelTurn cancels the running turn: it sends session/cancel and answers every pending permission as cancelled,
// as ACP requires. The turn then ends with turn_complete{stopReason: cancelled}. With no turn running it does
// nothing.
func (m *SessionManager) CancelTurn() error {
	var (
		client   *acp.Client
		sid      string
		resolved []*pendingPermission
	)
	m.update(func() []SessionEvent {
		if m.state != StateRunning && m.state != StateWaitingPermission {
			return nil
		}
		m.cancelling = true
		client, sid = m.client, m.sessionID
		evs := m.dropPendingLocked(&resolved)
		if m.state == StateWaitingPermission {
			m.state = StateRunning
			evs = append(evs, m.stateEventLocked())
		}
		return evs
	})
	if client == nil {
		return nil
	}
	err := client.Cancel(sid)
	replyCancelled(resolved)
	if err != nil {
		return fmt.Errorf("session/cancel: %w", err)
	}
	return nil
}

// RespondPermission answers a pending permission request with one of its options.
func (m *SessionManager) RespondPermission(resp PermissionResponse) error {
	var (
		err   error
		p     *pendingPermission
		reply acp.RequestPermissionResponse
	)
	m.update(func() []SessionEvent {
		i := m.pendingIndexLocked(resp.RequestID)
		if i < 0 {
			err = fmt.Errorf("%w: %q", ErrUnknownPermission, resp.RequestID)
			return nil
		}
		switch resp.Outcome {
		case acp.OutcomeSelected, "":
			if !hasOption(m.pending[i].req.Options, resp.OptionID) {
				err = fmt.Errorf("%w: %q", ErrUnknownOption, resp.OptionID)
				return nil
			}
			reply = acp.Selected(resp.OptionID)
		case acp.OutcomeCancelled:
			// CancelTurn answers every pending request itself, so a cancelled outcome from the UI is never right.
			err = ErrCancelReserved
			return nil
		default:
			err = fmt.Errorf("unknown permission outcome %q", resp.Outcome)
			return nil
		}
		p = m.pending[i]
		m.pending = append(m.pending[:i:i], m.pending[i+1:]...)
		evs := []SessionEvent{{Kind: EvPermissionResolved, RequestID: resp.RequestID, OptionID: resp.OptionID,
			Outcome: acp.OutcomeSelected}}
		if len(m.pending) == 0 && m.state == StateWaitingPermission {
			m.state = StateRunning
			evs = append(evs, m.stateEventLocked())
		}
		return evs
	})
	if err != nil {
		return err
	}
	p.ch <- reply
	return nil
}

// ClearEvents empties the history and emits clear.
func (m *SessionManager) ClearEvents() {
	m.update(func() []SessionEvent {
		m.ring.reset()
		return []SessionEvent{{Kind: EvClear}}
	})
}

// dropPendingLocked empties the pending queue, appending the requests to *out for replyCancelled and returning their
// permission_resolved events.
func (m *SessionManager) dropPendingLocked(out *[]*pendingPermission) []SessionEvent {
	var evs []SessionEvent
	for _, p := range m.pending {
		evs = append(evs, SessionEvent{Kind: EvPermissionResolved, RequestID: p.req.RequestID, Outcome: acp.OutcomeCancelled})
	}
	*out = append(*out, m.pending...)
	m.pending = nil
	return evs
}

func (m *SessionManager) pendingIndexLocked(id string) int {
	for i, p := range m.pending {
		if p.req.RequestID == id {
			return i
		}
	}
	return -1
}

func replyCancelled(ps []*pendingPermission) {
	for _, p := range ps {
		p.ch <- acp.Cancelled()
	}
}

func hasOption(opts []PermissionOption, id string) bool {
	for _, o := range opts {
		if o.OptionID == id && id != "" {
			return true
		}
	}
	return false
}

// onUpdate records a session/update from the client of generation gen.
func (m *SessionManager) onUpdate(gen uint64, n acp.SessionNotification) {
	m.update(func() []SessionEvent {
		if m.gen != gen || (m.sessionID != "" && n.SessionID != "" && n.SessionID != m.sessionID) {
			return nil
		}
		u := n.Update
		switch u.Kind {
		case acp.UpdateAgentMessageChunk, acp.UpdateAgentThoughtChunk:
			text := u.Chunk.Display()
			if text == "" {
				return nil
			}
			kind := EvAgentChunk
			if u.Kind == acp.UpdateAgentThoughtChunk {
				kind = EvThoughtChunk
			}
			return []SessionEvent{{Kind: kind, Text: text}}
		case acp.UpdateToolCall, acp.UpdateToolCallUpdate:
			ev := toolEvent(u.ToolCall)
			ev.Kind = EvToolCall
			if u.Kind == acp.UpdateToolCallUpdate {
				ev.Kind = EvToolUpdate
			}
			return []SessionEvent{ev}
		case acp.UpdatePlan:
			entries := make([]PlanEntry, 0, len(u.Plan))
			for _, e := range u.Plan {
				entries = append(entries, PlanEntry{Content: e.Content, Priority: e.Priority, Status: e.Status})
			}
			return []SessionEvent{{Kind: EvPlan, Entries: entries}}
		case acp.UpdateCurrentMode:
			m.mode = u.CurrentModeID
			return []SessionEvent{m.stateEventLocked()}
		default:
			return nil // user_message_chunk, available_commands_update and kinds from later ACP versions
		}
	})
}

// onPermission queues a permission request from the client of generation gen and blocks until it is answered.
func (m *SessionManager) onPermission(ctx context.Context, gen uint64, req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	p := &pendingPermission{ch: make(chan acp.RequestPermissionResponse, 1)}
	queued := false
	m.update(func() []SessionEvent {
		if m.gen != gen || m.cancelling {
			return nil // abandoned client, or a turn being cancelled: answer cancelled at once
		}
		m.permSeq++
		tc := toolEvent(&req.ToolCall)
		opts := make([]PermissionOption, 0, len(req.Options))
		for _, o := range req.Options {
			opts = append(opts, PermissionOption{OptionID: o.OptionID, Name: o.Name, Kind: o.Kind})
		}
		p.req = PermissionRequest{
			RequestID: "p" + strconv.Itoa(m.permSeq), ToolCallID: tc.ToolCallID, Title: tc.Title, ToolKind: tc.ToolKind,
			RawInput: tc.RawInput, Content: tc.Content, Locations: tc.Locations, Options: opts,
		}
		m.pending = append(m.pending, p)
		queued = true
		evs := []SessionEvent{{
			Kind: EvPermissionRequest, RequestID: p.req.RequestID, ToolCallID: p.req.ToolCallID, Title: p.req.Title,
			ToolKind: p.req.ToolKind, RawInput: p.req.RawInput, Content: p.req.Content, Locations: p.req.Locations,
			Options: opts,
		}}
		if m.state == StateRunning {
			m.state = StateWaitingPermission
			evs = append(evs, m.stateEventLocked())
		}
		return evs
	})
	if !queued {
		return acp.Cancelled(), nil
	}
	select {
	case r := <-p.ch:
		return r, nil
	case <-ctx.Done():
		// The connection ended. Whoever abandoned the client has dropped the queue (or is about to).
		return acp.Cancelled(), nil
	}
}

func toolEvent(tc *acp.ToolCallUpdate) SessionEvent {
	ev := SessionEvent{ToolCallID: tc.ToolCallID, RawInput: tc.RawInput, RawOutput: tc.RawOutput}
	if tc.Title != nil {
		ev.Title = *tc.Title
	}
	if tc.Kind != nil {
		ev.ToolKind = *tc.Kind
	}
	if tc.Status != nil {
		ev.Status = *tc.Status
	}
	if tc.Content != nil {
		content := make([]ToolContent, 0, len(*tc.Content))
		for _, c := range *tc.Content {
			content = append(content, toolContent(c))
		}
		ev.Content = &content
	}
	if tc.Locations != nil {
		locs := make([]Location, 0, len(*tc.Locations))
		for _, l := range *tc.Locations {
			locs = append(locs, Location{Path: l.Path, Line: l.Line})
		}
		ev.Locations = &locs
	}
	return ev
}

func toolContent(c acp.ToolCallContent) ToolContent {
	switch c.Type {
	case "content":
		var text string
		if c.Content != nil {
			text = c.Content.Display()
		}
		return ToolContent{Type: "text", Text: text}
	case "diff":
		return ToolContent{Type: "diff", Path: c.Path, OldText: c.OldText, NewText: c.NewText}
	case "terminal":
		return ToolContent{Type: "terminal", TerminalID: c.TerminalID}
	default:
		return ToolContent{Type: "text", Text: "[" + c.Type + "]"}
	}
}

// resolveCwd picks the session's directory: req, else the workspace root, else the manager's dir.
func (m *SessionManager) resolveCwd(req string) (string, error) {
	cwd := req
	if cwd == "" {
		cwd = m.dir
		if ws, err := Workspace(m.dir); err == nil {
			cwd = ws.Root
		}
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return "", err
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("cwd %s is not a directory", abs)
	}
	return abs, nil
}

// gitBranch is dir's current branch, or "" outside git.
func gitBranch(dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

type sessionHandler struct {
	m   *SessionManager
	gen uint64
}

func (h *sessionHandler) SessionUpdate(n acp.SessionNotification) { h.m.onUpdate(h.gen, n) }

func (h *sessionHandler) RequestPermission(ctx context.Context, req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	return h.m.onPermission(ctx, h.gen, req)
}
