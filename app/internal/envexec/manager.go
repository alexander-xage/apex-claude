package envexec

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"apex/app/internal/acp"
	"apex/internal/config"
	"apex/internal/sandbox"
)

// Manager orchestrates environment discovery, lifecycle, hardened ACP/attach launches,
// path mapping, and remote workspace filesystem/git operations.
type Manager struct {
	stateDir   string
	creds      CredentialResolver
	emitter    Emitter
	runner     CommandRunner
	hostOS     string
	helpersDir string

	mu       sync.RWMutex
	statuses map[string]Status
	helpers  map[string]cachedHelperInfo
	bgProcs  map[string]ProcessHandle
	wsLocks  map[string]*sync.Mutex
}

// NewManager creates a Manager using the real OS command runner and sweeps stale tmp-env artifacts.
func NewManager(stateDir string, creds CredentialResolver, emitter Emitter) *Manager {
	return NewManagerWithRunner(stateDir, creds, emitter, osCommandRunner{}, runtime.GOOS)
}

// NewManagerWithRunner creates a Manager with an injectable CommandRunner and hostOS override for testing.
func NewManagerWithRunner(stateDir string, creds CredentialResolver, emitter Emitter, runner CommandRunner, hostOS string) *Manager {
	if runner == nil {
		runner = osCommandRunner{}
	}
	if hostOS == "" {
		hostOS = runtime.GOOS
	}
	SweepStaleTempDir(stateDir)
	return &Manager{
		stateDir: stateDir,
		creds:    creds,
		emitter:  emitter,
		runner:   runner,
		hostOS:   hostOS,
		statuses: make(map[string]Status),
		helpers:  make(map[string]cachedHelperInfo),
		bgProcs:  make(map[string]ProcessHandle),
		wsLocks:  make(map[string]*sync.Mutex),
	}
}

func workspaceKey(spec WorkspaceSpec) string {
	if spec.WorkspaceID != "" {
		return spec.WorkspaceID
	}
	return filepath.Clean(spec.RepoRoot)
}

func (m *Manager) lockWorkspace(key string) func() {
	m.mu.Lock()
	mu, ok := m.wsLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		m.wsLocks[key] = mu
	}
	m.mu.Unlock()
	mu.Lock()
	return mu.Unlock
}

func (m *Manager) setStatus(key string, st Status) {
	m.mu.Lock()
	m.statuses[key] = st
	m.mu.Unlock()
	if m.emitter != nil {
		m.emitter.Emit(EventEnvironmentChanged, st)
	}
}

func (m *Manager) setBackgroundProc(key string, h ProcessHandle) {
	m.mu.Lock()
	m.bgProcs[key] = h
	m.mu.Unlock()
}

func (m *Manager) takeBackgroundProc(key string) ProcessHandle {
	m.mu.Lock()
	h := m.bgProcs[key]
	delete(m.bgProcs, key)
	m.mu.Unlock()
	return h
}

// HasRunningBackgroundProc reports whether a tracked background VM process (e.g. `tart run`)
// is currently active for workspaceID.
func (m *Manager) HasRunningBackgroundProc(workspaceID string) bool {
	if workspaceID == "" {
		return false
	}
	m.mu.RLock()
	h, ok := m.bgProcs[workspaceID]
	m.mu.RUnlock()
	if !ok || h == nil {
		return false
	}
	select {
	case <-h.Done():
		return false
	default:
		return true
	}
}

// Discover inspects the host for WSL distros, Tart VMs, and OpenSSH availability.
func (m *Manager) Discover(ctx context.Context) DiscoveryResult {
	wslAvail, distros := m.discoverWSL(ctx)
	tartAvail, vms := m.discoverTart(ctx)
	return DiscoveryResult{
		HostOS:        m.hostOS,
		WSLAvailable:  wslAvail,
		WSLDistros:    distros,
		TartAvailable: tartAvail,
		TartVMs:       vms,
		SSHAvailable:  m.sshHostAvailable(),
	}
}

// Status returns the current environment status for spec without starting or modifying anything.
func (m *Manager) Status(ctx context.Context, spec WorkspaceSpec) Status {
	mounts, err := ValidateSpec(spec)
	if err != nil {
		return Status{
			WorkspaceID:     spec.WorkspaceID,
			RepoRoot:        spec.RepoRoot,
			Target:          normalizedTarget(spec.Config.Target),
			State:           StateError,
			Summary:         "Invalid configuration",
			Error:           err.Error(),
			HostOS:          m.hostOS,
			SupportedOnHost: false,
			CheckedAt:       nowRFC3339(),
		}
	}
	var st Status
	switch normalizedTarget(spec.Config.Target) {
	case config.EnvLocal:
		st = m.localStatus(spec)
	case config.EnvWSL:
		st = m.wslStatus(ctx, spec, mounts)
	case config.EnvTart:
		st = m.tartStatus(ctx, spec, mounts)
	case config.EnvVM, config.EnvRemote:
		st = m.sshStatus(spec, mounts)
	default:
		st = Status{
			WorkspaceID: spec.WorkspaceID,
			RepoRoot:    spec.RepoRoot,
			Target:      spec.Config.Target,
			State:       StateError,
			Error:       fmt.Sprintf("unsupported environment target %q", spec.Config.Target),
			HostOS:      m.hostOS,
			CheckedAt:   nowRFC3339(),
		}
	}
	m.mu.Lock()
	m.statuses[workspaceKey(spec)] = st
	m.mu.Unlock()
	return st
}

// Start boots the workspace environment if applicable (WSL distro or Tart VM).
func (m *Manager) Start(ctx context.Context, spec WorkspaceSpec) (Status, error) {
	key := workspaceKey(spec)
	unlock := m.lockWorkspace(key)
	defer unlock()

	mounts, err := ValidateSpec(spec)
	if err != nil {
		st := Status{
			WorkspaceID: spec.WorkspaceID,
			RepoRoot:    spec.RepoRoot,
			Target:      normalizedTarget(spec.Config.Target),
			State:       StateError,
			Error:       err.Error(),
			HostOS:      m.hostOS,
			CheckedAt:   nowRFC3339(),
		}
		m.setStatus(key, st)
		return st, err
	}

	var st Status
	switch normalizedTarget(spec.Config.Target) {
	case config.EnvLocal:
		st = m.localStatus(spec)
	case config.EnvWSL:
		st, err = m.wslStart(ctx, spec, mounts)
	case config.EnvTart:
		st, err = m.tartStart(ctx, spec, mounts)
	case config.EnvVM, config.EnvRemote:
		st = m.sshStatus(spec, mounts)
		err = fmt.Errorf("envexec: cannot start %s environment remotely", st.Target)
	}
	m.setStatus(key, st)
	return st, err
}

// Stop halts the workspace environment cleanly (wsl --terminate or tart stop).
func (m *Manager) Stop(ctx context.Context, spec WorkspaceSpec) (Status, error) {
	key := workspaceKey(spec)
	unlock := m.lockWorkspace(key)
	defer unlock()

	mounts, err := ValidateSpec(spec)
	if err != nil {
		st := Status{
			WorkspaceID: spec.WorkspaceID,
			RepoRoot:    spec.RepoRoot,
			Target:      normalizedTarget(spec.Config.Target),
			State:       StateError,
			Error:       err.Error(),
			HostOS:      m.hostOS,
			CheckedAt:   nowRFC3339(),
		}
		m.setStatus(key, st)
		return st, err
	}

	var st Status
	switch normalizedTarget(spec.Config.Target) {
	case config.EnvLocal:
		st = m.localStatus(spec)
	case config.EnvWSL:
		st, err = m.wslStop(ctx, spec, mounts)
	case config.EnvTart:
		st, err = m.tartStop(ctx, spec, mounts)
	case config.EnvVM, config.EnvRemote:
		st = m.sshStatus(spec, mounts)
		err = fmt.Errorf("envexec: cannot stop %s environment remotely", st.Target)
	}
	m.setStatus(key, st)
	return st, err
}

// Probe verifies reachability, guest OS, working directory, git branch, and available ACP harnesses.
func (m *Manager) Probe(ctx context.Context, spec WorkspaceSpec) (ProbeResult, error) {
	mounts, err := ValidateSpec(spec)
	if err != nil {
		return ProbeResult{
			Status: Status{
				WorkspaceID: spec.WorkspaceID,
				RepoRoot:    spec.RepoRoot,
				Target:      normalizedTarget(spec.Config.Target),
				State:       StateError,
				Error:       err.Error(),
				HostOS:      m.hostOS,
				CheckedAt:   nowRFC3339(),
			},
			AvailableAgents: []string{},
			Error:           err.Error(),
		}, err
	}
	target := normalizedTarget(spec.Config.Target)
	if target == config.EnvLocal {
		return m.localProbe(ctx, spec)
	}

	st := m.Status(ctx, spec)
	res := ProbeResult{
		Status:          st,
		AvailableAgents: []string{},
	}
	if st.State == StateUnavailable || st.State == StateError {
		res.Error = st.Error
		return res, fmt.Errorf("envexec: %s", st.Error)
	}

	if spec.Config.RemoteDaemonAddr != "" {
		return m.probeViaHelperDaemon(ctx, spec, st, mounts)
	}

	workDir := spec.Config.WorkDir
	helperCheck := ""
	if effectiveHelperMode(spec.Config) != config.HelperModeOff {
		helperCheck = "\n" + helperShellAssign(spec.Config.HelperPath) + "\n" +
			`if [ -x "$hp" ]; then` + "\n" +
			`  printf 'HPATH:%s\n' "$hp"` + "\n" +
			`  hv=$("$hp" version --json 2>/dev/null || true)` + "\n" +
			`  if [ -n "$hv" ]; then printf 'HVER:%s\n' "$hv"; fi` + "\n" +
			`fi`
	}
	script := fmt.Sprintf(
		`echo "OS:$(uname -sr 2>/dev/null || uname -s 2>/dev/null || echo unknown)"
echo "ARCH:$(uname -m 2>/dev/null || echo unknown)"
command -v bwrap >/dev/null 2>&1 && echo "SBX:bwrap" || true
command -v sandbox-exec >/dev/null 2>&1 && echo "SBX:seatbelt" || true
wd=%s
if [ -n "$wd" ]; then
  if [ -d "$wd" ]; then
    echo "WD:ok"
    if command -v git >/dev/null 2>&1; then
      br=$(git -C "$wd" rev-parse --abbrev-ref HEAD 2>/dev/null || true)
      if [ -n "$br" ]; then echo "BR:$br"; fi
    fi
  else
    echo "WD:missing"
  fi
fi
command -v agy >/dev/null 2>&1 && echo "AGENT:agy" || true
if command -v claude-agent-acp >/dev/null 2>&1 || command -v claude-code-acp >/dev/null 2>&1; then echo "AGENT:claude"; fi
command -v codex-acp >/dev/null 2>&1 && echo "AGENT:codex" || true%s`,
		PosixQuote(workDir),
		helperCheck,
	)
	eres, execErr := m.execGuestScript(ctx, spec, "", script, nil, 15*time.Second, 16384)
	if execErr != nil && strings.TrimSpace(eres.Stdout) == "" {
		msg := strings.TrimSpace(eres.Stderr)
		if msg == "" {
			msg = execErr.Error()
		}
		st.State = StateError
		st.Error = msg
		res.Status = st
		res.Error = msg
		m.setStatus(workspaceKey(spec), st)
		return res, fmt.Errorf("envexec: probe failed: %s", msg)
	}

	res.Reachable = true
	var guestArch string
	sbxBins := map[string]string{}
	var helperInfo cachedHelperInfo
	for _, line := range strings.Split(strings.ReplaceAll(eres.Stdout, "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "OS:"):
			res.GuestOS = strings.TrimSpace(strings.TrimPrefix(line, "OS:"))
		case strings.HasPrefix(line, "ARCH:"):
			guestArch = normalizeGuestArch(strings.TrimPrefix(line, "ARCH:"))
		case line == "SBX:bwrap":
			sbxBins["bwrap"] = "bwrap"
		case line == "SBX:seatbelt":
			sbxBins["sandbox-exec"] = "sandbox-exec"
			sbxBins["/usr/bin/sandbox-exec"] = "/usr/bin/sandbox-exec"
		case line == "WD:ok":
			res.GuestWorkDirOK = true
		case line == "WD:missing":
			res.Warnings = append(res.Warnings, fmt.Sprintf("guest workDir %q does not exist", workDir))
		case strings.HasPrefix(line, "BR:"):
			res.GitBranch = strings.TrimSpace(strings.TrimPrefix(line, "BR:"))
		case strings.HasPrefix(line, "AGENT:"):
			res.AvailableAgents = append(res.AvailableAgents, strings.TrimSpace(strings.TrimPrefix(line, "AGENT:")))
		case strings.HasPrefix(line, "HPATH:"):
			helperInfo.Path = strings.TrimSpace(strings.TrimPrefix(line, "HPATH:"))
			helperInfo.Installed = helperInfo.Path != ""
		case strings.HasPrefix(line, "HVER:"):
			if vi, ok := parseRemoteVersionJSON(strings.TrimPrefix(line, "HVER:")); ok {
				helperInfo.Installed = true
				helperInfo.Version = vi.Version
				helperInfo.ProtocolVersion = vi.ProtocolVersion
				helperInfo.SHA256 = vi.SHA256
				helperInfo.SandboxCaps = vi.SandboxCaps
			}
		}
	}
	if helperInfo.Installed {
		m.setCachedHelper(workspaceKey(spec), helperInfo)
		res.HelperInstalled = true
		res.HelperVersion = helperInfo.Version
		res.HelperPath = helperInfo.Path
		if helperInfo.SandboxCaps != nil {
			caps := *helperInfo.SandboxCaps
			res.SandboxCaps = &caps
		}
	}
	if res.SandboxCaps == nil && res.GuestOS != "" {
		normOS := normalizeGuestOS(res.GuestOS)
		if normOS == "linux" || normOS == "darwin" {
			look := func(name string) (string, error) {
				if p, ok := sbxBins[name]; ok {
					return p, nil
				}
				return "", fmt.Errorf("not found: %s", name)
			}
			caps := sandbox.DetectCapabilitiesFor(normOS, guestArch, look)
			res.SandboxCaps = &caps
		}
	}
	if workDir == "" {
		res.GuestWorkDirOK = true
	}
	if len(res.AvailableAgents) == 0 {
		res.Warnings = append(res.Warnings, "no ACP agent harnesses (agy, claude-agent-acp, codex-acp) found on guest PATH")
	}
	if len(mounts) > 0 && target == config.EnvTart {
		res.Status.Mounts = mounts
	}
	st.State = StateReady
	st.Error = ""
	st.CanAttach = true
	m.applyStatusMetadata(spec, &st)
	if res.SandboxCaps != nil && isSandboxActive(spec.Config) {
		st.SandboxBackend = res.SandboxCaps.Backend
	}
	res.Status = st
	m.setStatus(workspaceKey(spec), st)
	return res, nil
}

// PrepareACPLaunch builds a LaunchSpec with the host wrapper command (local / wsl.exe / ssh),
// sanitized environment, guest workDir, MCP forwarding policy, and deterministic OnCleanup hook.
func (m *Manager) PrepareACPLaunch(ctx context.Context, spec WorkspaceSpec, agent acp.AgentConfig, hostCwd string, mcpPorts []int, vaultShellEnv []string) (LaunchSpec, error) {
	mounts, err := ValidateSpec(spec)
	if err != nil {
		return LaunchSpec{}, err
	}
	target := normalizedTarget(spec.Config.Target)
	switch target {
	case config.EnvLocal:
		return m.localPrepareACPLaunch(spec, agent, hostCwd, vaultShellEnv)
	case config.EnvWSL:
		return m.wslPrepareACPLaunch(ctx, spec, mounts, agent, hostCwd, vaultShellEnv)
	case config.EnvTart:
		if spec.Config.AutoStart {
			if _, err := m.tartIP(ctx, spec.Config.VMName); err != nil && spec.Config.Host == "" {
				_, _ = m.Start(ctx, spec)
			}
		}
		return m.sshPrepareACPLaunch(ctx, spec, agent, hostCwd, mcpPorts, vaultShellEnv)
	case config.EnvVM, config.EnvRemote:
		return m.sshPrepareACPLaunch(ctx, spec, agent, hostCwd, mcpPorts, vaultShellEnv)
	default:
		return LaunchSpec{}, fmt.Errorf("envexec: unsupported environment target %q", target)
	}
}

// PrepareAttachCommand returns a host command to open an interactive shell inside the environment.
// DisplayCmd is always redacted and never contains secrets or ephemeral temp paths.
func (m *Manager) PrepareAttachCommand(ctx context.Context, spec WorkspaceSpec) (AttachCommand, error) {
	if _, err := ValidateSpec(spec); err != nil {
		return AttachCommand{}, err
	}
	target := normalizedTarget(spec.Config.Target)
	switch target {
	case config.EnvLocal:
		shellBin := "/bin/sh"
		if m.hostOS == "windows" {
			shellBin = "cmd.exe"
		}
		return AttachCommand{
			Command:    shellBin,
			DisplayCmd: shellBin,
		}, nil
	case config.EnvWSL:
		return m.wslAttachCommand(spec)
	case config.EnvTart, config.EnvVM, config.EnvRemote:
		return m.sshAttachCommand(ctx, spec)
	default:
		return AttachCommand{}, fmt.Errorf("envexec: unsupported environment target %q", target)
	}
}

// MapHostToGuest translates a host filesystem path into the corresponding guest POSIX path.
func (m *Manager) MapHostToGuest(spec WorkspaceSpec, hostPath string) (string, bool) {
	mounts, err := config.ParseMounts(spec.RepoRoot, spec.Config.Mounts)
	if err != nil {
		return "", false
	}
	return MapHostToGuest(spec, mounts, hostPath)
}

// MapGuestToHost translates a guest POSIX path back into the corresponding host path.
func (m *Manager) MapGuestToHost(spec WorkspaceSpec, guestPath string) (string, bool) {
	mounts, err := config.ParseMounts(spec.RepoRoot, spec.Config.Mounts)
	if err != nil {
		return "", false
	}
	return MapGuestToHost(spec, mounts, guestPath)
}

// ListDir lists directory entries inside the workspace environment.
func (m *Manager) ListDir(ctx context.Context, spec WorkspaceSpec, guestPath string, showHidden bool) ([]RemoteDirEntry, string, error) {
	if _, err := ValidateSpec(spec); err != nil {
		return nil, "", err
	}
	if normalizedTarget(spec.Config.Target) == config.EnvLocal {
		dir := guestPath
		if dir == "" {
			dir = spec.RepoRoot
		}
		return localListDir(dir, showHidden)
	}
	if client, used, err := m.openHelperClient(ctx, spec); used {
		if err != nil {
			return nil, "", err
		}
		defer client.Close()
		return client.ListDir(ctx, guestPath, showHidden)
	}
	return m.remoteListDir(ctx, spec, guestPath, showHidden)
}

// ReadFile reads up to maxBytes of a file inside the workspace environment.
func (m *Manager) ReadFile(ctx context.Context, spec WorkspaceSpec, guestPath string, maxBytes int64) (RemoteFileData, error) {
	if _, err := ValidateSpec(spec); err != nil {
		return RemoteFileData{}, err
	}
	if normalizedTarget(spec.Config.Target) == config.EnvLocal {
		return localReadFile(guestPath, maxBytes)
	}
	if client, used, err := m.openHelperClient(ctx, spec); used {
		if err != nil {
			return RemoteFileData{}, err
		}
		defer client.Close()
		return client.ReadFile(ctx, guestPath, maxBytes)
	}
	return m.remoteReadFile(ctx, spec, guestPath, maxBytes)
}

// ListFiles searches file paths inside the workspace environment without shell-interpolating query.
func (m *Manager) ListFiles(ctx context.Context, spec WorkspaceSpec, guestDir, query string, limit int) ([]string, error) {
	if _, err := ValidateSpec(spec); err != nil {
		return nil, err
	}
	if normalizedTarget(spec.Config.Target) == config.EnvLocal {
		dir := guestDir
		if dir == "" {
			dir = spec.RepoRoot
		}
		return m.localListFiles(ctx, dir, query, limit)
	}
	if client, used, err := m.openHelperClient(ctx, spec); used {
		if err != nil {
			return nil, err
		}
		defer client.Close()
		return client.ListFiles(ctx, guestDir, query, limit)
	}
	return m.remoteListFiles(ctx, spec, guestDir, query, limit)
}

// GitStatus returns branch, porcelain file status, and bounded diff inside the workspace environment.
func (m *Manager) GitStatus(ctx context.Context, spec WorkspaceSpec, guestDir string) (GitStatusResult, error) {
	if _, err := ValidateSpec(spec); err != nil {
		return GitStatusResult{}, err
	}
	if normalizedTarget(spec.Config.Target) == config.EnvLocal {
		dir := guestDir
		if dir == "" {
			dir = spec.RepoRoot
		}
		return m.localGitStatus(ctx, dir)
	}
	if client, used, err := m.openHelperClient(ctx, spec); used {
		if err != nil {
			return GitStatusResult{}, err
		}
		defer client.Close()
		return client.GitStatus(ctx, guestDir)
	}
	return m.remoteGitStatus(ctx, spec, guestDir)
}

// GitBranch returns the current git branch name inside the workspace environment, or "" on failure.
func (m *Manager) GitBranch(ctx context.Context, spec WorkspaceSpec, guestDir string) string {
	if _, err := ValidateSpec(spec); err != nil {
		return ""
	}
	if normalizedTarget(spec.Config.Target) == config.EnvLocal {
		dir := guestDir
		if dir == "" {
			dir = spec.RepoRoot
		}
		return m.localGitBranch(ctx, dir)
	}
	if client, used, err := m.openHelperClient(ctx, spec); used {
		if err != nil {
			return ""
		}
		defer client.Close()
		br, _ := client.GitBranch(ctx, guestDir)
		return br
	}
	return m.remoteGitBranch(ctx, spec, guestDir)
}

func (m *Manager) probeViaHelperDaemon(ctx context.Context, spec WorkspaceSpec, st Status, mounts []config.MountSpec) (ProbeResult, error) {
	res := ProbeResult{
		Status:          st,
		AvailableAgents: []string{},
	}
	client, _, err := m.openHelperClient(ctx, spec)
	if err != nil {
		st.State = StateError
		st.Error = err.Error()
		res.Status = st
		res.Error = err.Error()
		m.setStatus(workspaceKey(spec), st)
		return res, fmt.Errorf("envexec: daemon probe failed: %w", err)
	}
	defer client.Close()

	hello := client.Hello()
	caps := hello.SandboxCaps
	m.setCachedHelper(workspaceKey(spec), cachedHelperInfo{
		Installed:       true,
		Version:         hello.BinaryVersion,
		Path:            spec.Config.RemoteDaemonAddr,
		ProtocolVersion: hello.ProtocolVersion,
		SandboxCaps:     &caps,
	})
	res.Reachable = true
	res.GuestOS = hello.OS
	res.GuestWorkDirOK = hello.WorkspaceRoot != ""
	res.AvailableAgents = append([]string{}, hello.AvailableAgents...)
	if res.AvailableAgents == nil {
		res.AvailableAgents = []string{}
	}
	res.HelperInstalled = true
	res.HelperVersion = hello.BinaryVersion
	res.HelperPath = spec.Config.RemoteDaemonAddr
	res.SandboxCaps = &caps
	if br, berr := client.GitBranch(ctx, ""); berr == nil {
		res.GitBranch = br
	}
	if len(res.AvailableAgents) == 0 {
		res.Warnings = append(res.Warnings, "no ACP agent harnesses (agy, claude-agent-acp, codex-acp) found on daemon PATH")
	}
	if len(mounts) > 0 {
		st.Mounts = mounts
	}
	st.State = StateReady
	st.Error = ""
	st.GuestWorkDir = hello.WorkspaceRoot
	m.applyStatusMetadata(spec, &st)
	if isSandboxActive(spec.Config) {
		st.SandboxBackend = caps.Backend
	}
	res.Status = st
	m.setStatus(workspaceKey(spec), st)
	return res, nil
}

// Shutdown stops all tracked background VM processes and zero-wipes any remaining ephemeral credential files.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	procs := make([]ProcessHandle, 0, len(m.bgProcs))
	for k, h := range m.bgProcs {
		procs = append(procs, h)
		delete(m.bgProcs, k)
	}
	m.mu.Unlock()
	for _, h := range procs {
		_ = h.Stop()
	}
	SweepStaleTempDir(m.stateDir)
}
