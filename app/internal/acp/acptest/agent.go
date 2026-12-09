// Package acptest is a scripted fake ACP agent for tests. A test binary becomes the agent when re-executed with
// EnvAgent set: call Intercept first thing in TestMain, and launch Command/Args/Env as the agent.
//
// It speaks its own minimal JSON-RPC so that tests check package acp against hand-written wire JSON. It deliberately
// does not import package acp.
package acptest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Environment switches.
const (
	EnvAgent    = "APEX_ACPTEST_AGENT"     // "1": run as the fake agent
	EnvHangInit = "APEX_ACPTEST_HANG_INIT" // "1": never answer initialize
	EnvAuthFail = "APEX_ACPTEST_AUTH_FAIL" // "1": session/new fails with auth required
	EnvStubborn = "APEX_ACPTEST_STUBBORN"  // "1": ignore stdin EOF and SIGTERM (only SIGKILL ends it)
	EnvSignal   = "APEX_ACPTEST_SIGNAL"    // a path; PromptPermissionCrash exits once it exists
)

// The prompt text selects the turn's script. Anything else is echoed back as "echo: <text>".
const (
	PromptStream          = "stream"           // thought and message chunks, plus kinds to ignore
	PromptTool            = "tool"             // a tool call with updates, a diff, an orphan update, a plan
	PromptBig             = "big"              // one 1 MiB message chunk
	PromptPermission      = "permission"       // one permission request; the reply decides the turn
	PromptPermissionPair  = "permission-pair"  // two concurrent permission requests
	PromptHang            = "hang"             // runs until session/cancel
	PromptCrash           = "crash"            // writes to stderr and exits 3 mid-turn
	PromptPermissionCrash = "permission-crash" // asks permission, then exits 3 once EnvSignal's file exists
)

// SessionID is the id the fake agent hands out.
const SessionID = "fake-session-1"

// BigSize is the length of PromptBig's chunk.
const BigSize = 1 << 20

// Command, Args and Env launch the current test binary as the fake agent.
func Command() string { return os.Args[0] }

func Args() []string { return []string{"-test.run=^$"} }

// Env also turns off the race detector's one-second sleep at exit, which would otherwise slow every shutdown.
func Env(extra ...string) []string {
	return append([]string{EnvAgent + "=1", "GORACE=atexit_sleep_ms=0"}, extra...)
}

// Intercept runs the fake agent and exits when EnvAgent is set; otherwise it returns.
func Intercept() {
	if os.Getenv(EnvAgent) == "1" {
		newAgent().run()
		os.Exit(0)
	}
}

type msg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

type agent struct {
	wmu sync.Mutex

	mu      sync.Mutex
	nextID  int
	waiting map[string]chan json.RawMessage
	cancel  chan struct{} // the running turn's; closed by session/cancel
	cancelO *sync.Once
}

func newAgent() *agent { return &agent{waiting: map[string]chan json.RawMessage{}} }

func (a *agent) run() {
	if os.Getenv(EnvStubborn) == "1" {
		signal.Ignore(syscall.SIGTERM)
	}
	r := bufio.NewReader(os.Stdin)
	for {
		line, err := r.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			a.handle(line)
		}
		if err != nil {
			if os.Getenv(EnvStubborn) == "1" {
				select {}
			}
			return
		}
	}
}

func (a *agent) handle(line []byte) {
	var m msg
	if err := json.Unmarshal(line, &m); err != nil {
		return
	}
	switch m.Method {
	case "":
		a.mu.Lock()
		ch := a.waiting[string(m.ID)]
		delete(a.waiting, string(m.ID))
		a.mu.Unlock()
		if ch != nil {
			ch <- m.Result
		}
	case "initialize":
		if os.Getenv(EnvHangInit) == "1" {
			return
		}
		a.reply(m.ID, map[string]any{
			"protocolVersion":   1,
			"agentCapabilities": map[string]any{"loadSession": false},
			"agentInfo":         map[string]any{"name": "Fake ACP Agent", "version": "0.0.1"},
			"authMethods":       []any{},
		})
	case "session/new":
		if os.Getenv(EnvAuthFail) == "1" {
			a.replyError(m.ID, -32000, "Authentication required")
			return
		}
		a.reply(m.ID, map[string]any{
			"sessionId": SessionID,
			"modes": map[string]any{"currentModeId": "default", "availableModes": []any{
				map[string]any{"id": "default", "name": "Default"}, map[string]any{"id": "plan", "name": "Plan"}}},
			"models": map[string]any{"currentModelId": "fake-pro", "availableModels": []any{
				map[string]any{"modelId": "fake-pro", "name": "Fake Pro"}}},
		})
	case "session/prompt":
		var p struct {
			SessionID string `json:"sessionId"`
			Prompt    []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"prompt"`
		}
		_ = json.Unmarshal(m.Params, &p)
		var text []string
		for _, b := range p.Prompt {
			text = append(text, b.Text)
		}
		cancel := make(chan struct{})
		once := &sync.Once{}
		a.mu.Lock()
		a.cancel, a.cancelO = cancel, once
		a.mu.Unlock()
		go a.prompt(m.ID, strings.Join(text, ""), cancel)
	case "session/cancel":
		a.mu.Lock()
		if a.cancel != nil {
			c := a.cancel
			a.cancelO.Do(func() { close(c) })
		}
		a.mu.Unlock()
	default:
		if len(m.ID) > 0 {
			a.replyError(m.ID, -32601, "method not found: "+m.Method)
		}
	}
}

var permissionOptions = []any{
	map[string]any{"optionId": "allow-once", "name": "Allow once", "kind": "allow_once"},
	map[string]any{"optionId": "allow-always", "name": "Allow for this session", "kind": "allow_always"},
	map[string]any{"optionId": "reject-once", "name": "Deny", "kind": "reject_once"},
	map[string]any{"optionId": "reject-always", "name": "Always deny", "kind": "reject_always"},
}

func (a *agent) prompt(id json.RawMessage, text string, cancel chan struct{}) {
	end := func(reason string) { a.reply(id, map[string]any{"stopReason": reason}) }
	switch text {
	case PromptStream:
		a.thought("Thinking ")
		a.thought("hard")
		a.chunk("Hel")
		a.chunk("lo ")
		a.update(map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{}})
		a.update(map[string]any{"sessionUpdate": "user_message_chunk", "content": text2("ignored")})
		a.update(map[string]any{"sessionUpdate": "some_future_kind", "x": 1})
		a.chunk("world")
		a.update(map[string]any{"sessionUpdate": "agent_message_chunk",
			"content": map[string]any{"type": "image", "data": "AAAA", "mimeType": "image/png"}})
		a.update(map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "plan"})
		end("end_turn")
	case PromptTool:
		a.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t1", "title": "Edit main.go",
			"kind": "edit", "status": "pending", "locations": []any{map[string]any{"path": "/w/main.go", "line": 3}},
			"rawInput": map[string]any{"path": "/w/main.go"}})
		a.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "in_progress"})
		a.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "completed",
			"content": []any{
				map[string]any{"type": "diff", "path": "/w/main.go", "oldText": "a\n", "newText": "b\n"},
				map[string]any{"type": "content", "content": text2("edited")},
			},
			"rawOutput": map[string]any{"ok": true}})
		a.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t9", "title": "Orphan",
			"status": "completed"})
		a.update(map[string]any{"sessionUpdate": "plan", "entries": []any{
			map[string]any{"content": "step one", "priority": "high", "status": "completed"},
			map[string]any{"content": "step two", "priority": "medium", "status": "pending"},
		}})
		a.chunk("done")
		end("end_turn")
	case PromptBig:
		a.chunk(strings.Repeat("x", BigSize))
		end("end_turn")
	case PromptPermission:
		a.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t2", "title": "Run go test",
			"kind": "execute", "status": "pending"})
		out := a.askPermission("t2", "Run go test")
		switch {
		case out.Outcome == "cancelled":
			end("cancelled")
		case strings.HasPrefix(out.OptionID, "allow"):
			a.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t2", "status": "completed"})
			a.chunk("allowed:" + out.OptionID)
			end("end_turn")
		default:
			a.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t2", "status": "failed"})
			a.chunk("rejected:" + out.OptionID)
			end("end_turn")
		}
	case PromptPermissionPair:
		var wg sync.WaitGroup
		res := make([]outcome, 2)
		for i, tc := range []string{"pa", "pb"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res[i] = a.askPermission(tc, "Tool "+tc)
			}()
			time.Sleep(20 * time.Millisecond) // pa is always asked first
		}
		wg.Wait()
		if res[0].Outcome == "cancelled" || res[1].Outcome == "cancelled" {
			end("cancelled")
			return
		}
		a.chunk("pa=" + res[0].OptionID + ",pb=" + res[1].OptionID)
		end("end_turn")
	case PromptHang:
		a.chunk("working")
		<-cancel
		end("cancelled")
	case PromptCrash:
		a.chunk("about to crash")
		fmt.Fprintln(os.Stderr, "boom: fatal error")
		os.Exit(3)
	case PromptPermissionCrash:
		go a.askPermission("t3", "Doomed")
		path := os.Getenv(EnvSignal)
		for {
			if _, err := os.Stat(path); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		fmt.Fprintln(os.Stderr, "crashed while waiting for permission")
		os.Exit(3)
	default:
		a.chunk("echo: " + text)
		end("end_turn")
	}
}

type outcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId"`
}

func (a *agent) askPermission(toolCallID, title string) outcome {
	res := a.request("session/request_permission", map[string]any{
		"sessionId": SessionID,
		"toolCall": map[string]any{"toolCallId": toolCallID, "title": title, "kind": "execute",
			"rawInput": map[string]any{"command": "go test ./..."}},
		"options": permissionOptions,
	})
	var r struct {
		Outcome outcome `json:"outcome"`
	}
	_ = json.Unmarshal(res, &r)
	return r.Outcome
}

func text2(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

func (a *agent) chunk(s string) {
	a.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": text2(s)})
}

func (a *agent) thought(s string) {
	a.update(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": text2(s)})
}

func (a *agent) update(u map[string]any) {
	a.send(map[string]any{"jsonrpc": "2.0", "method": "session/update",
		"params": map[string]any{"sessionId": SessionID, "update": u}})
}

func (a *agent) request(method string, params any) json.RawMessage {
	a.mu.Lock()
	a.nextID++
	id := strconv.Itoa(a.nextID)
	ch := make(chan json.RawMessage, 1)
	a.waiting[id] = ch
	a.mu.Unlock()
	a.send(map[string]any{"jsonrpc": "2.0", "id": a.nextIDValue(id), "method": method, "params": params})
	return <-ch
}

// nextIDValue sends ids as JSON numbers, as most agents do.
func (a *agent) nextIDValue(id string) json.RawMessage { return json.RawMessage(id) }

func (a *agent) reply(id json.RawMessage, result any) {
	a.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (a *agent) replyError(id json.RawMessage, code int, message string) {
	a.send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
}

func (a *agent) send(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	a.wmu.Lock()
	defer a.wmu.Unlock()
	_, _ = os.Stdout.Write(append(b, '\n'))
}
