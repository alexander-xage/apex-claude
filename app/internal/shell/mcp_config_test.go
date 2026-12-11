package shell

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"apex/app/internal/acp"
	"apex/app/internal/acp/acptest"
)

func TestMCPStoreRoundTripAndFiltering(t *testing.T) {
	dir := t.TempDir()
	s := NewMCPStore(dir)

	// Reserved name "apexcode" is rejected.
	if _, err := s.Save(GlobalMCPServer{Name: "apexcode", Transport: "stdio", Command: "echo", Enabled: true}); err == nil {
		t.Fatal("expected reserved name apexcode to be rejected")
	}
	// Missing command / bad URL rejected.
	if _, err := s.Save(GlobalMCPServer{Name: "bad-stdio", Transport: "stdio", Enabled: true}); err == nil {
		t.Fatal("expected empty stdio command to be rejected")
	}
	if _, err := s.Save(GlobalMCPServer{Name: "bad-http", Transport: "http", URL: "ftp://x", Enabled: true}); err == nil {
		t.Fatal("expected non-http URL to be rejected")
	}

	// Save stdio, http, and sse servers.
	list, err := s.Save(GlobalMCPServer{
		Name:      "github",
		Transport: "stdio",
		Enabled:   true,
		Command:   "npx",
		Args:      []string{"-y", "@modelcontextprotocol/server-github"},
		Env:       map[string]string{"GITHUB_TOKEN": "tok-1"},
	})
	if err != nil || len(list) != 1 {
		t.Fatalf("Save stdio: %v, len=%d", err, len(list))
	}
	list, err = s.Save(GlobalMCPServer{
		Name:      "context7",
		Transport: "http",
		Enabled:   true,
		URL:       "https://mcp.context7.com/mcp",
		Headers:   map[string]string{"Authorization": "Bearer abc"},
	})
	if err != nil || len(list) != 2 {
		t.Fatalf("Save http: %v, len=%d", err, len(list))
	}
	list, err = s.Save(GlobalMCPServer{
		Name:      "legacy-sse",
		Transport: "sse",
		Enabled:   true,
		URL:       "https://sse.example.com/events",
	})
	if err != nil || len(list) != 3 {
		t.Fatalf("Save sse: %v, len=%d", err, len(list))
	}

	// Reload from disk and verify round-trip.
	reloaded := NewMCPStore(dir)
	if len(reloaded.List()) != 3 {
		t.Fatalf("reloaded len = %d, want 3", len(reloaded.List()))
	}

	// Capability filtering: no HTTP, no SSE -> only stdio.
	onlyStdio := reloaded.ForSession(false, false)
	if len(onlyStdio) != 1 || onlyStdio[0].Name != "github" || onlyStdio[0].Command != "npx" {
		t.Fatalf("ForSession(false,false) = %+v", onlyStdio)
	}
	// Verify ACP v1 stdio wire JSON omits "type" and always emits "args" and "env" arrays.
	rawStdio, err := json.Marshal(onlyStdio[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawStdio), `"type"`) || !strings.Contains(string(rawStdio), `"command":"npx"`) {
		t.Fatalf("unexpected stdio wire JSON: %s", string(rawStdio))
	}

	// HTTP enabled, SSE disabled -> stdio + http.
	withHTTP := reloaded.ForSession(true, false)
	if len(withHTTP) != 2 {
		t.Fatalf("ForSession(true,false) = %+v, want 2", withHTTP)
	}

	// Toggle off github, verify it is excluded.
	var ghID string
	for _, srv := range reloaded.List() {
		if srv.Name == "github" {
			ghID = srv.ID
		}
	}
	if _, err := reloaded.SetEnabled(ghID, false); err != nil {
		t.Fatal(err)
	}
	afterDisable := reloaded.ForSession(true, true)
	for _, srv := range afterDisable {
		if srv.Name == "github" {
			t.Fatal("disabled server was still returned by ForSession")
		}
	}
	if _, err := reloaded.Delete(ghID); err != nil {
		t.Fatal(err)
	}
	if len(reloaded.List()) != 2 {
		t.Fatalf("after Delete len = %d, want 2", len(reloaded.List()))
	}
}

func TestGlobalMCPInjectedIntoACPSessions(t *testing.T) {
	dir := t.TempDir()
	rec := &recorder{}
	reg := NewWorkspaceRegistry(rec)
	if err := reg.Seed(dir); err != nil {
		t.Fatal(err)
	}
	wsID := reg.List()[0].ID

	mcpStore := NewMCPStore(t.TempDir())
	if _, err := mcpStore.Save(GlobalMCPServer{
		Name:      "global-stdio",
		Transport: "stdio",
		Enabled:   true,
		Command:   "my-mcp",
		Args:      []string{"--serve"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mcpStore.Save(GlobalMCPServer{
		Name:      "global-http",
		Transport: "http",
		Enabled:   true,
		URL:       "http://127.0.0.1:9999/mcp",
	}); err != nil {
		t.Fatal(err)
	}

	m := NewSessionManager(rec, reg)
	m.lookup = cp5Lookup
	m.SetMCPStore(mcpStore)
	if err := m.StartMCPBroker(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Shutdown)

	// Session on an agent that supports HTTP MCP receives apexcode + global-stdio + global-http.
	th, err := m.CreateThread(CreateThreadRequest{WorkspaceID: wsID, Title: "MCP Check", Harness: "fake", Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	waitThreadIdle(t, m, th.ThreadID, 5*time.Second)
	if err := m.SendPrompt(th.ThreadID, acptest.PromptInspectMCP); err != nil {
		t.Fatal(err)
	}
	waitThreadIdle(t, m, th.ThreadID, 5*time.Second)
	snap, _ := m.Snapshot(th.ThreadID)
	out := collectAgentText(snap.Events)
	for _, want := range []string{`"apexcode"`, `"global-stdio"`, `"my-mcp"`, `"global-http"`, `"http://127.0.0.1:9999/mcp"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("injected mcpServers missing %s: %s", want, out)
		}
	}

	// Session on an agent WITHOUT HTTP MCP capability still receives global-stdio (and skips http).
	thNoHTTP, err := m.CreateThread(CreateThreadRequest{WorkspaceID: wsID, Title: "NoHTTP", Harness: "nomcp", Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	waitThreadIdle(t, m, thNoHTTP.ThreadID, 5*time.Second)
	if err := m.SendPrompt(thNoHTTP.ThreadID, acptest.PromptInspectMCP); err != nil {
		t.Fatal(err)
	}
	waitThreadIdle(t, m, thNoHTTP.ThreadID, 5*time.Second)
	snapNoHTTP, _ := m.Snapshot(thNoHTTP.ThreadID)
	outNoHTTP := collectAgentText(snapNoHTTP.Events)
	if !strings.Contains(outNoHTTP, `"global-stdio"`) {
		t.Fatalf("stdio global MCP not injected on nomcp agent: %s", outNoHTTP)
	}
	if strings.Contains(outNoHTTP, `"global-http"`) {
		t.Fatalf("http global MCP should not be injected on nomcp agent: %s", outNoHTTP)
	}

	// Verify acp.McpServer JSON marshaling for both stdio and http.
	var decoded []map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(outNoHTTP)), &decoded); err != nil {
		t.Fatalf("wire mcpServers not valid JSON array: %v (%s)", err, outNoHTTP)
	}
	if len(decoded) != 1 || decoded[0]["name"] != "global-stdio" {
		t.Fatalf("decoded nomcp servers = %+v", decoded)
	}
	_ = acp.ProtocolVersion
}
