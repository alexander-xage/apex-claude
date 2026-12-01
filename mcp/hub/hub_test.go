package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"apex/mcp/protocol"
)

type fakeDriver struct {
	starts   int
	lastSpec SessionSpec
	sessions []*fakeSession
}

func (d *fakeDriver) Start(_ context.Context, spec SessionSpec) (Session, error) {
	d.starts++
	d.lastSpec = spec
	s := &fakeSession{harness: spec.Harness}
	d.sessions = append(d.sessions, s)
	return s, nil
}

type fakeSession struct {
	harness string
	prompts []string
	closed  bool
}

func (s *fakeSession) Send(_ context.Context, prompt string) (string, error) {
	s.prompts = append(s.prompts, prompt)
	return fmt.Sprintf("[%s turn %d] ack", s.harness, len(s.prompts)), nil
}

func (s *fakeSession) Close() error {
	s.closed = true
	return nil
}

func TestLivePeerMailboxAndPersistence(t *testing.T) {
	stateDir := t.TempDir()
	h, err := New(stateDir, nil)
	if err != nil {
		t.Fatalf("New hub: %v", err)
	}

	dev, err := h.Register(Peer{Name: "dev", Repo: "/tmp/repo-a", Harness: HarnessAgy, Role: "Backend dev"})
	if err != nil {
		t.Fatalf("register dev: %v", err)
	}
	if dev.ID != "repo-a:dev" {
		t.Fatalf("dev.ID = %q, want repo-a:dev", dev.ID)
	}
	ops, err := h.Register(Peer{Name: "ops", Repo: "/tmp/repo-b", Harness: HarnessClaude, Role: "Infra ops"})
	if err != nil {
		t.Fatalf("register ops: %v", err)
	}

	res, err := h.Send(context.Background(), dev.ID, "ops", "Please rotate staging creds", "")
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if res.Mode != ModeLive || res.To != ops.ID || res.Reply != "" {
		t.Fatalf("unexpected live send result: %+v", res)
	}

	// Unread count should be 1 for ops.
	peers := h.List()
	if len(peers) != 2 {
		t.Fatalf("expected 2 peers, got %d", len(peers))
	}
	if peers[1].ID != ops.ID || peers[1].UnreadCount != 1 {
		t.Fatalf("unexpected ops summary: %+v", peers[1])
	}

	// Reload from disk to verify persistence.
	h2, err := New(stateDir, nil)
	if err != nil {
		t.Fatalf("reload hub: %v", err)
	}
	msgs, err := h2.Read("ops", "", true, true, 10)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(msgs) != 1 || msgs[0].Body != "Please rotate staging creds" {
		t.Fatalf("unexpected messages: %+v", msgs)
	}
	// Reading unread again should now return 0.
	msgs2, err := h2.Read("ops", "", true, true, 10)
	if err != nil {
		t.Fatalf("second read: %v", err)
	}
	if len(msgs2) != 0 {
		t.Fatalf("expected 0 unread messages after mark_read, got %d", len(msgs2))
	}
}

func TestSDKPeerPersistentSession(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("# Repo Framing"), 0o644); err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(repo, ".agents", "skills", "dev")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("# Dev Agent"), 0o644); err != nil {
		t.Fatal(err)
	}

	drv := &fakeDriver{}
	h, err := New(t.TempDir(), drv)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer h.Close()

	if err := h.LoadConfig(Config{Peers: []PeerConfig{{
		Name:    "dev",
		Repo:    repo,
		Harness: HarnessAgy,
		Role:    "Dev on agy",
	}}}); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	r1, err := h.Send(context.Background(), "repo-b:ops", "dev", "First question", "")
	if err != nil {
		t.Fatalf("send 1: %v", err)
	}
	if r1.Mode != ModeSDK || r1.Reply != "[agy turn 1] ack" {
		t.Fatalf("unexpected reply 1: %+v", r1)
	}
	if !strings.Contains(drv.lastSpec.SystemInstructions, "# Repo Framing") ||
		!strings.Contains(drv.lastSpec.SystemInstructions, "# Dev Agent") {
		t.Fatalf("expected AGENTS.md and SKILL.md in system instructions, got %q", drv.lastSpec.SystemInstructions)
	}

	// Second message must reuse the same persistent session (turn 2, still 1 Start call).
	r2, err := h.Send(context.Background(), "repo-b:ops", "dev", "Follow-up", r1.ThreadID)
	if err != nil {
		t.Fatalf("send 2: %v", err)
	}
	if drv.starts != 1 || r2.Reply != "[agy turn 2] ack" {
		t.Fatalf("expected persistent session reuse: starts=%d reply=%q", drv.starts, r2.Reply)
	}

	// Unregister closes the SDK session.
	if err := h.Unregister("dev"); err != nil {
		t.Fatalf("unregister: %v", err)
	}
	if !drv.sessions[0].closed {
		t.Fatalf("expected SDK session to be closed on unregister")
	}
}

func TestMCPToolWiring(t *testing.T) {
	drv := &fakeDriver{}
	h, err := New("", drv)
	if err != nil {
		t.Fatal(err)
	}
	srv := protocol.NewServer("apex-mcp", "0.1.0")
	h.RegisterTools(srv)

	regReq := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_register","arguments":{"name":"qa","repo":"/tmp/r","harness":"codex","mode":"sdk"}}}`
	raw, _, err := srv.HandleRequest(context.Background(), []byte(regReq))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "r:qa") {
		t.Fatalf("expected r:qa in register response: %s", raw)
	}

	sendReq := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"peer_send","arguments":{"from":"r:dev","to":"qa","message":"run smoke tests"}}}`
	raw2, _, err := srv.HandleRequest(context.Background(), []byte(sendReq))
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw2, &env); err != nil {
		t.Fatal(err)
	}
	if env.Result.IsError || !strings.Contains(env.Result.Content[0].Text, "[codex turn 1] ack") {
		t.Fatalf("unexpected peer_send response: %s", raw2)
	}
}
