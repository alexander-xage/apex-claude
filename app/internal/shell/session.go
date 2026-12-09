package shell

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"apex/app/internal/acp"
	"apex/app/internal/mcpbroker"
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

// maxThreads caps the roster, stopped threads included.
const maxThreads = 32

// maxWorkersPerParent caps concurrent live worker threads delegated by a single parent Orchestrator.
const maxWorkersPerParent = 8

// ThreadObserver hears about roster changes that windows follow. WindowManager implements it. SessionManager calls
// it with no lock of its own held (neither regMu nor any thread's locks), so it may call back into the manager.
type ThreadObserver interface {
	ThreadClosed(id string)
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
	lookup     func(id string) (acp.AgentConfig, error)
	agents     func() []acp.AgentConfig
	branch     func(dir string) string
	now        func() time.Time

	regMu   sync.RWMutex
	threads map[string]*thread
	order   []*thread
	nextID  int
	closed  bool
	starts  sync.WaitGroup // start goroutines; Shutdown waits for them so no child outlives the app

	rosterMu      sync.Mutex
	rosterVersion int64

	observer ThreadObserver // guarded by regMu; nil for none
	broker   *mcpbroker.Broker
	apex     *ApexService

	repoLocksMu sync.Mutex
	repoLocks   map[string]*sync.Mutex
}

// SetObserver registers the observer of closes and renames. Call it before the app runs.
func (m *SessionManager) SetObserver(o ThreadObserver) {
	m.regMu.Lock()
	m.observer = o
	m.regMu.Unlock()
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
		emitter:    emitter,
		workspaces: workspaces,
		lookup:     acp.Lookup,
		agents:     acp.Agents,
		branch:     gitBranch,
		now:        time.Now,
		threads:    map[string]*thread{},
		repoLocks:  map[string]*sync.Mutex{},
	}
}

// Agents lists the registry harnesses and whether each one's binary resolves.
func (m *SessionManager) Agents() []AgentInfo {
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

// CreateThread validates the harness, workspace and cwd, adds a thread to the roster and starts it in the
// background. It returns at once with the thread starting; a failed start ends in the error state.
func (m *SessionManager) CreateThread(req CreateThreadRequest) (ThreadInfo, error) {
	cfg, err := m.lookup(req.Harness)
	if err != nil {
		return ThreadInfo{}, err
	}
	roots, err := m.workspaces.roots(req.WorkspaceID)
	if err != nil {
		return ThreadInfo{}, err
	}
	cwd, err := withinRoots(req.Cwd, roots)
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
	case len(m.order) >= maxThreads:
		err = fmt.Errorf("%w: the limit is %d; close one first", ErrTooManyThreads, maxThreads)
	case !m.workspaces.has(req.WorkspaceID): // atomic with RemoveWorkspace, which holds regMu
		err = fmt.Errorf("%w: %q", ErrUnknownWorkspace, req.WorkspaceID)
	}
	if err != nil {
		m.regMu.Unlock()
		return ThreadInfo{}, err
	}
	m.nextID++
	n := strconv.Itoa(m.nextID)
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = cfg.Name + " " + n
	}
	t := m.newThread("t"+n, req.WorkspaceID, title)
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
	go func() {
		defer m.starts.Done()
		_, _ = t.finish(p) // a failure is reported as the error state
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

// CloseThread stops a thread and removes it from the roster; the observer closes any window bound to it.
func (m *SessionManager) CloseThread(id string) error {
	m.regMu.Lock()
	t := m.threads[id]
	if t != nil {
		m.removeLocked(t)
	}
	obs := m.observer
	m.regMu.Unlock()
	if t == nil {
		return fmt.Errorf("%w: %q", ErrUnknownThread, id)
	}
	if obs != nil {
		obs.ThreadClosed(id)
	}
	t.close()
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
	m.regMu.RUnlock()
	if obs != nil {
		obs.ThreadRenamed(id, title)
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

// RemoveWorkspace unregisters a workspace that no thread in the roster belongs to. Holding regMu makes the check
// and the removal atomic with CreateThread.
func (m *SessionManager) RemoveWorkspace(id string) error {
	m.regMu.Lock()
	var err error
	if slices.ContainsFunc(m.order, func(t *thread) bool { return t.workspaceID == id }) {
		err = fmt.Errorf("%w: close its threads first", ErrWorkspaceInUse)
	} else {
		err = m.workspaces.remove(id)
	}
	m.regMu.Unlock()
	if err == nil {
		m.workspaces.emit()
	}
	return err
}

// Shutdown refuses new starts, revokes all MCP tokens and closes the localhost MCP broker (unblocking any in-flight
// tools/call immediately), stops every thread in parallel and waits for start goroutines, so no agent process or
// listener outlives it. Safe to call multiple times.
func (m *SessionManager) Shutdown() {
	m.regMu.Lock()
	alreadyClosed := m.closed
	m.closed = true
	broker := m.broker
	threads := slices.Clone(m.order)
	m.regMu.Unlock()

	if broker != nil {
		_ = broker.Close()
	}
	if alreadyClosed {
		m.starts.Wait()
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
}

func (m *SessionManager) newThread(id, workspaceID, title string) *thread {
	t := newThread(m.emitter, "")
	t.id, t.workspaceID, t.title = id, workspaceID, title
	t.createdAt = m.now().UTC().Format(time.RFC3339)
	t.lookup, t.branch, t.now = m.lookup, m.branch, m.now
	t.onState = m.emitRoster
	t.mcpServer = m.issueMCPServer
	t.revokeMCP = m.revokeMCPToken
	t.onTurnDone = m.onThreadTurnDone
	return t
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
	m.regMu.Unlock()
	if obs != nil {
		obs.ThreadClosed(t.id)
	}
	t.close()
	m.emitRoster()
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
