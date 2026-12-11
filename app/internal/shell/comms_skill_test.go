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

func TestInstallCommsSkillTo(t *testing.T) {
	rootA := filepath.Join(t.TempDir(), "agents-skills")
	rootB := filepath.Join(t.TempDir(), "claude-skills")

	// Pre-create a user-owned skill without .apexcode-managed in rootB: must not be overwritten.
	userDir := filepath.Join(rootB, CommsSkillName)
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}
	userContent := "custom user override\n"
	if err := os.WriteFile(filepath.Join(userDir, "SKILL.md"), []byte(userContent), 0o644); err != nil {
		t.Fatal(err)
	}

	installed := InstallCommsSkillTo([]string{rootA, rootB})
	if len(installed) != 1 || installed[0] != filepath.Join(rootA, CommsSkillName, "SKILL.md") {
		t.Fatalf("installed = %v, want only rootA", installed)
	}

	gotA, err := os.ReadFile(filepath.Join(rootA, CommsSkillName, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(gotA) != CommsSkillMarkdown {
		t.Fatalf("rootA SKILL.md mismatch")
	}
	if _, err := os.Stat(filepath.Join(rootA, CommsSkillName, commsManagedMarker)); err != nil {
		t.Fatalf("missing managed marker in rootA: %v", err)
	}

	gotB, err := os.ReadFile(filepath.Join(rootB, CommsSkillName, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(gotB) != userContent {
		t.Fatalf("user-owned SKILL.md was overwritten: %q", string(gotB))
	}

	// Idempotent second run updates stale managed file cleanly.
	if err := os.WriteFile(filepath.Join(rootA, CommsSkillName, "SKILL.md"), []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	installed2 := InstallCommsSkillTo([]string{rootA})
	if len(installed2) != 1 {
		t.Fatalf("second install = %v", installed2)
	}
	gotA2, _ := os.ReadFile(filepath.Join(rootA, CommsSkillName, "SKILL.md"))
	if string(gotA2) != CommsSkillMarkdown {
		t.Fatalf("managed SKILL.md was not refreshed")
	}
}

func TestCrossACPPrimitivesAndPreambleInjection(t *testing.T) {
	dir := t.TempDir()
	rec := &recorder{}
	reg := NewWorkspaceRegistry(rec)
	if err := reg.Seed(dir); err != nil {
		t.Fatal(err)
	}
	wsID := reg.List()[0].ID

	m := NewSessionManager(rec, reg)
	m.lookup = cp5Lookup
	if err := m.StartMCPBroker(); err != nil {
		t.Fatal(err)
	}
	m.SetCommsInstructions(CommsSessionPreamble())
	t.Cleanup(m.Shutdown)

	// Start caller thread on fake.
	caller, err := m.CreateThread(CreateThreadRequest{WorkspaceID: wsID, Title: "Main", Harness: "fake", Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	waitThreadIdle(t, m, caller.ThreadID, 5*time.Second)

	// 1. Preamble is injected once on the first wire prompt, not visible in EvUserPrompt, and not repeated on turn 2.
	if err := m.SendPrompt(caller.ThreadID, "hello-1"); err != nil {
		t.Fatal(err)
	}
	waitThreadIdle(t, m, caller.ThreadID, 5*time.Second)
	snap1, _ := m.Snapshot(caller.ThreadID)
	var firstUserText, firstAgentText string
	for _, ev := range snap1.Events {
		if ev.Kind == EvUserMessage && firstUserText == "" {
			firstUserText = ev.Text
		}
		if ev.Kind == EvAgentChunk {
			firstAgentText += ev.Text
		}
	}
	if firstUserText != "hello-1" {
		t.Fatalf("visible EvUserPrompt = %q, want clean 'hello-1'", firstUserText)
	}
	if !strings.Contains(firstAgentText, "<apexcode_comms>") || !strings.Contains(firstAgentText, "hello-1") {
		t.Fatalf("first wire prompt did not contain injected preamble: %q", firstAgentText)
	}

	if err := m.SendPrompt(caller.ThreadID, "hello-2"); err != nil {
		t.Fatal(err)
	}
	waitThreadIdle(t, m, caller.ThreadID, 5*time.Second)
	snap2, _ := m.Snapshot(caller.ThreadID)
	if strings.Count(collectAgentText(snap2.Events), "<apexcode_comms>") != 1 {
		t.Fatalf("preamble was injected more than once across turns")
	}

	// 2. launch_thread creates an independent top-level thread on another harness (fake2).
	topRes, err := m.LaunchThread(context.Background(), caller.ThreadID, mcpbroker.LaunchThreadArgs{
		Title:   "Peer Fake2",
		Harness: "fake2",
		Prompt:  "peer task",
		Skills:  []string{"main"},
	})
	if err != nil {
		t.Fatalf("LaunchThread: %v", err)
	}
	if topRes.Harness != "fake2" || topRes.ThreadID == "" || topRes.ThreadID == caller.ThreadID {
		t.Fatalf("LaunchThread result = %+v", topRes)
	}
	topSnap, _ := m.Snapshot(topRes.ThreadID)
	if topSnap.ParentThreadID != "" || topSnap.Role != "" {
		t.Fatalf("top-level thread should have empty parent/role, got parent=%q role=%q", topSnap.ParentThreadID, topSnap.Role)
	}
	waitThreadIdle(t, m, topRes.ThreadID, 5*time.Second)

	// 3. spawn_subagent creates a cross-ACP child on fake2 without .apex/workers/ and auto-reports back to caller.
	subRes, err := m.SpawnSubagent(context.Background(), caller.ThreadID, mcpbroker.SpawnSubagentArgs{
		Brief:   "review this diff",
		Role:    "reviewer",
		Harness: "fake2",
	})
	if err != nil {
		t.Fatalf("SpawnSubagent: %v", err)
	}
	if subRes.Mode != "cross-acp" || subRes.Harness != "fake2" || subRes.ParentThreadID != caller.ThreadID {
		t.Fatalf("SpawnSubagent result = %+v", subRes)
	}
	waitThreadIdle(t, m, subRes.ThreadID, 5*time.Second)
	waitForA2AFrom(t, m, caller.ThreadID, subRes.ThreadID, 5*time.Second)

	// 4. spawn_internal_subagent locks harness to caller's harness (fake) even if a different harness is requested.
	intRes, err := m.SpawnInternalSubagent(context.Background(), caller.ThreadID, mcpbroker.SpawnSubagentArgs{
		Brief:   "internal research",
		Role:    "researcher",
		Harness: "fake2", // must be ignored for internal subagent
	})
	if err != nil {
		t.Fatalf("SpawnInternalSubagent: %v", err)
	}
	if intRes.Mode != "internal" || intRes.Harness != "fake" || intRes.ParentThreadID != caller.ThreadID {
		t.Fatalf("SpawnInternalSubagent result = %+v", intRes)
	}
	waitThreadIdle(t, m, intRes.ThreadID, 5*time.Second)
	waitForA2AFrom(t, m, caller.ThreadID, intRes.ThreadID, 5*time.Second)

	// 5. Subagents cannot spawn nested subagents.
	if _, err := m.SpawnSubagent(context.Background(), subRes.ThreadID, mcpbroker.SpawnSubagentArgs{Brief: "nested"}); err == nil {
		t.Fatal("expected nested subagent spawn to be refused")
	}
}

func waitThreadIdle(t *testing.T, m *SessionManager, threadID string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if snap, err := m.Snapshot(threadID); err == nil && snap.State == StateIdle {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	snap, _ := m.Snapshot(threadID)
	t.Fatalf("timed out waiting for thread %s to reach idle (state=%s)", threadID, snap.State)
}

func collectAgentText(evs []SessionEvent) string {
	var b strings.Builder
	for _, ev := range evs {
		if ev.Kind == EvAgentChunk {
			b.WriteString(ev.Text)
		}
	}
	return b.String()
}

func waitForA2AFrom(t *testing.T, m *SessionManager, targetThreadID, fromThreadID string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		snap, err := m.Snapshot(targetThreadID)
		if err == nil {
			for _, ev := range snap.Events {
				if ev.Kind == EvA2AMessage && ev.A2ADirection == A2AIncoming && ev.A2AFromThreadID == fromThreadID {
					return
				}
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for auto-report A2A message on %s from %s", targetThreadID, fromThreadID)
}
