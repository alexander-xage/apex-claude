package envexec

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"apex/app/internal/acp"
	"apex/internal/config"
	"apex/internal/remoteproto"
	"apex/internal/sandbox"
)

const (
	defaultRemoteHelperRelPath = ".local/share/apex-remote/bin/apex-remote"
	defaultRemoteHelperDisplay = "$HOME/.local/share/apex-remote/bin/apex-remote"
)

type remoteVersionInfo struct {
	Version         string                `json:"version"`
	ProtocolVersion int                   `json:"protocolVersion"`
	OS              string                `json:"os"`
	Arch            string                `json:"arch"`
	SHA256          string                `json:"sha256"`
	SandboxCaps     *sandbox.Capabilities `json:"sandboxCaps,omitempty"`
}

type cachedHelperInfo struct {
	Installed       bool
	Version         string
	Path            string
	ProtocolVersion int
	SHA256          string
	SandboxCaps     *sandbox.Capabilities
}

func helperShellAssign(helperPath string) string {
	if strings.TrimSpace(helperPath) == "" {
		return `hp="$HOME/` + defaultRemoteHelperRelPath + `"`
	}
	return "hp=" + PosixQuote(helperPath)
}

func helperDisplayPath(helperPath string) string {
	if strings.TrimSpace(helperPath) == "" {
		return defaultRemoteHelperDisplay
	}
	return helperPath
}

func normalizeGuestOS(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "linux":
		return "linux"
	case "darwin", "macos":
		return "darwin"
	default:
		s := strings.ToLower(strings.TrimSpace(raw))
		if strings.HasPrefix(s, "linux") {
			return "linux"
		}
		if strings.HasPrefix(s, "darwin") {
			return "darwin"
		}
		return s
	}
}

func normalizeGuestArch(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func (m *Manager) setCachedHelper(key string, info cachedHelperInfo) {
	m.mu.Lock()
	m.helpers[key] = info
	m.mu.Unlock()
}

func (m *Manager) getCachedHelper(key string) (cachedHelperInfo, bool) {
	m.mu.RLock()
	info, ok := m.helpers[key]
	m.mu.RUnlock()
	return info, ok
}

func (m *Manager) applyStatusMetadata(spec WorkspaceSpec, st *Status) {
	st.HelperMode = effectiveHelperMode(spec.Config)
	if spec.Config.Sandbox != nil && spec.Config.Sandbox.Mode != "" {
		st.SandboxMode = spec.Config.Sandbox.Mode
		st.SandboxNetwork = effectiveSandboxNetwork(spec.Config)
	}
	if spec.Config.HelperPath != "" {
		st.HelperPath = spec.Config.HelperPath
	}
	if info, ok := m.getCachedHelper(workspaceKey(spec)); ok {
		st.HelperInstalled = info.Installed
		if info.Version != "" {
			st.HelperVersion = info.Version
		}
		if info.Path != "" {
			st.HelperPath = info.Path
		}
		if info.SandboxCaps != nil && st.SandboxBackend == "" && isSandboxActive(spec.Config) {
			st.SandboxBackend = info.SandboxCaps.Backend
		}
	}
}

func parseRemoteVersionJSON(raw string) (remoteVersionInfo, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return remoteVersionInfo{}, false
	}
	var vi remoteVersionInfo
	if err := json.Unmarshal([]byte(trimmed), &vi); err != nil {
		return remoteVersionInfo{}, false
	}
	if vi.Version == "" && vi.ProtocolVersion == 0 {
		return remoteVersionInfo{}, false
	}
	return vi, true
}

func (m *Manager) execGuestScriptWithStdin(ctx context.Context, spec WorkspaceSpec, guestDir, body string, env []string, stdin io.Reader, timeout time.Duration, maxOutput int) (ExecResult, error) {
	sr, ok := m.runner.(StdinRunner)
	if !ok {
		return ExecResult{ExitCode: -1}, errors.New("envexec: command runner does not support stdin streaming")
	}
	target := normalizedTarget(spec.Config.Target)
	switch target {
	case config.EnvWSL:
		if m.hostOS != "windows" {
			return ExecResult{ExitCode: -1}, errors.New("envexec: WSL requires a Windows host")
		}
		if spec.Config.Distro != "" {
			if err := config.ValidateEnvIdentifier("distro", spec.Config.Distro); err != nil {
				return ExecResult{ExitCode: -1}, fmt.Errorf("envexec: %w", err)
			}
		}
		wslBin, err := m.runner.LookPath("wsl.exe")
		if err != nil {
			return ExecResult{ExitCode: -1}, fmt.Errorf("envexec: wsl.exe not found: %w", err)
		}
		guestEnv, err := BuildGuestEnv(spec.Config.EnvAllowlist, acp.SanitizedEnviron(), nil, env)
		if err != nil {
			return ExecResult{ExitCode: -1}, err
		}
		script := BuildGuestShellScript(guestDir, guestEnv, body)
		args := make([]string, 0, 10)
		if spec.Config.Distro != "" {
			args = append(args, "-d", spec.Config.Distro)
		}
		if spec.Config.User != "" {
			args = append(args, "-u", spec.Config.User)
		}
		args = append(args, "--", "sh", "-c", script)
		ectx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return sr.RunWithStdin(ectx, wslBin, args, "", SanitizedWSLEnv(), stdin, maxOutput)
	case config.EnvTart, config.EnvVM, config.EnvRemote:
		tc, err := m.sshTargetFromSpec(ctx, spec, nil, false)
		if err != nil {
			return ExecResult{ExitCode: -1}, err
		}
		ps, err := m.prepareSSH(ctx, spec, tc, "envexec.bootstrap")
		if err != nil {
			return ExecResult{ExitCode: -1}, err
		}
		defer ps.cleanup()
		guestEnv, err := BuildGuestEnv(spec.Config.EnvAllowlist, acp.SanitizedEnviron(), nil, env)
		if err != nil {
			return ExecResult{ExitCode: -1}, err
		}
		script := BuildGuestShellScript(guestDir, guestEnv, body)
		args := append(append([]string(nil), ps.args...), "sh -c "+PosixQuote(script))
		ectx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		res, runErr := sr.RunWithStdin(ectx, ps.sshBin, args, "", ps.env, stdin, maxOutput)
		res.Stdout = ScrubText(res.Stdout, ps.secrets)
		res.Stderr = ScrubText(res.Stderr, ps.secrets)
		return res, ScrubError(runErr, ps.secrets)
	default:
		return ExecResult{ExitCode: -1}, fmt.Errorf("envexec: stdin exec unsupported for target %q", target)
	}
}

func (m *Manager) probeGuestHelper(ctx context.Context, spec WorkspaceSpec, helperPath string) (cachedHelperInfo, error) {
	script := helperShellAssign(helperPath) + "\n" +
		`if [ -x "$hp" ]; then` + "\n" +
		`  printf 'HPATH:%s\n' "$hp"` + "\n" +
		`  hv=$("$hp" version --json 2>/dev/null || true)` + "\n" +
		`  if [ -n "$hv" ]; then printf 'HVER:%s\n' "$hv"; fi` + "\n" +
		`fi`
	res, err := m.execGuestScript(ctx, spec, "", script, nil, 15*time.Second, 16384)
	if err != nil && strings.TrimSpace(res.Stdout) == "" {
		return cachedHelperInfo{}, err
	}
	var info cachedHelperInfo
	for _, line := range strings.Split(strings.ReplaceAll(res.Stdout, "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "HPATH:"):
			info.Path = strings.TrimSpace(strings.TrimPrefix(line, "HPATH:"))
			info.Installed = info.Path != ""
		case strings.HasPrefix(line, "HVER:"):
			if vi, ok := parseRemoteVersionJSON(strings.TrimPrefix(line, "HVER:")); ok {
				info.Version = vi.Version
				info.ProtocolVersion = vi.ProtocolVersion
				info.SHA256 = vi.SHA256
				info.SandboxCaps = vi.SandboxCaps
				info.Installed = true
			}
		}
	}
	if info.Installed {
		m.setCachedHelper(workspaceKey(spec), info)
	}
	return info, nil
}

// SandboxCapabilities returns OS sandbox capabilities for the workspace environment.
// For local workspaces, it inspects the host directly; for remote/VM/WSL workspaces, it queries
// the installed apex-remote helper or falls back to probing guest bwrap/sandbox-exec binaries.
func (m *Manager) SandboxCapabilities(ctx context.Context, spec WorkspaceSpec) (sandbox.Capabilities, error) {
	if _, err := ValidateSpec(spec); err != nil {
		return sandbox.Capabilities{}, err
	}
	target := normalizedTarget(spec.Config.Target)
	if target == config.EnvLocal {
		return sandbox.DetectCapabilitiesFor(m.hostOS, runtime.GOARCH, m.runner.LookPath), nil
	}

	if spec.Config.RemoteDaemonAddr != "" {
		client, _, err := m.openHelperClient(ctx, spec)
		if err != nil {
			return sandbox.Capabilities{}, err
		}
		defer client.Close()
		return client.Hello().SandboxCaps, nil
	}

	if effectiveHelperMode(spec.Config) != config.HelperModeOff {
		if info, err := m.probeGuestHelper(ctx, spec, spec.Config.HelperPath); err == nil && info.SandboxCaps != nil {
			return *info.SandboxCaps, nil
		}
	}

	// Fallback: probe guest OS, arch, and sandbox binaries directly over SSH/WSL.
	script := `echo "OS:$(uname -s 2>/dev/null || echo unknown)"
echo "ARCH:$(uname -m 2>/dev/null || echo unknown)"
command -v bwrap >/dev/null 2>&1 && echo "SBX:bwrap" || true
command -v sandbox-exec >/dev/null 2>&1 && echo "SBX:seatbelt" || true`
	res, err := m.execGuestScript(ctx, spec, "", script, nil, 15*time.Second, 8192)
	if err != nil && strings.TrimSpace(res.Stdout) == "" {
		return sandbox.Capabilities{}, fmt.Errorf("envexec: detect guest sandbox capabilities: %w", err)
	}
	guestOS := ""
	guestArch := ""
	bins := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(res.Stdout, "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "OS:"):
			guestOS = normalizeGuestOS(strings.TrimPrefix(line, "OS:"))
		case strings.HasPrefix(line, "ARCH:"):
			guestArch = normalizeGuestArch(strings.TrimPrefix(line, "ARCH:"))
		case line == "SBX:bwrap":
			bins["bwrap"] = "bwrap"
		case line == "SBX:seatbelt":
			bins["sandbox-exec"] = "sandbox-exec"
			bins["/usr/bin/sandbox-exec"] = "/usr/bin/sandbox-exec"
		}
	}
	lookPath := func(name string) (string, error) {
		if p, ok := bins[name]; ok {
			return p, nil
		}
		return "", errors.New("not found: " + name)
	}
	return sandbox.DetectCapabilitiesFor(guestOS, guestArch, lookPath), nil
}

// BootstrapHelper installs (or verifies if already matching SHA-256) the bundled apex-remote helper
// binary for the target workspace environment.
func (m *Manager) BootstrapHelper(ctx context.Context, spec WorkspaceSpec) (HelperBootstrapResult, error) {
	if _, err := ValidateSpec(spec); err != nil {
		return HelperBootstrapResult{}, err
	}
	key := workspaceKey(spec)
	unlock := m.lockWorkspace(key)
	defer unlock()

	target := normalizedTarget(spec.Config.Target)
	if target == config.EnvLocal {
		return m.bootstrapLocalHelper(ctx, spec, key)
	}
	return m.bootstrapGuestHelper(ctx, spec, key, target)
}

func (m *Manager) bootstrapLocalHelper(ctx context.Context, spec WorkspaceSpec, key string) (HelperBootstrapResult, error) {
	bin, protoVer, err := m.findVerifiedBundledHelper(m.hostOS, runtime.GOARCH)
	if err != nil {
		return HelperBootstrapResult{}, err
	}
	if protoVer != 0 && protoVer != remoteproto.ProtocolVersion {
		return HelperBootstrapResult{}, fmt.Errorf("envexec: bundled helper protocol mismatch (got %d, want %d)", protoVer, remoteproto.ProtocolVersion)
	}
	vctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := m.runner.Run(vctx, bin.Path, []string{"version", "--json"}, "", acp.SanitizedEnviron(), 16384)
	if err != nil {
		return HelperBootstrapResult{}, fmt.Errorf("envexec: verify local helper %q: %w", bin.Path, err)
	}
	vi, ok := parseRemoteVersionJSON(res.Stdout)
	if !ok {
		return HelperBootstrapResult{}, fmt.Errorf("envexec: invalid JSON from %q version --json", bin.Path)
	}
	if vi.ProtocolVersion != remoteproto.ProtocolVersion {
		return HelperBootstrapResult{}, fmt.Errorf("envexec: local helper protocol mismatch (got %d, want %d)", vi.ProtocolVersion, remoteproto.ProtocolVersion)
	}

	info := cachedHelperInfo{
		Installed:       true,
		Version:         vi.Version,
		Path:            bin.Path,
		ProtocolVersion: vi.ProtocolVersion,
		SHA256:          bin.SHA256,
		SandboxCaps:     vi.SandboxCaps,
	}
	m.setCachedHelper(key, info)

	st := m.localStatus(spec)
	m.setStatus(key, st)

	return HelperBootstrapResult{
		WorkspaceID:     spec.WorkspaceID,
		Target:          config.EnvLocal,
		HelperPath:      bin.Path,
		OS:              m.hostOS,
		Arch:            runtime.GOARCH,
		Version:         vi.Version,
		ProtocolVersion: vi.ProtocolVersion,
		SHA256:          bin.SHA256,
		Uploaded:        false,
		Verified:        true,
		SandboxCaps:     vi.SandboxCaps,
		Detail:          "local bundled helper verified",
	}, nil
}

func (m *Manager) bootstrapGuestHelper(ctx context.Context, spec WorkspaceSpec, key, target string) (HelperBootstrapResult, error) {
	// 1. Probe guest OS/arch and any existing helper SHA-256 in a single round-trip.
	probeScript := helperShellAssign(spec.Config.HelperPath) + "\n" +
		`echo "OS:$(uname -s 2>/dev/null || echo unknown)"` + "\n" +
		`echo "ARCH:$(uname -m 2>/dev/null || echo unknown)"` + "\n" +
		`printf 'DEST:%s\n' "$hp"` + "\n" +
		`if [ -f "$hp" ]; then` + "\n" +
		`  sha=$(sha256sum "$hp" 2>/dev/null | awk '{print $1}')` + "\n" +
		`  if [ -z "$sha" ]; then sha=$(shasum -a 256 "$hp" 2>/dev/null | awk '{print $1}'); fi` + "\n" +
		`  if [ -n "$sha" ]; then printf 'SHA:%s\n' "$sha"; fi` + "\n" +
		`fi`
	pres, err := m.execGuestScript(ctx, spec, "", probeScript, nil, 15*time.Second, 16384)
	if err != nil && strings.TrimSpace(pres.Stdout) == "" {
		return HelperBootstrapResult{}, fmt.Errorf("envexec: probe guest for helper bootstrap: %w", err)
	}

	var guestOS, guestArch, resolvedDest, existingSHA string
	for _, line := range strings.Split(strings.ReplaceAll(pres.Stdout, "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "OS:"):
			guestOS = normalizeGuestOS(strings.TrimPrefix(line, "OS:"))
		case strings.HasPrefix(line, "ARCH:"):
			guestArch = normalizeGuestArch(strings.TrimPrefix(line, "ARCH:"))
		case strings.HasPrefix(line, "DEST:"):
			resolvedDest = strings.TrimSpace(strings.TrimPrefix(line, "DEST:"))
		case strings.HasPrefix(line, "SHA:"):
			existingSHA = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "SHA:")))
		}
	}
	if guestOS == "" || guestArch == "" {
		return HelperBootstrapResult{}, fmt.Errorf("envexec: could not detect guest OS/arch (os=%q arch=%q)", guestOS, guestArch)
	}
	if resolvedDest == "" {
		resolvedDest = helperDisplayPath(spec.Config.HelperPath)
	}

	// 2. Locate and re-verify matching bundled binary.
	bin, bundleProtoVer, err := m.findVerifiedBundledHelper(guestOS, guestArch)
	if err != nil {
		return HelperBootstrapResult{}, err
	}
	if bundleProtoVer != 0 && bundleProtoVer != remoteproto.ProtocolVersion {
		return HelperBootstrapResult{}, fmt.Errorf("envexec: bundled helper protocol mismatch (got %d, want %d)", bundleProtoVer, remoteproto.ProtocolVersion)
	}

	// 3. Upload atomically over stdin if missing or digest differs.
	uploaded := false
	if existingSHA != bin.SHA256 {
		data, err := readVerifiedBundledHelper(bin)
		if err != nil {
			return HelperBootstrapResult{}, err
		}
		var randSuffix [16]byte
		if _, err := rand.Read(randSuffix[:]); err != nil {
			return HelperBootstrapResult{}, fmt.Errorf("envexec: entropy failure: %w", err)
		}
		tmpName := hex.EncodeToString(randSuffix[:])
		installScript := fmt.Sprintf(
			`umask 077
%s
dest="$hp"
dir=$(dirname "$dest")
mkdir -p "$dir" || exit 1
tmp="${dest}.tmp.%s"
trap 'rm -f "$tmp"' EXIT INT TERM
cat > "$tmp" || exit 2
actual=$(sha256sum "$tmp" 2>/dev/null | awk '{print $1}')
if [ -z "$actual" ]; then actual=$(shasum -a 256 "$tmp" 2>/dev/null | awk '{print $1}'); fi
if [ "$actual" != %s ]; then
  echo "sha256 mismatch: got $actual want %s" >&2
  rm -f "$tmp"
  exit 3
fi
chmod 0700 "$tmp" || exit 4
mv -f "$tmp" "$dest" || exit 5
trap - EXIT INT TERM
printf 'INSTALLED:%%s\n' "$dest"`,
			helperShellAssign(spec.Config.HelperPath),
			tmpName,
			PosixQuote(bin.SHA256),
			bin.SHA256,
		)
		ires, ierr := m.execGuestScriptWithStdin(ctx, spec, "", installScript, nil, bytes.NewReader(data), 90*time.Second, 16384)
		if ierr != nil {
			msg := strings.TrimSpace(ires.Stderr)
			if msg == "" {
				msg = ierr.Error()
			}
			return HelperBootstrapResult{}, fmt.Errorf("envexec: upload helper to guest: %s", msg)
		}
		for _, line := range strings.Split(strings.ReplaceAll(ires.Stdout, "\r\n", "\n"), "\n") {
			if strings.HasPrefix(line, "INSTALLED:") {
				if p := strings.TrimSpace(strings.TrimPrefix(line, "INSTALLED:")); p != "" {
					resolvedDest = p
				}
			}
		}
		uploaded = true
	}

	// 4. Verify installed helper binary responds with matching protocol version.
	verifyScript := helperShellAssign(spec.Config.HelperPath) + "\n" +
		`"$hp" version --json`
	vres, verr := m.execGuestScript(ctx, spec, "", verifyScript, nil, 15*time.Second, 16384)
	if verr != nil {
		msg := strings.TrimSpace(vres.Stderr)
		if msg == "" {
			msg = verr.Error()
		}
		return HelperBootstrapResult{}, fmt.Errorf("envexec: verify guest helper: %s", msg)
	}
	vi, ok := parseRemoteVersionJSON(vres.Stdout)
	if !ok {
		return HelperBootstrapResult{}, fmt.Errorf("envexec: invalid JSON from guest helper version --json")
	}
	if vi.ProtocolVersion != remoteproto.ProtocolVersion {
		return HelperBootstrapResult{}, fmt.Errorf("envexec: guest helper protocol mismatch (got %d, want %d)", vi.ProtocolVersion, remoteproto.ProtocolVersion)
	}

	info := cachedHelperInfo{
		Installed:       true,
		Version:         vi.Version,
		Path:            resolvedDest,
		ProtocolVersion: vi.ProtocolVersion,
		SHA256:          bin.SHA256,
		SandboxCaps:     vi.SandboxCaps,
	}
	m.setCachedHelper(key, info)

	// Emit updated environment status.
	st := m.Status(ctx, spec)
	m.setStatus(key, st)

	detail := "matching helper already installed and verified"
	if uploaded {
		detail = "helper uploaded, SHA-256 verified, and ready"
	}
	return HelperBootstrapResult{
		WorkspaceID:     spec.WorkspaceID,
		Target:          target,
		HelperPath:      resolvedDest,
		OS:              guestOS,
		Arch:            guestArch,
		Version:         vi.Version,
		ProtocolVersion: vi.ProtocolVersion,
		SHA256:          bin.SHA256,
		Uploaded:        uploaded,
		Verified:        true,
		SandboxCaps:     vi.SandboxCaps,
		Detail:          detail,
	}, nil
}

// shouldWithholdGuestSandboxMCP reports whether localhost MCP forwarding must be withheld
// because the active guest sandbox isolates the process from host/tunneled 127.0.0.1 MCP ports.
func (m *Manager) shouldWithholdGuestSandboxMCP(spec WorkspaceSpec) bool {
	if !isSandboxActive(spec.Config) || effectiveHelperMode(spec.Config) == config.HelperModeOff {
		return false
	}
	netMode := effectiveSandboxNetwork(spec.Config)
	if netMode == config.NetworkDeny {
		return true
	}
	if netMode != config.NetworkLoopback {
		return false
	}
	if normalizedTarget(spec.Config.Target) == config.EnvWSL {
		return true
	}
	// On non-darwin remote/VM guests (Linux bwrap or unknown OS), bwrap --unshare-net
	// isolates loopback from SSH-tunneled host 127.0.0.1 MCP ports.
	if info, ok := m.getCachedHelper(workspaceKey(spec)); ok && info.SandboxCaps != nil {
		if info.SandboxCaps.Backend == sandbox.BackendBubblewrap || info.SandboxCaps.OS == "linux" {
			return true
		}
		if info.SandboxCaps.OS == "darwin" {
			return false
		}
	}
	return true
}

// maybeWrapGuestAgentWithHelper decides whether to wrap a guest ACP launch command in `apex-remote run`.
// Returns (wrappedBody, helperUsed, sandboxMode, sandboxBackend, err).
func (m *Manager) maybeWrapGuestAgentWithHelper(ctx context.Context, spec WorkspaceSpec, agent acp.AgentConfig, guestWorkDir string, guestEnv []string) (string, bool, string, string, error) {
	cfg := spec.Config
	helperMode := effectiveHelperMode(cfg)
	sandboxActive := isSandboxActive(cfg)

	if sandboxActive && helperMode == config.HelperModeOff {
		return "", false, "", "", errors.New("envexec: sandbox mode requires helperMode=auto or required on remote/VM environments")
	}
	if !sandboxActive && helperMode != config.HelperModeRequired {
		body, err := BuildAgentGuestBody(agent)
		return body, false, "", "", err
	}

	// Ensure helper is installed on the guest (check cache first, else probe guest).
	info, ok := m.getCachedHelper(workspaceKey(spec))
	if !ok || !info.Installed {
		probed, err := m.probeGuestHelper(ctx, spec, cfg.HelperPath)
		if err == nil {
			info = probed
		}
	}
	if !info.Installed {
		if helperMode == config.HelperModeRequired || (sandboxActive && !cfg.Sandbox.AllowFallback) {
			return "", false, "", "", fmt.Errorf("envexec: apex-remote helper not installed at %s (bootstrap helper or enable sandbox.allowFallback)", helperDisplayPath(cfg.HelperPath))
		}
		// Helper unavailable and allowFallback is explicitly true.
		body, err := BuildAgentGuestBody(agent)
		return body, false, "", "", err
	}

	if info.ProtocolVersion != 0 && info.ProtocolVersion != remoteproto.ProtocolVersion {
		return "", false, "", "", fmt.Errorf("envexec: guest helper protocol mismatch (got %d, want %d)", info.ProtocolVersion, remoteproto.ProtocolVersion)
	}

	body, err := buildHelperRunAgentBody(cfg, agent, guestWorkDir, guestEnv)
	if err != nil {
		return "", false, "", "", err
	}
	sbMode := ""
	if cfg.Sandbox != nil {
		sbMode = cfg.Sandbox.Mode
	}
	return body, true, sbMode, "apex-remote", nil
}

func buildHelperRunAgentBody(cfg config.EnvironmentConfig, agent acp.AgentConfig, guestWorkDir string, guestEnv []string) (string, error) {
	var flags []string
	if guestWorkDir != "" {
		flags = append(flags, "--root", PosixQuote(guestWorkDir))
	} else {
		flags = append(flags, "--root", `"$PWD"`)
	}
	sbMode := config.SandboxOff
	if cfg.Sandbox != nil && cfg.Sandbox.Mode != "" {
		sbMode = cfg.Sandbox.Mode
	}
	flags = append(flags, "--sandbox", PosixQuote(sbMode))
	if cfg.Sandbox != nil {
		netMode := effectiveSandboxNetwork(cfg)
		flags = append(flags, "--network", PosixQuote(netMode))
		if cfg.Sandbox.AllowFallback {
			flags = append(flags, "--allow-fallback")
		}
		if cfg.Sandbox.ScrubEnv != nil && !*cfg.Sandbox.ScrubEnv {
			flags = append(flags, "--no-scrub-env")
		}
		for _, p := range cfg.Sandbox.ReadOnlyPaths {
			flags = append(flags, "--ro-path", PosixQuote(p))
		}
		for _, p := range cfg.Sandbox.WritablePaths {
			flags = append(flags, "--rw-path", PosixQuote(p))
		}
		for _, p := range cfg.Sandbox.DenyPaths {
			flags = append(flags, "--deny-path", PosixQuote(p))
		}
	}
	seenAllow := map[string]bool{}
	for _, name := range cfg.EnvAllowlist {
		if envVarNameRe.MatchString(name) && !seenAllow[name] {
			seenAllow[name] = true
			flags = append(flags, "--env-allow", PosixQuote(name))
		}
	}
	seenPass := map[string]bool{}
	for _, entry := range guestEnv {
		if k, _, ok := strings.Cut(entry, "="); ok && envVarNameRe.MatchString(k) && !seenAllow[k] && !seenPass[k] {
			seenPass[k] = true
			flags = append(flags, "--pass-env", PosixQuote(k))
		}
	}

	prefix := helperShellAssign(cfg.HelperPath) + `; exec "$hp" run ` + strings.Join(flags, " ") + " -- "
	switch agent.ID {
	case "agy":
		return prefix + "agy acp --stdio", nil
	case "claude":
		return helperShellAssign(cfg.HelperPath) +
			`; if command -v claude-agent-acp >/dev/null 2>&1; then _apex_cmd=claude-agent-acp; ` +
			`elif command -v claude-code-acp >/dev/null 2>&1; then _apex_cmd=claude-code-acp; ` +
			`else echo 'claude-agent-acp / claude-code-acp not found on guest PATH' >&2; exit 127; fi; ` +
			`exec "$hp" run ` + strings.Join(flags, " ") + ` -- "$_apex_cmd"`, nil
	case "codex":
		return prefix + "codex-acp", nil
	default:
		base := filepath.Base(strings.ReplaceAll(agent.Command, `\`, `/`))
		if err := ValidateGuestCommandName(base); err != nil {
			return "", fmt.Errorf("envexec: %w", err)
		}
		parts := make([]string, 0, 1+len(agent.Args))
		parts = append(parts, PosixQuote(base))
		for _, a := range agent.Args {
			parts = append(parts, PosixQuote(a))
		}
		return prefix + strings.Join(parts, " "), nil
	}
}
