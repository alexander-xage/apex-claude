package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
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

func TestChannelServeIdle(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- serveIdle(inR, outW) }()
	out := bufio.NewScanner(outR)
	call := func(line string) map[string]any {
		t.Helper()
		io.WriteString(inW, line+"\n")
		if !out.Scan() {
			t.Fatal("idle server output ended")
		}
		var m map[string]any
		if err := json.Unmarshal(out.Bytes(), &m); err != nil {
			t.Fatalf("bad json %q: %v", out.Text(), err)
		}
		return m
	}

	init := call(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	res := init["result"].(map[string]any)
	if caps := res["capabilities"].(map[string]any); len(caps) != 0 {
		t.Fatalf("idle capabilities = %v, want empty", caps)
	}
	if _, hasInstr := res["instructions"]; hasInstr {
		t.Fatalf("idle initialize unexpectedly included instructions: %v", res)
	}
	io.WriteString(inW, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n")

	tools := call(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if list := tools["result"].(map[string]any)["tools"].([]any); len(list) != 0 {
		t.Fatalf("idle tools/list = %v, want empty", list)
	}

	ping := call(`{"jsonrpc":"2.0","id":3,"method":"ping"}`)
	if _, ok := ping["result"].(map[string]any); !ok {
		t.Fatalf("idle ping = %v, want result object", ping)
	}

	unk := call(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"send"}}`)
	if errObj := unk["error"].(map[string]any); errObj["code"] != float64(-32601) {
		t.Fatalf("idle unknown method = %v, want -32601", unk)
	}

	inW.Close()
	go io.Copy(io.Discard, outR)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	for _, envVal := range []string{"", "0"} {
		busDir := filepath.Join(t.TempDir(), "bus-should-not-exist")
		t.Setenv("APEX_CHANNEL_DIR", busDir)
		t.Setenv("APEX_CHANNEL", envVal)
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		origStdin := os.Stdin
		os.Stdin = r
		w.Close()
		err = channelCmd(t.TempDir(), []string{"serve"}, io.Discard)
		os.Stdin = origStdin
		r.Close()
		if err != nil {
			t.Fatalf("channelCmd serve (APEX_CHANNEL=%q): %v", envVal, err)
		}
		if _, statErr := os.Stat(busDir); !os.IsNotExist(statErr) {
			t.Fatalf("idle channelCmd created bus dir %s (APEX_CHANNEL=%q)", busDir, envVal)
		}
	}
}

func TestEnsureChannelMCP(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	binDir := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "claude.log")
	if runtime.GOOS == "windows" {
		script := filepath.Join(binDir, "claude.cmd")
		content := "@echo off\r\necho %*>>\"" + logFile + "\"\r\n"
		if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	} else {
		script := filepath.Join(binDir, "claude")
		content := "#!/bin/sh\necho \"$*\" >> \"" + logFile + "\"\n"
		if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	self := "/fake/apex"
	// Case 1: .claude.json missing -> invokes claude mcp add.
	if err := ensureChannelMCP(self); err != nil {
		t.Fatalf("case 1: %v", err)
	}
	got, _ := os.ReadFile(logFile)
	gotStr := strings.ReplaceAll(string(got), "\r\n", "\n")
	wantAdd := "mcp add --scope user apex-channel -- /fake/apex channel serve\n"
	if gotStr != wantAdd {
		t.Fatalf("case 1 log:\n got  %q\n want %q", gotStr, wantAdd)
	}

	// Case 2: .claude.json matches -> does not invoke claude.
	os.WriteFile(logFile, nil, 0o644)
	cfgPath := filepath.Join(cfgDir, ".claude.json")
	os.WriteFile(cfgPath, []byte(`{"mcpServers":{"apex-channel":{"command":"/fake/apex","args":["channel","serve"]}}}`), 0o644)
	if err := ensureChannelMCP(self); err != nil {
		t.Fatalf("case 2: %v", err)
	}
	if got, _ := os.ReadFile(logFile); len(got) != 0 {
		t.Fatalf("case 2 invoked claude unexpectedly: %q", string(got))
	}

	// Case 3: .claude.json has stale command -> removes then adds.
	os.WriteFile(cfgPath, []byte(`{"mcpServers":{"apex-channel":{"command":"/old/apex","args":["channel","serve"]}}}`), 0o644)
	if err := ensureChannelMCP(self); err != nil {
		t.Fatalf("case 3: %v", err)
	}
	got, _ = os.ReadFile(logFile)
	gotStr = strings.ReplaceAll(string(got), "\r\n", "\n")
	wantStale := "mcp remove --scope user apex-channel\n" + wantAdd
	if gotStr != wantStale {
		t.Fatalf("case 3 log:\n got  %q\n want %q", gotStr, wantStale)
	}
}

func mustJSON(v any) string { data, _ := json.Marshal(v); return string(data) }
