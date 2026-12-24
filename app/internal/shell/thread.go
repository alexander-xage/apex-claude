package shell

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"apex/app/internal/acp"
	"apex/app/internal/envexec"
	"apex/internal/config"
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
	ErrPromptQueueFull   = errors.New("prompt queue full")
	ErrUnknownQueueItem  = errors.New("unknown queued prompt")
	ErrInvalidDelivery   = errors.New("invalid prompt delivery mode")
	ErrStartAborted      = errors.New("session stopped while starting")
	ErrThreadClosed      = errors.New("thread closed")
	ErrThreadArchived    = errors.New("thread is archived; restore it first")
	ErrA2AInboxFull      = errors.New("recipient A2A inbox is full")
)

const (
	// maxA2AInbox bounds per-thread queued A2A messages waiting for an active turn or handshake to finish.
	maxA2AInbox = 64
	// maxPromptQueue bounds per-thread queued user prompts waiting for an active turn or handshake to finish.
	maxPromptQueue = 32
	// maxOutputBytes caps per-turn captured assistant output used by worker_status and completion reports.
	maxOutputBytes = 8 << 10

	// Crash recovery supervisor defaults.
	defaultMaxCrashRetries = 3
	defaultCrashWindow     = 60 * time.Second
	defaultCrashBackoff    = 1 * time.Second
)

type queuedTurn struct {
	prompt     string
	blocks     []acp.ContentBlock
	autoReport bool // true only for the initial brief turn dispatched by delegate_worker
}

type queuedUserPrompt struct {
	id          string
	text        string
	files       []string
	blocks      []acp.ContentBlock
	mode        PromptDeliveryMode
	queuedAt    string
	userEmitted bool  // true if EvUserMessage was already emitted (e.g. concurrent prompt steer fallback)
	userSeq     int64 // Seq of the already-emitted EvUserMessage (for steer_read tracking on re-dispatch)
}

type promptSteerResult struct {
	reason acp.StopReason
	err    error
}

// promptSteerAckWindow bounds how long SubmitPrompt waits for a synchronous ack or rejection
// from a concurrent agy session/prompt steer before returning and watching completion asynchronously.
var promptSteerAckWindow = 250 * time.Millisecond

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
var ClientInfo = acp.Implementation{Name: "apexcode", Title: "ApexCode", Version: "0.1.0"}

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
	lookup          func(id string) (acp.AgentConfig, error)
	branch          func(dir string) string
	now             func() time.Time
	backoff         func(attempt int) time.Duration
	after           func(d time.Duration) <-chan time.Time
	maxCrashRetries int
	crashWindow     time.Duration
	onState         func()                                        // called after any update that emitted a state event; nil for none
	onTitle         func(title string)                            // called when the agent self-names the session via session_info_update
	onPersist      func(transcriptChanged bool)                  // called after any update that changed state or history; nil for none
	mcpServer        func(threadID string) (*acp.McpServer, error) // issues per-thread HTTP MCP server descriptor; nil for none
	vaultMCP         func(threadID string) (acp.McpServer, bool)   // issues per-thread apexcode-vault HTTP MCP server descriptor; nil for none
	browserMCP       func(threadID string) (acp.McpServer, bool)   // issues per-thread apexcode-browser HTTP MCP server descriptor; nil for none
	globalMCP        func(supportsHTTP, supportsSSE bool) []acp.McpServer
	revokeMCP        func(threadID string)                         // revokes thread's MCP bearer token; nil for none
	revokeVaultMCP   func(threadID string)                         // revokes thread's vault MCP bearer token; nil for none
	revokeBrowserMCP func(threadID string)                         // revokes thread's browser MCP bearer token; nil for none
	onTurnDone     func(t *thread, outcome turnOutcome)          // called after an active turn completes; nil for none
	onSwarmHint    func()                                        // called when an agy tool call hints at swarm activity; nil for none
	prepareLaunch  func(ctx context.Context, agent acp.AgentConfig, hostCwd string) (envexec.LaunchSpec, error)
	remoteBranch   func(ctx context.Context, guestCwd string) string
	remoteFiles    func(ctx context.Context, guestCwd, query string, limit int) ([]FileMatch, bool, error)
	remoteReadFile func(ctx context.Context, guestCwd, cleanRel string, maxBytes int64) (guestAbsPath string, data []byte, truncated bool, err error)

	emitMu sync.Mutex
	mu     sync.Mutex

	title          string
	titleSource    TitleSource
	userRenamed    bool
	scratch        bool
	archived       bool
	archivedAt     string
	lastActiveAt   time.Time
	accountID      string
	requestedModel string
	effort         string
	ultracode      bool
	parentThreadID string
	workerID       string
	workerRepoPath string
	workerSlug     string
	role           string

	closed            bool // CloseThread or shutdown ran; the thread never starts again
	seq               int64
	ring              *eventRing
	archiveEnabled    bool           // true when backed by disk StateStore append-only archive
	lazyEvents        bool           // true for archived threads whose hot tail has not been hydrated from disk
	hasEarlierHistory bool           // true when disk archive holds events older than ring.events[0]
	legacyTruncated   bool           // true only when loaded from an already-truncated or corrupt legacy file
	pendingArchive    []SessionEvent // unsaved events awaiting append to transcripts/<id>.jsonl
	archiveReset      bool           // true after ClearEvents / fresh Restart so disk archive truncates cleanly
	gen               uint64
	state        RunState
	harness      string
	cwd          string
	envTarget      string
	envSummary     string
	guestCwd       string
	sandboxMode    string
	sandboxBackend string
	branchName     string
	sessionID      string
	lastSessionID  string // retained across Stop/crash/restart so ResumeThread can call session/load
	suppressReplay bool   // true while resuming a session with existing scrollback so replayed frames do not duplicate
	model                   string
	mode                    string
	supportsSessionClose    bool
	supportsEmbeddedContext bool
	steerMethod             string // "_session/steering" | "session/steer" | ""
	availableModes          []SessionMode
	configOptions        []ConfigOption
	availableCommands    []AvailableCommand
	contextUsed          int64
	contextSize          int64
	costAmount           float64
	costCurrency         string
	errMsg               string
	client       *acp.Client
	startCancel  context.CancelFunc
	pending      []*pendingPermission // FIFO
	permSeq      int
	cancelling     bool               // CancelTurn or queue steer/interrupt ran during the current turn
	cancelForQueue bool               // true when session/cancel was triggered by a hard/interrupt queued prompt
	inbox          []queuedTurn       // bounded FIFO of A2A turns queued while starting/running/waiting-permission
	promptQueue    []queuedUserPrompt // bounded delivery queue of user prompts submitted mid-run
	promptQueueSeq int
	queuePaused    bool            // paused after explicit user CancelTurn when prompts remain queued
	activeTools     map[string]bool               // toolCallIds currently pending/in_progress in the active turn
	inFlightPrompts int                           // count of active session/prompt RPCs (1 normally, >1 during concurrent agy steer)
	unreadSteerSeqs []int64                       // Seq(s) of steered EvUserMessage(s) awaiting model pickup
	shellCmdSeq     int                           // monotonic sequence for inline `!` shell blocks
	shellCancels    map[string]context.CancelFunc // running inline `!` shell commands keyed by toolCallId
	turnOutput      string
	lastOutput   string
	sentToParent           bool   // worker called send_message to parentThreadID during the active turn
	commsPreamble          string // injected once on the first wire prompt of a session
	commsInjected          bool
	autoApprovePermissions bool // Turbo/Bypass mode: select bypass mode & auto-approve permission prompts

	// Crash recovery supervisor state (guarded by mu).
	hadLiveSession bool
	recovering     bool
	crashCount     int
	recoveryTimes  []time.Time
	recoverCancel  context.CancelFunc
	recoverDones   []chan struct{}
}

type recoveryPlan struct {
	gen     uint64
	attempt int
	delay   time.Duration
	ctx     context.Context
	done    chan struct{}
}

func defaultBackoffDuration(attempt int) time.Duration {
	if attempt <= 1 {
		return defaultCrashBackoff
	}
	shift := min(attempt-1, 6)
	return defaultCrashBackoff << shift
}

type pendingPermission struct {
	req PermissionRequest
	ch  chan acp.RequestPermissionResponse // buffered; receives exactly one reply
}

// newThread makes a stopped, standalone thread whose sessions default to dir.
func newThread(emitter Emitter, dir string) *thread {
	return &thread{
		emitter:         emitter,
		dir:             dir,
		lookup:          acp.Lookup,
		branch:          gitBranch,
		now:             time.Now,
		backoff:         defaultBackoffDuration,
		after:           time.After,
		maxCrashRetries: defaultMaxCrashRetries,
		crashWindow:     defaultCrashWindow,
		ring:            newEventRing(ringCap),
		state:           StateStopped,
	}
}

// update runs fn under both locks; fn changes state and returns the events that describe the change, which are
// stamped, recorded and emitted in order. When one of them is a state event, onState runs after the locks are
// released, before update returns.
func (t *thread) update(fn func() []SessionEvent) {
	t.emitMu.Lock()
	t.mu.Lock()
	evs := fn()
	now := t.now().UTC()
	ts := now.Format(time.RFC3339Nano)
	if len(evs) > 0 {
		t.lastActiveAt = now
	}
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
		if evs[i].Kind == EvUserMessage && evs[i].Delivery == PromptDeliveryHard {
			t.unreadSteerSeqs = append(t.unreadSteerSeqs, evs[i].Seq)
		} else if evs[i].Kind == EvSteerRead && evs[i].TargetSeq > 0 {
			t.removeUnreadSteerLocked(evs[i].TargetSeq)
		}
		t.ring.add(evs[i])
		if t.archiveEnabled && evs[i].Kind != EvState && evs[i].Kind != EvClear {
			t.pendingArchive = appendCoalescedArchiveEvent(t.pendingArchive, evs[i])
		}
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
		Kind: EvState, State: t.state, Harness: t.harness, Model: t.model, Effort: t.effort, Ultracode: t.ultracode,
		Branch: t.branchName, Cwd: t.cwd,
		EnvTarget: t.envTarget, EnvSummary: t.envSummary, GuestCwd: t.guestCwd,
		SandboxMode: t.sandboxMode, SandboxBackend: t.sandboxBackend,
		PermissionMode: t.mode,
		AvailableModes: cloneSessionModes(t.availableModes), ConfigOptions: cloneConfigOptions(t.configOptions),
		AvailableCommands: cloneAvailableCommands(t.availableCommands),
		ContextUsed: t.contextUsed, ContextSize: t.contextSize,
		CostAmount: t.costAmount, CostCurrency: t.costCurrency,
		Error: t.errMsg, Recovering: t.recovering, CrashCount: t.crashCount,
		QueuedPrompts: t.queuedPromptItemsLocked(), ActiveToolCount: len(t.activeTools), QueuePaused: t.queuePaused,
		HasEarlierHistory: t.hasEarlierHistoryLocked(),
	}
}

func (t *thread) hasEarlierHistoryLocked() bool {
	if !t.archiveEnabled {
		return false
	}
	return t.hasEarlierHistory || t.ring.truncated
}

func (t *thread) truncatedLocked() bool {
	if t.archiveEnabled {
		return t.legacyTruncated
	}
	return t.ring.truncated
}

func (t *thread) takeArchiveDelta() archiveDelta {
	t.mu.Lock()
	defer t.mu.Unlock()
	delta := archiveDelta{
		Reset:  t.archiveReset,
		Events: t.pendingArchive,
	}
	t.archiveReset = false
	t.pendingArchive = nil
	return delta
}

func (t *thread) isLazyEvents() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lazyEvents
}

func (t *thread) evictHotRingForArchive() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.archived || len(t.pendingArchive) > 0 {
		return
	}
	t.ring.reset()
	t.lazyEvents = true
}

func (t *thread) hydrateFromArchive(events []SessionEvent, legacyTruncated bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.lazyEvents {
		return
	}
	tail, hasEarlier := splitHotTail(events, ringCap, ringByteCap)
	t.ring.load(tail, false)
	t.hasEarlierHistory = hasEarlier
	t.legacyTruncated = legacyTruncated
	t.lazyEvents = false
	if len(events) > 0 && events[len(events)-1].Seq > t.seq {
		t.seq = events[len(events)-1].Seq
	}
}

func (t *thread) archiveRefTime() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	if ts, err := time.Parse(time.RFC3339, strings.TrimSpace(t.archivedAt)); err == nil {
		return ts.UTC()
	}
	if !t.lastActiveAt.IsZero() {
		return t.lastActiveAt.UTC()
	}
	if ts, err := time.Parse(time.RFC3339, strings.TrimSpace(t.createdAt)); err == nil {
		return ts.UTC()
	}
	return time.Time{}
}

func (t *thread) queuedPromptItemsLocked() []QueuedPromptItem {
	if len(t.promptQueue) == 0 {
		return nil
	}
	out := make([]QueuedPromptItem, len(t.promptQueue))
	for i, qp := range t.promptQueue {
		out[i] = QueuedPromptItem{
			ID:       qp.id,
			Text:     qp.text,
			Files:    slices.Clone(qp.files),
			Mode:     qp.mode,
			QueuedAt: qp.queuedAt,
		}
	}
	return out
}

func (t *thread) hasHardOrInterruptQueuedLocked() bool {
	for _, qp := range t.promptQueue {
		if qp.mode == PromptDeliveryHard || qp.mode == PromptDeliveryInterrupt {
			return true
		}
	}
	return false
}

func (t *thread) insertQueuedPromptLocked(qp queuedUserPrompt) {
	switch qp.mode {
	case PromptDeliveryInterrupt:
		// Interrupt automatically clears the full prior thread backlog so only the interrupting prompt runs.
		t.promptQueue = []queuedUserPrompt{qp}
	case PromptDeliveryHard:
		// Steer goes ahead of all soft prompts, preserving FIFO order among interrupt/hard prompts.
		insertAt := len(t.promptQueue)
		for i, existing := range t.promptQueue {
			if existing.mode == PromptDeliverySoft {
				insertAt = i
				break
			}
		}
		t.promptQueue = slices.Insert(t.promptQueue, insertAt, qp)
	default:
		t.promptQueue = append(t.promptQueue, qp)
	}
}

func (t *thread) removeUnreadSteerLocked(seq int64) {
	if seq <= 0 || len(t.unreadSteerSeqs) == 0 {
		return
	}
	kept := t.unreadSteerSeqs[:0]
	for _, s := range t.unreadSteerSeqs {
		if s != seq {
			kept = append(kept, s)
		}
	}
	if len(kept) == 0 {
		t.unreadSteerSeqs = nil
	} else {
		t.unreadSteerSeqs = kept
	}
}

func (t *thread) flushSteerReadsLocked() []SessionEvent {
	if len(t.unreadSteerSeqs) == 0 {
		return nil
	}
	evs := make([]SessionEvent, 0, len(t.unreadSteerSeqs))
	for _, seq := range t.unreadSteerSeqs {
		evs = append(evs, SessionEvent{Kind: EvSteerRead, TargetSeq: seq})
	}
	t.unreadSteerSeqs = nil
	return evs
}

func combineSteerBatch(batch []queuedUserPrompt) (queuedTurn, []SessionEvent, []int64) {
	if len(batch) == 1 {
		qp := batch[0]
		var evs []SessionEvent
		var reusedSeqs []int64
		if !qp.userEmitted {
			evs = []SessionEvent{{Kind: EvUserMessage, Text: qp.text, Delivery: PromptDeliveryHard}}
		} else if qp.userSeq > 0 {
			reusedSeqs = []int64{qp.userSeq}
		}
		return queuedTurn{prompt: qp.text, blocks: qp.blocks}, evs, reusedSeqs
	}
	evs := make([]SessionEvent, 0, len(batch))
	var reusedSeqs []int64
	texts := make([]string, 0, len(batch))
	var blocks []acp.ContentBlock
	for _, qp := range batch {
		if !qp.userEmitted {
			evs = append(evs, SessionEvent{Kind: EvUserMessage, Text: qp.text, Delivery: PromptDeliveryHard})
		} else if qp.userSeq > 0 {
			reusedSeqs = append(reusedSeqs, qp.userSeq)
		}
		if trimmed := strings.TrimSpace(qp.text); trimmed != "" {
			texts = append(texts, trimmed)
		}
		if len(qp.blocks) > 0 {
			blocks = append(blocks, qp.blocks...)
		} else if trimmed := strings.TrimSpace(qp.text); trimmed != "" {
			blocks = append(blocks, acp.TextBlock(trimmed))
		}
	}
	return queuedTurn{prompt: strings.Join(texts, "\n\n"), blocks: blocks}, evs, reusedSeqs
}

// popNextPromptTurnLocked pops the next queued user turn:
//   - If the head is PromptDeliveryHard (Steer), drains ALL consecutive pending Steer items and feeds them all at once.
//   - Otherwise (Queue / Interrupt), pops strictly ONE item so Queue delivers messages 1-by-1 after each AI reply.
func (t *thread) popNextPromptTurnLocked() (queuedTurn, []SessionEvent, bool) {
	if len(t.promptQueue) == 0 {
		return queuedTurn{}, nil, false
	}
	if t.promptQueue[0].mode == PromptDeliveryHard {
		end := 0
		for end < len(t.promptQueue) && t.promptQueue[end].mode == PromptDeliveryHard {
			end++
		}
		batch := append([]queuedUserPrompt(nil), t.promptQueue[:end]...)
		t.promptQueue = t.promptQueue[end:]
		qt, evs, reusedSeqs := combineSteerBatch(batch)
		if len(reusedSeqs) > 0 {
			t.unreadSteerSeqs = append(t.unreadSteerSeqs, reusedSeqs...)
		}
		return qt, evs, true
	}
	qp := t.promptQueue[0]
	t.promptQueue = t.promptQueue[1:]
	var evs []SessionEvent
	if !qp.userEmitted {
		evs = []SessionEvent{{Kind: EvUserMessage, Text: qp.text}}
	}
	return queuedTurn{prompt: qp.text, blocks: qp.blocks}, evs, true
}

// drainPendingSteerLocked removes and returns all pending PromptDeliveryHard items (preserving soft Queue items).
func (t *thread) drainPendingSteerLocked() []queuedUserPrompt {
	if len(t.promptQueue) == 0 {
		return nil
	}
	var drained []queuedUserPrompt
	kept := t.promptQueue[:0]
	for _, qp := range t.promptQueue {
		if qp.mode == PromptDeliveryHard {
			drained = append(drained, qp)
		} else {
			kept = append(kept, qp)
		}
	}
	if len(drained) == 0 {
		return nil
	}
	t.promptQueue = kept
	return drained
}

// drainSteerNudge drains all pending Steer items for MCP tool-response injection while a turn is active,
// emitting EvUserMessage for each so the transcript reflects immediate delivery.
func (t *thread) drainSteerNudge() []string {
	var texts []string
	t.update(func() []SessionEvent {
		if t.queuePaused || t.cancelling || (t.state != StateRunning && t.state != StateWaitingPermission) {
			return nil
		}
		batch := t.drainPendingSteerLocked()
		if len(batch) == 0 {
			return nil
		}
		evs := make([]SessionEvent, 0, len(batch)+1)
		for _, qp := range batch {
			texts = append(texts, qp.text)
			if !qp.userEmitted {
				evs = append(evs, SessionEvent{Kind: EvUserMessage, Text: qp.text, Delivery: PromptDeliveryHard})
			} else if qp.userSeq > 0 {
				t.unreadSteerSeqs = append(t.unreadSteerSeqs, qp.userSeq)
			}
		}
		return append(evs, t.stateEventLocked())
	})
	return texts
}

// Snapshot returns the status, pending permissions and compacted history.
func (t *thread) Snapshot() SessionSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	perms := make([]PermissionRequest, 0, len(t.pending))
	for _, p := range t.pending {
		perms = append(perms, p.req)
	}
	lastActive := ""
	if !t.lastActiveAt.IsZero() {
		lastActive = t.lastActiveAt.UTC().Format(time.RFC3339)
	}
	return SessionSnapshot{
		ThreadID: t.id, WorkspaceID: t.workspaceID, Scratch: t.scratch, Title: t.title, TitleSource: t.titleSource,
		SessionID: t.sessionID, State: t.state, Archived: t.archived, Harness: t.harness, AccountID: t.accountID,
		Model: t.model, Effort: t.effort, Ultracode: t.ultracode, Branch: t.branchName, Cwd: t.cwd,
		EnvTarget: t.envTarget, EnvSummary: t.envSummary, GuestCwd: t.guestCwd,
		SandboxMode: t.sandboxMode, SandboxBackend: t.sandboxBackend,
		PermissionMode: t.mode,
		AvailableModes: cloneSessionModes(t.availableModes), ConfigOptions: cloneConfigOptions(t.configOptions),
		AvailableCommands: cloneAvailableCommands(t.availableCommands),
		ContextUsed: t.contextUsed, ContextSize: t.contextSize,
		CostAmount: t.costAmount, CostCurrency: t.costCurrency,
		Error: t.errMsg, Recovering: t.recovering, CrashCount: t.crashCount,
		LastActiveAt: lastActive,
		ParentThreadID: t.parentThreadID, WorkerID: t.workerID, WorkerRepoPath: t.workerRepoPath, Role: t.role,
		LastSeq: t.seq, Truncated: t.truncatedLocked(), HasEarlierHistory: t.hasEarlierHistoryLocked(), PendingPermissions: perms,
		QueuedPrompts: t.queuedPromptItemsLocked(), ActiveToolCount: len(t.activeTools), QueuePaused: t.queuePaused,
		Events: t.ring.snapshot(),
	}
}

// info is the thread's roster entry.
func (t *thread) info() ThreadInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	lastActive := ""
	if !t.lastActiveAt.IsZero() {
		lastActive = t.lastActiveAt.UTC().Format(time.RFC3339)
	}
	return ThreadInfo{
		ThreadID: t.id, Title: t.title, TitleSource: t.titleSource, WorkspaceID: t.workspaceID, Scratch: t.scratch,
		Harness: t.harness, AccountID: t.accountID, Cwd: t.cwd,
		EnvTarget: t.envTarget, EnvSummary: t.envSummary, GuestCwd: t.guestCwd,
		SandboxMode: t.sandboxMode, SandboxBackend: t.sandboxBackend,
		Branch: t.branchName, State: t.state, Archived: t.archived, ArchivedAt: t.archivedAt,
		SessionID: t.sessionID, Model: t.model, Effort: t.effort, Ultracode: t.ultracode, Error: t.errMsg,
		Recovering: t.recovering, CrashCount: t.crashCount,
		CreatedAt: t.createdAt, LastActiveAt: lastActive, ParentThreadID: t.parentThreadID, WorkerID: t.workerID,
		WorkerRepoPath: t.workerRepoPath, Role: t.role,
	}
}

func (t *thread) setAccountID(id string) {
	t.mu.Lock()
	t.accountID = strings.TrimSpace(id)
	t.mu.Unlock()
}

func (t *thread) getAccountID() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.accountID
}

func (t *thread) setModelAndEffort(rawModel, rawEffort string) {
	model, effort := SplitModelAndEffort(rawModel, rawEffort)
	t.mu.Lock()
	t.requestedModel = model
	t.effort = effort
	if model != "" && t.model == "" {
		t.model = model
	}
	t.mu.Unlock()
}

func (t *thread) getModelAndEffort() (string, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.requestedModel, t.effort
}

func (t *thread) setUltracode(enabled bool) {
	t.mu.Lock()
	t.ultracode = enabled
	t.mu.Unlock()
}

func (t *thread) getUltracode() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.ultracode
}

// setTitle renames the thread explicitly (blocks future agent auto-renames).
func (t *thread) setTitle(title string) {
	t.mu.Lock()
	t.title = title
	t.titleSource = TitleSourceUser
	t.userRenamed = true
	t.mu.Unlock()
}

func (t *thread) isArchived() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.archived
}

func (t *thread) setArchived(archived bool, archivedAt string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.archived == archived {
		return false
	}
	t.archived = archived
	t.archivedAt = archivedAt
	return true
}

func (t *thread) isIdleSince(cutoff time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.archived || t.state != StateIdle || len(t.pending) > 0 || len(t.inbox) > 0 || len(t.promptQueue) > 0 {
		return false
	}
	if t.lastActiveAt.IsZero() {
		return false
	}
	return !t.lastActiveAt.After(cutoff)
}

// startPlan is a start or resume that begin/beginResume/beginAutoResume has committed to and finish carries out.
type startPlan struct {
	cfg            acp.AgentConfig
	cwd            string
	harness        string
	gen            uint64
	ctx            context.Context
	cancel         context.CancelFunc
	resume         bool
	autoRecover    bool
	attempt        int
	priorSessionID string
	hadHistory     bool
}

// Start launches the harness and completes initialize and session/new. It is allowed from stopped or error (or while
// auto-recovery is active, which it supersedes), empties the history, and blocks until the session is idle or has
// failed. Stop aborts it.
func (t *thread) Start(req StartSessionRequest) (SessionSnapshot, error) {
	p, err := t.begin(req)
	if err != nil {
		return SessionSnapshot{}, err
	}
	return t.finish(p)
}

// Resume launches the harness from stopped or error (or supersedes an in-flight auto-recovery) while preserving the
// compacted event history and any queued A2A inbox turns. When the thread has a prior sessionId and the agent
// advertises loadSession, it calls session/load; otherwise it falls back cleanly to session/new with an explanatory
// system notice.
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
	var (
		oldClient        *acp.Client
		oldCancelStart   context.CancelFunc
		oldCancelRecover context.CancelFunc
	)
	t.update(func() []SessionEvent {
		switch {
		case t.closed:
			err = ErrThreadClosed
			return nil
		case t.archived:
			err = ErrThreadArchived
			return nil
		case t.state != StateStopped && t.state != StateError && !(t.state == StateStarting && t.recovering):
			err = ErrSessionActive
			return nil
		}
		hadHistory := len(t.ring.events) > 0 || t.ring.truncated
		oldClient, oldCancelStart, oldCancelRecover = t.client, t.startCancel, t.recoverCancel
		t.client, t.recoverCancel = nil, nil
		t.hadLiveSession = false
		t.recovering, t.crashCount, t.recoveryTimes = false, 0, nil
		t.gen++
		p.gen = t.gen
		dropEvs := t.dropInboxLocked("session restarted fresh")
		t.ring.reset()
		t.hasEarlierHistory, t.legacyTruncated, t.lazyEvents = false, false, false
		t.pendingArchive, t.archiveReset = nil, true
		t.suppressReplay = false
		t.turnOutput, t.lastOutput, t.sentToParent = "", "", false
		t.commsInjected = false
		t.state, t.harness, t.cwd, t.branchName = StateStarting, harness, cwd, branch
		t.sandboxMode, t.sandboxBackend = "", ""
		t.sessionID, t.lastSessionID, t.model, t.mode, t.errMsg = "", "", "", "", ""
		t.startCancel = cancel
		var evs []SessionEvent
		if hadHistory {
			evs = append(evs, SessionEvent{Kind: EvClear})
		}
		evs = append(evs, dropEvs...)
		return append(evs, t.stateEventLocked())
	})
	if err != nil {
		cancel()
		return nil, err
	}
	if oldCancelRecover != nil {
		oldCancelRecover()
	}
	if oldCancelStart != nil {
		oldCancelStart()
	}
	if oldClient != nil {
		oldClient.Close()
	}
	t.revokeAllMCP()
	return p, nil
}

// beginResume resolves the thread's existing harness and cwd and moves it to starting while preserving eventRing,
// lastSessionID, and any queued A2A inbox turns. finish must follow.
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
	var (
		oldClient        *acp.Client
		oldCancelStart   context.CancelFunc
		oldCancelRecover context.CancelFunc
	)
	t.update(func() []SessionEvent {
		switch {
		case t.closed:
			err = ErrThreadClosed
			return nil
		case t.archived:
			err = ErrThreadArchived
			return nil
		case t.state != StateStopped && t.state != StateError && !(t.state == StateStarting && t.recovering):
			err = ErrSessionActive
			return nil
		}
		oldClient, oldCancelStart, oldCancelRecover = t.client, t.startCancel, t.recoverCancel
		t.client, t.recoverCancel = nil, nil
		t.recovering, t.crashCount, t.recoveryTimes = false, 0, nil
		p.priorSessionID = t.lastSessionID
		p.hadHistory = len(t.ring.events) > 0 || t.ring.truncated
		t.gen++
		p.gen = t.gen
		t.suppressReplay = p.hadHistory
		t.turnOutput, t.sentToParent = "", false
		t.commsInjected = false
		t.state, t.harness, t.cwd, t.branchName = StateStarting, harness, cwd, branch
		t.sessionID, t.model, t.mode, t.errMsg = "", "", "", ""
		t.startCancel = cancel
		return []SessionEvent{t.stateEventLocked()}
	})
	if err != nil {
		cancel()
		return nil, err
	}
	if oldCancelRecover != nil {
		oldCancelRecover()
	}
	if oldCancelStart != nil {
		oldCancelStart()
	}
	if oldClient != nil {
		oldClient.Close()
	}
	t.revokeAllMCP()
	return p, nil
}

// beginAutoResume transitions a recovering thread from backoff wait into its active recovery handshake, preserving
// eventRing, lastSessionID, recovering=true, crashCount=attempt, and queued A2A turns.
func (t *thread) beginAutoResume(expectedGen uint64, attempt int) (*startPlan, error) {
	t.mu.Lock()
	if t.closed || t.gen != expectedGen || !t.recovering {
		t.mu.Unlock()
		return nil, ErrStartAborted
	}
	rawHarness, rawCwd := t.harness, t.cwd
	t.mu.Unlock()

	cfg, err := t.lookup(rawHarness)
	if err != nil {
		return nil, t.failStart(&startPlan{gen: expectedGen, autoRecover: true, attempt: attempt}, nil, err)
	}
	cwd, err := t.resolveCwd(rawCwd)
	if err != nil {
		return nil, t.failStart(&startPlan{gen: expectedGen, autoRecover: true, attempt: attempt}, nil, err)
	}
	branch := t.branch(cwd)
	harness := cfg.ID
	if harness == "" {
		harness = rawHarness
	}

	ctx, cancel := context.WithTimeout(context.Background(), handshakeTimeout)
	p := &startPlan{
		cfg: cfg, cwd: cwd, harness: harness, ctx: ctx, cancel: cancel,
		resume: true, autoRecover: true, attempt: attempt,
	}
	var aborted bool
	t.update(func() []SessionEvent {
		if t.closed || t.gen != expectedGen || !t.recovering {
			aborted = true
			return nil
		}
		p.priorSessionID = t.lastSessionID
		p.hadHistory = len(t.ring.events) > 0 || t.ring.truncated
		t.gen++
		p.gen = t.gen
		t.recoverCancel = nil
		t.recovering = true
		t.crashCount = attempt
		t.suppressReplay = p.hadHistory
		t.turnOutput, t.sentToParent = "", false
		t.commsInjected = false
		t.state, t.harness, t.cwd, t.branchName = StateStarting, harness, cwd, branch
		t.sessionID, t.model, t.mode, t.errMsg = "", "", "", ""
		t.startCancel = cancel
		return []SessionEvent{
			{Kind: EvSystem, Message: fmt.Sprintf("recovering session (attempt %d/%d)", attempt, t.maxRetriesLocked())},
			t.stateEventLocked(),
		}
	})
	if aborted {
		cancel()
		return nil, ErrStartAborted
	}
	t.revokeAllMCP()
	return p, nil
}

func (t *thread) revokeAllMCP() {
	if t.revokeMCP != nil {
		t.revokeMCP(t.id)
	}
	if t.revokeVaultMCP != nil {
		t.revokeVaultMCP(t.id)
	}
	if t.revokeBrowserMCP != nil {
		t.revokeBrowserMCP(t.id)
	}
}

// finish runs the start or resume that begin/beginResume/beginAutoResume committed to.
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

	launchCfg := p.cfg
	launchHostDir := cwd
	acpCwd := cwd
	mcpForwarded := true
	var envTarget, envSummary, guestCwd, envMCPNotice string
	var sandboxMode, sandboxBackend string
	if t.prepareLaunch != nil {
		launch, prepErr := t.prepareLaunch(ctx, p.cfg, cwd)
		if prepErr != nil {
			return SessionSnapshot{}, t.failStart(p, nil, prepErr)
		}
		launchCfg = launch.AgentConfig
		if strings.TrimSpace(launch.HostDir) != "" {
			launchHostDir = launch.HostDir
		}
		sandboxMode = strings.ToLower(strings.TrimSpace(launch.SandboxMode))
		if sandboxMode == config.SandboxOff {
			sandboxMode = ""
		}
		if sandboxMode != "" {
			sandboxBackend = strings.TrimSpace(launch.SandboxBackend)
		}
		envTarget = strings.ToLower(strings.TrimSpace(launch.EnvTarget))
		if envTarget == config.EnvLocal {
			envTarget = ""
		}
		if envTarget != "" {
			envSummary = strings.TrimSpace(launch.EnvSummary)
			if strings.TrimSpace(launch.GuestWorkDir) != "" {
				guestCwd = strings.TrimSpace(launch.GuestWorkDir)
				acpCwd = guestCwd
			}
			mcpForwarded = launch.MCPForwarded
			envMCPNotice = strings.TrimSpace(launch.MCPNotice)
		} else if !launch.MCPForwarded && strings.TrimSpace(launch.MCPNotice) != "" {
			mcpForwarded = false
			envMCPNotice = strings.TrimSpace(launch.MCPNotice)
		} else {
			mcpForwarded = true
		}
	}

	t.mu.Lock()
	abortedBeforeStart := t.gen != gen
	t.mu.Unlock()
	if abortedBeforeStart {
		if launchCfg.OnCleanup != nil {
			launchCfg.OnCleanup()
		}
		return SessionSnapshot{}, ErrStartAborted
	}

	client, err := acp.Start(launchCfg, launchHostDir, &sessionHandler{t: t, gen: gen})
	if err != nil {
		return SessionSnapshot{}, t.failStart(p, nil, err)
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

	init, err := client.Initialize(ctx, ClientInfo)
	if err != nil {
		return SessionSnapshot{}, t.failStart(p, client, err)
	}

	var mcpServers []acp.McpServer
	var mcpNotice string
	if !mcpForwarded {
		t.revokeAllMCP()
		if t.globalMCP != nil {
			for _, gs := range t.globalMCP(init.SupportsHTTPMCP(), init.SupportsSSEMCP()) {
				if isReservedMCPServerName(gs.Name) || gs.Type == "stdio" || isLocalhostURL(gs.URL) {
					continue
				}
				mcpServers = append(mcpServers, gs)
			}
		}
	} else {
		if t.mcpServer != nil {
			if init.SupportsHTTPMCP() {
				srv, tokErr := t.mcpServer(t.id)
				if tokErr != nil {
					return SessionSnapshot{}, t.failStart(p, client, tokErr)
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
		if t.vaultMCP != nil {
			if init.SupportsHTTPMCP() {
				if srv, ok := t.vaultMCP(t.id); ok {
					mcpServers = append(mcpServers, srv)
				}
			} else if t.revokeVaultMCP != nil {
				t.revokeVaultMCP(t.id)
			}
		}
		if t.browserMCP != nil {
			if init.SupportsHTTPMCP() {
				if srv, ok := t.browserMCP(t.id); ok {
					mcpServers = append(mcpServers, srv)
				}
			} else if t.revokeBrowserMCP != nil {
				t.revokeBrowserMCP(t.id)
			}
		}
		if t.globalMCP != nil {
			for _, gs := range t.globalMCP(init.SupportsHTTPMCP(), init.SupportsSSEMCP()) {
				if isReservedMCPServerName(gs.Name) {
					continue
				}
				mcpServers = append(mcpServers, gs)
			}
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
		sessConfig []acp.ConfigOption
		startMsg   string
	)
	if p.resume {
		if p.priorSessionID != "" && init.SupportsLoadSession() {
			loaded, loadErr := client.LoadSession(ctx, p.priorSessionID, acpCwd, mcpServers...)
			if loadErr == nil {
				sessID, sessModes, sessModels, sessConfig = loaded.SessionID, loaded.Modes, loaded.Models, loaded.ConfigOptions
				if p.autoRecover {
					startMsg = fmt.Sprintf("session recovered via session/load: %s in %s", agent, acpCwd)
				} else {
					startMsg = fmt.Sprintf("session resumed: %s in %s", agent, acpCwd)
				}
			} else if isFatalHandshakeError(ctx, loadErr) {
				return SessionSnapshot{}, t.failStart(p, client, loadErr)
			} else {
				// Partial replay may have updated t.mode before session/load failed; scrub it before falling back.
				t.mu.Lock()
				if t.gen == gen {
					t.mode = ""
				}
				t.mu.Unlock()
				sess, newErr := client.NewSession(ctx, acpCwd, mcpServers...)
				if newErr != nil {
					return SessionSnapshot{}, t.failStart(p, client, newErr)
				}
				sessID, sessModes, sessModels, sessConfig = sess.SessionID, sess.Modes, sess.Models, sess.ConfigOptions
				startMsg = fmt.Sprintf("prior session %s could not be loaded (%v); started new session in %s with scrollback preserved",
					p.priorSessionID, loadErr, acpCwd)
			}
		} else {
			sess, newErr := client.NewSession(ctx, acpCwd, mcpServers...)
			if newErr != nil {
				return SessionSnapshot{}, t.failStart(p, client, newErr)
			}
			sessID, sessModes, sessModels, sessConfig = sess.SessionID, sess.Modes, sess.Models, sess.ConfigOptions
			if p.priorSessionID == "" {
				startMsg = fmt.Sprintf("session resumed as new session (no prior sessionId): %s in %s", agent, acpCwd)
			} else {
				startMsg = fmt.Sprintf("session resumed as new session (%s does not support session/load); prior scrollback preserved", agent)
			}
		}
	} else {
		sess, newErr := client.NewSession(ctx, acpCwd, mcpServers...)
		if newErr != nil {
			return SessionSnapshot{}, t.failStart(p, client, newErr)
		}
		sessID, sessModes, sessModels, sessConfig = sess.SessionID, sess.Modes, sess.Models, sess.ConfigOptions
		startMsg = fmt.Sprintf("session started: %s in %s", agent, acpCwd)
	}

	var remoteBr string
	if envTarget != "" && t.remoteBranch != nil {
		t.mu.Lock()
		curBranch := t.branchName
		t.mu.Unlock()
		if curBranch == "" {
			remoteBr = strings.TrimSpace(t.remoteBranch(ctx, acpCwd))
		}
	}

	reqModel, reqEffort := t.getModelAndEffort()
	appliedModel, appliedEffort, updatedConfig := applyInitialSessionConfig(ctx, client, sessID, sessModels, sessConfig, reqModel, reqEffort)
	if len(updatedConfig) > 0 {
		sessConfig = updatedConfig
	}
	if t.getUltracode() {
		if opt := findConfigOption(sessConfig, "ultracode"); opt != nil && strings.EqualFold(strings.TrimSpace(opt.CurrentValue), "off") {
			if next, ucErr := client.SetConfigOption(ctx, sessID, opt.ID, "on"); ucErr == nil {
				if len(next) > 0 {
					sessConfig = next
				} else {
					opt.CurrentValue = "on"
				}
			}
		}
	}

	t.mu.Lock()
	autoApprove := t.autoApprovePermissions
	t.mu.Unlock()

	var appliedMode string
	if autoApprove && sessModes != nil {
		if targetMode := selectBypassMode(sessModes); targetMode != "" && targetMode != sessModes.CurrentModeID {
			if modeErr := client.SetMode(ctx, sessID, targetMode); modeErr == nil {
				sessModes.CurrentModeID = targetMode
				appliedMode = targetMode
				for i := range sessConfig {
					if strings.EqualFold(strings.TrimSpace(sessConfig[i].Category), "mode") ||
						strings.EqualFold(strings.TrimSpace(sessConfig[i].ID), "mode") {
						sessConfig[i].CurrentValue = targetMode
					}
				}
			}
		}
	}
	if autoApprove && appliedMode == "" {
		if opt := findConfigOption(sessConfig, "mode"); opt != nil && !isBypassModeID(opt.CurrentValue) {
			var targetVal string
			for _, o := range opt.Options {
				if isBypassModeID(o.Value) || isBypassModeID(o.Name) {
					targetVal = o.Value
					break
				}
			}
			if targetVal != "" {
				if next, cfgErr := client.SetConfigOption(ctx, sessID, opt.ID, targetVal); cfgErr == nil {
					appliedMode = targetVal
					if len(next) > 0 {
						sessConfig = next
					} else {
						opt.CurrentValue = targetVal
					}
				}
			}
		}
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
		t.hadLiveSession = true
		t.recovering = false
		t.crashCount = 0
		t.recoverCancel = nil
		t.sessionID = sessID
		t.lastSessionID = sessID
		t.envTarget = envTarget
		t.envSummary = envSummary
		t.guestCwd = guestCwd
		t.sandboxMode = sandboxMode
		t.sandboxBackend = sandboxBackend
		if remoteBr != "" && t.branchName == "" {
			t.branchName = remoteBr
		}
		t.supportsSessionClose = init.SupportsSessionClose()
		t.steerMethod = init.SteerMethod()
		t.supportsEmbeddedContext = init.SupportsEmbeddedContext()
		sid = sessID
		t.availableModes = convertSessionModes(sessModes)
		if len(sessConfig) > 0 {
			t.configOptions = convertConfigOptions(sessConfig)
		}
		if appliedModel != "" {
			t.model = appliedModel
		} else if sessModels != nil && sessModels.CurrentModelID != "" {
			t.model = sessModels.CurrentModelID
		} else if t.requestedModel != "" {
			t.model = t.requestedModel
		}
		if appliedEffort != "" {
			t.effort = appliedEffort
		}
		if appliedMode != "" {
			t.mode = appliedMode
		} else if sessModes != nil && t.mode == "" {
			t.mode = sessModes.CurrentModeID
		}
		t.syncFromConfigOptionsLocked()
		evs := []SessionEvent{
			{Kind: EvSystem, Message: startMsg},
		}
		if sandboxMode != "" {
			sandboxMsg := fmt.Sprintf("sandbox active: %s", sandboxMode)
			if sandboxBackend != "" {
				sandboxMsg = fmt.Sprintf("sandbox active: %s (%s)", sandboxMode, sandboxBackend)
			}
			evs = append(evs, SessionEvent{Kind: EvSystem, Message: sandboxMsg})
		}
		if envMCPNotice != "" {
			evs = append(evs, SessionEvent{Kind: EvSystem, Message: envMCPNotice})
		}
		if mcpNotice != "" && mcpNotice != envMCPNotice {
			evs = append(evs, SessionEvent{Kind: EvSystem, Message: mcpNotice})
		}
		if len(t.promptQueue) > 0 && !t.queuePaused {
			qt, qevs, ok := t.popNextPromptTurnLocked()
			if ok {
				evs = append(evs, qevs...)
				firstTurn = &qt
				t.state, t.cancelling, t.cancelForQueue = StateRunning, false, false
				t.resetTurnTrackingLocked()
			}
		} else if len(t.inbox) > 0 {
			qt := t.inbox[0]
			t.inbox = t.inbox[1:]
			firstTurn = &qt
			t.state, t.cancelling, t.cancelForQueue = StateRunning, false, false
			t.resetTurnTrackingLocked()
		} else {
			t.state = StateIdle
		}
		return append(evs, t.stateEventLocked())
	})
	if err != nil {
		t.revokeAllMCP()
		client.Close()
		return SessionSnapshot{}, err
	}
	go t.watch(gen, client)
	if firstTurn != nil {
		go t.runTurn(gen, client, sid, *firstTurn)
	}
	return t.Snapshot(), nil
}

func isAuthRequiredError(err error) bool {
	var rpcErr *acp.Error
	return errors.As(err, &rpcErr) && rpcErr.Code == acp.CodeAuthRequired
}

func isFatalHandshakeError(ctx context.Context, err error) bool {
	if ctx.Err() != nil || errors.Is(err, acp.ErrClosed) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	return isAuthRequiredError(err)
}

// failStart reports a start or auto-recovery handshake failure, then ends the client. If the start was already
// abandoned by Stop or by superseding Start/Resume, it only returns the reason.
func (t *thread) failStart(p *startPlan, client *acp.Client, cause error) error {
	gen := p.gen
	err := cause
	revoked := false
	var recPlan *recoveryPlan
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
		revoked = true
		t.state, t.errMsg = StateError, cause.Error()

		if p.autoRecover {
			if isAuthRequiredError(cause) {
				t.recovering = false
				t.crashCount = p.attempt
				t.hadLiveSession = false
				t.recoverCancel = nil
				evs := []SessionEvent{
					{Kind: EvError, Message: "recovery failed: " + cause.Error()},
					{Kind: EvSystem, Message: "auto-recovery aborted: harness requires authentication"},
				}
				evs = append(evs, t.dropInboxLocked("session recovery aborted (authentication required)")...)
				return append(evs, t.stateEventLocked())
			}
			evs := []SessionEvent{{Kind: EvError, Message: fmt.Sprintf("recovery attempt %d/%d failed: %v",
				p.attempt, t.maxRetriesLocked(), cause)}}
			evs, recPlan = t.scheduleAutoRecoveryLocked(fmt.Sprintf("recovery attempt %d failed", p.attempt), evs)
			return append(evs, t.stateEventLocked())
		}

		t.recovering, t.crashCount = false, 0
		evs := []SessionEvent{{Kind: EvError, Message: "start failed: " + cause.Error()}}
		evs = append(evs, t.dropInboxLocked("session start failed")...)
		return append(evs, t.stateEventLocked())
	})
	if revoked {
		t.revokeAllMCP()
	}
	if client != nil {
		client.Close()
	}
	if recPlan != nil {
		go t.runRecovery(recPlan)
	}
	return err
}

func (t *thread) maxRetriesLocked() int {
	if t.maxCrashRetries < 0 {
		return 0
	}
	return t.maxCrashRetries
}

func (t *thread) backoffDurationLocked(attempt int) time.Duration {
	if t.backoff != nil {
		return t.backoff(attempt)
	}
	return defaultBackoffDuration(attempt)
}

func (t *thread) afterTimer(d time.Duration) <-chan time.Time {
	if t.after != nil {
		return t.after(d)
	}
	return time.After(d)
}

func (t *thread) dropInboxLocked(reason string) []SessionEvent {
	var evs []SessionEvent
	if n := len(t.inbox); n > 0 {
		t.inbox = nil
		evs = append(evs, SessionEvent{
			Kind:    EvSystem,
			Message: fmt.Sprintf("dropped %d queued A2A message(s): %s", n, reason),
		})
	}
	if n := len(t.promptQueue); n > 0 {
		t.promptQueue = nil
		t.queuePaused = false
		evs = append(evs, SessionEvent{
			Kind:    EvSystem,
			Message: fmt.Sprintf("dropped %d queued prompt(s): %s", n, reason),
		})
	}
	return evs
}

// scheduleAutoRecoveryLocked evaluates the rolling crash window and either schedules the next exponential-backoff
// recovery attempt (preserving scrollback and queued A2A messages) or marks auto-recovery exhausted.
func (t *thread) scheduleAutoRecoveryLocked(prefix string, evs []SessionEvent) ([]SessionEvent, *recoveryPlan) {
	maxRetries := t.maxRetriesLocked()
	if t.closed || maxRetries == 0 {
		t.recovering = false
		t.crashCount = 0
		t.hadLiveSession = false
		evs = append(evs, t.dropInboxLocked("session exited")...)
		return evs, nil
	}

	now := t.now()
	window := t.crashWindow
	if window <= 0 {
		window = defaultCrashWindow
	}
	cutoff := now.Add(-window)
	kept := t.recoveryTimes[:0]
	for _, ts := range t.recoveryTimes {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}
	t.recoveryTimes = kept

	if len(t.recoveryTimes) >= maxRetries {
		t.recovering = false
		t.crashCount = maxRetries
		t.hadLiveSession = false
		t.recoverCancel = nil
		evs = append(evs, t.dropInboxLocked("auto-recovery exhausted")...)
		evs = append(evs, SessionEvent{
			Kind:    EvSystem,
			Message: fmt.Sprintf("auto-recovery exhausted after %d attempts; use Resume or Restart", maxRetries),
		})
		return evs, nil
	}

	t.recoveryTimes = append(t.recoveryTimes, now)
	attempt := len(t.recoveryTimes)
	delay := t.backoffDurationLocked(attempt)

	if t.recoverCancel != nil {
		t.recoverCancel()
	}
	recCtx, recCancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.recoverCancel = recCancel

	keptDones := t.recoverDones[:0]
	for _, ch := range t.recoverDones {
		select {
		case <-ch:
		default:
			keptDones = append(keptDones, ch)
		}
	}
	t.recoverDones = append(keptDones, done)

	t.recovering = true
	t.crashCount = attempt
	if n := len(t.inbox); n > 0 {
		evs = append(evs, SessionEvent{
			Kind:    EvSystem,
			Message: fmt.Sprintf("preserving %d queued A2A message(s) across recovery", n),
		})
	}
	evs = append(evs, SessionEvent{
		Kind:    EvSystem,
		Message: fmt.Sprintf("%s; auto-recovery attempt %d/%d in %s", prefix, attempt, maxRetries, delay),
	})
	return evs, &recoveryPlan{
		gen:     t.gen,
		attempt: attempt,
		delay:   delay,
		ctx:     recCtx,
		done:    done,
	}
}

func (t *thread) runRecovery(rp *recoveryPlan) {
	defer close(rp.done)
	select {
	case <-rp.ctx.Done():
		return
	case <-t.afterTimer(rp.delay):
	}
	if rp.ctx.Err() != nil {
		return
	}
	p, err := t.beginAutoResume(rp.gen, rp.attempt)
	if err != nil || p == nil {
		return
	}
	_, _ = t.finish(p)
}

func (t *thread) onUnexpectedExitLocked(c *acp.Client, fallbackErr string, resolved *[]*pendingPermission) ([]SessionEvent, *recoveryPlan) {
	t.gen++
	t.client, t.startCancel = nil, nil
	t.suppressReplay = false
	evs := t.dropPendingLocked(resolved)

	errMsg := fallbackErr
	select {
	case <-c.Done():
		errMsg = "agent exited (" + c.ExitReason() + ")"
	default:
	}
	t.state, t.errMsg = StateError, errMsg
	t.sessionID, t.model, t.mode, t.cancelling, t.inFlightPrompts = "", "", "", false, 0
	t.unreadSteerSeqs = nil
	evs = append(evs, SessionEvent{Kind: EvError, Message: t.errMsg})

	if !t.closed && (t.hadLiveSession || t.recovering) {
		var recPlan *recoveryPlan
		evs, recPlan = t.scheduleAutoRecoveryLocked("agent exited unexpectedly", evs)
		return append(evs, t.stateEventLocked()), recPlan
	}
	t.recovering, t.crashCount = false, 0
	evs = append(evs, t.dropInboxLocked("session exited")...)
	return append(evs, t.stateEventLocked()), nil
}

// watch turns an unexpected agent exit into the error state and triggers bounded auto-recovery when eligible.
func (t *thread) watch(gen uint64, c *acp.Client) {
	<-c.Done()
	if c.Closing() {
		return
	}
	var (
		resolved []*pendingPermission
		revoked  bool
		recPlan  *recoveryPlan
	)
	t.update(func() []SessionEvent {
		if t.gen != gen {
			return nil
		}
		revoked = true
		var evs []SessionEvent
		evs, recPlan = t.onUnexpectedExitLocked(c, "agent exited ("+c.ExitReason()+")", &resolved)
		return evs
	})
	if revoked {
		t.revokeAllMCP()
	}
	replyCancelled(resolved)
	if recPlan != nil {
		go t.runRecovery(recPlan)
	}
}

// Stop ends the session: it aborts any start or recovery backoff, answers pending permissions as cancelled and ends
// the agent process. The history stays until the next Start or ClearEvents. Stopping a stopped session does nothing.
func (t *thread) Stop() { t.stop(false, "session stopped") }

// StopIdle stops an idle session due to the idle reaper with an explanatory notice, preserving scrollback and
// lastSessionID so the thread can resume seamlessly.
func (t *thread) StopIdle() { t.stop(false, "idle session stopped; resume to continue") }

// close stops the thread for good: it never starts again.
func (t *thread) close() { t.stop(true, "session stopped") }

func (t *thread) stop(closing bool, notice string) {
	var (
		client        *acp.Client
		closeSession  bool
		closeSID      string
		cancelStart   context.CancelFunc
		cancelRecover context.CancelFunc
		waitDones     []chan struct{}
		resolved      []*pendingPermission
	)
	t.update(func() []SessionEvent {
		if closing {
			t.closed = true
		}
		cancelRecover = t.recoverCancel
		t.recoverCancel = nil
		waitDones = slices.Clone(t.recoverDones)
		t.recoverDones = nil
		t.hadLiveSession = false
		t.recovering, t.crashCount, t.recoveryTimes = false, 0, nil

		if t.state == StateStopped {
			t.inbox = nil
			t.promptQueue = nil
			t.queuePaused = false
			t.activeTools = nil
			t.unreadSteerSeqs = nil
			return nil
		}
		t.gen++
		client, cancelStart = t.client, t.startCancel
		closeSession, closeSID = t.supportsSessionClose, t.sessionID
		t.client, t.startCancel = nil, nil
		t.supportsSessionClose = false
		t.steerMethod = ""
		t.supportsEmbeddedContext = false
		t.suppressReplay = false
		evs := t.dropPendingLocked(&resolved)
		evs = append(evs, t.dropInboxLocked("session stopped")...)
		t.state = StateStopped
		t.sessionID, t.model, t.mode, t.errMsg, t.cancelling, t.cancelForQueue = "", "", "", "", false, false
		t.activeTools = nil
		t.inFlightPrompts = 0
		t.unreadSteerSeqs = nil
		t.queuePaused = false
		t.availableModes, t.configOptions, t.availableCommands = nil, nil, nil
		return append(evs, SessionEvent{Kind: EvSystem, Message: notice}, t.stateEventLocked())
	})
	if cancelRecover != nil {
		cancelRecover()
	}
	if closing {
		t.cancelAllShellCommands()
	}
	t.revokeAllMCP()
	if cancelStart != nil {
		cancelStart()
	}
	replyCancelled(resolved)
	if client != nil {
		if closeSession && closeSID != "" {
			closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
			_ = client.CloseSession(closeCtx, closeSID)
			cancel()
		}
		client.Close()
	}
	for _, done := range waitDones {
		<-done
	}
}

func (t *thread) resetTurnTrackingLocked() {
	t.turnOutput = ""
	t.sentToParent = false
	t.activeTools = nil
	t.cancelForQueue = false
	t.inFlightPrompts = 1
}

// ListFiles searches workspace files rooted at this thread's cwd for @file autocomplete.
// For non-local environment threads whose guestCwd is not mapped locally, it falls back to the environment runner.
func (t *thread) ListFiles(query string) ([]FileMatch, error) {
	t.mu.Lock()
	cwd := t.cwd
	if cwd == "" {
		cwd = t.dir
	}
	envTarget := t.envTarget
	guestCwd := t.guestCwd
	remoteFn := t.remoteFiles
	t.mu.Unlock()
	if envTarget != "" && envTarget != config.EnvLocal && remoteFn != nil {
		ctx, cancel := context.WithTimeout(context.Background(), remoteBrowseTimeout)
		defer cancel()
		if matches, handled, err := remoteFn(ctx, guestCwd, query, defaultFileLimit); handled {
			return matches, err
		}
	}
	return listWorkspaceFiles(cwd, query, defaultFileLimit)
}

func isLocalhostURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

// SendPrompt starts a turn with text and returns once it is accepted; inline @file mentions in text are automatically
// resolved against the thread's cwd and attached as ACP resource blocks.
func (t *thread) SendPrompt(text string) error {
	return t.SendPromptWithFiles(text, nil)
}

// SendPromptWithFiles starts a turn with text plus explicit workspace file paths attached as ACP resource blocks (or
// inline text fallback when the agent does not advertise promptCapabilities.embeddedContext).
func (t *thread) SendPromptWithFiles(text string, files []string) error {
	if strings.TrimSpace(text) == "" {
		return ErrEmptyPrompt
	}
	t.mu.Lock()
	cwd := t.cwd
	if cwd == "" {
		cwd = t.dir
	}
	embedded := t.supportsEmbeddedContext
	envTarget := t.envTarget
	guestCwd := t.guestCwd
	readFn := t.remoteReadFile
	t.mu.Unlock()

	var reader remoteFileReader
	if envTarget != "" && envTarget != config.EnvLocal && guestCwd != "" && readFn != nil {
		reader = func(cleanRel string) (string, []byte, bool, error) {
			ctx, cancel := context.WithTimeout(context.Background(), remoteBrowseTimeout)
			defer cancel()
			return readFn(ctx, guestCwd, cleanRel, maxEmbeddedFileBytes+1)
		}
	}

	blocks, buildErr := buildPromptBlocksWithRemote(cwd, text, files, embedded, reader)
	if buildErr != nil {
		return buildErr
	}

	var (
		err    error
		client *acp.Client
		sid    string
		gen    uint64
	)
	t.update(func() []SessionEvent {
		if t.archived {
			err = ErrThreadArchived
			return nil
		}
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
	go t.runTurn(gen, client, sid, queuedTurn{prompt: text, blocks: blocks})
	return nil
}

func normalizeDeliveryMode(mode PromptDeliveryMode) (PromptDeliveryMode, error) {
	switch PromptDeliveryMode(strings.ToLower(strings.TrimSpace(string(mode)))) {
	case "", PromptDeliverySoft:
		return PromptDeliverySoft, nil
	case PromptDeliveryHard:
		return PromptDeliveryHard, nil
	case PromptDeliveryInterrupt:
		return PromptDeliveryInterrupt, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrInvalidDelivery, mode)
	}
}

// SubmitPrompt sends a prompt immediately when idle, or enqueues/steers/interrupts when busy according to mode:
//   - soft: queue FIFO to run automatically once the current turn finishes normally
//   - hard: steer at the next post-tool boundary (waits for any active tool calls to finish without killing them,
//     or cancels immediately if no tool is running)
//   - interrupt: cancel the active turn immediately (including any in-flight tool call) and send this prompt next
func (t *thread) SubmitPrompt(text string, files []string, mode PromptDeliveryMode) (SubmitPromptResult, error) {
	if strings.TrimSpace(text) == "" {
		return SubmitPromptResult{}, ErrEmptyPrompt
	}
	normMode, modeErr := normalizeDeliveryMode(mode)
	if modeErr != nil {
		return SubmitPromptResult{}, modeErr
	}

	t.mu.Lock()
	cwd := t.cwd
	if cwd == "" {
		cwd = t.dir
	}
	embedded := t.supportsEmbeddedContext
	envTarget := t.envTarget
	guestCwd := t.guestCwd
	readFn := t.remoteReadFile
	t.mu.Unlock()

	var reader remoteFileReader
	if envTarget != "" && envTarget != config.EnvLocal && guestCwd != "" && readFn != nil {
		reader = func(cleanRel string) (string, []byte, bool, error) {
			ctx, cancel := context.WithTimeout(context.Background(), remoteBrowseTimeout)
			defer cancel()
			return readFn(ctx, guestCwd, cleanRel, maxEmbeddedFileBytes+1)
		}
	}

	blocks, buildErr := buildPromptBlocksWithRemote(cwd, text, files, embedded, reader)
	if buildErr != nil {
		return SubmitPromptResult{}, buildErr
	}

	var (
		err               error
		res               SubmitPromptResult
		startNow          bool
		client            *acp.Client
		sid               string
		gen               uint64
		cancelClient      *acp.Client
		cancelSID         string
		steerClient       *acp.Client
		steerSID          string
		steerMethod       string
		promptSteerClient *acp.Client
		promptSteerSID    string
		promptSteerGen    uint64
		resolved          []*pendingPermission
	)
	t.update(func() []SessionEvent {
		if t.archived {
			err = ErrThreadArchived
			return nil
		}
		if t.closed {
			err = ErrThreadClosed
			return nil
		}
		switch t.state {
		case StateIdle:
			t.state, t.cancelling, t.cancelForQueue = StateRunning, false, false
			t.resetTurnTrackingLocked()
			client, sid, gen = t.client, t.sessionID, t.gen
			startNow = true
			res = SubmitPromptResult{Delivery: "sent", Depth: len(t.promptQueue)}
			return []SessionEvent{{Kind: EvUserMessage, Text: text}, t.stateEventLocked()}
		case StateRunning, StateWaitingPermission, StateStarting, StateError:
			if t.state == StateError && !t.recovering {
				err = ErrNoSession
				return nil
			}
			activeTurn := t.state == StateRunning || t.state == StateWaitingPermission
			if normMode == PromptDeliveryHard && activeTurn && !t.cancelling && t.client != nil && t.sessionID != "" {
				if t.steerMethod != "" {
					// Inject immediately via native _session/steering or session/steer — even while
					// tool calls are active. The harness buffers/injects at the earliest safe boundary
					// without cancelling active tools or racing Go's tool_call_update notifications.
					steerClient, steerSID, steerMethod = t.client, t.sessionID, t.steerMethod
					res = SubmitPromptResult{Delivery: "steering", Depth: len(t.promptQueue)}
					return nil
				}
				if strings.EqualFold(t.harness, "agy") && t.state == StateRunning && len(t.pending) == 0 {
					// Antigravity (agy acp 1.5+) steers an active turn via a concurrent session/prompt
					// RPC. Guard strictly on StateRunning + zero pending permissions to avoid agy's
					// permission-wait rejection/wedge.
					t.inFlightPrompts++
					promptSteerClient, promptSteerSID, promptSteerGen = t.client, t.sessionID, t.gen
					res = SubmitPromptResult{Delivery: "steering", Depth: len(t.promptQueue)}
					return nil
				}
			}
			if normMode != PromptDeliveryInterrupt && len(t.promptQueue) >= maxPromptQueue {
				err = fmt.Errorf("%w (limit %d)", ErrPromptQueueFull, maxPromptQueue)
				return nil
			}
			t.queuePaused = false
			t.promptQueueSeq++
			qid := fmt.Sprintf("q%d", t.promptQueueSeq)
			qp := queuedUserPrompt{
				id:       qid,
				text:     text,
				files:    slices.Clone(files),
				blocks:   blocks,
				mode:     normMode,
				queuedAt: t.now().UTC().Format(time.RFC3339),
			}
			t.insertQueuedPromptLocked(qp)
			var evs []SessionEvent
			switch normMode {
			case PromptDeliveryInterrupt:
				res = SubmitPromptResult{Delivery: "interrupting", QueueID: qid, Depth: len(t.promptQueue)}
				if activeTurn {
					t.cancelForQueue = true
					if !t.cancelling {
						t.cancelling = true
						cancelClient, cancelSID = t.client, t.sessionID
						evs = append(evs, t.dropPendingLocked(&resolved)...)
						if t.state == StateWaitingPermission {
							t.state = StateRunning
						}
					}
				}
			case PromptDeliveryHard:
				// Steer NEVER cancels the active turn (that is Interrupt). If the harness advertises
				// native mid-turn steering (session/steer), inject directly without cancelling; otherwise
				// keep the prompt at the priority head of the queue to run as soon as this turn finishes.
				res = SubmitPromptResult{Delivery: "steering", QueueID: qid, Depth: len(t.promptQueue)}
			default:
				res = SubmitPromptResult{Delivery: "queued", QueueID: qid, Depth: len(t.promptQueue)}
			}
			return append(evs, t.stateEventLocked())
		default:
			err = ErrNoSession
			return nil
		}
	})
	if err != nil {
		return SubmitPromptResult{}, err
	}
	if promptSteerClient != nil {
		doneCh := make(chan promptSteerResult, 1)
		go func(c *acp.Client, s string, blks []acp.ContentBlock) {
			reason, perr := c.Prompt(context.Background(), s, blks)
			doneCh <- promptSteerResult{reason: reason, err: perr}
		}(promptSteerClient, promptSteerSID, blocks)

		timer := time.NewTimer(promptSteerAckWindow)
		select {
		case r := <-doneCh:
			timer.Stop()
			if r.err == nil {
				// Concurrent steer accepted & returned immediately while the primary turn continues
				// (or completed as the final prompt). Emit EvUserMessage and complete refcount.
				nextTurn := t.completePromptTurn(
					promptSteerGen, promptSteerClient, promptSteerSID,
					queuedTurn{prompt: text, blocks: blocks}, r.reason, nil,
					SessionEvent{Kind: EvUserMessage, Text: text, Delivery: PromptDeliveryHard},
				)
				if nextTurn != nil {
					go t.runTurn(promptSteerGen, promptSteerClient, promptSteerSID, *nextTurn)
				}
				t.mu.Lock()
				res.Depth = len(t.promptQueue)
				t.mu.Unlock()
				return res, nil
			}
			// Synchronous rejection (e.g. pending question/permission race or older agy):
			// decrement inFlightPrompts and cleanly fall back without failing or wedging the turn.
			t.update(func() []SessionEvent {
				if t.gen == promptSteerGen && t.inFlightPrompts > 0 {
					t.inFlightPrompts--
				}
				if t.archived || t.closed {
					return nil
				}
				if t.state == StateIdle && t.client != nil && t.sessionID != "" {
					t.state, t.cancelling, t.cancelForQueue = StateRunning, false, false
					t.resetTurnTrackingLocked()
					client, sid, gen = t.client, t.sessionID, t.gen
					startNow = true
					res = SubmitPromptResult{Delivery: "sent", Depth: len(t.promptQueue)}
					return []SessionEvent{{Kind: EvUserMessage, Text: text}, t.stateEventLocked()}
				}
				if len(t.promptQueue) < maxPromptQueue {
					t.queuePaused = false
					t.promptQueueSeq++
					qid := fmt.Sprintf("q%d", t.promptQueueSeq)
					t.insertQueuedPromptLocked(queuedUserPrompt{
						id:       qid,
						text:     text,
						files:    slices.Clone(files),
						blocks:   blocks,
						mode:     PromptDeliveryHard,
						queuedAt: t.now().UTC().Format(time.RFC3339),
					})
					res = SubmitPromptResult{Delivery: "steering", QueueID: qid, Depth: len(t.promptQueue)}
					return []SessionEvent{t.stateEventLocked()}
				}
				return nil
			})
		case <-timer.C:
			// Concurrent steer accepted and blocking until steered turn completes: emit EvUserMessage
			// immediately so the user sees their steered message in the stream, and await completion.
			var emittedSeq int64
			t.update(func() []SessionEvent {
				if t.gen != promptSteerGen || t.closed {
					return nil
				}
				res.Depth = len(t.promptQueue)
				emittedSeq = t.seq + 1
				return []SessionEvent{{Kind: EvUserMessage, Text: text, Delivery: PromptDeliveryHard}, t.stateEventLocked()}
			})
			go func(g uint64, c *acp.Client, s, rawText string, rawFiles []string, blks []acp.ContentBlock, msgSeq int64) {
				r := <-doneCh
				if r.err != nil && !errors.Is(r.err, acp.ErrClosed) {
					// If another prompt is still in flight, treat late error as fallback queue without
					// failing the running turn; otherwise complete normally so state never wedges.
					requeued := false
					t.update(func() []SessionEvent {
						if t.gen != g || t.closed {
							requeued = true
							return nil
						}
						if t.inFlightPrompts > 1 {
							t.inFlightPrompts--
							t.removeUnreadSteerLocked(msgSeq)
							requeued = true
							if !t.archived && len(t.promptQueue) < maxPromptQueue {
								t.queuePaused = false
								t.promptQueueSeq++
								t.insertQueuedPromptLocked(queuedUserPrompt{
									id:          fmt.Sprintf("q%d", t.promptQueueSeq),
									text:        rawText,
									files:       slices.Clone(rawFiles),
									blocks:      blks,
									mode:        PromptDeliveryHard,
									queuedAt:    t.now().UTC().Format(time.RFC3339),
									userEmitted: true,
									userSeq:     msgSeq,
								})
							}
							return []SessionEvent{t.stateEventLocked()}
						}
						return nil
					})
					if requeued {
						return
					}
				}
				if nextTurn := t.completePromptTurn(g, c, s, queuedTurn{prompt: rawText, blocks: blks}, r.reason, r.err); nextTurn != nil {
					go t.runTurn(g, c, s, *nextTurn)
				}
			}(promptSteerGen, promptSteerClient, promptSteerSID, text, files, blocks, emittedSeq)
			return res, nil
		}
	}
	if steerClient != nil {
		steerCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		steerErr := steerClient.Steer(steerCtx, steerSID, steerMethod, blocks)
		cancel()
		if steerErr == nil {
			t.update(func() []SessionEvent {
				res.Depth = len(t.promptQueue)
				return []SessionEvent{{Kind: EvUserMessage, Text: text, Delivery: PromptDeliveryHard}, t.stateEventLocked()}
			})
			return res, nil
		}
		// Fallback if the active turn ended right as session/steer was sent: launch if idle or priority-queue.
		t.update(func() []SessionEvent {
			if t.archived || t.closed {
				return nil
			}
			if t.state == StateIdle {
				t.state, t.cancelling, t.cancelForQueue = StateRunning, false, false
				t.resetTurnTrackingLocked()
				client, sid, gen = t.client, t.sessionID, t.gen
				startNow = true
				res = SubmitPromptResult{Delivery: "sent", Depth: len(t.promptQueue)}
				return []SessionEvent{{Kind: EvUserMessage, Text: text}, t.stateEventLocked()}
			}
			if len(t.promptQueue) < maxPromptQueue {
				t.queuePaused = false
				t.promptQueueSeq++
				qid := fmt.Sprintf("q%d", t.promptQueueSeq)
				t.insertQueuedPromptLocked(queuedUserPrompt{
					id:       qid,
					text:     text,
					files:    slices.Clone(files),
					blocks:   blocks,
					mode:     PromptDeliveryHard,
					queuedAt: t.now().UTC().Format(time.RFC3339),
				})
				res = SubmitPromptResult{Delivery: "steering", QueueID: qid, Depth: len(t.promptQueue)}
				return []SessionEvent{t.stateEventLocked()}
			}
			return nil
		})
	}
	if cancelClient != nil {
		_ = cancelClient.Cancel(cancelSID)
		replyCancelled(resolved)
	}
	if startNow {
		go t.runTurn(gen, client, sid, queuedTurn{prompt: text, blocks: blocks})
	}
	return res, nil
}

// UpdateQueuedPrompt changes the delivery mode of a queued user prompt (e.g. promoting soft -> hard or interrupt).
func (t *thread) UpdateQueuedPrompt(queueID string, mode PromptDeliveryMode) error {
	normMode, modeErr := normalizeDeliveryMode(mode)
	if modeErr != nil {
		return modeErr
	}
	var (
		err          error
		startNow     bool
		nextTurn     queuedTurn
		client       *acp.Client
		sid          string
		gen          uint64
		cancelClient *acp.Client
		cancelSID    string
		resolved     []*pendingPermission
	)
	t.update(func() []SessionEvent {
		idx := -1
		for i, qp := range t.promptQueue {
			if qp.id == queueID {
				idx = i
				break
			}
		}
		if idx < 0 {
			err = fmt.Errorf("%w: %q", ErrUnknownQueueItem, queueID)
			return nil
		}
		qp := t.promptQueue[idx]
		t.promptQueue = append(t.promptQueue[:idx:idx], t.promptQueue[idx+1:]...)
		qp.mode = normMode
		t.queuePaused = false

		// If idle and promoted, launch immediately.
		if t.state == StateIdle {
			t.state, t.cancelling, t.cancelForQueue = StateRunning, false, false
			t.resetTurnTrackingLocked()
			client, sid, gen = t.client, t.sessionID, t.gen
			nextTurn = queuedTurn{prompt: qp.text, blocks: qp.blocks}
			startNow = true
			var delivery PromptDeliveryMode
			if qp.mode == PromptDeliveryHard {
				delivery = PromptDeliveryHard
			}
			return []SessionEvent{{Kind: EvUserMessage, Text: qp.text, Delivery: delivery}, t.stateEventLocked()}
		}

		t.insertQueuedPromptLocked(qp)
		var evs []SessionEvent
		activeTurn := t.state == StateRunning || t.state == StateWaitingPermission
		if activeTurn && normMode == PromptDeliveryInterrupt {
			t.cancelForQueue = true
			if !t.cancelling {
				t.cancelling = true
				cancelClient, cancelSID = t.client, t.sessionID
				evs = append(evs, t.dropPendingLocked(&resolved)...)
				if t.state == StateWaitingPermission {
					t.state = StateRunning
				}
			}
		}
		return append(evs, t.stateEventLocked())
	})
	if err != nil {
		return err
	}
	if cancelClient != nil {
		_ = cancelClient.Cancel(cancelSID)
		replyCancelled(resolved)
	}
	if startNow {
		go t.runTurn(gen, client, sid, nextTurn)
	}
	return nil
}

// RemoveQueuedPrompt deletes one queued prompt by ID and returns it (e.g. for moving back into the composer to edit).
func (t *thread) RemoveQueuedPrompt(queueID string) (QueuedPromptItem, error) {
	var (
		removed QueuedPromptItem
		err     error
	)
	t.update(func() []SessionEvent {
		idx := -1
		for i, qp := range t.promptQueue {
			if qp.id == queueID {
				idx = i
				break
			}
		}
		if idx < 0 {
			err = fmt.Errorf("%w: %q", ErrUnknownQueueItem, queueID)
			return nil
		}
		qp := t.promptQueue[idx]
		t.promptQueue = append(t.promptQueue[:idx:idx], t.promptQueue[idx+1:]...)
		if len(t.promptQueue) == 0 {
			t.queuePaused = false
		}
		removed = QueuedPromptItem{
			ID:       qp.id,
			Text:     qp.text,
			Files:    slices.Clone(qp.files),
			Mode:     qp.mode,
			QueuedAt: qp.queuedAt,
		}
		return []SessionEvent{t.stateEventLocked()}
	})
	return removed, err
}

// ClearPromptQueue removes all queued user prompts from the thread.
func (t *thread) ClearPromptQueue() error {
	t.update(func() []SessionEvent {
		if len(t.promptQueue) == 0 && !t.queuePaused {
			return nil
		}
		t.promptQueue = nil
		t.queuePaused = false
		return []SessionEvent{t.stateEventLocked()}
	})
	return nil
}

// ResumePromptQueue unpauses the prompt queue and starts the next queued prompt immediately if the thread is idle.
func (t *thread) ResumePromptQueue() error {
	var (
		startNow bool
		nextTurn queuedTurn
		client   *acp.Client
		sid      string
		gen      uint64
	)
	t.update(func() []SessionEvent {
		t.queuePaused = false
		if t.state == StateIdle && len(t.promptQueue) > 0 {
			qt, qevs, ok := t.popNextPromptTurnLocked()
			if ok {
				t.state, t.cancelling, t.cancelForQueue = StateRunning, false, false
				t.resetTurnTrackingLocked()
				client, sid, gen = t.client, t.sessionID, t.gen
				nextTurn = qt
				startNow = true
				return append(qevs, t.stateEventLocked())
			}
		}
		return []SessionEvent{t.stateEventLocked()}
	})
	if startNow {
		go t.runTurn(gen, client, sid, nextTurn)
	}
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
		case StateError:
			if !t.recovering {
				err = fmt.Errorf("%w (thread %s is %s)", ErrNoSession, t.id, t.state)
				return nil
			}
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
		var blocks []acp.ContentBlock
		if len(current.blocks) > 0 {
			blocks = make([]acp.ContentBlock, len(current.blocks))
			copy(blocks, current.blocks)
		} else {
			blocks = []acp.ContentBlock{acp.TextBlock(current.prompt)}
		}
		t.mu.Lock()
		if !t.commsInjected && t.commsPreamble != "" {
			t.commsInjected = true
			if blocks[0].Type == "text" {
				blocks[0].Text = t.commsPreamble + "\n\n" + blocks[0].Text
			} else {
				blocks = append([]acp.ContentBlock{acp.TextBlock(t.commsPreamble)}, blocks...)
			}
		}
		t.mu.Unlock()
		reason, err := client.Prompt(context.Background(), sid, blocks)
		nextTurn := t.completePromptTurn(gen, client, sid, current, reason, err)
		if nextTurn == nil {
			return
		}
		current = *nextTurn
	}
}

// completePromptTurn reconciles one returning session/prompt RPC against t.inFlightPrompts.
// When another concurrent session/prompt (e.g. an agy mid-turn steer) is still in flight on the same
// generation and the connection is alive, it keeps the thread in StateRunning without emitting a
// premature turn_complete. Otherwise it finishes the turn and returns the next queued turn (if any).
func (t *thread) completePromptTurn(gen uint64, client *acp.Client, sid string, current queuedTurn, reason acp.StopReason, err error, preEvs ...SessionEvent) *queuedTurn {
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
		recPlan  *recoveryPlan
	)
	t.update(func() []SessionEvent {
		if t.gen != gen {
			return nil
		}
		if t.inFlightPrompts > 0 {
			t.inFlightPrompts--
		}
		if !dead && t.inFlightPrompts > 0 {
			if len(preEvs) == 0 {
				return nil
			}
			return append(append([]SessionEvent(nil), preEvs...), t.stateEventLocked())
		}
		wasCancelForQueue := t.cancelForQueue
		wasUserCancel := t.cancelling && !t.cancelForQueue
		t.cancelling = false
		t.cancelForQueue = false
		t.activeTools = nil
		t.inFlightPrompts = 0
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
		if dead {
			abandon = true
			var evs []SessionEvent
			evs, recPlan = t.onUnexpectedExitLocked(client, err.Error(), &resolved)
			return append(append([]SessionEvent(nil), preEvs...), evs...)
		}
		evs := append([]SessionEvent(nil), preEvs...)
		evs = append(evs, t.dropPendingLocked(&resolved)...)
		popNextQueued := func() bool {
			if len(t.promptQueue) > 0 && !t.queuePaused {
				qt, qevs, ok := t.popNextPromptTurnLocked()
				if ok {
					evs = append(evs, qevs...)
					nextTurn = &qt
					t.state = StateRunning
					t.resetTurnTrackingLocked()
					return true
				}
			}
			if len(t.inbox) > 0 {
				qt := t.inbox[0]
				t.inbox = t.inbox[1:]
				nextTurn = &qt
				t.state = StateRunning
				t.resetTurnTrackingLocked()
				return true
			}
			return false
		}
		switch {
		case err != nil:
			t.unreadSteerSeqs = nil
			evs = append(evs, SessionEvent{Kind: EvError, Message: err.Error()})
			if wasUserCancel && len(t.promptQueue) > 0 {
				t.queuePaused = true
				t.state = StateIdle
			} else if !popNextQueued() {
				t.state = StateIdle
			}
		case (reason == acp.StopCancelled || wasUserCancel) && !wasCancelForQueue:
			// User manually cancelled (Esc / Ctrl+C): pause any remaining queued user prompts so
			// they are preserved for review instead of firing immediately against the user's stop.
			t.unreadSteerSeqs = nil
			evs = append(evs, SessionEvent{Kind: EvTurnComplete, StopReason: string(reason)})
			if len(t.promptQueue) > 0 {
				t.queuePaused = true
				t.state = StateIdle
			} else if len(t.inbox) > 0 {
				qt := t.inbox[0]
				t.inbox = t.inbox[1:]
				nextTurn = &qt
				t.state = StateRunning
				t.resetTurnTrackingLocked()
			} else {
				t.state = StateIdle
			}
		default:
			evs = append(evs, t.flushSteerReadsLocked()...)
			for i, pev := range preEvs {
				if pev.Kind == EvUserMessage && pev.Delivery == PromptDeliveryHard {
					evs = append(evs, SessionEvent{Kind: EvSteerRead, TargetSeq: t.seq + int64(i) + 1})
				}
			}
			evs = append(evs, SessionEvent{Kind: EvTurnComplete, StopReason: string(reason)})
			if !popNextQueued() {
				t.state = StateIdle
			}
		}
		return append(evs, t.stateEventLocked())
	})
	replyCancelled(resolved)
	if abandon {
		t.revokeAllMCP()
		client.Close()
	}
	if recPlan != nil {
		go t.runRecovery(recPlan)
	}
	if report && t.onTurnDone != nil {
		t.onTurnDone(t, outcome)
	}
	return nextTurn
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
		t.cancelForQueue = false
		t.unreadSteerSeqs = nil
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
		t.hasEarlierHistory, t.legacyTruncated, t.lazyEvents = false, false, false
		t.pendingArchive, t.archiveReset = nil, true
		t.unreadSteerSeqs = nil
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
	var (
		agentTitle  string
		swarmHint   bool
		steerClient *acp.Client
		steerSID    string
		steerMethod string
		steerBatch  []queuedUserPrompt
	)
	t.update(func() []SessionEvent {
		if t.gen != gen || (t.sessionID != "" && n.SessionID != "" && n.SessionID != t.sessionID) {
			return nil
		}
		u := n.Update
		if u.Kind == acp.UpdateSessionInfo {
			if title := strings.TrimSpace(u.SessionTitle); title != "" && !t.userRenamed && t.titleSource != TitleSourceUser && t.title != title {
				t.title = title
				t.titleSource = TitleSourceAuto
				agentTitle = title
			}
			return nil
		}
		if t.suppressReplay {
			switch u.Kind {
			case acp.UpdateCurrentMode:
				t.mode = u.CurrentModeID
			case acp.UpdateAvailableCommands:
				t.availableCommands = convertAvailableCommands(u.AvailableCommands)
			case acp.UpdateConfigOption:
				t.configOptions = convertConfigOptions(u.ConfigOptions)
				t.syncFromConfigOptionsLocked()
			case acp.UpdateUsage:
				if u.Usage != nil {
					t.applyUsageLocked(u.Usage)
				}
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
			parts := splitUTF8Chunks(text, maxCoalescedChunkBytes)
			evs := make([]SessionEvent, 0, len(parts)+len(t.unreadSteerSeqs))
			if len(t.activeTools) == 0 && len(t.unreadSteerSeqs) > 0 {
				evs = append(evs, t.flushSteerReadsLocked()...)
			}
			for _, part := range parts {
				evs = append(evs, SessionEvent{Kind: kind, Text: part})
			}
			return evs
		case acp.UpdateToolCall, acp.UpdateToolCallUpdate:
			ev := toolEvent(u.ToolCall)
			ev.Kind = EvToolCall
			if u.Kind == acp.UpdateToolCallUpdate {
				ev.Kind = EvToolUpdate
			}
			if strings.EqualFold(t.harness, "agy") && isAgySwarmToolHint(ev.ToolCallID, ev.Title, ev.ToolKind) {
				swarmHint = true
			}
			prevActive := len(t.activeTools)
			var readEvs []SessionEvent
			if u.Kind == acp.UpdateToolCall && prevActive == 0 && len(t.unreadSteerSeqs) > 0 {
				readEvs = t.flushSteerReadsLocked()
			}
			if ev.ToolCallID != "" {
				status := strings.ToLower(strings.TrimSpace(ev.Status))
				switch status {
				case "", "pending", "in_progress":
					if t.activeTools == nil {
						t.activeTools = map[string]bool{}
					}
					t.activeTools[ev.ToolCallID] = true
				case "completed", "failed":
					delete(t.activeTools, ev.ToolCallID)
				}
			}
			evs := make([]SessionEvent, 0, len(readEvs)+2)
			evs = append(evs, readEvs...)
			evs = append(evs, ev)
			// Post-tool native Steer injection: when active tool(s) finish on a harness advertising
			// _session/steering or session/steer, drain ALL pending Steer items and inject at once (no cancel).
			if prevActive > 0 && len(t.activeTools) == 0 && !t.queuePaused && !t.cancelling &&
				t.steerMethod != "" && t.client != nil && t.sessionID != "" &&
				(t.state == StateRunning || t.state == StateWaitingPermission) {
				if batch := t.drainPendingSteerLocked(); len(batch) > 0 {
					steerClient, steerSID, steerMethod, steerBatch = t.client, t.sessionID, t.steerMethod, batch
					evs = append(evs, t.stateEventLocked())
				}
			}
			if len(t.activeTools) != prevActive && len(t.promptQueue) > 0 {
				evs = append(evs, t.stateEventLocked())
			}
			return evs
		case acp.UpdatePlan:
			entries := make([]PlanEntry, 0, len(u.Plan))
			for _, e := range u.Plan {
				entries = append(entries, PlanEntry{Content: e.Content, Priority: e.Priority, Status: e.Status})
			}
			evs := make([]SessionEvent, 0, len(t.unreadSteerSeqs)+1)
			if len(t.activeTools) == 0 && len(t.unreadSteerSeqs) > 0 {
				evs = append(evs, t.flushSteerReadsLocked()...)
			}
			return append(evs, SessionEvent{Kind: EvPlan, Entries: entries})
		case acp.UpdateCurrentMode:
			t.mode = u.CurrentModeID
			return []SessionEvent{t.stateEventLocked()}
		case acp.UpdateAvailableCommands:
			t.availableCommands = convertAvailableCommands(u.AvailableCommands)
			return []SessionEvent{t.stateEventLocked()}
		case acp.UpdateConfigOption:
			t.configOptions = convertConfigOptions(u.ConfigOptions)
			t.syncFromConfigOptionsLocked()
			return []SessionEvent{t.stateEventLocked()}
		case acp.UpdateUsage:
			if u.Usage == nil {
				return nil
			}
			t.applyUsageLocked(u.Usage)
			return []SessionEvent{t.stateEventLocked()}
		default:
			return nil // user_message_chunk and kinds from later ACP versions
		}
	})
	if steerClient != nil && len(steerBatch) > 0 {
		go func(c *acp.Client, sid, method string, batch []queuedUserPrompt) {
			qt, userEvs, reusedSeqs := combineSteerBatch(batch)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := c.Steer(ctx, sid, method, qt.blocks)
			cancel()
			if err == nil {
				t.update(func() []SessionEvent {
					if len(reusedSeqs) > 0 {
						t.unreadSteerSeqs = append(t.unreadSteerSeqs, reusedSeqs...)
					}
					return append(userEvs, t.stateEventLocked())
				})
				return
			}
			// Re-queue if turn ended right before native steer landed so it runs as one batched turn next.
			var (
				startNow bool
				rClient  *acp.Client
				rSID     string
				rGen     uint64
				rTurn    queuedTurn
			)
			t.update(func() []SessionEvent {
				if t.archived || t.closed {
					return nil
				}
				if t.state == StateIdle && t.client != nil && t.sessionID != "" {
					t.state, t.cancelling, t.cancelForQueue = StateRunning, false, false
					t.resetTurnTrackingLocked()
					if len(reusedSeqs) > 0 {
						t.unreadSteerSeqs = append(t.unreadSteerSeqs, reusedSeqs...)
					}
					rClient, rSID, rGen = t.client, t.sessionID, t.gen
					rTurn = qt
					startNow = true
					return append(userEvs, t.stateEventLocked())
				}
				for _, qp := range batch {
					t.insertQueuedPromptLocked(qp)
				}
				return []SessionEvent{t.stateEventLocked()}
			})
			if startNow {
				go t.runTurn(rGen, rClient, rSID, rTurn)
			}
		}(steerClient, steerSID, steerMethod, steerBatch)
	}
	if agentTitle != "" && t.onTitle != nil {
		t.onTitle(agentTitle)
	}
	if swarmHint && t.onSwarmHint != nil {
		t.onSwarmHint()
	}
}

// onPermission queues a permission request from the client of generation gen and blocks until it is answered.
func selectBypassMode(modes *acp.SessionModeState) string {
	if modes == nil || len(modes.AvailableModes) == 0 {
		return ""
	}
	// Priority order across ACP harnesses: Claude (bypassPermissions, dontAsk), AGY (turbo, yolo), Codex (full-access, full-auto).
	preferredIDs := []string{
		"bypasspermissions",
		"bypass",
		"turbo",
		"yolo",
		"full-access",
		"full_access",
		"full-auto",
		"full_auto",
		"dontask",
	}
	for _, want := range preferredIDs {
		for _, m := range modes.AvailableModes {
			if strings.EqualFold(strings.TrimSpace(m.ID), want) {
				return m.ID
			}
		}
	}
	for _, m := range modes.AvailableModes {
		lower := strings.ToLower(m.ID + " " + m.Name)
		if strings.Contains(lower, "bypass") || strings.Contains(lower, "turbo") || strings.Contains(lower, "yolo") {
			return m.ID
		}
	}
	return ""
}

func pickAllowOption(opts []acp.PermissionOption) (string, bool) {
	for _, o := range opts {
		if o.Kind == acp.OptionAllowAlways && o.OptionID != "" {
			return o.OptionID, true
		}
	}
	for _, o := range opts {
		if o.Kind == acp.OptionAllowOnce && o.OptionID != "" {
			return o.OptionID, true
		}
	}
	return "", false
}

func isBypassModeID(mode string) bool {
	lower := strings.ToLower(strings.TrimSpace(mode))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "bypass") ||
		strings.Contains(lower, "turbo") ||
		strings.Contains(lower, "yolo") ||
		lower == "full-access" ||
		lower == "full_access" ||
		lower == "full-auto" ||
		lower == "full_auto" ||
		lower == "dontask"
}

func (t *thread) onPermission(ctx context.Context, gen uint64, req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	t.mu.Lock()
	autoApprove := t.autoApprovePermissions || isBypassModeID(t.mode)
	staleOrCancelling := t.gen != gen || t.cancelling
	t.mu.Unlock()
	if staleOrCancelling {
		return acp.Cancelled(), nil
	}
	if autoApprove {
		if optID, ok := pickAllowOption(req.Options); ok {
			return acp.Selected(optID), nil
		}
	}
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
	cmd := exec.Command("git", "-C", dir, "symbolic-ref", "--short", "-q", "HEAD")
	hideWindow(cmd)
	if out, err := cmd.Output(); err == nil {
		return strings.TrimSpace(string(out))
	}
	cmd = exec.Command("git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD")
	hideWindow(cmd)
	out, err := cmd.Output()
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
	lastActive := ""
	if !t.lastActiveAt.IsZero() {
		lastActive = t.lastActiveAt.UTC().Format(time.RFC3339)
	}
	return persistedThread{
		ThreadID:       t.id,
		Title:          t.title,
		TitleSource:    t.titleSource,
		WorkspaceID:    t.workspaceID,
		Scratch:        t.scratch,
		Harness:        t.harness,
		AccountID:      t.accountID,
		Cwd:            t.cwd,
		EnvTarget:      t.envTarget,
		EnvSummary:     t.envSummary,
		GuestCwd:       t.guestCwd,
		SandboxMode:    t.sandboxMode,
		SandboxBackend: t.sandboxBackend,
		SessionID:      sid,
		Model:          t.model,
		RequestedModel: t.requestedModel,
		Effort:         t.effort,
		Ultracode:      t.ultracode,
		Archived:       t.archived,
		ArchivedAt:     t.archivedAt,
		ParentThreadID: t.parentThreadID,
		WorkerID:       t.workerID,
		WorkerRepoPath: t.workerRepoPath,
		WorkerSlug:     t.workerSlug,
		Role:           t.role,
		CreatedAt:      t.createdAt,
		LastActiveAt:   lastActive,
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
