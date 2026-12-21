package remoteproto

import (
	"encoding/json"
	"fmt"

	"apex/internal/config"
	"apex/internal/sandbox"
)

const (
	ProtocolVersion = 1
	MaxFrameBytes   = 16 << 20 // 16 MiB frame cap
	MaxFileBytes    = 20 << 20 // 20 MiB preview cap
	MaxDiffBytes    = 256 << 10
	MaxDirEntries   = 2000
	MaxFindEntries  = 20000

	MethodHello    = "remote/hello"
	MethodPing     = "remote/ping"
	MethodExec     = "remote/exec"
	MethodFSList   = "remote/fs.list"
	MethodFSRead   = "remote/fs.read"
	MethodFSFind   = "remote/fs.find"
	MethodGitStat  = "remote/git.status"
	MethodGitBr    = "remote/git.branch"
	MethodACPStart = "remote/acp.start"
	MethodACPSend  = "remote/acp.send"
	MethodACPStop  = "remote/acp.stop"
	MethodACPClose = "remote/acp.exit"    // notification from helper -> client
	MethodACPMsg   = "remote/acp.message" // notification from helper -> client
	MethodShutdown = "remote/shutdown"

	TokenEnvVar = "APEX_REMOTE_TOKEN"
)

// Standard JSON-RPC 2.0 and Apex remote helper error codes.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603

	CodeAuthRequired  = -32001
	CodeForbidden     = -32003
	CodeNotFound      = -32004
	CodeLimitExceeded = -32005
	CodeSandboxFailed = -32006
	CodeSessionError  = -32007
)

// RPCError is a JSON-RPC 2.0 error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

// NewRPCError constructs a typed JSON-RPC error.
func NewRPCError(code int, message string) *RPCError {
	return &RPCError{Code: code, Message: message}
}

// ErrAuthRequired is returned for any non-hello method before authentication succeeds.
var ErrAuthRequired = &RPCError{
	Code:    CodeAuthRequired,
	Message: "authentication required",
}

// Message is the JSON-RPC 2.0 wire envelope.
type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// HelloRequest is sent by the client to authenticate and negotiate protocol version.
type HelloRequest struct {
	ProtocolVersion int    `json:"protocolVersion"`
	AuthToken       string `json:"authToken,omitempty"`
}

// HelloResponse describes the helper binary, host environment, and sandbox capabilities.
type HelloResponse struct {
	ProtocolVersion int                  `json:"protocolVersion"`
	BinaryVersion   string               `json:"binaryVersion"`
	OS              string               `json:"os"`
	Arch            string               `json:"arch"`
	Hostname        string               `json:"hostname"`
	WorkspaceRoot   string               `json:"workspaceRoot"`
	SandboxCaps     sandbox.Capabilities `json:"sandboxCaps"`
	AvailableAgents []string             `json:"availableAgents,omitempty"`
}

// PingResponse is returned by remote/ping.
type PingResponse struct {
	OK        bool   `json:"ok"`
	Timestamp string `json:"timestamp"`
}

// ExecParams configures a bounded command execution inside the helper workspace.
type ExecParams struct {
	Command        string                `json:"command"`
	Args           []string              `json:"args,omitempty"`
	RelDir         string                `json:"relDir,omitempty"`
	Env            []string              `json:"env,omitempty"`
	TimeoutMs      int                   `json:"timeoutMs,omitempty"`
	MaxOutputBytes int                   `json:"maxOutputBytes,omitempty"`
	Sandbox        *config.SandboxConfig `json:"sandbox,omitempty"`
}

// ExecResult carries bounded output and exit status for remote/exec.
type ExecResult struct {
	ExitCode       int    `json:"exitCode"`
	Stdout         string `json:"stdout"`
	Stderr         string `json:"stderr"`
	TimedOut       bool   `json:"timedOut,omitempty"`
	SandboxBackend string `json:"sandboxBackend,omitempty"`
}

// FSListParams requests a directory listing inside the helper workspace root.
type FSListParams struct {
	Path       string `json:"path,omitempty"`
	ShowHidden bool   `json:"showHidden,omitempty"`
}

// FSEntry describes one directory entry.
type FSEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size"`
	ModTime string `json:"modTime"`
}

// FSListResult is returned by remote/fs.list.
type FSListResult struct {
	Path      string    `json:"path"`
	Parent    string    `json:"parent"`
	Entries   []FSEntry `json:"entries"`
	Truncated bool      `json:"truncated,omitempty"`
}

// FSReadParams requests a bounded file read inside the helper workspace root.
type FSReadParams struct {
	Path     string `json:"path"`
	MaxBytes int64  `json:"maxBytes,omitempty"`
}

// FSReadResult carries base64-encoded file contents and metadata.
type FSReadResult struct {
	Path       string `json:"path"`
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	ModTime    string `json:"modTime"`
	DataBase64 string `json:"dataBase64"`
	Truncated  bool   `json:"truncated,omitempty"`
}

// FSFindParams requests a bounded file search under a workspace subdirectory.
type FSFindParams struct {
	RelDir string `json:"relDir,omitempty"`
	Query  string `json:"query,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// FSFindResult returns matching paths relative to the search root.
type FSFindResult struct {
	Paths []string `json:"paths"`
}

// GitStatusParams requests git status and optional bounded diff output.
type GitStatusParams struct {
	RelDir       string `json:"relDir,omitempty"`
	MaxDiffBytes int    `json:"maxDiffBytes,omitempty"`
}

// GitFileStatus describes one entry in git status --porcelain.
type GitFileStatus struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

// GitStatusResult is returned by remote/git.status.
type GitStatusResult struct {
	Branch    string          `json:"branch"`
	Dir       string          `json:"dir"`
	Files     []GitFileStatus `json:"files"`
	Diff      string          `json:"diff"`
	Truncated bool            `json:"truncated,omitempty"`
}

// GitBranchParams requests the current git branch.
type GitBranchParams struct {
	RelDir string `json:"relDir,omitempty"`
}

// GitBranchResult is returned by remote/git.branch.
type GitBranchResult struct {
	Branch string `json:"branch"`
}

// ACPStartParams launches a sandboxed ACP agent child bridged over the RPC connection.
type ACPStartParams struct {
	SessionID string                `json:"sessionId"`
	Harness   string                `json:"harness"`
	Args      []string              `json:"args,omitempty"`
	RelDir    string                `json:"relDir,omitempty"`
	Env       []string              `json:"env,omitempty"`
	Sandbox   *config.SandboxConfig `json:"sandbox,omitempty"`
}

// ACPStartResult is returned by remote/acp.start.
type ACPStartResult struct {
	SessionID      string `json:"sessionId"`
	GuestCwd       string `json:"guestCwd"`
	SandboxBackend string `json:"sandboxBackend"`
}

// ACPSendParams forwards one JSON-RPC message to a running ACP child session.
type ACPSendParams struct {
	SessionID string          `json:"sessionId"`
	Payload   json.RawMessage `json:"payload"`
}

// ACPStopParams stops a running ACP child session.
type ACPStopParams struct {
	SessionID string `json:"sessionId"`
}

// ACPMessageNotification relays one JSON-RPC message from an ACP child to the client.
type ACPMessageNotification struct {
	SessionID string          `json:"sessionId"`
	Payload   json.RawMessage `json:"payload"`
}

// ACPExitNotification informs the client that an ACP child session exited.
type ACPExitNotification struct {
	SessionID string `json:"sessionId"`
	ExitCode  int    `json:"exitCode"`
	Error     string `json:"error,omitempty"`
}
