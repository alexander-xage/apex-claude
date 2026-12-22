// Package config loads, validates, saves, and resolves static per-repo Apex configuration (.apex/config.json or
// repo-root apex.config.json), including offloaded state, workers, and skills directories.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"unicode"

	"apex/internal/exit"
	"apex/internal/store"
)

const (
	CurrentVersion   = 1
	CanonicalRelPath = ".apex/config.json"
	RootRelPath      = "apex.config.json"
	MaxConfigBytes   = 64 << 10

	WorkflowMonoHarness  = "mono-harness"
	WorkflowMultiHarness = "multi-harness"
	WorkflowMultiAgent   = "multi-agent"

	EnvLocal  = "local"
	EnvWSL    = "wsl"
	EnvTart   = "tart"
	EnvVM     = "vm"
	EnvRemote = "remote"

	HostKeyAcceptNew = "accept-new"
	HostKeyStrict    = "strict"
	HostKeyPinned    = "pinned"

	SandboxOff       = "off"
	SandboxWorkspace = "workspace"
	SandboxStrict    = "strict"

	NetworkAllow    = "allow"
	NetworkLoopback = "loopback"
	NetworkDeny     = "deny"

	HelperModeAuto     = "auto"
	HelperModeRequired = "required"
	HelperModeOff      = "off"
)

var (
	envVarNameRe      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	hostFingerprintRe = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/=]{32,64}$`)

	blockedEnvVars = map[string]struct{}{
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
		"BASH_ENV":              {},
		"ENV":                   {},
		"PROMPT_COMMAND":        {},
		"LD_PRELOAD":            {},
		"LD_LIBRARY_PATH":       {},
		"DYLD_INSERT_LIBRARIES": {},
		"DYLD_LIBRARY_PATH":     {},
		"DYLD_FRAMEWORK_PATH":   {},
		"WSLENV":                {},
	}
)

// Config is the static per-repo configuration document stored at .apex/config.json or apex.config.json.
type Config struct {
	Version     int               `json:"version"`
	Project     ProjectMeta       `json:"project,omitempty"`
	Directories DirectoriesConfig `json:"directories,omitempty"`
	Defaults    DefaultsConfig    `json:"defaults,omitempty"`
	Environment EnvironmentConfig `json:"environment,omitempty"`
}

type ProjectMeta struct {
	Name        string   `json:"name,omitempty"`
	Description string   `json:"description,omitempty"`
	Workflow    string   `json:"workflow,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}

type DirectoriesConfig struct {
	ProjectDir string `json:"projectDir,omitempty"`
	StateDir   string `json:"stateDir,omitempty"`
	WorkersDir string `json:"workersDir,omitempty"`
	SkillsDir  string `json:"skillsDir,omitempty"`
}

type DefaultsConfig struct {
	Harness string            `json:"harness,omitempty"`
	Model   string            `json:"model,omitempty"`
	Effort  string            `json:"effort,omitempty"`
	Tiers   map[string]string `json:"tiers,omitempty"`
}

// SandboxConfig configures OS-level sandboxing for commands and agents executed in an environment.
type SandboxConfig struct {
	Mode          string   `json:"mode,omitempty"`          // "" | "off" | "workspace" | "strict"
	Network       string   `json:"network,omitempty"`       // "" | "allow" | "loopback" | "deny"
	ReadOnlyPaths []string `json:"readOnlyPaths,omitempty"` // extra read-only paths
	WritablePaths []string `json:"writablePaths,omitempty"` // extra writable paths (strictly checked against IsSensitiveHostPath!)
	DenyPaths     []string `json:"denyPaths,omitempty"`     // extra denied paths
	ScrubEnv      *bool    `json:"scrubEnv,omitempty"`      // default true when sandbox active
	AllowFallback bool     `json:"allowFallback,omitempty"` // fail-closed by default (false) if OS sandbox tool unavailable
}

type EnvironmentConfig struct {
	Target           string            `json:"target,omitempty"`
	Distro           string            `json:"distro,omitempty"`
	VMName           string            `json:"vmName,omitempty"`
	Host             string            `json:"host,omitempty"`
	User             string            `json:"user,omitempty"`
	Port             int               `json:"port,omitempty"`
	WorkDir          string            `json:"workDir,omitempty"`
	Mounts           []string          `json:"mounts,omitempty"`
	CredentialID     string            `json:"credentialId,omitempty"`
	HostKeyPolicy    string            `json:"hostKeyPolicy,omitempty"`
	KnownHostsPath   string            `json:"knownHostsPath,omitempty"`
	HostFingerprint  string            `json:"hostFingerprint,omitempty"`
	ForwardMCP       *bool             `json:"forwardMcp,omitempty"`
	AutoStart        bool              `json:"autoStart,omitempty"`
	Headless         *bool             `json:"headless,omitempty"`
	EnvAllowlist     []string          `json:"envAllowlist,omitempty"`
	Sandbox          *SandboxConfig    `json:"sandbox,omitempty"`
	HelperMode       string            `json:"helperMode,omitempty"`       // "" | "auto" | "required" | "off"
	HelperPath       string            `json:"helperPath,omitempty"`       // optional guest absolute POSIX path to apex-remote
	RemoteDaemonAddr string            `json:"remoteDaemonAddr,omitempty"` // optional direct mTLS daemon host:port
	RemoteTLSCACert  string            `json:"remoteTlsCaCert,omitempty"`  // optional CA cert file path for mTLS daemon
	Metadata         map[string]string `json:"metadata,omitempty"`
}

type OffloadOptions struct {
	StateDir   string
	WorkersDir string
	CopyOnly   bool
	RootFile   bool
}

type OffloadResult struct {
	ConfigPath    string `json:"configPath"`
	OldStateDir   string `json:"oldStateDir"`
	NewStateDir   string `json:"newStateDir"`
	OldWorkersDir string `json:"oldWorkersDir,omitempty"`
	NewWorkersDir string `json:"newWorkersDir,omitempty"`
	CopiedFiles   int    `json:"copiedFiles"`
	CopyOnly      bool   `json:"copyOnly"`
}

// ValidWorkflow reports whether w is empty or a supported workflow mode.
func ValidWorkflow(w string) bool {
	switch w {
	case "", WorkflowMonoHarness, WorkflowMultiHarness, WorkflowMultiAgent:
		return true
	default:
		return false
	}
}

// ValidEnvTarget reports whether t is empty or a supported environment target.
func ValidEnvTarget(t string) bool {
	switch t {
	case "", EnvLocal, EnvWSL, EnvTart, EnvVM, EnvRemote:
		return true
	default:
		return false
	}
}

// ValidHostKeyPolicy reports whether p is empty or a supported SSH host-key verification policy.
func ValidHostKeyPolicy(p string) bool {
	switch p {
	case "", HostKeyAcceptNew, HostKeyStrict, HostKeyPinned:
		return true
	default:
		return false
	}
}

// ValidSandboxMode reports whether m is empty or a supported sandbox mode.
func ValidSandboxMode(m string) bool {
	switch m {
	case "", SandboxOff, SandboxWorkspace, SandboxStrict:
		return true
	default:
		return false
	}
}

// ValidSandboxNetwork reports whether n is empty or a supported sandbox network policy.
func ValidSandboxNetwork(n string) bool {
	switch n {
	case "", NetworkAllow, NetworkLoopback, NetworkDeny:
		return true
	default:
		return false
	}
}

// ValidHelperMode reports whether m is empty or a supported remote helper mode.
func ValidHelperMode(m string) bool {
	switch m {
	case "", HelperModeAuto, HelperModeRequired, HelperModeOff:
		return true
	default:
		return false
	}
}

// ValidateHelperPath validates an optional guest absolute POSIX path to the apex-remote binary.
func ValidateHelperPath(val string) error {
	if val == "" {
		return nil
	}
	if err := checkSingleLine("environment.helperPath", val); err != nil {
		return err
	}
	if strings.HasPrefix(val, "-") {
		return fmt.Errorf("%w: environment.helperPath must not start with '-'", exit.Corrupt)
	}
	if !strings.HasPrefix(val, "/") {
		return fmt.Errorf("%w: environment.helperPath %q must be an absolute POSIX path starting with '/'", exit.Corrupt, val)
	}
	for i := 0; i < len(val); i++ {
		c := val[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '.', '_', '/', '+', '@', '-':
			continue
		}
		return fmt.Errorf("%w: environment.helperPath contains disallowed character %q", exit.Corrupt, c)
	}
	for _, seg := range strings.Split(val, "/") {
		if seg == ".." {
			return fmt.Errorf("%w: environment.helperPath %q must not contain '..' segments", exit.Corrupt, val)
		}
	}
	if path.Clean(val) == "/" {
		return fmt.Errorf("%w: environment.helperPath %q must not be bare '/'", exit.Corrupt, val)
	}
	return nil
}

// ValidateRemoteDaemonAddr validates an optional direct mTLS remote daemon host:port address.
func ValidateRemoteDaemonAddr(val string) error {
	if val == "" {
		return nil
	}
	if err := checkSingleLine("environment.remoteDaemonAddr", val); err != nil {
		return err
	}
	host, portStr, err := net.SplitHostPort(val)
	if err != nil {
		return fmt.Errorf("%w: invalid environment.remoteDaemonAddr %q: %v", exit.Corrupt, val, err)
	}
	if host == "" {
		return fmt.Errorf("%w: environment.remoteDaemonAddr %q must include a host", exit.Corrupt, val)
	}
	if err := ValidateEnvIdentifier("environment.remoteDaemonAddr", host); err != nil {
		return err
	}
	if strings.ContainsAny(host, "@ /+~") {
		return fmt.Errorf("%w: environment.remoteDaemonAddr host %q contains disallowed character", exit.Corrupt, host)
	}
	if strings.Contains(host, ":") {
		if ip := net.ParseIP(host); ip == nil {
			return fmt.Errorf("%w: environment.remoteDaemonAddr host %q is not a valid IPv6 address", exit.Corrupt, host)
		}
	}
	if portStr == "" {
		return fmt.Errorf("%w: environment.remoteDaemonAddr %q must include a port", exit.Corrupt, val)
	}
	for i := 0; i < len(portStr); i++ {
		if portStr[i] < '0' || portStr[i] > '9' {
			return fmt.Errorf("%w: environment.remoteDaemonAddr port %q must be numeric", exit.Corrupt, portStr)
		}
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("%w: invalid environment.remoteDaemonAddr port %q (want 1..65535)", exit.Corrupt, portStr)
	}
	return nil
}

// ValidateTLSFilePath validates a TLS CA/cert file path (empty allowed).
// It rejects control characters, leading '-', '"', trailing '\', '..' escaping root, dangling symlinks,
// filesystem root, bare $HOME, sensitive dotfiles, and sensitive host credential directories.
func ValidateTLSFilePath(root, field, raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if err := checkSingleLine(field, raw); err != nil {
		return "", err
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("%w: %s must not be blank", exit.Corrupt, field)
	}
	if strings.HasPrefix(s, "-") {
		return "", fmt.Errorf("%w: %s must not start with '-'", exit.Corrupt, field)
	}
	if strings.Contains(s, `"`) {
		return "", fmt.Errorf("%w: %s must not contain double quotes", exit.Corrupt, field)
	}
	if strings.HasSuffix(s, `\`) {
		return "", fmt.Errorf("%w: %s must not end with backslash", exit.Corrupt, field)
	}
	if s == "~" || s == "~/" || s == `~\` {
		return "", fmt.Errorf("%w: %s must not be bare home directory", exit.Corrupt, field)
	}
	if !filepath.IsAbs(s) && !isForeignWindowsPath(s) && !isForeignPOSIXPath(s) && !strings.HasPrefix(s, "~/") && !strings.HasPrefix(s, `~\`) {
		relClean := path.Clean(strings.ReplaceAll(s, `\`, "/"))
		if relClean == ".." || strings.HasPrefix(relClean, "../") {
			return "", fmt.Errorf("%w: %s %q escapes repository root", exit.Corrupt, field, raw)
		}
	}
	if isForeignWindowsPath(s) {
		if isWindowsFSRoot(s) {
			return "", fmt.Errorf("%w: %s must not be filesystem root", exit.Corrupt, field)
		}
		if isSensitiveWindowsPath(s) {
			return "", fmt.Errorf("%w: %s %q points to a sensitive path", exit.Corrupt, field, raw)
		}
		if isSensitiveDotfile(strings.ReplaceAll(s[2:], `\`, "/")) {
			return "", fmt.Errorf("%w: %s %q points to a sensitive dotfile", exit.Corrupt, field, raw)
		}
		return s, nil
	}
	if isForeignPOSIXPath(s) {
		clean := path.Clean(s)
		if clean == "/" {
			return "", fmt.Errorf("%w: %s must not be filesystem root", exit.Corrupt, field)
		}
		if isSensitivePOSIXPath(clean) {
			return "", fmt.Errorf("%w: %s %q points to a sensitive path", exit.Corrupt, field, raw)
		}
		if isSensitiveDotfile(clean) {
			return "", fmt.Errorf("%w: %s %q points to a sensitive dotfile", exit.Corrupt, field, raw)
		}
		return clean, nil
	}

	resolved, err := resolveMountHostPath(root, s)
	if err != nil {
		return "", fmt.Errorf("%w: invalid %s: %v", exit.Corrupt, field, err)
	}
	if isSensitiveDotfile(resolved) {
		return "", fmt.Errorf("%w: %s %q points to a sensitive dotfile", exit.Corrupt, field, raw)
	}
	if !filepath.IsAbs(resolved) {
		return resolved, nil
	}
	if err := checkNoDanglingSymlinks(resolved); err != nil {
		return "", fmt.Errorf("%w: invalid %s: %v", exit.Corrupt, field, err)
	}
	canon := canonicalPath(resolved)
	if isSensitiveDotfile(canon) {
		return "", fmt.Errorf("%w: %s %q resolves to sensitive dotfile %q", exit.Corrupt, field, raw, canon)
	}
	if IsSensitiveHostPath(resolved) || IsSensitiveHostPath(canon) {
		return "", fmt.Errorf("%w: %s %q points to a sensitive path", exit.Corrupt, field, raw)
	}
	return resolved, nil
}

// ValidateEnvIdentifier validates distro, vmName, host, and user fields against leading flags, control characters,
// whitespace, NUL bytes, '..' segments, and shell metacharacters. Host fields reject '@', '/', '~', '+' and only
// allow '[' and ']' as an outer pair wrapping a valid IPv6 literal. Distro and vmName fields also reject '@'.
func ValidateEnvIdentifier(field, val string) error {
	if val == "" {
		return nil
	}
	if err := checkSingleLine(field, val); err != nil {
		return err
	}
	if strings.HasPrefix(val, "-") {
		return fmt.Errorf("%w: %s must not start with '-'", exit.Corrupt, field)
	}
	if strings.Contains(val, "..") {
		return fmt.Errorf("%w: %s must not contain '..'", exit.Corrupt, field)
	}
	isHost := field == "environment.host" || field == "host" || strings.HasSuffix(strings.ToLower(field), "host")
	isDistroOrVM := field == "environment.distro" || field == "distro" ||
		field == "environment.vmName" || field == "vmName" ||
		strings.HasSuffix(strings.ToLower(field), "distro") ||
		strings.HasSuffix(strings.ToLower(field), "vmname") ||
		strings.HasSuffix(strings.ToLower(field), "-vm")

	if isHost && strings.ContainsAny(val, "[]") {
		if !strings.HasPrefix(val, "[") || !strings.HasSuffix(val, "]") {
			return fmt.Errorf("%w: %s brackets must wrap a single IPv6 literal", exit.Corrupt, field)
		}
		inner := val[1 : len(val)-1]
		if strings.ContainsAny(inner, "[]") {
			return fmt.Errorf("%w: %s contains invalid IPv6 brackets", exit.Corrupt, field)
		}
		ip := net.ParseIP(inner)
		if ip == nil || !strings.Contains(inner, ":") {
			return fmt.Errorf("%w: %s bracketed value %q is not a valid IPv6 literal", exit.Corrupt, field, val)
		}
		return nil
	}

	for i := 0; i < len(val); i++ {
		c := val[i]
		if c == 0 || c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f' {
			return fmt.Errorf("%w: %s contains whitespace or control character", exit.Corrupt, field)
		}
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '.', '_', ':', '-':
			continue
		case '@':
			if !isHost && !isDistroOrVM {
				continue
			}
		case '/', '+', '~':
			if !isHost {
				continue
			}
		}
		return fmt.Errorf("%w: %s contains disallowed character %q", exit.Corrupt, field, c)
	}
	return nil
}

// ValidateGuestWorkDir validates an absolute POSIX guest path (empty allowed).
func ValidateGuestWorkDir(val string) error {
	if val == "" {
		return nil
	}
	if err := checkSingleLine("environment.workDir", val); err != nil {
		return err
	}
	if !strings.HasPrefix(val, "/") {
		return fmt.Errorf("%w: guest path %q must be an absolute POSIX path starting with '/'", exit.Corrupt, val)
	}
	for _, seg := range strings.Split(val, "/") {
		if seg == ".." {
			return fmt.Errorf("%w: guest path %q must not contain '..' segments", exit.Corrupt, val)
		}
	}
	if path.Clean(val) == "/" {
		return fmt.Errorf("%w: guest path %q must not be bare '/'", exit.Corrupt, val)
	}
	return nil
}

// ValidateEnvVarAllowlistEntry validates a forwarded environment variable name and rejects credential/injection vars.
func ValidateEnvVarAllowlistEntry(name string) error {
	if !envVarNameRe.MatchString(name) {
		return fmt.Errorf("%w: invalid environment variable name %q", exit.Corrupt, name)
	}
	if _, blocked := blockedEnvVars[strings.ToUpper(name)]; blocked {
		return fmt.Errorf("%w: environment variable %q is blocked for security reasons", exit.Corrupt, name)
	}
	return nil
}

// Find checks <root>/.apex/config.json first, then <root>/apex.config.json. It returns any existing entry
// (including directories or dangling symlinks) so Load reports non-regular files as exit.Corrupt.
func Find(root string) (string, bool) {
	for _, rel := range []string{CanonicalRelPath, RootRelPath} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if _, err := os.Lstat(p); err == nil {
			return p, true
		}
	}
	return "", false
}

// Parse decodes and validates a static config JSON document strictly.
func Parse(data []byte) (*Config, error) {
	if len(data) > MaxConfigBytes {
		return nil, fmt.Errorf("%w: config exceeds %d bytes", exit.Corrupt, MaxConfigBytes)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("%w: config must be a JSON object", exit.Corrupt)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var cfg Config
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("%w: invalid config JSON: %v", exit.Corrupt, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("%w: config must contain a single JSON object", exit.Corrupt)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Load finds, reads (bounded to MaxConfigBytes), parses, and validates the repo's static config.
// If no config file exists, it returns (nil, "", nil).
func Load(root string) (*Config, string, error) {
	p, ok := Find(root)
	if !ok {
		return nil, "", nil
	}
	info, err := os.Stat(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, p, fmt.Errorf("%w: config %s target does not exist: %v", exit.Corrupt, p, err)
		}
		return nil, p, err
	}
	if !info.Mode().IsRegular() {
		return nil, p, fmt.Errorf("%w: config %s is not a regular file", exit.Corrupt, p)
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, p, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxConfigBytes+1))
	if err != nil {
		return nil, p, err
	}
	if len(data) > MaxConfigBytes {
		return nil, p, fmt.Errorf("%w: config %s exceeds %d bytes", exit.Corrupt, p, MaxConfigBytes)
	}
	cfg, err := Parse(data)
	if err != nil {
		return nil, p, fmt.Errorf("%s: %w", p, err)
	}
	if err := cfg.validateDirsForRoot(root); err != nil {
		return nil, p, fmt.Errorf("%s: %w", p, err)
	}
	return cfg, p, nil
}

// Validate checks version, enums, port range, printable single-line strings, and directory paths.
func (c *Config) Validate() error {
	if c == nil {
		return fmt.Errorf("%w: config is nil", exit.Corrupt)
	}
	if c.Version != CurrentVersion {
		return fmt.Errorf("%w: unsupported config version %d (want %d)", exit.Corrupt, c.Version, CurrentVersion)
	}
	if !ValidWorkflow(c.Project.Workflow) {
		return fmt.Errorf("%w: invalid project.workflow %q", exit.Corrupt, c.Project.Workflow)
	}
	if !ValidEnvTarget(c.Environment.Target) {
		return fmt.Errorf("%w: invalid environment.target %q", exit.Corrupt, c.Environment.Target)
	}
	if !ValidHostKeyPolicy(c.Environment.HostKeyPolicy) {
		return fmt.Errorf("%w: invalid environment.hostKeyPolicy %q", exit.Corrupt, c.Environment.HostKeyPolicy)
	}
	if c.Environment.HostKeyPolicy == HostKeyPinned && c.Environment.HostFingerprint == "" {
		return fmt.Errorf("%w: environment.hostFingerprint is required when hostKeyPolicy is %q", exit.Corrupt, HostKeyPinned)
	}
	if c.Environment.HostFingerprint != "" {
		if err := checkSingleLine("environment.hostFingerprint", c.Environment.HostFingerprint); err != nil {
			return err
		}
		if !hostFingerprintRe.MatchString(c.Environment.HostFingerprint) {
			return fmt.Errorf("%w: invalid environment.hostFingerprint %q (want SHA256:<base64>)", exit.Corrupt, c.Environment.HostFingerprint)
		}
	}
	if c.Environment.Port < 0 || c.Environment.Port > 65535 {
		return fmt.Errorf("%w: invalid environment.port %d (want 0..65535)", exit.Corrupt, c.Environment.Port)
	}
	for _, f := range []struct {
		name string
		val  string
	}{
		{"project.name", c.Project.Name},
		{"project.description", c.Project.Description},
		{"defaults.harness", c.Defaults.Harness},
		{"defaults.model", c.Defaults.Model},
		{"defaults.effort", c.Defaults.Effort},
	} {
		if err := checkSingleLine(f.name, f.val); err != nil {
			return err
		}
	}
	for _, id := range []struct {
		name string
		val  string
	}{
		{"environment.distro", c.Environment.Distro},
		{"environment.vmName", c.Environment.VMName},
		{"environment.host", c.Environment.Host},
		{"environment.user", c.Environment.User},
	} {
		if err := ValidateEnvIdentifier(id.name, id.val); err != nil {
			return err
		}
	}
	if err := ValidateGuestWorkDir(c.Environment.WorkDir); err != nil {
		return err
	}
	if c.Environment.CredentialID != "" {
		if err := checkSingleLine("environment.credentialId", c.Environment.CredentialID); err != nil {
			return err
		}
		if strings.ContainsFunc(c.Environment.CredentialID, unicode.IsSpace) {
			return fmt.Errorf("%w: environment.credentialId must not contain whitespace", exit.Corrupt)
		}
		if strings.Contains(strings.ToUpper(c.Environment.CredentialID), "-----BEGIN") {
			return fmt.Errorf("%w: environment.credentialId must not contain raw PEM key material", exit.Corrupt)
		}
	}
	if c.Environment.KnownHostsPath != "" {
		if _, err := ValidateKnownHostsPath("", c.Environment.KnownHostsPath); err != nil {
			return err
		}
	}
	if !ValidHelperMode(c.Environment.HelperMode) {
		return fmt.Errorf("%w: invalid environment.helperMode %q", exit.Corrupt, c.Environment.HelperMode)
	}
	if err := ValidateHelperPath(c.Environment.HelperPath); err != nil {
		return err
	}
	if err := ValidateRemoteDaemonAddr(c.Environment.RemoteDaemonAddr); err != nil {
		return err
	}
	if c.Environment.RemoteTLSCACert != "" {
		if _, err := ValidateTLSFilePath("", "environment.remoteTlsCaCert", c.Environment.RemoteTLSCACert); err != nil {
			return err
		}
	}
	if c.Environment.Sandbox != nil {
		if err := validateSandboxConfig("", c.Environment.Sandbox); err != nil {
			return err
		}
		if c.Environment.Target != "" && c.Environment.Target != EnvLocal &&
			c.Environment.HelperMode == HelperModeOff &&
			(c.Environment.Sandbox.Mode == SandboxWorkspace || c.Environment.Sandbox.Mode == SandboxStrict) {
			return fmt.Errorf("%w: environment.helperMode %q is incompatible with active sandbox mode %q on target %q",
				exit.Corrupt, c.Environment.HelperMode, c.Environment.Sandbox.Mode, c.Environment.Target)
		}
	}
	for i, tag := range c.Project.Tags {
		if err := checkSingleLine(fmt.Sprintf("project.tags[%d]", i), tag); err != nil {
			return err
		}
	}
	for k, v := range c.Defaults.Tiers {
		if k == "" {
			return fmt.Errorf("%w: defaults.tiers key must not be empty", exit.Corrupt)
		}
		if err := checkSingleLine("defaults.tiers key", k); err != nil {
			return err
		}
		if err := checkSingleLine("defaults.tiers."+k, v); err != nil {
			return err
		}
	}
	if _, err := ParseMounts("", c.Environment.Mounts); err != nil {
		return err
	}
	for i, name := range c.Environment.EnvAllowlist {
		if err := ValidateEnvVarAllowlistEntry(name); err != nil {
			return fmt.Errorf("environment.envAllowlist[%d]: %w", i, err)
		}
	}
	for k, v := range c.Environment.Metadata {
		if k == "" {
			return fmt.Errorf("%w: environment.metadata key must not be empty", exit.Corrupt)
		}
		if err := checkSingleLine("environment.metadata key", k); err != nil {
			return err
		}
		if err := checkSingleLine("environment.metadata."+k, v); err != nil {
			return err
		}
	}
	for _, d := range []struct {
		name string
		val  string
	}{
		{"directories.projectDir", c.Directories.ProjectDir},
		{"directories.stateDir", c.Directories.StateDir},
		{"directories.workersDir", c.Directories.WorkersDir},
		{"directories.skillsDir", c.Directories.SkillsDir},
	} {
		if d.val == "" {
			continue
		}
		if err := validateDirField(d.name, d.val); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) validateDirsForRoot(root string) error {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	for _, d := range []struct {
		name string
		val  string
	}{
		{"directories.projectDir", c.Directories.ProjectDir},
		{"directories.stateDir", c.Directories.StateDir},
		{"directories.workersDir", c.Directories.WorkersDir},
		{"directories.skillsDir", c.Directories.SkillsDir},
	} {
		if d.val == "" {
			continue
		}
		if _, err := ResolvePath(root, d.val); err != nil {
			return fmt.Errorf("%w: invalid %s: %v", exit.Corrupt, d.name, err)
		}
	}
	if c.Environment.KnownHostsPath != "" {
		if _, err := ValidateKnownHostsPath(root, c.Environment.KnownHostsPath); err != nil {
			return err
		}
	}
	if c.Environment.RemoteTLSCACert != "" {
		if _, err := ValidateTLSFilePath(root, "environment.remoteTlsCaCert", c.Environment.RemoteTLSCACert); err != nil {
			return err
		}
	}
	if c.Environment.Sandbox != nil {
		if err := validateSandboxConfig(root, c.Environment.Sandbox); err != nil {
			return err
		}
	}
	if _, err := ParseMounts(root, c.Environment.Mounts); err != nil {
		return err
	}
	return nil
}

func validateSandboxConfig(root string, sb *SandboxConfig) error {
	if !ValidSandboxMode(sb.Mode) {
		return fmt.Errorf("%w: invalid environment.sandbox.mode %q", exit.Corrupt, sb.Mode)
	}
	if !ValidSandboxNetwork(sb.Network) {
		return fmt.Errorf("%w: invalid environment.sandbox.network %q", exit.Corrupt, sb.Network)
	}
	for i, raw := range sb.ReadOnlyPaths {
		field := fmt.Sprintf("environment.sandbox.readOnlyPaths[%d]", i)
		if err := validateSandboxPath(root, field, raw, true, false); err != nil {
			return err
		}
	}
	for i, raw := range sb.WritablePaths {
		field := fmt.Sprintf("environment.sandbox.writablePaths[%d]", i)
		if err := validateSandboxPath(root, field, raw, true, true); err != nil {
			return err
		}
	}
	for i, raw := range sb.DenyPaths {
		field := fmt.Sprintf("environment.sandbox.denyPaths[%d]", i)
		if err := validateSandboxPath(root, field, raw, false, false); err != nil {
			return err
		}
	}
	return nil
}

var (
	sandboxDotfiles = []string{
		".zshrc",
		".zshenv",
		".zprofile",
		".zlogin",
		".bashrc",
		".bash_profile",
		".bash_login",
		".profile",
		".gitconfig",
	}
	sandboxUserPersistenceDirs = []string{
		filepath.Join("Library", "LaunchAgents"),
		filepath.Join(".config", "systemd"),
		filepath.Join(".local", "share", "systemd"),
		filepath.Join(".config", "autostart"),
	}
	sandboxSystemPersistenceDirs = []string{
		"/Library/LaunchAgents",
		"/Library/LaunchDaemons",
		"/System/Library/LaunchAgents",
		"/System/Library/LaunchDaemons",
	}
)

func isWindowsPersistenceOrDotfilePath(s string) bool {
	stripped := stripWindowsExtendedPrefix(s)
	if !isWindowsDrivePrefix(stripped) {
		return false
	}
	norm := strings.ToLower(path.Clean(strings.ReplaceAll(stripped[2:], `\`, "/")))
	parts := strings.Split(strings.TrimPrefix(norm, "/"), "/")
	if len(parts) >= 3 && parts[0] == "users" {
		joined := strings.Join(parts[2:], "/")
		for _, f := range sandboxDotfiles {
			if joined == f || strings.HasPrefix(joined, f+"/") {
				return true
			}
		}
		for _, d := range []string{"library/launchagents", ".config/systemd", ".local/share/systemd", ".config/autostart"} {
			if joined == d || strings.HasPrefix(joined, d+"/") || strings.HasPrefix(d, joined+"/") {
				return true
			}
		}
	}
	return false
}

func isPersistenceOrDotfilePath(resolved string) bool {
	s := strings.TrimSpace(resolved)
	if s == "" {
		return false
	}
	if isForeignWindowsPath(s) {
		return isWindowsPersistenceOrDotfilePath(s)
	}
	if isForeignPOSIXPath(s) {
		clean := path.Clean(s)
		for _, sys := range sandboxSystemPersistenceDirs {
			if posixPathsOverlap(sys, clean) {
				return true
			}
		}
		return false
	}
	if !filepath.IsAbs(s) {
		return false
	}
	clean := filepath.Clean(s)
	canon := canonicalPath(clean)
	if isWindowsPersistenceOrDotfilePath(clean) || isWindowsPersistenceOrDotfilePath(canon) {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		homeClean := filepath.Clean(home)
		for _, f := range sandboxDotfiles {
			pClean := filepath.Join(homeClean, f)
			pCanon := canonicalPath(pClean)
			if pathsOverlap(pClean, clean) || pathsOverlap(pCanon, canon) {
				return true
			}
		}
		for _, rel := range sandboxUserPersistenceDirs {
			pClean := filepath.Join(homeClean, rel)
			pCanon := canonicalPath(pClean)
			if pathsOverlap(pClean, clean) || pathsOverlap(pCanon, canon) {
				return true
			}
		}
	}
	if runtime.GOOS != "windows" {
		for _, sys := range sandboxSystemPersistenceDirs {
			pClean := filepath.Clean(sys)
			pCanon := canonicalPath(pClean)
			if pathsOverlap(pClean, clean) || pathsOverlap(pCanon, canon) {
				return true
			}
		}
	}
	return false
}

func validateSandboxPath(root, field, raw string, checkSensitive, checkPersistence bool) error {
	if err := checkSingleLine(field, raw); err != nil {
		return err
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return fmt.Errorf("%w: %s must not be blank", exit.Corrupt, field)
	}
	if strings.HasPrefix(s, "-") {
		return fmt.Errorf("%w: %s must not start with '-'", exit.Corrupt, field)
	}
	for _, seg := range strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return fmt.Errorf("%w: %s %q must not contain '..' traversal segments", exit.Corrupt, field, raw)
		}
	}
	if isWindowsFSRoot(s) || isPOSIXFSRoot(s) || path.Clean(strings.ReplaceAll(s, `\`, "/")) == "/" {
		return fmt.Errorf("%w: %s %q must not be filesystem root", exit.Corrupt, field, raw)
	}
	if !checkSensitive {
		if filepath.IsAbs(s) && isFSRoot(filepath.Clean(s)) {
			return fmt.Errorf("%w: %s %q must not be filesystem root", exit.Corrupt, field, raw)
		}
		return nil
	}
	resolved, err := resolveMountHostPath(root, s)
	if err != nil {
		return fmt.Errorf("%w: invalid %s: %v", exit.Corrupt, field, err)
	}
	if !isForeignWindowsPath(resolved) && !isForeignPOSIXPath(resolved) && filepath.IsAbs(resolved) {
		if err := checkNoDanglingSymlinks(resolved); err != nil {
			return fmt.Errorf("%w: invalid %s: %v", exit.Corrupt, field, err)
		}
	}
	if IsSensitiveHostPath(resolved) {
		return fmt.Errorf("%w: %s %q exposes sensitive host path %q", exit.Corrupt, field, raw, resolved)
	}
	if checkPersistence && isPersistenceOrDotfilePath(resolved) {
		return fmt.Errorf("%w: %s %q targets protected dotfile or persistence path %q", exit.Corrupt, field, raw, resolved)
	}
	if !isForeignWindowsPath(resolved) && !isForeignPOSIXPath(resolved) && filepath.IsAbs(resolved) {
		canon := canonicalPath(resolved)
		if IsSensitiveHostPath(canon) {
			return fmt.Errorf("%w: %s %q resolves via symlink to sensitive host path %q", exit.Corrupt, field, raw, canon)
		}
		if checkPersistence && isPersistenceOrDotfilePath(canon) {
			return fmt.Errorf("%w: %s %q resolves via symlink to protected dotfile or persistence path %q", exit.Corrupt, field, raw, canon)
		}
	}
	return nil
}

func checkSingleLine(name, val string) error {
	if strings.ContainsFunc(val, unicode.IsControl) {
		return fmt.Errorf("%w: %s contains control characters", exit.Corrupt, name)
	}
	return nil
}

func validateDirField(name, raw string) error {
	if err := checkSingleLine(name, raw); err != nil {
		return err
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return fmt.Errorf("%w: %s must not be blank", exit.Corrupt, name)
	}
	if s == "~" || s == "~/" || s == `~\` {
		return fmt.Errorf("%w: %s must not be bare home directory", exit.Corrupt, name)
	}
	if strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return fmt.Errorf("%w: %s cannot expand home directory", exit.Corrupt, name)
		}
		s = filepath.Join(home, s[2:])
	}
	if isPOSIXFSRoot(s) || isWindowsFSRoot(s) {
		return fmt.Errorf("%w: %s must not be filesystem root", exit.Corrupt, name)
	}
	if isDriveRelativeBackslashPath(s) || (runtime.GOOS == "windows" && filepath.VolumeName(s) != "" && !filepath.IsAbs(s)) {
		return fmt.Errorf("%w: %s must not be a drive-relative path", exit.Corrupt, name)
	}
	if filepath.IsAbs(s) {
		clean := filepath.Clean(s)
		if isFSRoot(clean) || isWindowsFSRoot(clean) {
			return fmt.Errorf("%w: %s must not be filesystem root", exit.Corrupt, name)
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" && samePath(canonicalPath(clean), canonicalPath(home)) {
			return fmt.Errorf("%w: %s must not be bare home directory", exit.Corrupt, name)
		}
	}
	return nil
}

// Save validates cfg (defaulting Version 0 to CurrentVersion) and writes it atomically to apex.config.json (if
// rootFile) or .apex/config.json.
func Save(root string, cfg *Config, rootFile bool) (string, error) {
	if cfg == nil {
		return "", fmt.Errorf("%w: config is nil", exit.Corrupt)
	}
	copyCfg := *cfg
	if copyCfg.Version == 0 {
		copyCfg.Version = CurrentVersion
	}
	if err := copyCfg.Validate(); err != nil {
		return "", err
	}
	if err := copyCfg.validateDirsForRoot(root); err != nil {
		return "", err
	}
	cfg.Version = copyCfg.Version
	data, err := json.MarshalIndent(&copyCfg, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	if len(data) > MaxConfigBytes {
		return "", fmt.Errorf("%w: config exceeds %d bytes", exit.Corrupt, MaxConfigBytes)
	}
	rel := CanonicalRelPath
	if rootFile {
		rel = RootRelPath
	}
	path := filepath.Join(root, filepath.FromSlash(rel))
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := store.Write(dir, filepath.Base(path), data, os.Rename); err != nil {
		return "", err
	}
	return path, nil
}

// ResolvePath expands ~ / ~/..., resolves relative paths against root, cleans the path, and rejects empty strings,
// control characters, filesystem roots, and bare $HOME.
func ResolvePath(root, raw string) (string, error) {
	if strings.ContainsFunc(raw, unicode.IsControl) {
		return "", fmt.Errorf("%w: path contains control characters", exit.Usage)
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("%w: path must not be empty", exit.Usage)
	}
	home, homeErr := os.UserHomeDir()
	if s == "~" || s == "~/" || s == `~\` {
		return "", fmt.Errorf("%w: path must not be bare home directory", exit.Usage)
	}
	if strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		if homeErr != nil || home == "" {
			return "", fmt.Errorf("cannot expand home directory: %w", homeErr)
		}
		s = filepath.Join(home, s[2:])
	}
	if isPOSIXFSRoot(s) || isWindowsFSRoot(s) {
		return "", fmt.Errorf("%w: path %q must not be filesystem root", exit.Usage, raw)
	}
	if isForeignPOSIXPath(s) {
		return path.Clean(s), nil
	}
	if isDriveRelativeBackslashPath(s) || (runtime.GOOS == "windows" && filepath.VolumeName(s) != "" && !filepath.IsAbs(s)) {
		return "", fmt.Errorf("%w: drive-relative path %q is not allowed", exit.Usage, raw)
	}
	if !filepath.IsAbs(s) {
		if strings.TrimSpace(root) == "" {
			return "", fmt.Errorf("%w: relative path %q requires repository root", exit.Usage, raw)
		}
		s = filepath.Join(root, s)
	}
	s = filepath.Clean(s)
	if isFSRoot(s) || isWindowsFSRoot(s) {
		return "", fmt.Errorf("%w: path %q must not be filesystem root", exit.Usage, raw)
	}
	if homeErr == nil && home != "" && samePath(canonicalPath(s), canonicalPath(home)) {
		return "", fmt.Errorf("%w: path %q must not be bare home directory", exit.Usage, raw)
	}
	return s, nil
}

// ResolvedStateDir returns the resolved configured stateDir, or <root>/.apex when unset.
func ResolvedStateDir(root string, cfg *Config) (string, error) {
	if cfg != nil && strings.TrimSpace(cfg.Directories.StateDir) != "" {
		return ResolvePath(root, cfg.Directories.StateDir)
	}
	return filepath.Join(root, ".apex"), nil
}

// ResolvedWorkersDir returns the resolved configured workersDir, or <stateDir>/workers when unset.
func ResolvedWorkersDir(root string, cfg *Config) (string, error) {
	if cfg != nil && strings.TrimSpace(cfg.Directories.WorkersDir) != "" {
		return ResolvePath(root, cfg.Directories.WorkersDir)
	}
	stateDir, err := ResolvedStateDir(root, cfg)
	if err != nil {
		return "", err
	}
	return filepath.Join(stateDir, "workers"), nil
}

// ResolvedSkillsDir returns the resolved configured skillsDir, or <root>/.agents/skills when unset.
func ResolvedSkillsDir(root string, cfg *Config) (string, error) {
	if cfg != nil && strings.TrimSpace(cfg.Directories.SkillsDir) != "" {
		return ResolvePath(root, cfg.Directories.SkillsDir)
	}
	return filepath.Join(root, ".agents", "skills"), nil
}

// IsOffloaded reports whether the resolved stateDir differs from <root>/.apex or an explicit workersDir differs from
// <root>/.apex/workers.
func IsOffloaded(root string, cfg *Config) bool {
	if cfg == nil {
		return false
	}
	defaultState := canonicalPath(filepath.Join(root, ".apex"))
	if stateDir, err := ResolvedStateDir(root, cfg); err == nil && !samePath(canonicalPath(stateDir), defaultState) {
		return true
	}
	if strings.TrimSpace(cfg.Directories.WorkersDir) != "" {
		defaultWorkers := canonicalPath(filepath.Join(root, ".apex", "workers"))
		if workersDir, err := ResolvedWorkersDir(root, cfg); err == nil && !samePath(canonicalPath(workersDir), defaultWorkers) {
			return true
		}
	}
	return false
}

// OffloadState safely copies (and optionally moves) Apex state and optional workers directory to new locations and
// persists the updated static config pointer.
func OffloadState(root string, opts OffloadOptions) (OffloadResult, error) {
	if strings.TrimSpace(opts.StateDir) == "" {
		return OffloadResult{}, fmt.Errorf("%w: target stateDir is required", exit.Usage)
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return OffloadResult{}, err
	}
	absRoot = filepath.Clean(absRoot)

	cfg, existingCfgPath, err := Load(absRoot)
	if err != nil {
		return OffloadResult{}, err
	}
	oldStateDir, err := ResolvedStateDir(absRoot, cfg)
	if err != nil {
		return OffloadResult{}, err
	}
	oldWorkersDir, err := ResolvedWorkersDir(absRoot, cfg)
	if err != nil {
		return OffloadResult{}, err
	}
	newStateDir, err := ResolvePath(absRoot, opts.StateDir)
	if err != nil {
		return OffloadResult{}, err
	}

	oldStateCanon := canonicalPath(oldStateDir)
	newStateCanon := canonicalPath(newStateDir)
	oldWorkersCanon := canonicalPath(oldWorkersDir)
	defaultOldWorkersCanon := canonicalPath(filepath.Join(oldStateDir, "workers"))
	separateOldWorkers := cfg != nil && strings.TrimSpace(cfg.Directories.WorkersDir) != "" && !samePath(oldWorkersCanon, defaultOldWorkersCanon)

	canonicalCfgPath := filepath.Join(absRoot, filepath.FromSlash(CanonicalRelPath))
	canonicalCfgCanon := canonicalPath(canonicalCfgPath)
	defaultApexCanon := canonicalPath(filepath.Join(absRoot, ".apex"))
	allowOnlyConfig := ""
	if samePath(newStateCanon, defaultApexCanon) {
		allowOnlyConfig = "config.json"
	}

	if samePath(oldStateCanon, newStateCanon) {
		return OffloadResult{}, fmt.Errorf("%w: target stateDir equals current stateDir (%s)", exit.Usage, newStateDir)
	}
	if pathsOverlap(oldStateCanon, newStateCanon) {
		return OffloadResult{}, fmt.Errorf("%w: target stateDir (%s) overlaps current stateDir (%s)", exit.Usage, newStateDir, oldStateDir)
	}
	if err := ensureEmptyOrAbsentDir(newStateDir, "stateDir", allowOnlyConfig); err != nil {
		return OffloadResult{}, err
	}

	var newWorkersDir string
	moveWorkersSeparately := false
	if strings.TrimSpace(opts.WorkersDir) != "" {
		newWorkersDir, err = ResolvePath(absRoot, opts.WorkersDir)
		if err != nil {
			return OffloadResult{}, err
		}
		newWorkersCanon := canonicalPath(newWorkersDir)
		if samePath(newWorkersCanon, oldWorkersCanon) {
			return OffloadResult{}, fmt.Errorf("%w: target workersDir equals current workersDir (%s)", exit.Usage, newWorkersDir)
		}
		if pathsOverlap(oldWorkersCanon, newWorkersCanon) {
			return OffloadResult{}, fmt.Errorf("%w: target workersDir (%s) overlaps current workersDir (%s)", exit.Usage, newWorkersDir, oldWorkersDir)
		}
		if pathsOverlap(oldStateCanon, newWorkersCanon) {
			return OffloadResult{}, fmt.Errorf("%w: target workersDir (%s) overlaps current stateDir (%s)", exit.Usage, newWorkersDir, oldStateDir)
		}
		if pathsOverlap(newStateCanon, newWorkersCanon) && !samePath(newWorkersCanon, canonicalPath(filepath.Join(newStateDir, "workers"))) {
			return OffloadResult{}, fmt.Errorf("%w: target workersDir (%s) overlaps target stateDir (%s)", exit.Usage, newWorkersDir, newStateDir)
		}
		if err := ensureEmptyOrAbsentDir(newWorkersDir, "workersDir", ""); err != nil {
			return OffloadResult{}, err
		}
		moveWorkersSeparately = true
	} else if !separateOldWorkers && isWithin(oldStateCanon, oldWorkersCanon) {
		newWorkersDir = filepath.Join(newStateDir, "workers")
	} else {
		newWorkersDir = oldWorkersDir
	}

	// Refuse offloading if a separate existing workersDir would collide with the new stateDir/workers.
	if separateOldWorkers && !moveWorkersSeparately && pathsOverlap(oldWorkersCanon, newStateCanon) {
		return OffloadResult{}, fmt.Errorf("%w: target stateDir (%s) overlaps existing workersDir (%s)", exit.Usage, newStateDir, oldWorkersDir)
	}

	stateSkip := func(absPath string, _ os.DirEntry) bool {
		c := canonicalPath(absPath)
		if samePath(c, canonicalCfgCanon) {
			return true
		}
		if (moveWorkersSeparately || separateOldWorkers) && samePath(c, oldWorkersCanon) {
			return true
		}
		return false
	}

	stateCopy, err := copyDirTree(oldStateDir, newStateDir, stateSkip)
	if err != nil {
		stateCopy.rollback()
		return OffloadResult{}, err
	}

	var workersCopy copyRecord
	if moveWorkersSeparately {
		workersCopy, err = copyDirTree(oldWorkersDir, newWorkersDir, nil)
		if err != nil {
			workersCopy.rollback()
			stateCopy.rollback()
			return OffloadResult{}, err
		}
	}

	var nextCfg Config
	if cfg != nil {
		nextCfg = *cfg
	} else {
		nextCfg = Config{Version: CurrentVersion}
	}
	nextCfg.Version = CurrentVersion
	nextCfg.Directories.StateDir = newStateDir
	if moveWorkersSeparately {
		nextCfg.Directories.WorkersDir = newWorkersDir
	} else if !separateOldWorkers {
		nextCfg.Directories.WorkersDir = ""
	}

	newCfgPath, err := Save(absRoot, &nextCfg, opts.RootFile)
	if err != nil {
		workersCopy.rollback()
		stateCopy.rollback()
		return OffloadResult{}, err
	}

	if existingCfgPath != "" && !samePath(canonicalPath(existingCfgPath), canonicalPath(newCfgPath)) {
		if err := os.Remove(existingCfgPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return OffloadResult{}, fmt.Errorf("remove old config %s: %w", existingCfgPath, err)
		}
	}

	if !opts.CopyOnly {
		for _, p := range stateCopy.srcTopEntries {
			if err := os.RemoveAll(p); err != nil {
				return OffloadResult{}, fmt.Errorf("remove migrated state %s: %w", p, err)
			}
		}
		if moveWorkersSeparately {
			for _, p := range workersCopy.srcTopEntries {
				if err := os.RemoveAll(p); err != nil {
					return OffloadResult{}, fmt.Errorf("remove migrated worker state %s: %w", p, err)
				}
			}
			// Remove empty old workers dir if it is safe to do so.
			_ = os.Remove(oldWorkersDir)
		}
		// Remove empty old state dir if it no longer holds anything (e.g., config.json stays in .apex/).
		_ = os.Remove(oldStateDir)
	}

	res := OffloadResult{
		ConfigPath:    newCfgPath,
		OldStateDir:   oldStateDir,
		NewStateDir:   newStateDir,
		OldWorkersDir: oldWorkersDir,
		NewWorkersDir: newWorkersDir,
		CopiedFiles:   stateCopy.copiedFiles + workersCopy.copiedFiles,
		CopyOnly:      opts.CopyOnly,
	}
	return res, nil
}

func ensureEmptyOrAbsentDir(dir, label, allowOnlyRegularFile string) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: target %s (%s) must not be a symlink", exit.Usage, label, dir)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: target %s (%s) exists and is not a directory", exit.Usage, label, dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	if allowOnlyRegularFile != "" && len(entries) == 1 && entries[0].Name() == allowOnlyRegularFile {
		eInfo, err := os.Lstat(filepath.Join(dir, entries[0].Name()))
		if err == nil && eInfo.Mode().IsRegular() {
			return nil
		}
	}
	return fmt.Errorf("%w: target %s (%s) is not empty", exit.Usage, label, dir)
}

type copyRecord struct {
	dstRoot        string
	createdDstRoot bool
	createdEntries []string
	srcTopEntries  []string
	copiedFiles    int
}

func (r copyRecord) rollback() {
	if r.dstRoot == "" {
		return
	}
	if r.createdDstRoot {
		_ = os.RemoveAll(r.dstRoot)
		return
	}
	for _, p := range r.createdEntries {
		_ = os.RemoveAll(p)
	}
}

func copyDirTree(srcRoot, dstRoot string, skip func(absPath string, d os.DirEntry) bool) (copyRecord, error) {
	rec := copyRecord{dstRoot: dstRoot}
	srcInfo, err := os.Lstat(srcRoot)
	if errors.Is(err, fs.ErrNotExist) {
		if _, derr := os.Lstat(dstRoot); errors.Is(derr, fs.ErrNotExist) {
			if mkErr := os.MkdirAll(dstRoot, 0o755); mkErr != nil {
				return rec, mkErr
			}
			rec.createdDstRoot = true
		}
		return rec, nil
	}
	if err != nil {
		return rec, err
	}
	if srcInfo.Mode()&os.ModeSymlink != 0 || !srcInfo.IsDir() {
		return rec, fmt.Errorf("%w: source %s is not a real directory", exit.Corrupt, srcRoot)
	}

	if _, derr := os.Lstat(dstRoot); errors.Is(derr, fs.ErrNotExist) {
		if mkErr := os.MkdirAll(dstRoot, 0o755); mkErr != nil {
			return rec, mkErr
		}
		rec.createdDstRoot = true
	}

	srcCanon := canonicalPath(srcRoot)
	var walk func(srcDir, dstDir string, depth int) error
	walk = func(srcDir, dstDir string, depth int) error {
		entries, err := os.ReadDir(srcDir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			srcPath := filepath.Join(srcDir, entry.Name())
			if skip != nil && skip(srcPath, entry) {
				continue
			}
			dstPath := filepath.Join(dstDir, entry.Name())
			info, err := os.Lstat(srcPath)
			if err != nil {
				return err
			}
			if depth == 0 {
				rec.srcTopEntries = append(rec.srcTopEntries, srcPath)
				rec.createdEntries = append(rec.createdEntries, dstPath)
			}
			mode := info.Mode()
			switch {
			case mode&os.ModeSymlink != 0:
				target, err := os.Readlink(srcPath)
				if err != nil {
					return err
				}
				resolvedCanon, err := resolveSymlinkWithin(srcRoot, srcCanon, srcDir, srcPath, target)
				if err != nil {
					return err
				}
				linkTarget := target
				if filepath.IsAbs(target) {
					rel, err := filepath.Rel(canonicalPath(srcDir), resolvedCanon)
					if err != nil {
						return fmt.Errorf("%w: cannot relocate symlink %s: %v", exit.Corrupt, srcPath, err)
					}
					linkTarget = rel
				}
				if err := os.Symlink(linkTarget, dstPath); err != nil {
					return err
				}
				rec.copiedFiles++
			case info.IsDir():
				if err := os.MkdirAll(dstPath, mode.Perm()|0o700); err != nil {
					return err
				}
				if err := walk(srcPath, dstPath, depth+1); err != nil {
					return err
				}
				if err := os.Chmod(dstPath, mode.Perm()); err != nil {
					return err
				}
			case mode.IsRegular():
				if err := copyFile(srcPath, dstPath, mode.Perm()); err != nil {
					return err
				}
				rec.copiedFiles++
			default:
				return fmt.Errorf("%w: refusing to copy special file %s", exit.Corrupt, srcPath)
			}
		}
		return nil
	}
	if err := walk(srcRoot, dstRoot, 0); err != nil {
		return rec, err
	}
	return rec, nil
}

func copyFile(srcPath, dstPath string, perm fs.FileMode) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(dst, src)
	if syncErr := dst.Sync(); copyErr == nil {
		copyErr = syncErr
	}
	if closeErr := dst.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		_ = os.Remove(dstPath)
		return copyErr
	}
	return nil
}

const maxSymlinkHops = 40

// resolveSymlinkWithin resolves a symlink target component-by-component using Lstat/Readlink, rejecting cycles
// (> maxSymlinkHops or revisited symlink) and any intermediate or final hop outside srcCanon (even if dangling).
func resolveSymlinkWithin(srcRoot, srcCanon, srcDir, linkPath, initialTarget string) (string, error) {
	if initialTarget == "" {
		return "", fmt.Errorf("%w: refusing to copy empty symlink %s", exit.Corrupt, linkPath)
	}
	srcRootClean := filepath.Clean(srcRoot)
	srcDirCanon := canonicalPath(srcDir)
	linkCanon := filepath.Join(srcDirCanon, filepath.Base(linkPath))

	hops := 0
	visited := map[string]bool{pathKey(linkCanon): true}

	cur := srcDirCanon
	var queue []string
	if filepath.IsAbs(initialTarget) {
		rest, ok := rebaseToSrcCanon(initialTarget, srcCanon, srcRootClean)
		if !ok {
			return "", fmt.Errorf("%w: refusing to copy symlink %s escaping %s", exit.Corrupt, linkPath, srcRoot)
		}
		cur = srcCanon
		queue = rest
	} else {
		queue = splitPathComponents(initialTarget)
	}

	for len(queue) > 0 {
		comp := queue[0]
		queue = queue[1:]
		switch comp {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			if !isWithin(srcCanon, cur) {
				return "", fmt.Errorf("%w: refusing to copy symlink %s escaping %s", exit.Corrupt, linkPath, srcRoot)
			}
			continue
		}

		next := filepath.Join(cur, comp)
		if !isWithin(srcCanon, next) {
			return "", fmt.Errorf("%w: refusing to copy symlink %s escaping %s", exit.Corrupt, linkPath, srcRoot)
		}
		info, err := os.Lstat(next)
		if errors.Is(err, fs.ErrNotExist) {
			cur = next
			continue
		}
		if err != nil {
			return "", fmt.Errorf("%w: cannot inspect symlink target %s from %s: %v", exit.Corrupt, next, linkPath, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			hops++
			if hops > maxSymlinkHops {
				return "", fmt.Errorf("%w: refusing to copy symlink %s: too many levels of symbolic links", exit.Corrupt, linkPath)
			}
			key := pathKey(next)
			if visited[key] {
				return "", fmt.Errorf("%w: refusing to copy circular symlink %s", exit.Corrupt, linkPath)
			}
			visited[key] = true

			subTarget, err := os.Readlink(next)
			if err != nil {
				return "", fmt.Errorf("%w: cannot read symlink %s: %v", exit.Corrupt, next, err)
			}
			if subTarget == "" {
				return "", fmt.Errorf("%w: refusing to copy empty symlink %s", exit.Corrupt, next)
			}
			if filepath.IsAbs(subTarget) {
				rest, ok := rebaseToSrcCanon(subTarget, srcCanon, srcRootClean)
				if !ok {
					return "", fmt.Errorf("%w: refusing to copy symlink %s escaping %s", exit.Corrupt, linkPath, srcRoot)
				}
				cur = srcCanon
				queue = append(rest, queue...)
			} else {
				queue = append(splitPathComponents(subTarget), queue...)
			}
			continue
		}
		cur = next
	}
	return cur, nil
}

func rebaseToSrcCanon(absTarget, srcCanon, srcRootClean string) ([]string, bool) {
	tRoot, tParts := splitAbsComponents(absTarget)
	for _, base := range []string{srcCanon, srcRootClean} {
		bRoot, bParts := splitAbsComponents(base)
		if !samePath(tRoot, bRoot) || len(tParts) < len(bParts) {
			continue
		}
		matched := true
		for i := range bParts {
			if pathKey(tParts[i]) != pathKey(bParts[i]) {
				matched = false
				break
			}
		}
		if matched {
			return append([]string(nil), tParts[len(bParts):]...), true
		}
	}
	return nil, false
}

func splitAbsComponents(p string) (string, []string) {
	vol := filepath.VolumeName(p)
	root := vol + string(filepath.Separator)
	rest := strings.TrimPrefix(p, vol)
	return root, splitPathComponents(rest)
}

func splitPathComponents(p string) []string {
	var parts []string
	for _, part := range strings.FieldsFunc(p, func(r rune) bool {
		return r == filepath.Separator || r == '/' || r == '\\'
	}) {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

func pathKey(p string) string {
	c := filepath.Clean(p)
	if runtime.GOOS == "windows" {
		return strings.ToLower(c)
	}
	return c
}

func isFSRoot(clean string) bool {
	return filepath.Dir(clean) == clean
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
			parts := append([]string{resolved}, tail...)
			return filepath.Join(parts...)
		}
	}
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func isWithin(parent, child string) bool {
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

func pathsOverlap(a, b string) bool {
	return isWithin(a, b) || isWithin(b, a)
}
