package hub

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"apex/mcp/protocol"
)

func TestAgyProtocolAndSubagentDefaults(t *testing.T) {
	drv := &fakeDriver{}
	h, err := New("", drv)
	if err != nil {
		t.Fatal(err)
	}
	srv := protocol.NewServer("apex-mcp", "0.1.0")
	h.RegisterTools(srv)
	h.RegisterAgyProtocolTools(srv)

	// 1. agy_protocol lists Carbon, Neon, Argon only and medium default effort.
	protoReq := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"agy_protocol","arguments":{}}}`
	raw, _, err := srv.HandleRequest(context.Background(), []byte(protoReq))
	if err != nil {
		t.Fatal(err)
	}
	var protoEnv struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &protoEnv); err != nil {
		t.Fatal(err)
	}
	if protoEnv.Result.IsError {
		t.Fatalf("agy_protocol returned error: %s", raw)
	}
	var spec AgyProtocolSpec
	if err := json.Unmarshal([]byte(protoEnv.Result.Content[0].Text), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.DefaultEffort != "medium" || len(spec.Models) != 3 {
		t.Fatalf("unexpected protocol spec: %+v", spec)
	}

	// 2. agy_subagent omits effort -> defaults to medium, uses Gemini 4 Neon (Medium), and closes session.
	res, err := h.RunAgySubagent(context.Background(), "neon", "", "/tmp/repo", "Implement foo", "")
	if err != nil {
		t.Fatalf("RunAgySubagent neon: %v", err)
	}
	if res.Model != "neon" || res.Effort != "medium" || res.Display != "Gemini 4 Neon (Medium)" {
		t.Fatalf("unexpected neon result: %+v", res)
	}
	if drv.lastSpec.Effort != "medium" || drv.lastSpec.Model != "Gemini 4 Neon (Medium)" {
		t.Fatalf("driver did not receive medium effort / display model: %+v", drv.lastSpec)
	}
	if !drv.sessions[0].closed {
		t.Fatalf("expected stateless subagent session to be closed")
	}

	// 3. Explicit effort override works.
	resHigh, err := h.RunAgySubagent(context.Background(), "argon", "high", "/tmp/repo", "Debug race", "")
	if err != nil {
		t.Fatalf("RunAgySubagent argon high: %v", err)
	}
	if resHigh.Effort != "high" || resHigh.Display != "Gemini 4 Argon (High)" {
		t.Fatalf("unexpected argon high result: %+v", resHigh)
	}

	// 4. Rejects non-Carbon/Neon/Argon models and orchestrators.
	if _, err := h.RunAgySubagent(context.Background(), "orchestrator", "", "/tmp/repo", "hi", ""); err == nil || !strings.Contains(err.Error(), "carbon, neon, argon") {
		t.Fatalf("expected rejection for orchestrator, got %v", err)
	}
	if _, err := h.RunAgySubagent(context.Background(), "carbon", "ultra", "/tmp/repo", "hi", ""); err == nil {
		t.Fatalf("expected rejection for invalid effort")
	}
}
