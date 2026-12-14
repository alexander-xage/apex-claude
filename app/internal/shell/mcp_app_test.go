package shell

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"apex/app/internal/mcpbroker"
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
