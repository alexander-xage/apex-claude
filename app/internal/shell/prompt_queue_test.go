package shell

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"apex/app/internal/acp"
)

// TestHelperQueueAgent runs a deterministic ACP v1 stdio test agent used by prompt queue & steering tests.
// Prompts it handles:
//   - "slow-tool": emits tool_call (in_progress), waits 250ms, emits tool_update (completed), then waits 500ms
//     before finishing (allowing Hard Send / Steer to cancel cleanly right after the tool finishes without killing it).
//   - "hang-tool": emits tool_call (in_progress) and blocks until session/cancel (testing Interrupt vs Hard Send).
//   - "slow-text": streams text and waits 300ms without any active tool calls.
//   - any other prompt: echoes "reply:<text>" immediately and ends the turn.
func TestHelperQueueAgent(t *testing.T) {
	if os.Getenv("APEXCODE_QUEUE_TEST_AGENT") != "1" {
		return
	}
	runQueueTestAgent()
	os.Exit(0)
}

func runQueueTestAgent() {
	var writeMu sync.Mutex
	send := func(v any) {
		b, _ := json.Marshal(v)
		writeMu.Lock()
		_, _ = os.Stdout.Write(append(b, '\n'))
		writeMu.Unlock()
	}
	sendUpdate := func(sid string, update map[string]any) {
		send(map[string]any{
			"jsonrpc": "2.0",
			"method":  "session/update",
			"params": map[string]any{
				"sessionId": sid,
				"update":    update,
			},
		})
	}
	sendChunk := func(sid, text string) {
		sendUpdate(sid, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": text},
		})
	}

	var (
		cancelMu   sync.Mutex
		cancelCh   chan struct{}
		steerCh    chan string
		turnActive bool
		turnDoneCh chan struct{}
	)
	setCancel := func() (chan struct{}, chan string, chan struct{}) {
		cancelMu.Lock()
		defer cancelMu.Unlock()
		ch := make(chan struct{})
		sch := make(chan string, 4)
		dch := make(chan struct{})
		cancelCh = ch
		steerCh = sch
		turnActive = true
		turnDoneCh = dch
		return ch, sch, dch
	}
	clearTurn := func(dch chan struct{}) {
		cancelMu.Lock()
		if turnDoneCh == dch {
			turnActive = false
			close(dch)
		}
		cancelMu.Unlock()
	}
	triggerCancel := func() {
		cancelMu.Lock()
		if cancelCh != nil {
			select {
			case <-cancelCh:
			default:
				close(cancelCh)
			}
		}
		cancelMu.Unlock()
	}
	pushSteer := func(text string) (bool, chan struct{}) {
		cancelMu.Lock()
		sch := steerCh
		active := turnActive
		dch := turnDoneCh
		cancelMu.Unlock()
		if !active || sch == nil {
			return false, nil
		}
		select {
		case sch <- text:
			return true, dch
		default:
			return false, nil
		}
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for scanner.Scan() {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			caps := map[string]any{}
			if os.Getenv("APEXCODE_QUEUE_TEST_NATIVE_STEER") == "1" {
				caps["_meta"] = map[string]any{
					"steer":    true,
					"steering": map[string]any{"supported": true},
				}
			}
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"protocolVersion":   1,
					"agentCapabilities": caps,
					"agentInfo":         map[string]any{"name": "queue-test-agent", "version": "1"},
				},
			})
		case "session/new":
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"sessionId": "q-sess-1",
				},
			})
		case "session/cancel":
			triggerCancel()
		case "_session/steering", "session/steer":
			var p struct {
				SessionID string `json:"sessionId"`
				Prompt    []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"prompt"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			var parts []string
			for _, b := range p.Prompt {
				if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
					parts = append(parts, strings.TrimSpace(b.Text))
				}
			}
			if ok, _ := pushSteer(strings.Join(parts, " + ")); ok {
				send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"accepted": true, "outcome": "injected"}})
			} else if msg.Method == "_session/steering" {
				send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"outcome": "promptRequired", "reason": "noRunningTurn"}})
			} else {
				send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32602, "message": "no active turn"}})
			}
		case "session/prompt":
			idCopy := append(json.RawMessage(nil), msg.ID...)
			var p struct {
				SessionID string `json:"sessionId"`
				Prompt    []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"prompt"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			var text string
			for _, b := range p.Prompt {
				if b.Type == "text" {
					text += b.Text
				}
			}
			if agyMode := os.Getenv("APEXCODE_QUEUE_TEST_AGY_STEER"); agyMode != "" {
				cancelMu.Lock()
				alreadyActive := turnActive
				cancelMu.Unlock()
				if alreadyActive {
					switch agyMode {
					case "reject":
						send(map[string]any{
							"jsonrpc": "2.0",
							"id":      idCopy,
							"error":   map[string]any{"code": -32603, "message": "Can't add this prompt to session q-sess-1: waiting for permission"},
						})
						continue
					case "ack":
						_, _ = pushSteer(strings.TrimSpace(text))
						send(map[string]any{"jsonrpc": "2.0", "id": idCopy, "result": map[string]any{"stopReason": "end_turn"}})
						continue
					case "block":
						_, dch := pushSteer(strings.TrimSpace(text))
						go func(reqID json.RawMessage, done <-chan struct{}) {
							if done != nil {
								<-done
							}
							send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
						}(idCopy, dch)
						continue
					}
				}
			}
			ch, sch, dch := setCancel()
			go func(reqID json.RawMessage, sid, prompt string, cancel <-chan struct{}, steers <-chan string, done chan struct{}) {
				defer clearTurn(done)
				switch strings.TrimSpace(prompt) {
				case "slow-tool":
					sendUpdate(sid, map[string]any{
						"sessionUpdate": "tool_call",
						"toolCallId":    "tc-slow",
						"title":         "running build",
						"kind":          "execute",
						"status":        "in_progress",
					})
					var midToolSteers []string
					toolTimer := time.NewTimer(200 * time.Millisecond)
				toolLoop:
					for {
						select {
						case steered := <-steers:
							midToolSteers = append(midToolSteers, steered)
						case <-toolTimer.C:
							break toolLoop
						case <-cancel:
							toolTimer.Stop()
							sendChunk(sid, "tool-aborted")
							send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "cancelled"}})
							return
						}
					}
					sendUpdate(sid, map[string]any{
						"sessionUpdate": "tool_call_update",
						"toolCallId":    "tc-slow",
						"status":        "completed",
					})
					sendChunk(sid, "tool-finished")
					if len(midToolSteers) > 0 {
						sendChunk(sid, " mid-tool-steer:"+strings.Join(midToolSteers, " + "))
						send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
						return
					}
					// Simulate model thinking after tool finished before ending turn.
					select {
					case steered := <-steers:
						sendChunk(sid, " post-tool-native-steer:"+steered)
						send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
					case <-time.After(600 * time.Millisecond):
						sendChunk(sid, " post-tool-done")
						send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
					case <-cancel:
						sendChunk(sid, " steered-after-tool")
						send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "cancelled"}})
					}
				case "hang-tool":
					sendUpdate(sid, map[string]any{
						"sessionUpdate": "tool_call",
						"toolCallId":    "tc-hang",
						"title":         "long shell script",
						"kind":          "execute",
						"status":        "in_progress",
					})
					<-cancel
					sendChunk(sid, "hang-aborted")
					send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "cancelled"}})
				case "slow-text":
					sendChunk(sid, "thinking...")
					select {
					case steered := <-steers:
						sendChunk(sid, " native-steer:"+steered)
						send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
					case <-time.After(400 * time.Millisecond):
						sendChunk(sid, " done")
						send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
					case <-cancel:
						sendChunk(sid, " cancelled-text")
						send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "cancelled"}})
					}
				default:
					sendChunk(sid, fmt.Sprintf("reply:%s", strings.TrimSpace(prompt)))
					send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
				}
			}(idCopy, p.SessionID, text, ch, sch, dch)
		}
	}
}

func newQueueTestThread(t *testing.T) (*thread, *fakeEmitter) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	em := &fakeEmitter{}
	th := newThread(em, t.TempDir())
	th.lookup = func(string) (acp.AgentConfig, error) {
		return acp.AgentConfig{
			ID:      "opencode",
			Name:    "QueueTest",
			Command: exe,
			Args:    []string{"-test.run=^TestHelperQueueAgent$"},
			Env:     []string{"APEXCODE_QUEUE_TEST_AGENT=1"},
		}, nil
	}
	th.branch = func(string) string { return "" }
	if _, err := th.Start(StartSessionRequest{Harness: "opencode"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { th.Stop() })
	return th, em
}

func waitQueueCond(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestPromptQueue_SoftSendDrainsFIFOAfterTurn(t *testing.T) {
	th, _ := newQueueTestThread(t)

	res0, err := th.SubmitPrompt("slow-text", nil, PromptDeliverySoft)
	if err != nil || res0.Delivery != "sent" {
		t.Fatalf("initial SubmitPrompt = (%+v, %v), want delivery=sent", res0, err)
	}

	res1, err := th.SubmitPrompt("first queued", nil, PromptDeliverySoft)
	if err != nil || res1.Delivery != "queued" || res1.Depth != 1 {
		t.Fatalf("queue #1 = (%+v, %v), want queued depth=1", res1, err)
	}
	res2, err := th.SubmitPrompt("second queued", nil, PromptDeliverySoft)
	if err != nil || res2.Delivery != "queued" || res2.Depth != 2 {
		t.Fatalf("queue #2 = (%+v, %v), want queued depth=2", res2, err)
	}

	snap := th.Snapshot()
	if len(snap.QueuedPrompts) != 2 || snap.QueuedPrompts[0].Text != "first queued" || snap.QueuedPrompts[1].Text != "second queued" {
		t.Fatalf("snapshot QueuedPrompts = %+v", snap.QueuedPrompts)
	}

	waitQueueCond(t, 5*time.Second, "all soft queued prompts drained and idle", func() bool {
		s := th.Snapshot()
		return s.State == StateIdle && len(s.QueuedPrompts) == 0 && historyHasText(s, "reply:second queued")
	})

	final := th.Snapshot()
	if !historyHasText(final, "thinking... done") {
		t.Fatalf("expected original turn to finish uninterrupted before soft queue; got %+v", final.Events)
	}
	if !historyHasText(final, "reply:first queued") || !historyHasText(final, "reply:second queued") {
		t.Fatalf("expected both soft queued replies in FIFO order")
	}
}

func TestPromptQueue_HardSendWaitsForActiveToolThenSteers(t *testing.T) {
	th, _ := newQueueTestThread(t)

	if _, err := th.SubmitPrompt("slow-tool", nil, PromptDeliverySoft); err != nil {
		t.Fatalf("start slow-tool: %v", err)
	}
	waitQueueCond(t, 2*time.Second, "slow-tool active tool call registered", func() bool {
		return th.Snapshot().ActiveToolCount == 1
	})

	// Enqueue one soft prompt, then two hard (steer) prompts while the tool is running.
	if _, err := th.SubmitPrompt("later soft", nil, PromptDeliverySoft); err != nil {
		t.Fatalf("soft queue: %v", err)
	}
	resHard1, err := th.SubmitPrompt("steer one", nil, PromptDeliveryHard)
	if err != nil || resHard1.Delivery != "steering" {
		t.Fatalf("hard steer #1 = (%+v, %v), want steering", resHard1, err)
	}
	resHard2, err := th.SubmitPrompt("steer two", nil, PromptDeliveryHard)
	if err != nil || resHard2.Delivery != "steering" {
		t.Fatalf("hard steer #2 = (%+v, %v), want steering", resHard2, err)
	}

	// Both steer prompts must sit ahead of the soft prompt while the tool is still active.
	snap := th.Snapshot()
	if len(snap.QueuedPrompts) != 3 ||
		snap.QueuedPrompts[0].Mode != PromptDeliveryHard ||
		snap.QueuedPrompts[1].Mode != PromptDeliveryHard ||
		snap.QueuedPrompts[2].Mode != PromptDeliverySoft {
		t.Fatalf("expected [hard, hard, soft], got %+v", snap.QueuedPrompts)
	}

	waitQueueCond(t, 5*time.Second, "steered batch and soft prompt completed", func() bool {
		s := th.Snapshot()
		return s.State == StateIdle && len(s.QueuedPrompts) == 0 && historyHasText(s, "reply:later soft")
	})

	final := th.Snapshot()
	// Steer on a non-native-steer harness MUST NEVER cancel the active turn or kill an in-flight tool call!
	if historyHasText(final, "tool-aborted") || historyHasText(final, "steered-after-tool") {
		t.Fatalf("Steer must NOT cancel the active turn on harnesses without native _session/steering")
	}
	if !historyHasText(final, "tool-finished") || !historyHasText(final, "post-tool-done") {
		t.Fatalf("expected active turn to finish naturally before batched steer runs")
	}
	// Both steer prompts must have been batched and fed all at once in a single turn.
	if !historyHasText(final, "reply:steer one\n\nsteer two") && !historyHasText(final, "reply:steer onesteer two") {
		t.Fatalf("expected both steer prompts batched into one turn; events=%+v", final.Events)
	}
	if !historyHasText(final, "reply:later soft") {
		t.Fatalf("expected later soft reply after batched steer")
	}
}

func TestPromptQueue_SteerNudgeDrainsAllPendingWithoutCancellingOrDroppingQueue(t *testing.T) {
	th, _ := newQueueTestThread(t)

	if _, err := th.SubmitPrompt("hang-tool", nil, PromptDeliverySoft); err != nil {
		t.Fatalf("start hang-tool: %v", err)
	}
	waitQueueCond(t, 2*time.Second, "hang-tool active", func() bool {
		return th.Snapshot().ActiveToolCount == 1
	})

	if _, err := th.SubmitPrompt("keep queued", nil, PromptDeliverySoft); err != nil {
		t.Fatalf("queue soft: %v", err)
	}
	if _, err := th.SubmitPrompt("nudge A", nil, PromptDeliveryHard); err != nil {
		t.Fatalf("steer A: %v", err)
	}
	if _, err := th.SubmitPrompt("nudge B", nil, PromptDeliveryHard); err != nil {
		t.Fatalf("steer B: %v", err)
	}

	// MCP tool completion calls drainSteerNudge(): drains ALL Steer items at once while preserving Queue items.
	nudges := th.drainSteerNudge()
	if len(nudges) != 2 || nudges[0] != "nudge A" || nudges[1] != "nudge B" {
		t.Fatalf("drainSteerNudge = %v, want [nudge A, nudge B]", nudges)
	}
	snap := th.Snapshot()
	if len(snap.QueuedPrompts) != 1 || snap.QueuedPrompts[0].Text != "keep queued" {
		t.Fatalf("expected soft queue preserved after steer nudge drain, got %+v", snap.QueuedPrompts)
	}
}

func TestPromptQueue_NativeSteerInjectsImmediatelyDuringActiveTool(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	em := &fakeEmitter{}
	th := newThread(em, t.TempDir())
	th.lookup = func(string) (acp.AgentConfig, error) {
		return acp.AgentConfig{
			ID:      "codex",
			Name:    "NativeSteerTest",
			Command: exe,
			Args:    []string{"-test.run=^TestHelperQueueAgent$"},
			Env:     []string{"APEXCODE_QUEUE_TEST_AGENT=1", "APEXCODE_QUEUE_TEST_NATIVE_STEER=1"},
		}, nil
	}
	th.branch = func(string) string { return "" }
	if _, err := th.Start(StartSessionRequest{Harness: "codex"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { th.Stop() })

	if _, err := th.SubmitPrompt("slow-tool", nil, PromptDeliverySoft); err != nil {
		t.Fatalf("start slow-tool: %v", err)
	}
	waitQueueCond(t, 2*time.Second, "slow-tool active", func() bool {
		return th.Snapshot().ActiveToolCount == 1
	})

	// Submit TWO steer prompts while tool is active -> BOTH inject immediately via _session/steering
	// without waiting in promptQueue for tool_call_update: completed!
	res1, err := th.SubmitPrompt("first steer", nil, PromptDeliveryHard)
	if err != nil || res1.Delivery != "steering" || res1.QueueID != "" {
		t.Fatalf("steer #1 = (%+v, %v), want immediate native steering with empty QueueID", res1, err)
	}
	res2, err := th.SubmitPrompt("second steer", nil, PromptDeliveryHard)
	if err != nil || res2.Delivery != "steering" || res2.QueueID != "" {
		t.Fatalf("steer #2 = (%+v, %v), want immediate native steering with empty QueueID", res2, err)
	}

	if snap := th.Snapshot(); len(snap.QueuedPrompts) != 0 {
		t.Fatalf("expected 0 queued prompts during immediate native steer, got %+v", snap.QueuedPrompts)
	}

	waitQueueCond(t, 5*time.Second, "mid-tool native steer injected", func() bool {
		s := th.Snapshot()
		return s.State == StateIdle && historyHasText(s, "mid-tool-steer:first steer + second steer")
	})

	final := th.Snapshot()
	if historyHasText(final, "tool-aborted") || historyHasText(final, "steered-after-tool") {
		t.Fatalf("native steer must NEVER cancel active tool or turn")
	}
	if !historyHasText(final, "tool-finished") {
		t.Fatalf("expected tool to finish cleanly alongside native steer injection")
	}
}

func TestPromptQueue_AgyConcurrentPromptSteerDuringActiveTool(t *testing.T) {
	for _, agyMode := range []string{"ack", "block"} {
		t.Run(agyMode, func(t *testing.T) {
			exe, err := os.Executable()
			if err != nil {
				t.Fatalf("os.Executable: %v", err)
			}
			origWindow := promptSteerAckWindow
			promptSteerAckWindow = 60 * time.Millisecond
			t.Cleanup(func() { promptSteerAckWindow = origWindow })

			em := &fakeEmitter{}
			th := newThread(em, t.TempDir())
			th.lookup = func(string) (acp.AgentConfig, error) {
				return acp.AgentConfig{
					ID:      "agy",
					Name:    "AgySteerTest",
					Command: exe,
					Args:    []string{"-test.run=^TestHelperQueueAgent$"},
					Env:     []string{"APEXCODE_QUEUE_TEST_AGENT=1", "APEXCODE_QUEUE_TEST_AGY_STEER=" + agyMode},
				}, nil
			}
			th.branch = func(string) string { return "" }
			if _, err := th.Start(StartSessionRequest{Harness: "agy"}); err != nil {
				t.Fatalf("Start: %v", err)
			}
			t.Cleanup(func() { th.Stop() })

			if _, err := th.SubmitPrompt("slow-tool", nil, PromptDeliverySoft); err != nil {
				t.Fatalf("start slow-tool: %v", err)
			}
			waitQueueCond(t, 2*time.Second, "slow-tool active", func() bool {
				return th.Snapshot().ActiveToolCount == 1
			})

			res, err := th.SubmitPrompt("pivot mid tool", nil, PromptDeliveryHard)
			if err != nil || res.Delivery != "steering" || res.QueueID != "" {
				t.Fatalf("agy steer = (%+v, %v), want immediate concurrent prompt steering", res, err)
			}
			// Must stay running while tool is still executing (never prematurely idle!).
			if snap := th.Snapshot(); snap.State != StateRunning || len(snap.QueuedPrompts) != 0 {
				t.Fatalf("expected StateRunning with 0 queued prompts, got state=%s queued=%+v", snap.State, snap.QueuedPrompts)
			}

			waitQueueCond(t, 5*time.Second, "agy steered turn completed", func() bool {
				s := th.Snapshot()
				return s.State == StateIdle && historyHasText(s, "mid-tool-steer:pivot mid tool")
			})

			final := th.Snapshot()
			if historyHasText(final, "tool-aborted") {
				t.Fatalf("agy steer must NOT cancel active tool")
			}
			userMsgCount := 0
			var steerSeq int64
			for _, ev := range final.Events {
				if ev.Kind == EvUserMessage && ev.Text == "pivot mid tool" {
					userMsgCount++
					steerSeq = ev.Seq
					if ev.Delivery != PromptDeliveryHard {
						t.Fatalf("agy steer EvUserMessage delivery = %q, want %q", ev.Delivery, PromptDeliveryHard)
					}
				}
			}
			if userMsgCount != 1 {
				t.Fatalf("expected exactly 1 EvUserMessage for steered prompt, got %d", userMsgCount)
			}
			steerReadCount := 0
			for _, ev := range final.Events {
				if ev.Kind == EvSteerRead && ev.TargetSeq == steerSeq {
					steerReadCount++
				}
			}
			if steerReadCount != 1 {
				t.Fatalf("expected exactly 1 EvSteerRead for agy steer seq %d, got %d", steerSeq, steerReadCount)
			}
		})
	}
}

func TestPromptQueue_AgyConcurrentPromptSteerFallsBackOnRejection(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	em := &fakeEmitter{}
	th := newThread(em, t.TempDir())
	th.lookup = func(string) (acp.AgentConfig, error) {
		return acp.AgentConfig{
			ID:      "agy",
			Name:    "AgyRejectTest",
			Command: exe,
			Args:    []string{"-test.run=^TestHelperQueueAgent$"},
			Env:     []string{"APEXCODE_QUEUE_TEST_AGENT=1", "APEXCODE_QUEUE_TEST_AGY_STEER=reject"},
		}, nil
	}
	th.branch = func(string) string { return "" }
	if _, err := th.Start(StartSessionRequest{Harness: "agy"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { th.Stop() })

	if _, err := th.SubmitPrompt("slow-tool", nil, PromptDeliverySoft); err != nil {
		t.Fatalf("start slow-tool: %v", err)
	}
	waitQueueCond(t, 2*time.Second, "slow-tool active", func() bool {
		return th.Snapshot().ActiveToolCount == 1
	})

	// Rejection must fall back smoothly to promptQueue (no error event, no wedge!).
	res, err := th.SubmitPrompt("fallback steer", nil, PromptDeliveryHard)
	if err != nil || res.Delivery != "steering" || res.QueueID == "" {
		t.Fatalf("rejected agy steer = (%+v, %v), want fallback queued steering", res, err)
	}

	waitQueueCond(t, 5*time.Second, "fallback steer ran after turn", func() bool {
		s := th.Snapshot()
		return s.State == StateIdle && len(s.QueuedPrompts) == 0 && historyHasText(s, "reply:fallback steer")
	})

	final := th.Snapshot()
	for _, ev := range final.Events {
		if ev.Kind == EvError {
			t.Fatalf("rejected concurrent steer must not emit EvError; got %+v", ev)
		}
	}
}

func TestPromptQueue_NativeSteerInjectsMidTurnWithoutCancelling(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	em := &fakeEmitter{}
	th := newThread(em, t.TempDir())
	th.lookup = func(string) (acp.AgentConfig, error) {
		return acp.AgentConfig{
			ID:      "claude",
			Name:    "NativeSteerTest",
			Command: exe,
			Args:    []string{"-test.run=^TestHelperQueueAgent$"},
			Env:     []string{"APEXCODE_QUEUE_TEST_AGENT=1", "APEXCODE_QUEUE_TEST_NATIVE_STEER=1"},
		}, nil
	}
	th.branch = func(string) string { return "" }
	if _, err := th.Start(StartSessionRequest{Harness: "claude"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { th.Stop() })

	if _, err := th.SubmitPrompt("slow-text", nil, PromptDeliverySoft); err != nil {
		t.Fatalf("start slow-text: %v", err)
	}
	waitQueueCond(t, 2*time.Second, "slow-text streaming", func() bool {
		return historyHasText(th.Snapshot(), "thinking...")
	})

	resSteer, err := th.SubmitPrompt("pivot now", nil, PromptDeliveryHard)
	if err != nil || resSteer.Delivery != "steering" {
		t.Fatalf("native steer = (%+v, %v), want steering", resSteer, err)
	}

	waitQueueCond(t, 5*time.Second, "native steer injected and turn completed", func() bool {
		s := th.Snapshot()
		return s.State == StateIdle && historyHasText(s, "native-steer:pivot now")
	})

	final := th.Snapshot()
	if historyHasText(final, "cancelled-text") {
		t.Fatalf("native steer must NEVER call session/cancel")
	}
}

func TestPromptQueue_InterruptCancelsInFlightToolImmediately(t *testing.T) {
	th, _ := newQueueTestThread(t)

	if _, err := th.SubmitPrompt("hang-tool", nil, PromptDeliverySoft); err != nil {
		t.Fatalf("start hang-tool: %v", err)
	}
	waitQueueCond(t, 2*time.Second, "hang-tool active", func() bool {
		return th.Snapshot().ActiveToolCount == 1
	})

	// Queue stale prompts first — Interrupt MUST automatically clear the FULL thread backlog!
	if _, err := th.SubmitPrompt("stale queued 1", nil, PromptDeliverySoft); err != nil {
		t.Fatalf("queue stale 1: %v", err)
	}
	if _, err := th.SubmitPrompt("stale steer 2", nil, PromptDeliveryHard); err != nil {
		t.Fatalf("steer stale 2: %v", err)
	}

	resInt, err := th.SubmitPrompt("urgent override", nil, PromptDeliveryInterrupt)
	if err != nil || resInt.Delivery != "interrupting" || resInt.Depth != 1 {
		t.Fatalf("interrupt submit = (%+v, %v), want interrupting with cleared backlog depth=1", resInt, err)
	}

	waitQueueCond(t, 5*time.Second, "interrupt prompt completed", func() bool {
		s := th.Snapshot()
		return s.State == StateIdle && len(s.QueuedPrompts) == 0 && historyHasText(s, "reply:urgent override")
	})

	final := th.Snapshot()
	if !historyHasText(final, "hang-aborted") {
		t.Fatalf("expected Interrupt to cancel the hanging tool immediately")
	}
	if historyHasText(final, "reply:stale queued 1") || historyHasText(final, "reply:stale steer 2") {
		t.Fatalf("Interrupt must clear the full prior thread backlog; events=%+v", final.Events)
	}
}

func TestPromptQueue_ManualCancelPausesQueueAndManagementWorks(t *testing.T) {
	th, _ := newQueueTestThread(t)

	if _, err := th.SubmitPrompt("hang-tool", nil, PromptDeliverySoft); err != nil {
		t.Fatalf("start hang-tool: %v", err)
	}
	waitQueueCond(t, 2*time.Second, "hang-tool active", func() bool {
		return th.Snapshot().ActiveToolCount == 1
	})

	r1, err := th.SubmitPrompt("keep me", nil, PromptDeliverySoft)
	if err != nil {
		t.Fatalf("queue r1: %v", err)
	}
	r2, err := th.SubmitPrompt("remove me", nil, PromptDeliverySoft)
	if err != nil {
		t.Fatalf("queue r2: %v", err)
	}

	// Remove r2 before cancelling.
	removed, err := th.RemoveQueuedPrompt(r2.QueueID)
	if err != nil || removed.Text != "remove me" {
		t.Fatalf("RemoveQueuedPrompt = (%+v, %v)", removed, err)
	}

	// Manual CancelTurn (Esc/Ctrl+C) must pause the remaining queue instead of firing or deleting it.
	if err := th.CancelTurn(); err != nil {
		t.Fatalf("CancelTurn: %v", err)
	}
	waitQueueCond(t, 3*time.Second, "idle with paused queue", func() bool {
		s := th.Snapshot()
		return s.State == StateIdle && s.QueuePaused && len(s.QueuedPrompts) == 1 && s.QueuedPrompts[0].ID == r1.QueueID
	})

	// ResumePromptQueue launches the paused prompt immediately.
	if err := th.ResumePromptQueue(); err != nil {
		t.Fatalf("ResumePromptQueue: %v", err)
	}
	waitQueueCond(t, 4*time.Second, "resumed prompt completed", func() bool {
		s := th.Snapshot()
		return s.State == StateIdle && !s.QueuePaused && len(s.QueuedPrompts) == 0 && historyHasText(s, "reply:keep me")
	})
}

func TestPromptQueue_SteerReadReceiptFiresAfterActiveTool(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	em := &fakeEmitter{}
	th := newThread(em, t.TempDir())
	th.lookup = func(string) (acp.AgentConfig, error) {
		return acp.AgentConfig{
			ID:      "claude",
			Name:    "SteerReadTest",
			Command: exe,
			Args:    []string{"-test.run=^TestHelperQueueAgent$"},
			Env:     []string{"APEXCODE_QUEUE_TEST_AGENT=1", "APEXCODE_QUEUE_TEST_NATIVE_STEER=1"},
		}, nil
	}
	th.branch = func(string) string { return "" }
	if _, err := th.Start(StartSessionRequest{Harness: "claude"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { th.Stop() })

	if _, err := th.SubmitPrompt("slow-tool", nil, PromptDeliverySoft); err != nil {
		t.Fatalf("start slow-tool: %v", err)
	}
	waitQueueCond(t, 2*time.Second, "slow-tool active", func() bool {
		return th.Snapshot().ActiveToolCount == 1
	})

	if _, err := th.SubmitPrompt("steer receipt check", nil, PromptDeliveryHard); err != nil {
		t.Fatalf("steer submit: %v", err)
	}

	// While the tool is still active, EvUserMessage must carry Delivery=hard and NO EvSteerRead yet.
	mid := th.Snapshot()
	var steerSeq int64
	for _, ev := range mid.Events {
		if ev.Kind == EvUserMessage && ev.Text == "steer receipt check" {
			if ev.Delivery != PromptDeliveryHard {
				t.Fatalf("steer EvUserMessage delivery = %q, want %q", ev.Delivery, PromptDeliveryHard)
			}
			steerSeq = ev.Seq
		}
		if ev.Kind == EvSteerRead && ev.TargetSeq == steerSeq && steerSeq > 0 {
			t.Fatalf("EvSteerRead fired prematurely while tool was still active: %+v", ev)
		}
	}
	if steerSeq == 0 {
		t.Fatalf("expected steer EvUserMessage in mid snapshot, got %+v", mid.Events)
	}

	// Once tool finishes and the agent emits its response, EvSteerRead must fire targeting steerSeq.
	waitQueueCond(t, 5*time.Second, "steer read receipt emitted", func() bool {
		s := th.Snapshot()
		return s.State == StateIdle && historyHasText(s, "mid-tool-steer:steer receipt check")
	})

	final := th.Snapshot()
	readCount := 0
	for _, ev := range final.Events {
		if ev.Kind == EvSteerRead && ev.TargetSeq == steerSeq {
			readCount++
			if ev.Timestamp == "" {
				t.Fatalf("EvSteerRead missing timestamp: %+v", ev)
			}
		}
	}
	if readCount != 1 {
		t.Fatalf("expected exactly 1 EvSteerRead for seq %d, got %d (events=%+v)", steerSeq, readCount, final.Events)
	}
}

func TestPromptQueue_SteerReadReceiptNotEmittedWhenCancelled(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	em := &fakeEmitter{}
	th := newThread(em, t.TempDir())
	th.lookup = func(string) (acp.AgentConfig, error) {
		return acp.AgentConfig{
			ID:      "claude",
			Name:    "SteerCancelTest",
			Command: exe,
			Args:    []string{"-test.run=^TestHelperQueueAgent$"},
			Env:     []string{"APEXCODE_QUEUE_TEST_AGENT=1", "APEXCODE_QUEUE_TEST_NATIVE_STEER=1"},
		}, nil
	}
	th.branch = func(string) string { return "" }
	if _, err := th.Start(StartSessionRequest{Harness: "claude"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { th.Stop() })

	if _, err := th.SubmitPrompt("hang-tool", nil, PromptDeliverySoft); err != nil {
		t.Fatalf("start hang-tool: %v", err)
	}
	waitQueueCond(t, 2*time.Second, "hang-tool active", func() bool {
		return th.Snapshot().ActiveToolCount == 1
	})

	if _, err := th.SubmitPrompt("cancelled steer", nil, PromptDeliveryHard); err != nil {
		t.Fatalf("steer submit: %v", err)
	}
	if err := th.CancelTurn(); err != nil {
		t.Fatalf("CancelTurn: %v", err)
	}
	waitQueueCond(t, 3*time.Second, "cancelled turn idle", func() bool {
		return th.Snapshot().State == StateIdle
	})

	final := th.Snapshot()
	for _, ev := range final.Events {
		if ev.Kind == EvSteerRead {
			t.Fatalf("cancelled turn must not emit EvSteerRead; got %+v", ev)
		}
	}
}
