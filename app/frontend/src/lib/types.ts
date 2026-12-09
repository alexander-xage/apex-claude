export type WindowKind = 'main' | 'secondary' | 'detached';

export interface WindowInfo {
  id: string;
  kind: WindowKind;
  title: string;
  threadId?: string;
}

export type RedockReason = 'redock' | 'closed' | 'terminated';

export interface RedockEvent {
  threadId: string;
  windowId: string;
  reason: RedockReason;
}

/**
 * Mirrors `apex where --json` keys from the Go backend (`apex/app/internal/shell.WorkspaceInfo`).
 */
export interface WorkspaceInfo {
  root: string;
  layout: string;
  state: string;
  skills: string;
  framing: string;
  workers?: string;
  workersEnabled: boolean;
  live: string;
  git: string;
  tiers: string;
}

export type WindowRoute =
  | { kind: 'main'; id: 'main' }
  | { kind: 'secondary'; id: string }
  | { kind: 'detached'; id: string; threadId: string };

// --- CP2: Workspaces ---

export type WorkspaceKind = 'single-repo' | 'multi-repo' | 'directory';

export interface WorkspaceRepoInfo {
  path: string;
  name: string;
  branch: string;
}

export interface Workspace {
  id: string;
  name: string;
  roots: string[];
  kind: WorkspaceKind;
  pinned: boolean;
  repos: WorkspaceRepoInfo[];
}

export interface AddWorkspaceRequest {
  name?: string;
  roots: string[];
}

// --- CP1 + CP2: Multi-thread ACP types ---

export type RunState =
  | 'stopped'
  | 'starting'
  | 'idle'
  | 'running'
  | 'waiting-permission'
  | 'error';

export type ToolCallStatus = 'pending' | 'in_progress' | 'completed' | 'failed';

export type PermissionOptionKind =
  | 'allow_once'
  | 'allow_always'
  | 'reject_once'
  | 'reject_always';

export type PermissionOutcome = 'selected' | 'cancelled';

export type StopReason =
  | 'end_turn'
  | 'max_tokens'
  | 'max_turn_requests'
  | 'refusal'
  | 'cancelled';

export interface AgentInfo {
  id: string;
  name: string;
  badge: string;
  available: boolean;
  detail?: string;
}

export interface CreateThreadRequest {
  workspaceId: string;
  harness?: string;
  title?: string;
  cwd?: string;
}

export interface ThreadInfo {
  threadId: string;
  title: string;
  workspaceId: string;
  harness: string;
  cwd: string;
  branch: string;
  state: RunState;
  sessionId: string;
  model: string;
  error: string;
  createdAt: string;
}

export interface ThreadRoster {
  version: number;
  threads: ThreadInfo[];
}

export interface ToolLocation {
  path: string;
  line?: number;
}

export interface ToolContent {
  type: 'text' | 'diff' | 'terminal';
  text?: string;
  path?: string;
  oldText?: string;
  newText?: string;
  terminalId?: string;
}

export interface PlanEntry {
  content: string;
  status: string;
  priority?: string;
}

export interface PermissionOption {
  optionId: string;
  name: string;
  kind: PermissionOptionKind;
}

export interface PermissionRequest {
  requestId: string;
  toolCallId?: string;
  title: string;
  toolKind?: string;
  rawInput?: unknown;
  content?: ToolContent[];
  locations?: ToolLocation[];
  options: PermissionOption[];
}

export interface PermissionResponse {
  requestId: string;
  optionId?: string;
  outcome: PermissionOutcome;
}

export type SessionEventKind =
  | 'state'
  | 'user_message'
  | 'agent_chunk'
  | 'thought_chunk'
  | 'tool_call'
  | 'tool_update'
  | 'plan'
  | 'permission_request'
  | 'permission_resolved'
  | 'turn_complete'
  | 'system'
  | 'error'
  | 'clear';

/**
 * Flat camelCase wire DTO emitted on Wails event `session:event`
 * and carried inside `SessionSnapshot.events`.
 */
export interface SessionEvent {
  seq: number;
  timestamp: string;
  threadId: string;
  sessionId?: string;
  kind: SessionEventKind;

  // state
  state?: RunState;
  harness?: string;
  model?: string;
  branch?: string;
  cwd?: string;
  permissionMode?: string;
  error?: string;

  // user_message | agent_chunk | thought_chunk
  text?: string;

  // tool_call | tool_update | permission_request
  toolCallId?: string;
  title?: string;
  toolKind?: string;
  status?: ToolCallStatus;
  rawInput?: unknown;
  rawOutput?: unknown;
  content?: ToolContent[];
  locations?: ToolLocation[];

  // plan
  entries?: PlanEntry[];

  // permission_request | permission_resolved
  requestId?: string;
  options?: PermissionOption[];
  optionId?: string;
  outcome?: PermissionOutcome;

  // turn_complete
  stopReason?: StopReason | string;

  // system | error
  message?: string;
}

export interface SessionSnapshot {
  threadId: string;
  workspaceId: string;
  title: string;
  sessionId: string;
  state: RunState;
  harness: string;
  model: string;
  branch: string;
  cwd: string;
  permissionMode: string;
  error: string;
  lastSeq: number;
  truncated: boolean;
  pendingPermissions: PermissionRequest[];
  events: SessionEvent[];
}
