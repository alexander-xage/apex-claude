// Package envexec manages workspace execution environments (local, WSL, Tart VMs, and remote SSH hosts),
// including discovery, lifecycle, hardened SSH/WSL transport, ephemeral vault credential materialization,
// host<->guest path mapping, and remote workspace filesystem/git operations.
package envexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"

	"apex/app/internal/acp"
	"apex/app/internal/vault"
	"apex/internal/config"
	"apex/internal/sandbox"
)

const EventEnvironmentChanged = "env:changed"

type State string

const (
	StateUnknown     State = "unknown"
	StateStopped     State = "stopped"
	StateStarting    State = "starting"
	StateRunning     State = "running"
	StateStopping    State = "stopping"
	StateReady       State = "ready"
	StateError       State = "error"
	StateUnavailable State = "unavailable"
)

type Status struct {
	WorkspaceID     string             `json:"workspaceId,omitempty"`
	RepoRoot        string             `json:"repoRoot"`
	Target          string             `json:"target"` // "local" | "wsl" | "tart" | "vm" | "remote"
	State           State              `json:"state"`
	Summary         string             `json:"summary"`
	Detail          string             `json:"detail,omitempty"`
	Error           string             `json:"error,omitempty"`
	HostOS          string             `json:"hostOs"`
	SupportedOnHost bool               `json:"supportedOnHost"`
	GuestIP         string             `json:"guestIp,omitempty"`
	GuestWorkDir    string             `json:"guestWorkDir,omitempty"`
	Distro          string             `json:"distro,omitempty"`
	VMName          string             `json:"vmName,omitempty"`
	Host            string             `json:"host,omitempty"`
	User            string             `json:"user,omitempty"`
	Port            int                `json:"port,omitempty"`
	CredentialID    string             `json:"credentialId,omitempty"`
	CredentialBound bool               `json:"credentialBound,omitempty"`
	HostKeyPolicy   string             `json:"hostKeyPolicy,omitempty"`
	ForwardMCP      bool               `json:"forwardMcp"`
	Mounts          []config.MountSpec `json:"mounts,omitempty"`
	SandboxMode     string             `json:"sandboxMode,omitempty"`     // "" | "off" | "workspace" | "strict"
	SandboxNetwork  string             `json:"sandboxNetwork,omitempty"`  // "" | "allow" | "loopback" | "deny"
	SandboxBackend  string             `json:"sandboxBackend,omitempty"`  // "seatbelt" | "bwrap" | "process-isolation" | "none"
	HelperMode      string             `json:"helperMode,omitempty"`      // "" | "auto" | "required" | "off"
	HelperInstalled bool               `json:"helperInstalled,omitempty"`
	HelperVersion   string             `json:"helperVersion,omitempty"`
	HelperPath      string             `json:"helperPath,omitempty"`
	CanStart        bool               `json:"canStart"`
	CanStop         bool               `json:"canStop"`
	CanAttach       bool               `json:"canAttach"`
	CheckedAt       string             `json:"checkedAt"`
}

type WSLDistroInfo struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	Version string `json:"version"`
	Default bool   `json:"default"`
}

type TartVMInfo struct {
	Name   string `json:"name"`
	Source string `json:"source,omitempty"`
	State  string `json:"state"`
	IP     string `json:"ip,omitempty"`
	DiskGB int    `json:"diskGb,omitempty"`
}

type DiscoveryResult struct {
	HostOS        string          `json:"hostOs"`
	WSLAvailable  bool            `json:"wslAvailable"`
	WSLDistros    []WSLDistroInfo `json:"wslDistros"`
	TartAvailable bool            `json:"tartAvailable"`
	TartVMs       []TartVMInfo    `json:"tartVms"`
	SSHAvailable  bool            `json:"sshAvailable"`
}

type ProbeResult struct {
	Status          Status   `json:"status"`
	Reachable       bool     `json:"reachable"`
	GuestOS         string   `json:"guestOs,omitempty"`
	GuestWorkDirOK  bool     `json:"guestWorkDirOk"`
	GitBranch       string   `json:"gitBranch,omitempty"`
	AvailableAgents []string              `json:"availableAgents"` // e.g. ["agy", "claude", "codex"]
	HelperInstalled bool                  `json:"helperInstalled,omitempty"`
	HelperVersion   string                `json:"helperVersion,omitempty"`
	HelperPath      string                `json:"helperPath,omitempty"`
	SandboxCaps     *sandbox.Capabilities `json:"sandboxCaps,omitempty"`
	Warnings        []string              `json:"warnings,omitempty"`
	Error           string                `json:"error,omitempty"`
}

type ExecRequest struct {
	Command   string
	Args      []string
	GuestDir  string
	Env       []string
	Timeout   time.Duration
	MaxOutput int
}

type ExecResult struct {
	ExitCode int    `json:"exitCode"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	TimedOut bool   `json:"timedOut,omitempty"`
}

type LaunchSpec struct {
	AgentConfig  acp.AgentConfig // wrapped host command (wsl.exe / ssh / local), sanitized env, OnCleanup wired!
	HostDir      string          // host working dir for exec.Cmd.Dir
	GuestWorkDir string          // guest POSIX cwd to pass to ACP session/new and session/load
	EnvTarget    string
	EnvSummary   string
	MCPForwarded   bool   // true if host localhost MCP servers are reachable/tunneled inside guest
	MCPNotice      string // non-empty explanatory system notice if MCP forwarding is disabled
	SandboxMode    string
	SandboxBackend string
	HelperUsed     bool
}

type BundledHelperBinary struct {
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	Filename  string `json:"filename"`
	Path      string `json:"path,omitempty"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"sizeBytes"`
	Verified  bool   `json:"verified"`
}

type HelperBundleInfo struct {
	Available       bool                  `json:"available"`
	Dir             string                `json:"dir,omitempty"`
	Version         string                `json:"version,omitempty"`
	ProtocolVersion int                   `json:"protocolVersion,omitempty"`
	Binaries        []BundledHelperBinary `json:"binaries"`
	Error           string                `json:"error,omitempty"`
}

type HelperBootstrapResult struct {
	WorkspaceID     string                `json:"workspaceId,omitempty"`
	Target          string                `json:"target"`
	HelperPath      string                `json:"helperPath"`
	OS              string                `json:"os"`
	Arch            string                `json:"arch"`
	Version         string                `json:"version"`
	ProtocolVersion int                   `json:"protocolVersion"`
	SHA256          string                `json:"sha256"`
	Uploaded        bool                  `json:"uploaded"` // false if matching SHA256 already installed
	Verified        bool                  `json:"verified"`
	SandboxCaps     *sandbox.Capabilities `json:"sandboxCaps,omitempty"`
	Detail          string                `json:"detail"`
}

type RemoteDirEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size"`
	ModTime string `json:"modTime,omitempty"`
}

type RemoteFileData struct {
	Path      string
	Name      string
	Size      int64
	ModTime   string
	Data      []byte
	Truncated bool
}

type AttachCommand struct {
	Command    string   `json:"command"`
	Args       []string `json:"args"`
	Env        []string `json:"-"`          // extra host env vars (e.g. SSH_ASKPASS, WSLENV=); never serialized to JSON
	DisplayCmd string   `json:"displayCmd"` // redacted human-safe command string (NEVER contains passwords/keys!)
	Cleanup    func()   `json:"-"`
}

type GitStatusEntry struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

type GitStatusResult struct {
	Branch    string           `json:"branch"`
	GuestDir  string           `json:"guestDir"`
	Files     []GitStatusEntry `json:"files"`
	Diff      string           `json:"diff"`
	Truncated bool             `json:"truncated"`
}

// CredentialResolver abstracts VaultManager.ResolveEnvCredential so envexec has no dependency on shell.
type CredentialResolver interface {
	ResolveEnvCredential(idOrName, workspaceID, targetHost, caller string) (vault.EnvCredentialMaterial, error)
}

// Emitter matches shell.Emitter.
type Emitter interface {
	Emit(event string, data any)
}

type WorkspaceSpec struct {
	WorkspaceID        string
	RepoRoot           string
	Config             config.EnvironmentConfig
	ResolvedStateDir   string
	ResolvedWorkersDir string
	ResolvedSkillsDir  string
}

// ProcessHandle represents a tracked background process (e.g. `tart run`).
type ProcessHandle interface {
	Stop() error
	Done() <-chan struct{}
}

// CommandRunner abstracts subprocess execution and binary lookup so all backends are deterministically testable.
type CommandRunner interface {
	LookPath(file string) (string, error)
	Run(ctx context.Context, name string, args []string, dir string, env []string, maxOutput int) (ExecResult, error)
	StartBackground(name string, args []string, env []string) (ProcessHandle, error)
}

// StdinRunner is an optional extension of CommandRunner that supplies stdin data to subprocesses.
type StdinRunner interface {
	RunWithStdin(ctx context.Context, name string, args []string, dir string, env []string, stdin io.Reader, maxOutput int) (ExecResult, error)
}

type osCommandRunner struct{}

func (osCommandRunner) LookPath(file string) (string, error) {
	return exec.LookPath(file)
}

func (r osCommandRunner) Run(ctx context.Context, name string, args []string, dir string, env []string, maxOutput int) (ExecResult, error) {
	return r.RunWithStdin(ctx, name, args, dir, env, nil, maxOutput)
}

func (osCommandRunner) RunWithStdin(ctx context.Context, name string, args []string, dir string, env []string, stdin io.Reader, maxOutput int) (ExecResult, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if env != nil {
		cmd.Env = env
	}
	if stdin != nil {
		cmd.Stdin = stdin
	}
	stdout := &boundedBuffer{limit: maxOutput}
	stderr := &boundedBuffer{limit: maxOutput}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err := cmd.Run()
	res := ExecResult{
		Stdout: stdout.String(),
		Stderr: stderr.String(),
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
		res.ExitCode = -1
		return res, fmt.Errorf("command timed out: %s", name)
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			return res, err
		}
		res.ExitCode = -1
		return res, err
	}
	return res, nil
}

func (osCommandRunner) StartBackground(name string, args []string, env []string) (ProcessHandle, error) {
	cmd := exec.Command(name, args...)
	if env != nil {
		cmd.Env = env
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	h := &osProcessHandle{
		cmd:  cmd,
		done: make(chan struct{}),
	}
	go func() {
		_ = cmd.Wait()
		close(h.done)
	}()
	return h, nil
}

type osProcessHandle struct {
	cmd  *exec.Cmd
	done chan struct{}
}

func (h *osProcessHandle) Done() <-chan struct{} { return h.done }

func (h *osProcessHandle) Stop() error {
	if h.cmd == nil || h.cmd.Process == nil {
		return nil
	}
	select {
	case <-h.done:
		return nil
	default:
	}
	_ = h.cmd.Process.Kill()
	select {
	case <-h.done:
	case <-time.After(3 * time.Second):
	}
	return nil
}

type boundedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if b.limit <= 0 {
		b.buf.Write(p)
		return n, nil
	}
	rem := b.limit - b.buf.Len()
	if rem <= 0 {
		return n, nil
	}
	if len(p) > rem {
		p = p[:rem]
	}
	b.buf.Write(p)
	return n, nil
}

func (b *boundedBuffer) String() string {
	return b.buf.String()
}

func normalizedTarget(target string) string {
	if target == "" {
		return config.EnvLocal
	}
	return target
}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339)
}

const (
	defaultExecTimeout    = 20 * time.Second
	defaultExecMaxOutput  = 256 << 10
	defaultReadMaxBytes   = 2 << 20
	defaultGitDiffMaxByte = 256 << 10
	defaultListFilesLimit = 100
	maxListFilesLimit     = 500
)
