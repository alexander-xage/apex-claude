package shell

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"apex/internal/layout"
	"apex/internal/worker"
)

// WorkerInfo is a worker's manifest with its derived worktree path and, unless removed, what git says about it now.
// WorktreeState is ok, missing, drift, branch, or "" for a removed worker. LiveError is set when git could not be
// asked, so one broken worktree never fails a whole list.
type WorkerInfo struct {
	ID            string   `json:"id"`
	Slug          string   `json:"slug"`
	State         string   `json:"state"`
	Branch        string   `json:"branch"`
	Base          string   `json:"base"`
	BaseSHA       string   `json:"baseSha"`
	Skills        []string `json:"skills"`
	Item          string   `json:"item,omitempty"`
	Created       string   `json:"created"`
	Merged        string   `json:"merged,omitempty"`
	MergedSHA     string   `json:"mergedSha,omitempty"`
	Removed       string   `json:"removed,omitempty"`
	External      bool     `json:"external"`
	WorktreePath  string   `json:"worktreePath"`
	WorktreeState string   `json:"worktreeState"`
	Head          string   `json:"head"`
	Dirty         int      `json:"dirty"`
	Ahead         int      `json:"ahead"`
	Behind        int      `json:"behind"`
	LiveError     string   `json:"liveError,omitempty"`
}

// WorkerCounts counts workers by state, as the `apex worker list` footer does.
type WorkerCounts struct {
	Active  int `json:"active"`
	Merged  int `json:"merged"`
	Removed int `json:"removed"`
}

// WorkerList is the workers in the asked states, by id. Enabled is false, and Workers empty, in a mono-harness repo
// (no .apex/workers/) or outside git.
type WorkerList struct {
	Root    string       `json:"root"`
	Enabled bool         `json:"enabled"`
	Workers []WorkerInfo `json:"workers"`
	Counts  WorkerCounts `json:"counts"`
}

// SpawnWorkerRequest makes a worker worktree. Base empty is the main checkout's current branch; Item is an item id or
// agent/id.
type SpawnWorkerRequest struct {
	RepoPath string   `json:"repoPath"`
	Slug     string   `json:"slug"`
	Base     string   `json:"base,omitempty"`
	Skills   []string `json:"skills,omitempty"`
	Item     string   `json:"item,omitempty"`
}

// MergeWorkerRequest merges a worker into its base. Message is required, in Conventional Commits form, when git.md's
// message format says so; otherwise empty means apex's default merge message.
type MergeWorkerRequest struct {
	RepoPath string `json:"repoPath"`
	ID       string `json:"id"`
	Message  string `json:"message,omitempty"`
}

// MergeResult is a merge's outcome. A conflict is not an error: the merge was aborted, the worker is untouched and
// ConflictFiles lists the conflicting paths. Policy is git.md's, for the UI's notice.
type MergeResult struct {
	Merged        bool        `json:"merged"`
	Worker        *WorkerInfo `json:"worker,omitempty"`
	MergedSHA     string      `json:"mergedSha,omitempty"`
	Conflict      bool        `json:"conflict"`
	ConflictFiles []string    `json:"conflictFiles"`
	Policy        GitPolicy   `json:"policy"`
}

// RemoveWorkerRequest drops a worker's worktree and branch. Force drops unmerged or uncommitted work; Purge also
// deletes an adopted worker's worktree and branch instead of only untracking it.
type RemoveWorkerRequest struct {
	RepoPath string `json:"repoPath"`
	ID       string `json:"id"`
	Force    bool   `json:"force"`
	Purge    bool   `json:"purge"`
}

// PruneResult lists the merged workers prune removed and those it skipped for holding unmerged work.
type PruneResult struct {
	Removed []string `json:"removed"`
	Skipped []string `json:"skipped"`
}

// workers validates repoPath and returns its worker manager, refusing outside git and in a mono-harness repo before
// the manager can create .apex/workers/.
func (s *ApexService) workers(repoPath string) (apexRepo, *worker.Manager, error) {
	r, err := s.resolve(repoPath)
	if err != nil {
		return r, nil, err
	}
	if !r.isGit {
		return r, nil, apexErr(CodeNotGit, "%s is not inside a git repository", r.dir)
	}
	if !layout.WorkersEnabled(r.root) {
		return r, nil, apexErr(CodeWorkersDisabled, "worker tracking is not enabled in %s (no %s)", r.root,
			layout.Workers(r.root))
	}
	return r, worker.New(r.root), nil
}

func parseWorkerID(id string) (int, error) {
	n, err := worker.ParseID(strings.TrimSpace(id))
	return n, coded(err)
}

func workerInfo(m *worker.Manager, mf worker.Manifest) WorkerInfo {
	wi := WorkerInfo{ID: mf.ID, Slug: mf.Slug, State: mf.State, Branch: mf.Branch, Base: mf.Base, BaseSHA: mf.BaseSHA,
		Skills: mf.Skills, Item: mf.Item, Created: mf.Created, Merged: mf.Merged, MergedSHA: mf.MergedSHA,
		Removed: mf.Removed, External: mf.External, WorktreePath: m.WorktreePath(mf)}
	if wi.Skills == nil {
		wi.Skills = []string{}
	}
	if mf.State == worker.StateRemoved {
		return wi
	}
	lv, err := m.Live(mf)
	if err != nil {
		wi.LiveError = err.Error()
	}
	wi.WorktreeState, wi.Head, wi.Dirty, wi.Ahead, wi.Behind = lv.Worktree, lv.Head, lv.Dirty, lv.Ahead, lv.Behind
	return wi
}

// ListWorkers lists the workers in states (active, merged, removed or all; empty is active and merged, the CLI's
// default) with their live git state.
func (s *ApexService) ListWorkers(repoPath string, states []string) (WorkerList, error) {
	show, err := parseStates(states)
	if err != nil {
		return WorkerList{}, err
	}
	r, m, err := s.workers(repoPath)
	var ae *ApexError
	if errors.As(err, &ae) && (ae.Code == CodeWorkersDisabled || ae.Code == CodeNotGit) {
		return WorkerList{Root: r.root, Workers: []WorkerInfo{}}, nil
	}
	if err != nil {
		return WorkerList{}, err
	}
	all, err := m.List()
	if err != nil {
		return WorkerList{}, coded(err)
	}
	out := WorkerList{Root: r.root, Enabled: true, Workers: []WorkerInfo{}}
	for _, mf := range all {
		switch mf.State {
		case worker.StateActive:
			out.Counts.Active++
		case worker.StateMerged:
			out.Counts.Merged++
		case worker.StateRemoved:
			out.Counts.Removed++
		}
		if slices.Contains(show, mf.State) {
			out.Workers = append(out.Workers, workerInfo(m, mf))
		}
	}
	return out, nil
}

func parseStates(states []string) ([]string, error) {
	if len(states) == 0 {
		return []string{worker.StateActive, worker.StateMerged}, nil
	}
	var show []string
	for _, st := range states {
		switch st = strings.TrimSpace(st); {
		case st == "all":
			show = append(show, worker.States...)
		case slices.Contains(worker.States, st):
			show = append(show, st)
		default:
			return nil, apexErr(CodeUsage, "unknown worker state %q", st)
		}
	}
	return show, nil
}

// GetWorker reads one worker with its live git state.
func (s *ApexService) GetWorker(repoPath, id string) (WorkerInfo, error) {
	n, err := parseWorkerID(id)
	if err != nil {
		return WorkerInfo{}, err
	}
	_, m, err := s.workers(repoPath)
	if err != nil {
		return WorkerInfo{}, err
	}
	mf, err := m.Get(n)
	if err != nil {
		return WorkerInfo{}, coded(err)
	}
	return workerInfo(m, mf), nil
}

// SpawnWorker makes a new worker worktree on branch apex/<id>-<slug> under .apex/workers/.
func (s *ApexService) SpawnWorker(req SpawnWorkerRequest) (WorkerInfo, error) {
	if err := worker.CheckSlug(req.Slug); err != nil {
		return WorkerInfo{}, coded(err)
	}
	if err := worker.CheckItem(req.Item); err != nil {
		return WorkerInfo{}, coded(err)
	}
	skillList := []string{}
	for _, sk := range req.Skills {
		parsed, err := worker.ParseSkills(sk)
		if err != nil {
			return WorkerInfo{}, coded(err)
		}
		if len(parsed) != 1 {
			return WorkerInfo{}, apexErr(CodeUsage, "skill must be one name, got %q", sk)
		}
		skillList = append(skillList, parsed[0])
	}
	if strings.ContainsFunc(req.Base, unicode.IsControl) {
		return WorkerInfo{}, apexErr(CodeUsage, "base must be one line, got %q", req.Base)
	}
	r, m, err := s.workers(req.RepoPath)
	if err != nil {
		return WorkerInfo{}, err
	}
	var mf worker.Manifest
	if err := s.mutate(r, ScopeWorkers, func() (err error) {
		mf, err = m.Spawn(r.root, req.Slug, strings.TrimSpace(req.Base), skillList, req.Item)
		return err
	}); err != nil {
		return WorkerInfo{}, err
	}
	return workerInfo(m, mf), nil
}

// conventionalRe is a Conventional Commits subject: type(scope)!: summary.
var conventionalRe = regexp.MustCompile(`^[a-z]+(\([^()\s][^()]*\))?!?: \S`)

// checkMergeMessage applies git.md's message format to a merge message.
func checkMergeMessage(msg string, policy GitPolicy) (string, error) {
	msg = strings.TrimSpace(msg)
	if strings.ContainsRune(msg, 0) {
		return "", apexErr(CodeUsage, "merge message contains a NUL byte")
	}
	if !policy.Conventional {
		return msg, nil
	}
	subject, _, _ := strings.Cut(msg, "\n")
	if msg == "" || !conventionalRe.MatchString(subject) {
		return "", apexErr(CodePolicy, "%s requires a Conventional Commits merge message (type(scope): summary), got %q",
			policy.Path, subject)
	}
	return msg, nil
}

// MergeWorker merges a clean worker with commits into its base, in the checkout that has the base checked out,
// following git.md's message format. A conflict aborts the merge and comes back as a result, not an error.
func (s *ApexService) MergeWorker(req MergeWorkerRequest) (MergeResult, error) {
	n, err := parseWorkerID(req.ID)
	if err != nil {
		return MergeResult{}, err
	}
	r, m, err := s.workers(req.RepoPath)
	if err != nil {
		return MergeResult{}, err
	}
	lay, _, _, err := layout.ForRepoChecked(r.root)
	if err != nil {
		return MergeResult{}, coded(err)
	}
	policy := readGitPolicy(lay.Shared(r.root, "git.md"))
	msg, err := checkMergeMessage(req.Message, policy)
	if err != nil {
		return MergeResult{}, err
	}
	res := MergeResult{ConflictFiles: []string{}, Policy: policy}
	var mf worker.Manifest
	err = s.mutate(r, ScopeWorkers, func() (err error) { mf, err = m.Merge(n, msg); return err })
	var ce *worker.ConflictError
	if errors.As(err, &ce) {
		res.Conflict = true
		if ce.Files != nil {
			res.ConflictFiles = ce.Files
		}
		return res, nil
	}
	if err != nil {
		return MergeResult{}, err
	}
	wi := workerInfo(m, mf)
	res.Merged, res.Worker, res.MergedSHA = true, &wi, mf.MergedSHA
	return res, nil
}

// RemoveWorker drops a worker's worktree and branch.
func (s *ApexService) RemoveWorker(req RemoveWorkerRequest) (WorkerInfo, error) {
	n, err := parseWorkerID(req.ID)
	if err != nil {
		return WorkerInfo{}, err
	}
	r, m, err := s.workers(req.RepoPath)
	if err != nil {
		return WorkerInfo{}, err
	}
	var mf worker.Manifest
	if err := s.mutate(r, ScopeWorkers, func() (err error) {
		mf, err = m.Remove(n, req.Force, req.Purge)
		return err
	}); err != nil {
		return WorkerInfo{}, err
	}
	return workerInfo(m, mf), nil
}

// PruneWorkers removes every merged worker that holds nothing unmerged.
func (s *ApexService) PruneWorkers(repoPath string) (PruneResult, error) {
	r, m, err := s.workers(repoPath)
	if err != nil {
		return PruneResult{}, err
	}
	res := PruneResult{Removed: []string{}, Skipped: []string{}}
	err = s.mutate(r, ScopeWorkers, func() error {
		removed, skipped, err := m.Prune()
		for _, mf := range removed {
			res.Removed = append(res.Removed, mf.ID)
		}
		for _, mf := range skipped {
			res.Skipped = append(res.Skipped, mf.ID)
		}
		return err
	})
	var ae *ApexError
	if errors.As(err, &ae) && len(res.Removed) > 0 {
		// A partial prune changed state; say so before reporting the failure.
		s.watch.refresh(r.root)
		s.emit(r.root, ScopeWorkers)
		return PruneResult{}, &ApexError{Code: ae.Code, Err: fmt.Errorf("%w (removed %s before failing)", ae.Err,
			strings.Join(res.Removed, ", "))}
	}
	if err != nil {
		return PruneResult{}, err
	}
	return res, nil
}

// worktreeExists reports whether p is an existing directory.
func worktreeExists(p string) bool {
	if p == "" {
		return false
	}
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
