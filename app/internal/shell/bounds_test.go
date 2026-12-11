package shell

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func assertJSONKeys(t *testing.T, v any, want string) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != want {
		t.Fatalf("json = %s, want %s", b, want)
	}
}

// logCount counts BoundsStore log lines.
type logCount struct {
	mu    sync.Mutex
	lines []string
}

func (l *logCount) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, format)
}

func (l *logCount) n() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.lines)
}

func TestBoundsStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cfg", "ApexCode", "windows.json") // parents created on write
	s := NewBoundsStore(path)
	if _, ok := s.Last(); ok {
		t.Fatal("empty store has a last bounds")
	}
	a := Bounds{X: 10, Y: 20, Width: 800, Height: 600, ScreenID: "A"}
	b := Bounds{X: -30, Y: 0, Width: 1000, Height: 700, ScreenID: "B"}
	s.Put(a)
	s.Put(b)
	s.Put(Bounds{Width: 0, Height: 10, ScreenID: "C"}) // invalid: ignored
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	r := NewBoundsStore(path)
	if got, ok := r.Last(); !ok || got != b {
		t.Fatalf("last = %+v, %v", got, ok)
	}
	if got, ok := r.Screen("A"); !ok || got != a {
		t.Fatalf("A = %+v, %v", got, ok)
	}
	if _, ok := r.Screen("C"); ok {
		t.Fatal("invalid bounds persisted")
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `"version": 1`) || !strings.Contains(string(data), `"lastScreenId": "B"`) {
		t.Fatalf("file = %s", data)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("temp files left behind: %v", entries)
	}
}

func TestBoundsStoreDebouncesWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "windows.json")
	s := NewBoundsStore(path)
	s.delay = 20 * time.Millisecond
	t.Cleanup(s.Close)
	for i := range 50 {
		s.Put(Bounds{X: i, Y: i, Width: 600, Height: 400, ScreenID: "A"})
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("Put wrote synchronously")
	}
	waitUntil(t, "debounced write", func() bool {
		b, ok := NewBoundsStore(path).Last()
		return ok && b.X == 49
	})
}

func TestBoundsStoreFlushSoonAndClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "windows.json")
	s := NewBoundsStore(path)
	s.delay = time.Hour
	s.Put(Bounds{X: 1, Y: 2, Width: 600, Height: 400, ScreenID: "A"})
	s.FlushSoon()
	waitUntil(t, "flush soon", func() bool { _, ok := NewBoundsStore(path).Last(); return ok })

	s.Put(Bounds{X: 3, Y: 4, Width: 600, Height: 400, ScreenID: "A"})
	s.Close()
	s.Close()
	s.Put(Bounds{X: 5, Y: 6, Width: 600, Height: 400, ScreenID: "A"}) // after Close: ignored
	if b, _ := NewBoundsStore(path).Last(); b.X != 3 {
		t.Fatalf("after close = %+v", b)
	}
	if b, _ := s.Last(); b.X != 3 {
		t.Fatalf("in memory after close = %+v", b)
	}
}

func TestBoundsStoreMemoryOnly(t *testing.T) {
	s := NewBoundsStore("")
	b := Bounds{X: 1, Y: 1, Width: 600, Height: 400, ScreenID: "A"}
	s.Put(b)
	s.FlushSoon()
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if got, ok := s.Last(); !ok || got != b {
		t.Fatalf("last = %+v, %v", got, ok)
	}
}

func TestBoundsStoreUnwritableKeepsMemory(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	logs := &logCount{}
	s := newBoundsStore(filepath.Join(blocker, "sub", "windows.json"), logs.logf) // a file where a directory must go
	s.delay = time.Hour
	b := Bounds{X: 1, Y: 1, Width: 600, Height: 400, ScreenID: "A"}
	s.Put(b)
	if err := s.Flush(); err == nil {
		t.Fatal("flush into a file path succeeded")
	}
	s.Put(b)
	_ = s.Flush()
	s.Close()
	if got, ok := s.Last(); !ok || got != b {
		t.Fatalf("memory lost after failed write: %+v, %v", got, ok)
	}
	wantLogs := 2 // the unreadable file at load, then the first failed save only
	if runtime.GOOS == "windows" {
		// Windows returns ERROR_PATH_NOT_FOUND (os.ErrNotExist) when traversing through a file on load.
		wantLogs = 1
	}
	if logs.n() != wantLogs {
		t.Fatalf("logged %d times, want %d", logs.n(), wantLogs)
	}
}

func TestBoundsStoreRejectsBadFiles(t *testing.T) {
	cases := map[string]string{
		"corrupt":        `{"version":1,"screens":`,
		"wrong version":  `{"version":9,"lastScreenId":"A","screens":{"A":{"x":0,"y":0,"width":600,"height":400,"screenId":"A"}}}`,
		"float size":     `{"version":1,"lastScreenId":"A","screens":{"A":{"x":0,"y":0,"width":1e400,"height":400,"screenId":"A"}}}`,
		"oversized":      `{"version":1,"pad":"` + strings.Repeat("x", maxBoundsFileSize) + `"}`,
		"not an object":  `[1,2,3]`,
		"missing screen": `{"version":1,"lastScreenId":"A","screens":{"A":{"x":0,"y":0,"width":600,"height":400}}}`,
		"zero size":      `{"version":1,"lastScreenId":"A","screens":{"A":{"x":0,"y":0,"width":0,"height":400,"screenId":"A"}}}`,
		"negative size":  `{"version":1,"lastScreenId":"A","screens":{"A":{"x":0,"y":0,"width":-5,"height":400,"screenId":"A"}}}`,
		"absurd coord":   `{"version":1,"lastScreenId":"A","screens":{"A":{"x":900000000,"y":0,"width":600,"height":400,"screenId":"A"}}}`,
		"key mismatch":   `{"version":1,"lastScreenId":"A","screens":{"A":{"x":0,"y":0,"width":600,"height":400,"screenId":"B"}}}`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "windows.json")
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			logs := &logCount{}
			s := newBoundsStore(path, logs.logf)
			if logs.n() != 1 {
				t.Fatalf("bad file logged %d times, want once", logs.n())
			}
			if b, ok := s.Last(); ok {
				t.Fatalf("bad file restored %+v", b)
			}
			// The store still works and overwrites the bad file.
			want := Bounds{X: 1, Y: 1, Width: 600, Height: 400, ScreenID: "A"}
			s.Put(want)
			if err := s.Flush(); err != nil {
				t.Fatal(err)
			}
			if got, ok := NewBoundsStore(path).Last(); !ok || got != want {
				t.Fatalf("rewrite = %+v, %v", got, ok)
			}
		})
	}
}

func TestBoundsStoreCapsScreens(t *testing.T) {
	s := NewBoundsStore("")
	for i := range maxSavedScreens + 10 {
		s.Put(Bounds{X: i, Y: 0, Width: 600, Height: 400, ScreenID: "S" + string(rune('a'+i))})
	}
	s.mu.Lock()
	n := len(s.screens)
	s.mu.Unlock()
	if n != maxSavedScreens {
		t.Fatalf("screens = %d, want %d", n, maxSavedScreens)
	}
	if b, ok := s.Last(); !ok || b.X != maxSavedScreens+9 {
		t.Fatalf("last = %+v", b)
	}
}

// Run with -race: Puts racing the timer, FlushSoon and Close never write after Close returns.
func TestBoundsStoreConcurrentClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "windows.json")
	s := NewBoundsStore(path)
	s.delay = time.Millisecond
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 200 {
				s.Put(Bounds{X: i, Y: j, Width: 600, Height: 400, ScreenID: "A"})
				if j%10 == 0 {
					s.FlushSoon()
				}
			}
		}()
	}
	wg.Wait()
	s.Close()
	info1, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	info2, _ := os.Stat(path)
	if !info1.ModTime().Equal(info2.ModTime()) {
		t.Fatal("file written after Close")
	}
	mem, _ := s.Last()
	disk, _ := NewBoundsStore(path).Last()
	if mem != disk {
		t.Fatalf("disk %+v, memory %+v", disk, mem)
	}
}

func TestFitBounds(t *testing.T) {
	primary := ScreenArea{ID: "P", WorkArea: Rect{X: 0, Y: 25, Width: 1440, Height: 875}, Primary: true}
	side := ScreenArea{ID: "S", WorkArea: Rect{X: 1440, Y: 0, Width: 1920, Height: 1080}}
	both := []ScreenArea{side, primary}
	b := func(x, y, w, h int, s string) *Bounds { return &Bounds{X: x, Y: y, Width: w, Height: h, ScreenID: s} }
	cases := []struct {
		name    string
		b       *Bounds
		screens []ScreenArea
		want    Placement
	}{
		{"none saved", nil, both, Placement{ScreenID: "P", Width: 900, Height: 600, Centered: true}},
		{"no screens", b(10, 10, 700, 500, "S"), nil, Placement{Width: 700, Height: 500, Centered: true}},
		{"restore on its screen", b(100, 50, 700, 500, "S"), both, Placement{ScreenID: "S", X: 100, Y: 50, Width: 700, Height: 500}},
		{"saved screen unplugged", b(100, 50, 700, 500, "gone"), both, Placement{ScreenID: "P", Width: 700, Height: 500, Centered: true}},
		{"missing screen id", &Bounds{X: 5, Y: 5, Width: 700, Height: 500}, both, Placement{ScreenID: "P", Width: 900, Height: 600, Centered: true}},
		{"no primary flag", b(1, 1, 700, 500, "gone"), []ScreenArea{side}, Placement{ScreenID: "S", Width: 700, Height: 500, Centered: true}},
		{"too small", b(10, 10, 100, 50, "S"), both, Placement{ScreenID: "S", X: 10, Y: 10, Width: 480, Height: 320}},
		{"bigger than work area", b(0, 0, 5000, 4000, "P"), both, Placement{ScreenID: "P", X: 0, Y: 0, Width: 1440, Height: 875}},
		{"off right edge", b(5000, 10, 700, 500, "S"), both, Placement{ScreenID: "S", X: 1920 - visibleStrip, Y: 10, Width: 700, Height: 500}},
		{"off left edge", b(-5000, 10, 700, 500, "S"), both, Placement{ScreenID: "S", X: visibleStrip - 700, Y: 10, Width: 700, Height: 500}},
		{"title bar above work area", b(10, -200, 700, 500, "S"), both, Placement{ScreenID: "S", X: 10, Y: 0, Width: 700, Height: 500}},
		{"below bottom edge", b(10, 5000, 700, 500, "S"), both, Placement{ScreenID: "S", X: 10, Y: 1080 - titleStrip, Width: 700, Height: 500}},
		{"invalid size uses default", b(10, 10, -1, 0, "S"), both, Placement{ScreenID: "P", Width: 900, Height: 600, Centered: true}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := FitBounds(c.b, c.screens, 900, 600, 480, 320); got != c.want {
				t.Fatalf("FitBounds = %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestRelativeBounds(t *testing.T) {
	s := ScreenArea{ID: "S", WorkArea: Rect{X: 1440, Y: 25, Width: 1920, Height: 1055}}
	got := RelativeBounds(Rect{X: 1540, Y: 75, Width: 800, Height: 600}, s)
	if got != (Bounds{X: 100, Y: 50, Width: 800, Height: 600, ScreenID: "S"}) {
		t.Fatalf("RelativeBounds = %+v", got)
	}
	// Round trip: what is recorded is restored to the same absolute spot.
	p := FitBounds(&got, []ScreenArea{s}, 900, 600, 480, 320)
	if s.WorkArea.X+p.X != 1540 || s.WorkArea.Y+p.Y != 75 {
		t.Fatalf("round trip placement = %+v", p)
	}
}

func TestBoundsStoreMainAndOpenWindowsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "windows.json")
	s := NewBoundsStore(path)
	mainB := Bounds{X: 40, Y: 60, Width: 1440, Height: 900, ScreenID: "P"}
	secB := Bounds{X: 120, Y: 80, Width: 960, Height: 640, ScreenID: "P"}
	detB := Bounds{X: 200, Y: 100, Width: 880, Height: 620, ScreenID: "S"}
	s.PutMain(mainB)
	s.PutOpenWindows([]SavedWindow{
		{ID: "w1", Kind: KindSecondary, Title: "Workspace 2", Bounds: &secB},
		{ID: "w2", Kind: KindDetached, Title: "Build", ThreadID: "t3", Bounds: &detB},
		{ID: MainID, Kind: KindMain},                                 // ignored
		{ID: "w3", Kind: KindDetached, Title: "Missing ThreadID"},    // ignored
		{ID: "w2", Kind: KindDetached, Title: "Dup", ThreadID: "t4"}, // duplicate ID ignored
	})
	s.Close()

	reloaded := NewBoundsStore(path)
	t.Cleanup(reloaded.Close)

	gotMain, ok := reloaded.MainBounds()
	if !ok || gotMain != mainB {
		t.Fatalf("MainBounds = %+v, %v; want %+v", gotMain, ok, mainB)
	}
	gotWins := reloaded.OpenWindows()
	if len(gotWins) != 2 {
		t.Fatalf("OpenWindows = %+v, want 2 entries", gotWins)
	}
	if gotWins[0].ID != "w1" || gotWins[0].Kind != KindSecondary || gotWins[0].Bounds == nil || *gotWins[0].Bounds != secB {
		t.Fatalf("OpenWindows[0] = %+v", gotWins[0])
	}
	if gotWins[1].ID != "w2" || gotWins[1].Kind != KindDetached || gotWins[1].ThreadID != "t3" || gotWins[1].Bounds == nil || *gotWins[1].Bounds != detB {
		t.Fatalf("OpenWindows[1] = %+v", gotWins[1])
	}
}
