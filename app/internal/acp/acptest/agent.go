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
	"io"
	"net/http"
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
	EnvAgent             = "APEX_ACPTEST_AGENT"          // "1": run as the fake agent
	EnvHangInit          = "APEX_ACPTEST_HANG_INIT"      // "1": never answer initialize
	EnvAuthFail          = "APEX_ACPTEST_AUTH_FAIL"      // "1": session/new and session/load fail with auth required
	EnvStubborn          = "APEX_ACPTEST_STUBBORN"       // "1": ignore stdin EOF and SIGTERM (only SIGKILL ends it)
	EnvSignal            = "APEX_ACPTEST_SIGNAL"         // a path; PromptPermissionCrash exits once it exists
	EnvNoMCPHTTP         = "APEX_ACPTEST_NO_MCP_HTTP"    // "1": omit mcpCapabilities.http from initialize
	EnvSlowInitMs        = "APEX_ACPTEST_SLOW_INIT_MS"   // delay in ms before answering initialize
	EnvLoadSession       = "APEX_ACPTEST_LOAD_SESSION"   // "1": advertise loadSession:true and serve session/load
	EnvLoadSessionReplay = "APEX_ACPTEST_LOAD_REPLAY"    // "1": replay historical session/update frames during session/load
	EnvLoadSessionFail   = "APEX_ACPTEST_LOAD_FAIL"      // "1": fail session/load with session expired (-32602)
	EnvNewSessionID      = "APEX_ACPTEST_NEW_SESSION_ID" // custom sessionId returned by session/new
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
	PromptInspectMCP      = "inspect-mcp"      // echoes raw mcpServers JSON received in session/new or session/load
	PromptInspectSession  = "inspect-session"  // echoes active sessionId received in session/prompt
	PromptMCPHandshake    = "mcp-handshake"    // runs Streamable HTTP initialize + initialized + ping + tools/list
	PromptNoop            = "noop"             // emits no output and ends turn immediately
	PrefixMCPCall         = "mcp-call:"        // mcp-call:{"name":"...","arguments":{...}} over real HTTP MCP
	PrefixWaitFile        = "wait-file:"       // wait-file:<path>:<reply> waits for <path> to exist, then chunks <reply>
	PrefixSoak            = "soak:"            // soak:<chunks>:<bytes>:<tag> streams high-rate chunks + tool updates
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

type mcpHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type mcpServer struct {
	Type    string      `json:"type"`
	Name    string      `json:"name"`
	URL     string      `json:"url"`
	Headers []mcpHeader `json:"headers"`
}

type agent struct {
	wmu sync.Mutex

	mu         sync.Mutex
	nextID     int
	waiting    map[string]chan json.RawMessage
	cancel     chan struct{} // the running turn's; closed by session/cancel
	cancelO    *sync.Once
	sessionID  string
	rawMCP     string
	mcpServers []mcpServer
}

func newAgent() *agent {
	return &agent{waiting: map[string]chan json.RawMessage{}, sessionID: SessionID}
}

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
				for {
					time.Sleep(time.Hour)
				}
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
		if ms, err := strconv.Atoi(os.Getenv(EnvSlowInitMs)); err == nil && ms > 0 {
			time.Sleep(time.Duration(ms) * time.Millisecond)
		}
		caps := map[string]any{"loadSession": os.Getenv(EnvLoadSession) == "1"}
		if os.Getenv(EnvNoMCPHTTP) != "1" {
			caps["mcpCapabilities"] = map[string]any{"http": true}
		}
		a.reply(m.ID, map[string]any{
			"protocolVersion":   1,
			"agentCapabilities": caps,
			"agentInfo":         map[string]any{"name": "Fake ACP Agent", "version": "0.0.1"},
			"authMethods":       []any{},
		})
	case "session/new":
		if os.Getenv(EnvAuthFail) == "1" {
			a.replyError(m.ID, -32000, "Authentication required")
			return
		}
		var req struct {
			Cwd        string          `json:"cwd"`
			McpServers json.RawMessage `json:"mcpServers"`
		}
		_ = json.Unmarshal(m.Params, &req)
		var servers []mcpServer
		_ = json.Unmarshal(req.McpServers, &servers)
		sid := SessionID
		if custom := strings.TrimSpace(os.Getenv(EnvNewSessionID)); custom != "" {
			sid = custom
		}
		a.mu.Lock()
		a.sessionID = sid
		a.rawMCP = string(req.McpServers)
		a.mcpServers = servers
		a.mu.Unlock()
		a.reply(m.ID, map[string]any{
			"sessionId": sid,
			"modes": map[string]any{"currentModeId": "default", "availableModes": []any{
				map[string]any{"id": "default", "name": "Default"}, map[string]any{"id": "plan", "name": "Plan"}}},
			"models": map[string]any{"currentModelId": "fake-pro", "availableModels": []any{
				map[string]any{"modelId": "fake-pro", "name": "Fake Pro"}}},
		})
	case "session/load":
		if os.Getenv(EnvLoadSession) != "1" {
			a.replyError(m.ID, -32601, "method not found: session/load")
			return
		}
		if os.Getenv(EnvAuthFail) == "1" {
			a.replyError(m.ID, -32000, "Authentication required")
			return
		}
		var req struct {
			SessionID  string          `json:"sessionId"`
			Cwd        string          `json:"cwd"`
			McpServers json.RawMessage `json:"mcpServers"`
		}
		_ = json.Unmarshal(m.Params, &req)
		if strings.TrimSpace(req.SessionID) == "" {
			a.replyError(m.ID, -32602, "missing sessionId")
			return
		}
		var servers []mcpServer
		_ = json.Unmarshal(req.McpServers, &servers)
		a.mu.Lock()
		a.sessionID = req.SessionID
		a.rawMCP = string(req.McpServers)
		a.mcpServers = servers
		a.mu.Unlock()
		if os.Getenv(EnvLoadSessionReplay) == "1" {
			a.thought("replayed thought")
			a.chunk("replayed assistant chunk")
			a.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "replay-tc", "title": "Replayed tool",
				"kind": "read", "status": "completed"})
			a.update(map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "plan"})
		}
		if os.Getenv(EnvLoadSessionFail) == "1" {
			a.replyError(m.ID, -32602, "session expired: "+req.SessionID)
			return
		}
		a.reply(m.ID, map[string]any{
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
		if p.SessionID != "" {
			a.sessionID = p.SessionID
		}
		a.cancel, a.cancelO = cancel, once
		a.mu.Unlock()
		go a.prompt(m.ID, p.SessionID, strings.Join(text, ""), cancel)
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

func (a *agent) prompt(id json.RawMessage, reqSessionID, text string, cancel chan struct{}) {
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
	case PromptInspectMCP:
		a.mu.Lock()
		raw := a.rawMCP
		a.mu.Unlock()
		a.chunk(raw)
		end("end_turn")
	case PromptInspectSession:
		a.chunk("session=" + reqSessionID)
		end("end_turn")
	case PromptMCPHandshake:
		out, err := a.runMCPHandshake()
		if err != nil {
			a.chunk("mcp-error:" + err.Error())
		} else {
			a.chunk("mcp-tools:" + out)
		}
		end("end_turn")
	case PromptNoop:
		end("end_turn")
	default:
		switch {
		case strings.HasPrefix(text, PrefixMCPCall):
			payload := strings.TrimPrefix(text, PrefixMCPCall)
			out, err := a.runMCPCall(payload)
			if err != nil {
				a.chunk("mcp-error:" + err.Error())
			} else {
				a.chunk("mcp-result:" + out)
			}
			end("end_turn")
		case strings.HasPrefix(text, PrefixWaitFile):
			rest := strings.TrimPrefix(text, PrefixWaitFile)
			path, reply := rest, ""
			if idx := strings.LastIndex(rest, ":"); idx >= 0 {
				path, reply = rest[:idx], rest[idx+1:]
			}
			a.chunk("waiting")
			ticker := time.NewTicker(5 * time.Millisecond)
			defer ticker.Stop()
			for {
				if _, err := os.Stat(path); err == nil {
					a.chunk(":" + reply)
					end("end_turn")
					return
				}
				select {
				case <-cancel:
					end("cancelled")
					return
				case <-ticker.C:
				}
			}
		case strings.HasPrefix(text, PrefixSoak):
			// Format: soak:<chunks>:<bytes>:<tag>
			rest := strings.TrimPrefix(text, PrefixSoak)
			parts := strings.SplitN(rest, ":", 3)
			chunks := 16
			chunkBytes := 4096
			tag := "soak"
			if len(parts) >= 1 {
				if n, err := strconv.Atoi(parts[0]); err == nil && n > 0 {
					chunks = n
				}
			}
			if len(parts) >= 2 {
				if sz, err := strconv.Atoi(parts[1]); err == nil && sz > 0 {
					chunkBytes = sz
				}
			}
			if len(parts) == 3 && parts[2] != "" {
				tag = parts[2]
			}
			a.thought("soak-thought:" + tag)
			tcID := "tc-" + tag
			a.update(map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    tcID,
				"title":         "Soak tool " + tag,
				"kind":          "edit",
				"status":        "in_progress",
			})
			payload := strings.Repeat("s", chunkBytes)
			for i := 0; i < chunks; i++ {
				select {
				case <-cancel:
					end("cancelled")
					return
				default:
				}
				a.chunk(payload)
			}
			a.update(map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    tcID,
				"status":        "completed",
				"content": []any{
					map[string]any{"type": "diff", "path": "/soak/" + tag + ".go", "oldText": "old\n", "newText": "new\n"},
				},
			})
			end("end_turn")
		default:
			a.chunk("echo: " + text)
			end("end_turn")
		}
	}
}

func (a *agent) primaryMCP() (mcpServer, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.mcpServers) == 0 {
		return mcpServer{}, fmt.Errorf("no mcpServers configured")
	}
	return a.mcpServers[0], nil
}

func (a *agent) mcpPost(srv mcpServer, body any) (int, []byte, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequest(http.MethodPost, srv.URL, bytes.NewReader(b))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for _, h := range srv.Headers {
		req.Header.Set(h.Name, h.Value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, err
}

func (a *agent) initMCP(srv mcpServer) error {
	code, raw, err := a.mcpPost(srv, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "fake-acp-agent", "version": "0.0.1"},
		},
	})
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("initialize HTTP %d: %s", code, string(raw))
	}
	code, raw, err = a.mcpPost(srv, map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	})
	if err != nil {
		return err
	}
	if code != http.StatusAccepted {
		return fmt.Errorf("notifications/initialized HTTP %d (want 202): %s", code, string(raw))
	}
	return nil
}

func (a *agent) runMCPHandshake() (string, error) {
	srv, err := a.primaryMCP()
	if err != nil {
		return "", err
	}
	if err := a.initMCP(srv); err != nil {
		return "", err
	}
	if code, raw, err := a.mcpPost(srv, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "ping"}); err != nil || code != http.StatusOK {
		return "", fmt.Errorf("ping HTTP %d err=%v: %s", code, err, string(raw))
	}
	code, raw, err := a.mcpPost(srv, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/list"})
	if err != nil || code != http.StatusOK {
		return "", fmt.Errorf("tools/list HTTP %d err=%v: %s", code, err, string(raw))
	}
	var rpc struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &rpc); err != nil {
		return "", err
	}
	if rpc.Error != nil {
		return "", fmt.Errorf("rpc error: %s", rpc.Error.Message)
	}
	names := make([]string, 0, len(rpc.Result.Tools))
	for _, tl := range rpc.Result.Tools {
		names = append(names, tl.Name)
	}
	return strings.Join(names, ","), nil
}

func (a *agent) runMCPCall(payload string) (string, error) {
	srv, err := a.primaryMCP()
	if err != nil {
		return "", err
	}
	if err := a.initMCP(srv); err != nil {
		return "", err
	}
	var callParams json.RawMessage = json.RawMessage(payload)
	code, raw, err := a.mcpPost(srv, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params":  callParams,
	})
	if err != nil {
		return "", err
	}
	if code != http.StatusOK {
		return "", fmt.Errorf("tools/call HTTP %d: %s", code, string(raw))
	}
	var rpc struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &rpc); err != nil {
		return "", err
	}
	if rpc.Error != nil {
		return "", fmt.Errorf("rpc %d: %s", rpc.Error.Code, rpc.Error.Message)
	}
	return string(rpc.Result), nil
}

type outcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId"`
}

func (a *agent) currentSessionID() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sessionID == "" {
		return SessionID
	}
	return a.sessionID
}

func (a *agent) askPermission(toolCallID, title string) outcome {
	res := a.request("session/request_permission", map[string]any{
		"sessionId": a.currentSessionID(),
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
		"params": map[string]any{"sessionId": a.currentSessionID(), "update": u}})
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
