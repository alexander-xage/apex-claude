// Package sandbox provides pure-Go OS-level sandboxing (macOS Seatbelt, Linux bubblewrap,
// and Windows/fallback process isolation) and environment scrubbing with zero third-party dependencies.
package sandbox

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"unicode"

	"apex/internal/config"
)

const (
	BackendNone             = "none"
	BackendSeatbelt         = "seatbelt"
	BackendBubblewrap       = "bwrap"
	BackendProcessIsolation = "process-isolation"
)

// Capabilities describes the OS-level sandbox backend available on a host.
type Capabilities struct {
	OS                 string `json:"os"`
	Arch               string `json:"arch"`
	Backend            string `json:"backend"`
	Available          bool   `json:"available"`
	NetworkIsolation   bool   `json:"networkIsolation"`
	FSReadOnlyEnforced bool   `json:"fsReadOnlyEnforced"`
	Detail             string `json:"detail"`
}

// Policy configures filesystem, network, and environment isolation for one command execution.
type Policy struct {
	WorkspaceRoot       string
	Mode                string // "" | "off" | "workspace" | "strict"
	Network             string // "" | "allow" | "loopback" | "deny"
	ReadOnlyPaths       []string
	WritablePaths       []string
	DenyPaths           []string
	SystemReadOnlyPaths []string // trusted Go-caller-only read-only paths (never from config/RPC); still subject to trailing denies
	SystemWritablePaths []string // trusted Go-caller-only writable paths (never from config/RPC); still subject to trailing denies
	EnvAllowlist        []string
	ExtraEnv            []string // explicit KEY=VAL pairs injected after scrubbing
	ScrubEnv            bool     // true = scrub ambient keys & sensitive host vars
	AllowFallback       bool     // false = fail-closed when OS sandbox binary unavailable
	TempDir             string   // optional parent dir for ephemeral sandbox temp/profile files
}

// PreparedCommand is a ready-to-execute command wrapped in the selected sandbox backend.
type PreparedCommand struct {
	Command        string
	Args           []string
	Dir            string
	Env            []string
	Backend        string
	NetworkPolicy  string
	ProfileSummary string
	ProfileContent string // populated for Seatbelt inspection/testing
	Cleanup        func()
}

var (
	envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

	baselineEnvVars = []string{
		"PATH",
		"HOME",
		"USER",
		"LOGNAME",
		"TERM",
		"LANG",
		"LC_ALL",
		"SHELL",
		"SYSTEMROOT",
		"COMSPEC",
		"WINDIR",
		"PATHEXT",
		"USERPROFILE",
	}

	blockedEnvExact = map[string]struct{}{
		"ANTHROPIC_API_KEY":     {},
		"ANTHROPIC_AUTH_TOKEN":  {},
		"OPENAI_API_KEY":        {},
		"CODEX_API_KEY":         {},
		"GEMINI_API_KEY":        {},
		"GOOGLE_API_KEY":        {},
		"GOOGLE_GENAI_API_KEY":  {},
		"CLAUDE_API_KEY":        {},
		"ANTIGRAVITY_API_KEY":   {},
		"XAI_API_KEY":           {},
		"OPENROUTER_API_KEY":    {},
		"AWS_ACCESS_KEY_ID":     {},
		"AWS_SECRET_ACCESS_KEY": {},
		"AWS_SESSION_TOKEN":     {},
		"GITHUB_TOKEN":          {},
		"GH_TOKEN":              {},
		"NPM_TOKEN":             {},
		"SSH_AUTH_SOCK":         {},
		"SSH_AGENT_PID":         {},
		"SSH_ASKPASS":           {},
		"SSH_ASKPASS_REQUIRE":   {},
		"GIT_ASKPASS":           {},
		"GIT_SSH_COMMAND":       {},
		"LD_PRELOAD":            {},
		"LD_LIBRARY_PATH":       {},
		"DYLD_INSERT_LIBRARIES": {},
		"DYLD_LIBRARY_PATH":     {},
		"DYLD_FRAMEWORK_PATH":   {},
		"WSLENV":                {},
		"BASH_ENV":              {},
		"ENV":                   {},
		"PROMPT_COMMAND":        {},
		"CLAUDECODE":            {},
		"APEX_REMOTE_TOKEN":     {},
	}

	blockedEnvPrefixes = []string{
		"AWS_",
		"CLAUDE_CODE_",
	}

	blockedExtraEnvExact = map[string]struct{}{
		"LD_PRELOAD":            {},
		"LD_LIBRARY_PATH":       {},
		"DYLD_INSERT_LIBRARIES": {},
		"DYLD_LIBRARY_PATH":     {},
		"DYLD_FRAMEWORK_PATH":   {},
		"WSLENV":                {},
		"BASH_ENV":              {},
		"ENV":                   {},
		"PROMPT_COMMAND":        {},
		"APEX_REMOTE_TOKEN":     {},
	}
)

// DetectCapabilities inspects the current OS and PATH to report available sandbox enforcement.
func DetectCapabilities() Capabilities {
	return DetectCapabilitiesFor(runtime.GOOS, runtime.GOARCH, exec.LookPath)
}

// DetectCapabilitiesFor reports sandbox capabilities for a given GOOS/GOARCH using lookPath.
func DetectCapabilitiesFor(goos, goarch string, lookPath func(string) (string, error)) Capabilities {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	caps := Capabilities{
		OS:   goos,
		Arch: goarch,
	}
	switch goos {
	case "darwin":
		if p, err := lookPath("/usr/bin/sandbox-exec"); err == nil && p != "" {
			caps.Backend = BackendSeatbelt
			caps.Available = true
			caps.NetworkIsolation = true
			caps.FSReadOnlyEnforced = true
			caps.Detail = fmt.Sprintf("macOS Seatbelt available (%s)", p)
			return caps
		}
		if p, err := lookPath("sandbox-exec"); err == nil && p != "" {
			caps.Backend = BackendSeatbelt
			caps.Available = true
			caps.NetworkIsolation = true
			caps.FSReadOnlyEnforced = true
			caps.Detail = fmt.Sprintf("macOS Seatbelt available (%s)", p)
			return caps
		}
		caps.Backend = BackendNone
		caps.Detail = "sandbox-exec not found on macOS"
		return caps

	case "linux":
		if p, err := lookPath("bwrap"); err == nil && p != "" {
			caps.Backend = BackendBubblewrap
			caps.Available = true
			caps.NetworkIsolation = true
			caps.FSReadOnlyEnforced = true
			caps.Detail = fmt.Sprintf("Linux bubblewrap available (%s)", p)
			return caps
		}
		caps.Backend = BackendProcessIsolation
		caps.Detail = "bubblewrap (bwrap) not found; only process isolation fallback available"
		return caps

	case "windows":
		caps.Backend = BackendProcessIsolation
		caps.Available = true
		caps.NetworkIsolation = false
		caps.FSReadOnlyEnforced = false
		caps.Detail = "Windows Job Object process isolation with scrubbed env (strict FS/network isolation requires macOS, Linux, WSL, or VM)"
		return caps

	default:
		caps.Backend = BackendNone
		caps.Detail = fmt.Sprintf("no OS sandbox backend implemented for %s/%s", goos, goarch)
		return caps
	}
}

// PolicyFromConfig builds a Policy from an EnvironmentConfig. ScrubEnv defaults to true when sandbox is active.
func PolicyFromConfig(workspaceRoot string, envCfg config.EnvironmentConfig, extraEnv []string) Policy {
	p := Policy{
		WorkspaceRoot: workspaceRoot,
		EnvAllowlist:  cloneSlice(envCfg.EnvAllowlist),
		ExtraEnv:      cloneSlice(extraEnv),
	}
	if sb := envCfg.Sandbox; sb != nil {
		p.Mode = sb.Mode
		p.Network = sb.Network
		p.ReadOnlyPaths = cloneSlice(sb.ReadOnlyPaths)
		p.WritablePaths = cloneSlice(sb.WritablePaths)
		p.DenyPaths = cloneSlice(sb.DenyPaths)
		p.AllowFallback = sb.AllowFallback
		if sb.ScrubEnv != nil {
			p.ScrubEnv = *sb.ScrubEnv
		} else if isActiveMode(sb.Mode) {
			p.ScrubEnv = true
		}
	}
	return p
}

// ValidatePolicy strictly validates all fields, paths, and allowlist entries in p.
func ValidatePolicy(p Policy) error {
	if !config.ValidSandboxMode(p.Mode) {
		return fmt.Errorf("invalid sandbox mode %q", p.Mode)
	}
	if !config.ValidSandboxNetwork(p.Network) {
		return fmt.Errorf("invalid sandbox network policy %q", p.Network)
	}
	for i, name := range p.EnvAllowlist {
		if err := config.ValidateEnvVarAllowlistEntry(name); err != nil {
			return fmt.Errorf("envAllowlist[%d]: %w", i, err)
		}
		if isBlockedEnvKey(name) {
			return fmt.Errorf("envAllowlist[%d]: environment variable %q is blocked", i, name)
		}
	}
	for i, entry := range p.ExtraEnv {
		if err := validateExtraEnvEntry(entry); err != nil {
			return fmt.Errorf("extraEnv[%d]: %w", i, err)
		}
	}
	if p.TempDir != "" {
		if err := checkNoControl("tempDir", p.TempDir); err != nil {
			return err
		}
	}

	if !isActiveMode(p.Mode) {
		return nil
	}

	if err := validateSensitiveWritePath("workspaceRoot", p.WorkspaceRoot, true); err != nil {
		return err
	}
	for i, wp := range p.WritablePaths {
		if err := validateSensitiveWritePath(fmt.Sprintf("writablePaths[%d]", i), wp, true); err != nil {
			return err
		}
	}
	for i, rp := range p.ReadOnlyPaths {
		if err := validateReadOnlyPath(fmt.Sprintf("readOnlyPaths[%d]", i), rp); err != nil {
			return err
		}
	}
	for i, dp := range p.DenyPaths {
		if err := validateNonWritePath(fmt.Sprintf("denyPaths[%d]", i), dp); err != nil {
			return err
		}
	}
	for i, srp := range p.SystemReadOnlyPaths {
		if err := validateNonWritePath(fmt.Sprintf("systemReadOnlyPaths[%d]", i), srp); err != nil {
			return err
		}
	}
	for i, swp := range p.SystemWritablePaths {
		if err := validateNonWritePath(fmt.Sprintf("systemWritablePaths[%d]", i), swp); err != nil {
			return err
		}
	}
	return nil
}

// BuildScrubbedEnv constructs a minimal, scrubbed environment from baseEnv.
// It removes all ambient credentials and dynamic-linker/shell injection variables,
// keeps safe baseline runtime vars, overrides TMPDIR/TEMP/TMP when sandboxTmpDir is set,
// appends safe allowlisted variables from baseEnv, and appends validated extraEnv last.
func BuildScrubbedEnv(baseEnv []string, allowlist []string, extraEnv []string, sandboxTmpDir string) []string {
	baseMap := make(map[string]struct {
		key string
		val string
	}, len(baseEnv))
	for _, entry := range baseEnv {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || k == "" || strings.ContainsRune(k, 0) || strings.ContainsRune(v, 0) {
			continue
		}
		baseMap[strings.ToUpper(k)] = struct {
			key string
			val string
		}{key: k, val: v}
	}

	outMap := make(map[string]int, len(baselineEnvVars)+len(allowlist)+len(extraEnv)+3)
	out := make([]string, 0, len(baselineEnvVars)+len(allowlist)+len(extraEnv)+3)
	set := func(k, v string) {
		uk := strings.ToUpper(k)
		entry := k + "=" + v
		if idx, exists := outMap[uk]; exists {
			out[idx] = entry
			return
		}
		outMap[uk] = len(out)
		out = append(out, entry)
	}

	for _, name := range baselineEnvVars {
		uk := strings.ToUpper(name)
		if isBlockedEnvKey(uk) {
			continue
		}
		if kv, ok := baseMap[uk]; ok {
			set(kv.key, kv.val)
		}
	}

	if sandboxTmpDir != "" && !strings.ContainsRune(sandboxTmpDir, 0) {
		set("TMPDIR", sandboxTmpDir)
		set("TEMP", sandboxTmpDir)
		set("TMP", sandboxTmpDir)
	}

	for _, name := range allowlist {
		if !envNameRe.MatchString(name) || isBlockedEnvKey(name) {
			continue
		}
		uk := strings.ToUpper(name)
		if kv, ok := baseMap[uk]; ok && !isBlockedEnvKey(kv.key) {
			set(kv.key, kv.val)
		}
	}

	for _, entry := range extraEnv {
		if err := validateExtraEnvEntry(entry); err != nil {
			continue
		}
		k, v, _ := strings.Cut(entry, "=")
		set(k, v)
	}

	return out
}

// Prepare validates p and wraps command/args using the current OS sandbox backend.
func Prepare(p Policy, command string, args []string) (PreparedCommand, error) {
	return PrepareFor(runtime.GOOS, exec.LookPath, os.Environ(), p, command, args)
}

// PrepareFor validates p and prepares command/args for the specified GOOS using lookPath and baseEnv.
func PrepareFor(goos string, lookPath func(string) (string, error), baseEnv []string, p Policy, command string, args []string) (PreparedCommand, error) {
	if command == "" {
		return PreparedCommand{}, errors.New("sandbox: command must not be empty")
	}
	if strings.ContainsRune(command, 0) {
		return PreparedCommand{}, errors.New("sandbox: command contains NUL byte")
	}
	for i, arg := range args {
		if strings.ContainsRune(arg, 0) {
			return PreparedCommand{}, fmt.Errorf("sandbox: args[%d] contains NUL byte", i)
		}
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}

	if err := ValidatePolicy(p); err != nil {
		return PreparedCommand{}, fmt.Errorf("sandbox: %w", err)
	}

	netPolicy := effectiveNetwork(p)

	if !isActiveMode(p.Mode) {
		var env []string
		if p.ScrubEnv {
			env = BuildScrubbedEnv(baseEnv, p.EnvAllowlist, p.ExtraEnv, "")
		} else if len(baseEnv) > 0 || len(p.ExtraEnv) > 0 {
			env = mergeUnscrubbedEnv(baseEnv, p.ExtraEnv)
		}
		return PreparedCommand{
			Command:        command,
			Args:           cloneSlice(args),
			Dir:            p.WorkspaceRoot,
			Env:            env,
			Backend:        BackendNone,
			NetworkPolicy:  netPolicy,
			ProfileSummary: "sandbox disabled",
			Cleanup:        func() {},
		}, nil
	}

	sandboxDir, cleanup, err := createIsolatedTempDir(p.TempDir)
	if err != nil {
		return PreparedCommand{}, fmt.Errorf("sandbox: create temp dir: %w", err)
	}

	var prep PreparedCommand
	switch goos {
	case "darwin":
		prep, err = prepareSeatbelt(lookPath, baseEnv, p, netPolicy, sandboxDir, cleanup, command, args)
	case "linux":
		prep, err = prepareBubblewrap(goos, lookPath, baseEnv, p, netPolicy, sandboxDir, cleanup, command, args)
	case "windows":
		prep, err = prepareProcessIsolation(goos, baseEnv, p, netPolicy, sandboxDir, cleanup, command, args)
	default:
		if p.AllowFallback {
			prep, err = prepareProcessIsolation(goos, baseEnv, p, netPolicy, sandboxDir, cleanup, command, args)
		} else {
			err = fmt.Errorf("no OS sandbox backend available for %s (set allowFallback to permit process isolation)", goos)
		}
	}
	if err != nil {
		cleanup()
		return PreparedCommand{}, fmt.Errorf("sandbox: %w", err)
	}
	return prep, nil
}

func isActiveMode(mode string) bool {
	return mode == config.SandboxWorkspace || mode == config.SandboxStrict
}

func effectiveNetwork(p Policy) string {
	if p.Network != "" {
		return p.Network
	}
	if p.Mode == config.SandboxStrict {
		return config.NetworkDeny
	}
	return config.NetworkAllow
}

func isBlockedEnvKey(name string) bool {
	upper := strings.ToUpper(name)
	if _, ok := blockedEnvExact[upper]; ok {
		return true
	}
	for _, prefix := range blockedEnvPrefixes {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

func validateExtraEnvEntry(entry string) error {
	k, v, ok := strings.Cut(entry, "=")
	if !ok || !envNameRe.MatchString(k) {
		return fmt.Errorf("invalid KEY=VAL entry %q", entry)
	}
	if strings.ContainsRune(v, 0) {
		return fmt.Errorf("environment variable %q value contains NUL byte", k)
	}
	if _, blocked := blockedExtraEnvExact[strings.ToUpper(k)]; blocked {
		return fmt.Errorf("environment variable %q is blocked for security reasons", k)
	}
	return nil
}

func mergeUnscrubbedEnv(baseEnv, extraEnv []string) []string {
	out := make([]string, 0, len(baseEnv)+len(extraEnv))
	idx := make(map[string]int, len(baseEnv)+len(extraEnv))
	for _, entry := range baseEnv {
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		uk := strings.ToUpper(k)
		idx[uk] = len(out)
		out = append(out, entry)
	}
	for _, entry := range extraEnv {
		if err := validateExtraEnvEntry(entry); err != nil {
			continue
		}
		k, _, _ := strings.Cut(entry, "=")
		uk := strings.ToUpper(k)
		if pos, exists := idx[uk]; exists {
			out[pos] = entry
		} else {
			idx[uk] = len(out)
			out = append(out, entry)
		}
	}
	return out
}

func createIsolatedTempDir(parent string) (string, func(), error) {
	dir, err := os.MkdirTemp(parent, "apex-sb-*")
	if err != nil {
		return "", nil, err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(dir, 0o700); err != nil {
			_ = os.RemoveAll(dir)
			return "", nil, err
		}
	}
	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			_ = os.RemoveAll(dir)
		})
	}
	return dir, cleanup, nil
}

func checkNoControl(field, val string) error {
	if strings.ContainsFunc(val, unicode.IsControl) {
		return fmt.Errorf("%s contains control characters", field)
	}
	return nil
}

func validateNonWritePath(field, raw string) error {
	if err := checkNoControl(field, raw); err != nil {
		return err
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return fmt.Errorf("%s must not be blank", field)
	}
	if strings.HasPrefix(s, "-") {
		return fmt.Errorf("%s must not start with '-'", field)
	}
	if path.Clean(strings.ReplaceAll(s, `\`, "/")) == "/" || isWinRoot(s) {
		return fmt.Errorf("%s %q must not be filesystem root", field, raw)
	}
	for _, seg := range strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return fmt.Errorf("%s %q must not contain '..' traversal segments", field, raw)
		}
	}
	return nil
}

func validateReadOnlyPath(field, raw string) error {
	if err := validateNonWritePath(field, raw); err != nil {
		return err
	}
	s := strings.TrimSpace(raw)
	if s == "~" || s == "~/" || s == `~\` {
		return fmt.Errorf("%s %q must not be bare home directory", field, raw)
	}
	if strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return fmt.Errorf("%s cannot expand home directory", field)
		}
		s = filepath.Join(home, s[2:])
	}
	if !filepath.IsAbs(s) {
		if config.IsSensitiveHostPath(s) {
			return fmt.Errorf("%s %q points to a sensitive host path", field, raw)
		}
		return nil
	}
	clean := filepath.Clean(s)
	if filepath.Dir(clean) == clean || isWinRoot(clean) {
		return fmt.Errorf("%s %q must not be filesystem root", field, raw)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if sameCleanPath(canonicalPath(clean), canonicalPath(home)) {
			return fmt.Errorf("%s %q must not be bare home directory", field, raw)
		}
	}
	if err := checkNoDanglingSymlinks(clean); err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	if config.IsSensitiveHostPath(clean) {
		return fmt.Errorf("%s %q points to a sensitive host path", field, raw)
	}
	canon := canonicalPath(clean)
	if config.IsSensitiveHostPath(canon) {
		return fmt.Errorf("%s %q resolves via symlink to sensitive host path %q", field, raw, canon)
	}
	return nil
}

func validateSensitiveWritePath(field, raw string, checkPersistence bool) error {
	if err := checkNoControl(field, raw); err != nil {
		return err
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return fmt.Errorf("%s must not be empty", field)
	}
	if strings.HasPrefix(s, "-") {
		return fmt.Errorf("%s must not start with '-'", field)
	}
	if !filepath.IsAbs(s) {
		return fmt.Errorf("%s %q must be an absolute path", field, raw)
	}
	clean := filepath.Clean(s)
	if filepath.Dir(clean) == clean || isWinRoot(clean) {
		return fmt.Errorf("%s %q must not be filesystem root", field, raw)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if sameCleanPath(canonicalPath(clean), canonicalPath(home)) {
			return fmt.Errorf("%s %q must not be bare home directory", field, raw)
		}
	}
	if err := checkNoDanglingSymlinks(clean); err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	if config.IsSensitiveHostPath(clean) {
		return fmt.Errorf("%s %q points to a sensitive host path", field, raw)
	}
	if checkPersistence && isPersistenceOrDotfilePath(clean) {
		return fmt.Errorf("%s %q targets a protected dotfile or persistence path", field, raw)
	}
	canon := canonicalPath(clean)
	if config.IsSensitiveHostPath(canon) {
		return fmt.Errorf("%s %q resolves via symlink to sensitive host path %q", field, raw, canon)
	}
	if checkPersistence && isPersistenceOrDotfilePath(canon) {
		return fmt.Errorf("%s %q resolves via symlink to protected dotfile or persistence path %q", field, raw, canon)
	}
	return nil
}

func checkNoDanglingSymlinks(target string) error {
	clean := filepath.Clean(target)
	vol := filepath.VolumeName(clean)
	rest := strings.TrimPrefix(clean, vol)
	cur := vol + string(filepath.Separator)
	for _, comp := range strings.FieldsFunc(rest, func(r rune) bool { return r == filepath.Separator || r == '/' || r == '\\' }) {
		if comp == "" {
			continue
		}
		cur = filepath.Join(cur, comp)
		info, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("cannot inspect path component %q: %w", cur, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if _, evalErr := filepath.EvalSymlinks(cur); evalErr != nil {
				return fmt.Errorf("path traverses dangling or unresolved symlink %q: %w", cur, evalErr)
			}
		}
	}
	return nil
}

func canonicalPath(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	var tail []string
	cur := clean
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(append([]string{resolved}, tail...)...)
		}
	}
}

func sameCleanPath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func isWinRoot(s string) bool {
	if len(s) < 2 || !((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z')) || s[1] != ':' {
		return false
	}
	rest := strings.Trim(strings.ReplaceAll(s[2:], `\`, "/"), "/")
	return rest == ""
}

func sensitiveUserPaths() []string {
	home, err := os.UserHomeDir()
	out := make([]string, 0, 64)
	seen := make(map[string]struct{}, 64)
	add := func(p string) {
		if strings.TrimSpace(p) == "" {
			return
		}
		p = filepath.Clean(p)
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	addWithCanon := func(p string) {
		add(p)
		add(canonicalPath(p))
	}

	if err == nil && home != "" {
		rels := []string{
			".ssh",
			".aws",
			".gnupg",
			".kube",
			".docker",
			filepath.Join(".config", "gcloud"),
			filepath.Join(".config", "gh"),
			filepath.Join("Library", "Keychains"),
			".npmrc",
			".netrc",
			".git-credentials",
			".azure",
			filepath.Join(".claude", ".credentials.json"),
			filepath.Join(".codex", "auth.json"),
			filepath.Join(".gemini", "oauth_creds.json"),
			filepath.Join(".gemini", "google_accounts.json"),
			filepath.Join(".gemini", "antigravity-cli"),
		}
		for _, rel := range rels {
			addWithCanon(filepath.Join(home, rel))
		}
	}

	// Deny ApexCode secret artifacts inside all known state dirs and $APEXCODE_STATE_DIR,
	// even if a trusted caller grants access to a sibling harnesses/ subpath.
	apexSecretArtifacts := []string{
		"vault.enc",
		"vault.key",
		"vault.key.dpapi",
		"vault_mcp.json",
		"mcp_servers.json",
		"tmp-env",
		"cef-cache",
	}
	var stateDirs []string
	if err == nil && home != "" {
		stateDirs = append(stateDirs,
			filepath.Join(home, "Library", "Application Support", "ApexCode"),
			filepath.Join(home, "Library", "Application Support", "ApexCode Canary"),
			filepath.Join(home, ".config", "ApexCode"),
			filepath.Join(home, ".config", "ApexCode Canary"),
			filepath.Join(home, "AppData", "Roaming", "ApexCode"),
			filepath.Join(home, "AppData", "Roaming", "ApexCode Canary"),
		)
	}
	if envState := strings.TrimSpace(os.Getenv("APEXCODE_STATE_DIR")); envState != "" && filepath.IsAbs(envState) {
		stateDirs = append(stateDirs, envState)
	}
	for _, sd := range stateDirs {
		for _, artifact := range apexSecretArtifacts {
			addWithCanon(filepath.Join(sd, artifact))
		}
	}
	return out
}

func persistenceAndDotfilePaths() []string {
	home, _ := os.UserHomeDir()
	var candidates []string
	if home != "" {
		for _, rel := range []string{
			".zshrc",
			".zshenv",
			".zprofile",
			".zlogin",
			".bashrc",
			".bash_profile",
			".bash_login",
			".profile",
			".gitconfig",
			filepath.Join("Library", "LaunchAgents"),
			filepath.Join(".config", "systemd"),
			filepath.Join(".local", "share", "systemd"),
			filepath.Join(".config", "autostart"),
		} {
			candidates = append(candidates, filepath.Join(home, rel))
		}
	}
	candidates = append(candidates,
		"/Library/LaunchAgents",
		"/Library/LaunchDaemons",
		"/System/Library/LaunchAgents",
		"/System/Library/LaunchDaemons",
	)
	return expandWithCanonical(candidates)
}

func isForeignPOSIXPath(s string) bool {
	return runtime.GOOS == "windows" && strings.HasPrefix(s, "/") && !filepath.IsAbs(s)
}

func isWindowsPersistenceOrDotfilePath(p string) bool {
	s := p
	if strings.HasPrefix(s, `\\?\`) || strings.HasPrefix(s, `\\.\`) {
		s = s[4:]
	}
	if len(s) < 2 || !((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z')) || s[1] != ':' || (len(s) > 2 && s[2] != '\\' && s[2] != '/') {
		return false
	}
	norm := strings.ToLower(path.Clean(strings.ReplaceAll(s[2:], `\`, "/")))
	parts := strings.Split(strings.TrimPrefix(norm, "/"), "/")
	if len(parts) < 3 || parts[0] != "users" {
		return false
	}
	joined := strings.Join(parts[2:], "/")
	for _, f := range []string{".zshrc", ".zshenv", ".zprofile", ".zlogin", ".bashrc", ".bash_profile", ".bash_login", ".profile", ".gitconfig"} {
		if joined == f || strings.HasPrefix(joined, f+"/") {
			return true
		}
	}
	for _, d := range []string{"library/launchagents", ".config/systemd", ".local/share/systemd", ".config/autostart"} {
		if joined == d || strings.HasPrefix(joined, d+"/") || strings.HasPrefix(d, joined+"/") {
			return true
		}
	}
	return false
}

func isPersistenceOrDotfilePath(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	if isForeignPOSIXPath(p) {
		clean := path.Clean(p)
		for _, sys := range []string{
			"/Library/LaunchAgents",
			"/Library/LaunchDaemons",
			"/System/Library/LaunchAgents",
			"/System/Library/LaunchDaemons",
		} {
			if clean == sys || strings.HasPrefix(clean, sys+"/") || strings.HasPrefix(sys, clean+"/") {
				return true
			}
		}
		return false
	}
	clean := filepath.Clean(p)
	canon := canonicalPath(clean)
	if isWindowsPersistenceOrDotfilePath(clean) || isWindowsPersistenceOrDotfilePath(canon) {
		return true
	}
	for _, protected := range persistenceAndDotfilePaths() {
		if isForeignPOSIXPath(protected) {
			continue
		}
		if pathsOverlap(protected, clean) || pathsOverlap(protected, canon) {
			return true
		}
	}
	return false
}

func pathsOverlap(a, b string) bool {
	return isWithinPath(a, b) || isWithinPath(b, a)
}

func isWithinPath(parent, child string) bool {
	p := filepath.Clean(parent)
	c := filepath.Clean(child)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
		c = strings.ToLower(c)
	}
	rel, err := filepath.Rel(p, c)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func expandWithCanonical(paths []string) []string {
	out := make([]string, 0, len(paths)*2)
	seen := make(map[string]struct{}, len(paths)*2)
	add := func(p string) {
		clean := filepath.Clean(p)
		if _, ok := seen[clean]; !ok {
			seen[clean] = struct{}{}
			out = append(out, clean)
		}
	}
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		if isForeignPOSIXPath(p) {
			clean := path.Clean(p)
			if _, ok := seen[clean]; !ok {
				seen[clean] = struct{}{}
				out = append(out, clean)
			}
			continue
		}
		add(p)
		add(canonicalPath(p))
	}
	return out
}

func cloneSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}
