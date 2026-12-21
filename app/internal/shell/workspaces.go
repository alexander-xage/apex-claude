package shell

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"apex/internal/config"
	"apex/internal/layout"
)

// Workspace errors; the frontend sees their messages as promise rejections.
var (
	ErrUnknownWorkspace    = errors.New("unknown workspace")
	ErrDuplicateWorkspace  = errors.New("a workspace with these roots already exists")
	ErrWorkspaceInUse      = errors.New("workspace in use")
	ErrNoRoots             = errors.New("a workspace needs at least one root")
	ErrEmptyName           = errors.New("empty name")
	ErrCwdOutsideWorkspace = errors.New("cwd is outside the workspace roots")
)

// WorkspaceKind says what a workspace's roots hold. Git is a tool inside a workspace, not a requirement.
type WorkspaceKind string

const (
	KindSingleRepo WorkspaceKind = "single-repo" // every root is inside the same git repo
	KindMultiRepo  WorkspaceKind = "multi-repo"  // two or more git repos across the roots
	KindDirectory  WorkspaceKind = "directory"   // anything else, a plain non-git directory included
)

// WorkspaceRepoInfo is one git repo found in a workspace. Branch is "" on a detached or unreadable HEAD.
type WorkspaceRepoInfo struct {
	Path   string `json:"path"`
	Name   string `json:"name"`
	Branch string `json:"branch"`
}

// WorkspaceEntry is one workspace, the sidebar's organizing unit (the frontend's Workspace). Roots keep the order
// they were given in; the first is a new thread's default cwd. Repos is never nil.
type WorkspaceEntry struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	Roots      []string            `json:"roots"`
	Kind       WorkspaceKind       `json:"kind"`
	Pinned     bool                `json:"pinned"`
	Repos      []WorkspaceRepoInfo `json:"repos"`
	ConfigPath string              `json:"configPath,omitempty"`
	StateDir   string              `json:"stateDir,omitempty"`
	Offloaded  bool                `json:"offloaded,omitempty"`
	EnvTarget      string              `json:"envTarget,omitempty"`
	EnvSummary     string              `json:"envSummary,omitempty"`
	SandboxMode    string              `json:"sandboxMode,omitempty"`
	SandboxBackend string              `json:"sandboxBackend,omitempty"`
	HasApex        bool                `json:"hasApex,omitempty"`
}

// AddWorkspaceRequest names a workspace's roots: existing absolute directories. Name empty becomes the first root's
// base name.
type AddWorkspaceRequest struct {
	Name  string   `json:"name,omitempty"`
	Roots []string `json:"roots"`
}

type workspace struct {
	id, name string
	roots    []string
	kind     WorkspaceKind
	pinned   bool
	repos    []string // repo top levels, in discovery order
}

// WorkspaceRegistry is the list of registered workspaces, optionally backed by a StateStore.
//
// Locking: emitMu is taken before mu and serializes EventWorkspacesChanged, so emits are in change order. mu guards
// the list only and is never held across git or the filesystem. Callers that must hold their own lock around a
// change (SessionManager.RemoveWorkspace) take it before mu.
type WorkspaceRegistry struct {
	emitter  Emitter
	branch   func(dir string) string
	toplevel func(dir string) (string, bool)

	emitMu   sync.Mutex
	mu       sync.Mutex
	list     []*workspace // creation order
	nextID   int
	activeID string
	store    *StateStore
}

// NewWorkspaceRegistry makes an empty registry.
func NewWorkspaceRegistry(emitter Emitter) *WorkspaceRegistry {
	return &WorkspaceRegistry{emitter: emitter, branch: gitBranch, toplevel: gitToplevel}
}

// AttachStore connects s for persistence and loads any previously saved workspaces without emitting. It returns true
// when at least one workspace was restored from disk.
func (r *WorkspaceRegistry) AttachStore(s *StateStore) bool {
	if s == nil {
		return false
	}
	s.SetWorkspacesProvider(r.persistedState)
	wf, ok := s.LoadWorkspaces()

	var restored []*workspace
	if ok {
		seenID := make(map[string]bool, len(wf.Workspaces))
		for _, pw := range wf.Workspaces {
			if parsePrefixedID(pw.ID, "w") <= 0 || seenID[pw.ID] {
				continue
			}
			roots := cleanPersistedRoots(pw.Roots)
			if len(roots) == 0 {
				continue
			}
			dup := false
			for _, existing := range restored {
				if sameSet(existing.roots, roots) {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
			seenID[pw.ID] = true
			name := strings.TrimSpace(pw.Name)
			if name == "" {
				name = filepath.Base(roots[0])
			}
			repos, kind := r.discover(roots)
			restored = append(restored, &workspace{
				id:     pw.ID,
				name:   name,
				roots:  roots,
				kind:   kind,
				pinned: pw.Pinned,
				repos:  repos,
			})
		}
	}

	r.mu.Lock()
	r.store = s
	if ok {
		if wf.NextID > r.nextID {
			r.nextID = wf.NextID
		}
		for _, w := range restored {
			if n := parsePrefixedID(w.id, "w"); n > r.nextID {
				r.nextID = n
			}
			if r.indexLocked(w.id) < 0 {
				r.list = append(r.list, w)
			}
		}
		if wf.ActiveWorkspaceID != "" && r.indexLocked(wf.ActiveWorkspaceID) >= 0 {
			r.activeID = wf.ActiveWorkspaceID
		} else if r.activeID == "" || r.indexLocked(r.activeID) < 0 {
			r.activeID = r.firstListedIDLocked()
		}
	}
	hasAny := len(r.list) > 0
	pruned := ok && len(restored) < len(wf.Workspaces)
	r.mu.Unlock()
	if pruned {
		s.MarkWorkspacesDirty()
	}
	return ok && hasAny
}

// Seed adds a workspace per directory without emitting: dir's git top level when it is inside git, else dir itself.
// Directories that are already registered are skipped.
func (r *WorkspaceRegistry) Seed(dirs ...string) error {
	var errs []error
	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		root := dir
		if top, ok := r.toplevel(dir); ok {
			root = top
		}
		if isFilesystemRoot(root) {
			continue
		}
		if _, err := r.add(AddWorkspaceRequest{Roots: []string{root}}); err != nil && !errors.Is(err, ErrDuplicateWorkspace) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Add registers a workspace and emits the new list.
func (r *WorkspaceRegistry) Add(req AddWorkspaceRequest) (WorkspaceEntry, error) {
	e, err := r.add(req)
	if err == nil {
		r.emit()
	}
	return e, err
}

func (r *WorkspaceRegistry) add(req AddWorkspaceRequest) (WorkspaceEntry, error) {
	roots, err := cleanRoots(req.Roots)
	if err != nil {
		return WorkspaceEntry{}, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = filepath.Base(roots[0])
	}
	repos, kind := r.discover(roots)

	r.mu.Lock()
	for _, w := range r.list {
		if sameSet(w.roots, roots) {
			r.mu.Unlock()
			return WorkspaceEntry{}, fmt.Errorf("%w: %s", ErrDuplicateWorkspace, w.id)
		}
	}
	r.nextID++
	w := &workspace{id: "w" + strconv.Itoa(r.nextID), name: name, roots: roots, kind: kind, repos: repos}
	r.list = append(r.list, w)
	if r.activeID == "" {
		r.activeID = w.id
	}
	snap := *w
	st := r.store
	r.mu.Unlock()
	if st != nil {
		st.MarkWorkspacesDirty()
	}
	return r.entry(&snap), nil
}

// List returns the workspaces, pinned first, each group in creation order.
func (r *WorkspaceRegistry) List() []WorkspaceEntry {
	r.mu.Lock()
	ws := make([]workspace, 0, len(r.list))
	for _, w := range r.list {
		ws = append(ws, *w)
	}
	r.mu.Unlock()
	slices.SortStableFunc(ws, func(a, b workspace) int {
		switch {
		case a.pinned == b.pinned:
			return 0
		case a.pinned:
			return -1
		default:
			return 1
		}
	})
	out := make([]WorkspaceEntry, 0, len(ws))
	for i := range ws {
		out = append(out, r.entry(&ws[i]))
	}
	return out
}

// Remove unregisters a workspace and emits the new list. It does not check for threads; SessionManager's
// RemoveWorkspace does.
func (r *WorkspaceRegistry) Remove(id string) error {
	err := r.remove(id)
	if err == nil {
		r.emit()
	}
	return err
}

func (r *WorkspaceRegistry) remove(id string) error {
	r.mu.Lock()
	i := r.indexLocked(id)
	if i < 0 {
		r.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrUnknownWorkspace, id)
	}
	r.list = slices.Delete(r.list, i, i+1)
	if r.activeID == id {
		r.activeID = r.firstListedIDLocked()
	}
	st := r.store
	r.mu.Unlock()
	if st != nil {
		st.MarkWorkspacesDirty()
	}
	return nil
}

// Pin pins or unpins a workspace.
func (r *WorkspaceRegistry) Pin(id string, pinned bool) error {
	return r.change(id, func(w *workspace) error { w.pinned = pinned; return nil })
}

// Rename renames a workspace.
func (r *WorkspaceRegistry) Rename(id, name string) error {
	name = strings.TrimSpace(name)
	return r.change(id, func(w *workspace) error {
		if name == "" {
			return ErrEmptyName
		}
		w.name = name
		return nil
	})
}

func (r *WorkspaceRegistry) change(id string, fn func(*workspace) error) error {
	r.mu.Lock()
	i := r.indexLocked(id)
	if i < 0 {
		r.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrUnknownWorkspace, id)
	}
	err := fn(r.list[i])
	st := r.store
	r.mu.Unlock()
	if err == nil {
		if st != nil {
			st.MarkWorkspacesDirty()
		}
		r.emit()
	}
	return err
}

// ActiveID returns the active workspace id, or "" when no workspace is registered.
func (r *WorkspaceRegistry) ActiveID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.activeID != "" && r.indexLocked(r.activeID) >= 0 {
		return r.activeID
	}
	return r.firstListedIDLocked()
}

// SetActive updates the persisted active workspace id. An empty id is accepted only when the registry is empty.
func (r *WorkspaceRegistry) SetActive(id string) error {
	id = strings.TrimSpace(id)
	r.mu.Lock()
	if id == "" {
		if len(r.list) > 0 {
			r.mu.Unlock()
			return fmt.Errorf("%w: %q", ErrUnknownWorkspace, id)
		}
		r.activeID = ""
		st := r.store
		r.mu.Unlock()
		if st != nil {
			st.MarkWorkspacesDirty()
		}
		return nil
	}
	if r.indexLocked(id) < 0 {
		r.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrUnknownWorkspace, id)
	}
	changed := r.activeID != id
	r.activeID = id
	st := r.store
	r.mu.Unlock()
	if changed && st != nil {
		st.MarkWorkspacesDirty()
	}
	return nil
}

func (r *WorkspaceRegistry) firstListedIDLocked() string {
	for _, w := range r.list {
		if w.pinned {
			return w.id
		}
	}
	if len(r.list) > 0 {
		return r.list[0].id
	}
	return ""
}

func (r *WorkspaceRegistry) persistedState() workspacesFile {
	r.mu.Lock()
	defer r.mu.Unlock()
	active := r.activeID
	if active == "" || r.indexLocked(active) < 0 {
		active = r.firstListedIDLocked()
	}
	out := workspacesFile{
		Version:           stateFileVersion,
		NextID:            r.nextID,
		ActiveWorkspaceID: active,
		Workspaces:        make([]persistedWorkspace, 0, len(r.list)),
	}
	for _, w := range r.list {
		out.Workspaces = append(out.Workspaces, persistedWorkspace{
			ID:     w.id,
			Name:   w.name,
			Roots:  slices.Clone(w.roots),
			Pinned: w.pinned,
		})
	}
	return out
}

// matchWorkspaceForCwd finds the first registered workspace whose roots contain dir, or "".
func (r *WorkspaceRegistry) matchWorkspaceForCwd(dir string) string {
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	r.mu.Lock()
	type pair struct {
		id    string
		roots []string
	}
	snap := make([]pair, 0, len(r.list))
	for _, w := range r.list {
		snap = append(snap, pair{id: w.id, roots: slices.Clone(w.roots)})
	}
	r.mu.Unlock()
	for _, p := range snap {
		if _, err := withinRoots(dir, p.roots); err == nil {
			return p.id
		}
	}
	return ""
}

// primaryRoot returns the workspace's primary root directory (first discovered repo, else first root).
func (r *WorkspaceRegistry) primaryRoot(id string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := r.indexLocked(id)
	if i < 0 {
		return "", fmt.Errorf("%w: %q", ErrUnknownWorkspace, id)
	}
	w := r.list[i]
	if len(w.repos) > 0 && strings.TrimSpace(w.repos[0]) != "" {
		return w.repos[0], nil
	}
	if len(w.roots) > 0 && strings.TrimSpace(w.roots[0]) != "" {
		return w.roots[0], nil
	}
	return "", ErrNoRoots
}

// roots returns a workspace's roots.
func (r *WorkspaceRegistry) roots(id string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := r.indexLocked(id)
	if i < 0 {
		return nil, fmt.Errorf("%w: %q", ErrUnknownWorkspace, id)
	}
	return slices.Clone(r.list[i].roots), nil
}

// allRoots returns every workspace's roots, without touching git.
func (r *WorkspaceRegistry) allRoots() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([][]string, 0, len(r.list))
	for _, w := range r.list {
		out = append(out, slices.Clone(w.roots))
	}
	return out
}

func (r *WorkspaceRegistry) has(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.indexLocked(id) >= 0
}

func (r *WorkspaceRegistry) name(id string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if i := r.indexLocked(id); i >= 0 {
		return r.list[i].name
	}
	return ""
}

func (r *WorkspaceRegistry) indexLocked(id string) int {
	return slices.IndexFunc(r.list, func(w *workspace) bool { return w.id == id })
}

// emit sends the current list. emitMu keeps emits in change order.
func (r *WorkspaceRegistry) emit() {
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	r.emitter.Emit(EventWorkspacesChanged, r.List())
}

// EmitChanged broadcasts the current workspace list to listeners (e.g. after config/offload metadata changes).
func (r *WorkspaceRegistry) EmitChanged() {
	r.emit()
}

func (r *WorkspaceRegistry) defaultProjectsDir() string {
	r.mu.Lock()
	st := r.store
	r.mu.Unlock()
	if st == nil {
		return ""
	}
	return strings.TrimSpace(st.UIState("").Prefs.DefaultProjectsDir)
}

func (r *WorkspaceRegistry) defaultOffloadRoot() string {
	r.mu.Lock()
	st := r.store
	r.mu.Unlock()
	if st == nil {
		return ""
	}
	return strings.TrimSpace(st.UIState("").Prefs.DefaultOffloadRoot)
}

func (r *WorkspaceRegistry) flushStore() error {
	r.mu.Lock()
	st := r.store
	r.mu.Unlock()
	if st == nil {
		return nil
	}
	return st.Flush()
}

// findByRoot returns the workspace ID whose roots (or discovered single repo) contain canonical root, or "".
func (r *WorkspaceRegistry) findByRoot(root string) string {
	clean := filepath.Clean(strings.TrimSpace(root))
	if clean == "" {
		return ""
	}
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		clean = real
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, w := range r.list {
		for _, wr := range w.roots {
			if filepath.Clean(wr) == clean {
				return w.id
			}
			if real, err := filepath.EvalSymlinks(wr); err == nil && real == clean {
				return w.id
			}
		}
		for _, rp := range w.repos {
			if filepath.Clean(rp) == clean {
				return w.id
			}
			if real, err := filepath.EvalSymlinks(rp); err == nil && real == clean {
				return w.id
			}
		}
	}
	return ""
}

// replaceRoot atomically replaces oldRoot with newRoot on workspace id, re-discovers repos/kind,
// checks for duplicate root sets against other workspaces, and marks workspaces dirty without emitting.
func (r *WorkspaceRegistry) replaceRoot(id, oldRoot, newRoot string) (WorkspaceEntry, error) {
	realNew, err := canonicalDir(newRoot)
	if err != nil {
		return WorkspaceEntry{}, err
	}
	oldClean := filepath.Clean(strings.TrimSpace(oldRoot))

	// Snapshot current roots to compute nextRoots and run discovery outside r.mu.
	r.mu.Lock()
	idx := r.indexLocked(id)
	if idx < 0 {
		r.mu.Unlock()
		return WorkspaceEntry{}, fmt.Errorf("%w: %q", ErrUnknownWorkspace, id)
	}
	origRoots := slices.Clone(r.list[idx].roots)
	r.mu.Unlock()

	pos := slices.IndexFunc(origRoots, func(p string) bool {
		return filepath.Clean(p) == oldClean
	})
	if pos < 0 {
		return WorkspaceEntry{}, fmt.Errorf("root %q not found on workspace %q", oldRoot, id)
	}
	nextRoots := slices.Clone(origRoots)
	nextRoots[pos] = realNew
	repos, kind := r.discover(nextRoots)

	r.mu.Lock()
	idx = r.indexLocked(id)
	if idx < 0 {
		r.mu.Unlock()
		return WorkspaceEntry{}, fmt.Errorf("%w: %q", ErrUnknownWorkspace, id)
	}
	if !slices.Equal(r.list[idx].roots, origRoots) {
		r.mu.Unlock()
		return WorkspaceEntry{}, fmt.Errorf("workspace %q roots changed concurrently", id)
	}
	for _, w := range r.list {
		if w.id != id && sameSet(w.roots, nextRoots) {
			r.mu.Unlock()
			return WorkspaceEntry{}, fmt.Errorf("%w: %s", ErrDuplicateWorkspace, w.id)
		}
	}
	r.list[idx].roots = nextRoots
	r.list[idx].repos = repos
	r.list[idx].kind = kind
	snap := *r.list[idx]
	st := r.store
	r.mu.Unlock()
	if st != nil {
		st.MarkWorkspacesDirty()
	}
	return r.entry(&snap), nil
}

// entry renders a workspace copy, reading each repo's current branch and lightweight Apex config metadata.
func (r *WorkspaceRegistry) entry(w *workspace) WorkspaceEntry {
	repos := make([]WorkspaceRepoInfo, 0, len(w.repos))
	for _, p := range w.repos {
		repos = append(repos, WorkspaceRepoInfo{Path: p, Name: filepath.Base(p), Branch: r.branch(p)})
	}
	e := WorkspaceEntry{ID: w.id, Name: w.name, Roots: slices.Clone(w.roots), Kind: w.kind, Pinned: w.pinned, Repos: repos}
	target := ""
	if len(w.repos) > 0 {
		target = w.repos[0]
	} else if len(w.roots) > 0 {
		target = w.roots[0]
	}
	if target != "" {
		if lay, cfg, cfgPath, err := layout.ForRepoChecked(target); err == nil {
			e.ConfigPath = cfgPath
			e.StateDir = lay.StateDir(target)
			e.Offloaded = lay.Offloaded
			if cfg != nil {
				e.EnvTarget = cfg.Environment.Target
				e.EnvSummary = formatEnvSummary(cfg.Environment)
				if cfg.Environment.Sandbox != nil {
					mode := strings.ToLower(strings.TrimSpace(cfg.Environment.Sandbox.Mode))
					if mode != "" && mode != config.SandboxOff {
						e.SandboxMode = mode
					}
				}
			}
			if fi, serr := os.Stat(e.StateDir); serr == nil && fi.IsDir() {
				e.HasApex = true
			}
		} else {
			if cfgPath == "" {
				cfgPath, _ = config.Find(target)
			}
			e.ConfigPath = cfgPath
			defaultState := filepath.Join(target, layout.Apex.State)
			if fi, serr := os.Stat(defaultState); serr == nil && fi.IsDir() {
				e.StateDir = defaultState
				e.HasApex = true
			}
		}
	}
	return e
}

// discover finds the repos in roots: a root inside git contributes its top level; any other root contributes its
// immediate, non-hidden subdirectories that are repo roots.
func (r *WorkspaceRegistry) discover(roots []string) ([]string, WorkspaceKind) {
	var repos []string
	inGit := 0
	addRepo := func(p string) {
		if !slices.Contains(repos, p) {
			repos = append(repos, p)
		}
	}
	for _, root := range roots {
		if top, ok := r.toplevel(root); ok {
			inGit++
			addRepo(top)
			continue
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			child := filepath.Join(root, e.Name())
			if _, err := os.Stat(filepath.Join(child, ".git")); err == nil {
				addRepo(child)
			}
		}
	}
	switch {
	case len(repos) == 1 && inGit == len(roots):
		return repos, KindSingleRepo
	case len(repos) >= 2:
		return repos, KindMultiRepo
	default:
		return repos, KindDirectory
	}
}

// cleanRoots makes roots absolute-checked, symlink-free, de-duplicated existing directories.
func cleanRoots(in []string) ([]string, error) {
	var out []string
	for _, raw := range in {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if !filepath.IsAbs(p) {
			return nil, fmt.Errorf("root %q is not an absolute path", p)
		}
		real, err := canonicalDir(p)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, real) {
			out = append(out, real)
		}
	}
	if len(out) == 0 {
		return nil, ErrNoRoots
	}
	return out, nil
}

// cleanPersistedRoots canonicalizes existing roots and keeps cleaned absolute paths for temporarily missing roots so a
// saved workspace and its threads are not dropped if a directory was moved or unmounted while the app was closed.
func cleanPersistedRoots(in []string) []string {
	var out []string
	for _, raw := range in {
		p := strings.TrimSpace(raw)
		if p == "" || !filepath.IsAbs(p) {
			continue
		}
		resolved, err := canonicalDir(p)
		if err != nil {
			resolved = filepath.Clean(p)
		}
		if isFilesystemRoot(resolved) {
			continue
		}
		if !slices.Contains(out, resolved) {
			out = append(out, resolved)
		}
	}
	return out
}

// isFilesystemRoot reports whether p is a filesystem root (e.g. "/" on Unix or "C:\" on Windows).
func isFilesystemRoot(p string) bool {
	clean := filepath.Clean(strings.TrimSpace(p))
	return clean != "" && clean == filepath.Dir(clean)
}

// canonicalDir is p cleaned and with symlinks resolved; it must be an existing directory.
func canonicalDir(p string) (string, error) {
	real, err := filepath.EvalSymlinks(filepath.Clean(p))
	if err != nil {
		return "", fmt.Errorf("%s is not a directory: %w", p, err)
	}
	if fi, err := os.Stat(real); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%s is not a directory", p)
	}
	return real, nil
}

// withinRoots resolves a thread cwd against a workspace: empty is the first root; anything else must be an
// absolute directory equal to or below one of the roots once symlinks are resolved.
func withinRoots(cwd string, roots []string) (string, error) {
	if len(roots) == 0 {
		return "", ErrNoRoots
	}
	if strings.TrimSpace(cwd) == "" {
		return canonicalDir(roots[0])
	}
	if !filepath.IsAbs(cwd) {
		return "", fmt.Errorf("cwd %q is not an absolute path", cwd)
	}
	real, err := canonicalDir(cwd)
	if err != nil {
		return "", err
	}
	for _, root := range roots {
		rel, err := filepath.Rel(root, real)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return real, nil
		}
	}
	return "", fmt.Errorf("%w: %s", ErrCwdOutsideWorkspace, cwd)
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, x := range a {
		if !slices.Contains(b, x) {
			return false
		}
	}
	return true
}

// formatEnvSummary builds a concise human-readable environment label (e.g. "wsl (Ubuntu-24.04)",
// "tart (dev-vm)", "vm (dev@10.0.0.5)"). Returns "" for local/unset targets.
func formatEnvSummary(env config.EnvironmentConfig) string {
	target := strings.ToLower(strings.TrimSpace(env.Target))
	if target == "" || target == config.EnvLocal {
		return ""
	}
	switch target {
	case config.EnvWSL:
		if d := strings.TrimSpace(env.Distro); d != "" {
			return fmt.Sprintf("wsl (%s)", d)
		}
		return config.EnvWSL
	case config.EnvTart:
		if vm := strings.TrimSpace(env.VMName); vm != "" {
			return fmt.Sprintf("tart (%s)", vm)
		}
		return config.EnvTart
	case config.EnvVM, config.EnvRemote:
		host := strings.TrimSpace(env.Host)
		user := strings.TrimSpace(env.User)
		if user != "" && host != "" {
			return fmt.Sprintf("%s (%s@%s)", target, user, host)
		}
		if host != "" {
			return fmt.Sprintf("%s (%s)", target, host)
		}
		return target
	default:
		return target
	}
}

// gitToplevel is the top level of the git checkout containing dir, symlinks resolved.
func gitToplevel(dir string) (string, bool) {
	cmd := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	top := filepath.FromSlash(strings.TrimSpace(string(out)))
	if real, err := filepath.EvalSymlinks(top); err == nil {
		top = real
	}
	return top, top != ""
}
