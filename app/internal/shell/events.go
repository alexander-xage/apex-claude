package shell

import (
	"encoding/json"
	"strings"

	"apex/app/internal/envexec"
)

// Event names.
const (
	// EventSession carries one SessionEvent per state change or agent update of any thread, in that thread's seq
	// order.
	EventSession = "session:event"
	// EventThreadsChanged carries the full ThreadRoster after a thread is created, closed or renamed, and after any
	// thread's state event.
	EventThreadsChanged = "threads:changed"
	// EventWorkspacesChanged carries the full []WorkspaceEntry after any workspace change.
	EventWorkspacesChanged = "workspaces:changed"
	// EventOpenFile asks the main window to open a file or directory in a File Browser tab.
	EventOpenFile = "ui:open-file"
	// EventEnvironmentChanged broadcasts updated envexec.Status after environment lifecycle transitions.
	EventEnvironmentChanged = envexec.EventEnvironmentChanged
)

// OpenFileEvent instructs the frontend to open a local file or directory inside a File Browser tab.
type OpenFileEvent struct {
	RootPath string `json:"rootPath"`
	FilePath string `json:"filePath,omitempty"`
	Title    string `json:"title,omitempty"`
	Mode     string `json:"mode"` // "tab" | "split"
	ThreadID string `json:"threadId,omitempty"`
}

// RunState is the session's lifecycle state.
type RunState string

const (
	StateStopped           RunState = "stopped"
	StateStarting          RunState = "starting"
	StateIdle              RunState = "idle"
	StateRunning           RunState = "running"
	StateWaitingPermission RunState = "waiting-permission"
	StateError             RunState = "error"
)

// PromptDeliveryMode controls how a user prompt submitted while a turn is active is delivered.
type PromptDeliveryMode string

const (
	// PromptDeliverySoft queues the prompt to run automatically once the current turn finishes normally.
	PromptDeliverySoft PromptDeliveryMode = "soft"
	// PromptDeliveryHard steers the session: waits for any in-flight tool call(s) to finish cleanly
	// without killing active commands/edits, then cancels at that post-tool boundary and sends the prompt.
	PromptDeliveryHard PromptDeliveryMode = "hard"
	// PromptDeliveryInterrupt cancels the active turn immediately (including any in-flight tool call)
	// and sends the prompt as soon as the cancelled turn returns.
	PromptDeliveryInterrupt PromptDeliveryMode = "interrupt"
)

// QueuedPromptItem describes one user prompt waiting in a thread's delivery queue.
type QueuedPromptItem struct {
	ID       string             `json:"id"`
	Text     string             `json:"text"`
	Files    []string           `json:"files,omitempty"`
	Mode     PromptDeliveryMode `json:"mode"`
	QueuedAt string             `json:"queuedAt,omitempty"`
}

// SubmitPromptResult reports how SubmitPrompt accepted a user prompt.
type SubmitPromptResult struct {
	Delivery string `json:"delivery"` // sent | queued | steering | interrupting
	QueueID  string `json:"queueId,omitempty"`
	Depth    int    `json:"depth"`
}

// TitleSource records how a thread's title was assigned so user-edited titles are never overwritten by ACP
// session_info_update notifications, even across app restarts.
type TitleSource string

const (
	TitleSourceDefault TitleSource = "default"
	TitleSourceAuto    TitleSource = "auto"
	TitleSourceUser    TitleSource = "user"
)

// EventKind discriminates SessionEvent.
type EventKind string

const (
	EvState              EventKind = "state"
	EvUserMessage        EventKind = "user_message"
	EvSteerRead          EventKind = "steer_read"
	EvAgentChunk         EventKind = "agent_chunk"
	EvThoughtChunk       EventKind = "thought_chunk"
	EvToolCall           EventKind = "tool_call"
	EvToolUpdate         EventKind = "tool_update"
	EvPlan               EventKind = "plan"
	EvPermissionRequest  EventKind = "permission_request"
	EvPermissionResolved EventKind = "permission_resolved"
	EvTurnComplete       EventKind = "turn_complete"
	EvA2AMessage         EventKind = "a2a_message"
	EvSystem             EventKind = "system"
	EvError              EventKind = "error"
	EvClear              EventKind = "clear"
)

// Thread roles and A2A message directions.
const (
	RoleOrchestrator = "orchestrator"
	RoleWorker       = "worker"
	RoleSubagent     = "subagent"

	A2AIncoming = "incoming"
	A2AOutgoing = "outgoing"
)

// ToolContent is one item of a tool call's content: "text", "diff" or "terminal". OldText is absent for a new file.
type ToolContent struct {
	Type       string  `json:"type"`
	Text       string  `json:"text,omitempty"`
	Path       string  `json:"path,omitempty"`
	OldText    *string `json:"oldText,omitempty"`
	NewText    string  `json:"newText,omitempty"`
	TerminalID string  `json:"terminalId,omitempty"`
}

type Location struct {
	Path string `json:"path"`
	Line *int   `json:"line,omitempty"`
}

type PlanEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority,omitempty"`
	Status   string `json:"status"`
}

type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"` // allow_once | allow_always | reject_once | reject_always
}

type SessionMode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type ConfigOptionValue struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Group       string `json:"group,omitempty"`
}

type ConfigOption struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	Description  string              `json:"description,omitempty"`
	Category     string              `json:"category,omitempty"`
	Type         string              `json:"type"`
	CurrentValue string              `json:"currentValue"`
	Options      []ConfigOptionValue `json:"options,omitempty"`
}

type AvailableCommand struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Hint        string `json:"hint,omitempty"`
}

// SessionEvent is the payload of EventSession: a flat record whose Kind says which fields are set. Every event has
// ThreadID, Seq (monotonic for the life of the thread), Timestamp and Kind; SessionID is set once the agent has
// assigned one.
//
// On tool_update, the fields present replace the block's; Content and Locations are pointers so that "replace with
// empty" stays distinct from "absent".
type SessionEvent struct {
	ThreadID  string    `json:"threadId"`
	Seq       int64     `json:"seq"`
	Timestamp string    `json:"timestamp"`
	SessionID string    `json:"sessionId,omitempty"`
	Kind      EventKind `json:"kind"`

	// state: the full status; an omitted field is empty.
	State             RunState           `json:"state,omitempty"`
	Harness           string             `json:"harness,omitempty"`
	Model             string             `json:"model,omitempty"`
	Effort            string             `json:"effort,omitempty"`
	Ultracode         bool               `json:"ultracode,omitempty"`
	Branch            string             `json:"branch,omitempty"`
	Cwd               string             `json:"cwd,omitempty"`
	EnvTarget         string             `json:"envTarget,omitempty"`
	EnvSummary        string             `json:"envSummary,omitempty"`
	GuestCwd          string             `json:"guestCwd,omitempty"`
	SandboxMode       string             `json:"sandboxMode,omitempty"`
	SandboxBackend    string             `json:"sandboxBackend,omitempty"`
	PermissionMode    string             `json:"permissionMode,omitempty"`
	AvailableModes    []SessionMode      `json:"availableModes,omitempty"`
	ConfigOptions     []ConfigOption     `json:"configOptions,omitempty"`
	AvailableCommands []AvailableCommand `json:"availableCommands,omitempty"`
	ContextUsed       int64              `json:"contextUsed,omitempty"`
	ContextSize       int64              `json:"contextSize,omitempty"`
	CostAmount        float64            `json:"costAmount,omitempty"`
	CostCurrency      string             `json:"costCurrency,omitempty"`
	Error             string             `json:"error,omitempty"`
	Recovering        bool               `json:"recovering,omitempty"`
	CrashCount        int                `json:"crashCount,omitempty"`
	QueuedPrompts     []QueuedPromptItem `json:"queuedPrompts,omitempty"`
	ActiveToolCount   int                `json:"activeToolCount,omitempty"`
	QueuePaused       bool               `json:"queuePaused,omitempty"`
	HasEarlierHistory bool               `json:"hasEarlierHistory,omitempty"`

	// user_message, agent_chunk, thought_chunk, steer_read
	Text      string             `json:"text,omitempty"`
	Delivery  PromptDeliveryMode `json:"delivery,omitempty"`
	TargetSeq int64              `json:"targetSeq,omitempty"`

	// tool_call, tool_update, permission_request
	ToolCallID string          `json:"toolCallId,omitempty"`
	Title      string          `json:"title,omitempty"`
	ToolKind   string          `json:"toolKind,omitempty"`
	Status     string          `json:"status,omitempty"` // pending | in_progress | completed | failed
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
	RawOutput  json.RawMessage `json:"rawOutput,omitempty"`
	Content    *[]ToolContent  `json:"content,omitempty"`
	Locations  *[]Location     `json:"locations,omitempty"`

	// plan (absent entries means an empty plan)
	Entries []PlanEntry `json:"entries,omitempty"`

	// permission_request, permission_resolved
	RequestID string             `json:"requestId,omitempty"`
	Options   []PermissionOption `json:"options,omitempty"`
	OptionID  string             `json:"optionId,omitempty"`
	Outcome   string             `json:"outcome,omitempty"` // selected | cancelled

	// turn_complete
	StopReason string `json:"stopReason,omitempty"`

	// a2a_message
	A2AFrom         string `json:"a2aFrom,omitempty"`
	A2AFromThreadID string `json:"a2aFromThreadId,omitempty"`
	A2ATo           string `json:"a2aTo,omitempty"`
	A2AToThreadID   string `json:"a2aToThreadId,omitempty"`
	A2ADirection    string `json:"a2aDirection,omitempty"` // incoming | outgoing
	A2ASummary      string `json:"a2aSummary,omitempty"`
	A2ABody         string `json:"a2aBody,omitempty"`

	// system, error
	Message string `json:"message,omitempty"`
}

// PermissionRequest is a pending session/request_permission, as snapshot.pendingPermissions lists it.
type PermissionRequest struct {
	RequestID  string             `json:"requestId"`
	ToolCallID string             `json:"toolCallId"`
	Title      string             `json:"title"`
	ToolKind   string             `json:"toolKind,omitempty"`
	RawInput   json.RawMessage    `json:"rawInput,omitempty"`
	Content    *[]ToolContent     `json:"content,omitempty"`
	Locations  *[]Location        `json:"locations,omitempty"`
	Options    []PermissionOption `json:"options"`
}

// SessionSnapshot is the session's status plus its compacted event history. Replaying Events and then every live
// event with seq > LastSeq reproduces the live stream.
type SessionSnapshot struct {
	ThreadID           string              `json:"threadId"`
	WorkspaceID        string              `json:"workspaceId"`
	Scratch            bool                `json:"scratch,omitempty"`
	Title              string              `json:"title"`
	TitleSource        TitleSource         `json:"titleSource,omitempty"`
	SessionID          string              `json:"sessionId"`
	State              RunState            `json:"state"`
	Archived           bool                `json:"archived,omitempty"`
	Harness            string              `json:"harness"`
	AccountID          string              `json:"accountId,omitempty"`
	Model              string              `json:"model"`
	Effort             string              `json:"effort,omitempty"`
	Ultracode          bool                `json:"ultracode,omitempty"`
	Branch             string              `json:"branch"`
	Cwd                string              `json:"cwd"`
	EnvTarget          string              `json:"envTarget,omitempty"`
	EnvSummary         string              `json:"envSummary,omitempty"`
	GuestCwd           string              `json:"guestCwd,omitempty"`
	SandboxMode        string              `json:"sandboxMode,omitempty"`
	SandboxBackend     string              `json:"sandboxBackend,omitempty"`
	PermissionMode     string              `json:"permissionMode"`
	AvailableModes     []SessionMode       `json:"availableModes,omitempty"`
	ConfigOptions      []ConfigOption      `json:"configOptions,omitempty"`
	AvailableCommands  []AvailableCommand  `json:"availableCommands,omitempty"`
	ContextUsed        int64               `json:"contextUsed,omitempty"`
	ContextSize        int64               `json:"contextSize,omitempty"`
	CostAmount         float64             `json:"costAmount,omitempty"`
	CostCurrency       string              `json:"costCurrency,omitempty"`
	Error              string              `json:"error"`
	Recovering         bool                `json:"recovering,omitempty"`
	CrashCount         int                 `json:"crashCount,omitempty"`
	LastActiveAt       string              `json:"lastActiveAt,omitempty"`
	ParentThreadID     string              `json:"parentThreadId,omitempty"`
	WorkerID           string              `json:"workerId,omitempty"`
	WorkerRepoPath     string              `json:"workerRepoPath,omitempty"`
	Role               string              `json:"role,omitempty"`
	LastSeq            int64               `json:"lastSeq"`
	Truncated          bool                `json:"truncated"`
	HasEarlierHistory  bool                `json:"hasEarlierHistory,omitempty"`
	PendingPermissions []PermissionRequest `json:"pendingPermissions"`
	QueuedPrompts      []QueuedPromptItem  `json:"queuedPrompts,omitempty"`
	ActiveToolCount    int                 `json:"activeToolCount,omitempty"`
	QueuePaused        bool                `json:"queuePaused,omitempty"`
	Events             []SessionEvent      `json:"events"`
}

// StartSessionRequest picks a thread's harness (registry id; empty is agy) and working directory (empty is the
// thread's default). It is internal: the frontend never names a command.
type StartSessionRequest struct {
	Harness string `json:"harness,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
}

// CreateThreadRequest launches a new top-level thread in a workspace. Harness is a registry id (empty is agy); Cwd
// (empty is the workspace's first root) must be one of the workspace's roots or inside one; Title empty becomes the
// workspace name (or "Projectless" for projectless threads).
type CreateThreadRequest struct {
	WorkspaceID string `json:"workspaceId"`
	Scratch     bool   `json:"scratch,omitempty"`
	Harness     string `json:"harness,omitempty"`
	AccountID   string `json:"accountId,omitempty"`
	Model       string `json:"model,omitempty"`
	Effort      string `json:"effort,omitempty"`
	Ultracode   bool   `json:"ultracode,omitempty"`
	Title       string `json:"title,omitempty"`
	Cwd         string `json:"cwd,omitempty"`
}

// ThreadInfo is one thread's roster entry.
type ThreadInfo struct {
	ThreadID       string      `json:"threadId"`
	Title          string      `json:"title"`
	TitleSource    TitleSource `json:"titleSource,omitempty"`
	WorkspaceID    string      `json:"workspaceId"`
	Scratch        bool        `json:"scratch,omitempty"`
	Harness        string      `json:"harness"`
	AccountID      string      `json:"accountId,omitempty"`
	Cwd            string      `json:"cwd"`
	EnvTarget      string      `json:"envTarget,omitempty"`
	EnvSummary     string      `json:"envSummary,omitempty"`
	GuestCwd       string      `json:"guestCwd,omitempty"`
	SandboxMode    string      `json:"sandboxMode,omitempty"`
	SandboxBackend string      `json:"sandboxBackend,omitempty"`
	Branch         string      `json:"branch"`
	State          RunState    `json:"state"`
	Archived       bool        `json:"archived,omitempty"`
	ArchivedAt     string      `json:"archivedAt,omitempty"`
	SessionID      string      `json:"sessionId"`
	Model          string      `json:"model"`
	Effort         string      `json:"effort,omitempty"`
	Ultracode      bool        `json:"ultracode,omitempty"`
	Error          string      `json:"error"`
	Recovering     bool        `json:"recovering,omitempty"`
	CrashCount     int         `json:"crashCount,omitempty"`
	CreatedAt      string      `json:"createdAt"`
	LastActiveAt   string      `json:"lastActiveAt,omitempty"`
	ParentThreadID string      `json:"parentThreadId,omitempty"`
	WorkerID       string      `json:"workerId,omitempty"`
	WorkerRepoPath string      `json:"workerRepoPath,omitempty"`
	Role           string      `json:"role,omitempty"`
}

// ThreadRoster is every thread in creation order. Version increases with every EventThreadsChanged; a roster whose
// version is not above the last one applied is stale.
type ThreadRoster struct {
	Version int64        `json:"version"`
	Threads []ThreadInfo `json:"threads"`
}

// PermissionResponse answers a pending permission request. Outcome "selected" needs OptionID; "cancelled" is
// reserved for CancelTurn and is refused here.
type PermissionResponse struct {
	RequestID string `json:"requestId"`
	OptionID  string `json:"optionId,omitempty"`
	Outcome   string `json:"outcome"`
}

// AgentInfo is one registry harness. Detail is the resolved binary when available, else why it is not.
type AgentInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Badge     string `json:"badge"`
	Available bool   `json:"available"`
	Detail    string `json:"detail"`
}

// HarnessHealthStatus classifies a harness's non-intrusive readiness check.
type HarnessHealthStatus string

const (
	HealthReady      HarnessHealthStatus = "ready"
	HealthMissing    HarnessHealthStatus = "missing"
	HealthAuthNeeded HarnessHealthStatus = "auth-needed"
	HealthError      HarnessHealthStatus = "error"
)

// HarnessHealth is the result of probing one registered ACP harness for binary resolution, version, and auth hints.
type HarnessHealth struct {
	ID      string              `json:"id"`
	Name    string              `json:"name"`
	Badge   string              `json:"badge"`
	Status  HarnessHealthStatus `json:"status"`
	Path    string              `json:"path"`
	Version string              `json:"version"`
	Detail  string              `json:"detail"`
}

// Ring buffer limits per thread.
const (
	// ringCap bounds the compacted event count per thread.
	ringCap = 4000
	// ringByteCap bounds the compacted in-memory payload footprint per thread (4 MiB).
	ringByteCap = 4 << 20
	// maxCoalescedChunkBytes splits long runs of agent_chunk / thought_chunk into <=32 KiB entries so multi-megabyte
	// turns avoid O(N^2) string reallocations and evict smoothly while replaying identically through reduce().
	maxCoalescedChunkBytes = 32 << 10
	// eventBaseOverhead accounts for the fixed SessionEvent struct footprint alongside variable payload fields.
	eventBaseOverhead = 256
)

// eventRing is the compacted event history. Adjacent agent_chunk or thought_chunk events coalesce up to
// maxCoalescedChunkBytes, taking the later seq. A tool_update merges into the tool_call (or orphan tool_update) block
// with the same id and keeps that block's seq. So a reducer that appends text and merges tool updates gets the same
// result from the ring as from the live stream. state and clear events are never stored.
type eventRing struct {
	cap       int
	byteCap   int
	bytes     int
	events    []SessionEvent
	truncated bool
}

func newEventRing(capacity int) *eventRing {
	return newEventRingWithCaps(capacity, ringByteCap)
}

func newEventRingWithCaps(countCap, byteCap int) *eventRing {
	return &eventRing{cap: countCap, byteCap: byteCap}
}

func (r *eventRing) reset() {
	r.events = nil
	r.bytes = 0
	r.truncated = false
}

// load populates the ring from a persisted transcript snapshot and enforces both count and byte caps.
func (r *eventRing) load(events []SessionEvent, truncated bool) {
	r.events = make([]SessionEvent, 0, len(events))
	r.bytes = 0
	r.truncated = truncated
	for _, ev := range events {
		if ev.Kind == EvState || ev.Kind == EvClear {
			continue
		}
		r.events = append(r.events, ev)
		r.bytes += eventBytes(ev)
	}
	r.enforceCaps()
}

func (r *eventRing) add(ev SessionEvent) {
	switch ev.Kind {
	case EvState, EvClear:
		return
	case EvAgentChunk, EvThoughtChunk:
		if n := len(r.events); n > 0 {
			last := &r.events[n-1]
			if last.Kind == ev.Kind && last.SessionID == ev.SessionID &&
				len(last.Text)+len(ev.Text) <= maxCoalescedChunkBytes {
				old := eventBytes(*last)
				last.Text += ev.Text
				last.Seq, last.Timestamp = ev.Seq, ev.Timestamp
				r.bytes += eventBytes(*last) - old
				r.enforceCaps()
				return
			}
		}
	case EvToolUpdate:
		for i := len(r.events) - 1; i >= 0; i-- {
			b := &r.events[i]
			if (b.Kind == EvToolCall || b.Kind == EvToolUpdate) && b.ToolCallID == ev.ToolCallID && b.SessionID == ev.SessionID {
				old := eventBytes(*b)
				mergeTool(b, ev)
				r.bytes += eventBytes(*b) - old
				r.enforceCaps()
				return
			}
		}
	}
	r.events = append(r.events, ev)
	r.bytes += eventBytes(ev)
	r.enforceCaps()
}

func (r *eventRing) enforceCaps() {
	if r.cap <= 0 || (r.byteCap > 0 && r.byteCap < eventBaseOverhead) {
		if len(r.events) > 0 {
			r.events = nil
			r.bytes = 0
			r.truncated = true
		}
		return
	}

	drop := 0
	if over := len(r.events) - r.cap; over > 0 {
		drop = over + r.cap/10
		if drop >= len(r.events) {
			drop = len(r.events) - 1
		}
	}

	// Subtract bytes of events already marked for count-based eviction.
	remainingBytes := r.bytes
	for i := 0; i < drop; i++ {
		remainingBytes -= eventBytes(r.events[i])
	}

	if r.byteCap > 0 && remainingBytes > r.byteCap {
		// Evict ~10% extra headroom when multiple events exist so steady streaming does not copy on every add,
		// but never evict the newest event just for hysteresis headroom.
		target := r.byteCap - r.byteCap/10
		for drop < len(r.events)-1 && remainingBytes > target {
			remainingBytes -= eventBytes(r.events[drop])
			drop++
		}
	}

	if drop > 0 {
		kept := len(r.events) - drop
		next := make([]SessionEvent, kept, kept+max(16, min(kept/8, 256)))
		copy(next, r.events[drop:])
		r.events = next
		r.bytes = remainingBytes
		r.truncated = true
	}

	// If a single remaining event still exceeds byteCap on its own, clamp its payload on UTF-8 boundaries.
	if r.byteCap > 0 && len(r.events) == 1 && r.bytes > r.byteCap {
		if clampEventToBytes(&r.events[0], r.byteCap) {
			r.truncated = true
		}
		r.bytes = eventBytes(r.events[0])
		if r.bytes > r.byteCap {
			r.events = nil
			r.bytes = 0
			r.truncated = true
		}
	}
}

// eventBytes returns the deterministic in-memory byte accounting of ev, covering fixed struct overhead plus all
// variable-length strings, raw JSON payloads, and nested slices.
func eventBytes(ev SessionEvent) int {
	n := eventBaseOverhead +
		len(ev.ThreadID) + len(ev.Timestamp) + len(ev.SessionID) + len(ev.Kind) +
		len(ev.Harness) + len(ev.Model) + len(ev.Branch) + len(ev.Cwd) +
		len(ev.EnvTarget) + len(ev.EnvSummary) + len(ev.GuestCwd) +
		len(ev.SandboxMode) + len(ev.SandboxBackend) +
		len(ev.PermissionMode) + len(ev.Error) + len(ev.Text) +
		len(ev.ToolCallID) + len(ev.Title) + len(ev.ToolKind) + len(ev.Status) +
		len(ev.RawInput) + len(ev.RawOutput) +
		len(ev.RequestID) + len(ev.OptionID) + len(ev.Outcome) +
		len(ev.StopReason) +
		len(ev.A2AFrom) + len(ev.A2AFromThreadID) + len(ev.A2ATo) + len(ev.A2AToThreadID) +
		len(ev.A2ADirection) + len(ev.A2ASummary) + len(ev.A2ABody) +
		len(ev.Message)
	if ev.Content != nil {
		for _, c := range *ev.Content {
			n += 64 + len(c.Type) + len(c.Text) + len(c.Path) + len(c.NewText) + len(c.TerminalID)
			if c.OldText != nil {
				n += len(*c.OldText)
			}
		}
	}
	if ev.Locations != nil {
		for _, l := range *ev.Locations {
			n += 32 + len(l.Path)
		}
	}
	for _, e := range ev.Entries {
		n += 32 + len(e.Content) + len(e.Priority) + len(e.Status)
	}
	for _, o := range ev.Options {
		n += 32 + len(o.OptionID) + len(o.Name) + len(o.Kind)
	}
	return n
}

// clampEventToBytes trims variable payload fields of a single oversized event in-place so eventBytes(*ev) <= maxBytes,
// preserving the tail of UTF-8 text fields. It reports whether any data was trimmed.
func clampEventToBytes(ev *SessionEvent, maxBytes int) bool {
	cur := eventBytes(*ev)
	if cur <= maxBytes {
		return false
	}
	trimmed := false

	trimTailUTF8 := func(s *string) {
		excess := eventBytes(*ev) - maxBytes
		if excess <= 0 || len(*s) == 0 {
			return
		}
		if excess >= len(*s) {
			*s = ""
			trimmed = true
			return
		}
		keep := len(*s) - excess
		sub := (*s)[len(*s)-keep:]
		for len(sub) > 0 && (sub[0]&0xC0) == 0x80 {
			sub = sub[1:]
		}
		// Copy into a fresh string so the oversized backing string can be collected.
		*s = strings.Clone(sub)
		trimmed = true
	}

	trimHeadUTF8 := func(s *string) {
		excess := eventBytes(*ev) - maxBytes
		if excess <= 0 || len(*s) == 0 {
			return
		}
		if excess >= len(*s) {
			*s = ""
			trimmed = true
			return
		}
		keep := len(*s) - excess
		for keep > 0 && ((*s)[keep]&0xC0) == 0x80 {
			keep--
		}
		*s = strings.Clone((*s)[:keep])
		trimmed = true
	}

	// Trim large primary text fields (preserving tail for streaming text/messages).
	trimTailUTF8(&ev.Text)
	trimTailUTF8(&ev.Message)
	trimTailUTF8(&ev.A2ABody)

	if eventBytes(*ev) > maxBytes && ev.Content != nil {
		items := make([]ToolContent, len(*ev.Content))
		copy(items, *ev.Content)
		for i := range items {
			ev.Content = &items
			trimHeadUTF8(&items[i].Text)
			trimHeadUTF8(&items[i].NewText)
			if items[i].OldText != nil {
				old := *items[i].OldText
				trimHeadUTF8(&old)
				items[i].OldText = &old
			}
		}
		if eventBytes(*ev) > maxBytes {
			empty := []ToolContent{}
			ev.Content = &empty
			trimmed = true
		}
	}
	if eventBytes(*ev) > maxBytes && len(ev.RawOutput) > 0 {
		ev.RawOutput = nil
		trimmed = true
	}
	if eventBytes(*ev) > maxBytes && len(ev.RawInput) > 0 {
		ev.RawInput = nil
		trimmed = true
	}
	return trimmed
}

// splitUTF8Chunks splits s into non-empty valid-UTF-8 slices each at most maxBytes long (assuming maxBytes >= 4).
func splitUTF8Chunks(s string, maxBytes int) []string {
	if s == "" {
		return nil
	}
	if maxBytes <= 0 || len(s) <= maxBytes {
		return []string{s}
	}
	out := make([]string, 0, (len(s)+maxBytes-1)/maxBytes)
	for len(s) > maxBytes {
		cut := maxBytes
		// Back up if cut lands in the middle of a multi-byte UTF-8 rune (continuation byte 10xxxxxx).
		for cut > 0 && (s[cut]&0xC0) == 0x80 {
			cut--
		}
		if cut == 0 {
			cut = maxBytes
		}
		out = append(out, s[:cut])
		s = s[cut:]
	}
	if len(s) > 0 {
		out = append(out, s)
	}
	return out
}

// mergeTool applies a tool_update's present fields to a block. Slices are replaced, never written through, so
// events already handed out stay untouched.
func mergeTool(b *SessionEvent, u SessionEvent) {
	if u.Title != "" {
		b.Title = u.Title
	}
	if u.ToolKind != "" {
		b.ToolKind = u.ToolKind
	}
	if u.Status != "" {
		b.Status = u.Status
	}
	if u.RawInput != nil {
		b.RawInput = u.RawInput
	}
	if u.RawOutput != nil {
		b.RawOutput = u.RawOutput
	}
	if u.Content != nil {
		b.Content = u.Content
	}
	if u.Locations != nil {
		b.Locations = u.Locations
	}
}

func (r *eventRing) snapshot() []SessionEvent {
	return append(make([]SessionEvent, 0, len(r.events)), r.events...)
}
