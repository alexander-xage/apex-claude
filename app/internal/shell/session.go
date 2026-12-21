package shell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"apex/app/internal/acp"
	"apex/app/internal/mcpbroker"
	"apex/internal/config"
)

// Thread registry errors; the frontend sees their messages as promise rejections.
var (
	ErrUnknownThread        = errors.New("unknown thread")
	ErrTooManyThreads       = errors.New("too many threads")
	ErrTooManyWorkers       = errors.New("too many live workers for parent thread")
	ErrWorkerCannotDelegate = errors.New("delegated worker threads cannot call delegate_worker")
	ErrShuttingDown         = errors.New("shutting down")
	ErrEmptyTitle           = errors.New("empty title")
)

// maxThreads caps active (non-archived) threads in the roster, stopped threads included.
const maxThreads = 32

// maxArchivedThreads caps retained archived threads so history stays bounded.
const maxArchivedThreads = 200

// maxWorkersPerParent caps concurrent live worker threads delegated by a single parent Orchestrator.
const maxWorkersPerParent = 8

// ThreadObserver hears about roster changes that windows follow. WindowManager implements it. SessionManager calls
// it with no lock of its own held (neither regMu nor any thread's locks), so it may call back into the manager.
type ThreadObserver interface {
	ThreadClosed(id string)
	ThreadArchived(id string)
	ThreadRenamed(id, title string)
}

// SessionManager owns every top-level ACP thread, keyed by an app-owned id ("t1", "t2", ...; never reused).
//
// Locking: each thread has its own locks (see thread), so threads never contend with each other. regMu guards only
// the roster (map, order, ids, closed) and the start WaitGroup's Add; it is never held across a thread's locks, a
// Client call or an emit. RemoveWorkspace holds regMu while it takes the workspace registry's mu (regMu -> ws.mu).
// rosterMu serializes EventThreadsChanged so emit order is version order; it is taken with no thread lock held and
// takes regMu (read) and then each thread's mu briefly (rosterMu -> regMu, rosterMu -> thread.mu).
type SessionManager struct {
	emitter    Emitter
	workspaces *WorkspaceRegistry
	lookup          func(id string) (acp.AgentConfig, error)
	agents          func() []acp.AgentConfig
	health          func(ctx context.Context) []acp.HarnessHealth
	branch          func(dir string) string
	now             func() time.Time
	backoff         func(attempt int) time.Duration
	after           func(d time.Duration) <-chan time.Time
	maxCrashRetries int
	crashWindow     time.Duration

	regMu   sync.RWMutex
	threads map[string]*thread
	order   []*thread
	nextID  int
	closed  bool
	starts  sync.WaitGroup // start goroutines; Shutdown waits for them so no child outlives the app

	rosterMu      sync.Mutex
	rosterVersion int64

	observer          ThreadObserver  // guarded by regMu; nil for none
	relocating        map[string]bool // guarded by regMu; workspaces undergoing relocation
	harnesses         *HarnessManager // guarded by regMu; nil in unit tests using lookup directly
	vault             *VaultManager   // guarded by regMu; nil when vault unavailable
	browser           *BrowserManager // guarded by regMu; nil when browser unavailable
	store             *StateStore     // guarded by regMu; nil for memory-only
	mcpStore          *MCPStore       // guarded by regMu; global MCP servers injected into all ACP sessions
	broker            *mcpbroker.Broker
	apex              *ApexService
	appSvc                 *AppService
	commsInstructions      string // guarded by regMu; injected on first turn of each ACP session
	autoApprovePermissions bool   // guarded by regMu; runs all ACP sessions in Turbo/Bypass permissions mode

	repoLocksMu sync.Mutex
	repoLocks   map[string]*sync.Mutex

	reaperCancel context.CancelFunc
	reaperDone   chan struct{}

	agySwarmAppDataDirs []string // guarded by regMu; optional override for deterministic tests
	swarmCancel         context.CancelFunc
	swarmDone           chan struct{}
	swarmWake           chan struct{} // buffered size 1; non-blocking wake signal for swarm watcher
}

// SetObserver registers the observer of closes and renames. Call it before the app runs.
func (m *SessionManager) SetObserver(o ThreadObserver) {
	m.regMu.Lock()
	m.observer = o
	m.regMu.Unlock()
}

// SetCommsInstructions sets the cross-ACP communication preamble injected into the first turn of each ACP session.
func (m *SessionManager) SetCommsInstructions(preamble string) {
	m.regMu.Lock()
	m.commsInstructions = strings.TrimSpace(preamble)
	m.regMu.Unlock()
}

// SetAutoApprovePermissions enables or disables Turbo/Bypass permissions across all ACP sessions:
// selects each harness's bypass/turbo ACP mode on session start and auto-approves session/request_permission calls.
func (m *SessionManager) SetAutoApprovePermissions(enabled bool) {
	m.regMu.Lock()
	m.autoApprovePermissions = enabled
	m.regMu.Unlock()
}

// SetMCPStore attaches the persistent global MCP server store injected into every ACP session.
func (m *SessionManager) SetMCPStore(store *MCPStore) {
	m.regMu.Lock()
	m.mcpStore = store
	m.regMu.Unlock()
}

func (m *SessionManager) globalMCPServers(supportsHTTP, supportsSSE bool) []acp.McpServer {
	m.regMu.RLock()
	st := m.mcpStore
	m.regMu.RUnlock()
	if st == nil {
		return nil
	}
	return st.ForSession(supportsHTTP, supportsSSE)
}

// ThreadTitle returns a thread's current title; it makes SessionManager a ThreadLookup.
func (m *SessionManager) ThreadTitle(id string) (string, error) {
	t, err := m.get(id)
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.title, nil
}

// NewSessionManager makes an empty manager whose threads live in workspaces.
func NewSessionManager(emitter Emitter, workspaces *WorkspaceRegistry) *SessionManager {
	return &SessionManager{
		emitter:         emitter,
		workspaces:      workspaces,
		lookup:          acp.Lookup,
		agents:          acp.Agents,
		health:          func(ctx context.Context) []acp.HarnessHealth { return acp.CheckHealth(ctx) },
		branch:          gitBranch,
		now:             time.Now,
		backoff:         defaultBackoffDuration,
		after:           time.After,
		maxCrashRetries: defaultMaxCrashRetries,
		crashWindow:     defaultCrashWindow,
		threads:         map[string]*thread{},
		relocating:      map[string]bool{},
		repoLocks:       map[string]*sync.Mutex{},
		swarmWake:       make(chan struct{}, 1),
	}
}

// AttachStore connects s for persistence and restores any saved threads in stopped state with their scrollback intact,
// advancing nextID past every loaded thread and every transcript file on disk so thread IDs are never reused.
func (m *SessionManager) AttachStore(s *StateStore) {
	if s == nil {
		return
	}
	s.SetSessionProviders(m.persistedThreads, m.persistedTranscript)
	nextID, loaded, ok := s.LoadThreads()

	type readyThread struct {
		t *thread
	}
	var restored []readyThread
	if ok {
		for _, lt := range loaded {
			isScratch := lt.Meta.Scratch || (strings.TrimSpace(lt.Meta.WorkspaceID) == "" && isManagedScratchPath(s.Dir(), lt.Meta.ThreadID, lt.Meta.Cwd))
			wsID := strings.TrimSpace(lt.Meta.WorkspaceID)
			if isScratch {
				wsID = ""
				if lt.Meta.Cwd == "" && s.Dir() != "" {
					lt.Meta.Cwd = filepath.Join(s.Dir(), "scratch", lt.Meta.ThreadID)
				}
				if lt.Meta.Cwd != "" && isManagedScratchPath(s.Dir(), lt.Meta.ThreadID, lt.Meta.Cwd) {
					_ = os.MkdirAll(lt.Meta.Cwd, 0o700)
				}
			} else if !m.workspaces.has(wsID) {
				wsID = m.workspaces.matchWorkspaceForCwd(lt.Meta.Cwd)
				if wsID == "" && !lt.Meta.Archived {
					continue
				}
			}
			title := strings.TrimSpace(lt.Meta.Title)
			if title == "" {
				title = lt.Meta.ThreadID
			}
			t := m.newThread(lt.Meta.ThreadID, wsID, title)
			t.scratch = isScratch
			t.titleSource = lt.Meta.TitleSource
			if t.titleSource == TitleSourceUser {
				t.userRenamed = true
			}
			if strings.TrimSpace(lt.Meta.CreatedAt) != "" {
				t.createdAt = lt.Meta.CreatedAt
			}
			if ts, err := time.Parse(time.RFC3339, strings.TrimSpace(lt.Meta.LastActiveAt)); err == nil {
				t.lastActiveAt = ts.UTC()
			} else if ts, err := time.Parse(time.RFC3339, strings.TrimSpace(t.createdAt)); err == nil {
				t.lastActiveAt = ts.UTC()
			}
			harness := strings.TrimSpace(lt.Meta.Harness)
			if harness == "" {
				harness = acp.DefaultAgent
			}
			t.harness = harness
			t.accountID = strings.TrimSpace(lt.Meta.AccountID)
			t.requestedModel = strings.TrimSpace(lt.Meta.RequestedModel)
			t.effort = NormalizeEffort(lt.Meta.Effort)
			t.ultracode = lt.Meta.Ultracode
			if mStr := strings.TrimSpace(lt.Meta.Model); mStr != "" {
				t.model = mStr
			} else if t.requestedModel != "" {
				t.model = t.requestedModel
			}
			t.archived = lt.Meta.Archived
			t.archivedAt = strings.TrimSpace(lt.Meta.ArchivedAt)
			t.cwd = lt.Meta.Cwd
			t.dir = lt.Meta.Cwd
			if lt.Meta.Cwd != "" {
				t.branchName = m.branch(lt.Meta.Cwd)
			}
			t.state = StateStopped
			t.sessionID = ""
			t.lastSessionID = lt.Meta.SessionID
			t.parentThreadID = lt.Meta.ParentThreadID
			t.workerID = lt.Meta.WorkerID
			t.workerRepoPath = lt.Meta.WorkerRepoPath
			t.workerSlug = lt.Meta.WorkerSlug
			t.role = lt.Meta.Role
			t.seq = lt.Meta.LastSeq
			t.ring.load(lt.Events, lt.Truncated)
			restored = append(restored, readyThread{t: t})
		}
	}

	m.regMu.Lock()
	m.store = s
	if nextID > m.nextID {
		m.nextID = nextID
	}
	activeCount := m.activeThreadCountLocked()
	archivedCount := len(m.order) - activeCount
	liveIDs := make(map[string]bool, len(m.order)+len(restored))
	for _, existing := range m.order {
		liveIDs[existing.id] = true
	}
	for _, rt := range restored {
		if n := parsePrefixedID(rt.t.id, "t"); n > m.nextID {
			m.nextID = n
		}
		if m.threads[rt.t.id] != nil {
			continue
		}
		if rt.t.archived {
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
		m.threads[rt.t.id] = rt.t
		m.order = append(m.order, rt.t)
		liveIDs[rt.t.id] = true
	}
	m.regMu.Unlock()
	s.CleanupOrphanScratchDirs(liveIDs)
}

func isManagedScratchPath(stateDir, threadID, cwd string) bool {
	if stateDir == "" || threadID == "" || cwd == "" {
		return false
	}
	want := filepath.Clean(filepath.Join(stateDir, "scratch", threadID))
	return filepath.Clean(cwd) == want
}

// CheckHarnessHealth probes every registered harness concurrently with a bounded per-harness timeout.
func (m *SessionManager) CheckHarnessHealth(ctx context.Context) []HarnessHealth {
	res := m.health(ctx)
	out := make([]HarnessHealth, 0, len(res))
	for _, h := range res {
		out = append(out, HarnessHealth{
			ID:      h.ID,
			Name:    h.Name,
			Badge:   h.Badge,
			Status:  HarnessHealthStatus(h.Status),
			Path:    h.Path,
			Version: h.Version,
			Detail:  h.Detail,
		})
	}
	return out
}

// SetHarnessManager attaches the ApexCode-managed harness installer & multi-account manager.
func (m *SessionManager) SetHarnessManager(h *HarnessManager) {
	m.regMu.Lock()
	m.harnesses = h
	m.regMu.Unlock()
}

// SetVaultManager attaches the encrypted Vault manager for per-thread apexcode-vault MCP injection,
// workspace scoping, and opt-in shell environment secret injection.
func (m *SessionManager) SetVaultManager(v *VaultManager) {
	m.regMu.Lock()
	m.vault = v
	m.regMu.Unlock()
	if v != nil {
		v.SetWorkspaceResolver(m.threadWorkspaceID)
	}
}

func (m *SessionManager) threadWorkspaceID(threadID string) string {
	t, err := m.get(threadID)
	if err != nil {
		return ""
	}
	return t.workspaceID
}

func (m *SessionManager) issueVaultMCPServer(threadID string) (acp.McpServer, bool) {
	m.regMu.RLock()
	v := m.vault
	m.regMu.RUnlock()
	if v == nil {
		return acp.McpServer{}, false
	}
	return v.MCPServerForThread(threadID)
}

func (m *SessionManager) revokeVaultMCPToken(threadID string) {
	m.regMu.RLock()
	v := m.vault
	m.regMu.RUnlock()
	if v != nil {
		v.RevokeThread(threadID)
	}
}

func (m *SessionManager) vaultShellEnv(workspaceID string) []string {
	m.regMu.RLock()
	v := m.vault
	m.regMu.RUnlock()
	if v == nil {
		return nil
	}
	return v.ShellEnvForWorkspace(workspaceID)
}

// SetBrowserManager attaches the Mozilla-engine Agentic Browser manager for per-thread
// apexcode-browser MCP injection and token revocation.
func (m *SessionManager) SetBrowserManager(b *BrowserManager) {
	m.regMu.Lock()
	m.browser = b
	m.regMu.Unlock()
}

func (m *SessionManager) issueBrowserMCPServer(threadID string) (acp.McpServer, bool) {
	m.regMu.RLock()
	b := m.browser
	m.regMu.RUnlock()
	if b == nil {
		return acp.McpServer{}, false
	}
	return b.MCPServerForThread(threadID)
}

func (m *SessionManager) revokeBrowserMCPToken(threadID string) {
	m.regMu.RLock()
	b := m.browser
	m.regMu.RUnlock()
	if b != nil {
		b.RevokeThread(threadID)
	}
}

func (m *SessionManager) resolveAgent(harnessID, accountID string) (acp.AgentConfig, error) {
	m.regMu.RLock()
	h := m.harnesses
	m.regMu.RUnlock()
	if h != nil {
		return h.ResolveLaunch(harnessID, accountID)
	}
	return m.lookup(harnessID)
}

// Agents lists the registry harnesses and whether each one's binary resolves.
func (m *SessionManager) Agents() []AgentInfo {
	m.regMu.RLock()
	h := m.harnesses
	m.regMu.RUnlock()
	if h != nil {
		return h.AgentInfos()
	}
	var out []AgentInfo
	for _, a := range m.agents() {
		cfg, err := m.lookup(a.ID)
		info := AgentInfo{ID: a.ID, Name: a.Name, Badge: a.Badge, Available: err == nil, Detail: cfg.Command}
		if err != nil {
			info.Detail = err.Error()
		}
		out = append(out, info)
	}
	return out
}

// CreateThread validates the harness, workspace (or scratch dir) and cwd, adds a thread to the roster and starts it in
// the background. It returns at once with the thread starting; a failed start ends in the error state.
func (m *SessionManager) CreateThread(req CreateThreadRequest) (ThreadInfo, error) {
	wsID := strings.TrimSpace(req.WorkspaceID)
	var cwd string
	if !req.Scratch {
		roots, err := m.workspaces.roots(wsID)
		if err != nil {
			return ThreadInfo{}, err
		}
		cwd, err = withinRoots(req.Cwd, roots)
		if err != nil {
			return ThreadInfo{}, err
		}
		primaryRoot := roots[0]
		if top, ok := gitToplevel(primaryRoot); ok {
			primaryRoot = top
		}
		if repoCfg, _, cfgErr := config.Load(primaryRoot); cfgErr == nil && repoCfg != nil {
			if strings.TrimSpace(req.Harness) == "" && strings.TrimSpace(repoCfg.Defaults.Harness) != "" {
				req.Harness = strings.TrimSpace(repoCfg.Defaults.Harness)
			}
			if strings.TrimSpace(req.Model) == "" && strings.TrimSpace(repoCfg.Defaults.Model) != "" {
				req.Model = strings.TrimSpace(repoCfg.Defaults.Model)
			}
			if strings.TrimSpace(req.Effort) == "" && strings.TrimSpace(repoCfg.Defaults.Effort) != "" {
				req.Effort = strings.TrimSpace(repoCfg.Defaults.Effort)
			}
		}
	} else {
		wsID = ""
	}
	cfg, err := m.resolveAgent(req.Harness, req.AccountID)
	if err != nil {
		return ThreadInfo{}, err
	}
	harness := cfg.ID
	if harness == "" {
		harness = req.Harness
	}

	m.regMu.Lock()
	switch {
	case m.closed:
		err = ErrShuttingDown
	case m.activeThreadCountLocked() >= maxThreads:
		err = fmt.Errorf("%w: the limit is %d; archive or close one first", ErrTooManyThreads, maxThreads)
	case !req.Scratch && m.relocating[wsID]:
		err = fmt.Errorf("%w: workspace is being relocated", ErrWorkspaceInUse)
	case !req.Scratch && !m.workspaces.has(wsID): // atomic with RemoveWorkspace, which holds regMu
		err = fmt.Errorf("%w: %q", ErrUnknownWorkspace, wsID)
	}
	if err != nil {
		m.regMu.Unlock()
		return ThreadInfo{}, err
	}
	m.nextID++
	n := strconv.Itoa(m.nextID)
	if req.Scratch {
		scratchBase := ""
		if m.store != nil && m.store.Dir() != "" {
			scratchBase = filepath.Join(m.store.Dir(), "scratch", "t"+n)
			if mkErr := os.MkdirAll(scratchBase, 0o700); mkErr != nil {
				m.regMu.Unlock()
				return ThreadInfo{}, fmt.Errorf("create scratch directory: %w", mkErr)
			}
			cwd = scratchBase
		} else {
			tmpDir, mkErr := os.MkdirTemp("", "apexcode-scratch-t"+n+"-")
			if mkErr != nil {
				m.regMu.Unlock()
				return ThreadInfo{}, fmt.Errorf("create scratch directory: %w", mkErr)
			}
			cwd = tmpDir
		}
	}
	title := strings.TrimSpace(req.Title)
	titleSource := TitleSourceUser
	if title == "" {
		titleSource = TitleSourceDefault
		if req.Scratch {
			title = "Scratch"
		} else if wsName := strings.TrimSpace(m.workspaces.name(wsID)); wsName != "" {
			title = wsName
		} else {
			title = cfg.Name
		}
	}
	t := m.newThread("t"+n, wsID, title)
	t.scratch = req.Scratch
	t.titleSource = titleSource
	t.userRenamed = (titleSource == TitleSourceUser)
	t.setAccountID(req.AccountID)
	t.setModelAndEffort(req.Model, req.Effort)
	t.setUltracode(req.Ultracode)
	m.threads[t.id] = t
	m.order = append(m.order, t)
	m.starts.Add(1)
	m.regMu.Unlock()

	p, err := t.begin(StartSessionRequest{Harness: harness, Cwd: cwd})
	if err != nil {
		m.starts.Done()
		if !errors.Is(err, ErrThreadClosed) { // a racing close already removed it
			m.drop(t)
		}
		return ThreadInfo{}, err
	}
	m.notifyThreadCreated(t.id)
	go func() {
		defer m.starts.Done()
		_, _ = t.finish(p) // a failure is reported as the error state
	}()
	return t.info(), nil
}

// ResumeThread starts a stopped or failed thread again in the background while preserving its scrollback history. When
// the thread has a prior sessionId and the agent advertises loadSession, it calls ACP session/load; otherwise it falls
// back cleanly to session/new with an explanatory system event.
func (m *SessionManager) ResumeThread(id string) (ThreadInfo, error) {
	t, err := m.get(id)
	if err != nil {
		return ThreadInfo{}, err
	}
	m.regMu.RLock()
	if m.closed {
		m.regMu.RUnlock()
		return ThreadInfo{}, ErrShuttingDown
	}
	if t.workspaceID != "" && m.relocating[t.workspaceID] {
		m.regMu.RUnlock()
		return ThreadInfo{}, fmt.Errorf("%w: workspace is being relocated", ErrWorkspaceInUse)
	}
	m.starts.Add(1)
	m.regMu.RUnlock()
	p, err := t.beginResume()
	if err != nil {
		m.starts.Done()
		return ThreadInfo{}, err
	}
	go func() {
		defer m.starts.Done()
		_, _ = t.finish(p)
	}()
	return t.info(), nil
}

// RestartThread starts a stopped or failed thread again in the background, with the same id, harness and cwd and
// an empty history.
func (m *SessionManager) RestartThread(id string) (ThreadInfo, error) {
	t, err := m.get(id)
	if err != nil {
		return ThreadInfo{}, err
	}
	m.regMu.RLock()
	if m.closed {
		m.regMu.RUnlock()
		return ThreadInfo{}, ErrShuttingDown
	}
	if t.workspaceID != "" && m.relocating[t.workspaceID] {
		m.regMu.RUnlock()
		return ThreadInfo{}, fmt.Errorf("%w: workspace is being relocated", ErrWorkspaceInUse)
	}
	m.starts.Add(1)
	m.regMu.RUnlock()
	t.mu.Lock()
	req := StartSessionRequest{Harness: t.harness, Cwd: t.cwd}
	t.mu.Unlock()
	p, err := t.begin(req)
	if err != nil {
		m.starts.Done()
		return ThreadInfo{}, err
	}
	go func() {
		defer m.starts.Done()
		_, _ = t.finish(p)
	}()
	return t.info(), nil
}

// StopThread ends a thread's agent; the thread and its history stay in the roster.
func (m *SessionManager) StopThread(id string) error {
	t, err := m.get(id)
	if err != nil {
		return err
	}
	t.Stop()
	return nil
}

// ArchiveThread dismisses a thread from the active sidebar roster: it stops any live agent process and closes any
// detached window without tombstoning the thread ID, while retaining its transcript, metadata, and scratch directory
// so it can be restored later with UnarchiveThread.
func (m *SessionManager) ArchiveThread(id string) error {
	t, err := m.get(id)
	if err != nil {
		return err
	}
	changed := t.setArchived(true, m.now().UTC().Format(time.RFC3339))
	t.Stop()
	m.regMu.RLock()
	obs := m.observer
	st := m.store
	m.regMu.RUnlock()
	if obs != nil {
		obs.ThreadArchived(id)
	}
	if changed {
		if st != nil {
			st.MarkThreadsDirty()
		}
		m.emitRoster()
	}
	return nil
}

// UnarchiveThread restores an archived thread back into the active roster in stopped state, with its transcript and
// lastSessionID intact so the user can resume it.
func (m *SessionManager) UnarchiveThread(id string) (ThreadInfo, error) {
	m.regMu.Lock()
	if m.closed {
		m.regMu.Unlock()
		return ThreadInfo{}, ErrShuttingDown
	}
	t := m.threads[id]
	if t == nil {
		m.regMu.Unlock()
		return ThreadInfo{}, fmt.Errorf("%w: %q", ErrUnknownThread, id)
	}
	if !t.isArchived() {
		m.regMu.Unlock()
		return t.info(), nil
	}
	if m.activeThreadCountLocked() >= maxThreads {
		m.regMu.Unlock()
		return ThreadInfo{}, fmt.Errorf("%w: the limit is %d; archive or close one first", ErrTooManyThreads, maxThreads)
	}
	t.setArchived(false, "")
	st := m.store
	m.regMu.Unlock()

	if st != nil {
		st.MarkThreadsDirty()
	}
	m.emitRoster()
	return t.info(), nil
}

// CloseThread stops a thread and permanently removes it from the roster, deleting its transcript and any managed
// scratch directory; the observer closes and tombstones any window bound to it.
func (m *SessionManager) CloseThread(id string) error {
	m.regMu.Lock()
	t := m.threads[id]
	if t != nil {
		m.removeLocked(t)
	}
	obs := m.observer
	st := m.store
	m.regMu.Unlock()
	if t == nil {
		return fmt.Errorf("%w: %q", ErrUnknownThread, id)
	}
	if obs != nil {
		obs.ThreadClosed(id)
	}
	t.close()
	m.cleanupScratchForThread(st, t)
	m.notifyThreadClosed(id)
	m.emitRoster()
	return nil
}

// RenameThread retitles a thread.
func (m *SessionManager) RenameThread(id, title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return ErrEmptyTitle
	}
	t, err := m.get(id)
	if err != nil {
		return err
	}
	t.setTitle(title)
	m.regMu.RLock()
	obs := m.observer
	st := m.store
	m.regMu.RUnlock()
	if obs != nil {
		obs.ThreadRenamed(id, title)
	}
	if st != nil {
		st.MarkThreadsDirty()
	}
	m.emitRoster()
	return nil
}

// SendPrompt starts a turn on a thread.
func (m *SessionManager) SendPrompt(id, text string) error {
	t, err := m.get(id)
	if err != nil {
		return err
	}
	return t.SendPrompt(text)
}

// SendPromptWithFiles starts a turn on a thread with attached workspace file paths.
func (m *SessionManager) SendPromptWithFiles(id, text string, files []string) error {
	t, err := m.get(id)
	if err != nil {
		return err
	}
	return t.SendPromptWithFiles(text, files)
}

// ListThreadFiles searches workspace files rooted at the thread's cwd for @file autocomplete.
func (m *SessionManager) ListThreadFiles(id, query string) ([]FileMatch, error) {
	t, err := m.get(id)
	if err != nil {
		return nil, err
	}
	return t.ListFiles(query)
}

// CancelTurn cancels a thread's running turn.
func (m *SessionManager) CancelTurn(id string) error {
	t, err := m.get(id)
	if err != nil {
		return err
	}
	return t.CancelTurn()
}

// RespondPermission answers one of a thread's pending permission requests.
func (m *SessionManager) RespondPermission(id string, resp PermissionResponse) error {
	t, err := m.get(id)
	if err != nil {
		return err
	}
	return t.RespondPermission(resp)
}

// SetMode switches an active thread's ACP permission/operation mode.
func (m *SessionManager) SetMode(id, modeID string) error {
	t, err := m.get(id)
	if err != nil {
		return err
	}
	return t.SetMode(context.Background(), modeID)
}

// SetModel switches an active thread's ACP model.
func (m *SessionManager) SetModel(id, modelID string) error {
	t, err := m.get(id)
	if err != nil {
		return err
	}
	return t.SetModel(context.Background(), modelID)
}

// SetConfigOption updates one ACP session config option (e.g. model, thought_level, mode) on an active thread.
func (m *SessionManager) SetConfigOption(id, configID, value string) error {
	t, err := m.get(id)
	if err != nil {
		return err
	}
	return t.SetConfigOption(context.Background(), configID, value)
}

// SetUltracode toggles Claude Ultracode mode on a thread, persisting the change and updating the roster.
func (m *SessionManager) SetUltracode(id string, enabled bool) error {
	t, err := m.get(id)
	if err != nil {
		return err
	}
	if err := t.SetUltracode(context.Background(), enabled); err != nil {
		return err
	}
	m.regMu.RLock()
	st := m.store
	m.regMu.RUnlock()
	if st != nil {
		st.MarkThreadsDirty()
	}
	m.emitRoster()
	return nil
}

// ClearEvents empties a thread's history.
func (m *SessionManager) ClearEvents(id string) error {
	t, err := m.get(id)
	if err != nil {
		return err
	}
	t.ClearEvents()
	return nil
}

// Snapshot returns a thread's status, pending permissions and compacted history.
func (m *SessionManager) Snapshot(id string) (SessionSnapshot, error) {
	t, err := m.get(id)
	if err != nil {
		return SessionSnapshot{}, err
	}
	return t.Snapshot(), nil
}

// Roster returns every thread with the version of the last EventThreadsChanged.
func (m *SessionManager) Roster() ThreadRoster {
	m.rosterMu.Lock()
	defer m.rosterMu.Unlock()
	return m.rosterLocked()
}

// BeginWorkspaceRelocation reserves workspaceID against concurrent thread starts/resumes/restarts, workspace
// removal, and overlapping relocations, and verifies no non-archived thread in workspaceID is currently active.
// The returned release function must be called when relocation completes or aborts.
func (m *SessionManager) BeginWorkspaceRelocation(workspaceID string) (func(), error) {
	m.regMu.Lock()
	if m.relocating == nil {
		m.relocating = map[string]bool{}
	}
	if m.relocating[workspaceID] {
		m.regMu.Unlock()
		return nil, fmt.Errorf("%w: relocation already in progress", ErrWorkspaceInUse)
	}
	m.relocating[workspaceID] = true
	candidates := slices.Clone(m.order)
	m.regMu.Unlock()

	release := sync.OnceFunc(func() {
		m.regMu.Lock()
		delete(m.relocating, workspaceID)
		m.regMu.Unlock()
	})

	for _, t := range candidates {
		if t.workspaceID != workspaceID || t.isArchived() {
			continue
		}
		info := t.info()
		switch info.State {
		case StateStarting, StateIdle, StateRunning, StateWaitingPermission:
			release()
			return nil, fmt.Errorf("%w: thread %s is %s; stop active threads before relocating", ErrWorkspaceInUse, info.ThreadID, info.State)
		}
	}
	return release, nil
}

// CheckWorkspaceRelocatable returns an error if any non-archived thread in workspaceID has an active ACP process.
func (m *SessionManager) CheckWorkspaceRelocatable(workspaceID string) error {
	m.regMu.RLock()
	if m.relocating[workspaceID] {
		m.regMu.RUnlock()
		return fmt.Errorf("%w: relocation already in progress", ErrWorkspaceInUse)
	}
	candidates := slices.Clone(m.order)
	m.regMu.RUnlock()
	for _, t := range candidates {
		if t.workspaceID != workspaceID || t.isArchived() {
			continue
		}
		info := t.info()
		switch info.State {
		case StateStarting, StateIdle, StateRunning, StateWaitingPermission:
			return fmt.Errorf("%w: thread %s is %s; stop active threads before relocating", ErrWorkspaceInUse, info.ThreadID, info.State)
		}
	}
	return nil
}

// MigrateWorkspaceRoot rewrites cwd, dir, and workerRepoPath prefixes from oldRoot to newRoot for stopped/archived
// threads in workspaceID, marks threads dirty for immediate persistence, and emits a roster change when any changed.
func (m *SessionManager) MigrateWorkspaceRoot(workspaceID, oldRoot, newRoot string) int {
	oldClean := filepath.Clean(strings.TrimSpace(oldRoot))
	newClean := filepath.Clean(strings.TrimSpace(newRoot))
	if oldClean == "" || newClean == "" || oldClean == newClean {
		return 0
	}
	rewrite := func(p string) (string, bool) {
		if strings.TrimSpace(p) == "" {
			return p, false
		}
		clean := filepath.Clean(p)
		rel, err := filepath.Rel(oldClean, clean)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return p, false
		}
		if rel == "." {
			return newClean, true
		}
		return filepath.Join(newClean, rel), true
	}

	m.regMu.RLock()
	candidates := slices.Clone(m.order)
	st := m.store
	m.regMu.RUnlock()

	updated := 0
	for _, t := range candidates {
		if t.workspaceID != workspaceID {
			continue
		}
		t.mu.Lock()
		changed := false
		if next, ok := rewrite(t.cwd); ok && next != t.cwd {
			t.cwd = next
			changed = true
		}
		if next, ok := rewrite(t.dir); ok && next != t.dir {
			t.dir = next
			changed = true
		}
		if next, ok := rewrite(t.workerRepoPath); ok && next != t.workerRepoPath {
			t.workerRepoPath = next
			changed = true
		}
		t.mu.Unlock()
		if changed {
			updated++
		}
	}
	if updated > 0 {
		if st != nil {
			st.MarkThreadsDirty()
			st.FlushSoon()
		}
		m.emitRoster()
	}
	return updated
}

// RemoveWorkspace unregisters a workspace that no active (non-archived) thread in the roster belongs to. Holding regMu
// makes the check and the removal atomic with CreateThread.
func (m *SessionManager) RemoveWorkspace(id string) error {
	m.regMu.Lock()
	var err error
	if m.relocating[id] {
		err = fmt.Errorf("%w: workspace is being relocated", ErrWorkspaceInUse)
	} else if slices.ContainsFunc(m.order, func(t *thread) bool { return t.workspaceID == id && !t.isArchived() }) {
		err = fmt.Errorf("%w: archive or close its threads first", ErrWorkspaceInUse)
	} else {
		err = m.workspaces.remove(id)
	}
	m.regMu.Unlock()
	if err == nil {
		m.workspaces.emit()
	}
	return err
}

// StartIdleReaper starts a background goroutine that periodically stops idle ACP subprocesses whose last activity is
// older than idleTimeout. Passing idleTimeout <= 0 is a no-op. Shutdown stops the reaper cleanly.
func (m *SessionManager) StartIdleReaper(idleTimeout, checkInterval time.Duration) {
	if idleTimeout <= 0 {
		return
	}
	if checkInterval <= 0 {
		checkInterval = min(idleTimeout/2, time.Minute)
		if checkInterval <= 0 {
			checkInterval = time.Second
		}
	}
	m.regMu.Lock()
	if m.closed || m.reaperCancel != nil {
		m.regMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m.reaperCancel = cancel
	m.reaperDone = done
	m.regMu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(checkInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				m.ReapIdle(idleTimeout)
			}
		}
	}()
}

// ReapIdle stops every idle thread whose last activity is at or before now - idleTimeout, preserving its transcript
// and lastSessionID so it can resume cleanly. Returns the number of reaped threads.
func (m *SessionManager) ReapIdle(idleTimeout time.Duration) int {
	if idleTimeout <= 0 {
		return 0
	}
	cutoff := m.now().UTC().Add(-idleTimeout)
	m.regMu.RLock()
	if m.closed {
		m.regMu.RUnlock()
		return 0
	}
	candidates := slices.Clone(m.order)
	m.regMu.RUnlock()

	reaped := 0
	for _, t := range candidates {
		if t.isIdleSince(cutoff) {
			t.StopIdle()
			reaped++
		}
	}
	return reaped
}

// Shutdown refuses new starts, revokes all MCP tokens and closes the localhost MCP broker (unblocking any in-flight
// tools/call immediately), stops every thread in parallel and waits for start goroutines, so no agent process or
// listener outlives it. Safe to call multiple times.
func (m *SessionManager) Shutdown() {
	m.regMu.Lock()
	alreadyClosed := m.closed
	m.closed = true
	broker := m.broker
	st := m.store
	reaperCancel := m.reaperCancel
	reaperDone := m.reaperDone
	m.reaperCancel = nil
	swarmCancel := m.swarmCancel
	swarmDone := m.swarmDone
	m.swarmCancel = nil
	m.swarmDone = nil
	threads := slices.Clone(m.order)
	m.regMu.Unlock()

	if reaperCancel != nil {
		reaperCancel()
	}
	if reaperDone != nil {
		<-reaperDone
	}
	if swarmCancel != nil {
		swarmCancel()
	}
	if swarmDone != nil {
		<-swarmDone
	}
	if broker != nil {
		_ = broker.Close()
	}
	if alreadyClosed {
		m.starts.Wait()
		if st != nil {
			_ = st.Flush()
		}
		return
	}
	var wg sync.WaitGroup
	for _, t := range threads {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t.close()
		}()
	}
	wg.Wait()
	m.starts.Wait()
	if st != nil {
		_ = st.Flush()
	}
}

func (m *SessionManager) newThread(id, workspaceID, title string) *thread {
	t := newThread(m.emitter, "")
	now := m.now().UTC()
	t.id, t.workspaceID, t.title = id, workspaceID, title
	t.createdAt = now.Format(time.RFC3339)
	t.lastActiveAt = now
	t.lookup = func(harnessID string) (acp.AgentConfig, error) {
		cfg, err := m.resolveAgent(harnessID, t.getAccountID())
		if err != nil {
			return cfg, err
		}
		reqModel, reqEffort := t.getModelAndEffort()
		cfg, _, _ = ApplyModelAndEffort(cfg, reqModel, reqEffort)
		if t.getUltracode() && cfg.ID == "claude" {
			cfg.Env = append(slices.Clone(cfg.Env), "APEXCODE_CLAUDE_ULTRACODE=1")
		}
		if vaultEnv := m.vaultShellEnv(t.workspaceID); len(vaultEnv) > 0 {
			cfg.Env = append(slices.Clone(cfg.Env), vaultEnv...)
		}
		return cfg, nil
	}
	t.branch, t.now = m.branch, m.now
	t.backoff, t.after = m.backoff, m.after
	t.maxCrashRetries, t.crashWindow = m.maxCrashRetries, m.crashWindow
	t.onState = m.emitRoster
	t.onTitle = func(newTitle string) {
		m.regMu.RLock()
		obs := m.observer
		st := m.store
		m.regMu.RUnlock()
		if st != nil {
			st.MarkThreadsDirty()
		}
		m.emitRoster()
		if obs != nil {
			obs.ThreadRenamed(id, newTitle)
		}
	}
	t.onPersist = func(transcriptChanged bool) {
		m.regMu.RLock()
		st := m.store
		m.regMu.RUnlock()
		if st == nil {
			return
		}
		if transcriptChanged {
			st.MarkThreadTranscriptDirty(id)
		} else {
			st.MarkThreadsDirty()
		}
	}
	t.mcpServer = m.issueMCPServer
	t.vaultMCP = m.issueVaultMCPServer
	t.browserMCP = m.issueBrowserMCPServer
	t.globalMCP = m.globalMCPServers
	t.revokeMCP = m.revokeMCPToken
	t.revokeVaultMCP = m.revokeVaultMCPToken
	t.revokeBrowserMCP = m.revokeBrowserMCPToken
	t.onTurnDone = m.onThreadTurnDone
	t.onSwarmHint = m.NotifySwarmHint
	t.commsPreamble = m.commsInstructions
	t.autoApprovePermissions = m.autoApprovePermissions
	return t
}

func (m *SessionManager) notifyThreadCreated(id string) {
	m.regMu.RLock()
	st := m.store
	m.regMu.RUnlock()
	if st != nil {
		st.MarkThreadCreated(id)
	}
}

func (m *SessionManager) notifyThreadClosed(id string) {
	m.regMu.RLock()
	st := m.store
	m.regMu.RUnlock()
	if st != nil {
		st.MarkThreadClosed(id)
	}
}

func (m *SessionManager) persistedThreads() threadsFile {
	m.regMu.RLock()
	nextID := m.nextID
	threads := slices.Clone(m.order)
	m.regMu.RUnlock()
	out := threadsFile{
		Version: stateFileVersion,
		NextID:  nextID,
		Threads: make([]persistedThread, 0, len(threads)),
	}
	for _, t := range threads {
		out.Threads = append(out.Threads, t.persistedMeta())
	}
	return out
}

func (m *SessionManager) persistedTranscript(id string) (transcriptFile, bool) {
	t, err := m.get(id)
	if err != nil {
		return transcriptFile{}, false
	}
	return t.persistedTranscript(), true
}

func (m *SessionManager) get(id string) (*thread, error) {
	m.regMu.RLock()
	defer m.regMu.RUnlock()
	if t := m.threads[id]; t != nil {
		return t, nil
	}
	return nil, fmt.Errorf("%w: %q", ErrUnknownThread, id)
}

// drop removes a thread whose start failed validation and closes it.
func (m *SessionManager) drop(t *thread) {
	m.regMu.Lock()
	m.removeLocked(t)
	obs := m.observer
	st := m.store
	m.regMu.Unlock()
	if obs != nil {
		obs.ThreadClosed(t.id)
	}
	t.close()
	m.cleanupScratchForThread(st, t)
	m.notifyThreadClosed(t.id)
	m.emitRoster()
}

func (m *SessionManager) activeThreadCountLocked() int {
	n := 0
	for _, t := range m.order {
		if !t.isArchived() {
			n++
		}
	}
	return n
}

func (m *SessionManager) cleanupScratchForThread(st *StateStore, t *thread) {
	t.mu.Lock()
	isScratch := t.scratch
	cwd := t.cwd
	id := t.id
	t.mu.Unlock()
	if !isScratch {
		return
	}
	if st != nil && st.Dir() != "" {
		_ = st.RemoveScratchDir(id)
		return
	}
	if cwd != "" && strings.HasPrefix(filepath.Base(cwd), "apexcode-scratch-"+id+"-") {
		_ = os.RemoveAll(cwd)
	}
}

func (m *SessionManager) removeLocked(t *thread) {
	if m.threads[t.id] != t {
		return
	}
	delete(m.threads, t.id)
	m.order = slices.DeleteFunc(m.order, func(x *thread) bool { return x == t })
}

// emitRoster sends the roster under a new version.
func (m *SessionManager) emitRoster() {
	m.rosterMu.Lock()
	defer m.rosterMu.Unlock()
	m.rosterVersion++
	m.emitter.Emit(EventThreadsChanged, m.rosterLocked())
}

func (m *SessionManager) rosterLocked() ThreadRoster {
	m.regMu.RLock()
	threads := slices.Clone(m.order)
	m.regMu.RUnlock()
	infos := make([]ThreadInfo, 0, len(threads))
	for _, t := range threads {
		infos = append(infos, t.info())
	}
	return ThreadRoster{Version: m.rosterVersion, Threads: infos}
}
