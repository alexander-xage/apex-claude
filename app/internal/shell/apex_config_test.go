package shell

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"apex/internal/config"
)

func TestApexProjectConfigAndOffload(t *testing.T) {
	isolateGit(t)
	root := newApexRepo(t, realTemp(t), true)
	s, rec := newApexSvc(t, root)
	wsRec := &recorder{}
	s.workspaces.emitter = wsRec

	// 1. Initially no static config exists.
	snap, err := s.GetProjectConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Exists || snap.Offloaded || snap.ConfigPath != "" || snap.Config.Version != config.CurrentVersion {
		t.Fatalf("initial GetProjectConfig = %+v", snap)
	}
	if snap.ResolvedStateDir != filepath.Join(root, ".apex") {
		t.Fatalf("initial ResolvedStateDir = %q", snap.ResolvedStateDir)
	}

	// 2. SaveProjectConfig writes .apex/config.json and emits workspaces changed.
	saveReq := SaveProjectConfigRequest{
		RepoPath: root,
		Config: config.Config{
			Version: config.CurrentVersion,
			Project: config.ProjectMeta{
				Name:     "demo",
				Workflow: config.WorkflowMultiHarness,
			},
			Defaults: config.DefaultsConfig{
				Harness: "codex",
				Model:   "o4-mini",
				Effort:  "high",
			},
			Environment: config.EnvironmentConfig{
				Target: config.EnvWSL,
				Distro: "Ubuntu",
			},
		},
		UseRootFile: false,
	}
	saved, err := s.SaveProjectConfig(saveReq)
	if err != nil {
		t.Fatal(err)
	}
	if !saved.Exists || saved.UseRootFile || saved.ConfigPath != filepath.Join(root, ".apex", "config.json") {
		t.Fatalf("saved = %+v", saved)
	}
	if saved.Config.Environment.Target != config.EnvWSL || saved.Config.Defaults.Harness != "codex" {
		t.Fatalf("saved config mismatch: %+v", saved.Config)
	}
	if len(wsRec.workspaces) == 0 || wsRec.workspaces[len(wsRec.workspaces)-1][0].EnvTarget != config.EnvWSL {
		t.Fatalf("expected workspaces emit with envTarget=wsl, got %+v", wsRec.workspaces)
	}

	// 3. Switching to root-level apex.config.json removes old .apex/config.json.
	saveReq.UseRootFile = true
	switched, err := s.SaveProjectConfig(saveReq)
	if err != nil {
		t.Fatal(err)
	}
	if !switched.UseRootFile || switched.ConfigPath != filepath.Join(root, "apex.config.json") {
		t.Fatalf("switched = %+v", switched)
	}
	if _, err := os.Stat(filepath.Join(root, ".apex", "config.json")); !os.IsNotExist(err) {
		t.Fatalf("expected old .apex/config.json removed, stat err = %v", err)
	}

	// 4. Add a ledger item locally, then offload state to external dir.
	if _, err := s.AddLedgerItem(root, "orch", "task", "before offload"); err != nil {
		t.Fatal(err)
	}
	offloadState := filepath.Join(realTemp(t), "ext-state")
	offloadWorkers := filepath.Join(realTemp(t), "ext-workers")
	offRes, err := s.OffloadApexState(OffloadApexStateRequest{
		RepoPath:         root,
		TargetStateDir:   offloadState,
		TargetWorkersDir: offloadWorkers,
		UseRootFile:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !offRes.Offloaded || offRes.CopiedFiles == 0 || offRes.NewStateDir != offloadState || offRes.NewWorkersDir != offloadWorkers {
		t.Fatalf("offload result = %+v", offRes)
	}
	if offRes.ConfigPath != filepath.Join(root, "apex.config.json") {
		t.Fatalf("offload ConfigPath = %q", offRes.ConfigPath)
	}

	// 5. Overview reads offloaded stateDir, agents, config metadata.
	ov, err := s.GetRepoOverview(root)
	if err != nil {
		t.Fatal(err)
	}
	if !ov.Offloaded || ov.StatePath != offloadState || ov.EnvTarget != config.EnvWSL || ov.ConfigError != "" {
		t.Fatalf("overview after offload = %+v", ov)
	}
	if len(ov.Agents) != 1 || ov.Agents[0].Agent != "orch" || ov.Agents[0].Counts.Open != 1 {
		t.Fatalf("overview agents after offload = %+v", ov.Agents)
	}

	// 6. Watcher detects external edit in offloaded ledger and in config file.
	watchedRoot, err := s.WatchRepo(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.UnwatchRepo(root) })

	skip := len(rec.all())
	extItem := filepath.Join(offloadState, "ledger", "orch", "002.md")
	writeT(t, extItem, "---\nid: 2\ntitle: external\nkind: task\nstatus: open\ncreated: 2026-01-01\n---\n\nbody\n")
	rec.waitEvent(t, skip, ApexChangedEvent{RepoPath: watchedRoot, Scope: ScopeLedger})

	skip = len(rec.all())
	cfgBytes, err := os.ReadFile(offRes.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	if err := os.WriteFile(offRes.ConfigPath, append(cfgBytes, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	rec.waitEvent(t, skip, ApexChangedEvent{RepoPath: watchedRoot, Scope: ScopeAll})

	// 7. Corrupt config surfaces configError cleanly on GetRepoOverview and GetProjectConfig without crashing.
	if err := os.WriteFile(offRes.ConfigPath, []byte(`{"version":999,"bogus":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ovCorrupt, err := s.GetRepoOverview(root)
	if err != nil {
		t.Fatalf("GetRepoOverview should surface configError, not fail: %v", err)
	}
	if !strings.HasPrefix(ovCorrupt.ConfigError, "["+CodeCorrupt+"]") {
		t.Fatalf("expected ConfigError coded with [%s], got %+v", CodeCorrupt, ovCorrupt)
	}
	snapCorrupt, err := s.GetProjectConfig(root)
	if err != nil {
		t.Fatalf("GetProjectConfig should surface error in snapshot, not fail: %v", err)
	}
	if snapCorrupt.Error == "" || !snapCorrupt.Exists {
		t.Fatalf("expected corrupt snapshot Error populated, got %+v", snapCorrupt)
	}
	_ = slices.Clone(rec.all())
}

func TestApexWorkspaceBoundaryOnConfigMethods(t *testing.T) {
	isolateGit(t)
	root := newApexRepo(t, realTemp(t), false)
	outside := newApexRepo(t, realTemp(t), false)
	s, _ := newApexSvc(t, root)

	_, err := s.GetProjectConfig(outside)
	wantCode(t, err, CodeOutsideWorkspace)
	_, err = s.SaveProjectConfig(SaveProjectConfigRequest{RepoPath: outside, Config: config.Config{Version: 1}})
	wantCode(t, err, CodeOutsideWorkspace)
	_, err = s.OffloadApexState(OffloadApexStateRequest{RepoPath: outside, TargetStateDir: filepath.Join(realTemp(t), "x")})
	wantCode(t, err, CodeOutsideWorkspace)
}
