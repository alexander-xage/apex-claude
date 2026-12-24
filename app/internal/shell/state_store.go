package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// EventUIPrefsChanged broadcasts updated UI preferences (theme, fontSize) across all open windows.
const EventUIPrefsChanged = "ui:prefs-changed"

// Supported TUI themes and font-size bounds.
const (
	ThemeDarkTUI         = "dark-tui"
	ThemeMidnightBlack   = "midnight-black"
	ThemeHighContrast    = "high-contrast"
	ThemeTokyoNight      = "tokyo-night"
	ThemeGruvboxDark     = "gruvbox-dark"
	ThemeNord            = "nord"
	ThemeCatppuccinMocha = "catppuccin-mocha"
	ThemeLightTUI        = "light-tui"
	ThemeSolarizedLight  = "solarized-light"

	DefaultFontSize = 13
	MinFontSize     = 11
	MaxFontSize     = 18

	DefaultUIScale = 1.0
	MinUIScale     = 0.75
	MaxUIScale     = 2.5
)

// ValidThemes returns the ordered list of supported UI themes.
func ValidThemes() []string {
	return []string{
		ThemeDarkTUI,
		ThemeMidnightBlack,
		ThemeHighContrast,
		ThemeTokyoNight,
		ThemeGruvboxDark,
		ThemeNord,
		ThemeCatppuccinMocha,
		ThemeLightTUI,
		ThemeSolarizedLight,
	}
}

// IsValidTheme reports whether theme is a supported UI theme identifier.
func IsValidTheme(theme string) bool {
	switch theme {
	case ThemeDarkTUI,
		ThemeMidnightBlack,
		ThemeHighContrast,
		ThemeTokyoNight,
		ThemeGruvboxDark,
		ThemeNord,
		ThemeCatppuccinMocha,
		ThemeLightTUI,
		ThemeSolarizedLight:
		return true
	default:
		return false
	}
}

// UI validation errors; surfaced to the frontend as promise rejections.
var (
	ErrInvalidTheme              = errors.New("invalid theme: must be dark-tui, midnight-black, high-contrast, tokyo-night, gruvbox-dark, nord, catppuccin-mocha, light-tui, or solarized-light")
	ErrInvalidFontSize           = errors.New("invalid fontSize: must be between 11 and 18")
	ErrInvalidUIScale            = errors.New("invalid uiScale: must be between 0.75 and 2.5")
	ErrInvalidDefaultProjectsDir = errors.New("invalid defaultProjectsDir: must be empty or an absolute path without control chars and not a filesystem root")
	ErrInvalidDefaultOffloadRoot = errors.New("invalid defaultOffloadRoot: must be empty or an absolute path without control chars and not a filesystem root")
	ErrInvalidLayoutJSON         = errors.New("invalid layoutJson: must be empty or a valid JSON object")
	ErrLayoutTooLarge            = errors.New("layoutJson exceeds maximum size")
)

// Persistence schema version and size limits.
const (
	stateFileVersion        = 1
	maxWorkspacesFileBytes  = 256 << 10
	maxUIStateFileBytes     = 512 << 10
	maxLayoutJSONBytes      = 256 << 10
	maxThreadsFileBytes     = 2 << 20
	maxTranscriptReadBytes  = 8 << 20
	maxTranscriptWriteBytes = 4 << 20
)

// stateSaveDelay debounces high-frequency state and streaming transcript saves.
var stateSaveDelay = 300 * time.Millisecond

// SidebarPlacement maps each sidebar subcategory to "left" or "right".
type SidebarPlacement struct {
	Workspaces string `json:"workspaces,omitempty"`
	Threads    string `json:"threads,omitempty"`
	Apex       string `json:"apex,omitempty"`
	Windows    string `json:"windows,omitempty"`
}

// DefaultSidebarPlacement places Workspaces & Threads on the left, Apex & Windows on the right.
func DefaultSidebarPlacement() SidebarPlacement {
	return SidebarPlacement{
		Workspaces: "left",
		Threads:    "left",
		Apex:       "right",
		Windows:    "right",
	}
}

func normalizeSidebarSide(v, fallback string) string {
	if v == "left" || v == "right" {
		return v
	}
	return fallback
}

func normalizeSidebarPlacement(p SidebarPlacement) SidebarPlacement {
	def := DefaultSidebarPlacement()
	return SidebarPlacement{
		Workspaces: normalizeSidebarSide(p.Workspaces, def.Workspaces),
		Threads:    normalizeSidebarSide(p.Threads, def.Threads),
		Apex:       normalizeSidebarSide(p.Apex, def.Apex),
		Windows:    normalizeSidebarSide(p.Windows, def.Windows),
	}
}

// ACPUIPrefs holds per-ACP harness TUI defaults (model, effort, ultracode, mid-run Enter behavior, and display toggles).
type ACPUIPrefs struct {
	DefaultModel    string `json:"defaultModel,omitempty"`
	DefaultEffort   string `json:"defaultEffort,omitempty"`
	ShowThoughts    *bool  `json:"showThoughts,omitempty"`
	AutoExpandTools bool   `json:"autoExpandTools,omitempty"`
	Ultracode       bool   `json:"ultracode,omitempty"`
	MidRunDelivery  string `json:"midRunDelivery,omitempty"` // "queue" | "steer"
}

func normalizeMidRunDelivery(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "steer":
		return "steer"
	case "queue":
		return "queue"
	default:
		return ""
	}
}

func normalizeACPPrefs(raw map[string]ACPUIPrefs) map[string]ACPUIPrefs {
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string]ACPUIPrefs, len(raw))
	for k, v := range raw {
		id := strings.TrimSpace(k)
		if id == "" {
			continue
		}
		entry := ACPUIPrefs{
			DefaultModel:    strings.TrimSpace(v.DefaultModel),
			DefaultEffort:   NormalizeEffort(v.DefaultEffort),
			AutoExpandTools: v.AutoExpandTools,
			Ultracode:       v.Ultracode,
			MidRunDelivery:  normalizeMidRunDelivery(v.MidRunDelivery),
		}
		if v.ShowThoughts != nil {
			b := *v.ShowThoughts
			entry.ShowThoughts = &b
		}
		if entry.DefaultModel != "" || entry.DefaultEffort != "" || entry.ShowThoughts != nil || entry.AutoExpandTools || entry.Ultracode || entry.MidRunDelivery != "" {
			out[id] = entry
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// UIPrefs holds user theme, typography, sidebar layout, and TUI behavior settings shared across windows.
type UIPrefs struct {
	Theme                 string                `json:"theme"`
	FontSize              int                   `json:"fontSize"`
	UIScale               float64               `json:"uiScale,omitempty"`
	ShowSystemLogs        bool                  `json:"showSystemLogs,omitempty"`
	DefaultHarness        string                `json:"defaultHarness,omitempty"`
	LeftSidebarCollapsed  bool                  `json:"leftSidebarCollapsed,omitempty"`
	RightSidebarCollapsed bool                  `json:"rightSidebarCollapsed,omitempty"`
	SidebarPlacement      SidebarPlacement      `json:"sidebarPlacement,omitempty"`
	ACPPrefs              map[string]ACPUIPrefs `json:"acpPrefs,omitempty"`
	DefaultProjectsDir    string                `json:"defaultProjectsDir,omitempty"`
	DefaultOffloadRoot    string                `json:"defaultOffloadRoot,omitempty"`
}

// DefaultUIPrefs returns the baseline TUI theme, font size, UI scale, and sidebar layout.
func DefaultUIPrefs() UIPrefs {
	return UIPrefs{
		Theme:            ThemeDarkTUI,
		FontSize:         DefaultFontSize,
		UIScale:          DefaultUIScale,
		SidebarPlacement: DefaultSidebarPlacement(),
	}
}

// normalizeOptionalDirPref validates and cleans an optional absolute directory preference.
// An empty string returns ("", true). Relative paths, NUL/control characters, and filesystem roots fail.
func normalizeOptionalDirPref(raw string) (string, bool) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", true
	}
	if strings.ContainsFunc(p, unicode.IsControl) {
		return "", false
	}
	if !filepath.IsAbs(p) {
		return "", false
	}
	clean := filepath.Clean(p)
	if isFilesystemRoot(clean) {
		return "", false
	}
	return clean, true
}

// ValidateUIPrefs checks whether p is a valid user preference payload.
func ValidateUIPrefs(p UIPrefs) error {
	if !IsValidTheme(p.Theme) {
		return fmt.Errorf("%w: %q", ErrInvalidTheme, p.Theme)
	}
	if p.FontSize < MinFontSize || p.FontSize > MaxFontSize {
		return fmt.Errorf("%w: %d", ErrInvalidFontSize, p.FontSize)
	}
	if p.UIScale != 0 && (math.IsNaN(p.UIScale) || math.IsInf(p.UIScale, 0) || p.UIScale < MinUIScale || p.UIScale > MaxUIScale) {
		return fmt.Errorf("%w: %v", ErrInvalidUIScale, p.UIScale)
	}
	if _, ok := normalizeOptionalDirPref(p.DefaultProjectsDir); !ok {
		return fmt.Errorf("%w: %q", ErrInvalidDefaultProjectsDir, p.DefaultProjectsDir)
	}
	if _, ok := normalizeOptionalDirPref(p.DefaultOffloadRoot); !ok {
		return fmt.Errorf("%w: %q", ErrInvalidDefaultOffloadRoot, p.DefaultOffloadRoot)
	}
	return nil
}

func normalizeUIPrefs(p UIPrefs) UIPrefs {
	out := DefaultUIPrefs()
	if IsValidTheme(p.Theme) {
		out.Theme = p.Theme
	}
	if p.FontSize >= MinFontSize && p.FontSize <= MaxFontSize {
		out.FontSize = p.FontSize
	}
	if !math.IsNaN(p.UIScale) && !math.IsInf(p.UIScale, 0) && p.UIScale >= MinUIScale && p.UIScale <= MaxUIScale {
		out.UIScale = math.Round(p.UIScale*100) / 100
	}
	out.ShowSystemLogs = p.ShowSystemLogs
	out.DefaultHarness = strings.TrimSpace(p.DefaultHarness)
	out.LeftSidebarCollapsed = p.LeftSidebarCollapsed
	out.RightSidebarCollapsed = p.RightSidebarCollapsed
	out.SidebarPlacement = normalizeSidebarPlacement(p.SidebarPlacement)
	out.ACPPrefs = normalizeACPPrefs(p.ACPPrefs)
	if dir, ok := normalizeOptionalDirPref(p.DefaultProjectsDir); ok {
		out.DefaultProjectsDir = dir
	}
	if dir, ok := normalizeOptionalDirPref(p.DefaultOffloadRoot); ok {
		out.DefaultOffloadRoot = dir
	}
	return out
}

// ValidateLayoutJSON validates that raw is either empty or a bounded JSON object (`{...}`).
func ValidateLayoutJSON(raw string) (json.RawMessage, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	if len(trimmed) > maxLayoutJSONBytes {
		return nil, fmt.Errorf("%w (%d > %d bytes)", ErrLayoutTooLarge, len(trimmed), maxLayoutJSONBytes)
	}
	if trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' || !json.Valid([]byte(trimmed)) {
		return nil, ErrInvalidLayoutJSON
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil || obj == nil {
		return nil, ErrInvalidLayoutJSON
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(trimmed)); err != nil {
		return nil, ErrInvalidLayoutJSON
	}
	return json.RawMessage(compact.Bytes()), nil
}

// UIState is the persisted UI snapshot returned by AppService.GetUIState.
type UIState struct {
	ActiveWorkspaceID string            `json:"activeWorkspaceId"`
	LayoutJSON        string            `json:"layoutJson"`
	WindowLayouts     map[string]string `json:"windowLayouts,omitempty"`
	Prefs             UIPrefs           `json:"prefs"`
}

type persistedWorkspace struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Roots  []string `json:"roots"`
	Pinned bool     `json:"pinned"`
}

type workspacesFile struct {
	Version           int                  `json:"version"`
	NextID            int                  `json:"nextId"`
	ActiveWorkspaceID string               `json:"activeWorkspaceId"`
	Workspaces        []persistedWorkspace `json:"workspaces"`
}

type uiStateFile struct {
	Version       int                        `json:"version"`
	Layout        json.RawMessage            `json:"layout,omitempty"`
	WindowLayouts map[string]json.RawMessage `json:"windowLayouts,omitempty"`
	Prefs         UIPrefs                    `json:"prefs"`
}

type persistedThread struct {
	ThreadID       string      `json:"threadId"`
	Title          string      `json:"title"`
	TitleSource    TitleSource `json:"titleSource,omitempty"`
	WorkspaceID    string      `json:"workspaceId"`
	Scratch        bool        `json:"scratch,omitempty"`
	Harness        string      `json:"harness"`
	AccountID      string      `json:"accountId,omitempty"`
	Cwd            string      `json:"cwd"`
	EnvTarget      string      `json:"envTarget,omitempty"`
	EnvSummary     string      `json:"envSummary,omitempty"`
	GuestCwd       string      `json:"guestCwd,omitempty"`
	SandboxMode    string      `json:"sandboxMode,omitempty"`
	SandboxBackend string      `json:"sandboxBackend,omitempty"`
	SessionID      string      `json:"sessionId,omitempty"`
	Model          string      `json:"model,omitempty"`
	RequestedModel string      `json:"requestedModel,omitempty"`
	Effort         string      `json:"effort,omitempty"`
	Ultracode      bool        `json:"ultracode,omitempty"`
	Archived       bool        `json:"archived,omitempty"`
	ArchivedAt     string      `json:"archivedAt,omitempty"`
	ParentThreadID string      `json:"parentThreadId,omitempty"`
	WorkerID       string      `json:"workerId,omitempty"`
	WorkerRepoPath string      `json:"workerRepoPath,omitempty"`
	WorkerSlug     string      `json:"workerSlug,omitempty"`
	Role           string      `json:"role,omitempty"`
	CreatedAt      string      `json:"createdAt"`
	LastActiveAt   string      `json:"lastActiveAt,omitempty"`
	LastSeq        int64       `json:"lastSeq"`
}

type threadsFile struct {
	Version int               `json:"version"`
	NextID  int               `json:"nextId"`
	Threads []persistedThread `json:"threads"`
}

type transcriptFile struct {
	Version   int            `json:"version"`
	ThreadID  string         `json:"threadId"`
	LastSeq   int64          `json:"lastSeq"`
	Truncated bool           `json:"truncated"`
	Events    []SessionEvent `json:"events"`
}

type loadedThreadState struct {
	Meta              persistedThread
	Events            []SessionEvent
	Truncated         bool
	HasEarlierHistory bool
	LazyOnDisk        bool
}

// DefaultStateDir returns $APEXCODE_STATE_DIR when set, else <os.UserConfigDir()>/<AppDisplayName()>, or "" when unavailable.
func DefaultStateDir() string {
	if env := strings.TrimSpace(os.Getenv("APEXCODE_STATE_DIR")); env != "" {
		return env
	}
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, AppDisplayName())
}

// StateStore persists workspaces, UI layout/preferences, thread metadata, and per-thread transcripts atomically under
// one base directory. An empty directory keeps all state strictly in memory. Any corrupt, oversized, or unwritable
// file logs once and falls back cleanly to in-memory operation.
//
// Locking: writeMu serializes disk flushes and is taken before mu. mu is a pure leaf mutex guarding dirty flags,
// timers, and in-memory UI state; it never performs disk I/O or calls back into SessionManager / WorkspaceRegistry.
type StateStore struct {
	dir   string
	delay time.Duration
	logf  func(format string, args ...any)

	writeMu sync.Mutex

	mu                 sync.Mutex
	uiLayout           json.RawMessage
	windowLayouts      map[string]json.RawMessage
	uiPrefs            UIPrefs
	wsProvider         func() workspacesFile
	threadsProvider    func() threadsFile
	transcriptProvider func(threadID string) (transcriptFile, bool)
	archiveProvider    func(threadID string) (archiveDelta, bool)

	dirtyWS            bool
	dirtyUI            bool
	dirtyThreads       bool
	dirtyTranscripts   map[string]bool
	deletedTranscripts map[string]bool
	timer              *time.Timer
	closed             bool
	logged             map[string]bool
}

// NewStateStore opens a StateStore rooted at dir ("" for memory-only) and loads ui_state.json if present.
func NewStateStore(dir string) *StateStore {
	return newStateStore(dir, log.Printf)
}

func newStateStore(dir string, logf func(format string, args ...any)) *StateStore {
	s := &StateStore{
		dir:                strings.TrimSpace(dir),
		delay:              stateSaveDelay,
		logf:               logf,
		windowLayouts:      map[string]json.RawMessage{},
		uiPrefs:            DefaultUIPrefs(),
		dirtyTranscripts:   map[string]bool{},
		deletedTranscripts: map[string]bool{},
		logged:             map[string]bool{},
	}
	if s.dir != "" {
		s.loadUIState()
	}
	return s
}

// Dir returns the store's base directory, or "" when memory-only.
func (s *StateStore) Dir() string { return s.dir }

// SetWorkspacesProvider attaches the snapshot callback used to persist workspaces.json.
func (s *StateStore) SetWorkspacesProvider(fn func() workspacesFile) {
	s.mu.Lock()
	s.wsProvider = fn
	s.mu.Unlock()
}

// SetSessionProviders attaches the snapshot callbacks used to persist threads.json and transcripts/<threadId>.json.
func (s *StateStore) SetSessionProviders(
	threadsFn func() threadsFile,
	transcriptFn func(threadID string) (transcriptFile, bool),
) {
	s.mu.Lock()
	s.threadsProvider = threadsFn
	s.transcriptProvider = transcriptFn
	s.mu.Unlock()
}

// SetArchiveDeltaProvider attaches an append-only per-thread archive delta callback. When set, Flush appends
// full untruncated history to transcripts/<threadId>.jsonl (compressed to .jsonl.gz on archive) instead of
// rewriting byte-capped legacy <threadId>.json files.
func (s *StateStore) SetArchiveDeltaProvider(fn func(threadID string) (archiveDelta, bool)) {
	s.mu.Lock()
	s.archiveProvider = fn
	s.mu.Unlock()
}

func (s *StateStore) loadUIState() {
	path := filepath.Join(s.dir, "ui_state.json")
	f, err := readVersionedJSON[uiStateFile](path, maxUIStateFileBytes, func(v uiStateFile) int { return v.Version })
	switch {
	case errors.Is(err, os.ErrNotExist):
		return
	case err != nil:
		s.logOnce("read-ui", "apexcode: ignoring corrupt UI state file %s: %v", path, err)
		return
	}
	s.uiPrefs = normalizeUIPrefs(f.Prefs)
	if len(f.Layout) > 0 {
		if valid, lerr := ValidateLayoutJSON(string(f.Layout)); lerr == nil {
			s.uiLayout = valid
		} else {
			s.logOnce("read-ui-layout", "apexcode: ignoring invalid layout in %s: %v", path, lerr)
		}
	}
	for id, raw := range f.WindowLayouts {
		id = strings.TrimSpace(id)
		if id == "" || id == MainID || len(s.windowLayouts) >= maxSavedOpenWindows {
			continue
		}
		if valid, lerr := ValidateLayoutJSON(string(raw)); lerr == nil && len(valid) > 0 {
			s.windowLayouts[id] = valid
		}
	}
}

// LoadWorkspaces reads persisted workspaces from workspaces.json. Missing or corrupt files return loaded=false.
func (s *StateStore) LoadWorkspaces() (workspacesFile, bool) {
	if s == nil || s.dir == "" {
		return workspacesFile{}, false
	}
	path := filepath.Join(s.dir, "workspaces.json")
	f, err := readVersionedJSON[workspacesFile](path, maxWorkspacesFileBytes, func(v workspacesFile) int { return v.Version })
	switch {
	case errors.Is(err, os.ErrNotExist):
		return workspacesFile{}, false
	case err != nil:
		s.logOnce("read-ws", "apexcode: ignoring corrupt workspaces file %s: %v", path, err)
		return workspacesFile{}, false
	}
	for _, w := range f.Workspaces {
		if n := parsePrefixedID(w.ID, "w"); n > f.NextID {
			f.NextID = n
		}
	}
	return f, true
}

// LoadThreads reads persisted thread metadata from threads.json, pairs each entry with transcripts/<threadId>.json,
// and scans transcripts/t*.json and scratch/t* filenames so nextID advances past every artifact on disk (even after an
// unclean crash inside the debounce window).
func (s *StateStore) LoadThreads() (nextID int, threads []loadedThreadState, loaded bool) {
	if s == nil || s.dir == "" {
		return 0, nil, false
	}
	transcriptsDir := filepath.Join(s.dir, "transcripts")
	scratchDir := filepath.Join(s.dir, "scratch")
	diskMaxID := max(scanMaxTranscriptID(transcriptsDir), scanMaxScratchID(scratchDir))

	path := filepath.Join(s.dir, "threads.json")
	f, err := readVersionedJSON[threadsFile](path, maxThreadsFileBytes, func(v threadsFile) int { return v.Version })
	switch {
	case errors.Is(err, os.ErrNotExist):
		return diskMaxID, nil, diskMaxID > 0
	case err != nil:
		s.logOnce("read-threads", "apexcode: ignoring corrupt threads file %s: %v", path, err)
		return diskMaxID, nil, diskMaxID > 0
	}

	nextID = max(f.NextID, diskMaxID)
	seen := make(map[string]bool, len(f.Threads))
	out := make([]loadedThreadState, 0, len(f.Threads))
	activeCount := 0
	archivedCount := 0
	for _, meta := range f.Threads {
		n := parsePrefixedID(meta.ThreadID, "t")
		if n <= 0 || seen[meta.ThreadID] {
			continue
		}
		seen[meta.ThreadID] = true
		if n > nextID {
			nextID = n
		}
		if meta.Archived {
			if archivedCount >= maxArchivedThreads {
				continue
			}
			archivedCount++
		} else {
			if activeCount >= maxThreads {
				continue
			}
			activeCount++
		}
		item := loadedThreadState{Meta: meta}
		if meta.Archived && hasTranscriptArchiveOnDisk(transcriptsDir, meta.ThreadID) {
			// Keep archived threads out of RAM at startup; hydrate lazily on Snapshot / Unarchive / LoadThreadHistory.
			item.LazyOnDisk = true
		} else {
			evs, legacyTrunc, found, rerr := readTranscriptArchive(transcriptsDir, meta.ThreadID)
			switch {
			case !found:
			case rerr != nil:
				s.logOnce("read-tr-"+meta.ThreadID, "apexcode: ignoring corrupt transcript for %s: %v", meta.ThreadID, rerr)
				item.Truncated = true
			default:
				tail, hasEarlier := splitHotTail(evs, ringCap, ringByteCap)
				item.Events = tail
				item.HasEarlierHistory = hasEarlier
				item.Truncated = legacyTrunc
				if len(evs) > 0 && evs[len(evs)-1].Seq > item.Meta.LastSeq {
					item.Meta.LastSeq = evs[len(evs)-1].Seq
				}
			}
		}
		for _, ev := range item.Events {
			if ev.Seq > item.Meta.LastSeq {
				item.Meta.LastSeq = ev.Seq
			}
		}
		out = append(out, item)
	}
	return nextID, out, true
}

func scanMaxTranscriptID(transcriptsDir string) int {
	entries, err := os.ReadDir(transcriptsDir)
	if err != nil {
		return 0
	}
	maxID := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		stem := parseTranscriptStem(e.Name())
		if stem == "" {
			continue
		}
		if n := parsePrefixedID(stem, "t"); n > maxID {
			maxID = n
		}
	}
	return maxID
}

// CleanupOrphanTranscripts removes any transcripts/t*.{json,jsonl,jsonl.gz} file whose thread ID is not in liveIDs.
func (s *StateStore) CleanupOrphanTranscripts(liveIDs map[string]bool) int {
	if s == nil || s.dir == "" {
		return 0
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	transcriptsDir := filepath.Join(s.dir, "transcripts")
	entries, err := os.ReadDir(transcriptsDir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		stem := parseTranscriptStem(e.Name())
		if !validPersistedThreadID(stem) || liveIDs[stem] {
			continue
		}
		if err := os.Remove(filepath.Join(transcriptsDir, e.Name())); err == nil {
			removed++
		} else if !errors.Is(err, os.ErrNotExist) {
			s.logOnce("gc-tr-"+e.Name(), "apexcode: gc orphan transcript %s: %v", e.Name(), err)
		}
	}
	return removed
}

// ReadTranscriptArchive flushes pending writes and returns the full compacted history for threadID from disk.
func (s *StateStore) ReadTranscriptArchive(threadID string) ([]SessionEvent, bool, bool, error) {
	if s == nil || s.dir == "" || !validPersistedThreadID(threadID) {
		return nil, false, false, nil
	}
	_ = s.Flush()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return readTranscriptArchive(filepath.Join(s.dir, "transcripts"), threadID)
}

// CompressTranscript flushes pending writes and gzips threadID's transcript into transcripts/<threadId>.jsonl.gz.
func (s *StateStore) CompressTranscript(threadID string) error {
	if s == nil || s.dir == "" || !validPersistedThreadID(threadID) {
		return nil
	}
	if err := s.Flush(); err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return compressTranscriptArchive(filepath.Join(s.dir, "transcripts"), threadID)
}

func scanMaxScratchID(scratchDir string) int {
	entries, err := os.ReadDir(scratchDir)
	if err != nil {
		return 0
	}
	maxID := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if n := parsePrefixedID(e.Name(), "t"); n > maxID {
			maxID = n
		}
	}
	return maxID
}

// RemoveScratchDir deletes <stateDir>/scratch/<threadId> when threadID is a valid persisted thread id.
func (s *StateStore) RemoveScratchDir(threadID string) error {
	if s == nil || s.dir == "" || !validPersistedThreadID(threadID) {
		return nil
	}
	path := filepath.Join(s.dir, "scratch", threadID)
	if err := os.RemoveAll(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.logOnce("del-scratch-"+threadID, "apexcode: removing scratch dir %s: %v", path, err)
		return err
	}
	return nil
}

// CleanupOrphanScratchDirs deletes any <stateDir>/scratch/t<N> directory whose thread ID is not in liveIDs and
// returns the number of directories removed.
func (s *StateStore) CleanupOrphanScratchDirs(liveIDs map[string]bool) int {
	if s == nil || s.dir == "" {
		return 0
	}
	scratchDir := filepath.Join(s.dir, "scratch")
	entries, err := os.ReadDir(scratchDir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if !validPersistedThreadID(name) || liveIDs[name] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(scratchDir, name)); err == nil {
			removed++
		} else if !errors.Is(err, os.ErrNotExist) {
			s.logOnce("gc-scratch-"+name, "apexcode: gc orphan scratch dir %s: %v", name, err)
		}
	}
	return removed
}

// UIState returns the current persisted layout JSON, UI preferences, and supplied activeWorkspaceID.
func (s *StateStore) UIState(activeWorkspaceID string) UIState {
	if s == nil {
		return UIState{ActiveWorkspaceID: activeWorkspaceID, Prefs: DefaultUIPrefs()}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var winLayouts map[string]string
	if len(s.windowLayouts) > 0 {
		winLayouts = make(map[string]string, len(s.windowLayouts))
		for id, raw := range s.windowLayouts {
			winLayouts[id] = string(raw)
		}
	}
	return UIState{
		ActiveWorkspaceID: activeWorkspaceID,
		LayoutJSON:        string(s.uiLayout),
		WindowLayouts:     winLayouts,
		Prefs:             s.uiPrefs,
	}
}

// SaveLayout validates and records layoutJSON, scheduling a debounced disk write.
func (s *StateStore) SaveLayout(layoutJSON string) error {
	raw, err := ValidateLayoutJSON(layoutJSON)
	if err != nil {
		return err
	}
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.uiLayout = raw
	s.dirtyUI = true
	s.scheduleLocked(s.delay)
	return nil
}

// SaveWindowLayout validates and records a non-main window's pane layout JSON.
func (s *StateStore) SaveWindowLayout(windowID, layoutJSON string) error {
	windowID = strings.TrimSpace(windowID)
	if windowID == "" || windowID == MainID {
		return s.SaveLayout(layoutJSON)
	}
	raw, err := ValidateLayoutJSON(layoutJSON)
	if err != nil {
		return err
	}
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.windowLayouts == nil {
		s.windowLayouts = map[string]json.RawMessage{}
	}
	if len(raw) == 0 {
		delete(s.windowLayouts, windowID)
	} else {
		if _, exists := s.windowLayouts[windowID]; !exists && len(s.windowLayouts) >= maxSavedOpenWindows {
			return nil
		}
		s.windowLayouts[windowID] = raw
	}
	s.dirtyUI = true
	s.scheduleLocked(s.delay)
	return nil
}

// DeleteWindowLayout removes a closed secondary/detached window's saved layout.
func (s *StateStore) DeleteWindowLayout(windowID string) {
	windowID = strings.TrimSpace(windowID)
	if s == nil || windowID == "" || windowID == MainID {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.windowLayouts[windowID]; !ok {
		return
	}
	delete(s.windowLayouts, windowID)
	s.dirtyUI = true
	s.scheduleLocked(s.delay)
}

// SaveUIPrefs validates and records prefs, scheduling a debounced disk write.
func (s *StateStore) SaveUIPrefs(prefs UIPrefs) error {
	if err := ValidateUIPrefs(prefs); err != nil {
		return err
	}
	prefs = normalizeUIPrefs(prefs)
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.uiPrefs = prefs
	s.dirtyUI = true
	s.scheduleLocked(s.delay)
	return nil
}

// MarkWorkspacesDirty schedules a debounced write of workspaces.json.
func (s *StateStore) MarkWorkspacesDirty() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dirtyWS = true
	s.scheduleLocked(s.delay)
}

// MarkThreadsDirty schedules a debounced write of threads.json.
func (s *StateStore) MarkThreadsDirty() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dirtyThreads = true
	s.scheduleLocked(s.delay)
}

// MarkThreadTranscriptDirty schedules a debounced write of threads.json and transcripts/<threadId>.json.
func (s *StateStore) MarkThreadTranscriptDirty(threadID string) {
	if s == nil || !validPersistedThreadID(threadID) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deletedTranscripts[threadID] {
		return
	}
	s.dirtyThreads = true
	s.dirtyTranscripts[threadID] = true
	s.scheduleLocked(s.delay)
}

// MarkThreadCreated marks threads.json and the new thread's transcript dirty and schedules an immediate async flush so
// nextId and roster metadata land promptly on disk.
func (s *StateStore) MarkThreadCreated(threadID string) {
	if s == nil || !validPersistedThreadID(threadID) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.deletedTranscripts, threadID)
	s.dirtyThreads = true
	s.dirtyTranscripts[threadID] = true
	s.scheduleLocked(0)
}

// MarkThreadClosed marks threads.json dirty, schedules transcripts/<threadId>.json for deletion, and flushes promptly.
func (s *StateStore) MarkThreadClosed(threadID string) {
	if s == nil || !validPersistedThreadID(threadID) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.dirtyTranscripts, threadID)
	s.deletedTranscripts[threadID] = true
	s.dirtyThreads = true
	s.scheduleLocked(0)
}

// FlushSoon triggers a flush immediately on the background timer goroutine without blocking the caller.
func (s *StateStore) FlushSoon() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hasDirtyLocked() {
		s.scheduleLocked(0)
	}
}

func (s *StateStore) hasDirtyLocked() bool {
	return s.dirtyWS || s.dirtyUI || s.dirtyThreads || len(s.dirtyTranscripts) > 0 || len(s.deletedTranscripts) > 0
}

func (s *StateStore) scheduleLocked(d time.Duration) {
	if s.dir == "" || s.closed {
		return
	}
	if s.timer == nil {
		s.timer = time.AfterFunc(d, s.onTimer)
		return
	}
	s.timer.Reset(d)
}

func (s *StateStore) onTimer() {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if !closed {
		_ = s.Flush()
	}
}

// Flush synchronously writes all dirty state files and deletes closed-thread transcripts. Safe to call concurrently
// and during shutdown regardless of service shutdown order.
func (s *StateStore) Flush() error {
	if s == nil || s.dir == "" {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.Lock()
	doWS := s.dirtyWS
	doUI := s.dirtyUI
	doThreads := s.dirtyThreads
	var dirtyTr map[string]bool
	if len(s.dirtyTranscripts) > 0 {
		dirtyTr = maps.Clone(s.dirtyTranscripts)
		clear(s.dirtyTranscripts)
	}
	var deletedTr map[string]bool
	if len(s.deletedTranscripts) > 0 {
		deletedTr = maps.Clone(s.deletedTranscripts)
		clear(s.deletedTranscripts)
	}
	s.dirtyWS, s.dirtyUI, s.dirtyThreads = false, false, false

	var winLayouts map[string]json.RawMessage
	if len(s.windowLayouts) > 0 {
		winLayouts = make(map[string]json.RawMessage, len(s.windowLayouts))
		for id, raw := range s.windowLayouts {
			winLayouts[id] = append(json.RawMessage(nil), raw...)
		}
	}
	uiFile := uiStateFile{
		Version:       stateFileVersion,
		Layout:        append(json.RawMessage(nil), s.uiLayout...),
		WindowLayouts: winLayouts,
		Prefs:         s.uiPrefs,
	}
	wsFn := s.wsProvider
	threadsFn := s.threadsProvider
	trFn := s.transcriptProvider
	archFn := s.archiveProvider
	s.mu.Unlock()

	var errs []error

	if doWS && wsFn != nil {
		wf := wsFn()
		wf.Version = stateFileVersion
		path := filepath.Join(s.dir, "workspaces.json")
		if err := writeAtomicJSON(path, wf); err != nil {
			errs = append(errs, err)
			s.mu.Lock()
			s.dirtyWS = true
			s.mu.Unlock()
			s.logOnce("write-ws", "apexcode: saving workspaces to %s: %v", path, err)
		}
	}

	if doUI {
		path := filepath.Join(s.dir, "ui_state.json")
		if err := writeAtomicJSON(path, uiFile); err != nil {
			errs = append(errs, err)
			s.mu.Lock()
			s.dirtyUI = true
			s.mu.Unlock()
			s.logOnce("write-ui", "apexcode: saving UI state to %s: %v", path, err)
		}
	}

	if doThreads && threadsFn != nil {
		tf := threadsFn()
		tf.Version = stateFileVersion
		path := filepath.Join(s.dir, "threads.json")
		if err := writeAtomicJSON(path, tf); err != nil {
			errs = append(errs, err)
			s.mu.Lock()
			s.dirtyThreads = true
			s.mu.Unlock()
			s.logOnce("write-threads", "apexcode: saving threads to %s: %v", path, err)
		}
	}

	transcriptsDir := filepath.Join(s.dir, "transcripts")
	for id := range deletedTr {
		if !validPersistedThreadID(id) {
			continue
		}
		if err := removeTranscriptArchiveFiles(transcriptsDir, id); err != nil {
			errs = append(errs, err)
			s.mu.Lock()
			if !s.dirtyTranscripts[id] {
				s.deletedTranscripts[id] = true
			}
			s.mu.Unlock()
			s.logOnce("del-tr-"+id, "apexcode: removing transcript %s: %v", id, err)
		}
	}

	if archFn != nil {
		for id := range dirtyTr {
			if !validPersistedThreadID(id) {
				continue
			}
			delta, ok := archFn(id)
			if !ok {
				_ = removeTranscriptArchiveFiles(transcriptsDir, id)
				continue
			}
			if !delta.Reset && len(delta.Events) == 0 {
				continue
			}
			if err := appendTranscriptArchive(transcriptsDir, id, delta); err != nil {
				errs = append(errs, err)
				s.logOnce("write-tr-"+id, "apexcode: appending transcript archive %s: %v", id, err)
			}
		}
	} else if trFn != nil {
		for id := range dirtyTr {
			if !validPersistedThreadID(id) {
				continue
			}
			tf, ok := trFn(id)
			if !ok {
				// Thread was closed concurrently; ensure its transcript does not linger.
				_ = removeTranscriptArchiveFiles(transcriptsDir, id)
				continue
			}
			tf.Version = stateFileVersion
			tf.ThreadID = id
			tf.Events, tf.Truncated = capTranscriptEvents(tf.Events, tf.Truncated, ringCap, maxTranscriptWriteBytes)
			path := filepath.Join(transcriptsDir, id+".json")
			if err := writeAtomicJSON(path, tf); err != nil {
				errs = append(errs, err)
				s.mu.Lock()
				if !s.deletedTranscripts[id] {
					s.dirtyTranscripts[id] = true
				}
				s.mu.Unlock()
				s.logOnce("write-tr-"+id, "apexcode: saving transcript %s: %v", path, err)
			}
		}
	}

	return errors.Join(errs...)
}

// Close stops background debounce timers and performs a final synchronous flush. Idempotent.
func (s *StateStore) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	alreadyClosed := s.closed
	s.closed = true
	if s.timer != nil {
		s.timer.Stop()
	}
	s.mu.Unlock()
	if !alreadyClosed {
		_ = s.Flush()
	}
}

func (s *StateStore) logOnce(key, format string, args ...any) {
	s.mu.Lock()
	first := !s.logged[key]
	s.logged[key] = true
	s.mu.Unlock()
	if first && s.logf != nil {
		s.logf(format, args...)
	}
}

func validPersistedThreadID(id string) bool {
	return parsePrefixedID(id, "t") > 0
}

func parsePrefixedID(id, prefix string) int {
	if !strings.HasPrefix(id, prefix) {
		return 0
	}
	numPart := id[len(prefix):]
	if numPart == "" || numPart[0] < '1' || numPart[0] > '9' {
		return 0
	}
	for i := 0; i < len(numPart); i++ {
		if numPart[i] < '0' || numPart[i] > '9' {
			return 0
		}
	}
	n, err := strconv.Atoi(numPart)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func capTranscriptEvents(events []SessionEvent, truncated bool, maxCount, maxBytes int) ([]SessionEvent, bool) {
	if len(events) > maxCount {
		events = events[len(events)-maxCount:]
		truncated = true
	}
	if len(events) == 0 {
		return []SessionEvent{}, truncated
	}
	// Fast check: marshal whole slice; only walk per-event when total bytes exceed maxBytes.
	raw, err := json.Marshal(events)
	if err == nil && len(raw) <= maxBytes {
		return events, truncated
	}
	budget := maxBytes
	keepFrom := len(events)
	for i := len(events) - 1; i >= 0; i-- {
		eb, merr := json.Marshal(events[i])
		if merr != nil || len(eb)+2 > budget {
			truncated = true
			break
		}
		budget -= len(eb) + 2
		keepFrom = i
	}
	if keepFrom >= len(events) {
		return []SessionEvent{}, true
	}
	if keepFrom > 0 {
		truncated = true
	}
	out := make([]SessionEvent, len(events)-keepFrom)
	copy(out, events[keepFrom:])
	return out, truncated
}

func readVersionedJSON[T any](path string, maxBytes int64, versionOf func(T) int) (T, error) {
	var zero T
	fh, err := os.Open(path)
	if err != nil {
		return zero, err
	}
	defer fh.Close()
	data, err := io.ReadAll(io.LimitReader(fh, maxBytes+1))
	if err != nil {
		return zero, err
	}
	if int64(len(data)) > maxBytes {
		return zero, fmt.Errorf("larger than %d bytes", maxBytes)
	}
	var out T
	if err := json.Unmarshal(data, &out); err != nil {
		return zero, err
	}
	if v := versionOf(out); v != stateFileVersion {
		return zero, fmt.Errorf("unsupported version %d", v)
	}
	return out, nil
}

// writeAtomicJSON ensures dir exists with 0700 perms, writes v to a 0600 temp file in the same directory, and
// atomically renames it over path. Temp files are always cleaned up on failure.
func writeAtomicJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(dir, 0o700)

	tmp, err := os.CreateTemp(dir, ".state-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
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
