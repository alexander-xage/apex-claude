package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Rect is a rectangle in the DIP (device-independent pixel) coordinates Wails reports.
type Rect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// Bounds is a detached window's placement on one monitor, in DIP. X and Y are relative to the origin of that
// screen's work area (the screen minus menu bar, dock and taskbars), so a saved placement survives the monitors being
// rearranged.
type Bounds struct {
	X        int    `json:"x"`
	Y        int    `json:"y"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	ScreenID string `json:"screenId"`
}

// maxDim bounds every coordinate and size read back from disk or the host; anything beyond it is corrupt.
const maxDim = 100_000

func (b Bounds) valid() bool {
	return b.ScreenID != "" && b.Width > 0 && b.Height > 0 && b.Width <= maxDim && b.Height <= maxDim &&
		b.X >= -maxDim && b.X <= maxDim && b.Y >= -maxDim && b.Y <= maxDim
}

// ScreenArea is one monitor as FitBounds sees it: its id and its work area in absolute DIP.
type ScreenArea struct {
	ID       string
	WorkArea Rect
	Primary  bool
}

// RelativeBounds turns a window's absolute DIP rectangle into Bounds relative to the screen it is on.
func RelativeBounds(abs Rect, s ScreenArea) Bounds {
	return Bounds{X: abs.X - s.WorkArea.X, Y: abs.Y - s.WorkArea.Y, Width: abs.Width, Height: abs.Height, ScreenID: s.ID}
}

// Placement is where to open a window. With Centered set the window is centered on ScreenID's work area and X, Y
// are unused; otherwise X, Y are relative to that work area. An empty ScreenID means no screen is known: center the
// window wherever the host likes.
type Placement struct {
	ScreenID string
	X, Y     int
	Width    int
	Height   int
	Centered bool
}

// Clamping: at least visibleStrip DIP of the window's width and its titleStrip-high title bar stay inside the work
// area, so a window can always be grabbed and moved back.
const (
	visibleStrip = 100
	titleStrip   = 32
)

// FitBounds places a window that last had bounds b (nil for none) on the current screens. The saved size is kept
// when valid (else defW x defH), raised to the minimum and capped to the target work area. The saved position is
// kept when its screen still exists, clamped so the title bar stays reachable; when the screen is gone the window is
// centered on the primary screen. FitBounds never fails: bad input falls back to defaults.
func FitBounds(b *Bounds, screens []ScreenArea, defW, defH, minW, minH int) Placement {
	w, h := defW, defH
	saved := b != nil && b.valid()
	if saved {
		w, h = b.Width, b.Height
	}
	w, h = max(w, minW), max(h, minH)

	var target *ScreenArea
	if saved {
		for i := range screens {
			if screens[i].ID == b.ScreenID {
				target = &screens[i]
				break
			}
		}
	}
	if target == nil {
		var fallback *ScreenArea
		for i := range screens {
			if screens[i].Primary {
				fallback = &screens[i]
				break
			}
		}
		if fallback == nil && len(screens) > 0 {
			fallback = &screens[0]
		}
		if fallback == nil {
			return Placement{Width: w, Height: h, Centered: true}
		}
		wa := fallback.WorkArea
		return Placement{ScreenID: fallback.ID, Width: capDim(w, wa.Width), Height: capDim(h, wa.Height), Centered: true}
	}

	wa := target.WorkArea
	w, h = capDim(w, wa.Width), capDim(h, wa.Height)
	x := clamp(b.X, min(0, visibleStrip-w), max(0, wa.Width-visibleStrip))
	y := clamp(b.Y, 0, max(0, wa.Height-titleStrip))
	return Placement{ScreenID: target.ID, X: x, Y: y, Width: w, Height: h}
}

// capDim caps a size to a work area dimension, ignoring a degenerate (non-positive) one.
func capDim(v, limit int) int {
	if limit > 0 && v > limit {
		return limit
	}
	return v
}

func clamp(v, lo, hi int) int { return max(lo, min(v, hi)) }

// Bounds file limits.
const (
	boundsFileVersion   = 1
	maxBoundsFileSize   = 64 << 10
	maxSavedScreens     = 32
	maxSavedOpenWindows = 32
)

// boundsSaveDelay debounces writes: a burst of moves and resizes becomes one write.
var boundsSaveDelay = 500 * time.Millisecond

// SavedWindow is one non-main window persisted across restarts.
type SavedWindow struct {
	ID       string  `json:"id"`
	Kind     Kind    `json:"kind"`
	Title    string  `json:"title,omitempty"`
	ThreadID string  `json:"threadId,omitempty"`
	Bounds   *Bounds `json:"bounds,omitempty"`
}

// boundsFile is the JSON written to disk.
type boundsFile struct {
	Version      int               `json:"version"`
	LastScreenID string            `json:"lastScreenId"`
	Screens      map[string]Bounds `json:"screens"`
	MainBounds   *Bounds           `json:"mainBounds,omitempty"`
	OpenWindows  []SavedWindow     `json:"openWindows,omitempty"`
}

// DefaultBoundsPath is <state dir>/windows.json, or "" (memory only) when there is no config dir.
func DefaultBoundsPath() string {
	dir := DefaultStateDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "windows.json")
}

// BoundsStore keeps the last detached-window bounds used on each screen, plus which screen was used last, and
// persists them to a small JSON file. Put only records in memory and arms a debounce timer; the write happens on the
// timer's goroutine, so callers never wait on the disk. Any disk problem (no path, unreadable, corrupt, unwritable)
// leaves the store working in memory and is logged once.
//
// Locking: writeMu serializes file writes and is taken before mu; mu guards the data and is never held across I/O.
type BoundsStore struct {
	path  string
	delay time.Duration
	logf  func(format string, args ...any)

	writeMu sync.Mutex

	mu          sync.Mutex
	last        string
	screens     map[string]Bounds
	mainBounds  *Bounds
	openWindows []SavedWindow
	dirty       bool
	timer       *time.Timer
	closed      bool
	logged      bool // a failed save was logged; later ones are not
}

// NewBoundsStore loads the store at path; an empty path keeps it in memory only. A missing or bad file starts empty.
func NewBoundsStore(path string) *BoundsStore { return newBoundsStore(path, log.Printf) }

func newBoundsStore(path string, logf func(format string, args ...any)) *BoundsStore {
	s := &BoundsStore{path: path, delay: boundsSaveDelay, logf: logf, screens: map[string]Bounds{}}
	if path == "" {
		return s
	}
	f, err := readBoundsFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		if logf != nil {
			logf("apexcode: ignoring window bounds file %s: %v", path, err)
		}
	default:
		dropped := 0
		for id, b := range f.Screens {
			if b.valid() && b.ScreenID == id && len(s.screens) < maxSavedScreens {
				s.screens[id] = b
			} else {
				dropped++
			}
		}
		if dropped > 0 && logf != nil {
			logf("apexcode: dropped %d invalid entries from window bounds file %s", dropped, path)
		}
		if _, ok := s.screens[f.LastScreenID]; ok {
			s.last = f.LastScreenID
		}
		if f.MainBounds != nil && f.MainBounds.valid() {
			mb := *f.MainBounds
			s.mainBounds = &mb
		}
		if len(f.OpenWindows) > 0 {
			s.openWindows = sanitizeSavedWindows(f.OpenWindows)
		}
	}
	return s
}

func sanitizeSavedWindows(in []SavedWindow) []SavedWindow {
	if len(in) == 0 {
		return nil
	}
	out := make([]SavedWindow, 0, min(len(in), maxSavedOpenWindows))
	seenID := make(map[string]bool, len(in))
	seenThread := make(map[string]bool, len(in))
	for _, w := range in {
		if len(out) >= maxSavedOpenWindows {
			break
		}
		if w.ID == "" || w.ID == MainID || seenID[w.ID] {
			continue
		}
		switch w.Kind {
		case KindSecondary:
			w.ThreadID = ""
		case KindDetached:
			if w.ThreadID == "" || seenThread[w.ThreadID] {
				continue
			}
			seenThread[w.ThreadID] = true
		default:
			continue
		}
		seenID[w.ID] = true
		cp := SavedWindow{
			ID:       w.ID,
			Kind:     w.Kind,
			Title:    w.Title,
			ThreadID: w.ThreadID,
		}
		if w.Bounds != nil && w.Bounds.valid() {
			b := *w.Bounds
			cp.Bounds = &b
		}
		out = append(out, cp)
	}
	return out
}

func readBoundsFile(path string) (boundsFile, error) {
	var f boundsFile
	fh, err := os.Open(path)
	if err != nil {
		return f, err
	}
	defer fh.Close()
	data, err := io.ReadAll(io.LimitReader(fh, maxBoundsFileSize+1))
	if err != nil {
		return f, err
	}
	if len(data) > maxBoundsFileSize {
		return f, fmt.Errorf("larger than %d bytes", maxBoundsFileSize)
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return f, err
	}
	if f.Version != boundsFileVersion {
		return boundsFile{}, fmt.Errorf("unsupported version %d", f.Version)
	}
	return f, nil
}

// Put records b as the bounds for its screen and makes that screen the last used. Invalid bounds are ignored.
func (s *BoundsStore) Put(b Bounds) {
	if !b.valid() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if _, ok := s.screens[b.ScreenID]; !ok && len(s.screens) >= maxSavedScreens {
		for id := range s.screens { // evict any screen but the last used one
			if id != s.last {
				delete(s.screens, id)
				break
			}
		}
	}
	s.screens[b.ScreenID] = b
	s.last = b.ScreenID
	s.dirty = true
	s.scheduleLocked(s.delay)
}

// Last returns the bounds most recently used on any screen.
func (s *BoundsStore) Last() (Bounds, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.screens[s.last]
	return b, ok
}

// Screen returns the bounds last used on one screen.
func (s *BoundsStore) Screen(id string) (Bounds, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.screens[id]
	return b, ok
}

// MainBounds returns the last saved bounds of the main window.
func (s *BoundsStore) MainBounds() (Bounds, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mainBounds == nil {
		return Bounds{}, false
	}
	return *s.mainBounds, true
}

// PutMain records the main window's bounds and schedules a debounced save.
func (s *BoundsStore) PutMain(b Bounds) {
	if !b.valid() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	cp := b
	s.mainBounds = &cp
	s.dirty = true
	s.scheduleLocked(s.delay)
}

// OpenWindows returns a copy of the saved non-main windows roster.
func (s *BoundsStore) OpenWindows() []SavedWindow {
	s.mu.Lock()
	defer s.mu.Unlock()
	return sanitizeSavedWindows(s.openWindows)
}

// PutOpenWindows records the current non-main windows roster and schedules a debounced save.
func (s *BoundsStore) PutOpenWindows(wins []SavedWindow) {
	clean := sanitizeSavedWindows(wins)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.openWindows = clean
	s.dirty = true
	s.scheduleLocked(s.delay)
}

// FlushSoon asks for a write right away, on the timer's goroutine; it does not wait for it.
func (s *BoundsStore) FlushSoon() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed && s.dirty {
		s.scheduleLocked(0)
	}
}

func (s *BoundsStore) scheduleLocked(d time.Duration) {
	if s.path == "" {
		return
	}
	if s.timer == nil {
		s.timer = time.AfterFunc(d, s.onTimer)
		return
	}
	s.timer.Reset(d)
}

func (s *BoundsStore) onTimer() {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if !closed {
		_ = s.Flush()
	}
}

// Flush writes pending changes now. A failed write keeps them pending for the next attempt.
func (s *BoundsStore) Flush() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	if !s.dirty || s.path == "" {
		s.mu.Unlock()
		return nil
	}
	f := boundsFile{
		Version:      boundsFileVersion,
		LastScreenID: s.last,
		Screens:      make(map[string]Bounds, len(s.screens)),
		OpenWindows:  sanitizeSavedWindows(s.openWindows),
	}
	if s.mainBounds != nil {
		mb := *s.mainBounds
		f.MainBounds = &mb
	}
	for id, b := range s.screens {
		f.Screens[id] = b
	}
	s.dirty = false
	s.mu.Unlock()

	err := writeBoundsFile(s.path, f)
	if err != nil {
		s.mu.Lock()
		s.dirty = true
		s.mu.Unlock()
		s.logOnce("apexcode: saving window bounds to %s: %v", s.path, err)
	}
	return err
}

// Close stops the debounce timer and writes once. Later Puts are ignored. It is idempotent.
func (s *BoundsStore) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	if s.timer != nil {
		s.timer.Stop()
	}
	s.mu.Unlock()
	_ = s.Flush()
}

func (s *BoundsStore) logOnce(format string, args ...any) {
	s.mu.Lock()
	first := !s.logged
	s.logged = true
	s.mu.Unlock()
	if first && s.logf != nil {
		s.logf(format, args...)
	}
}

// writeBoundsFile writes atomically: a temp file in the same directory, renamed over the target.
func writeBoundsFile(path string, f boundsFile) error {
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".windows-*.json")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(append(data, '\n'))
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}
