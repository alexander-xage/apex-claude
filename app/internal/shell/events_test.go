package shell

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRingCoalescesAdjacentTextOnly(t *testing.T) {
	r := newEventRing(100)
	r.add(SessionEvent{Seq: 1, Kind: EvAgentChunk, Text: "a"})
	r.add(SessionEvent{Seq: 2, Kind: EvAgentChunk, Text: "b"})
	r.add(SessionEvent{Seq: 3, Kind: EvThoughtChunk, Text: "t"})
	r.add(SessionEvent{Seq: 4, Kind: EvAgentChunk, Text: "c"})
	r.add(SessionEvent{Seq: 5, Kind: EvState, State: StateIdle})
	r.add(SessionEvent{Seq: 6, Kind: EvAgentChunk, Text: "d"})
	got := r.snapshot()
	if len(got) != 3 || got[0].Text != "ab" || got[0].Seq != 2 || got[1].Text != "t" || got[2].Text != "cd" || got[2].Seq != 6 {
		t.Fatalf("ring = %+v", got)
	}
	r.add(SessionEvent{Seq: 7, Kind: EvAgentChunk, Text: "x", SessionID: "other"})
	if got := r.snapshot(); len(got) != 4 {
		t.Fatalf("chunks from another session must not coalesce: %+v", got)
	}
}

func TestRingMergesToolUpdatesWithoutMutatingHandedOutEvents(t *testing.T) {
	r := newEventRing(100)
	loc := []Location{{Path: "a"}}
	call := SessionEvent{Seq: 1, Kind: EvToolCall, ToolCallID: "t1", Title: "T", Status: "pending", Locations: &loc}
	r.add(call)
	r.add(SessionEvent{Seq: 2, Kind: EvAgentChunk, Text: "between"})
	before := r.snapshot()
	content := []ToolContent{{Type: "text", Text: "out"}}
	r.add(SessionEvent{Seq: 3, Kind: EvToolUpdate, ToolCallID: "t1", Status: "completed", Content: &content})
	r.add(SessionEvent{Seq: 4, Kind: EvToolUpdate, ToolCallID: "t2", Status: "in_progress"})
	r.add(SessionEvent{Seq: 5, Kind: EvToolUpdate, ToolCallID: "t2", Title: "Late title"})
	got := r.snapshot()
	if len(got) != 3 {
		t.Fatalf("ring = %+v", got)
	}
	t1 := got[0]
	if t1.Seq != 1 || t1.Kind != EvToolCall || t1.Status != "completed" || t1.Title != "T" || (*t1.Content)[0].Text != "out" ||
		(*t1.Locations)[0].Path != "a" {
		t.Fatalf("merged t1 = %+v", t1)
	}
	if t2 := got[2]; t2.Kind != EvToolUpdate || t2.Seq != 4 || t2.Status != "in_progress" || t2.Title != "Late title" {
		t.Fatalf("orphan t2 = %+v", t2)
	}
	if before[0].Status != "pending" || before[0].Content != nil || call.Status != "pending" {
		t.Fatalf("merge wrote through to an earlier copy: %+v", before[0])
	}
}

func TestRingEvictsOldestByCountAndFlagsTruncationOnlyOnEviction(t *testing.T) {
	r := newEventRing(20)
	for i := int64(1); i <= 20; i++ {
		r.add(SessionEvent{Seq: i, Kind: EvSystem, Message: "m"})
	}
	if r.truncated || len(r.snapshot()) != 20 {
		t.Fatalf("at exact count cap should not truncate: truncated=%v len=%d", r.truncated, len(r.snapshot()))
	}
	for i := int64(21); i <= 25; i++ {
		r.add(SessionEvent{Seq: i, Kind: EvSystem, Message: "m"})
	}
	got := r.snapshot()
	if !r.truncated || len(got) > 20 || got[len(got)-1].Seq != 25 {
		t.Fatalf("len %d truncated %v last %+v", len(got), r.truncated, got[len(got)-1])
	}
	for i := 1; i < len(got); i++ {
		if got[i].Seq != got[i-1].Seq+1 {
			t.Fatalf("eviction broke order: %+v", got)
		}
	}
	r.reset()
	if r.truncated || r.bytes != 0 || len(r.snapshot()) != 0 {
		t.Fatal("reset left state behind")
	}
	r.add(SessionEvent{Seq: 30, Kind: EvClear})
	if len(r.snapshot()) != 0 {
		t.Fatal("clear events must not be stored")
	}
}

func TestRingEvictsByByteCapAcrossChunksAndToolUpdates(t *testing.T) {
	ev1 := SessionEvent{Seq: 1, Kind: EvUserMessage, Text: strings.Repeat("a", 1024)}
	ev2 := SessionEvent{Seq: 2, Kind: EvUserMessage, Text: strings.Repeat("b", 1024)}
	exactCap := eventBytes(ev1) + eventBytes(ev2)

	r := newEventRingWithCaps(100, exactCap)
	r.add(ev1)
	r.add(ev2)
	if r.truncated || len(r.snapshot()) != 2 || r.bytes != exactCap {
		t.Fatalf("at exact byte cap should not truncate: truncated=%v len=%d bytes=%d/%d",
			r.truncated, len(r.snapshot()), r.bytes, exactCap)
	}

	// Adding a third event exceeds byteCap -> evicts oldest and latches truncated=true.
	ev3 := SessionEvent{Seq: 3, Kind: EvUserMessage, Text: strings.Repeat("c", 1024)}
	r.add(ev3)
	snap := r.snapshot()
	if !r.truncated || r.bytes > exactCap || len(snap) == 0 || snap[len(snap)-1].Seq != 3 {
		t.Fatalf("after byte eviction: truncated=%v bytes=%d/%d snap=%+v", r.truncated, r.bytes, exactCap, snap)
	}
	for _, e := range snap {
		if e.Seq == 1 {
			t.Fatalf("oldest event seq=1 should have been evicted: %+v", snap)
		}
	}

	// Now test EvToolUpdate growing an existing tool_call past byteCap.
	r2 := newEventRingWithCaps(100, 4096)
	r2.add(SessionEvent{Seq: 1, Kind: EvUserMessage, Text: strings.Repeat("u", 1500)})
	r2.add(SessionEvent{Seq: 2, Kind: EvToolCall, ToolCallID: "tc1", Title: "Read", Status: "pending"})
	if r2.truncated {
		t.Fatalf("unexpected truncation before large tool_update: bytes=%d", r2.bytes)
	}
	bigOut := json.RawMessage(`"` + strings.Repeat("z", 2600) + `"`)
	r2.add(SessionEvent{Seq: 3, Kind: EvToolUpdate, ToolCallID: "tc1", Status: "completed", RawOutput: bigOut})
	snap2 := r2.snapshot()
	if !r2.truncated || r2.bytes > 4096 || len(snap2) != 1 || snap2[0].ToolCallID != "tc1" || snap2[0].Status != "completed" {
		t.Fatalf("tool_update byte eviction failed: truncated=%v bytes=%d snap=%+v", r2.truncated, r2.bytes, snap2)
	}
}

func TestRingClampsSingleOversizedEventOnUTF8Boundary(t *testing.T) {
	const byteCap = 2048
	r := newEventRingWithCaps(100, byteCap)
	// Multi-byte UTF-8 text (4-byte emoji + 3-byte CJK) well over 2048 bytes.
	huge := strings.Repeat("🚀日本語", 500) + "-TAIL-END"
	r.add(SessionEvent{Seq: 1, Kind: EvAgentChunk, Text: huge})

	snap := r.snapshot()
	if !r.truncated {
		t.Fatal("expected truncated=true when clamping oversized single event")
	}
	if r.bytes > byteCap {
		t.Fatalf("r.bytes=%d exceeds byteCap=%d", r.bytes, byteCap)
	}
	if len(snap) != 1 {
		t.Fatalf("expected 1 clamped event, got %d", len(snap))
	}
	if !utf8.ValidString(snap[0].Text) {
		t.Fatalf("clamped text is invalid UTF-8")
	}
	if !strings.HasSuffix(snap[0].Text, "-TAIL-END") {
		t.Fatalf("clamped text should preserve tail, got %q", snap[0].Text)
	}
}

func TestRingLoadEnforcesCountAndByteCaps(t *testing.T) {
	// 1. Under-cap store with truncated=false stays truncated=false.
	under := []SessionEvent{
		{Seq: 1, Kind: EvUserMessage, Text: "hello"},
		{Seq: 2, Kind: EvAgentChunk, Text: "world"},
	}
	r := newEventRingWithCaps(10, 8192)
	r.load(under, false)
	if r.truncated || len(r.snapshot()) != 2 || r.bytes != eventBytes(under[0])+eventBytes(under[1]) {
		t.Fatalf("under-cap load: truncated=%v len=%d bytes=%d", r.truncated, len(r.snapshot()), r.bytes)
	}

	// 2. Under-cap store with persisted truncated=true preserves truncated=true.
	r.load(under, true)
	if !r.truncated || len(r.snapshot()) != 2 {
		t.Fatalf("persisted truncated=true lost on load: truncated=%v", r.truncated)
	}

	// 3. Over-count store evicts oldest and latches truncated=true.
	var many []SessionEvent
	for i := int64(1); i <= 15; i++ {
		many = append(many, SessionEvent{Seq: i, Kind: EvSystem, Message: "item"})
	}
	rCount := newEventRingWithCaps(10, 1<<20)
	rCount.load(many, false)
	gotCount := rCount.snapshot()
	if !rCount.truncated || len(gotCount) > 10 || gotCount[len(gotCount)-1].Seq != 15 {
		t.Fatalf("over-count load: truncated=%v len=%d last=%+v", rCount.truncated, len(gotCount), gotCount)
	}

	// 4. Over-byte store evicts oldest and latches truncated=true.
	var heavy []SessionEvent
	for i := int64(1); i <= 8; i++ {
		heavy = append(heavy, SessionEvent{Seq: i, Kind: EvAgentChunk, Text: strings.Repeat("x", 1024)})
	}
	rBytes := newEventRingWithCaps(100, 4096)
	rBytes.load(heavy, false)
	gotBytes := rBytes.snapshot()
	if !rBytes.truncated || rBytes.bytes > 4096 || len(gotBytes) == 0 || gotBytes[len(gotBytes)-1].Seq != 8 {
		t.Fatalf("over-byte load: truncated=%v bytes=%d snap=%+v", rBytes.truncated, rBytes.bytes, gotBytes)
	}
}

func TestSplitUTF8ChunksAndReplayEquivalence(t *testing.T) {
	// Build a payload > 3 * 32 KiB with multi-byte UTF-8 runes straddling 32 KiB boundaries.
	pattern := "αβγ🚀日本語-line-0123456789\n" // mixed 1-, 2-, 3-, and 4-byte UTF-8 runes
	full := strings.Repeat(pattern, 4000)       // ~120 KiB

	pieces := splitUTF8Chunks(full, maxCoalescedChunkBytes)
	if len(pieces) < 3 {
		t.Fatalf("expected >=3 split pieces, got %d", len(pieces))
	}
	var rejoined strings.Builder
	for i, p := range pieces {
		if len(p) == 0 || len(p) > maxCoalescedChunkBytes {
			t.Fatalf("piece %d invalid length %d", i, len(p))
		}
		if !utf8.ValidString(p) {
			t.Fatalf("piece %d is not valid UTF-8", i)
		}
		rejoined.WriteString(p)
	}
	if rejoined.String() != full {
		t.Fatal("splitUTF8Chunks altered text")
	}

	// Compare reduce() output between unsplit single-event representation and 32 KiB split ring entries + live stream.
	unsplit := []SessionEvent{
		{Seq: 1, Kind: EvUserMessage, Text: "explain"},
		{Seq: 2, Kind: EvThoughtChunk, Text: full},
		{Seq: 3, Kind: EvAgentChunk, Text: full},
		{Seq: 4, Kind: EvTurnComplete, StopReason: "end_turn"},
	}

	ring := newEventRing(ringCap)
	var live []SessionEvent
	seq := int64(0)
	emit := func(kind EventKind, text string) {
		for _, part := range splitUTF8Chunks(text, maxCoalescedChunkBytes) {
			seq++
			ev := SessionEvent{Seq: seq, Kind: kind, Text: part}
			live = append(live, ev)
			ring.add(ev)
		}
	}
	seq++
	u := SessionEvent{Seq: seq, Kind: EvUserMessage, Text: "explain"}
	live = append(live, u)
	ring.add(u)
	emit(EvThoughtChunk, full)
	emit(EvAgentChunk, full)
	seq++
	done := SessionEvent{Seq: seq, Kind: EvTurnComplete, StopReason: "end_turn"}
	live = append(live, done)
	ring.add(done)

	if ring.truncated {
		t.Fatal("ring should not truncate under 4 MiB")
	}
	if len(ring.snapshot()) <= 4 {
		t.Fatalf("expected >32 KiB chunks to stay split in ring, got %d entries", len(ring.snapshot()))
	}
	wantBlocks := reduce(unsplit)
	if gotLive := reduce(live); !equalBlocks(gotLive, wantBlocks) {
		t.Fatalf("live split reduce diverged from unsplit")
	}
	if gotSnap := reduce(ring.snapshot()); !equalBlocks(gotSnap, wantBlocks) {
		t.Fatalf("ring snapshot reduce diverged from unsplit")
	}
}
