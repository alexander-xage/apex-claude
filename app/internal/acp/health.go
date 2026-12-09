package acp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// HealthStatus classifies a harness's non-intrusive readiness check.
type HealthStatus string

const (
	HealthReady      HealthStatus = "ready"
	HealthMissing    HealthStatus = "missing"
	HealthAuthNeeded HealthStatus = "auth-needed"
	HealthError      HealthStatus = "error"
)

// DefaultHealthTimeout bounds each harness probe so CheckHealth never stalls the UI.
const DefaultHealthTimeout = 2 * time.Second

// maxProbeOutputBytes bounds stdout/stderr captured from `<binary> --version`.
const maxProbeOutputBytes = 4 << 10

// HarnessHealth is the result of probing one registered ACP harness.
type HarnessHealth struct {
	ID      string       `json:"id"`
	Name    string       `json:"name"`
	Badge   string       `json:"badge"`
	Status  HealthStatus `json:"status"`
	Path    string       `json:"path"`
	Version string       `json:"version"`
	Detail  string       `json:"detail"`
}

// HealthOptions customizes CheckHealth for deterministic unit tests; zero fields use production defaults.
type HealthOptions struct {
	Timeout   time.Duration
	Agents    func() []AgentConfig
	Lookup    func(id string) (AgentConfig, error)
	Getenv    func(key string) string
	HomeDir   string
	ConfigDir string
	HasHome   bool // when true, HomeDir/ConfigDir are used as-is (even if empty) without falling back to os.User*Dir
}

// CheckHealth probes every registered harness concurrently with a bounded per-harness timeout. It never launches an
// interactive login, never runs package-runner wrappers (npx/bunx/uvx), and never mutates user configuration.
func CheckHealth(ctx context.Context, opts ...HealthOptions) []HarnessHealth {
	var opt HealthOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	if opt.Timeout <= 0 {
		opt.Timeout = DefaultHealthTimeout
	}
	if opt.Agents == nil {
		opt.Agents = Agents
	}
	if opt.Lookup == nil {
		opt.Lookup = Lookup
	}
	if opt.Getenv == nil {
		opt.Getenv = os.Getenv
	}
	if !opt.HasHome {
		if opt.HomeDir == "" {
			opt.HomeDir, _ = os.UserHomeDir()
		}
		if opt.ConfigDir == "" {
			opt.ConfigDir, _ = os.UserConfigDir()
		}
	}

	list := opt.Agents()
	out := make([]HarnessHealth, len(list))
	var wg sync.WaitGroup
	for i, agent := range list {
		wg.Add(1)
		go func(idx int, a AgentConfig) {
			defer wg.Done()
			out[idx] = probeOneHarness(ctx, a, opt)
		}(i, agent)
	}
	wg.Wait()
	return out
}

func probeOneHarness(ctx context.Context, a AgentConfig, opt HealthOptions) HarnessHealth {
	base := HarnessHealth{
		ID:    a.ID,
		Name:  a.Name,
		Badge: a.Badge,
	}
	resolved, err := opt.Lookup(a.ID)
	if err != nil {
		base.Status = HealthMissing
		base.Detail = err.Error()
		return base
	}
	binPath := strings.TrimSpace(resolved.Command)
	if binPath == "" {
		base.Status = HealthMissing
		base.Detail = "no command configured"
		return base
	}
	base.Path = binPath

	if runner, blocked := isNetworkRunner(binPath); blocked {
		base.Status = HealthError
		base.Detail = fmt.Sprintf("refusing to execute package runner wrapper %q during health check", runner)
		return base
	}

	version, rawOut, probeErr, timedOut := runVersionProbe(ctx, binPath, opt.Timeout)
	if timedOut {
		base.Status = HealthError
		base.Detail = fmt.Sprintf("version probe timed out after %s", opt.Timeout)
		return base
	}
	if probeErr != nil {
		if mentionsAuthNeeded(rawOut) {
			base.Status = HealthAuthNeeded
			base.Detail = firstCleanLine(rawOut, probeErr.Error())
			return base
		}
		base.Status = HealthError
		base.Detail = firstCleanLine(rawOut, probeErr.Error())
		return base
	}

	base.Version = version
	if authed, hint := checkAuthHint(a.ID, opt.Getenv, opt.HomeDir, opt.ConfigDir); !authed {
		base.Status = HealthAuthNeeded
		base.Detail = hint
		return base
	}
	base.Status = HealthReady
	base.Detail = "ready"
	return base
}

func isNetworkRunner(path string) (string, bool) {
	name := strings.ToLower(filepath.Base(path))
	for _, ext := range []string{".exe", ".cmd", ".bat", ".ps1"} {
		name = strings.TrimSuffix(name, ext)
	}
	switch name {
	case "npx", "npm", "pnpm", "yarn", "bunx", "uvx", "pipx":
		return name, true
	default:
		return "", false
	}
}

func runVersionProbe(parent context.Context, binPath string, timeout time.Duration) (version, combined string, err error, timedOut bool) {
	probeCtx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	cmd := exec.CommandContext(probeCtx, binPath, "--version")
	cmd.Stdin = nil // /dev/null: never block on interactive terminal reads
	cmd.Env = append(os.Environ(), "CI=1", "NO_COLOR=1", "TERM=dumb")
	setProcAttr(cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return kill(cmd.Process)
	}
	cmd.WaitDelay = 100 * time.Millisecond

	var stdout, stderr cappedBuffer
	stdout.max = maxProbeOutputBytes
	stderr.max = maxProbeOutputBytes
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	runErr := cmd.Run()
	outStr := stdout.String()
	errStr := stderr.String()
	combined = strings.TrimSpace(outStr + "\n" + errStr)

	if errors.Is(probeCtx.Err(), context.DeadlineExceeded) && parent.Err() == nil {
		return "", combined, probeCtx.Err(), true
	}
	if runErr != nil {
		return "", combined, runErr, false
	}
	ver := firstCleanLine(outStr, firstCleanLine(errStr, ""))
	return ver, combined, nil, false
}

// checkAuthHint checks non-intrusive env and file-existence indicators only (never reading secret values or mutating
// files).
func checkAuthHint(id string, getenv func(string) string, homeDir, configDir string) (bool, string) {
	hasEnv := func(keys ...string) bool {
		for _, k := range keys {
			if strings.TrimSpace(getenv(k)) != "" {
				return true
			}
		}
		return false
	}
	hasPath := func(paths ...string) bool {
		for _, p := range paths {
			if p == "" {
				continue
			}
			if _, err := os.Stat(p); err == nil {
				return true
			}
		}
		return false
	}
	joinIf := func(base string, elems ...string) string {
		if strings.TrimSpace(base) == "" {
			return ""
		}
		return filepath.Join(append([]string{base}, elems...)...)
	}

	switch id {
	case "agy":
		if hasEnv("ANTIGRAVITY_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY") ||
			hasPath(
				joinIf(homeDir, ".gemini", "antigravity-cli"),
				joinIf(homeDir, ".gemini", "oauth_creds.json"),
				joinIf(homeDir, ".gemini", "google_accounts.json"),
				joinIf(homeDir, ".antigravity"),
				joinIf(configDir, "agy"),
				joinIf(configDir, "antigravity"),
			) {
			return true, ""
		}
		return false, "no Antigravity credentials detected; sign in with agy in a terminal"

	case "claude":
		claudeCfg := strings.TrimSpace(getenv("CLAUDE_CONFIG_DIR"))
		if hasEnv("ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX") ||
			hasPath(
				joinIf(claudeCfg, ".credentials.json"),
				joinIf(claudeCfg, "settings.json"),
				joinIf(homeDir, ".claude", ".credentials.json"),
				joinIf(homeDir, ".claude.json"),
				joinIf(configDir, "claude", ".credentials.json"),
			) {
			return true, ""
		}
		return false, "no Anthropic API key or Claude login detected; run claude login or set ANTHROPIC_API_KEY"

	case "codex":
		codexHome := strings.TrimSpace(getenv("CODEX_HOME"))
		if hasEnv("OPENAI_API_KEY", "CODEX_API_KEY") ||
			hasPath(
				joinIf(codexHome, "auth.json"),
				joinIf(homeDir, ".codex", "auth.json"),
				joinIf(configDir, "codex", "auth.json"),
			) {
			return true, ""
		}
		return false, "no OpenAI API key or ~/.codex/auth.json detected; run codex login or set OPENAI_API_KEY"

	case "gemini":
		if hasEnv("GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_GENAI_USE_VERTEXAI") ||
			hasPath(
				joinIf(homeDir, ".gemini", "oauth_creds.json"),
				joinIf(homeDir, ".gemini", "google_accounts.json"),
				joinIf(configDir, "gcloud", "application_default_credentials.json"),
			) {
			return true, ""
		}
		return false, "no GEMINI_API_KEY or ~/.gemini credentials detected; authenticate with gemini in a terminal"

	default:
		return true, ""
	}
}

func mentionsAuthNeeded(output string) bool {
	low := strings.ToLower(output)
	for _, needle := range []string{
		"not logged in",
		"authentication required",
		"please log in",
		"api key required",
		"missing api key",
		"unauthorized",
	} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}

func firstCleanLine(s, fallback string) string {
	cleaned := stripANSI(s)
	for _, line := range strings.Split(cleaned, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		return truncateRunes(line, 120)
	}
	return truncateRunes(strings.TrimSpace(fallback), 120)
}

func stripANSI(s string) string {
	if !strings.ContainsRune(s, '\x1b') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	inEsc := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inEsc {
			if (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') {
				inEsc = false
			}
			continue
		}
		if ch == '\x1b' {
			inEsc = true
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	n := 0
	for i := range s {
		if n == maxRunes {
			return s[:i] + "…"
		}
		n++
	}
	return s
}

type cappedBuffer struct {
	buf bytes.Buffer
	max int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	rem := c.max - c.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			p = p[:rem]
		}
		_, _ = c.buf.Write(p)
	}
	return origLen, nil
}

func (c *cappedBuffer) String() string { return c.buf.String() }
