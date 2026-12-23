package acp

import (
	"os"
	"path/filepath"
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

func TestWithFallbackPathEnrichesThinPathAndDeduplicates(t *testing.T) {
	extraA := t.TempDir()
	extraB := t.TempDir()
	in := []string{
		"HOME=/Users/dev",
		"Path=" + extraA + string(os.PathListSeparator) + "/usr/bin",
	}

	got := WithFallbackPath(in, extraA, extraB)
	var pathEntry string
	pathCount := 0
	for _, kv := range got {
		k, _, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(k, "PATH") {
			pathEntry = kv
			pathCount++
		}
	}
	if pathCount != 1 {
		t.Fatalf("expected exactly 1 PATH entry, got %d in %v", pathCount, got)
	}
	if !strings.HasPrefix(pathEntry, "Path=") {
		t.Fatalf("expected original PATH key casing preserved, got %q", pathEntry)
	}
	_, val, _ := strings.Cut(pathEntry, "=")
	parts := filepath.SplitList(val)
	if len(parts) < 3 || parts[0] != filepath.Clean(extraA) || parts[1] != filepath.Clean("/usr/bin") {
		t.Fatalf("existing PATH order not preserved: %v", parts)
	}
	seenExtraA := 0
	seenExtraB := 0
	for _, p := range parts {
		if p == filepath.Clean(extraA) {
			seenExtraA++
		}
		if p == filepath.Clean(extraB) {
			seenExtraB++
		}
	}
	if seenExtraA != 1 || seenExtraB != 1 {
		t.Fatalf("expected deduplicated extraDirs (A=%d, B=%d) in %v", seenExtraA, seenExtraB, parts)
	}
}

func TestEnrichedEnvironStripsAmbientKeysAndEnrichesPath(t *testing.T) {
	extra := t.TempDir()
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-must-not-leak")
	t.Setenv("PATH", "/usr/bin:/bin")

	got := EnrichedEnviron(extra)
	joined := strings.Join(got, "\n")
	if strings.Contains(joined, "ANTHROPIC_API_KEY=") {
		t.Fatalf("EnrichedEnviron leaked ANTHROPIC_API_KEY: %v", got)
	}
	var pathVal string
	for _, kv := range got {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "PATH") {
			pathVal = v
		}
	}
	parts := filepath.SplitList(pathVal)
	foundExtra := false
	for _, p := range parts {
		if p == filepath.Clean(extra) {
			foundExtra = true
		}
	}
	if !foundExtra {
		t.Fatalf("EnrichedEnviron PATH missing %q: %q", extra, pathVal)
	}
}
