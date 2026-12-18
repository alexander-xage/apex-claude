package shell

import (
	"testing"

	"apex/app/internal/acp"
)

func TestMergeConfigOptionModels(t *testing.T) {
	opts := []acp.ConfigOption{
		{
			ID:           "model",
			Category:     "model",
			Type:         "select",
			CurrentValue: "gpt-5-codex",
			Options: []acp.ConfigOptionValue{
				{Value: "gpt-5-codex", Name: "GPT-5 Codex"},
				{Value: "o3", Name: "o3"},
			},
		},
		{
			ID:           "thought_level",
			Category:     "thought_level",
			Type:         "select",
			CurrentValue: "medium",
			Options: []acp.ConfigOptionValue{
				{Value: "low", Name: "Low"},
				{Value: "medium", Name: "Medium"},
				{Value: "high", Name: "High"},
			},
		},
	}
	merged := mergeConfigOptionModels(nil, opts)
	if merged == nil {
		t.Fatal("expected non-nil merged model state")
	}
	if merged.CurrentModelID != "gpt-5-codex" {
		t.Fatalf("currentModelId = %q, want gpt-5-codex", merged.CurrentModelID)
	}
	scanned, current := scanACPModels(merged, "2026-12-15T00:00:00Z")
	if current != "gpt-5-codex" {
		t.Fatalf("scanned current = %q, want gpt-5-codex", current)
	}
	if len(scanned) != 2 {
		t.Fatalf("scanned models len = %d, want 2 (%+v)", len(scanned), scanned)
	}
	if len(scanned[0].Efforts) != 3 {
		t.Fatalf("expected 3 efforts folded on first model, got %+v", scanned[0].Efforts)
	}
}

func TestManagedHarnessPackagesUseAgentClientProtocolScope(t *testing.T) {
	claude, ok := specByID("claude")
	if !ok || claude.installKind != "claude-sdk" || claude.npmPackage != "@anthropic-ai/claude-agent-sdk" {
		t.Fatalf("claude spec = %+v", claude)
	}
	codex, ok := specByID("codex")
	if !ok || codex.npmPackage != "@agentclientprotocol/codex-acp" {
		t.Fatalf("codex spec = %+v", codex)
	}
}
