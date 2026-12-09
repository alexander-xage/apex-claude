package shell

import (
	"strings"
	"testing"

	"apex/app/internal/acp"
)

func TestSplitModelAndEffort(t *testing.T) {
	cases := []struct {
		rawModel   string
		rawEffort  string
		wantModel  string
		wantEffort string
	}{
		{"claude-sonnet-4-6", "high", "claude-sonnet-4-6", "high"},
		{"claude-sonnet-4-6:high", "", "claude-sonnet-4-6", "high"},
		{"Gemini 4 Neon (Medium)", "", "Gemini 4 Neon", "medium"},
		{"o3-xhigh", "", "o3", "xhigh"},
		{"claude-opus-4-6:low", "max", "claude-opus-4-6", "max"},
		{"claude-sonnet-4-6", "", "claude-sonnet-4-6", ""},
		{"", "medium", "", "medium"},
	}
	for _, tc := range cases {
		m, e := SplitModelAndEffort(tc.rawModel, tc.rawEffort)
		if m != tc.wantModel || e != tc.wantEffort {
			t.Errorf("SplitModelAndEffort(%q, %q) = (%q, %q), want (%q, %q)",
				tc.rawModel, tc.rawEffort, m, e, tc.wantModel, tc.wantEffort)
		}
	}
}

func TestApplyModelAndEffort(t *testing.T) {
	cfg := acp.AgentConfig{ID: "claude", Command: "claude-agent-acp"}
	out, m, e := ApplyModelAndEffort(cfg, "claude-opus-4-6:high", "")
	if m != "claude-opus-4-6" || e != "high" {
		t.Fatalf("got (%q, %q), want (claude-opus-4-6, high)", m, e)
	}
	joined := strings.Join(out.Env, "\n")
	if !strings.Contains(joined, "ANTHROPIC_MODEL=claude-opus-4-6") || !strings.Contains(joined, "CLAUDE_CODE_EFFORT_LEVEL=high") {
		t.Fatalf("missing claude model/effort env:\n%s", joined)
	}
}
