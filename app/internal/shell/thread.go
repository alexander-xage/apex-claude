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
	ErrThreadClosed      = errors.New("thread closed")
	ErrA2AInboxFull      = errors.New("recipient A2A inbox is full")
)

const (
	// maxA2AInbox bounds per-thread queued A2A messages waiting for an active turn or handshake to finish.
	maxA2AInbox = 64
	// maxOutputBytes caps per-turn captured assistant output used by worker_status and completion reports.
	maxOutputBytes = 8 << 10
)

type queuedTurn struct {
	prompt     string
	autoReport bool // true only for the initial brief turn dispatched by delegate_worker
}

type turnOutcome struct {
	autoReport   bool
	sentToParent bool
	stopReason   acp.StopReason
	turnErr      error
	dead         bool
	output       string
}

// Emitter delivers an event to the frontend. It must not block for long and must not call back into the manager.
// Host satisfies it.
type Emitter interface {
	Emit(event string, data any)
}

// ClientInfo is what ApexCode tells agents in initialize.
var ClientInfo = acp.Implementation{Name: "apexcode", Title: "ApexCode", Version: "0.1.0-dev"}

// handshakeTimeout bounds initialize plus session/new.
var handshakeTimeout = 2 * time.Minute

// thread is one top-level ACP thread: the agent process, the run state, pending permission requests and the
// compacted event history. Threads share nothing but the emitter, so concurrent threads never contend.
//
// Locking: emitMu is always taken before mu, and only around state changes, so events are emitted in seq order.
// Neither lock is ever held across a Client call, which may block on the agent; the agent's notifications arrive on
// the read goroutine and need both locks. gen increments whenever the current client is abandoned (Stop, a failed
// start, a crash), so callbacks and turn results from an abandoned client are dropped. onState runs after both locks
// are released.
type thread struct {
	id          string
	workspaceID string
	createdAt   string
	emitter     Emitter
	dir         string // default cwd
	lookup      func(id string) (acp.AgentConfig, error)
	branch      func(dir string) string
	now         func() time.Time
	onState     func()                                        // called after any update that emitted a state event; nil for none
	onPersist   func(transcriptChanged bool)                  // called after any update that changed state or history; nil for none
	mcpServer   func(threadID string) (*acp.McpServer, error) // issues per-thread HTTP MCP server descriptor; nil for none
	revokeMCP   func(threadID string)                         // revokes thread's MCP bearer token; nil for none
	onTurnDone  func(t *thread, outcome turnOutcome)          // called after an active turn completes; nil for none

	emitMu sync.Mutex
	mu     sync.Mutex

	title          string
	parentThreadID string
	workerID       string
	workerRepoPath string
	workerSlug     string
	role           string

	closed       bool // CloseThread or shutdown ran; the thread never starts again
	seq          int64
	ring         *eventRing
	gen          uint64
	state        RunState
	harness      string
	cwd          string
	branchName   string
	sessionID      string
	lastSessionID  string // retained across Stop/crash/restart so ResumeThread can call session/load
	suppressReplay bool   // true while resuming a session with existing scrollback so replayed frames do not duplicate
	model          string
	mode         string
	errMsg       string
	client       *acp.Client
	startCancel  context.CancelFunc
	pending      []*pendingPermission // FIFO
	permSeq      int
	cancelling   bool         // CancelTurn ran during the current turn
	inbox        []queuedTurn // bounded FIFO of A2A turns queued while starting/running/waiting-permission
	turnOutput   string
	lastOutput   string
	sentToParent bool // worker called send_message to parentThreadID during the active turn
}

type pendingPermission struct {
	req PermissionRequest
	ch  chan acp.RequestPermissionResponse // buffered; receives exactly one reply
}

// newThread makes a stopped, standalone thread whose sessions default to dir.
func newThread(emitter Emitter, dir string) *thread {
	return &thread{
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
// stamped, recorded and emitted in order. When one of them is a state event, onState runs after the locks are
// released, before update returns.
func (t *thread) update(fn func() []SessionEvent) {
	t.emitMu.Lock()
	t.mu.Lock()
	evs := fn()
	ts := t.now().UTC().Format(time.RFC3339Nano)
	stateChanged := false
	transcriptChanged := false
	for i := range evs {
		t.seq++
		evs[i].Seq, evs[i].Timestamp, evs[i].ThreadID = t.seq, ts, t.id
		stateChanged = stateChanged || evs[i].Kind == EvState
		transcriptChanged = transcriptChanged || evs[i].Kind != EvState
		if evs[i].SessionID == "" {
			evs[i].SessionID = t.sessionID
		}
		t.ring.add(evs[i])
	}
	t.mu.Unlock()
	for _, ev := range evs {
		t.emitter.Emit(EventSession, ev)
	}
	t.emitMu.Unlock()
	if stateChanged && t.onState != nil {
		t.onState()
	}
	if (stateChanged || transcriptChanged) && t.onPersist != nil {
		t.onPersist(transcriptChanged)
	}
}

func (t *thread) stateEventLocked() SessionEvent {
	return SessionEvent{
		Kind: EvState, State: t.state, Harness: t.harness, Model: t.model, Branch: t.branchName, Cwd: t.cwd,
		PermissionMode: t.mode, Error: t.errMsg,
	}
}

// Snapshot returns the status, pending permissions and compacted history.
func (t *thread) Snapshot() SessionSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	perms := make([]PermissionRequest, 0, len(t.pending))
	for _, p := range t.pending {
		perms = append(perms, p.req)
	}
	return SessionSnapshot{
		ThreadID: t.id, WorkspaceID: t.workspaceID, Title: t.title, SessionID: t.sessionID, State: t.state, Harness: t.harness, Model: t.model, Branch: t.branchName, Cwd: t.cwd,
		PermissionMode: t.mode, Error: t.errMsg, ParentThreadID: t.parentThreadID, WorkerID: t.workerID,
		WorkerRepoPath: t.workerRepoPath, Role: t.role, LastSeq: t.seq, Truncated: t.ring.truncated,
		PendingPermissions: perms, Events: t.ring.snapshot(),
	}
}

// info is the thread's roster entry.
func (t *thread) info() ThreadInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	return ThreadInfo{
		ThreadID: t.id, Title: t.title, WorkspaceID: t.workspaceID, Harness: t.harness, Cwd: t.cwd,
		Branch: t.branchName, State: t.state, SessionID: t.sessionID, Model: t.model, Error: t.errMsg,
		CreatedAt: t.createdAt, ParentThreadID: t.parentThreadID, WorkerID: t.workerID,
		WorkerRepoPath: t.workerRepoPath, Role: t.role,
	}
}

// setTitle renames the thread.
func (t *thread) setTitle(title string) {
	t.mu.Lock()
	t.title = title
	t.mu.Unlock()
}

// startPlan is a start or resume that begin/beginResume has committed to and finish carries out.
type startPlan struct {
	cfg            acp.AgentConfig
	cwd            string
	harness        string
	gen            uint64
	ctx            context.Context
	cancel         context.CancelFunc
	resume         bool
	priorSessionID string
	hadHistory     bool
}

// Start launches the harness and completes initialize and session/new. It is allowed from stopped or error, empties
// the history, and blocks until the session is idle or has failed. Stop aborts it.
func (t *thread) Start(req StartSessionRequest) (SessionSnapshot, error) {
	p, err := t.begin(req)
	if err != nil {
		return SessionSnapshot{}, err
	}
	return t.finish(p)
}

// Resume launches the harness from stopped or error while preserving the compacted event history. When the thread has
// a prior sessionId and the agent advertises loadSession, it calls session/load; otherwise it falls back cleanly to
// session/new with an explanatory system notice.
func (t *thread) Resume() (SessionSnapshot, error) {
	p, err := t.beginResume()
	if err != nil {
		return SessionSnapshot{}, err
	}
	return t.finish(p)
}

// begin resolves the harness and cwd and moves the thread to starting with an empty history. finish must follow.
func (t *thread) begin(req StartSessionRequest) (*startPlan, error) {
	cfg, err := t.lookup(req.Harness)
	if err != nil {
		return nil, err
	}
	cwd, err := t.resolveCwd(req.Cwd)
	if err != nil {
		return nil, err
	}
	branch := t.branch(cwd)
	harness := cfg.ID
	if harness == "" {
		harness = req.Harness
	}

	ctx, cancel := context.WithTimeout(context.Background(), handshakeTimeout)
	p := &startPlan{cfg: cfg, cwd: cwd, harness: harness, ctx: ctx, cancel: cancel}
	t.update(func() []SessionEvent {
		switch {
		case t.closed:
			err = ErrThreadClosed
			return nil
		case t.state != StateStopped && t.state != StateError:
			err = ErrSessionActive
			return nil
		}
		hadHistory := len(t.ring.events) > 0 || t.ring.truncated
		t.gen++
		p.gen = t.gen
		t.ring.reset()
		t.inbox = nil
		t.suppressReplay = false
		t.turnOutput, t.lastOutput, t.sentToParent = "", "", false
		t.state, t.harness, t.cwd, t.branchName = StateStarting, harness, cwd, branch
		t.sessionID, t.lastSessionID, t.model, t.mode, t.errMsg = "", "", "", "", ""
		t.startCancel = cancel
		if hadHistory {
			return []SessionEvent{{Kind: EvClear}, t.stateEventLocked()}
		}
		return []SessionEvent{t.stateEventLocked()}
	})
	if err != nil {
		cancel()
		return nil, err
	}
	if t.revokeMCP != nil {
		t.revokeMCP(t.id)
	}
	return p, nil
}

// beginResume resolves the thread's existing harness and cwd and moves it to starting while preserving eventRing and
// lastSessionID. finish must follow.
func (t *thread) beginResume() (*startPlan, error) {
	t.mu.Lock()
	rawHarness, rawCwd := t.harness, t.cwd
	t.mu.Unlock()

	cfg, err := t.lookup(rawHarness)
	if err != nil {
		return nil, err
	}
	cwd, err := t.resolveCwd(rawCwd)
	if err != nil {
		return nil, err
	}
	branch := t.branch(cwd)
	harness := cfg.ID
	if harness == "" {
		harness = rawHarness
	}

	ctx, cancel := context.WithTimeout(context.Background(), handshakeTimeout)
	p := &startPlan{cfg: cfg, cwd: cwd, harness: harness, ctx: ctx, cancel: cancel, resume: true}
	t.update(func() []SessionEvent {
		switch {
		case t.closed:
			err = ErrThreadClosed
			return nil
		case t.state != StateStopped && t.state != StateError:
			err = ErrSessionActive
			return nil
		}
		p.priorSessionID = t.lastSessionID
		p.hadHistory = len(t.ring.events) > 0 || t.ring.truncated
		t.gen++
		p.gen = t.gen
		t.inbox = nil
		t.suppressReplay = p.hadHistory
		t.turnOutput, t.sentToParent = "", false
		t.state, t.harness, t.cwd, t.branchName = StateStarting, harness, cwd, branch
		t.sessionID, t.model, t.mode, t.errMsg = "", "", "", ""
		t.startCancel = cancel
		return []SessionEvent{t.stateEventLocked()}
	})
	if err != nil {
		cancel()
		return nil, err
	}
	if t.revokeMCP != nil {
		t.revokeMCP(t.id)
	}
	return p, nil
}

// finish runs the start or resume that begin/beginResume committed to.
func (t *thread) finish(p *startPlan) (SessionSnapshot, error) {
	defer p.cancel()
	gen, cwd, harness, ctx := p.gen, p.cwd, p.harness, p.ctx
	defer func() {
		t.mu.Lock()
		if t.gen == gen {
			t.suppressReplay = false
		}
		t.mu.Unlock()
	}()

	client, err := acp.Start(p.cfg, cwd, &sessionHandler{t: t, gen: gen})
	if err != nil {
		return SessionSnapshot{}, t.failStart(gen, nil, err)
	}
	t.mu.Lock()
	attached := t.gen == gen
	if attached {
		t.client = client
	}
	t.mu.Unlock()
	if !attached {
		client.Close()
		return SessionSnapshot{}, ErrStartAborted
	}
	go t.watch(gen, client)

	init, err := client.Initialize(ctx, ClientInfo)
	if err != nil {
		return SessionSnapshot{}, t.failStart(gen, client, err)
	}

	var mcpServers []acp.McpServer
	var mcpNotice string
	if t.mcpServer != nil {
		if init.SupportsHTTPMCP() {
			srv, tokErr := t.mcpServer(t.id)
			if tokErr != nil {
				return SessionSnapshot{}, t.failStart(gen, client, tokErr)
			}
			if srv != nil {
				mcpServers = []acp.McpServer{*srv}
			}
		} else {
			if t.revokeMCP != nil {
				t.revokeMCP(t.id)
			}
			mcpNotice = "mcp broker not injected: agent did not advertise mcpCapabilities.http"
		}
	}

	agent := harness
	if init.AgentInfo != nil {
		agent = strings.TrimSpace(init.AgentInfo.Name + " " + init.AgentInfo.Version)
	}

	var (
		sessID     string
		sessModes  *acp.SessionModeState
		sessModels *acp.SessionModelState
		startMsg   string
	)
	if p.resume {
		if p.priorSessionID != "" && init.SupportsLoadSession() {
			loaded, loadErr := client.LoadSession(ctx, p.priorSessionID, cwd, mcpServers...)
			if loadErr == nil {
				sessID, sessModes, sessModels = loaded.SessionID, loaded.Modes, loaded.Models
				startMsg = fmt.Sprintf("session resumed: %s in %s", agent, cwd)
			} else if isFatalHandshakeError(ctx, loadErr) {
				return SessionSnapshot{}, t.failStart(gen, client, loadErr)
			} else {
				// Partial replay may have updated t.mode before session/load failed; scrub it before falling back.
				t.mu.Lock()
				if t.gen == gen {
					t.mode = ""
				}
				t.mu.Unlock()
				sess, newErr := client.NewSession(ctx, cwd, mcpServers...)
				if newErr != nil {
					return SessionSnapshot{}, t.failStart(gen, client, newErr)
				}
				sessID, sessModes, sessModels = sess.SessionID, sess.Modes, sess.Models
				startMsg = fmt.Sprintf("prior session %s could not be loaded (%v); started new session in %s with scrollback preserved",
					p.priorSessionID, loadErr, cwd)
			}
		} else {
			sess, newErr := client.NewSession(ctx, cwd, mcpServers...)
			if newErr != nil {
				return SessionSnapshot{}, t.failStart(gen, client, newErr)
			}
			sessID, sessModes, sessModels = sess.SessionID, sess.Modes, sess.Models
			if p.priorSessionID == "" {
				startMsg = fmt.Sprintf("session resumed as new session (no prior sessionId): %s in %s", agent, cwd)
			} else {
				startMsg = fmt.Sprintf("session resumed as new session (%s does not support session/load); prior scrollback preserved", agent)
			}
		}
	} else {
		sess, newErr := client.NewSession(ctx, cwd, mcpServers...)
		if newErr != nil {
			return SessionSnapshot{}, t.failStart(gen, client, newErr)
		}
		sessID, sessModes, sessModels = sess.SessionID, sess.Modes, sess.Models
		startMsg = fmt.Sprintf("session started: %s in %s", agent, cwd)
	}

	var firstTurn *queuedTurn
	var sid string
	t.update(func() []SessionEvent {
		if t.gen != gen {
			err = ErrStartAborted
			return nil
		}
		t.suppressReplay = false
		t.startCancel = nil
		t.sessionID = sessID
		t.lastSessionID = sessID
		sid = sessID
		if sessModels != nil {
			t.model = sessModels.CurrentModelID
		}
		if sessModes != nil && t.mode == "" {
			t.mode = sessModes.CurrentModeID
		}
		evs := []SessionEvent{
			{Kind: EvSystem, Message: startMsg},
		}
		if mcpNotice != "" {
			evs = append(evs, SessionEvent{Kind: EvSystem, Message: mcpNotice})
		}
		if len(t.inbox) > 0 {
			qt := t.inbox[0]
			t.inbox = t.inbox[1:]
			firstTurn = &qt
			t.state, t.cancelling = StateRunning, false
			t.resetTurnTrackingLocked()
		} else {
			t.state = StateIdle
		}
		return append(evs, t.stateEventLocked())
	})
	if err != nil {
		if t.revokeMCP != nil {
			t.revokeMCP(t.id)
		}
		return SessionSnapshot{}, err
	}
	if firstTurn != nil {
		go t.runTurn(gen, client, sid, *firstTurn)
	}
	return t.Snapshot(), nil
}

func isFatalHandshakeError(ctx context.Context, err error) bool {
	if ctx.Err() != nil || errors.Is(err, acp.ErrClosed) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var rpcErr *acp.Error
	return errors.As(err, &rpcErr) && rpcErr.Code == acp.CodeAuthRequired
}

// failStart reports a start failure, then ends the client. If the start was already abandoned, by Stop or by the
// exit watcher (which has reported the crash), it only returns the reason.
func (t *thread) failStart(gen uint64, client *acp.Client, cause error) error {
	err := cause
	revoked := false
	t.update(func() []SessionEvent {
		if t.gen != gen {
			if t.state == StateStopped {
				err = ErrStartAborted
			}
			return nil
		}
		t.gen++
		t.client, t.startCancel = nil, nil
		t.suppressReplay = false
		t.inbox = nil
		revoked = true
		t.state, t.errMsg = StateError, cause.Error()
		return []SessionEvent{{Kind: EvError, Message: "start failed: " + cause.Error()}, t.stateEventLocked()}
	})
	if revoked && t.revokeMCP != nil {
		t.revokeMCP(t.id)
	}
	if client != nil {
		client.Close()
	}
	return err
}

// watch turns an unexpected agent exit into the error state.
func (t *thread) watch(gen uint64, c *acp.Client) {
	<-c.Done()
	if c.Closing() {
		return
	}
	reason := c.ExitReason()
	var resolved []*pendingPermission
	revoked := false
	t.update(func() []SessionEvent {
		if t.gen != gen {
			return nil
		}
		t.gen++
		t.client, t.startCancel = nil, nil
		t.suppressReplay = false
		t.inbox = nil
		revoked = true
		evs := t.dropPendingLocked(&resolved)
		t.state, t.errMsg = StateError, "agent exited ("+reason+")"
		t.sessionID, t.model, t.mode, t.cancelling = "", "", "", false
		return append(evs, SessionEvent{Kind: EvError, Message: t.errMsg}, t.stateEventLocked())
	})
	if revoked && t.revokeMCP != nil {
		t.revokeMCP(t.id)
	}
	replyCancelled(resolved)
}

// Stop ends the session: it aborts a start, answers pending permissions as cancelled and ends the agent process.
// The history stays until the next Start or ClearEvents. Stopping a stopped session does nothing.
func (t *thread) Stop() { t.stop(false) }

// close stops the thread for good: it never starts again.
func (t *thread) close() { t.stop(true) }

func (t *thread) stop(closing bool) {
	var client *acp.Client
	var cancelStart context.CancelFunc
	var resolved []*pendingPermission
	t.update(func() []SessionEvent {
		if closing {
			t.closed = true
		}
		t.inbox = nil
		if t.state == StateStopped {
			return nil
		}
		t.gen++
		client, cancelStart = t.client, t.startCancel
		t.client, t.startCancel = nil, nil
		t.suppressReplay = false
		evs := t.dropPendingLocked(&resolved)
		t.state = StateStopped
		t.sessionID, t.model, t.mode, t.errMsg, t.cancelling = "", "", "", "", false
		return append(evs, SessionEvent{Kind: EvSystem, Message: "session stopped"}, t.stateEventLocked())
	})
	if t.revokeMCP != nil {
		t.revokeMCP(t.id)
	}
	if cancelStart != nil {
		cancelStart()
	}
	replyCancelled(resolved)
	if client != nil {
		client.Close()
	}
}

func (t *thread) resetTurnTrackingLocked() {
	t.turnOutput = ""
	t.sentToParent = false
}

// SendPrompt starts a turn with text and returns once it is accepted; the turn streams as events.
func (t *thread) SendPrompt(text string) error {
	if strings.TrimSpace(text) == "" {
		return ErrEmptyPrompt
	}
	var (
		err    error
		client *acp.Client
		sid    string
		gen    uint64
	)
	t.update(func() []SessionEvent {
		switch t.state {
		case StateIdle:
		case StateRunning, StateWaitingPermission:
			err = ErrSessionBusy
			return nil
		default:
			err = ErrNoSession
			return nil
		}
		t.state, t.cancelling = StateRunning, false
		t.resetTurnTrackingLocked()
		client, sid, gen = t.client, t.sessionID, t.gen
		return []SessionEvent{{Kind: EvUserMessage, Text: text}, t.stateEventLocked()}
	})
	if err != nil {
		return err
	}
	go t.runTurn(gen, client, sid, queuedTurn{prompt: text})
	return nil
}

// deliverIncoming delivers an incoming A2A message to t: waking immediately via session/prompt when idle (without
// emitting a user_message), or appending to t's bounded FIFO inbox when starting, running or waiting-permission.
func (t *thread) deliverIncoming(ev SessionEvent, qt queuedTurn) (string, int, error) {
	var (
		err      error
		delivery string
		depth    int
		client   *acp.Client
		sid      string
		gen      uint64
	)
	t.update(func() []SessionEvent {
		if t.closed {
			err = ErrThreadClosed
			return nil
		}
		switch t.state {
		case StateIdle:
			t.state, t.cancelling = StateRunning, false
			t.resetTurnTrackingLocked()
			client, sid, gen = t.client, t.sessionID, t.gen
			delivery = "woken"
			ev.Kind = EvA2AMessage
			ev.A2ADirection = A2AIncoming
			return []SessionEvent{ev, t.stateEventLocked()}
		case StateRunning, StateWaitingPermission, StateStarting:
			if len(t.inbox) >= maxA2AInbox {
				err = fmt.Errorf("%w (limit %d)", ErrA2AInboxFull, maxA2AInbox)
				return nil
			}
			t.inbox = append(t.inbox, qt)
			depth = len(t.inbox)
			delivery = "queued"
			ev.Kind = EvA2AMessage
			ev.A2ADirection = A2AIncoming
			return []SessionEvent{ev}
		default:
			err = fmt.Errorf("%w (thread %s is %s)", ErrNoSession, t.id, t.state)
			return nil
		}
	})
	if err != nil {
		return "", 0, err
	}
	if delivery == "woken" {
		go t.runTurn(gen, client, sid, qt)
	}
	return delivery, depth, nil
}

// recordOutgoing records an outgoing A2A message on t's stream and marks sentToParent when a delegated worker messages
// its parent Orchestrator during an active turn (suppressing duplicate auto-report on turn end).
func (t *thread) recordOutgoing(ev SessionEvent, targetThreadID string) {
	t.update(func() []SessionEvent {
		if t.closed {
			return nil
		}
		if t.parentThreadID != "" && targetThreadID == t.parentThreadID &&
			(t.state == StateRunning || t.state == StateWaitingPermission) {
			t.sentToParent = true
		}
		ev.Kind = EvA2AMessage
		ev.A2ADirection = A2AOutgoing
		return []SessionEvent{ev}
	})
}

func (t *thread) runTurn(gen uint64, client *acp.Client, sid string, current queuedTurn) {
	for {
		reason, err := client.Prompt(context.Background(), sid, []acp.ContentBlock{acp.TextBlock(current.prompt)})
		dead := err != nil && errors.Is(err, acp.ErrClosed)
		if dead {
			// The agent is going away; give the exit watcher the chance to report why.
			select {
			case <-client.Done():
			case <-time.After(3 * time.Second):
			}
		}
		var (
			resolved []*pendingPermission
			abandon  bool
			report   bool
			outcome  turnOutcome
			nextTurn *queuedTurn
		)
		t.update(func() []SessionEvent {
			if t.gen != gen {
				return nil
			}
			evs := t.dropPendingLocked(&resolved)
			t.cancelling = false
			outText := t.turnOutput
			if outText != "" {
				t.lastOutput = outText
			}
			outcome = turnOutcome{
				autoReport:   current.autoReport,
				sentToParent: t.sentToParent,
				stopReason:   reason,
				turnErr:      err,
				dead:         dead,
				output:       outText,
			}
			report = !t.closed && t.state != StateStopped
			switch {
			case dead:
				t.gen++
				t.client, abandon = nil, true
				t.inbox = nil
				t.state, t.errMsg = StateError, err.Error()
				t.sessionID, t.model, t.mode = "", "", ""
				evs = append(evs, SessionEvent{Kind: EvError, Message: err.Error()})
			case err != nil:
				evs = append(evs, SessionEvent{Kind: EvError, Message: err.Error()})
				if len(t.inbox) > 0 {
					qt := t.inbox[0]
					t.inbox = t.inbox[1:]
					nextTurn = &qt
					t.state = StateRunning
					t.resetTurnTrackingLocked()
				} else {
					t.state = StateIdle
				}
			default:
				evs = append(evs, SessionEvent{Kind: EvTurnComplete, StopReason: string(reason)})
				if len(t.inbox) > 0 {
					qt := t.inbox[0]
					t.inbox = t.inbox[1:]
					nextTurn = &qt
					t.state = StateRunning
					t.resetTurnTrackingLocked()
				} else {
					t.state = StateIdle
				}
			}
			return append(evs, t.stateEventLocked())
		})
		replyCancelled(resolved)
		if abandon {
			if t.revokeMCP != nil {
				t.revokeMCP(t.id)
			}
			client.Close()
		}
		if report && t.onTurnDone != nil {
			t.onTurnDone(t, outcome)
		}
		if nextTurn == nil {
			return
		}
		current = *nextTurn
	}
}

// CancelTurn cancels the running turn: it sends session/cancel and answers every pending permission as cancelled,
// as ACP requires. The turn then ends with turn_complete{stopReason: cancelled}. With no turn running it does
// nothing.
func (t *thread) CancelTurn() error {
	var (
		client   *acp.Client
		sid      string
		resolved []*pendingPermission
	)
	t.update(func() []SessionEvent {
		if t.state != StateRunning && t.state != StateWaitingPermission {
			return nil
		}
		t.cancelling = true
		client, sid = t.client, t.sessionID
		evs := t.dropPendingLocked(&resolved)
		if t.state == StateWaitingPermission {
			t.state = StateRunning
			evs = append(evs, t.stateEventLocked())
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
func (t *thread) RespondPermission(resp PermissionResponse) error {
	var (
		err   error
		p     *pendingPermission
		reply acp.RequestPermissionResponse
	)
	t.update(func() []SessionEvent {
		i := t.pendingIndexLocked(resp.RequestID)
		if i < 0 {
			err = fmt.Errorf("%w: %q", ErrUnknownPermission, resp.RequestID)
			return nil
		}
		switch resp.Outcome {
		case acp.OutcomeSelected, "":
			if !hasOption(t.pending[i].req.Options, resp.OptionID) {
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
		p = t.pending[i]
		t.pending = append(t.pending[:i:i], t.pending[i+1:]...)
		evs := []SessionEvent{{Kind: EvPermissionResolved, RequestID: resp.RequestID, OptionID: resp.OptionID,
			Outcome: acp.OutcomeSelected}}
		if len(t.pending) == 0 && t.state == StateWaitingPermission {
			t.state = StateRunning
			evs = append(evs, t.stateEventLocked())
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
func (t *thread) ClearEvents() {
	t.update(func() []SessionEvent {
		t.ring.reset()
		return []SessionEvent{{Kind: EvClear}}
	})
}

// dropPendingLocked empties the pending queue, appending the requests to *out for replyCancelled and returning their
// permission_resolved events.
func (t *thread) dropPendingLocked(out *[]*pendingPermission) []SessionEvent {
	var evs []SessionEvent
	for _, p := range t.pending {
		evs = append(evs, SessionEvent{Kind: EvPermissionResolved, RequestID: p.req.RequestID, Outcome: acp.OutcomeCancelled})
	}
	*out = append(*out, t.pending...)
	t.pending = nil
	return evs
}

func (t *thread) pendingIndexLocked(id string) int {
	for i, p := range t.pending {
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
func (t *thread) onUpdate(gen uint64, n acp.SessionNotification) {
	t.update(func() []SessionEvent {
		if t.gen != gen || (t.sessionID != "" && n.SessionID != "" && n.SessionID != t.sessionID) {
			return nil
		}
		u := n.Update
		if t.suppressReplay {
			if u.Kind == acp.UpdateCurrentMode {
				t.mode = u.CurrentModeID
			}
			return nil
		}
		switch u.Kind {
		case acp.UpdateAgentMessageChunk, acp.UpdateAgentThoughtChunk:
			text := u.Chunk.Display()
			if text == "" {
				return nil
			}
			kind := EvAgentChunk
			if u.Kind == acp.UpdateAgentThoughtChunk {
				kind = EvThoughtChunk
			} else {
				t.turnOutput = appendTail(t.turnOutput, text, maxOutputBytes)
				t.lastOutput = t.turnOutput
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
			t.mode = u.CurrentModeID
			return []SessionEvent{t.stateEventLocked()}
		default:
			return nil // user_message_chunk, available_commands_update and kinds from later ACP versions
		}
	})
}

// onPermission queues a permission request from the client of generation gen and blocks until it is answered.
func (t *thread) onPermission(ctx context.Context, gen uint64, req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	p := &pendingPermission{ch: make(chan acp.RequestPermissionResponse, 1)}
	queued := false
	t.update(func() []SessionEvent {
		if t.gen != gen || t.cancelling {
			return nil // abandoned client, or a turn being cancelled: answer cancelled at once
		}
		t.permSeq++
		tc := toolEvent(&req.ToolCall)
		opts := make([]PermissionOption, 0, len(req.Options))
		for _, o := range req.Options {
			opts = append(opts, PermissionOption{OptionID: o.OptionID, Name: o.Name, Kind: o.Kind})
		}
		p.req = PermissionRequest{
			RequestID: "p" + strconv.Itoa(t.permSeq), ToolCallID: tc.ToolCallID, Title: tc.Title, ToolKind: tc.ToolKind,
			RawInput: tc.RawInput, Content: tc.Content, Locations: tc.Locations, Options: opts,
		}
		t.pending = append(t.pending, p)
		queued = true
		evs := []SessionEvent{{
			Kind: EvPermissionRequest, RequestID: p.req.RequestID, ToolCallID: p.req.ToolCallID, Title: p.req.Title,
			ToolKind: p.req.ToolKind, RawInput: p.req.RawInput, Content: p.req.Content, Locations: p.req.Locations,
			Options: opts,
		}}
		if t.state == StateRunning {
			t.state = StateWaitingPermission
			evs = append(evs, t.stateEventLocked())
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
func (t *thread) resolveCwd(req string) (string, error) {
	cwd := req
	if cwd == "" {
		cwd = t.dir
		if ws, err := Workspace(t.dir); err == nil {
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

// gitBranch is dir's current branch (also before the first commit), "HEAD" when detached, or "" outside git.
func gitBranch(dir string) string {
	if out, err := exec.Command("git", "-C", dir, "symbolic-ref", "--short", "-q", "HEAD").Output(); err == nil {
		return strings.TrimSpace(string(out))
	}
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// appendTail appends chunk to cur, keeping at most maxBytes of valid UTF-8 from the tail.
func appendTail(cur, chunk string, maxBytes int) string {
	s := cur + chunk
	if len(s) <= maxBytes {
		return s
	}
	s = s[len(s)-maxBytes:]
	for len(s) > 0 && (s[0]&0xC0) == 0x80 {
		s = s[1:]
	}
	return s
}

func (t *thread) persistedMeta() persistedThread {
	t.mu.Lock()
	defer t.mu.Unlock()
	sid := t.sessionID
	if sid == "" {
		sid = t.lastSessionID
	}
	return persistedThread{
		ThreadID:       t.id,
		Title:          t.title,
		WorkspaceID:    t.workspaceID,
		Harness:        t.harness,
		Cwd:            t.cwd,
		SessionID:      sid,
		Model:          t.model,
		ParentThreadID: t.parentThreadID,
		WorkerID:       t.workerID,
		WorkerRepoPath: t.workerRepoPath,
		WorkerSlug:     t.workerSlug,
		Role:           t.role,
		CreatedAt:      t.createdAt,
		LastSeq:        t.seq,
	}
}

func (t *thread) persistedTranscript() transcriptFile {
	t.mu.Lock()
	defer t.mu.Unlock()
	return transcriptFile{
		Version:   stateFileVersion,
		ThreadID:  t.id,
		LastSeq:   t.seq,
		Truncated: t.ring.truncated,
		Events:    t.ring.snapshot(),
	}
}

type sessionHandler struct {
	t   *thread
	gen uint64
}

func (h *sessionHandler) SessionUpdate(n acp.SessionNotification) { h.t.onUpdate(h.gen, n) }

func (h *sessionHandler) RequestPermission(ctx context.Context, req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	return h.t.onPermission(ctx, h.gen, req)
}
