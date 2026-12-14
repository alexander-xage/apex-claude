package acp

import (
	"os"
	"strings"
	"testing"
)

func TestSanitizeEnvStripsAmbientAPIKeys(t *testing.T) {
	in := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/Users/dev",
		"ANTHROPIC_API_KEY=sk-ant-ambient",
		"anthropic_auth_token=tok-ambient",
		"CLAUDE_API_KEY=sk-claude-ambient",
		"OPENAI_API_KEY=sk-openai-ambient",
		"CODEX_API_KEY=sk-codex-ambient",
		"GEMINI_API_KEY=gem-ambient",
		"GOOGLE_API_KEY=goog-ambient",
		"GOOGLE_GENAI_API_KEY=genai-ambient",
		"ANTIGRAVITY_API_KEY=agy-ambient",
		"CLAUDECODE=1",
		"CLAUDE_CODE_ENTRYPOINT=cli",
		"CLAUDE_CODE_SESSION_ID=sess-123",
		"CLAUDE_AGENT_SDK_VERSION=0.1.0",
		"CLAUDE_CONFIG_DIR=/tmp/claude",
	}

	got := SanitizeEnv(in)
	joined := strings.Join(got, "\n")

	for _, forbidden := range []string{
		"ANTHROPIC_API_KEY=",
		"anthropic_auth_token=",
		"CLAUDE_API_KEY=",
		"OPENAI_API_KEY=",
		"CODEX_API_KEY=",
		"GEMINI_API_KEY=",
		"GOOGLE_API_KEY=",
		"GOOGLE_GENAI_API_KEY=",
		"ANTIGRAVITY_API_KEY=",
		"CLAUDECODE=",
		"CLAUDE_CODE_ENTRYPOINT=",
		"CLAUDE_CODE_SESSION_ID=",
		"CLAUDE_AGENT_SDK_VERSION=",
	} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("SanitizeEnv leaked %q in %v", forbidden, got)
		}
	}

	for _, kept := range []string{
		"PATH=/usr/bin:/bin",
		"HOME=/Users/dev",
		"CLAUDE_CONFIG_DIR=/tmp/claude",
	} {
		if !strings.Contains(joined, kept) {
			t.Fatalf("SanitizeEnv dropped %q from %v", kept, got)
		}
	}
}

func TestScrubAmbientAPIKeyEnv(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-ambient-test")
	t.Setenv("OPENAI_API_KEY", "sk-openai-ambient-test")
	t.Setenv("APEXCODE_KEEP_ME", "yes")

	ScrubAmbientAPIKeyEnv()

	if v := os.Getenv("ANTHROPIC_API_KEY"); v != "" {
		t.Fatalf("expected ANTHROPIC_API_KEY scrubbed, got %q", v)
	}
	if v := os.Getenv("OPENAI_API_KEY"); v != "" {
		t.Fatalf("expected OPENAI_API_KEY scrubbed, got %q", v)
	}
	if v := os.Getenv("APEXCODE_KEEP_ME"); v != "yes" {
		t.Fatalf("expected unrelated env preserved, got %q", v)
	}
}
