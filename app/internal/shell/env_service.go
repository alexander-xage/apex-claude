package shell

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"apex/app/internal/envexec"
	"apex/internal/config"
	"apex/internal/layout"
	"apex/internal/sandbox"
)

const (
	envDiscoverTimeout    = 15 * time.Second
	envStatusTimeout      = 15 * time.Second
	envStartTimeout       = 2 * time.Minute
	envStopTimeout        = 60 * time.Second
	envProbeTimeout       = 30 * time.Second
	envAttachTimeout      = 20 * time.Second
	envGitTimeout         = 20 * time.Second
	envBootstrapTimeout   = 2 * time.Minute
	envSandboxCapsTimeout = 20 * time.Second
	envListConcurrency    = 6
)

// attachCleanupTTL bounds how long ephemeral interactive-attach credentials remain on disk
// after launching a native terminal (enough time for OpenSSH to complete initial auth before
// zero-wiping; also wiped immediately on terminal launch failure or app shutdown).
var attachCleanupTTL = 90 * time.Second

// EnvAttachResult reports how an interactive environment shell was launched.
type EnvAttachResult struct {
	Launched bool   `json:"launched"`
	Command  string `json:"command"` // redacted DisplayCmd, NEVER raw secrets!
	Detail   string `json:"detail"`
}

// EnvPathMapResult reports a host <-> guest path mapping for a workspace environment.
type EnvPathMapResult struct {
	InputPath  string `json:"inputPath"`
	MappedPath string `json:"mappedPath"`
	Direction  string `json:"direction"`
	Matched    bool   `json:"matched"`
	EnvTarget  string `json:"envTarget"`
}

type trackedAttachCleanup struct {
	cleanup func()
	timer   *time.Timer
}

// EnvService exposes workspace environment discovery, lifecycle, probing, terminal attach,
// path mapping, and guest git status to the frontend over loopback RPC.
// Binding name: "apex/app/internal/shell.EnvService.<Method>".
type EnvService struct {
	manager    *envexec.Manager
	workspaces *WorkspaceRegistry
	sessions   *SessionManager
	openGUI    func(cmd string) error

	attachMu       sync.Mutex
	attachCleanups []*trackedAttachCleanup
}

// NewEnvService constructs an EnvService wired to the environment manager, workspace registry, and session manager.
func NewEnvService(manager *envexec.Manager, workspaces *WorkspaceRegistry, sessions *SessionManager) *EnvService {
	return &EnvService{
		manager:    manager,
		workspaces: workspaces,
		sessions:   sessions,
		openGUI:    defaultLaunchTerminal,
	}
}

// resolveWorkspaceEnvSpec resolves workspaceID's primary repo root and static EnvironmentConfig.
// Missing config defaults to target "local"; invalid/corrupt config fails closed with an error.
func resolveWorkspaceEnvSpec(reg *WorkspaceRegistry, workspaceID string) (envexec.WorkspaceSpec, error) {
	wsID := strings.TrimSpace(workspaceID)
	if wsID == "" {
		return envexec.WorkspaceSpec{}, fmt.Errorf("%w: empty workspace id", ErrUnknownWorkspace)
	}
	if reg == nil {
		return envexec.WorkspaceSpec{}, errors.New("workspace registry unavailable")
	}
	primary, err := reg.primaryRoot(wsID)
	if err != nil {
		return envexec.WorkspaceSpec{}, err
	}
	repoRoot := primary
	if reg.toplevel != nil {
		if top, ok := reg.toplevel(primary); ok && strings.TrimSpace(top) != "" {
			repoRoot = top
		}
	}
	lay, cfg, _, err := layout.ForRepoChecked(repoRoot)
	if err != nil {
		return envexec.WorkspaceSpec{}, fmt.Errorf("load project config: %w", err)
	}
	envCfg := config.EnvironmentConfig{Target: config.EnvLocal}
	resolvedStateDir := lay.StateDir(repoRoot)
	resolvedSkillsDir := lay.SkillsDir(repoRoot)
	resolvedWorkersDir := filepath.Join(resolvedStateDir, "workers")
	if cfg != nil {
		envCfg = cfg.Environment
		if strings.TrimSpace(envCfg.Target) == "" {
			envCfg.Target = config.EnvLocal
		}
		wdir, werr := config.ResolvedWorkersDir(repoRoot, cfg)
		if werr != nil {
			return envexec.WorkspaceSpec{}, fmt.Errorf("resolve workers dir: %w", werr)
		}
		resolvedWorkersDir = wdir
	}
	return envexec.WorkspaceSpec{
		WorkspaceID:        wsID,
		RepoRoot:           repoRoot,
		Config:             envCfg,
		ResolvedStateDir:   resolvedStateDir,
		ResolvedWorkersDir: resolvedWorkersDir,
		ResolvedSkillsDir:  resolvedSkillsDir,
	}, nil
}

func (s *EnvService) workspaceSpec(workspaceID string) (envexec.WorkspaceSpec, error) {
	if s == nil {
		return envexec.WorkspaceSpec{}, errors.New("environment service unavailable")
	}
	return resolveWorkspaceEnvSpec(s.workspaces, workspaceID)
}

// DiscoverEnvironments detects locally available WSL distros, Tart VMs, and SSH tooling.
func (s *EnvService) DiscoverEnvironments() envexec.DiscoveryResult {
	if s == nil || s.manager == nil {
		return envexec.DiscoveryResult{
			HostOS:     runtime.GOOS,
			WSLDistros: []envexec.WSLDistroInfo{},
			TartVMs:    []envexec.TartVMInfo{},
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), envDiscoverTimeout)
	defer cancel()
	res := s.manager.Discover(ctx)
	if res.WSLDistros == nil {
		res.WSLDistros = []envexec.WSLDistroInfo{}
	}
	if res.TartVMs == nil {
		res.TartVMs = []envexec.TartVMInfo{}
	}
	return res
}

// GetEnvironmentStatus returns the live environment status for one workspace.
func (s *EnvService) GetEnvironmentStatus(workspaceID string) (envexec.Status, error) {
	spec, err := s.workspaceSpec(workspaceID)
	if err != nil {
		return envexec.Status{}, err
	}
	if s.manager == nil {
		return envexec.Status{}, errors.New("environment manager unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), envStatusTimeout)
	defer cancel()
	return s.manager.Status(ctx, spec), nil
}

// ListEnvironmentStatuses returns the live environment status for every registered workspace.
func (s *EnvService) ListEnvironmentStatuses() []envexec.Status {
	if s == nil || s.workspaces == nil || s.manager == nil {
		return []envexec.Status{}
	}
	wsList := s.workspaces.List()
	if len(wsList) == 0 {
		return []envexec.Status{}
	}
	out := make([]envexec.Status, len(wsList))
	ctx, cancel := context.WithTimeout(context.Background(), envStatusTimeout)
	defer cancel()

	sem := make(chan struct{}, envListConcurrency)
	var wg sync.WaitGroup
	for i, ws := range wsList {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, entry WorkspaceEntry) {
			defer wg.Done()
			defer func() { <-sem }()
			spec, err := resolveWorkspaceEnvSpec(s.workspaces, entry.ID)
			if err != nil {
				repoRoot := ""
				if len(entry.Repos) > 0 {
					repoRoot = entry.Repos[0].Path
				} else if len(entry.Roots) > 0 {
					repoRoot = entry.Roots[0]
				}
				target := strings.TrimSpace(entry.EnvTarget)
				if target == "" {
					target = config.EnvLocal
				}
				out[idx] = envexec.Status{
					WorkspaceID: entry.ID,
					RepoRoot:    repoRoot,
					Target:      target,
					State:       envexec.StateError,
					Summary:     target,
					Error:       err.Error(),
					HostOS:      runtime.GOOS,
					CheckedAt:   time.Now().UTC().Format(time.RFC3339),
				}
				return
			}
			out[idx] = s.manager.Status(ctx, spec)
		}(i, ws)
	}
	wg.Wait()
	return out
}

// StartEnvironment starts the configured environment for workspaceID.
func (s *EnvService) StartEnvironment(workspaceID string) (envexec.Status, error) {
	spec, err := s.workspaceSpec(workspaceID)
	if err != nil {
		return envexec.Status{}, err
	}
	if s.manager == nil {
		return envexec.Status{}, errors.New("environment manager unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), envStartTimeout)
	defer cancel()
	return s.manager.Start(ctx, spec)
}

// StopEnvironment stops the configured environment for workspaceID.
// When non-archived active threads exist in workspaceID, it refuses unless force is true,
// in which case active threads are stopped cleanly first.
func (s *EnvService) StopEnvironment(workspaceID string, force bool) (envexec.Status, error) {
	spec, err := s.workspaceSpec(workspaceID)
	if err != nil {
		return envexec.Status{}, err
	}
	if s.manager == nil {
		return envexec.Status{}, errors.New("environment manager unavailable")
	}
	if s.sessions != nil {
		active := s.sessions.ActiveThreadsForWorkspace(spec.WorkspaceID)
		if len(active) > 0 {
			if !force {
				return envexec.Status{}, errors.New("active threads are running in this workspace; stop them or pass force=true")
			}
			s.sessions.StopWorkspaceThreads(spec.WorkspaceID)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), envStopTimeout)
	defer cancel()
	return s.manager.Stop(ctx, spec)
}

// ProbeEnvironment tests reachability, guest OS, working directory, git branch, and available guest ACP agents.
func (s *EnvService) ProbeEnvironment(workspaceID string) (envexec.ProbeResult, error) {
	spec, err := s.workspaceSpec(workspaceID)
	if err != nil {
		return envexec.ProbeResult{}, err
	}
	if s.manager == nil {
		return envexec.ProbeResult{}, errors.New("environment manager unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), envProbeTimeout)
	defer cancel()
	res, err := s.manager.Probe(ctx, spec)
	if res.AvailableAgents == nil {
		res.AvailableAgents = []string{}
	}
	return res, err
}

// AttachEnvironmentShell launches an interactive native terminal attached to workspaceID's environment.
// Any ephemeral key/askpass material created for the attach command is zero-wiped automatically on launch failure,
// after attachCleanupTTL (once OpenSSH has authenticated), or immediately on app shutdown.
// The returned Command is always the redacted DisplayCmd and never contains raw secrets.
func (s *EnvService) AttachEnvironmentShell(workspaceID string) (EnvAttachResult, error) {
	spec, err := s.workspaceSpec(workspaceID)
	if err != nil {
		return EnvAttachResult{}, err
	}
	if s.manager == nil {
		return EnvAttachResult{}, errors.New("environment manager unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), envAttachTimeout)
	defer cancel()

	attachCmd, err := s.manager.PrepareAttachCommand(ctx, spec)
	if err != nil {
		return EnvAttachResult{}, err
	}

	var onceCleanup func()
	if attachCmd.Cleanup != nil {
		onceCleanup = sync.OnceFunc(attachCmd.Cleanup)
	}

	launchCmd, formatErr := formatAttachLaunchCommand(attachCmd.Command, attachCmd.Args, attachCmd.Env)
	if formatErr != nil {
		if onceCleanup != nil {
			onceCleanup()
		}
		return EnvAttachResult{}, formatErr
	}

	displayCmd := strings.TrimSpace(attachCmd.DisplayCmd)
	openFn := s.openGUI
	if openFn == nil {
		openFn = defaultLaunchTerminal
	}
	if launchErr := openFn(launchCmd); launchErr != nil {
		if onceCleanup != nil {
			onceCleanup()
		}
		return EnvAttachResult{
			Launched: false,
			Command:  displayCmd,
			Detail:   launchErr.Error(),
		}, nil
	}

	if onceCleanup != nil {
		s.trackAttachCleanup(onceCleanup)
	}

	detail := "Opened Terminal attached to environment"
	if runtime.GOOS == "windows" {
		detail = "Opened PowerShell attached to environment"
	}
	return EnvAttachResult{
		Launched: true,
		Command:  displayCmd,
		Detail:   detail,
	}, nil
}

func (s *EnvService) trackAttachCleanup(cleanup func()) {
	entry := &trackedAttachCleanup{cleanup: cleanup}
	ttl := attachCleanupTTL
	s.attachMu.Lock()
	s.attachCleanups = append(s.attachCleanups, entry)
	if ttl > 0 {
		entry.timer = time.AfterFunc(ttl, func() {
			s.runTrackedAttachCleanup(entry)
		})
	}
	s.attachMu.Unlock()
}

func (s *EnvService) runTrackedAttachCleanup(entry *trackedAttachCleanup) {
	s.attachMu.Lock()
	for i, cur := range s.attachCleanups {
		if cur == entry {
			s.attachCleanups = append(s.attachCleanups[:i], s.attachCleanups[i+1:]...)
			break
		}
	}
	s.attachMu.Unlock()
	if entry.cleanup != nil {
		entry.cleanup()
	}
}

func formatAttachLaunchCommand(command string, args []string, env []string) (string, error) {
	return formatAttachLaunchCommandForOS(runtime.GOOS, command, args, env)
}

func formatAttachLaunchCommandForOS(goos, command string, args []string, env []string) (string, error) {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return "", errors.New("empty attach command")
	}
	if strings.HasPrefix(cmd, "-") {
		return "", errors.New("attach command must not start with '-'")
	}
	if strings.ContainsRune(cmd, '\x00') {
		return "", errors.New("attach command contains NUL byte")
	}
	for _, a := range args {
		if strings.ContainsRune(a, '\x00') {
			return "", errors.New("attach argument contains NUL byte")
		}
	}

	var (
		unsetKeys []string
		setPairs  [][2]string
	)
	for _, kv := range env {
		if strings.ContainsAny(kv, "\x00\r\n") {
			return "", errors.New("attach env entry contains control character")
		}
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !isSafeEnvVarName(k) {
			return "", fmt.Errorf("invalid attach env var %q", k)
		}
		if v == "" {
			unsetKeys = append(unsetKeys, k)
		} else {
			setPairs = append(setPairs, [2]string{k, v})
		}
	}

	if goos == "windows" {
		var stmts []string
		for _, k := range unsetKeys {
			stmts = append(stmts, fmt.Sprintf("Remove-Item Env:%s -ErrorAction SilentlyContinue", k))
		}
		for _, pair := range setPairs {
			stmts = append(stmts, fmt.Sprintf("$env:%s=%s", pair[0], psQuote(pair[1])))
		}
		parts := make([]string, 0, len(args)+2)
		parts = append(parts, "&", psQuote(cmd))
		for _, a := range args {
			parts = append(parts, psQuote(a))
		}
		stmts = append(stmts, strings.Join(parts, " "))
		return strings.Join(stmts, "; "), nil
	}

	// Prefix a leading space so interactive shells with HIST_IGNORE_SPACE omit transient attach invocations from history.
	parts := make([]string, 0, len(args)+len(unsetKeys)*2+len(setPairs)+2)
	if len(unsetKeys) > 0 || len(setPairs) > 0 {
		parts = append(parts, "env")
		for _, k := range unsetKeys {
			parts = append(parts, "-u", k)
		}
		for _, pair := range setPairs {
			parts = append(parts, pair[0]+"="+shellQuote(pair[1]))
		}
	}
	parts = append(parts, shellQuote(cmd))
	for _, a := range args {
		parts = append(parts, shellQuote(a))
	}
	return " " + strings.Join(parts, " "), nil
}

func isSafeEnvVarName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isLetter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 {
			if !isLetter {
				return false
			}
		} else if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

// MapEnvironmentPath maps rawPath between host and guest paths for workspaceID.
// direction must be "to-guest" or "to-host".
func (s *EnvService) MapEnvironmentPath(workspaceID, rawPath, direction string) (EnvPathMapResult, error) {
	spec, err := s.workspaceSpec(workspaceID)
	if err != nil {
		return EnvPathMapResult{}, err
	}
	if s.manager == nil {
		return EnvPathMapResult{}, errors.New("environment manager unavailable")
	}
	dir := strings.ToLower(strings.TrimSpace(direction))
	var (
		mapped  string
		matched bool
	)
	switch dir {
	case "to-guest":
		mapped, matched = s.manager.MapHostToGuest(spec, rawPath)
	case "to-host":
		mapped, matched = s.manager.MapGuestToHost(spec, rawPath)
	default:
		return EnvPathMapResult{}, fmt.Errorf("invalid direction %q (expected \"to-guest\" or \"to-host\")", direction)
	}
	return EnvPathMapResult{
		InputPath:  rawPath,
		MappedPath: mapped,
		Direction:  dir,
		Matched:    matched,
		EnvTarget:  spec.Config.Target,
	}, nil
}

// GetEnvironmentGitStatus fetches git branch, status, and diff inside workspaceID's environment.
func (s *EnvService) GetEnvironmentGitStatus(workspaceID string) (envexec.GitStatusResult, error) {
	spec, err := s.workspaceSpec(workspaceID)
	if err != nil {
		return envexec.GitStatusResult{}, err
	}
	if s.manager == nil {
		return envexec.GitStatusResult{}, errors.New("environment manager unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), envGitTimeout)
	defer cancel()
	res, err := s.manager.GitStatus(ctx, spec, "")
	if res.Files == nil {
		res.Files = []envexec.GitStatusEntry{}
	}
	return res, err
}

// GetHelperBundleStatus returns the bundled apex-remote helper inventory and live SHA-256 verification status.
func (s *EnvService) GetHelperBundleStatus() envexec.HelperBundleInfo {
	if s == nil || s.manager == nil {
		return envexec.HelperBundleInfo{
			Binaries: []envexec.BundledHelperBinary{},
			Error:    "environment manager unavailable",
		}
	}
	res := s.manager.HelperBundleStatus()
	if res.Binaries == nil {
		res.Binaries = []envexec.BundledHelperBinary{}
	}
	return res
}

// BootstrapEnvironmentHelper installs or verifies the matching bundled apex-remote helper binary for workspaceID.
func (s *EnvService) BootstrapEnvironmentHelper(workspaceID string) (envexec.HelperBootstrapResult, error) {
	spec, err := s.workspaceSpec(workspaceID)
	if err != nil {
		return envexec.HelperBootstrapResult{}, err
	}
	if s.manager == nil {
		return envexec.HelperBootstrapResult{}, errors.New("environment manager unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), envBootstrapTimeout)
	defer cancel()
	return s.manager.BootstrapHelper(ctx, spec)
}

// GetSandboxCapabilities returns OS sandboxing capabilities for workspaceID's environment,
// or host local capabilities when workspaceID is empty.
func (s *EnvService) GetSandboxCapabilities(workspaceID string) (sandbox.Capabilities, error) {
	wsID := strings.TrimSpace(workspaceID)
	if wsID == "" {
		return sandbox.DetectCapabilities(), nil
	}
	spec, err := s.workspaceSpec(wsID)
	if err != nil {
		return sandbox.Capabilities{}, err
	}
	if s.manager == nil {
		return sandbox.Capabilities{}, errors.New("environment manager unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), envSandboxCapsTimeout)
	defer cancel()
	return s.manager.SandboxCapabilities(ctx, spec)
}

// ServiceShutdown sweeps any pending attach cleanups and shuts down the environment manager.
// Not bound to the frontend.
func (s *EnvService) ServiceShutdown() error {
	if s == nil {
		return nil
	}
	s.attachMu.Lock()
	pending := s.attachCleanups
	s.attachCleanups = nil
	s.attachMu.Unlock()
	for _, entry := range pending {
		if entry.timer != nil {
			entry.timer.Stop()
		}
		if entry.cleanup != nil {
			entry.cleanup()
		}
	}
	if s.manager != nil {
		s.manager.Shutdown()
	}
	return nil
}
