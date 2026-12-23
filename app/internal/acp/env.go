package acp

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// AmbientAPIKeyEnvVars lists provider API key environment variables that ApexCode and its spawned ACP
// subprocesses must never inherit from the ambient shell/OS environment. Explicit per-account keys
// configured inside ApexCode are still injected via AgentConfig.Env when requested.
var AmbientAPIKeyEnvVars = []string{
	"ANTHROPIC_API_KEY",
	"ANTHROPIC_AUTH_TOKEN",
	"CLAUDE_API_KEY",
	"OPENAI_API_KEY",
	"CODEX_API_KEY",
	"GEMINI_API_KEY",
	"GOOGLE_API_KEY",
	"GOOGLE_GENAI_API_KEY",
	"ANTIGRAVITY_API_KEY",
	"XAI_API_KEY",
	"OPENROUTER_API_KEY",
}

// InheritedSessionEnvVars lists parent coding-agent session variables that must never bleed into
// child ACP subprocesses (prevents inheriting a parent session's entrypoint or session tokens).
var InheritedSessionEnvVars = []string{
	"CLAUDECODE",
	"CLAUDE_CODE_SESSION_ID",
	"CLAUDE_CODE_ENTRYPOINT",
	"CLAUDE_CODE_MESSAGING_TOKEN",
	"CLAUDE_AGENT_SDK_VERSION",
	"CLAUDE_CODE_SSE_PORT",
}

// IsAmbientAPIKeyEnv reports whether name matches one of AmbientAPIKeyEnvVars (case-insensitively).
func IsAmbientAPIKeyEnv(name string) bool {
	trimmed := strings.TrimSpace(name)
	for _, blocked := range AmbientAPIKeyEnvVars {
		if strings.EqualFold(trimmed, blocked) {
			return true
		}
	}
	return false
}

func isInheritedSessionEnv(name string) bool {
	trimmed := strings.TrimSpace(name)
	for _, blocked := range InheritedSessionEnvVars {
		if strings.EqualFold(trimmed, blocked) {
			return true
		}
	}
	return false
}

// SanitizedEnviron returns os.Environ() with all AmbientAPIKeyEnvVars removed.
func SanitizedEnviron() []string {
	return SanitizeEnv(os.Environ())
}

// SanitizeEnv returns a copy of env with all AmbientAPIKeyEnvVars and InheritedSessionEnvVars removed.
func SanitizeEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if ok && (IsAmbientAPIKeyEnv(key) || isInheritedSessionEnv(key)) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// ScrubAmbientAPIKeyEnv unsets all AmbientAPIKeyEnvVars from the current process environment so neither
// the ApexCode desktop app nor any child process it spawns can accidentally read ambient API keys.
func ScrubAmbientAPIKeyEnv() {
	for _, entry := range os.Environ() {
		key, _, ok := strings.Cut(entry, "=")
		if ok && IsAmbientAPIKeyEnv(key) {
			_ = os.Unsetenv(key)
		}
	}
}

// WithFallbackPath returns a copy of env with its PATH entry enriched by extraDirs followed by
// FallbackDirs(), preserving existing PATH entries first and deduplicating all entries.
// Existing PATH variable name casing (e.g. "Path" on Windows) is preserved.
func WithFallbackPath(env []string, extraDirs ...string) []string {
	return withPathDirs(env, append(append([]string(nil), extraDirs...), FallbackDirs()...)...)
}

func withPathDirs(env []string, appendDirs ...string) []string {
	pathKey := "PATH"
	pathVal := ""
	pathIdx := -1
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		key, val, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(key, "PATH") {
			if pathIdx < 0 {
				pathKey = key
				pathIdx = len(out)
				out = append(out, entry)
			}
			// Match exec.Cmd semantics where a later PATH entry overrides an earlier one.
			pathVal = val
			continue
		}
		out = append(out, entry)
	}

	seen := make(map[string]bool)
	var merged []string
	addDir := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" {
			return
		}
		clean := filepath.Clean(d)
		norm := clean
		if runtime.GOOS == "windows" {
			norm = strings.ToLower(clean)
		}
		if seen[norm] {
			return
		}
		seen[norm] = true
		merged = append(merged, clean)
	}

	for _, d := range filepath.SplitList(pathVal) {
		addDir(d)
	}
	for _, d := range appendDirs {
		addDir(d)
	}

	joined := pathKey + "=" + strings.Join(merged, string(os.PathListSeparator))
	if pathIdx >= 0 {
		out[pathIdx] = joined
	} else {
		out = append(out, joined)
	}
	return out
}

// EnrichedEnviron returns SanitizedEnviron() with PATH enriched by extraDirs and FallbackDirs(),
// ensuring GUI-launched subprocesses (and `#!/usr/bin/env node` shims like npm, codex-acp, codex)
// resolve user-installed runtimes even when the parent app inherited a thin OS launchd PATH.
func EnrichedEnviron(extraDirs ...string) []string {
	return WithFallbackPath(SanitizedEnviron(), extraDirs...)
}
