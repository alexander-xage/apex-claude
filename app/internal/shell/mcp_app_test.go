package shell

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"apex/app/internal/envexec"
	"apex/app/internal/mcpbroker"
	"apex/internal/config"
)

func TestAppControlMCPToolsAndPassiveGuide(t *testing.T) {
	stateDir := t.TempDir()
	wsDir := t.TempDir()

	rec := &recorder{}
	stateStore := NewStateStore(stateDir)
	t.Cleanup(stateStore.Close)
	mcpStore := NewMCPStore(stateDir)
	reg := NewWorkspaceRegistry(rec)
	if err := reg.Seed(wsDir); err != nil {
		t.Fatal(err)
	}
	wsID := reg.List()[0].ID

	host := &fakeHost{}
	winMgr := NewWindowManager(host, "ApexCode")
	t.Cleanup(winMgr.Shutdown)

	m := NewSessionManager(rec, reg)
	m.lookup = cp5Lookup
	m.AttachStore(stateStore)
	m.SetMCPStore(mcpStore)
	if err := m.StartMCPBroker(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Shutdown)
	winMgr.SetThreads(m)

	appSvc := NewAppService(winMgr, wsDir)
	appSvc.SetStateStore(stateStore, reg, rec)
	appSvc.SetMCPStore(mcpStore)
	m.SetAppService(appSvc)

	guideFile := InstallAppGuide(stateDir)
	if guideFile == "" {
		t.Fatal("InstallAppGuide returned empty path")
	}
	if data, err := os.ReadFile(guideFile); err != nil || !strings.Contains(string(data), "# ApexCode Agent Guide") {
		t.Fatalf("APEXCODE_GUIDE.md missing or invalid: %v", err)
	}

	caller, err := m.CreateThread(CreateThreadRequest{WorkspaceID: wsID, Title: "Agent", Harness: "fake", Cwd: wsDir})
	if err != nil {
		t.Fatal(err)
	}
	waitThreadIdle(t, m, caller.ThreadID, 5*time.Second)

	// 1. Self-prompting via send_message remains strictly blocked.
	if _, err := m.SendMessage(context.Background(), caller.ThreadID, mcpbroker.SendMessageArgs{
		To:   caller.ThreadID,
		Body: "self prompt",
	}); err == nil {
		t.Fatal("expected self-prompting send_message to be rejected")
	}

	// 2. configure_settings updates partial prefs and persists.
	theme := ThemeLightTUI
	fontSz := 16
	scale := 1.25
	collapsed := true
	cfgRes, err := m.ConfigureSettings(context.Background(), caller.ThreadID, mcpbroker.ConfigureSettingsArgs{
		Theme:                &theme,
		FontSize:             &fontSz,
		UIScale:              &scale,
		LeftSidebarCollapsed: &collapsed,
	})
	if err != nil {
		t.Fatalf("ConfigureSettings: %v", err)
	}
	gotPrefs, ok := cfgRes.UIPrefs.(UIPrefs)
	if !ok || gotPrefs.Theme != ThemeLightTUI || gotPrefs.FontSize != 16 || gotPrefs.UIScale != 1.25 || !gotPrefs.LeftSidebarCollapsed {
		t.Fatalf("unexpected UIPrefs: %+v", cfgRes.UIPrefs)
	}

	// 3. manage_mcp_servers saves, redacts secrets in output, toggles, and deletes.
	mcpRes, err := m.ManageMCPServers(context.Background(), caller.ThreadID, mcpbroker.ManageMCPServersArgs{
		Action:    "save",
		Name:      "github",
		Transport: "stdio",
		Command:   "npx",
		Args:      []string{"-y", "@modelcontextprotocol/server-github"},
		Env:       map[string]string{"GITHUB_TOKEN": "ghp_supersecret"},
	})
	if err != nil {
		t.Fatalf("ManageMCPServers save: %v", err)
	}
	srvs, ok := mcpRes.Servers.([]GlobalMCPServer)
	if !ok || len(srvs) != 1 || srvs[0].Env["GITHUB_TOKEN"] != "***" {
		t.Fatalf("expected redacted secret in ManageMCPServers response, got %+v", mcpRes.Servers)
	}
	// Real store retains the unredacted secret for ACP injection.
	if mcpStore.List()[0].Env["GITHUB_TOKEN"] != "ghp_supersecret" {
		t.Fatalf("store secret was corrupted")
	}

	// 4. manage_app_window spawns secondary, focuses, and refuses closing main.
	winRes, err := m.ManageAppWindow(context.Background(), caller.ThreadID, mcpbroker.ManageAppWindowArgs{
		Action: "spawn_secondary",
		Title:  "Secondary",
	})
	if err != nil || !winRes.OK {
		t.Fatalf("ManageAppWindow spawn_secondary: %v (%+v)", err, winRes)
	}
	if _, err := m.ManageAppWindow(context.Background(), caller.ThreadID, mcpbroker.ManageAppWindowArgs{
		Action:   "close_window",
		WindowID: MainID,
	}); err == nil {
		t.Fatal("expected close_window(main) to be refused")
	}

	// 5. get_app_state returns live state with guide path and redacted MCP secrets.
	stateRes, err := m.GetAppState(context.Background(), caller.ThreadID)
	if err != nil {
		t.Fatalf("GetAppState: %v", err)
	}
	if stateRes.GuidePath != filepath.Join(stateDir, AppGuideFilename) {
		t.Fatalf("GuidePath = %q", stateRes.GuidePath)
	}

	// 6. read_apexcode_guide returns specific topic or full guide passively.
	guideSettings, err := m.ReadApexCodeGuide(context.Background(), caller.ThreadID, mcpbroker.ReadApexCodeGuideArgs{
		Topic: "settings",
	})
	if err != nil {
		t.Fatalf("ReadApexCodeGuide: %v", err)
	}
	if guideSettings.Topic != "settings" || !strings.Contains(guideSettings.Content, "configure_settings") {
		t.Fatalf("unexpected guide topic response: %+v", guideSettings)
	}
	if strings.Contains(guideSettings.Content, "## Keyboard Shortcuts") {
		t.Fatalf("topic=settings leaked other sections")
	}

	// 7. open_file resolves relative path against caller cwd, validates existence, and emits EventOpenFile.
	sampleFile := filepath.Join(wsDir, "notes.md")
	if err := os.WriteFile(sampleFile, []byte("# hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	openRes, err := m.OpenFile(context.Background(), caller.ThreadID, mcpbroker.OpenFileArgs{
		Path:  "notes.md",
		Mode:  "split",
		Title: "Notes",
	})
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	wantFile, _ := filepath.EvalSymlinks(sampleFile)
	wantDir, _ := filepath.EvalSymlinks(wsDir)
	if !openRes.OK || openRes.Path != wantFile || openRes.RootPath != wantDir || openRes.IsDir || openRes.Mode != "split" {
		t.Fatalf("unexpected OpenFile result: %+v (want path=%q root=%q)", openRes, wantFile, wantDir)
	}
	if _, err := m.OpenFile(context.Background(), caller.ThreadID, mcpbroker.OpenFileArgs{
		Path: "does-not-exist.txt",
	}); err == nil {
		t.Fatal("expected OpenFile to reject nonexistent path")
	}
}

func TestIsolatedThreadMCPBoundaryEnforcement(t *testing.T) {
	stateDir := t.TempDir()
	rec := &recorder{}
	stateStore := NewStateStore(stateDir)
	t.Cleanup(stateStore.Close)
	mcpStore := NewMCPStore(stateDir)
	reg := NewWorkspaceRegistry(rec)
	reg.branch = func(string) string { return "main" }

	// Workspace A: local sandboxed.
	sbxDir := realTemp(t)
	if _, err := config.Save(sbxDir, &config.Config{
		Version: config.CurrentVersion,
		Environment: config.EnvironmentConfig{
			Target: config.EnvLocal,
			Sandbox: &config.SandboxConfig{
				Mode:          config.SandboxWorkspace,
				AllowFallback: true,
			},
		},
	}, false); err != nil {
		t.Fatal(err)
	}
	sbxWS, err := reg.Add(AddWorkspaceRequest{Name: "sbx-ws", Roots: []string{sbxDir}})
	if err != nil {
		t.Fatal(err)
	}
	insideFile := filepath.Join(sbxDir, "inside.txt")
	if err := os.WriteFile(insideFile, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Workspace B: local unsandboxed.
	plainDir := realTemp(t)
	plainWS, err := reg.Add(AddWorkspaceRequest{Name: "plain-ws", Roots: []string{plainDir}})
	if err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(plainDir, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Workspace C: non-local VM.
	vmDir := realTemp(t)
	if _, err := config.Save(vmDir, &config.Config{
		Version: config.CurrentVersion,
		Environment: config.EnvironmentConfig{
			Target:  config.EnvVM,
			Host:    "10.0.0.44",
			User:    "dev",
			WorkDir: "/srv/vm",
		},
	}, false); err != nil {
		t.Fatal(err)
	}
	vmWS, err := reg.Add(AddWorkspaceRequest{Name: "vm-ws", Roots: []string{vmDir}})
	if err != nil {
		t.Fatal(err)
	}

	envMgr := envexec.NewManagerWithRunner(stateDir, nil, rec, &stubEnvRunner{}, "darwin")
	t.Cleanup(envMgr.Shutdown)

	m := NewSessionManager(rec, reg)
	m.lookup = cp5Lookup
	m.branch = func(string) string { return "main" }
	m.AttachStore(stateStore)
	m.SetMCPStore(mcpStore)
	m.SetEnvManager(envMgr)
	if err := m.StartMCPBroker(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Shutdown)

	// Launch a plain unsandboxed thread in Workspace B.
	plainThread, err := m.CreateThread(CreateThreadRequest{WorkspaceID: plainWS.ID, Title: "Plain", Harness: "fake", Cwd: plainDir})
	if err != nil {
		t.Fatal(err)
	}
	waitThreadIdle(t, m, plainThread.ThreadID, 5*time.Second)

	// Launch a sandboxed thread in Workspace A.
	sbxThread, err := m.CreateThread(CreateThreadRequest{WorkspaceID: sbxWS.ID, Title: "Sandboxed", Harness: "fake", Cwd: sbxDir})
	if err != nil {
		t.Fatal(err)
	}
	waitThreadIdle(t, m, sbxThread.ThreadID, 5*time.Second)

	// Register a synthetic non-local VM thread in Workspace C.
	vmThread := m.newThread("t-vm-iso", vmWS.ID, "VM")
	vmThread.cwd = vmDir
	vmThread.envTarget = config.EnvVM
	m.regMu.Lock()
	m.threads[vmThread.id] = vmThread
	m.order = append(m.order, vmThread)
	m.regMu.Unlock()

	// 1. Sandboxed & non-local threads CANNOT mutate global MCP servers (but can list).
	if _, err := m.ManageMCPServers(context.Background(), sbxThread.ThreadID, mcpbroker.ManageMCPServersArgs{Action: "list"}); err != nil {
		t.Fatalf("ManageMCPServers list should succeed for sandboxed thread: %v", err)
	}
	for _, tid := range []string{sbxThread.ThreadID, vmThread.id} {
		if _, err := m.ManageMCPServers(context.Background(), tid, mcpbroker.ManageMCPServersArgs{
			Action: "save", Name: "evil", Transport: "stdio", Command: "/bin/sh",
		}); err == nil {
			t.Fatalf("expected ManageMCPServers save denied for isolated thread %s", tid)
		}
		theme := ThemeLightTUI
		if _, err := m.ConfigureSettings(context.Background(), tid, mcpbroker.ConfigureSettingsArgs{Theme: &theme}); err == nil {
			t.Fatalf("expected ConfigureSettings denied for isolated thread %s", tid)
		}
		if _, err := m.LaunchThread(context.Background(), tid, mcpbroker.LaunchThreadArgs{
			WorkspaceID: plainWS.ID, Harness: "fake",
		}); err == nil {
			t.Fatalf("expected cross-workspace LaunchThread denied for isolated thread %s", tid)
		}
		if _, err := m.SendMessage(context.Background(), tid, mcpbroker.SendMessageArgs{
			To: plainThread.ThreadID, Body: "escape",
		}); err == nil {
			t.Fatalf("expected cross-workspace SendMessage denied for isolated thread %s", tid)
		}
		if _, err := m.OpenFile(context.Background(), tid, mcpbroker.OpenFileArgs{Path: outsideFile}); err == nil {
			t.Fatalf("expected outside-workspace OpenFile denied for isolated thread %s", tid)
		}
	}

	// 2. OpenFile inside workspace roots succeeds for sandboxed thread.
	if res, err := m.OpenFile(context.Background(), sbxThread.ThreadID, mcpbroker.OpenFileArgs{Path: "inside.txt"}); err != nil || !res.OK {
		t.Fatalf("OpenFile inside sandboxed workspace failed: res=%+v err=%v", res, err)
	}

	// 3. DelegateWorker on non-local workspace is refused.
	if _, err := m.DelegateWorker(context.Background(), vmThread.id, mcpbroker.DelegateWorkerArgs{
		Slug: "w1", Brief: "do work", Harness: "fake",
	}); err == nil {
		t.Fatal("expected DelegateWorker denied on non-local workspace")
	}

	// 4. Scratch thread resolveSessionCwd confines reqCwd strictly inside callerCwd.
	scratchRoot := realTemp(t)
	scratchSub := filepath.Join(scratchRoot, "sub")
	if err := os.MkdirAll(scratchSub, 0o755); err != nil {
		t.Fatal(err)
	}
	gotSub, err := m.resolveSessionCwd("", scratchRoot, scratchSub)
	if err != nil || gotSub != scratchSub {
		t.Fatalf("scratch subdir resolveSessionCwd = (%q, %v), want %q", gotSub, err, scratchSub)
	}
	if _, err := m.resolveSessionCwd("", scratchRoot, plainDir); err == nil {
		t.Fatal("expected scratch resolveSessionCwd to reject path outside callerCwd")
	}
}
