package shell

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"apex/app/internal/acp"
)

func TestModelRepositoryPerAccountDiscoveryEffortFilteringAndEnableToggle(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "ApexCode")
	hm := NewHarnessManager(stateDir, nil)

	binPath := filepath.Join(t.TempDir(), "agy-acp")
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	hm.mu.Lock()
	hm.installs["agy"] = persistedHarnessInstall{Installed: true, BinPath: binPath}
	hm.mu.Unlock()

	acc1, err := hm.AddAccount("agy", "Personal")
	if err != nil {
		t.Fatalf("AddAccount Personal: %v", err)
	}
	acc2, err := hm.AddAccount("agy", "Work")
	if err != nil {
		t.Fatalf("AddAccount Work: %v", err)
	}

	// Initial list has NO curated/seeded models before discovery.
	snap0 := hm.ListModels()
	for _, p := range snap0.Providers {
		if len(p.Models) != 0 {
			t.Fatalf("expected 0 curated models for %s before discovery, got %+v", p.HarnessID, p.Models)
		}
	}

	// Reject standalone effort levels in AddCustomModel.
	for _, bad := range []string{"high", "Medium", "xhigh", "max", "default"} {
		if _, err := hm.AddCustomModel("agy", acc1.ID, bad, ""); !errors.Is(err, ErrEffortOnlyModelID) {
			t.Fatalf("expected ErrEffortOnlyModelID for %q, got %v", bad, err)
		}
	}

	// Probe acc1 (Personal): reports effort variants of gemini-4-neon + effort-only junk.
	hm.probeModels = func(_ context.Context, _ acp.AgentConfig) (*acp.SessionModelState, error) {
		return &acp.SessionModelState{
			CurrentModelID: "gemini-4-neon-medium",
			AvailableModels: []acp.ModelInfo{
				{ModelID: "gemini-4-neon-high", Name: "Gemini 4 Neon (High)"},
				{ModelID: "gemini-4-neon-xhigh", Name: "Gemini 4 Neon (XHigh)"},
				{ModelID: "gemini-4-neon-medium", Name: "Gemini 4 Neon (Medium)"},
				{ModelID: "gemini-4-neon-low", Name: "Gemini 4 Neon (Low)"},
				{ModelID: "high", Name: "High"},
			},
		}, nil
	}
	if _, err := hm.DiscoverModels(context.Background(), "agy", acc1.ID); err != nil {
		t.Fatalf("DiscoverModels acc1: %v", err)
	}

	// Probe acc2 (Work): reports a different model (gemini-4-carbon).
	hm.probeModels = func(_ context.Context, _ acp.AgentConfig) (*acp.SessionModelState, error) {
		return &acp.SessionModelState{
			CurrentModelID: "gemini-4-carbon-high",
			AvailableModels: []acp.ModelInfo{
				{ModelID: "gemini-4-carbon-high", Name: "Gemini 4 Carbon (High)"},
			},
		}, nil
	}
	if _, err := hm.DiscoverModels(context.Background(), "agy", acc2.ID); err != nil {
		t.Fatalf("DiscoverModels acc2: %v", err)
	}

	// Disable gemini-4-neon on acc1 and verify state persists across a re-probe.
	if _, err := hm.SetModelEnabled("agy", acc1.ID, "gemini-4-neon", false); err != nil {
		t.Fatalf("SetModelEnabled: %v", err)
	}
	hm.probeModels = func(_ context.Context, _ acp.AgentConfig) (*acp.SessionModelState, error) {
		return &acp.SessionModelState{
			CurrentModelID: "gemini-4-neon-medium",
			AvailableModels: []acp.ModelInfo{
				{ModelID: "gemini-4-neon-medium", Name: "Gemini 4 Neon (Medium)"},
				{ModelID: "gemini-4-neon-low", Name: "Gemini 4 Neon (Low)"},
				{ModelID: "gemini-4-neon-high", Name: "Gemini 4 Neon (High)"},
				{ModelID: "gemini-4-neon-xhigh", Name: "Gemini 4 Neon (XHigh)"},
			},
		}, nil
	}
	snapAcc1, err := hm.DiscoverModels(context.Background(), "agy", acc1.ID)
	if err != nil {
		t.Fatalf("re-probe acc1: %v", err)
	}
	var activeAgy ProviderModelCatalog
	for _, p := range snapAcc1.Providers {
		if p.HarnessID == "agy" {
			activeAgy = p
		}
	}
	wantEfforts := []string{"low", "medium", "high", "xhigh"}
	if activeAgy.AccountID != acc1.ID || len(activeAgy.Models) != 1 || activeAgy.Models[0].Enabled || !slices.Equal(activeAgy.Models[0].Efforts, wantEfforts) {
		t.Fatalf("expected acc1 active catalog with disabled gemini-4-neon, got %+v", activeAgy)
	}

	// Switching active account to acc2 immediately switches active provider models to Work's catalog!
	if err := hm.SetActiveAccount("agy", acc2.ID); err != nil {
		t.Fatalf("SetActiveAccount acc2: %v", err)
	}
	snapAcc2 := hm.ListModels()
	for _, p := range snapAcc2.Providers {
		if p.HarnessID == "agy" {
			if p.AccountID != acc2.ID || len(p.Models) != 1 || p.Models[0].ID != "gemini-4-carbon" || !p.Models[0].Enabled {
				t.Fatalf("expected acc2 catalog with enabled gemini-4-carbon, got %+v", p)
			}
		}
	}
}
