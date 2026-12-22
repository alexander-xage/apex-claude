package envexec

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"apex/app/internal/acp"
	"apex/app/internal/vault"
	"apex/internal/config"
)

const (
	tmpEnvDirName      = "tmp-env"
	guestPathAugment   = `export PATH="$HOME/.local/bin:/opt/homebrew/bin:/usr/local/bin:$PATH"`
	zeroChunkSizeBytes = 32 << 10
)

var (
	envVarNameRe     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	fingerprintRe    = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/=]{32,64}$`)
	guestCmdSafeRe   = regexp.MustCompile(`^[A-Za-z0-9._/@+-]+$`)
	blockedGuestArgs = map[string]bool{
		"LD_PRELOAD":            true,
		"LD_LIBRARY_PATH":       true,
		"DYLD_INSERT_LIBRARIES": true,
		"DYLD_LIBRARY_PATH":     true,
		"DYLD_FRAMEWORK_PATH":   true,
		"WSLENV":                true,
		"SSH_AUTH_SOCK":         true,
		"SSH_AGENT_PID":         true,
	}
)

// PosixQuote wraps s in single quotes with POSIX-safe escaping for embedded single quotes.
func PosixQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ValidateSpec validates all identifier, workdir, host-key policy, env-allowlist, and mount fields of spec.
func ValidateSpec(spec WorkspaceSpec) ([]config.MountSpec, error) {
	cfg := spec.Config
	if !config.ValidEnvTarget(cfg.Target) {
		return nil, fmt.Errorf("envexec: invalid target %q", cfg.Target)
	}
	for _, f := range []struct {
		name string
		val  string
	}{
		{"distro", cfg.Distro},
		{"vmName", cfg.VMName},
		{"host", cfg.Host},
		{"user", cfg.User},
	} {
		if err := config.ValidateEnvIdentifier(f.name, f.val); err != nil {
			return nil, fmt.Errorf("envexec: %w", err)
		}
	}
	if cfg.Port < 0 || cfg.Port > 65535 {
		return nil, fmt.Errorf("envexec: invalid port %d (want 0..65535)", cfg.Port)
	}
	if err := config.ValidateGuestWorkDir(cfg.WorkDir); err != nil {
		return nil, fmt.Errorf("envexec: %w", err)
	}
	if !config.ValidHostKeyPolicy(cfg.HostKeyPolicy) {
		return nil, fmt.Errorf("envexec: invalid hostKeyPolicy %q", cfg.HostKeyPolicy)
	}
	if !config.ValidHelperMode(cfg.HelperMode) {
		return nil, fmt.Errorf("envexec: invalid helperMode %q", cfg.HelperMode)
	}
	if err := config.ValidateHelperPath(cfg.HelperPath); err != nil {
		return nil, fmt.Errorf("envexec: %w", err)
	}
	if err := config.ValidateRemoteDaemonAddr(cfg.RemoteDaemonAddr); err != nil {
		return nil, fmt.Errorf("envexec: %w", err)
	}
	if cfg.RemoteTLSCACert != "" {
		if _, err := config.ValidateTLSFilePath(spec.RepoRoot, "environment.remoteTlsCaCert", cfg.RemoteTLSCACert); err != nil {
			return nil, fmt.Errorf("envexec: %w", err)
		}
	}
	if cfg.Sandbox != nil {
		if !config.ValidSandboxMode(cfg.Sandbox.Mode) {
			return nil, fmt.Errorf("envexec: invalid sandbox mode %q", cfg.Sandbox.Mode)
		}
		if !config.ValidSandboxNetwork(cfg.Sandbox.Network) {
			return nil, fmt.Errorf("envexec: invalid sandbox network %q", cfg.Sandbox.Network)
		}
		isLocal := normalizedTarget(cfg.Target) == config.EnvLocal
		for _, p := range cfg.Sandbox.ReadOnlyPaths {
			if err := validateSandboxListPath("readOnlyPaths", p, spec.RepoRoot, isLocal, false); err != nil {
				return nil, fmt.Errorf("envexec: %w", err)
			}
		}
		for _, p := range cfg.Sandbox.DenyPaths {
			if err := validateSandboxListPath("denyPaths", p, spec.RepoRoot, isLocal, false); err != nil {
				return nil, fmt.Errorf("envexec: %w", err)
			}
		}
		for _, p := range cfg.Sandbox.WritablePaths {
			if err := validateSandboxListPath("writablePaths", p, spec.RepoRoot, isLocal, true); err != nil {
				return nil, fmt.Errorf("envexec: %w", err)
			}
		}
	}
	if cfg.HostKeyPolicy == config.HostKeyPinned {
		if !fingerprintRe.MatchString(cfg.HostFingerprint) {
			return nil, errors.New("envexec: pinned hostKeyPolicy requires valid SHA256 hostFingerprint")
		}
	} else if cfg.HostFingerprint != "" && !fingerprintRe.MatchString(cfg.HostFingerprint) {
		return nil, errors.New("envexec: invalid hostFingerprint format (want SHA256:<base64>)")
	}
	if cfg.CredentialID != "" {
		if strings.ContainsAny(cfg.CredentialID, "\r\n\t \x00") || strings.Contains(cfg.CredentialID, "-----BEGIN") {
			return nil, errors.New("envexec: invalid credentialId")
		}
	}
	if cfg.KnownHostsPath != "" {
		if _, err := validateKnownHostsPath(spec.RepoRoot, cfg.KnownHostsPath); err != nil {
			return nil, fmt.Errorf("envexec: %w", err)
		}
	}
	for _, name := range cfg.EnvAllowlist {
		if err := config.ValidateEnvVarAllowlistEntry(name); err != nil {
			return nil, fmt.Errorf("envexec: %w", err)
		}
	}
	mounts, err := config.ParseMounts(spec.RepoRoot, cfg.Mounts)
	if err != nil {
		return nil, fmt.Errorf("envexec: %w", err)
	}
	for _, m := range mounts {
		if config.IsSensitiveHostPath(m.HostPath) {
			return nil, fmt.Errorf("envexec: mount host path %q is sensitive and forbidden", m.HostPath)
		}
		if err := config.ValidateGuestWorkDir(m.GuestPath); err != nil {
			return nil, fmt.Errorf("envexec: mount guest path %q: %w", m.GuestPath, err)
		}
	}
	return mounts, nil
}

func isPOSIXRootedPath(raw string) bool {
	if raw == "" {
		return false
	}
	if strings.HasPrefix(raw, "/") {
		return true
	}
	return strings.HasPrefix(raw, `\`) && !strings.HasPrefix(raw, `\\`)
}

func sameOrUnderHostPath(clean, target string) bool {
	sep := string(filepath.Separator)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(clean, target) ||
			(len(clean) > len(target) && strings.EqualFold(clean[:len(target)], target) && clean[len(target)] == filepath.Separator)
	}
	return clean == target || strings.HasPrefix(clean, target+sep)
}

func isSensitiveSandboxPersistenceOrDotfile(candidate string) bool {
	clean := filepath.Clean(candidate)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cleanHome := filepath.Clean(home)
		dotfiles := []string{
			".zshrc", ".zshenv", ".zprofile", ".zlogin",
			".bashrc", ".bash_profile", ".bash_login", ".profile",
			".gitconfig",
		}
		for _, name := range dotfiles {
			target := filepath.Join(cleanHome, name)
			if sameOrUnderHostPath(clean, target) {
				return true
			}
		}
		persistDirs := []string{
			filepath.Join(cleanHome, "Library", "LaunchAgents"),
			filepath.Join(cleanHome, ".config", "systemd"),
			filepath.Join(cleanHome, ".local", "share", "systemd"),
			filepath.Join(cleanHome, ".config", "autostart"),
		}
		for _, d := range persistDirs {
			if sameOrUnderHostPath(clean, d) {
				return true
			}
		}
	}
	slashClean := path.Clean(strings.ReplaceAll(candidate, `\`, `/`))
	sysPersist := []string{
		"/Library/LaunchAgents",
		"/Library/LaunchDaemons",
		"/System/Library/LaunchAgents",
		"/System/Library/LaunchDaemons",
	}
	for _, d := range sysPersist {
		if slashClean == d || strings.HasPrefix(slashClean, d+"/") {
			return true
		}
	}
	return false
}

func isSensitiveSandboxWritePath(candidate string) bool {
	return config.IsSensitiveHostPath(candidate) || isSensitiveSandboxPersistenceOrDotfile(candidate)
}

func resolveLocalSandboxPath(repoRoot, raw string) (string, error) {
	if raw == "" {
		return "", errors.New("empty sandbox path")
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("sandbox path %q contains control characters", raw)
		}
	}
	if strings.HasPrefix(raw, "-") {
		return "", fmt.Errorf("sandbox path %q must not start with '-'", raw)
	}
	norm := strings.ReplaceAll(raw, `\`, `/`)
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return "", fmt.Errorf("sandbox path %q must not contain '..'", raw)
		}
	}
	resolved := raw
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", fmt.Errorf("cannot resolve '~' in sandbox path %q", raw)
		}
		if raw == "~" {
			resolved = home
		} else {
			resolved = filepath.Join(home, filepath.FromSlash(raw[2:]))
		}
	} else if !filepath.IsAbs(raw) {
		if runtime.GOOS == "windows" && isPOSIXRootedPath(raw) {
			return path.Clean(strings.ReplaceAll(raw, `\`, `/`)), nil
		}
		if repoRoot == "" {
			return filepath.Clean(raw), nil
		}
		resolved = filepath.Join(repoRoot, filepath.Clean(raw))
	}
	return filepath.Clean(resolved), nil
}

func checkLocalSandboxSymlinks(field, raw, resolved string, isWritable, isDeny bool) error {
	if !filepath.IsAbs(resolved) || isDeny {
		return nil
	}
	checkSensitive := func(p string) bool {
		if isWritable {
			return isSensitiveSandboxWritePath(p)
		}
		return config.IsSensitiveHostPath(p)
	}
	// 1. Walk prefixes to reject dangling symlinks (without false-positiving on macOS /var -> /private/var).
	vol := filepath.VolumeName(resolved)
	rest := strings.TrimPrefix(resolved, vol)
	parts := strings.Split(strings.TrimPrefix(rest, string(filepath.Separator)), string(filepath.Separator))
	cur := vol + string(filepath.Separator)
	var deepestExisting string
	var missingTail []string
	for _, part := range parts {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		if len(missingTail) > 0 {
			missingTail = append(missingTail, part)
			continue
		}
		info, err := os.Lstat(cur)
		if err != nil {
			missingTail = append(missingTail, part)
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if _, rerr := filepath.EvalSymlinks(cur); rerr != nil {
				return fmt.Errorf("sandbox.%s path %q traverses dangling symlink %q", field, raw, cur)
			}
		}
		deepestExisting = cur
	}
	// 2. Check both the cleaned path and the canonical symlink-resolved final path.
	if checkSensitive(resolved) {
		return fmt.Errorf("sandbox.%s path %q is sensitive and forbidden", field, raw)
	}
	if deepestExisting != "" {
		if canon, err := filepath.EvalSymlinks(deepestExisting); err == nil {
			for _, part := range missingTail {
				canon = filepath.Join(canon, part)
			}
			canon = filepath.Clean(canon)
			if checkSensitive(canon) {
				return fmt.Errorf("sandbox.%s path %q symlink resolves to sensitive path %q", field, raw, canon)
			}
		}
	}
	return nil
}

func validateSandboxListPath(field, raw, repoRoot string, isLocal, rejectSensitive bool) error {
	if raw == "" {
		return fmt.Errorf("sandbox.%s contains empty path", field)
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("sandbox.%s path %q contains control characters", field, raw)
		}
	}
	if strings.HasPrefix(raw, "-") {
		return fmt.Errorf("sandbox.%s path %q must not start with '-'", field, raw)
	}
	norm := strings.ReplaceAll(raw, `\`, `/`)
	clean := filepath.Clean(raw)
	if clean == "/" || clean == `\` || norm == "/" {
		return fmt.Errorf("sandbox.%s path %q must not be filesystem root", field, raw)
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return fmt.Errorf("sandbox.%s path %q must not contain '..'", field, raw)
		}
	}
	isDeny := field == "denyPaths"
	if isLocal {
		resolved, err := resolveLocalSandboxPath(repoRoot, raw)
		if err != nil {
			return fmt.Errorf("sandbox.%s: %w", field, err)
		}
		if resolved == "/" || resolved == `\` {
			return fmt.Errorf("sandbox.%s path %q must not be filesystem root", field, raw)
		}
		if !isDeny {
			if rejectSensitive && isSensitiveSandboxWritePath(resolved) {
				return fmt.Errorf("sandbox.%s path %q is sensitive and forbidden", field, raw)
			}
			if !rejectSensitive && config.IsSensitiveHostPath(resolved) {
				return fmt.Errorf("sandbox.%s path %q is sensitive and forbidden", field, raw)
			}
		}
		if err := checkLocalSandboxSymlinks(field, raw, resolved, rejectSensitive, isDeny); err != nil {
			return err
		}
		return nil
	}
	if rejectSensitive {
		if isSensitiveSandboxWritePath(clean) {
			return fmt.Errorf("sandbox.%s path %q is sensitive and forbidden", field, raw)
		}
	}
	return nil
}

func effectiveHelperMode(cfg config.EnvironmentConfig) string {
	if cfg.HelperMode == "" {
		return config.HelperModeAuto
	}
	return cfg.HelperMode
}

func isSandboxActive(cfg config.EnvironmentConfig) bool {
	return cfg.Sandbox != nil && (cfg.Sandbox.Mode == config.SandboxWorkspace || cfg.Sandbox.Mode == config.SandboxStrict)
}

func effectiveSandboxNetwork(cfg config.EnvironmentConfig) string {
	if cfg.Sandbox != nil && cfg.Sandbox.Network != "" {
		return cfg.Sandbox.Network
	}
	if cfg.Sandbox != nil && cfg.Sandbox.Mode == config.SandboxStrict {
		return config.NetworkDeny
	}
	return config.NetworkAllow
}

// validateKnownHostsPath validates and resolves a configured SSH UserKnownHostsFile path:
// rejects control chars, leading '-', '"', trailing '\', escaping '..', dangling/sensitive symlinks,
// shell/git dotfiles, and sensitive host paths (allowing only non-symlinked ~/.ssh/known_hosts or known_hosts2).
func validateKnownHostsPath(repoRoot, raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("knownHostsPath contains control characters")
		}
	}
	if strings.HasPrefix(raw, "-") {
		return "", fmt.Errorf("knownHostsPath %q must not start with '-'", raw)
	}
	if strings.ContainsRune(raw, '"') {
		return "", errors.New("knownHostsPath must not contain double quotes")
	}
	if strings.HasSuffix(raw, `\`) {
		return "", errors.New("knownHostsPath must not end with backslash")
	}

	resolved := raw
	if strings.HasPrefix(raw, "~/") {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", errors.New("cannot resolve '~' in knownHostsPath")
		}
		resolved = filepath.Join(home, filepath.FromSlash(raw[2:]))
	} else if !filepath.IsAbs(raw) {
		if runtime.GOOS == "windows" && isPOSIXRootedPath(raw) {
			resolved = path.Clean(strings.ReplaceAll(raw, `\`, `/`))
			if resolved == "/" {
				return "", fmt.Errorf("knownHostsPath %q must not be filesystem root", raw)
			}
		} else if repoRoot != "" {
			cleanRel := filepath.Clean(raw)
			if cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
				return "", fmt.Errorf("knownHostsPath %q escapes repository root", raw)
			}
			resolved = filepath.Join(repoRoot, cleanRel)
		} else {
			for _, seg := range strings.Split(strings.ReplaceAll(raw, `\`, `/`), "/") {
				if seg == ".." {
					return "", fmt.Errorf("knownHostsPath %q must not contain '..'", raw)
				}
			}
			return raw, nil
		}
	}
	if !(runtime.GOOS == "windows" && isPOSIXRootedPath(resolved)) {
		resolved = filepath.Clean(resolved)
	}

	// Allowlist exact non-symlinked ~/.ssh/known_hosts and ~/.ssh/known_hosts2.
	isAllowedSSHFile := func(candidate string) bool {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return false
		}
		cleanCand := filepath.Clean(candidate)
		for _, name := range []string{"known_hosts", "known_hosts2"} {
			allowed := filepath.Clean(filepath.Join(home, ".ssh", name))
			if cleanCand == allowed {
				return true
			}
		}
		return false
	}

	// Check for sensitive shell/git dotfiles.
	isSensitiveDotfile := func(candidate string) bool {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return false
		}
		cleanCand := filepath.Clean(candidate)
		for _, name := range []string{".zshrc", ".bashrc", ".bash_profile", ".profile", ".zprofile", ".gitconfig"} {
			if cleanCand == filepath.Clean(filepath.Join(home, name)) {
				return true
			}
		}
		return false
	}

	// Walk prefixes from root down to detect dangling or sensitive symlinks.
	checkPath := resolved
	if filepath.IsAbs(resolved) {
		vol := filepath.VolumeName(resolved)
		rest := strings.TrimPrefix(resolved, vol)
		parts := strings.Split(strings.TrimPrefix(rest, string(filepath.Separator)), string(filepath.Separator))
		cur := vol + string(filepath.Separator)
		for _, part := range parts {
			if part == "" {
				continue
			}
			cur = filepath.Join(cur, part)
			info, err := os.Lstat(cur)
			if err != nil {
				break
			}
			if info.Mode()&os.ModeSymlink != 0 {
				target, rerr := filepath.EvalSymlinks(cur)
				if rerr != nil {
					return "", fmt.Errorf("knownHostsPath %q traverses dangling symlink %q", raw, cur)
				}
				if cur == resolved {
					checkPath = target
					if isSensitiveDotfile(target) || config.IsSensitiveHostPath(target) {
						return "", fmt.Errorf("knownHostsPath %q symlink resolves to sensitive path %q", raw, target)
					}
				} else if isSensitiveDotfile(target) || config.IsSensitiveHostPath(target) {
					return "", fmt.Errorf("knownHostsPath %q traverses symlink to sensitive path %q", raw, target)
				}
			}
		}
	}

	if isSensitiveDotfile(checkPath) {
		return "", fmt.Errorf("knownHostsPath %q must not target a shell or git dotfile", raw)
	}
	if config.IsSensitiveHostPath(checkPath) {
		// Permit ONLY non-symlinked canonical ~/.ssh/known_hosts or ~/.ssh/known_hosts2.
		if !isAllowedSSHFile(resolved) || checkPath != resolved {
			return "", fmt.Errorf("knownHostsPath %q points to a sensitive path", raw)
		}
	}
	return resolved, nil
}

// ValidateBrowsePath permits "/" (unlike WorkDir) while forbidding NUL, control chars, relative paths, and "..".
func ValidateBrowsePath(p string) error {
	if p == "" {
		return nil
	}
	if !strings.HasPrefix(p, "/") {
		return fmt.Errorf("guest path %q must be absolute", p)
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("guest path %q contains control characters", p)
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return fmt.Errorf("guest path %q must not contain '..'", p)
		}
	}
	return nil
}

// ValidateGuestCommandName ensures a custom binary name/path is safe to execute on the guest.
func ValidateGuestCommandName(cmd string) error {
	if cmd == "" {
		return errors.New("empty guest command")
	}
	if strings.HasPrefix(cmd, "-") {
		return fmt.Errorf("guest command %q must not start with '-'", cmd)
	}
	if !guestCmdSafeRe.MatchString(cmd) {
		return fmt.Errorf("guest command %q contains forbidden characters", cmd)
	}
	return nil
}

// ValidateMCPPorts rejects ports outside 1024..65535 and returns a deduplicated sorted slice.
func ValidateMCPPorts(ports []int) ([]int, error) {
	if len(ports) == 0 {
		return nil, nil
	}
	seen := make(map[int]struct{}, len(ports))
	out := make([]int, 0, len(ports))
	for _, p := range ports {
		if p < 1024 || p > 65535 {
			return nil, fmt.Errorf("envexec: MCP port %d out of allowed range 1024..65535", p)
		}
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	sort.Ints(out)
	return out, nil
}

// StripEnvKeys returns a copy of env with any matching variable names removed (case-insensitive).
func StripEnvKeys(env []string, keys ...string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		drop := false
		for _, blocked := range keys {
			if strings.EqualFold(k, blocked) {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, entry)
		}
	}
	return out
}

// SanitizedWSLEnv returns host env suitable for spawning wsl.exe: ambient API keys, parent session vars,
// WSLENV, SSH_AUTH_SOCK, and SSH_AGENT_PID are always stripped so host secrets never leak into WSL.
func SanitizedWSLEnv(extra ...string) []string {
	base := StripEnvKeys(acp.SanitizedEnviron(), "WSLENV", "SSH_AUTH_SOCK", "SSH_AGENT_PID")
	return append(base, extra...)
}

// BuildGuestEnv returns explicit KEY=VALUE pairs allowed inside a guest shell:
//  1. Allowlisted variables from hostEnv (each validated by config.ValidateEnvVarAllowlistEntry),
//  2. Explicit extra/vault shell env (skipping dangerous dynamic-linker / WSLENV / SSH agent vars).
func BuildGuestEnv(allowlist []string, hostEnv []string, vaultShellEnv []string, extra []string) ([]string, error) {
	hostMap := make(map[string]string, len(hostEnv))
	for _, entry := range hostEnv {
		k, v, ok := strings.Cut(entry, "=")
		if ok {
			hostMap[k] = v
		}
	}
	merged := make(map[string]string)
	var order []string
	set := func(k, v string) {
		if _, exists := merged[k]; !exists {
			order = append(order, k)
		}
		merged[k] = v
	}
	for _, name := range allowlist {
		if err := config.ValidateEnvVarAllowlistEntry(name); err != nil {
			return nil, fmt.Errorf("envexec: %w", err)
		}
		if val, ok := hostMap[name]; ok {
			set(name, val)
		}
	}
	for _, src := range [][]string{vaultShellEnv, extra} {
		for _, entry := range src {
			k, v, ok := strings.Cut(entry, "=")
			if !ok || !envVarNameRe.MatchString(k) {
				continue
			}
			if blockedGuestArgs[strings.ToUpper(k)] {
				continue
			}
			set(k, v)
		}
	}
	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, k+"="+merged[k])
	}
	return out, nil
}

// BuildGuestShellScript constructs a POSIX `sh -c` script that augments PATH, optionally sets explicit env vars,
// optionally `cd`s into guestDir, and executes the given shell body.
func BuildGuestShellScript(guestDir string, env []string, body string) string {
	var b strings.Builder
	b.WriteString(guestPathAugment)
	b.WriteString("; ")
	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || !envVarNameRe.MatchString(k) {
			continue
		}
		b.WriteString("export ")
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(PosixQuote(v))
		b.WriteString("; ")
	}
	if guestDir != "" {
		b.WriteString("cd ")
		b.WriteString(PosixQuote(guestDir))
		b.WriteString(" || exit $?; ")
	}
	b.WriteString(body)
	return b.String()
}

// BuildGuestExecBody produces an `exec <cmd> <quoted args...>` body for a single command invocation.
func BuildGuestExecBody(cmd string, args []string) string {
	parts := make([]string, 0, 2+len(args))
	parts = append(parts, "exec", PosixQuote(cmd))
	for _, a := range args {
		parts = append(parts, PosixQuote(a))
	}
	return strings.Join(parts, " ")
}

// BuildAgentGuestBody maps a host acp.AgentConfig to a guest Linux/macOS invocation body.
// It never forwards macOS/Windows host absolute binary paths into the guest.
func BuildAgentGuestBody(agent acp.AgentConfig) (string, error) {
	switch agent.ID {
	case "agy":
		return "exec agy acp --stdio", nil
	case "claude":
		return `if command -v claude-agent-acp >/dev/null 2>&1; then exec claude-agent-acp; ` +
			`elif command -v claude-code-acp >/dev/null 2>&1; then exec claude-code-acp; ` +
			`else echo 'claude-agent-acp / claude-code-acp not found on guest PATH' >&2; exit 127; fi`, nil
	case "codex":
		return "exec codex-acp", nil
	default:
		base := filepath.Base(strings.ReplaceAll(agent.Command, `\`, `/`))
		if err := ValidateGuestCommandName(base); err != nil {
			return "", fmt.Errorf("envexec: %w", err)
		}
		return BuildGuestExecBody(base, agent.Args), nil
	}
}

type materializedCred struct {
	dir         string
	kind        vault.CredentialKind
	keyPath     string
	askPassPath string
	secrets     []string
}

func (mc *materializedCred) Cleanup() {
	if mc == nil || mc.dir == "" {
		return
	}
	ZeroAndRemoveAll(mc.dir)
}

func (mc *materializedCred) Secrets() []string {
	if mc == nil {
		return nil
	}
	return mc.secrets
}

func (mc *materializedCred) AskPassEnv() []string {
	if mc == nil || mc.askPassPath == "" {
		return nil
	}
	return []string{
		"SSH_ASKPASS=" + mc.askPassPath,
		"SSH_ASKPASS_REQUIRE=force",
		"DISPLAY=apex:0",
	}
}

func createTempEnvDir(stateDir string) (string, error) {
	var randBytes [16]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		return "", fmt.Errorf("envexec: entropy failure: %w", err)
	}
	name := hex.EncodeToString(randBytes[:])
	var parent string
	if stateDir != "" {
		parent = filepath.Join(stateDir, tmpEnvDirName)
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return "", fmt.Errorf("envexec: create tmp-env dir: %w", err)
		}
	} else {
		parent = os.TempDir()
		name = "apex-env-" + name
	}
	dir := filepath.Join(parent, name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", fmt.Errorf("envexec: create ephemeral dir: %w", err)
	}
	_ = os.Chmod(dir, 0o700)
	return dir, nil
}

// MaterializeCredential writes vault SSH/password material into a 0700 ephemeral directory with 0600 files
// and a 0700 askpass helper script when needed. Callers must always invoke Cleanup() deterministically.
func MaterializeCredential(stateDir string, cred vault.EnvCredentialMaterial) (*materializedCred, error) {
	if cred.Kind != vault.KindSSHKey && cred.Kind != vault.KindPassword {
		return nil, fmt.Errorf("envexec: unsupported credential kind %q", cred.Kind)
	}
	dir, err := createTempEnvDir(stateDir)
	if err != nil {
		return nil, err
	}
	mc := &materializedCred{
		dir:  dir,
		kind: cred.Kind,
	}
	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			ZeroAndRemoveAll(dir)
		}
	}()

	writeAskPass := func(secret string) error {
		passPath := filepath.Join(dir, "pass")
		if err := os.WriteFile(passPath, []byte(secret), 0o600); err != nil {
			return fmt.Errorf("envexec: write askpass secret: %w", err)
		}
		var askPassPath string
		var script string
		if runtime.GOOS == "windows" {
			askPassPath = filepath.Join(dir, "askpass.cmd")
			script = "@echo off\r\ntype \"" + passPath + "\"\r\n"
		} else {
			askPassPath = filepath.Join(dir, "askpass")
			script = "#!/bin/sh\nexec cat " + PosixQuote(passPath) + "\n"
		}
		if err := os.WriteFile(askPassPath, []byte(script), 0o700); err != nil {
			return fmt.Errorf("envexec: write askpass script: %w", err)
		}
		mc.askPassPath = askPassPath
		mc.secrets = append(mc.secrets, secret)
		return nil
	}

	switch cred.Kind {
	case vault.KindSSHKey:
		if strings.TrimSpace(cred.PrivateKey) == "" {
			return nil, errors.New("envexec: ssh key credential has empty private key")
		}
		keyContent := cred.PrivateKey
		if !strings.HasSuffix(keyContent, "\n") {
			keyContent += "\n"
		}
		keyPath := filepath.Join(dir, "id_key")
		if err := os.WriteFile(keyPath, []byte(keyContent), 0o600); err != nil {
			return nil, fmt.Errorf("envexec: write ephemeral key: %w", err)
		}
		mc.keyPath = keyPath
		mc.secrets = append(mc.secrets, cred.PrivateKey)
		if cred.Passphrase != "" {
			if err := writeAskPass(cred.Passphrase); err != nil {
				return nil, err
			}
		}
	case vault.KindPassword:
		if cred.Password == "" {
			return nil, errors.New("envexec: password credential is empty")
		}
		if err := writeAskPass(cred.Password); err != nil {
			return nil, err
		}
	}

	cleanupOnErr = false
	return mc, nil
}

// ZeroAndRemoveAll overwrites every regular file under dir with zero bytes (synced to disk) before removing dir.
func ZeroAndRemoveAll(dir string) {
	if dir == "" {
		return
	}
	zeros := make([]byte, zeroChunkSizeBytes)
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		size := info.Size()
		if size <= 0 {
			return nil
		}
		f, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			return nil
		}
		rem := size
		for rem > 0 {
			chunk := zeros
			if rem < int64(len(chunk)) {
				chunk = zeros[:rem]
			}
			n, werr := f.Write(chunk)
			if werr != nil || n == 0 {
				break
			}
			rem -= int64(n)
		}
		_ = f.Sync()
		_ = f.Close()
		return nil
	})
	_ = os.RemoveAll(dir)
}

// SweepStaleTempDir zero-wipes and removes any leftover ephemeral credential directories under <stateDir>/tmp-env.
func SweepStaleTempDir(stateDir string) {
	if stateDir == "" {
		return
	}
	root := filepath.Join(stateDir, tmpEnvDirName)
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		ZeroAndRemoveAll(filepath.Join(root, e.Name()))
	}
}

// ScrubText redacts all known secret variants from s using vault.ScrubSecrets.
func ScrubText(s string, secrets []string) string {
	if len(secrets) == 0 || s == "" {
		return s
	}
	out, _ := vault.ScrubSecrets(s, secrets)
	return out
}

// ScrubError returns err with any secret variants redacted from its message (preserving nil).
func ScrubError(err error, secrets []string) error {
	if err == nil || len(secrets) == 0 {
		return err
	}
	msg, count := vault.ScrubSecrets(err.Error(), secrets)
	if count == 0 {
		return err
	}
	return errors.New(msg)
}

// ComputeSSHKeyFingerprint computes OpenSSH's "SHA256:<base64-unpadded>" fingerprint from a raw base64 public key blob.
func ComputeSSHKeyFingerprint(base64KeyBlob string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(base64KeyBlob))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:]), nil
}

// MatchPinnedHostKeyLines filters ssh-keyscan output lines to those matching expectedFingerprint using constant-time comparison.
func MatchPinnedHostKeyLines(scanOutput, expectedFingerprint string) ([]string, []string, error) {
	if !fingerprintRe.MatchString(expectedFingerprint) {
		return nil, nil, errors.New("envexec: invalid expected host key fingerprint")
	}
	wantCanon := strings.TrimRight(expectedFingerprint, "=")
	var matched []string
	var seen []string
	for _, rawLine := range strings.Split(scanOutput, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		fp, err := ComputeSSHKeyFingerprint(fields[2])
		if err != nil {
			continue
		}
		seen = append(seen, fp)
		if subtle.ConstantTimeCompare([]byte(fp), []byte(wantCanon)) == 1 {
			matched = append(matched, line)
		}
	}
	return matched, seen, nil
}
