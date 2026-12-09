package shell

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHarnessManagerInstallAndMultiAccountIsolation(t *testing.T) {
	stateDir := t.TempDir()
	mgr := NewHarnessManager(stateDir, nil)

	// Stub npm install to create the expected managed binary.
	mgr.runCmd = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name != "npm" {
			t.Fatalf("unexpected command %q", name)
		}
		var prefix string
		for i := 0; i < len(args)-1; i++ {
			if args[i] == "--prefix" {
				prefix = args[i+1]
			}
		}
		bin := filepath.Join(prefix, "node_modules", ".bin", "claude-agent-acp")
		if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 0.23.1\n"), 0o755); err != nil {
			return nil, err
		}
		return []byte("installed"), nil
	}
	var launchedCmd string
	mgr.openGUI = func(cmd string) error {
		launchedCmd = cmd
		return nil
	}

	// Before install, ResolveLaunch must fail with ErrHarnessNotInstalled.
	if _, err := mgr.ResolveLaunch("claude", ""); !errors.Is(err, ErrHarnessNotInstalled) {
		t.Fatalf("ResolveLaunch before install = %v, want ErrHarnessNotInstalled", err)
	}

	// Install claude harness (creates default account automatically).
	status, err := mgr.InstallHarness(context.Background(), "claude", "")
	if err != nil {
		t.Fatalf("InstallHarness(claude): %v", err)
	}
	if !status.Installed || len(status.Accounts) != 1 || !status.Accounts[0].Active {
		t.Fatalf("unexpected status after install: %+v", status)
	}
	defaultAcc := status.Accounts[0]

	// Add a second account ("Work") and set an API key on it.
	workAcc, err := mgr.AddAccount("claude", "Work")
	if err != nil {
		t.Fatalf("AddAccount(Work): %v", err)
	}
	if err := mgr.SetAccountAPIKey("claude", workAcc.ID, "sk-ant-work-secret"); err != nil {
		t.Fatalf("SetAccountAPIKey: %v", err)
	}
	if err := mgr.SetActiveAccount("claude", workAcc.ID); err != nil {
		t.Fatalf("SetActiveAccount: %v", err)
	}

	// Verify Work account resolves with isolated CLAUDE_CONFIG_DIR and its API key,
	// while Default account resolves with its own CLAUDE_CONFIG_DIR and no API key.
	workCfg, err := mgr.ResolveLaunch("claude", "")
	if err != nil {
		t.Fatalf("ResolveLaunch(active=Work): %v", err)
	}
	workEnv := strings.Join(workCfg.Env, "\n")
	if !strings.Contains(workEnv, "CLAUDE_CONFIG_DIR="+workAcc.ConfigDir) || !strings.Contains(workEnv, "ANTHROPIC_API_KEY=sk-ant-work-secret") {
		t.Fatalf("Work env missing isolation/key:\n%s", workEnv)
	}

	defCfg, err := mgr.ResolveLaunch("claude", defaultAcc.ID)
	if err != nil {
		t.Fatalf("ResolveLaunch(Default): %v", err)
	}
	defEnv := strings.Join(defCfg.Env, "\n")
	if !strings.Contains(defEnv, "CLAUDE_CONFIG_DIR="+defaultAcc.ConfigDir) || strings.Contains(defEnv, "ANTHROPIC_API_KEY=") {
		t.Fatalf("Default env leaked Work key:\n%s", defEnv)
	}

	// LaunchAccountSignIn exports isolated CLAUDE_CONFIG_DIR.
	res, err := mgr.LaunchAccountSignIn("claude", workAcc.ID)
	if err != nil || !res.Launched || !strings.Contains(launchedCmd, workAcc.ConfigDir) {
		t.Fatalf("LaunchAccountSignIn = %+v, err=%v, cmd=%q", res, err, launchedCmd)
	}

	// Reload from disk and verify persistence.
	reloaded := NewHarnessManager(stateDir, nil)
	var claudeStatus *ManagedHarnessStatus
	for _, s := range reloaded.ListHarnesses() {
		if s.ID == "claude" {
			cp := s
			claudeStatus = &cp
		}
	}
	if claudeStatus == nil || !claudeStatus.Installed || claudeStatus.ActiveAccountID != workAcc.ID || len(claudeStatus.Accounts) != 2 {
		t.Fatalf("reloaded claude status = %+v", claudeStatus)
	}

	// Uninstall removes binary but preserves accounts.
	if err := reloaded.UninstallHarness("claude"); err != nil {
		t.Fatalf("UninstallHarness: %v", err)
	}
	if _, err := reloaded.ResolveLaunch("claude", ""); !errors.Is(err, ErrHarnessNotInstalled) {
		t.Fatalf("ResolveLaunch after uninstall = %v, want ErrHarnessNotInstalled", err)
	}
}
