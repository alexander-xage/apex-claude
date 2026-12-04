package main

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

// Two members find each other, a targeted send reaches only its target, and a session's MCP server turns its inbox
// into channel notifications and its send tool into another member's inbox.
func TestChannel(t *testing.T) {
	t.Setenv("APEX_CHANNEL_DIR", t.TempDir())
	pollEvery = 10 * time.Millisecond
	b, err := openBus()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.join("agy", 0, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := b.join("bob", 0, "", false); err != nil {
		t.Fatal(err)
	}
	if n, _ := b.join("agy", 0, "", true); n != "agy-2" {
		t.Fatalf("taken name became %q, want agy-2", n)
	}
	b.leave("agy-2")
	if _, err := b.send("agy", "nobody", "x"); err == nil {
		t.Fatal("send to an absent member succeeded")
	}

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error)
	go func() { done <- serveChannel(b, "sess", "/tmp", inR, outW) }()
	out := bufio.NewScanner(outR)
	call := func(line string) map[string]any {
		io.WriteString(inW, line+"\n")
		for out.Scan() {
			var m map[string]any
			json.Unmarshal(out.Bytes(), &m)
			if m["method"] == nil || m["method"] == "notifications/claude/channel" {
				return m
			}
		}
		t.Fatal("server output ended")
		return nil
	}
	init := call(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if !strings.Contains(init["result"].(map[string]any)["instructions"].(string), "agy, bob, sess") {
		t.Fatalf("instructions miss the live members: %v", init)
	}
	io.WriteString(inW, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n")

	res := call(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"send","arguments":{"to":"agy","text":"hi agy"}}}`)
	if !strings.Contains(mustJSON(res), "sent to agy") {
		t.Fatalf("send tool: %v", res)
	}
	if got := b.drain("agy"); len(got) != 2 || got[0].Text != "sess joined" || got[1].Text != "hi agy" || got[1].From != "sess" {
		t.Fatalf("agy inbox: %+v", got)
	}
	if got := b.drain("bob"); len(got) != 1 {
		t.Fatalf("bob got a message meant for agy: %+v", got)
	}

	res = call(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"rename","arguments":{"name":"bob"}}}`)
	if !strings.Contains(mustJSON(res), "is taken") {
		t.Fatalf("rename onto a live name: %v", res)
	}
	res = call(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"rename","arguments":{"name":"carol"}}}`)
	if !strings.Contains(mustJSON(res), "you are now carol") {
		t.Fatalf("rename: %v", res)
	}
	if got := b.drain("bob"); len(got) != 1 || got[0].Text != "carol is the new name of sess" {
		t.Fatalf("bob rename notice: %+v", got)
	}
	b.drain("agy")

	b.send("agy", "carol", "hello sess")
	note := call("")
	if p := note["params"].(map[string]any); p["content"] != "hello sess" || p["meta"].(map[string]any)["from"] != "agy" {
		t.Fatalf("notification: %v", note)
	}

	inW.Close()
	go io.Copy(io.Discard, outR)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, m := range b.members() {
		if m.Name == "sess" || m.Name == "carol" {
			t.Fatal("session still registered after its stdin closed")
		}
	}
}

func mustJSON(v any) string { data, _ := json.Marshal(v); return string(data) }
