package shell

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"apex/app/internal/acp/acptest"
)

const (
	defaultCISoakDuration = 2500 * time.Millisecond
	soakThreadCount       = 8
	// Generous steady-state HeapAlloc ceiling (256 MiB) for 8 * 4 MiB = 32 MiB live ring buffers plus Go/-race
	// runtime overhead, avoiding CI flakiness while catching unbounded memory growth.
	maxSoakHeapAllocBytes = 256 << 20
)

func configuredSoakDuration(t testing.TB) time.Duration {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv("APEXCODE_SOAK_DURATION"))
	if raw == "" {
		return defaultCISoakDuration
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		t.Fatalf("invalid APEXCODE_SOAK_DURATION %q: %v", raw, err)
	}
	return d
}

type threadSeqStats struct {
	lastSeq       int64
	turnsComplete int
	bytesStreamed int64
	seqErr        error
}

// soakEmitter validates per-thread monotonic seq continuity in O(1) memory without retaining emitted event slices.
type soakEmitter struct {
	mu      sync.Mutex
	threads map[string]*threadSeqStats
	rosters int64
	lastVer int64
	verErr  error
}

func newSoakEmitter() *soakEmitter {
	return &soakEmitter{threads: map[string]*threadSeqStats{}}
}

func (e *soakEmitter) Emit(event string, data any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch event {
	case EventSession:
		ev := data.(SessionEvent)
		st := e.threads[ev.ThreadID]
		if st == nil {
			st = &threadSeqStats{}
			e.threads[ev.ThreadID] = st
		}
		if st.seqErr == nil && ev.Seq != st.lastSeq+1 {
			st.seqErr = fmt.Errorf("thread %s seq jump: got %d after %d (kind=%s)",
				ev.ThreadID, ev.Seq, st.lastSeq, ev.Kind)
		}
		st.lastSeq = ev.Seq
		st.bytesStreamed += int64(len(ev.Text) + len(ev.Message))
		if ev.Kind == EvTurnComplete {
			st.turnsComplete++
		}
	case EventThreadsChanged:
		r := data.(ThreadRoster)
		e.rosters++
		if e.verErr == nil && r.Version <= e.lastVer {
			e.verErr = fmt.Errorf("roster version regressed: got %d after %d", r.Version, e.lastVer)
		}
		e.lastVer = r.Version
	}
}

func (e *soakEmitter) stats(threadID string) threadSeqStats {
	e.mu.Lock()
	defer e.mu.Unlock()
	if st := e.threads[threadID]; st != nil {
		return *st
	}
	return threadSeqStats{}
}

func (e *soakEmitter) checkErrors() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.verErr != nil {
		return e.verErr
	}
	for _, st := range e.threads {
		if st.seqErr != nil {
			return st.seqErr
		}
	}
	return nil
}

func TestEightThreadStreamingSoak(t *testing.T) {
	duration := configuredSoakDuration(t)

	// Warm up runtime pools once so our goroutine baseline is clean and deterministic.
	{
		warmM, _, _ := newTestSessions(t)
		th := createThread(t, warmM, CreateThreadRequest{})
		waitThreadState(t, warmM, th.ThreadID, StateIdle)
		warmM.Shutdown()
	}
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	baseGoroutines := runtime.NumGoroutine()

	em := newSoakEmitter()
	reg := NewWorkspaceRegistry(em)
	reg.branch = func(string) string { return "feat/soak" }
	ws1, err := reg.Add(AddWorkspaceRequest{Name: "soak-1", Roots: []string{t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	ws2, err := reg.Add(AddWorkspaceRequest{Name: "soak-2", Roots: []string{t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}

	m := NewSessionManager(em, reg)
	m.lookup = fakeLookup
	m.branch = func(string) string { return "feat/soak" }
	defer m.Shutdown()

	ids := make([]string, 0, soakThreadCount)
	for i := 0; i < soakThreadCount; i++ {
		wsID := ws1.ID
		harness := "fake"
		if i%2 == 1 {
			wsID = ws2.ID
			harness = "fake2"
		}
		info, err := m.CreateThread(CreateThreadRequest{
			WorkspaceID: wsID,
			Harness:     harness,
			Title:       fmt.Sprintf("Soak-%d", i+1),
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, info.ThreadID)
	}
	for _, id := range ids {
		waitThreadState(t, m, id, StateIdle)
	}

	// Each turn streams 32 * 16 KiB = 512 KiB; >=10 turns guarantees >5 MiB per thread (>4 MiB ringByteCap).
	const (
		chunksPerTurn = 32
		bytesPerChunk = 16 << 10
		minTurns      = 10
	)

	stopReaders := make(chan struct{})
	var readerWG sync.WaitGroup
	// Concurrent snapshot/roster readers exercising detached/pane hydration paths throughout the soak.
	for r := 0; r < 2; r++ {
		readerWG.Add(1)
		go func(worker int) {
			defer readerWG.Done()
			idx := worker
			for {
				select {
				case <-stopReaders:
					return
				default:
				}
				id := ids[idx%len(ids)]
				idx++
				_, _ = m.Snapshot(id)
				if idx%4 == 0 {
					_ = m.Roster()
				}
				time.Sleep(2 * time.Millisecond)
			}
		}(r)
	}

	start := time.Now()
	var wg sync.WaitGroup
	errCh := make(chan error, soakThreadCount)

	for _, id := range ids {
		wg.Add(1)
		go func(threadID string) {
			defer wg.Done()
			for turn := 1; turn <= minTurns || time.Since(start) < duration; turn++ {
				prompt := fmt.Sprintf("%s%d:%d:%s-t%d", acptest.PrefixSoak, chunksPerTurn, bytesPerChunk, threadID, turn)
				if err := m.SendPrompt(threadID, prompt); err != nil {
					errCh <- fmt.Errorf("%s turn %d SendPrompt: %w", threadID, turn, err)
					return
				}
				turnDeadline := time.Now().Add(30 * time.Second)
				for {
					st := em.stats(threadID)
					snap, sErr := m.Snapshot(threadID)
					if sErr != nil {
						errCh <- fmt.Errorf("%s turn %d Snapshot: %w", threadID, turn, sErr)
						return
					}
					if st.turnsComplete >= turn && snap.State == StateIdle {
						break
					}
					if time.Now().After(turnDeadline) {
						errCh <- fmt.Errorf("%s turn %d timed out (state=%s completed=%d)",
							threadID, turn, snap.State, st.turnsComplete)
						return
					}
					time.Sleep(1 * time.Millisecond)
				}
			}
		}(id)
	}

	wg.Wait()
	close(stopReaders)
	readerWG.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatal(err)
	}
	if err := em.checkErrors(); err != nil {
		t.Fatal(err)
	}

	var totalBytes int64
	var totalEvents int64
	for _, id := range ids {
		st := em.stats(id)
		totalBytes += st.bytesStreamed
		totalEvents += st.lastSeq

		snap, err := m.Snapshot(id)
		if err != nil {
			t.Fatal(err)
		}
		if snap.LastSeq != st.lastSeq {
			t.Fatalf("%s snapshot LastSeq=%d != last emitted seq=%d", id, snap.LastSeq, st.lastSeq)
		}
		if !snap.Truncated {
			t.Fatalf("%s expected Truncated=true after streaming %d bytes", id, st.bytesStreamed)
		}
		if len(snap.Events) > ringCap {
			t.Fatalf("%s len(Events)=%d exceeds ringCap=%d", id, len(snap.Events), ringCap)
		}

		th, err := m.get(id)
		if err != nil {
			t.Fatal(err)
		}
		th.mu.Lock()
		ringBytes := th.ring.bytes
		th.mu.Unlock()
		if ringBytes > ringByteCap {
			t.Fatalf("%s ring.bytes=%d exceeds ringByteCap=%d", id, ringBytes, ringByteCap)
		}
	}

	runtime.GC()
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	t.Logf("8-thread soak complete in %s: streamed %.1f MiB across %d events; live HeapAlloc=%.1f MiB",
		time.Since(start).Round(time.Millisecond),
		float64(totalBytes)/(1<<20),
		totalEvents,
		float64(ms.HeapAlloc)/(1<<20),
	)
	if ms.HeapAlloc > maxSoakHeapAllocBytes {
		t.Fatalf("HeapAlloc %d MiB exceeds bound %d MiB", ms.HeapAlloc>>20, maxSoakHeapAllocBytes>>20)
	}

	// Shut down all 8 ACP children and verify zero goroutine leaks.
	m.Shutdown()
	waitUntil(t, "soak goroutines return to baseline", func() bool {
		runtime.GC()
		return runtime.NumGoroutine() <= baseGoroutines+2
	})
}

func BenchmarkEventRingByteCap(b *testing.B) {
	r := newEventRing(ringCap)
	chunk := strings.Repeat("x", 8192)
	b.ReportAllocs()
	b.SetBytes(int64(len(chunk)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		seq := int64(i + 1)
		if i%64 == 0 {
			r.add(SessionEvent{Seq: seq, Kind: EvToolCall, ToolCallID: fmt.Sprintf("tc-%d", i), Title: "Bench", Status: "completed"})
		} else {
			r.add(SessionEvent{Seq: seq, Kind: EvAgentChunk, Text: chunk})
		}
	}
	if r.bytes > ringByteCap {
		b.Fatalf("ring.bytes=%d exceeds ringByteCap=%d", r.bytes, ringByteCap)
	}
}

func BenchmarkEightThreadStream(b *testing.B) {
	em := newSoakEmitter()
	reg := NewWorkspaceRegistry(em)
	reg.branch = func(string) string { return "feat/bench" }
	ws, err := reg.Add(AddWorkspaceRequest{Name: "bench", Roots: []string{b.TempDir()}})
	if err != nil {
		b.Fatal(err)
	}
	m := NewSessionManager(em, reg)
	m.lookup = fakeLookup
	m.branch = func(string) string { return "feat/bench" }
	defer m.Shutdown()

	ids := make([]string, 0, soakThreadCount)
	for i := 0; i < soakThreadCount; i++ {
		info, err := m.CreateThread(CreateThreadRequest{WorkspaceID: ws.ID, Harness: "fake"})
		if err != nil {
			b.Fatal(err)
		}
		ids = append(ids, info.ThreadID)
	}
	for _, id := range ids {
		deadline := time.Now().Add(15 * time.Second)
		for {
			s, err := m.Snapshot(id)
			if err == nil && s.State == StateIdle {
				break
			}
			if time.Now().After(deadline) {
				b.Fatalf("timed out starting %s", id)
			}
			time.Sleep(1 * time.Millisecond)
		}
	}

	const (
		chunks = 8
		sz     = 4096
	)
	b.ReportAllocs()
	b.SetBytes(int64(soakThreadCount * chunks * sz))
	b.ResetTimer()
	for iter := 0; iter < b.N; iter++ {
		var wg sync.WaitGroup
		for _, id := range ids {
			wg.Add(1)
			go func(threadID string) {
				defer wg.Done()
				prev := em.stats(threadID).turnsComplete
				prompt := fmt.Sprintf("%s%d:%d:b%d", acptest.PrefixSoak, chunks, sz, iter)
				if err := m.SendPrompt(threadID, prompt); err != nil {
					b.Errorf("%s SendPrompt: %v", threadID, err)
					return
				}
				for {
					st := em.stats(threadID)
					s, _ := m.Snapshot(threadID)
					if st.turnsComplete > prev && s.State == StateIdle {
						return
					}
					time.Sleep(500 * time.Microsecond)
				}
			}(id)
		}
		wg.Wait()
	}
	b.StopTimer()
}
