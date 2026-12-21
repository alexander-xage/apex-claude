package envexec

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"apex/app/internal/acp"
	"apex/app/internal/vault"
	"apex/internal/config"
)

type sshTargetConfig struct {
	target          string
	host            string
	user            string
	port            int
	hostKeyPolicy   string
	knownHostsPath  string
	hostFingerprint string
	forwardMCP      bool
	mcpPorts        []int
	interactive     bool
	isTart          bool
}

type preparedSSH struct {
	sshBin     string
	args       []string // ssh flags up to and including "--" and destination (without remote command)
	env        []string // sanitized host env (including SSH_ASKPASS vars when applicable)
	askPassEnv []string // just the askpass overlay vars (for acp.AgentConfig.Env)
	displayCmd string   // redacted human-safe command string (never contains secrets/temp paths)
	secrets    []string // secret strings to scrub from stdout/stderr/errors
	cleanup    func()   // idempotent deterministic cleanup (zero-wipes temp files)
}

func effectiveHostKeyPolicy(p string) string {
	if p == "" {
		return config.HostKeyAcceptNew
	}
	return p
}

func (m *Manager) defaultKnownHostsPath(configured string) string {
	if configured != "" {
		return configured
	}
	if m.stateDir != "" {
		return filepath.Join(m.stateDir, "env_known_hosts")
	}
	return filepath.Join(os.TempDir(), "apex-env-known-hosts")
}

func (m *Manager) sshHostAvailable() bool {
	_, err := m.runner.LookPath("ssh")
	return err == nil
}

func (m *Manager) sshTargetFromSpec(ctx context.Context, spec WorkspaceSpec, mcpPorts []int, interactive bool) (sshTargetConfig, error) {
	cfg := spec.Config
	target := normalizedTarget(cfg.Target)
	host := cfg.Host
	isTart := target == config.EnvTart
	if isTart {
		resolvedHost, err := m.resolveTartSSHHost(ctx, spec)
		if err != nil {
			return sshTargetConfig{}, err
		}
		host = resolvedHost
	}
	if host == "" {
		return sshTargetConfig{}, fmt.Errorf("envexec: host is required for %s target", target)
	}
	if err := config.ValidateEnvIdentifier("host", host); err != nil {
		return sshTargetConfig{}, fmt.Errorf("envexec: %w", err)
	}
	// Strip outer brackets on IPv6 literals for OpenSSH ssh / ssh-keyscan compatibility.
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		inner := strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
		ip := net.ParseIP(inner)
		if ip == nil || ip.To4() != nil {
			return sshTargetConfig{}, fmt.Errorf("envexec: invalid bracketed IPv6 host %q", host)
		}
		host = inner
	}
	if err := config.ValidateEnvIdentifier("user", cfg.User); err != nil {
		return sshTargetConfig{}, fmt.Errorf("envexec: %w", err)
	}
	fwd := cfg.ForwardMCP != nil && *cfg.ForwardMCP
	var validPorts []int
	if fwd && len(mcpPorts) > 0 {
		var err error
		validPorts, err = ValidateMCPPorts(mcpPorts)
		if err != nil {
			return sshTargetConfig{}, err
		}
	}
	return sshTargetConfig{
		target:          target,
		host:            host,
		user:            cfg.User,
		port:            cfg.Port,
		hostKeyPolicy:   effectiveHostKeyPolicy(cfg.HostKeyPolicy),
		knownHostsPath:  cfg.KnownHostsPath,
		hostFingerprint: cfg.HostFingerprint,
		forwardMCP:      fwd,
		mcpPorts:        validPorts,
		interactive:     interactive,
		isTart:          isTart,
	}, nil
}

func (m *Manager) prepareSSH(ctx context.Context, spec WorkspaceSpec, tc sshTargetConfig, caller string) (*preparedSSH, error) {
	sshBin, err := m.runner.LookPath("ssh")
	if err != nil {
		return nil, fmt.Errorf("envexec: ssh binary not found: %w", err)
	}

	var cleanupFns []func()
	var cleanupOnce sync.Once
	runCleanup := func() {
		cleanupOnce.Do(func() {
			for i := len(cleanupFns) - 1; i >= 0; i-- {
				cleanupFns[i]()
			}
		})
	}
	failed := true
	defer func() {
		if failed {
			runCleanup()
		}
	}()

	var mc *materializedCred
	user := tc.user
	if spec.Config.CredentialID != "" {
		if m.creds == nil {
			return nil, errors.New("envexec: credentialId configured but credential resolver is unavailable")
		}
		cred, err := m.creds.ResolveEnvCredential(spec.Config.CredentialID, spec.WorkspaceID, tc.host, caller)
		if err != nil {
			return nil, fmt.Errorf("envexec: resolve credential: %w", err)
		}
		if user == "" && cred.Username != "" {
			if err := config.ValidateEnvIdentifier("user", cred.Username); err != nil {
				return nil, fmt.Errorf("envexec: credential username: %w", err)
			}
			user = cred.Username
		}
		mc, err = MaterializeCredential(m.stateDir, cred)
		if err != nil {
			return nil, err
		}
		cleanupFns = append(cleanupFns, mc.Cleanup)
	}

	knownHostsPath := m.defaultKnownHostsPath(tc.knownHostsPath)
	if tc.knownHostsPath != "" {
		validatedKH, err := validateKnownHostsPath(spec.RepoRoot, tc.knownHostsPath)
		if err != nil {
			return nil, fmt.Errorf("envexec: %w", err)
		}
		knownHostsPath = validatedKH
	}
	if strings.ContainsRune(knownHostsPath, '"') || strings.ContainsAny(knownHostsPath, "\r\n\x00") {
		return nil, errors.New("envexec: knownHostsPath contains forbidden characters")
	}
	strictChecking := "accept-new"
	switch tc.hostKeyPolicy {
	case "", config.HostKeyAcceptNew:
		strictChecking = "accept-new"
	case config.HostKeyStrict:
		strictChecking = "yes"
	case config.HostKeyPinned:
		strictChecking = "yes"
		pinDir := ""
		if mc != nil {
			pinDir = mc.dir
		} else {
			pinDir, err = createTempEnvDir(m.stateDir)
			if err != nil {
				return nil, err
			}
			cleanupFns = append(cleanupFns, func() { ZeroAndRemoveAll(pinDir) })
		}
		pinnedPath, err := m.pinHostKey(ctx, tc.host, tc.port, tc.hostFingerprint, pinDir)
		if err != nil {
			return nil, ScrubError(err, mc.Secrets())
		}
		if strings.ContainsRune(pinnedPath, '"') || strings.ContainsAny(pinnedPath, "\r\n\x00") {
			return nil, errors.New("envexec: pinned knownHostsPath contains forbidden characters")
		}
		knownHostsPath = pinnedPath
	default:
		return nil, fmt.Errorf("envexec: unsupported hostKeyPolicy %q", tc.hostKeyPolicy)
	}

	args := make([]string, 0, 32)
	if tc.interactive {
		args = append(args, "-t")
	} else {
		args = append(args, "-T")
	}

	// Always isolate from ambient ~/.ssh/config so ControlMaster sockets, ProxyCommand,
	// or PermitLocalCommand cannot bypass pinned/strict host-key verification.
	args = append(args,
		"-F", "/dev/null",
		"-o", "ControlMaster=no",
		"-o", "ControlPath=none",
		"-o", "PermitLocalCommand=no",
		"-o", "ForwardAgent=no",
		"-o", "ForwardX11=no",
		"-o", "IdentitiesOnly=yes",
		"-o", "ConnectTimeout=15",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
		"-o", "GlobalKnownHostsFile=/dev/null",
		"-o", fmt.Sprintf(`UserKnownHostsFile="%s"`, knownHostsPath),
		"-o", "StrictHostKeyChecking="+strictChecking,
	)

	// OpenSSH treats ClearAllForwardings=yes as disabling -R flags on the same command line.
	// Use ClearAllForwardings=yes whenever no MCP forwards are requested; when MCP forwards are
	// explicitly enabled, rely on -F /dev/null + ClearAllForwardings=no + strict 127.0.0.1 bindings.
	if len(tc.mcpPorts) == 0 {
		args = append(args, "-o", "ClearAllForwardings=yes")
	} else {
		args = append(args, "-o", "ClearAllForwardings=no")
		for _, port := range tc.mcpPorts {
			spec := fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", port, port)
			args = append(args, "-R", spec)
		}
	}

	if tc.port > 0 {
		args = append(args, "-p", strconv.Itoa(tc.port))
	}

	var askPassEnv []string
	if mc != nil {
		switch mc.kind {
		case vault.KindSSHKey:
			args = append(args, "-i", mc.keyPath)
			if mc.askPassPath != "" {
				askPassEnv = mc.AskPassEnv()
			} else {
				args = append(args, "-o", "BatchMode=yes")
			}
		case vault.KindPassword:
			args = append(args,
				"-o", "PubkeyAuthentication=no",
				"-o", "PreferredAuthentications=password,keyboard-interactive",
			)
			askPassEnv = mc.AskPassEnv()
		}
	} else {
		args = append(args, "-o", "BatchMode=yes")
	}

	dest := tc.host
	if user != "" {
		dest = user + "@" + tc.host
	}
	args = append(args, "--", dest)

	hostEnv := acp.SanitizedEnviron()
	if mc != nil {
		// Never touch the host's ambient SSH agent when a workspace Vault credential is bound.
		agentIsolation := []string{"SSH_AUTH_SOCK=", "SSH_AGENT_PID="}
		askPassEnv = append(append([]string(nil), agentIsolation...), askPassEnv...)
		hostEnv = append(StripEnvKeys(hostEnv, "SSH_AUTH_SOCK", "SSH_AGENT_PID", "SSH_ASKPASS", "SSH_ASKPASS_REQUIRE", "DISPLAY"), askPassEnv...)
	} else if len(askPassEnv) > 0 {
		hostEnv = append(StripEnvKeys(hostEnv, "SSH_ASKPASS", "SSH_ASKPASS_REQUIRE", "DISPLAY"), askPassEnv...)
	}

	displayParts := []string{"ssh"}
	if tc.interactive {
		displayParts = append(displayParts, "-t")
	}
	if tc.port > 0 {
		displayParts = append(displayParts, "-p", strconv.Itoa(tc.port))
	}
	displayParts = append(displayParts, dest)

	failed = false
	return &preparedSSH{
		sshBin:     sshBin,
		args:       args,
		env:        hostEnv,
		askPassEnv: askPassEnv,
		displayCmd: strings.Join(displayParts, " "),
		secrets:    mc.Secrets(),
		cleanup:    runCleanup,
	}, nil
}

func (m *Manager) pinHostKey(ctx context.Context, host string, port int, expectedFingerprint, dir string) (string, error) {
	if port <= 0 {
		port = 22
	}
	keyscanBin, err := m.runner.LookPath("ssh-keyscan")
	if err != nil {
		return "", fmt.Errorf("envexec: ssh-keyscan not found (required for pinned hostKeyPolicy): %w", err)
	}
	sctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	scanArgs := []string{"-T", "10", "-p", strconv.Itoa(port), "--", host}
	res, err := m.runner.Run(sctx, keyscanBin, scanArgs, "", acp.SanitizedEnviron(), defaultExecMaxOutput)
	if err != nil && strings.TrimSpace(res.Stdout) == "" {
		return "", fmt.Errorf("envexec: ssh-keyscan failed for %s:%d: %w", host, port, err)
	}
	matched, seen, err := MatchPinnedHostKeyLines(res.Stdout, expectedFingerprint)
	if err != nil {
		return "", err
	}
	if len(matched) == 0 {
		return "", fmt.Errorf("envexec: host key fingerprint mismatch for %s:%d (expected %s, saw %v)", host, port, expectedFingerprint, seen)
	}
	pinnedPath := filepath.Join(dir, "pinned_known_hosts")
	content := strings.Join(matched, "\n") + "\n"
	if err := os.WriteFile(pinnedPath, []byte(content), 0o600); err != nil {
		return "", fmt.Errorf("envexec: write pinned known_hosts: %w", err)
	}
	return pinnedPath, nil
}

func (m *Manager) sshStatus(spec WorkspaceSpec, mounts []config.MountSpec) Status {
	cfg := spec.Config
	target := normalizedTarget(cfg.Target)
	st := Status{
		WorkspaceID:     spec.WorkspaceID,
		RepoRoot:        spec.RepoRoot,
		Target:          target,
		State:           StateUnknown,
		Summary:         sshSummary(target, cfg.Host, cfg.User),
		HostOS:          m.hostOS,
		SupportedOnHost: true,
		GuestWorkDir:    cfg.WorkDir,
		VMName:          cfg.VMName,
		Host:            cfg.Host,
		User:            cfg.User,
		Port:            cfg.Port,
		CredentialID:    cfg.CredentialID,
		CredentialBound: cfg.CredentialID != "",
		HostKeyPolicy:   effectiveHostKeyPolicy(cfg.HostKeyPolicy),
		ForwardMCP:      cfg.ForwardMCP != nil && *cfg.ForwardMCP,
		Mounts:          mounts,
		CheckedAt:       nowRFC3339(),
	}
	m.applyStatusMetadata(spec, &st)
	if cfg.RemoteDaemonAddr != "" {
		st.Summary = fmt.Sprintf("Daemon (%s)", cfg.RemoteDaemonAddr)
		st.CanAttach = false
		return st
	}
	if !m.sshHostAvailable() {
		st.State = StateUnavailable
		st.Error = "ssh binary not found on PATH"
		return st
	}
	if cfg.Host == "" {
		st.State = StateError
		st.Error = fmt.Sprintf("environment.host is required for %s target", target)
		return st
	}
	st.CanAttach = true
	return st
}

func sshSummary(target, host, user string) string {
	label := "SSH"
	if target == config.EnvVM {
		label = "VM"
	}
	if host == "" {
		return label
	}
	if user != "" {
		return fmt.Sprintf("%s (%s@%s)", label, user, host)
	}
	return fmt.Sprintf("%s (%s)", label, host)
}

func (m *Manager) sshExec(ctx context.Context, spec WorkspaceSpec, req ExecRequest) (ExecResult, error) {
	tc, err := m.sshTargetFromSpec(ctx, spec, nil, false)
	if err != nil {
		return ExecResult{ExitCode: -1}, err
	}
	ps, err := m.prepareSSH(ctx, spec, tc, "envexec.exec")
	if err != nil {
		return ExecResult{ExitCode: -1}, err
	}
	defer ps.cleanup()

	guestDir := req.GuestDir
	if guestDir == "" {
		guestDir = spec.Config.WorkDir
	}
	if err := ValidateBrowsePath(guestDir); err != nil {
		return ExecResult{ExitCode: -1}, fmt.Errorf("envexec: %w", err)
	}
	guestEnv, err := BuildGuestEnv(spec.Config.EnvAllowlist, acp.SanitizedEnviron(), nil, req.Env)
	if err != nil {
		return ExecResult{ExitCode: -1}, err
	}
	body := BuildGuestExecBody(req.Command, req.Args)
	script := BuildGuestShellScript(guestDir, guestEnv, body)
	remoteCmd := "sh -c " + PosixQuote(script)

	args := append(append([]string(nil), ps.args...), remoteCmd)
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultExecTimeout
	}
	maxOut := req.MaxOutput
	if maxOut <= 0 {
		maxOut = defaultExecMaxOutput
	}
	ectx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := m.runner.Run(ectx, ps.sshBin, args, "", ps.env, maxOut)
	res.Stdout = ScrubText(res.Stdout, ps.secrets)
	res.Stderr = ScrubText(res.Stderr, ps.secrets)
	return res, ScrubError(err, ps.secrets)
}

func (m *Manager) sshExecScript(ctx context.Context, spec WorkspaceSpec, guestDir, body string, env []string, timeout time.Duration, maxOutput int) (ExecResult, error) {
	return m.sshExec(ctx, spec, ExecRequest{
		Command:   "sh",
		Args:      []string{"-c", body},
		GuestDir:  guestDir,
		Env:       env,
		Timeout:   timeout,
		MaxOutput: maxOutput,
	})
}

func (m *Manager) sshPrepareACPLaunch(ctx context.Context, spec WorkspaceSpec, agent acp.AgentConfig, hostCwd string, mcpPorts []int, vaultShellEnv []string) (LaunchSpec, error) {
	effectivePorts := mcpPorts
	withholdSandboxMCP := m.shouldWithholdGuestSandboxMCP(spec)
	if withholdSandboxMCP {
		effectivePorts = nil
	}
	tc, err := m.sshTargetFromSpec(ctx, spec, effectivePorts, false)
	if err != nil {
		return LaunchSpec{}, err
	}
	ps, err := m.prepareSSH(ctx, spec, tc, "envexec.acp")
	if err != nil {
		return LaunchSpec{}, err
	}

	guestWorkDir := spec.Config.WorkDir
	guestEnv, err := BuildGuestEnv(spec.Config.EnvAllowlist, acp.SanitizedEnviron(), vaultShellEnv, agent.Env)
	if err != nil {
		ps.cleanup()
		return LaunchSpec{}, err
	}
	body, helperUsed, sbMode, sbBackend, err := m.maybeWrapGuestAgentWithHelper(ctx, spec, agent, guestWorkDir, guestEnv)
	if err != nil {
		ps.cleanup()
		return LaunchSpec{}, err
	}
	script := BuildGuestShellScript(guestWorkDir, guestEnv, body)
	remoteCmd := "sh -c " + PosixQuote(script)

	args := append(append([]string(nil), ps.args...), remoteCmd)

	wrapped := agent
	wrapped.Command = ps.sshBin
	wrapped.Args = args
	wrapped.Alternates = nil
	wrapped.Env = ps.askPassEnv
	wrapped.OnCleanup = ps.cleanup

	summary := sshSummary(tc.target, tc.host, tc.user)
	if tc.isTart {
		summary = tartSummary(spec.Config.VMName)
	}
	mcpForwarded := tc.forwardMCP && len(tc.mcpPorts) > 0
	mcpNotice := ""
	if !tc.forwardMCP {
		mcpNotice = fmt.Sprintf("MCP forwarding is disabled for %s; host localhost MCP servers are not tunneled into the guest.", summary)
	} else if helperUsed && withholdSandboxMCP {
		netMode := effectiveSandboxNetwork(spec.Config)
		mcpForwarded = false
		mcpNotice = fmt.Sprintf("MCP forwarding is disabled for %s under sandbox network policy %q; host localhost MCP servers are unreachable.", summary, netMode)
	} else if len(tc.mcpPorts) == 0 && len(mcpPorts) == 0 {
		mcpForwarded = true // forwarding enabled, no ports needed
	}
	return LaunchSpec{
		AgentConfig:    wrapped,
		HostDir:        hostCwd,
		GuestWorkDir:   guestWorkDir,
		EnvTarget:      tc.target,
		EnvSummary:     summary,
		MCPForwarded:   mcpForwarded,
		MCPNotice:      mcpNotice,
		SandboxMode:    sbMode,
		SandboxBackend: sbBackend,
		HelperUsed:     helperUsed,
	}, nil
}

func (m *Manager) sshAttachCommand(ctx context.Context, spec WorkspaceSpec) (AttachCommand, error) {
	tc, err := m.sshTargetFromSpec(ctx, spec, nil, true)
	if err != nil {
		return AttachCommand{}, err
	}
	ps, err := m.prepareSSH(ctx, spec, tc, "envexec.attach")
	if err != nil {
		return AttachCommand{}, err
	}
	args := append([]string(nil), ps.args...)
	display := ps.displayCmd
	if spec.Config.WorkDir != "" {
		if err := config.ValidateGuestWorkDir(spec.Config.WorkDir); err != nil {
			ps.cleanup()
			return AttachCommand{}, fmt.Errorf("envexec: %w", err)
		}
		remoteCmd := "cd " + PosixQuote(spec.Config.WorkDir) + " && exec \"${SHELL:-/bin/sh}\" -l"
		args = append(args, remoteCmd)
		display += " (cd " + spec.Config.WorkDir + ")"
	}
	return AttachCommand{
		Command:    ps.sshBin,
		Args:       args,
		Env:        append([]string(nil), ps.askPassEnv...),
		DisplayCmd: display,
		Cleanup:    ps.cleanup,
	}, nil
}
