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
		cancelMu sync.Mutex
		cancelCh chan struct{}
	)
	setCancel := func() chan struct{} {
		cancelMu.Lock()
		defer cancelMu.Unlock()
		ch := make(chan struct{})
		cancelCh = ch
		return ch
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
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"protocolVersion": 1,
					"agentInfo":       map[string]any{"name": "queue-test-agent", "version": "1"},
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
			ch := setCancel()
			go func(reqID json.RawMessage, sid, prompt string, cancel <-chan struct{}) {
				switch strings.TrimSpace(prompt) {
				case "slow-tool":
					sendUpdate(sid, map[string]any{
						"sessionUpdate": "tool_call",
						"toolCallId":    "tc-slow",
						"title":         "running build",
						"kind":          "execute",
						"status":        "in_progress",
					})
					select {
					case <-time.After(200 * time.Millisecond):
						sendUpdate(sid, map[string]any{
							"sessionUpdate": "tool_call_update",
							"toolCallId":    "tc-slow",
							"status":        "completed",
						})
						sendChunk(sid, "tool-finished")
					case <-cancel:
						sendChunk(sid, "tool-aborted")
						send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "cancelled"}})
						return
					}
					// Simulate model thinking after tool finished before ending turn.
					select {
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
			}(idCopy, p.SessionID, text, ch)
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
			ID:      "agy",
			Name:    "QueueTest",
			Command: exe,
			Args:    []string{"-test.run=^TestHelperQueueAgent$"},
			Env:     []string{"APEXCODE_QUEUE_TEST_AGENT=1"},
		}, nil
	}
	th.branch = func(string) string { return "" }
	if _, err := th.Start(StartSessionRequest{Harness: "agy"}); err != nil {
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

	// Enqueue one soft prompt, then a hard (steer) prompt while the tool is running.
	if _, err := th.SubmitPrompt("later soft", nil, PromptDeliverySoft); err != nil {
		t.Fatalf("soft queue: %v", err)
	}
	resHard, err := th.SubmitPrompt("steer now", nil, PromptDeliveryHard)
	if err != nil || resHard.Delivery != "steering" {
		t.Fatalf("hard steer = (%+v, %v), want steering", resHard, err)
	}

	// Hard prompt must be placed ahead of the soft prompt while the tool is still active.
	snap := th.Snapshot()
	if len(snap.QueuedPrompts) != 2 || snap.QueuedPrompts[0].Mode != PromptDeliveryHard || snap.QueuedPrompts[1].Mode != PromptDeliverySoft {
		t.Fatalf("expected hard ahead of soft, got %+v", snap.QueuedPrompts)
	}

	waitQueueCond(t, 5*time.Second, "steered and soft prompts completed", func() bool {
		s := th.Snapshot()
		return s.State == StateIdle && len(s.QueuedPrompts) == 0 && historyHasText(s, "reply:later soft")
	})

	final := th.Snapshot()
	// Tool MUST have completed cleanly ("tool-finished") and NEVER been aborted ("tool-aborted")!
	if historyHasText(final, "tool-aborted") {
		t.Fatalf("Hard Send must NOT kill an in-flight tool call")
	}
	if !historyHasText(final, "tool-finished") {
		t.Fatalf("expected tool to finish cleanly before steering")
	}
	if !historyHasText(final, "steered-after-tool") {
		t.Fatalf("expected turn to be cancelled cleanly right after tool completion")
	}
	if !historyHasText(final, "reply:steer now") || !historyHasText(final, "reply:later soft") {
		t.Fatalf("expected both steered and later soft replies")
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

	resInt, err := th.SubmitPrompt("urgent override", nil, PromptDeliveryInterrupt)
	if err != nil || resInt.Delivery != "interrupting" {
		t.Fatalf("interrupt submit = (%+v, %v), want interrupting", resInt, err)
	}

	waitQueueCond(t, 5*time.Second, "interrupt prompt completed", func() bool {
		s := th.Snapshot()
		return s.State == StateIdle && len(s.QueuedPrompts) == 0 && historyHasText(s, "reply:urgent override")
	})

	final := th.Snapshot()
	if !historyHasText(final, "hang-aborted") {
		t.Fatalf("expected Interrupt to cancel the hanging tool immediately")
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
