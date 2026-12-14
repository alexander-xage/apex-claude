package acp

import (
	"os"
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
