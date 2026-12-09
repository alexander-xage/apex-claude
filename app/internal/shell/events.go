package shell

import "encoding/json"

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
)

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

// EventKind discriminates SessionEvent.
type EventKind string

const (
	EvState              EventKind = "state"
	EvUserMessage        EventKind = "user_message"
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
	State          RunState `json:"state,omitempty"`
	Harness        string   `json:"harness,omitempty"`
	Model          string   `json:"model,omitempty"`
	Branch         string   `json:"branch,omitempty"`
	Cwd            string   `json:"cwd,omitempty"`
	PermissionMode string   `json:"permissionMode,omitempty"`
	Error          string   `json:"error,omitempty"`

	// user_message, agent_chunk, thought_chunk
	Text string `json:"text,omitempty"`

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
	Title              string              `json:"title"`
	SessionID          string              `json:"sessionId"`
	State              RunState            `json:"state"`
	Harness            string              `json:"harness"`
	Model              string              `json:"model"`
	Branch             string              `json:"branch"`
	Cwd                string              `json:"cwd"`
	PermissionMode     string              `json:"permissionMode"`
	Error              string              `json:"error"`
	ParentThreadID     string              `json:"parentThreadId,omitempty"`
	WorkerID           string              `json:"workerId,omitempty"`
	WorkerRepoPath     string              `json:"workerRepoPath,omitempty"`
	Role               string              `json:"role,omitempty"`
	LastSeq            int64               `json:"lastSeq"`
	Truncated          bool                `json:"truncated"`
	PendingPermissions []PermissionRequest `json:"pendingPermissions"`
	Events             []SessionEvent      `json:"events"`
}

// StartSessionRequest picks a thread's harness (registry id; empty is agy) and working directory (empty is the
// thread's default). It is internal: the frontend never names a command.
type StartSessionRequest struct {
	Harness string `json:"harness,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
}

// CreateThreadRequest launches a new top-level thread in a workspace. Harness is a registry id (empty is agy); Cwd
// (empty is the workspace's first root) must be one of the workspace's roots or inside one; Title empty becomes
// "<agent name> <n>".
type CreateThreadRequest struct {
	WorkspaceID string `json:"workspaceId"`
	Harness     string `json:"harness,omitempty"`
	Title       string `json:"title,omitempty"`
	Cwd         string `json:"cwd,omitempty"`
}

// ThreadInfo is one thread's roster entry.
type ThreadInfo struct {
	ThreadID       string   `json:"threadId"`
	Title          string   `json:"title"`
	WorkspaceID    string   `json:"workspaceId"`
	Harness        string   `json:"harness"`
	Cwd            string   `json:"cwd"`
	Branch         string   `json:"branch"`
	State          RunState `json:"state"`
	SessionID      string   `json:"sessionId"`
	Model          string   `json:"model"`
	Error          string   `json:"error"`
	CreatedAt      string   `json:"createdAt"`
	ParentThreadID string   `json:"parentThreadId,omitempty"`
	WorkerID       string   `json:"workerId,omitempty"`
	WorkerRepoPath string   `json:"workerRepoPath,omitempty"`
	Role           string   `json:"role,omitempty"`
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

// ringCap bounds the compacted history.
const ringCap = 4000

// eventRing is the compacted event history. Adjacent agent_chunk or thought_chunk events coalesce, taking the later
// seq. A tool_update merges into the tool_call (or orphan tool_update) block with the same id and keeps that
// block's seq. So a reducer that appends text and merges tool updates gets the same result from the ring as from the
// live stream. state and clear events are never stored.
type eventRing struct {
	cap       int
	events    []SessionEvent
	truncated bool
}

func newEventRing(capacity int) *eventRing { return &eventRing{cap: capacity} }

func (r *eventRing) reset() {
	r.events = nil
	r.truncated = false
}

func (r *eventRing) add(ev SessionEvent) {
	switch ev.Kind {
	case EvState, EvClear:
		return
	case EvAgentChunk, EvThoughtChunk:
		if n := len(r.events); n > 0 {
			last := &r.events[n-1]
			if last.Kind == ev.Kind && last.SessionID == ev.SessionID {
				last.Text += ev.Text
				last.Seq, last.Timestamp = ev.Seq, ev.Timestamp
				return
			}
		}
	case EvToolUpdate:
		for i := len(r.events) - 1; i >= 0; i-- {
			b := &r.events[i]
			if (b.Kind == EvToolCall || b.Kind == EvToolUpdate) && b.ToolCallID == ev.ToolCallID && b.SessionID == ev.SessionID {
				mergeTool(b, ev)
				return
			}
		}
	}
	r.events = append(r.events, ev)
	if over := len(r.events) - r.cap; over > 0 {
		// Evict a tenth extra so a full ring does not copy itself on every add.
		r.events = append(r.events[:0:0], r.events[over+r.cap/10:]...)
		r.truncated = true
	}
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
