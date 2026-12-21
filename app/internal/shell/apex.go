package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"apex/internal/config"
	"apex/internal/exit"
	"apex/internal/layout"
	"apex/internal/ledger"
	"apex/internal/repo"
	"apex/internal/skills"
)

// EventApexChanged carries an ApexChangedEvent after a ledger or worker mutation made through ApexService, and after
// the watcher sees .apex/ state change on disk (the CLI or an agent wrote it).
const EventApexChanged = "apex:changed"

// ApexScope says which drawer an EventApexChanged concerns.
type ApexScope string

const (
	ScopeLedger  ApexScope = "ledger"
	ScopeWorkers ApexScope = "workers"
	ScopeAll     ApexScope = "all"
)

// ApexChangedEvent is the payload of EventApexChanged. RepoPath is always the canonical main checkout, the Root every
// ApexService result carries.
type ApexChangedEvent struct {
	RepoPath string    `json:"repoPath"`
	Scope    ApexScope `json:"scope"`
}

// Error codes. Every ApexService error message starts with "[<code>] ", so the frontend can branch on the code.
const (
	CodeUsage            = "usage"
	CodeNotFound         = "not-found"
	CodeTransition       = "transition"
	CodeCorrupt          = "corrupt"
	CodeConflict         = "conflict"
	CodeEnv              = "env"
	CodeOutsideWorkspace = "outside-workspace"
	CodeNotGit           = "not-git"
	CodeWorkersDisabled  = "workers-disabled"
	CodePolicy           = "policy"
)

// ApexError is an error with a stable code; its message is "[code] cause".
type ApexError struct {
	Code string
	Err  error
}

func (e *ApexError) Error() string { return "[" + e.Code + "] " + e.Err.Error() }
func (e *ApexError) Unwrap() error { return e.Err }

// MarshalJSON is what Wails puts in a rejected call's cause: {"code", "message"}.
func (e *ApexError) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}{e.Code, e.Err.Error()})
}

func apexErr(code, format string, a ...any) error {
	return &ApexError{Code: code, Err: fmt.Errorf(format, a...)}
}

// coded classifies err by the exit sentinel it wraps; anything unclassified is the environment's fault.
func coded(err error) error {
	if err == nil {
		return nil
	}
	var ae *ApexError
	if errors.As(err, &ae) {
		return err
	}
	code := CodeEnv
	switch {
	case errors.Is(err, exit.Usage):
		code = CodeUsage
	case errors.Is(err, exit.NotFound):
		code = CodeNotFound
	case errors.Is(err, exit.Transition):
		code = CodeTransition
	case errors.Is(err, exit.Corrupt):
		code = CodeCorrupt
	case errors.Is(err, exit.Conflict):
		code = CodeConflict
	}
	return &ApexError{Code: code, Err: err}
}

// ApexService is apex's own state (ledger, workers, skills, tiers and git policy) bound to the frontend. Its Wails
// binding names are "apex/app/internal/shell.ApexService.<Method>"; an error rejects the frontend promise with a
// "[code] message" string. It calls apex's packages directly and never shells out to the apex CLI, so the GUI and the
// CLI share every state transition.
//
// Every method takes a repoPath: an absolute directory inside a registered workspace. It resolves to the main
// checkout (Root) the CLI would use from there. Mutations hold a per-root lock so the GUI never races itself on the
// git index; reads take no lock, since apex writes the ledger and manifests atomically.
type ApexService struct {
	emitter    Emitter
	workspaces *WorkspaceRegistry
	watch      *apexWatcher

	locksMu sync.Mutex
	locks   map[string]*sync.Mutex
}

// watchInterval is how often watched repos are checked for changes made outside the app.
const watchInterval = 2 * time.Second

func NewApexService(emitter Emitter, workspaces *WorkspaceRegistry) *ApexService {
	return newApexService(emitter, workspaces, watchInterval)
}

func newApexService(emitter Emitter, workspaces *WorkspaceRegistry, interval time.Duration) *ApexService {
	s := &ApexService{emitter: emitter, workspaces: workspaces, locks: map[string]*sync.Mutex{}}
	s.watch = newApexWatcher(interval, s.emit)
	return s
}

// ServiceShutdown stops the watcher. Wails calls it; it is not bound.
func (s *ApexService) ServiceShutdown() error {
	s.watch.shutdown()
	return nil
}

func (s *ApexService) emit(root string, scope ApexScope) {
	s.emitter.Emit(EventApexChanged, ApexChangedEvent{RepoPath: root, Scope: scope})
}

func (s *ApexService) lock(root string) *sync.Mutex {
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	mu, ok := s.locks[root]
	if !ok {
		mu = &sync.Mutex{}
		s.locks[root] = mu
	}
	return mu
}

// mutate runs fn under the root's lock and, when it succeeds, emits scope and refreshes the watcher's fingerprint
// so the watcher does not report the app's own write a second time.
func (s *ApexService) mutate(r apexRepo, scope ApexScope, fn func() error) error {
	mu := s.lock(r.root)
	mu.Lock()
	err := fn()
	mu.Unlock()
	if err == nil {
		s.watch.refresh(r.root)
		s.emit(r.root, scope)
	}
	return coded(err)
}

// apexRepo is a validated repoPath: dir is the canonical directory asked about, root its main checkout.
type apexRepo struct {
	dir, root string
	isGit     bool
}

// resolve validates repoPath against the registered workspaces and resolves its main checkout. Both repoPath and
// every workspace root are canonicalized first, so neither ".." nor a symlink can step outside a workspace.
func (s *ApexService) resolve(repoPath string) (apexRepo, error) {
	p := strings.TrimSpace(repoPath)
	if p == "" {
		return apexRepo{}, apexErr(CodeUsage, "repoPath is empty")
	}
	if !filepath.IsAbs(p) {
		return apexRepo{}, apexErr(CodeUsage, "repoPath %q is not an absolute path", p)
	}
	dir, err := canonicalDir(p)
	if err != nil {
		return apexRepo{}, &ApexError{Code: CodeNotFound, Err: err}
	}
	inside := false
	for _, roots := range s.workspaces.allRoots() {
		var canon []string
		for _, root := range roots {
			if c, err := canonicalDir(root); err == nil {
				canon = append(canon, c)
			}
		}
		if len(canon) == 0 {
			continue
		}
		if _, err := withinRoots(dir, canon); err == nil {
			inside = true
			break
		}
	}
	if !inside {
		return apexRepo{}, apexErr(CodeOutsideWorkspace, "%s is not inside a registered workspace", p)
	}
	_, isGit := gitToplevel(dir)
	root, err := repo.Main(dir)
	if err != nil {
		return apexRepo{}, &ApexError{Code: CodeEnv, Err: err}
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	return apexRepo{dir: dir, root: root, isGit: isGit}, nil
}

// ---- Overview ----

// LedgerCounts counts a ledger's items by status, as the `apex list` footer does.
type LedgerCounts struct {
	Open       int `json:"open"`
	InProgress int `json:"inProgress"`
	Closed     int `json:"closed"`
}

// AgentLedger is one Agent's ledger. Error is set, and the counts are zero, when the ledger cannot be read (no skill,
// a split ledger, a corrupt item); the drawer shows it instead of the whole overview failing.
type AgentLedger struct {
	Agent      string       `json:"agent"`
	Layout     string       `json:"layout"`
	Dir        string       `json:"dir"`
	PerTicket  bool         `json:"perTicket"`
	Concurrent bool         `json:"concurrent"`
	Ticket     string       `json:"ticket"`
	Counts     LedgerCounts `json:"counts"`
	Error      string       `json:"error,omitempty"`
}

// RepoOverview is everything the sidebar drawers need to render a repo. HasApex is false when the repo has no apex
// state dir yet; WorkersEnabled is false in a mono-harness repo (no .apex/workers/), where worker verbs are refused.
type RepoOverview struct {
	Root           string        `json:"root"`
	Name           string        `json:"name"`
	IsGit          bool          `json:"isGit"`
	Branch         string        `json:"branch"`
	HasApex        bool          `json:"hasApex"`
	Layout         string        `json:"layout"`
	StatePath      string        `json:"statePath"`
	WorkersEnabled bool          `json:"workersEnabled"`
	Agents         []AgentLedger  `json:"agents"`
	GitPolicy      GitPolicy      `json:"gitPolicy"`
	Tiers          TiersDoc       `json:"tiers"`
	ConfigPath     string         `json:"configPath,omitempty"`
	Offloaded      bool           `json:"offloaded,omitempty"`
	EnvTarget      string         `json:"envTarget,omitempty"`
	Config         *config.Config `json:"config,omitempty"`
	ConfigError    string         `json:"configError,omitempty"`
}

// GetRepoOverview reads a repo's apex layout, Agents and their ledger counts, worker mode, git policy and tiers.
func (s *ApexService) GetRepoOverview(repoPath string) (RepoOverview, error) {
	r, err := s.resolve(repoPath)
	if err != nil {
		return RepoOverview{}, err
	}
	lay, cfg, cfgPath, cfgErr := layout.ForRepoChecked(r.root)
	ov := RepoOverview{
		Root:           r.root,
		Name:           filepath.Base(r.root),
		IsGit:          r.isGit,
		Layout:         lay.Name,
		StatePath:      lay.StateDir(r.root),
		WorkersEnabled: r.isGit && cfgErr == nil && layout.WorkersEnabled(r.root),
		Agents:         []AgentLedger{},
		GitPolicy:      readGitPolicy(lay.Shared(r.root, "git.md")),
		Tiers:          readTiers(lay.Shared(r.root, "tiers.md")),
		ConfigPath:     cfgPath,
		Offloaded:      lay.Offloaded,
		Config:         cfg,
	}
	if cfg != nil {
		ov.EnvTarget = cfg.Environment.Target
	}
	if cfgErr != nil {
		ov.Layout = layout.Apex.Name
		ov.StatePath = layout.Apex.StateDir(r.root)
		ov.ConfigError = coded(cfgErr).Error()
		if ov.ConfigPath == "" {
			if p, ok := config.Find(r.root); ok {
				ov.ConfigPath = p
			}
		}
		ov.GitPolicy = readGitPolicy(layout.Apex.Shared(r.root, "git.md"))
		ov.Tiers = readTiers(layout.Apex.Shared(r.root, "tiers.md"))
	}
	if r.isGit {
		ov.Branch = gitBranch(r.root)
	}
	if fi, err := os.Stat(ov.StatePath); err == nil && fi.IsDir() {
		ov.HasApex = true
	}
	for _, agent := range agentNames(r.root) {
		ov.Agents = append(ov.Agents, s.agentLedger(r.root, agent))
	}
	return ov, nil
}

// agentNames lists every Agent with a ledger dir on either layout (including offloaded stateDir), plus every
// orchestrator or agent skill in the repo's own skill dirs (an Agent that has not filed its first item yet).
func agentNames(root string) []string {
	var names []string
	add := func(n string) {
		if ledger.CheckAgent(n) == nil && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	var ledgerDirs []string
	if lay, _, _, err := layout.ForRepoChecked(root); err == nil {
		ledgerDirs = append(ledgerDirs, filepath.Join(lay.StateDir(root), "ledger"))
	}
	for _, lay := range []layout.Layout{layout.Apex, layout.Legacy} {
		d := filepath.Join(root, lay.State, "ledger")
		if !slices.Contains(ledgerDirs, d) {
			ledgerDirs = append(ledgerDirs, d)
		}
	}
	for _, dir := range ledgerDirs {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if e.IsDir() {
				add(e.Name())
			}
		}
	}
	for _, r := range layout.SkillRoots(root)[:2] { // the repo's own roots: repo and repo-claude
		found, _ := skills.Walk(r, 0)
		for _, sk := range found {
			if sk.Domain == "" && (sk.Kind == "orchestrator" || sk.Kind == "agent") {
				add(sk.Name)
			}
		}
	}
	sort.Strings(names)
	return names
}

func (s *ApexService) agentLedger(root, agent string) AgentLedger {
	al := AgentLedger{Agent: agent}
	if lay, err := layout.ForAgent(root, agent); err == nil {
		al.Layout = lay.Name
	}
	l, ticket, err := openAgentLedger(root, agent)
	if err != nil {
		al.Error = coded(err).Error()
		return al
	}
	al.Dir, al.Ticket, al.PerTicket, al.Concurrent = l.Dir(), ticket, ticket != "" || isPerTicket(root, agent), l.Concurrent()
	items, err := l.List()
	if err != nil {
		al.Error = coded(err).Error()
		return al
	}
	al.Counts = countItems(items)
	return al
}

func isPerTicket(root, agent string) bool {
	l, err := ledger.Open(root, agent)
	return err == nil && l.PerTicket()
}

// openAgentLedger opens the Agent's ledger as `apex list` run at root does: the mono ledger, or, when the Agent keeps
// one per ticket, the ledger of the ticket root's checked-out branch names. ticket is "" for the mono ledger.
func openAgentLedger(root, agent string) (*ledger.Ledger, string, error) {
	l, err := ledger.Open(root, agent)
	if err != nil || !l.PerTicket() {
		return l, "", err
	}
	ticket, err := repo.Ticket(root)
	if err != nil || ticket == "" {
		return l, "", err
	}
	t, err := l.ForTicket(ticket)
	return t, ticket, err
}

func countItems(items []ledger.Item) LedgerCounts {
	var c LedgerCounts
	for _, it := range items {
		switch it.Status {
		case ledger.StatusOpen:
			c.Open++
		case ledger.StatusInProgress:
			c.InProgress++
		case ledger.StatusClosed:
			c.Closed++
		}
	}
	return c
}

// ---- Ledger ----

// LedgerItem is an item's frontmatter.
type LedgerItem struct {
	ID      int    `json:"id"`
	Title   string `json:"title"`
	Kind    string `json:"kind"`
	Status  string `json:"status"`
	Created string `json:"created"`
	Closed  string `json:"closed,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// LedgerItemDetail is an item with its file and markdown body.
type LedgerItemDetail struct {
	LedgerItem
	Agent string `json:"agent"`
	Path  string `json:"path"`
	Body  string `json:"body"`
}

// LedgerList is every item of an Agent's ledger in `apex list` order (in progress first, then by id), every status
// included; Counts is the `apex list` footer.
type LedgerList struct {
	Root   string       `json:"root"`
	Agent  string       `json:"agent"`
	Dir    string       `json:"dir"`
	Ticket string       `json:"ticket"`
	Items  []LedgerItem `json:"items"`
	Counts LedgerCounts `json:"counts"`
}

func toLedgerItem(it ledger.Item) LedgerItem {
	return LedgerItem{ID: it.ID, Title: it.Title, Kind: it.Kind, Status: it.Status, Created: it.Created,
		Closed: it.Closed, Reason: it.Reason}
}

func (s *ApexService) ledgerFor(repoPath, agent string) (apexRepo, *ledger.Ledger, string, error) {
	r, err := s.resolve(repoPath)
	if err != nil {
		return r, nil, "", err
	}
	if err := ledger.CheckAgent(agent); err != nil {
		return r, nil, "", coded(err)
	}
	l, ticket, err := openAgentLedger(r.root, agent)
	return r, l, ticket, coded(err)
}

func checkItemID(id int) error {
	if id <= 0 {
		return apexErr(CodeUsage, "id must be a positive number, got %d", id)
	}
	return nil
}

// ListLedgerItems lists an Agent's ledger.
func (s *ApexService) ListLedgerItems(repoPath, agent string) (LedgerList, error) {
	r, l, ticket, err := s.ledgerFor(repoPath, agent)
	if err != nil {
		return LedgerList{}, err
	}
	items, err := l.List()
	if err != nil {
		return LedgerList{}, coded(err)
	}
	out := LedgerList{Root: r.root, Agent: agent, Dir: l.Dir(), Ticket: ticket, Items: make([]LedgerItem, 0, len(items)),
		Counts: countItems(items)}
	for _, it := range items {
		out.Items = append(out.Items, toLedgerItem(it))
	}
	return out, nil
}

func detail(l *ledger.Ledger, agent string, id int) (LedgerItemDetail, error) {
	it, err := l.Get(id)
	if err != nil {
		return LedgerItemDetail{}, coded(err)
	}
	return LedgerItemDetail{LedgerItem: toLedgerItem(it), Agent: agent, Path: l.Path(id), Body: it.Body}, nil
}

// GetLedgerItem reads one item with its body.
func (s *ApexService) GetLedgerItem(repoPath, agent string, id int) (LedgerItemDetail, error) {
	if err := checkItemID(id); err != nil {
		return LedgerItemDetail{}, err
	}
	_, l, _, err := s.ledgerFor(repoPath, agent)
	if err != nil {
		return LedgerItemDetail{}, err
	}
	return detail(l, agent, id)
}

// AddLedgerItem files a new open item (kind task or followup).
func (s *ApexService) AddLedgerItem(repoPath, agent, kind, title string) (LedgerItemDetail, error) {
	if err := ledger.CheckNew(kind, title); err != nil {
		return LedgerItemDetail{}, coded(err)
	}
	r, l, _, err := s.ledgerFor(repoPath, agent)
	if err != nil {
		return LedgerItemDetail{}, err
	}
	var it ledger.Item
	if err := s.mutate(r, ScopeLedger, func() (err error) { it, _, err = l.Add(kind, title); return err }); err != nil {
		return LedgerItemDetail{}, err
	}
	return detail(l, agent, it.ID)
}

func (s *ApexService) transition(repoPath, agent string, id int, check func() error,
	fn func(*ledger.Ledger) error) (LedgerItemDetail, error) {
	if err := checkItemID(id); err != nil {
		return LedgerItemDetail{}, err
	}
	if check != nil {
		if err := check(); err != nil {
			return LedgerItemDetail{}, coded(err)
		}
	}
	r, l, _, err := s.ledgerFor(repoPath, agent)
	if err != nil {
		return LedgerItemDetail{}, err
	}
	if err := s.mutate(r, ScopeLedger, func() error { return fn(l) }); err != nil {
		return LedgerItemDetail{}, err
	}
	return detail(l, agent, id)
}

// StartLedgerItem moves an open item to in progress.
func (s *ApexService) StartLedgerItem(repoPath, agent string, id int) (LedgerItemDetail, error) {
	return s.transition(repoPath, agent, id, nil, func(l *ledger.Ledger) error { return l.Start(id) })
}

// CloseLedgerItem closes an item with a one-line reason.
func (s *ApexService) CloseLedgerItem(repoPath, agent string, id int, reason string) (LedgerItemDetail, error) {
	return s.transition(repoPath, agent, id, func() error { return ledger.CheckReason(reason) },
		func(l *ledger.Ledger) error { return l.Close(id, reason) })
}

// ReopenLedgerItem moves an in-progress or closed item back to open.
func (s *ApexService) ReopenLedgerItem(repoPath, agent string, id int) (LedgerItemDetail, error) {
	return s.transition(repoPath, agent, id, nil, func(l *ledger.Ledger) error { return l.Reopen(id) })
}

// RetitleLedgerItem replaces an item's title in any status.
func (s *ApexService) RetitleLedgerItem(repoPath, agent string, id int, title string) (LedgerItemDetail, error) {
	return s.transition(repoPath, agent, id, func() error { return ledger.CheckTitle(title) },
		func(l *ledger.Ledger) error { return l.Retitle(id, title) })
}
