package shell

import "testing"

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

func TestRingEvictsOldestAndFlagsTruncation(t *testing.T) {
	r := newEventRing(20)
	for i := int64(1); i <= 25; i++ {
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
	if r.truncated || len(r.snapshot()) != 0 {
		t.Fatal("reset left state behind")
	}
	r.add(SessionEvent{Seq: 30, Kind: EvClear})
	if len(r.snapshot()) != 0 {
		t.Fatal("clear events must not be stored")
	}
}
