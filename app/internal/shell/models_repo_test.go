package shell

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"apex/app/internal/acp"
)

func TestModelRepositoryDiscoveryDriftAndCustomModels(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "ApexCode")
	hm := NewHarnessManager(stateDir, nil)

	// Mark claude as installed with a dummy binary so ResolveLaunch succeeds.
	binPath := filepath.Join(t.TempDir(), "claude-acp")
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	hm.mu.Lock()
	hm.installs["claude"] = persistedHarnessInstall{Installed: true, BinPath: binPath}
	hm.mu.Unlock()

	// Initial list has curated models before any probe.
	snap0 := hm.ListModels()
	if snap0.Path != filepath.Join(stateDir, "models.json") {
		t.Fatalf("unexpected repo path: %q", snap0.Path)
	}
	if len(snap0.Providers) != 3 {
		t.Fatalf("expected 3 providers, got %d", len(snap0.Providers))
	}

	// Add a custom model and verify it persists.
	snapCustom, err := hm.AddCustomModel("claude", "claude-custom-lab", "Claude Lab")
	if err != nil {
		t.Fatalf("AddCustomModel: %v", err)
	}
	foundCustom := false
	for _, p := range snapCustom.Providers {
		if p.HarnessID == "claude" {
			for _, rm := range p.Models {
				if rm.ID == "claude-custom-lab" && rm.Source == ModelSourceCustom {
					foundCustom = true
				}
			}
		}
	}
	if !foundCustom {
		t.Fatalf("expected custom model in claude catalog")
	}

	// Probe 1: live ACP reports 2 models.
	hm.probeModels = func(_ context.Context, _ acp.AgentConfig) (*acp.SessionModelState, error) {
		return &acp.SessionModelState{
			CurrentModelID: "claude-sonnet-4-6",
			AvailableModels: []acp.ModelInfo{
				{ModelID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6"},
				{ModelID: "claude-opus-4-6:high", Name: "Claude Opus 4.6 High"},
			},
		}, nil
	}
	snap1, err := hm.DiscoverModels(context.Background(), "claude")
	if err != nil {
		t.Fatalf("DiscoverModels probe 1: %v", err)
	}
	var claude1 ProviderModelCatalog
	for _, p := range snap1.Providers {
		if p.HarnessID == "claude" {
			claude1 = p
		}
	}
	if claude1.DriftDetected {
		t.Fatalf("first probe should not flag drift")
	}
	if claude1.CurrentModelID != "claude-sonnet-4-6" || len(claude1.Models) != 3 {
		t.Fatalf("expected 2 ACP + 1 custom models, got %+v", claude1)
	}

	// Probe 2: ACP drops opus and adds haiku -> drift detected!
	hm.probeModels = func(_ context.Context, _ acp.AgentConfig) (*acp.SessionModelState, error) {
		return &acp.SessionModelState{
			CurrentModelID: "claude-sonnet-4-6",
			AvailableModels: []acp.ModelInfo{
				{ModelID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6"},
				{ModelID: "claude-haiku-4-5", Name: "Claude Haiku 4.5"},
			},
		}, nil
	}
	snap2, err := hm.DiscoverModels(context.Background(), "claude")
	if err != nil {
		t.Fatalf("DiscoverModels probe 2: %v", err)
	}
	var claude2 ProviderModelCatalog
	for _, p := range snap2.Providers {
		if p.HarnessID == "claude" {
			claude2 = p
		}
	}
	if !claude2.DriftDetected || claude2.DriftSummary == "" {
		t.Fatalf("expected drift detected on probe 2, got %+v", claude2)
	}

	// Remove custom model.
	snap3, err := hm.RemoveCustomModel("claude", "claude-custom-lab")
	if err != nil {
		t.Fatalf("RemoveCustomModel: %v", err)
	}
	for _, p := range snap3.Providers {
		if p.HarnessID == "claude" {
			for _, rm := range p.Models {
				if rm.ID == "claude-custom-lab" {
					t.Fatalf("custom model should have been removed")
				}
			}
		}
	}
}
