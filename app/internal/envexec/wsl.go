package envexec

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"

	"apex/app/internal/acp"
	"apex/internal/config"
)

// DecodeUTF16LE decodes UTF-16LE bytes (as emitted by wsl.exe --list --verbose) into a UTF-8 string.
// Handles optional 0xFF 0xFE BOM, NUL-interleaved ASCII without BOM, and passes plain UTF-8 through unchanged.
func DecodeUTF16LE(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	hasBOM := len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE
	if !hasBOM && !bytes.ContainsRune(raw, 0) {
		return string(raw)
	}
	data := raw
	if hasBOM {
		data = data[2:]
	}
	if len(data)%2 != 0 {
		data = data[:len(data)-1]
	}
	if len(data) == 0 {
		return ""
	}
	u16 := make([]uint16, len(data)/2)
	for i := range u16 {
		u16[i] = binary.LittleEndian.Uint16(data[2*i : 2*i+2])
	}
	return string(utf16.Decode(u16))
}

// ParseWSLListVerbose parses the decoded text output of `wsl.exe --list --verbose`.
func ParseWSLListVerbose(output string) []WSLDistroInfo {
	out := []WSLDistroInfo{}
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	for _, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		isDefault := false
		if strings.HasPrefix(trimmed, "*") {
			isDefault = true
			trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "*"))
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 3 {
			continue
		}
		// Skip header line ("NAME STATE VERSION" or localized equivalent where version is non-numeric).
		version := fields[len(fields)-1]
		if !isAllDigits(version) {
			continue
		}
		state := fields[len(fields)-2]
		name := strings.Join(fields[:len(fields)-2], " ")
		if name == "" {
			continue
		}
		out = append(out, WSLDistroInfo{
			Name:    name,
			State:   state,
			Version: version,
			Default: isDefault,
		})
	}
	return out
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (m *Manager) discoverWSL(ctx context.Context) (bool, []WSLDistroInfo) {
	if m.hostOS != "windows" {
		return false, []WSLDistroInfo{}
	}
	wslBin, err := m.runner.LookPath("wsl.exe")
	if err != nil {
		return false, []WSLDistroInfo{}
	}
	dctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	res, err := m.runner.Run(dctx, wslBin, []string{"--list", "--verbose"}, "", SanitizedWSLEnv(), defaultExecMaxOutput)
	if err != nil && res.Stdout == "" {
		return true, []WSLDistroInfo{}
	}
	decoded := DecodeUTF16LE([]byte(res.Stdout))
	return true, ParseWSLListVerbose(decoded)
}

func wslForwardMCP(cfg config.EnvironmentConfig) bool {
	if cfg.ForwardMCP != nil {
		return *cfg.ForwardMCP
	}
	return true // WSL2 mirrors host loopback by default
}

func (m *Manager) wslStatus(ctx context.Context, spec WorkspaceSpec, mounts []config.MountSpec) Status {
	cfg := spec.Config
	st := Status{
		WorkspaceID:     spec.WorkspaceID,
		RepoRoot:        spec.RepoRoot,
		Target:          config.EnvWSL,
		State:           StateUnavailable,
		Summary:         wslSummary(cfg.Distro),
		HostOS:          m.hostOS,
		SupportedOnHost: m.hostOS == "windows",
		GuestWorkDir:    cfg.WorkDir,
		Distro:          cfg.Distro,
		User:            cfg.User,
		ForwardMCP:      wslForwardMCP(cfg),
		Mounts:          mounts,
		CheckedAt:       nowRFC3339(),
	}
	m.applyStatusMetadata(spec, &st)
	if m.hostOS != "windows" {
		st.Error = "WSL environments require a Windows host"
		return st
	}
	avail, distros := m.discoverWSL(ctx)
	if !avail {
		st.Error = "wsl.exe not found on PATH"
		return st
	}
	var match *WSLDistroInfo
	for i := range distros {
		if cfg.Distro != "" {
			if strings.EqualFold(distros[i].Name, cfg.Distro) {
				match = &distros[i]
				break
			}
		} else if distros[i].Default {
			match = &distros[i]
			break
		}
	}
	if match == nil {
		if cfg.Distro != "" {
			st.State = StateError
			st.Error = fmt.Sprintf("WSL distro %q not found", cfg.Distro)
		} else {
			st.State = StateUnavailable
			st.Error = "no default WSL distro installed"
		}
		return st
	}
	st.Distro = match.Name
	st.Summary = wslSummary(match.Name)
	st.Detail = fmt.Sprintf("WSL%s", match.Version)
	st.CanAttach = true
	if strings.EqualFold(match.State, "running") {
		st.State = StateRunning
		st.CanStop = true
	} else {
		st.State = StateStopped
		st.CanStart = true
	}
	return st
}

func wslSummary(distro string) string {
	if distro == "" {
		return "WSL"
	}
	return "WSL (" + distro + ")"
}

func (m *Manager) wslExec(ctx context.Context, spec WorkspaceSpec, req ExecRequest) (ExecResult, error) {
	if m.hostOS != "windows" {
		return ExecResult{ExitCode: -1}, errors.New("envexec: WSL requires a Windows host")
	}
	distro := spec.Config.Distro
	if distro != "" {
		if err := config.ValidateEnvIdentifier("distro", distro); err != nil {
			return ExecResult{ExitCode: -1}, fmt.Errorf("envexec: %w", err)
		}
	}
	guestDir := req.GuestDir
	if guestDir == "" {
		guestDir = spec.Config.WorkDir
	}
	if err := ValidateBrowsePath(guestDir); err != nil {
		return ExecResult{ExitCode: -1}, fmt.Errorf("envexec: %w", err)
	}
	wslBin, err := m.runner.LookPath("wsl.exe")
	if err != nil {
		return ExecResult{ExitCode: -1}, fmt.Errorf("envexec: wsl.exe not found: %w", err)
	}

	guestEnv, err := BuildGuestEnv(spec.Config.EnvAllowlist, acp.SanitizedEnviron(), nil, req.Env)
	if err != nil {
		return ExecResult{ExitCode: -1}, err
	}
	body := BuildGuestExecBody(req.Command, req.Args)
	script := BuildGuestShellScript(guestDir, guestEnv, body)

	args := make([]string, 0, 10)
	if distro != "" {
		args = append(args, "-d", distro)
	}
	if spec.Config.User != "" {
		args = append(args, "-u", spec.Config.User)
	}
	if guestDir != "" {
		args = append(args, "--cd", guestDir)
	}
	args = append(args, "--", "sh", "-c", script)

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
	return m.runner.Run(ectx, wslBin, args, "", SanitizedWSLEnv(), maxOut)
}

func (m *Manager) wslExecScript(ctx context.Context, spec WorkspaceSpec, guestDir, body string, env []string, timeout time.Duration, maxOutput int) (ExecResult, error) {
	return m.wslExec(ctx, spec, ExecRequest{
		Command:   "sh",
		Args:      []string{"-c", body},
		GuestDir:  guestDir,
		Env:       env,
		Timeout:   timeout,
		MaxOutput: maxOutput,
	})
}

func (m *Manager) wslStart(ctx context.Context, spec WorkspaceSpec, mounts []config.MountSpec) (Status, error) {
	if m.hostOS != "windows" {
		return m.wslStatus(ctx, spec, mounts), errors.New("envexec: WSL requires a Windows host")
	}
	wslBin, err := m.runner.LookPath("wsl.exe")
	if err != nil {
		return m.wslStatus(ctx, spec, mounts), fmt.Errorf("envexec: wsl.exe not found: %w", err)
	}
	args := []string{}
	if spec.Config.Distro != "" {
		args = append(args, "-d", spec.Config.Distro)
	}
	args = append(args, "--", "true")
	sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if res, err := m.runner.Run(sctx, wslBin, args, "", SanitizedWSLEnv(), 8192); err != nil {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = err.Error()
		}
		st := m.wslStatus(ctx, spec, mounts)
		st.State = StateError
		st.Error = msg
		return st, fmt.Errorf("envexec: start WSL distro: %s", msg)
	}
	return m.wslStatus(ctx, spec, mounts), nil
}

func (m *Manager) wslStop(ctx context.Context, spec WorkspaceSpec, mounts []config.MountSpec) (Status, error) {
	if m.hostOS != "windows" {
		return m.wslStatus(ctx, spec, mounts), errors.New("envexec: WSL requires a Windows host")
	}
	distro := spec.Config.Distro
	if distro == "" {
		st := m.wslStatus(ctx, spec, mounts)
		distro = st.Distro
	}
	if distro == "" {
		return m.wslStatus(ctx, spec, mounts), errors.New("envexec: cannot determine WSL distro to terminate")
	}
	if err := config.ValidateEnvIdentifier("distro", distro); err != nil {
		return m.wslStatus(ctx, spec, mounts), fmt.Errorf("envexec: %w", err)
	}
	wslBin, err := m.runner.LookPath("wsl.exe")
	if err != nil {
		return m.wslStatus(ctx, spec, mounts), fmt.Errorf("envexec: wsl.exe not found: %w", err)
	}
	// Always use --terminate <distro>, NEVER --shutdown.
	sctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if res, err := m.runner.Run(sctx, wslBin, []string{"--terminate", distro}, "", SanitizedWSLEnv(), 8192); err != nil {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = err.Error()
		}
		st := m.wslStatus(ctx, spec, mounts)
		st.State = StateError
		st.Error = msg
		return st, fmt.Errorf("envexec: terminate WSL distro %q: %s", distro, msg)
	}
	return m.wslStatus(ctx, spec, mounts), nil
}

func (m *Manager) wslPrepareACPLaunch(ctx context.Context, spec WorkspaceSpec, mounts []config.MountSpec, agent acp.AgentConfig, hostCwd string, vaultShellEnv []string) (LaunchSpec, error) {
	if m.hostOS != "windows" {
		return LaunchSpec{}, errors.New("envexec: WSL requires a Windows host")
	}
	wslBin, err := m.runner.LookPath("wsl.exe")
	if err != nil {
		return LaunchSpec{}, fmt.Errorf("envexec: wsl.exe not found: %w", err)
	}
	guestWorkDir := spec.Config.WorkDir
	if guestWorkDir == "" && hostCwd != "" {
		if mapped, ok := MapHostToGuest(spec, mounts, hostCwd); ok {
			guestWorkDir = mapped
		}
	}
	if err := config.ValidateGuestWorkDir(guestWorkDir); err != nil {
		return LaunchSpec{}, fmt.Errorf("envexec: %w", err)
	}
	guestEnv, err := BuildGuestEnv(spec.Config.EnvAllowlist, acp.SanitizedEnviron(), vaultShellEnv, agent.Env)
	if err != nil {
		return LaunchSpec{}, err
	}
	body, helperUsed, sbMode, sbBackend, err := m.maybeWrapGuestAgentWithHelper(ctx, spec, agent, guestWorkDir, guestEnv)
	if err != nil {
		return LaunchSpec{}, err
	}
	script := BuildGuestShellScript(guestWorkDir, guestEnv, body)

	args := make([]string, 0, 10)
	if spec.Config.Distro != "" {
		args = append(args, "-d", spec.Config.Distro)
	}
	if spec.Config.User != "" {
		args = append(args, "-u", spec.Config.User)
	}
	if guestWorkDir != "" {
		args = append(args, "--cd", guestWorkDir)
	}
	args = append(args, "--", "sh", "-c", script)

	wrapped := agent
	wrapped.Command = wslBin
	wrapped.Args = args
	wrapped.Alternates = nil
	// Explicitly clear WSLENV and ambient SSH agent vars; acp.Start merges agent.Env on top of SanitizedEnviron.
	wrapped.Env = []string{"WSLENV=", "SSH_AUTH_SOCK=", "SSH_AGENT_PID="}

	fwd := wslForwardMCP(spec.Config)
	notice := ""
	if !fwd {
		notice = "MCP forwarding is disabled for this WSL environment."
	} else if helperUsed {
		netMode := effectiveSandboxNetwork(spec.Config)
		if netMode == config.NetworkDeny || netMode == config.NetworkLoopback {
			fwd = false
			notice = fmt.Sprintf("MCP forwarding is disabled under WSL sandbox network policy %q; host localhost MCP servers are unreachable.", netMode)
		}
	}
	return LaunchSpec{
		AgentConfig:    wrapped,
		HostDir:        hostCwd,
		GuestWorkDir:   guestWorkDir,
		EnvTarget:      config.EnvWSL,
		EnvSummary:     wslSummary(spec.Config.Distro),
		MCPForwarded:   fwd,
		MCPNotice:      notice,
		SandboxMode:    sbMode,
		SandboxBackend: sbBackend,
		HelperUsed:     helperUsed,
	}, nil
}

func (m *Manager) wslAttachCommand(spec WorkspaceSpec) (AttachCommand, error) {
	if m.hostOS != "windows" {
		return AttachCommand{}, errors.New("envexec: WSL requires a Windows host")
	}
	wslBin, err := m.runner.LookPath("wsl.exe")
	if err != nil {
		return AttachCommand{}, fmt.Errorf("envexec: wsl.exe not found: %w", err)
	}
	args := []string{}
	display := []string{"wsl.exe"}
	if spec.Config.Distro != "" {
		args = append(args, "-d", spec.Config.Distro)
		display = append(display, "-d", spec.Config.Distro)
	}
	if spec.Config.User != "" {
		args = append(args, "-u", spec.Config.User)
		display = append(display, "-u", spec.Config.User)
	}
	if spec.Config.WorkDir != "" {
		args = append(args, "--cd", spec.Config.WorkDir)
		display = append(display, "--cd", spec.Config.WorkDir)
	}
	return AttachCommand{
		Command:    wslBin,
		Args:       args,
		Env:        []string{"WSLENV=", "SSH_AUTH_SOCK=", "SSH_AGENT_PID="},
		DisplayCmd: strings.Join(display, " "),
	}, nil
}
