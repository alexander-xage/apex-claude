package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"apex/internal/ledger"
	"apex/internal/worker"
)

// apexRec records EventApexChanged.
type apexRec struct {
	mu  sync.Mutex
	evs []ApexChangedEvent
}

func (r *apexRec) Emit(event string, data any) {
	if event != EventApexChanged {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.evs = append(r.evs, data.(ApexChangedEvent))
}

func (r *apexRec) all() []ApexChangedEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.evs)
}

// waitEvent waits for an event matching ev, after the first skip events.
func (r *apexRec) waitEvent(t *testing.T, skip int, ev ApexChangedEvent) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		evs := r.all()
		if len(evs) > skip && slices.Contains(evs[skip:], ev) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no %+v after event %d; got %+v", ev, skip, r.all())
}

// isolateGit keeps the developer's git config (signing, hooks, identity) and skill dirs out of the tests. The apex
// CLI the tests run inherits it too.
func isolateGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "Apex Test")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "apex@example.invalid")
	}
	empty := t.TempDir()
	for _, k := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "GEMINI_CONFIG_DIR"} {
		t.Setenv(k, empty)
	}
	t.Setenv("APEX_SKILLS_DIR", "")
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeT(t *testing.T, path, content string) {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const orchSkill = `---
name: orch
description: Test Orchestrator.
kind: orchestrator
---

# Orch
`

const helperSkill = `---
name: helper
description: Writes Go helpers for the test suite.
kind: worker-skill
tier: standard
tags: go, testing
---

# Helper

Body text.
`

const conventionalGitMD = `# Git conventions

| Convention | This repo |
|---|---|
| Commit | on the operator's approval |
| Worker merge | after verification |
| Message format | Conventional Commits |
| Ticket prefix | {{e.g. ENG-123 in the subject, or none}} |
`

const tiersMD = `# Capability tiers

## Capability tiers

| Tier | Effort | For | Claude Code |
|---|---|---|---|
| ` + "`fast`" + ` | low | search | haiku |
| ` + "`deep`" + ` | high | design \| judging | opus |
`

// newApexRepo makes a committed git repo on main with an orch Agent and a helper worker skill; workers enables
// multi-harness worker tracking (.apex/workers/).
func newApexRepo(t *testing.T, parent string, workers bool) string {
	t.Helper()
	root := filepath.Join(parent, "repo")
	gitRepoAt(t, root)
	writeT(t, filepath.Join(root, ".agents", "skills", "orch", "SKILL.md"), orchSkill)
	writeT(t, filepath.Join(root, ".agents", "skills", "helper", "SKILL.md"), helperSkill)
	writeT(t, filepath.Join(root, "README.md"), "base\n")
	gitT(t, root, "add", "-A")
	gitT(t, root, "commit", "-q", "-m", "init")
	if workers {
		mkdir(t, filepath.Join(root, ".apex", "workers"))
	}
	return root
}

func newApexSvc(t *testing.T, roots ...string) (*ApexService, *apexRec) {
	t.Helper()
	reg := NewWorkspaceRegistry(&apexRec{})
	for _, r := range roots {
		if _, err := reg.Add(AddWorkspaceRequest{Roots: []string{r}}); err != nil {
			t.Fatal(err)
		}
	}
	rec := &apexRec{}
	s := newApexService(rec, reg, 20*time.Millisecond)
	t.Cleanup(func() { s.ServiceShutdown() })
	return s, rec
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	var ae *ApexError
	if !errors.As(err, &ae) || ae.Code != code || !strings.HasPrefix(err.Error(), "["+code+"] ") {
		t.Fatalf("err = %v, want code %s", err, code)
	}
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// buildApexCLI builds the real apex binary from the root module, without the workspace, as its users get it.
func buildApexCLI(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not on PATH")
	}
	bin := filepath.Join(t.TempDir(), "apex")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	modRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/apex")
	cmd.Dir = modRoot
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build apex: %v\n%s", err, out)
	}
	return bin
}

func runCLI(t *testing.T, bin, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			t.Fatalf("apex %v: %v\n%s", args, err, ee.Stderr)
		}
		t.Fatalf("apex %v: %v", args, err)
	}
	return string(out)
}

// cliWorker is one entry of `apex worker list --json`.
type cliWorker struct {
	ID        string   `json:"id"`
	Slug      string   `json:"slug"`
	State     string   `json:"state"`
	Branch    string   `json:"branch"`
	Base      string   `json:"base"`
	BaseSHA   string   `json:"base_sha"`
	Skills    []string `json:"skills"`
	Item      string   `json:"item"`
	Created   string   `json:"created"`
	Merged    string   `json:"merged"`
	MergedSHA string   `json:"merged_sha"`
	Removed   string   `json:"removed"`
	External  bool     `json:"external"`
	Worktree  string   `json:"worktree"`
	Live      *struct {
		Worktree string `json:"worktree"`
		Head     string `json:"head"`
		Dirty    int    `json:"dirty"`
		Ahead    int    `json:"ahead"`
		Behind   int    `json:"behind"`
	} `json:"live"`
}

func sameWorker(t *testing.T, c cliWorker, w WorkerInfo) {
	t.Helper()
	ok := c.ID == w.ID && c.Slug == w.Slug && c.State == w.State && c.Branch == w.Branch && c.Base == w.Base &&
		c.BaseSHA == w.BaseSHA && slices.Equal(c.Skills, w.Skills) && c.Item == w.Item && c.Created == w.Created &&
		c.Merged == w.Merged && c.MergedSHA == w.MergedSHA && c.Removed == w.Removed && c.External == w.External &&
		c.Worktree == w.WorktreePath
	if c.Live == nil {
		ok = ok && w.WorktreeState == "" && w.Head == "" && w.Dirty == 0 && w.Ahead == 0 && w.Behind == 0
	} else {
		ok = ok && c.Live.Worktree == w.WorktreeState && c.Live.Head == w.Head && c.Live.Dirty == w.Dirty &&
			c.Live.Ahead == w.Ahead && c.Live.Behind == w.Behind
	}
	if !ok {
		t.Fatalf("CLI worker %+v (live %+v)\n!= ApexService %+v", c, c.Live, w)
	}
}

// assertCLIParity checks that the real apex CLI, run in root, reports exactly the ledger and workers ApexService
// does.
func assertCLIParity(t *testing.T, bin string, s *ApexService, root, agent string) {
	t.Helper()
	ll := must[LedgerList](t)(s.ListLedgerItems(root, agent))
	var want strings.Builder
	for _, it := range ll.Items {
		fmt.Fprintf(&want, "%03d  %-11s  %-8s  %s\n", it.ID, it.Status, it.Kind, it.Title)
	}
	fmt.Fprintf(&want, "%d open, %d in-progress, %d closed\n", ll.Counts.Open, ll.Counts.InProgress, ll.Counts.Closed)
	if got := runCLI(t, bin, root, "list", "--status", "all", "--agent", agent); got != want.String() {
		t.Fatalf("apex list:\n%s\nApexService:\n%s", got, want.String())
	}

	wl := must[WorkerList](t)(s.ListWorkers(root, []string{"all"}))
	var cli []cliWorker
	if err := json.Unmarshal([]byte(runCLI(t, bin, root, "worker", "list", "--state", "all", "--json")), &cli); err != nil {
		t.Fatal(err)
	}
	if len(cli) != len(wl.Workers) {
		t.Fatalf("apex worker list has %d workers, ApexService %d", len(cli), len(wl.Workers))
	}
	for i := range cli {
		sameWorker(t, cli[i], wl.Workers[i])
		var one cliWorker
		if err := json.Unmarshal([]byte(runCLI(t, bin, root, "worker", "status", cli[i].ID, "--json")), &one); err != nil {
			t.Fatal(err)
		}
		sameWorker(t, one, must[WorkerInfo](t)(s.GetWorker(root, cli[i].ID)))
	}
	lines := strings.Split(strings.TrimSpace(runCLI(t, bin, root, "worker", "list", "--state", "all")), "\n")
	footer := fmt.Sprintf("%d active, %d merged, %d removed", wl.Counts.Active, wl.Counts.Merged, wl.Counts.Removed)
	if lines[len(lines)-1] != footer {
		t.Fatalf("apex worker list footer %q, ApexService %q", lines[len(lines)-1], footer)
	}
}

// TestApexExitGateMatchesCLI is CP4's exit gate: create a ledger item, spawn a worker worktree, commit in it, view
// its diff and merge it back, all through ApexService, and the real apex CLI reports the identical state throughout.
func TestApexExitGateMatchesCLI(t *testing.T) {
	bin := buildApexCLI(t)
	isolateGit(t)
	root := newApexRepo(t, realTemp(t), true)
	writeT(t, filepath.Join(root, ".apex", "git.md"), conventionalGitMD)
	s, rec := newApexSvc(t, root)

	ov := must[RepoOverview](t)(s.GetRepoOverview(root))
	if ov.Root != root || !ov.IsGit || !ov.HasApex || !ov.WorkersEnabled || ov.Layout != "apex" || ov.Branch != "main" ||
		!ov.GitPolicy.Conventional || ov.GitPolicy.WorkerMerge != MergeAfterVerification || len(ov.Agents) != 1 ||
		ov.Agents[0].Agent != "orch" || ov.Agents[0].Error != "" {
		t.Fatalf("overview = %+v", ov)
	}

	item := must[LedgerItemDetail](t)(s.AddLedgerItem(root, "orch", "task", "  Add a greeting "))
	if item.ID != 1 || item.Title != "Add a greeting" || item.Status != ledger.StatusOpen || item.Agent != "orch" ||
		item.Path != filepath.Join(root, ".apex", "ledger", "orch", "001.md") || !strings.Contains(item.Body, "## Goal") {
		t.Fatalf("added = %+v", item)
	}
	if it := must[LedgerItemDetail](t)(s.StartLedgerItem(root, "orch", 1)); it.Status != ledger.StatusInProgress {
		t.Fatalf("started = %+v", it)
	}

	w := must[WorkerInfo](t)(s.SpawnWorker(SpawnWorkerRequest{RepoPath: root, Slug: "greet", Skills: []string{"helper"},
		Item: "orch/001"}))
	if w.ID != "001" || w.Branch != "apex/001-greet" || w.Base != "main" || w.State != worker.StateActive ||
		w.WorktreeState != "ok" || w.Ahead != 0 || !slices.Equal(w.Skills, []string{"helper"}) || w.Item != "orch/001" ||
		w.WorktreePath != filepath.Join(root, ".apex", "workers", "001") {
		t.Fatalf("spawned = %+v", w)
	}
	assertCLIParity(t, bin, s, root, "orch")

	writeT(t, filepath.Join(w.WorktreePath, "greet.txt"), "hello\n")
	gitT(t, w.WorktreePath, "add", "greet.txt")
	gitT(t, w.WorktreePath, "commit", "-q", "-m", "feat: greet")
	writeT(t, filepath.Join(w.WorktreePath, "notes.tmp"), "scratch\n")

	d := must[WorkerDiff](t)(s.GetWorkerDiff(root, "1"))
	if d.From != w.BaseSHA || d.To != gitT(t, w.WorktreePath, "rev-parse", "HEAD") || d.Truncated || d.FilesTruncated ||
		len(d.Files) != 1 || d.Files[0] != (DiffFile{Path: "greet.txt", Status: "A", Additions: 1}) ||
		!strings.Contains(d.Diff, "+hello\n") || d.DiffBytes != len(d.Diff) || d.Worker.Ahead != 1 || d.Worker.Dirty != 1 ||
		len(d.WorkingTree.Files) != 1 || d.WorkingTree.Files[0] != (WorkTreeFile{Path: "notes.tmp", Status: "??"}) {
		t.Fatalf("diff = %+v", d)
	}
	assertCLIParity(t, bin, s, root, "orch")

	_, err := s.MergeWorker(MergeWorkerRequest{RepoPath: root, ID: "1", Message: "feat(greet): add a greeting"})
	wantCode(t, err, CodeTransition) // dirty worktree
	if err := os.Remove(filepath.Join(w.WorktreePath, "notes.tmp")); err != nil {
		t.Fatal(err)
	}
	_, err = s.MergeWorker(MergeWorkerRequest{RepoPath: root, ID: "1"})
	wantCode(t, err, CodePolicy) // git.md asks for Conventional Commits
	_, err = s.MergeWorker(MergeWorkerRequest{RepoPath: root, ID: "1", Message: "Merge the greeting"})
	wantCode(t, err, CodePolicy)

	res := must[MergeResult](t)(s.MergeWorker(MergeWorkerRequest{RepoPath: root, ID: "001",
		Message: "feat(greet): add a greeting"}))
	if !res.Merged || res.Conflict || len(res.ConflictFiles) != 0 || res.Worker == nil ||
		res.Worker.State != worker.StateMerged || res.MergedSHA != gitT(t, root, "rev-parse", "HEAD") ||
		!res.Policy.Conventional {
		t.Fatalf("merge = %+v", res)
	}
	if got := gitT(t, root, "log", "-1", "--format=%s"); got != "feat(greet): add a greeting" {
		t.Fatalf("merge subject = %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "greet.txt")); err != nil {
		t.Fatalf("merge did not land: %v", err)
	}
	md := must[WorkerDiff](t)(s.GetWorkerDiff(root, "1"))
	if md.To != res.MergedSHA || md.From != d.From || len(md.Files) != 1 || md.Files[0].Path != "greet.txt" {
		t.Fatalf("merged diff = %+v", md)
	}

	must[LedgerItemDetail](t)(s.CloseLedgerItem(root, "orch", 1, "done: merged worker 001"))
	must[LedgerItemDetail](t)(s.AddLedgerItem(root, "orch", "followup", "Polish the greeting"))
	assertCLIParity(t, bin, s, root, "orch")

	pr := must[PruneResult](t)(s.PruneWorkers(root))
	if !slices.Equal(pr.Removed, []string{"001"}) || len(pr.Skipped) != 0 {
		t.Fatalf("prune = %+v", pr)
	}
	assertCLIParity(t, bin, s, root, "orch")

	// The diff of a merged-then-pruned worker is gone with it.
	_, err = s.GetWorkerDiff(root, "1")
	wantCode(t, err, CodeTransition)

	evs := rec.all()
	for _, ev := range []ApexChangedEvent{{root, ScopeLedger}, {root, ScopeWorkers}} {
		if !slices.Contains(evs, ev) {
			t.Fatalf("no %+v in %+v", ev, evs)
		}
	}
	for _, ev := range evs {
		if ev.RepoPath != root {
			t.Fatalf("event for %q, want %q", ev.RepoPath, root)
		}
	}
}

func TestApexRepoPathValidation(t *testing.T) {
	isolateGit(t)
	parent := realTemp(t)
	root := newApexRepo(t, parent, false)
	other := filepath.Join(parent, "other")
	gitRepoAt(t, other)
	mkdir(t, filepath.Join(root, "sub", "deeper"))
	if err := os.Symlink(other, filepath.Join(root, "escape")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	alias := filepath.Join(parent, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	s, _ := newApexSvc(t, alias) // registered through a symlink: its root is stored canonical

	for _, p := range []string{root, filepath.Join(root, "sub", "deeper"), filepath.Join(alias, "sub"), alias + "/sub/.."} {
		ov, err := s.GetRepoOverview(p)
		if err != nil || ov.Root != root {
			t.Fatalf("GetRepoOverview(%q) = %+v, %v", p, ov.Root, err)
		}
	}
	for p, code := range map[string]string{
		other:                                    CodeOutsideWorkspace,
		root + "/../other":                       CodeOutsideWorkspace,
		root + "/sub/../../other":                CodeOutsideWorkspace,
		filepath.Join(root, "escape"):            CodeOutsideWorkspace,
		filepath.Join(root, "escape", "x", ".."): CodeOutsideWorkspace,
		parent:                                   CodeOutsideWorkspace,
		"repo":                                   CodeUsage,
		"":                                       CodeUsage,
		"   ":                                    CodeUsage,
		filepath.Join(root, "missing"):           CodeNotFound,
	} {
		_, err := s.GetRepoOverview(p)
		wantCode(t, err, code)
		_, err = s.ListLedgerItems(p, "orch")
		wantCode(t, err, code)
		_, err = s.ListWorkers(p, nil)
		wantCode(t, err, code)
		_, err = s.ListSkills(p, "", 0)
		wantCode(t, err, code)
		_, err = s.WatchRepo(p)
		wantCode(t, err, code)
		wantCode(t, s.UnwatchRepo(p), code)
	}

	// A linked worktree registered as its own workspace resolves to its main checkout, as the CLI does.
	wt := filepath.Join(parent, "linked")
	gitT(t, root, "worktree", "add", "-q", "-b", "side", wt)
	s2, _ := newApexSvc(t, wt)
	if ov := must[RepoOverview](t)(s2.GetRepoOverview(wt)); ov.Root != root {
		t.Fatalf("linked worktree root = %q, want %q", ov.Root, root)
	}
}

// TestApexMonoHarness: with no .apex/workers/, worker verbs report cleanly and nothing ever creates it.
func TestApexMonoHarness(t *testing.T) {
	isolateGit(t)
	root := newApexRepo(t, realTemp(t), false)
	s, _ := newApexSvc(t, root)
	workers := filepath.Join(root, ".apex", "workers")
	absent := func(after string) {
		t.Helper()
		if _, err := os.Stat(workers); !os.IsNotExist(err) {
			t.Fatalf("%s created %s (err %v)", after, workers, err)
		}
	}

	ov := must[RepoOverview](t)(s.GetRepoOverview(root))
	if ov.WorkersEnabled || !ov.IsGit || ov.HasApex || ov.GitPolicy.Exists || ov.GitPolicy.WorkerMerge != MergeOnRequest {
		t.Fatalf("overview = %+v", ov)
	}
	absent("GetRepoOverview")
	wl := must[WorkerList](t)(s.ListWorkers(root, nil))
	if wl.Enabled || len(wl.Workers) != 0 || wl.Root != root {
		t.Fatalf("list = %+v", wl)
	}
	absent("ListWorkers")
	if _, err := s.WatchRepo(root); err != nil {
		t.Fatal(err)
	}

	checks := []struct {
		name string
		call func() error
	}{
		{"GetWorker", func() error { _, err := s.GetWorker(root, "1"); return err }},
		{"SpawnWorker", func() error { _, err := s.SpawnWorker(SpawnWorkerRequest{RepoPath: root, Slug: "x"}); return err }},
		{"GetWorkerDiff", func() error { _, err := s.GetWorkerDiff(root, "1"); return err }},
		{"MergeWorker", func() error { _, err := s.MergeWorker(MergeWorkerRequest{RepoPath: root, ID: "1"}); return err }},
		{"RemoveWorker", func() error {
			_, err := s.RemoveWorker(RemoveWorkerRequest{RepoPath: root, ID: "1", Force: true, Purge: true})
			return err
		}},
		{"PruneWorkers", func() error { _, err := s.PruneWorkers(root); return err }},
	}
	for _, c := range checks {
		wantCode(t, c.call(), CodeWorkersDisabled)
		absent(c.name)
	}

	// The ledger works the same in a mono-harness repo.
	must[LedgerItemDetail](t)(s.AddLedgerItem(root, "orch", "task", "Mono item"))
	time.Sleep(100 * time.Millisecond) // a few watcher polls
	absent("the watcher")
	if !must[RepoOverview](t)(s.GetRepoOverview(root)).HasApex {
		t.Fatal("HasApex is false after the first ledger item")
	}
}

// TestApexNonGitWorkspace: a plain directory still has a ledger, but no workers.
func TestApexNonGitWorkspace(t *testing.T) {
	isolateGit(t)
	dir := filepath.Join(realTemp(t), "plain")
	writeT(t, filepath.Join(dir, ".agents", "skills", "orch", "SKILL.md"), orchSkill)
	mkdir(t, filepath.Join(dir, ".apex", "workers"))
	s, _ := newApexSvc(t, dir)
	ov := must[RepoOverview](t)(s.GetRepoOverview(dir))
	if ov.IsGit || ov.WorkersEnabled || ov.Root != dir || ov.Branch != "" {
		t.Fatalf("overview = %+v", ov)
	}
	if wl := must[WorkerList](t)(s.ListWorkers(dir, nil)); wl.Enabled {
		t.Fatalf("list = %+v", wl)
	}
	_, err := s.SpawnWorker(SpawnWorkerRequest{RepoPath: dir, Slug: "x"})
	wantCode(t, err, CodeNotGit)
	if it := must[LedgerItemDetail](t)(s.AddLedgerItem(dir, "orch", "task", "Plain item")); it.ID != 1 {
		t.Fatalf("added = %+v", it)
	}
}

func TestApexMergeConflict(t *testing.T) {
	isolateGit(t)
	root := newApexRepo(t, realTemp(t), true)
	s, rec := newApexSvc(t, root)
	w := must[WorkerInfo](t)(s.SpawnWorker(SpawnWorkerRequest{RepoPath: root, Slug: "clash"}))
	writeT(t, filepath.Join(w.WorktreePath, "README.md"), "worker\n")
	gitT(t, w.WorktreePath, "commit", "-q", "-am", "worker edit")
	writeT(t, filepath.Join(root, "README.md"), "main\n")
	gitT(t, root, "commit", "-q", "-am", "main edit")
	before := len(rec.all())

	if lw := must[WorkerInfo](t)(s.GetWorker(root, "1")); lw.Ahead != 1 || lw.Behind != 1 {
		t.Fatalf("live = %+v", lw)
	}
	res, err := s.MergeWorker(MergeWorkerRequest{RepoPath: root, ID: "1"}) // no git.md: message optional
	if err != nil {
		t.Fatalf("conflict came back as an error: %v", err)
	}
	if res.Merged || !res.Conflict || !slices.Equal(res.ConflictFiles, []string{"README.md"}) || res.Worker != nil ||
		res.Policy.Exists || res.Policy.Conventional {
		t.Fatalf("result = %+v", res)
	}
	if _, err := exec.Command("git", "-C", root, "rev-parse", "-q", "--verify", "MERGE_HEAD").Output(); err == nil {
		t.Fatal("merge left MERGE_HEAD behind")
	}
	if st := gitT(t, root, "status", "--porcelain", "--untracked-files=no"); st != "" {
		t.Fatalf("main checkout is not clean after the aborted merge:\n%s", st)
	}
	if lw := must[WorkerInfo](t)(s.GetWorker(root, "1")); lw.State != worker.StateActive || lw.Ahead != 1 {
		t.Fatalf("worker after conflict = %+v", lw)
	}
	if got := rec.all()[before:]; len(got) != 0 {
		t.Fatalf("a conflict emitted %+v", got)
	}

	// Remove refuses unmerged work without force; with force it drops it.
	_, err = s.RemoveWorker(RemoveWorkerRequest{RepoPath: root, ID: "1"})
	wantCode(t, err, CodeTransition)
	rw := must[WorkerInfo](t)(s.RemoveWorker(RemoveWorkerRequest{RepoPath: root, ID: "1", Force: true}))
	if rw.State != worker.StateRemoved || rw.WorktreeState != "" {
		t.Fatalf("removed = %+v", rw)
	}
	if wl := must[WorkerList](t)(s.ListWorkers(root, nil)); len(wl.Workers) != 0 || wl.Counts.Removed != 1 {
		t.Fatalf("list after remove = %+v", wl)
	}
}

func TestApexDiffShapesAndTruncation(t *testing.T) {
	isolateGit(t)
	root := newApexRepo(t, realTemp(t), true)
	s, _ := newApexSvc(t, root)
	w := must[WorkerInfo](t)(s.SpawnWorker(SpawnWorkerRequest{RepoPath: root, Slug: "big"}))

	var big strings.Builder
	lines := 0
	for big.Len() < maxDiffBytes+maxDiffBytes/2 {
		fmt.Fprintf(&big, "line %07d %s\n", lines, strings.Repeat("x", 40))
		lines++
	}
	writeT(t, filepath.Join(w.WorktreePath, "big.txt"), big.String())
	writeT(t, filepath.Join(w.WorktreePath, "blob.bin"), "\x00\x01\x02binary\x00")
	gitT(t, w.WorktreePath, "mv", "README.md", "DOCS.md")
	gitT(t, w.WorktreePath, "add", "-A")
	gitT(t, w.WorktreePath, "commit", "-q", "-m", "big change")
	writeT(t, filepath.Join(w.WorktreePath, "DOCS.md"), "edited\n")

	d := must[WorkerDiff](t)(s.GetWorkerDiff(root, "1"))
	if !d.Truncated || len(d.Diff) > maxDiffBytes || d.DiffBytes != len(d.Diff) || !strings.HasSuffix(d.Diff, "\n") ||
		len(d.Diff) < maxDiffBytes-200 {
		t.Fatalf("truncation: truncated=%v len=%d", d.Truncated, len(d.Diff))
	}
	byPath := map[string]DiffFile{}
	for _, f := range d.Files {
		byPath[f.Path] = f
	}
	if f := byPath["big.txt"]; f.Status != "A" || f.Additions != lines || f.Binary {
		t.Fatalf("big.txt = %+v, want %d additions", f, lines)
	}
	if f := byPath["blob.bin"]; f.Status != "A" || !f.Binary {
		t.Fatalf("blob.bin = %+v", f)
	}
	if f := byPath["DOCS.md"]; f.Status != "R" || f.OldPath != "README.md" {
		t.Fatalf("DOCS.md = %+v", f)
	}
	if len(d.Files) != 3 || d.FilesTruncated {
		t.Fatalf("files = %+v", d.Files)
	}
	if len(d.WorkingTree.Files) != 1 || d.WorkingTree.Files[0] != (WorkTreeFile{Path: "DOCS.md", Status: " M"}) ||
		!strings.Contains(d.WorkingTree.Diff, "+edited") || d.WorkingTree.Truncated {
		t.Fatalf("working tree = %+v", d.WorkingTree)
	}
}

func TestApexLedgerErrorsAndPerTicket(t *testing.T) {
	isolateGit(t)
	root := newApexRepo(t, realTemp(t), false)
	s, _ := newApexSvc(t, root)
	must[LedgerItemDetail](t)(s.AddLedgerItem(root, "orch", "task", "One"))
	must[LedgerItemDetail](t)(s.AddLedgerItem(root, "orch", "followup", "Two"))
	must[LedgerItemDetail](t)(s.StartLedgerItem(root, "orch", 1))

	_, err := s.StartLedgerItem(root, "orch", 2)
	wantCode(t, err, CodeTransition) // one in progress at a time
	_, err = s.StartLedgerItem(root, "orch", 1)
	wantCode(t, err, CodeTransition)
	_, err = s.CloseLedgerItem(root, "orch", 1, " ")
	wantCode(t, err, CodeUsage)
	_, err = s.CloseLedgerItem(root, "orch", 1, "two\nlines")
	wantCode(t, err, CodeUsage)
	_, err = s.AddLedgerItem(root, "orch", "epic", "Nope")
	wantCode(t, err, CodeUsage)
	_, err = s.RetitleLedgerItem(root, "orch", 1, "")
	wantCode(t, err, CodeUsage)
	_, err = s.GetLedgerItem(root, "orch", 99)
	wantCode(t, err, CodeNotFound)
	_, err = s.GetLedgerItem(root, "orch", 0)
	wantCode(t, err, CodeUsage)
	_, err = s.ListLedgerItems(root, "ghost")
	wantCode(t, err, CodeNotFound)
	_, err = s.ListLedgerItems(root, "Bad Name")
	wantCode(t, err, CodeUsage)

	it := must[LedgerItemDetail](t)(s.RetitleLedgerItem(root, "orch", 1, "One, renamed"))
	if it.Title != "One, renamed" || it.Status != ledger.StatusInProgress {
		t.Fatalf("retitled = %+v", it)
	}
	it = must[LedgerItemDetail](t)(s.CloseLedgerItem(root, "orch", 1, "dropped: superseded"))
	if it.Status != ledger.StatusClosed || it.Reason != "dropped: superseded" || it.Closed == "" {
		t.Fatalf("closed = %+v", it)
	}
	it = must[LedgerItemDetail](t)(s.ReopenLedgerItem(root, "orch", 1))
	if it.Status != ledger.StatusOpen || it.Reason != "" || it.Closed != "" {
		t.Fatalf("reopened = %+v", it)
	}
	ll := must[LedgerList](t)(s.ListLedgerItems(root, "orch"))
	if len(ll.Items) != 2 || ll.Counts != (LedgerCounts{Open: 2}) || ll.Ticket != "" {
		t.Fatalf("list = %+v", ll)
	}

	// A corrupt item fails the list but only marks the Agent in the overview.
	corrupt := filepath.Join(root, ".apex", "ledger", "orch", "003.md")
	writeT(t, corrupt, "not frontmatter\n")
	_, err = s.ListLedgerItems(root, "orch")
	wantCode(t, err, CodeCorrupt)
	ov := must[RepoOverview](t)(s.GetRepoOverview(root))
	if len(ov.Agents) != 1 || !strings.HasPrefix(ov.Agents[0].Error, "[corrupt] ") {
		t.Fatalf("agents = %+v", ov.Agents)
	}
	os.Remove(corrupt)

	// Per-ticket: the ledger of the ticket the main checkout's branch names, as `apex list` there would pick.
	writeT(t, filepath.Join(root, ".apex", "ledger", "orch", ledger.PerTicketMarker), "")
	gitT(t, root, "checkout", "-q", "-b", "feat/eng-42-oauth")
	it = must[LedgerItemDetail](t)(s.AddLedgerItem(root, "orch", "task", "Ticket item"))
	if it.ID != 1 || it.Path != filepath.Join(root, ".apex", "ledger", "orch", "ENG-42", "001.md") {
		t.Fatalf("per-ticket add = %+v", it)
	}
	ll = must[LedgerList](t)(s.ListLedgerItems(root, "orch"))
	if ll.Ticket != "ENG-42" || len(ll.Items) != 1 || ll.Dir != filepath.Join(root, ".apex", "ledger", "orch", "ENG-42") {
		t.Fatalf("per-ticket list = %+v", ll)
	}
	ov = must[RepoOverview](t)(s.GetRepoOverview(root))
	if a := ov.Agents[0]; !a.PerTicket || a.Ticket != "ENG-42" || a.Counts.Open != 1 {
		t.Fatalf("per-ticket agent = %+v", a)
	}
}

func TestApexSkillsAndDocs(t *testing.T) {
	isolateGit(t)
	root := newApexRepo(t, realTemp(t), false)
	writeT(t, filepath.Join(root, ".apex", "tiers.md"), tiersMD)
	writeT(t, filepath.Join(root, ".apex", "git.md"), conventionalGitMD)
	s, _ := newApexSvc(t, root)

	ov := must[RepoOverview](t)(s.GetRepoOverview(root))
	tr := ov.Tiers
	if !tr.Exists || len(tr.Tables) != 1 || tr.Tables[0].Heading != "Capability tiers" ||
		!slices.Equal(tr.Tables[0].Columns, []string{"Tier", "Effort", "For", "Claude Code"}) || len(tr.Tables[0].Rows) != 2 ||
		tr.Tables[0].Rows[1][2] != "design | judging" || !slices.Contains(tr.KnownTiers, "deep") || tr.Markdown != tiersMD {
		t.Fatalf("tiers = %+v", tr)
	}
	gp := ov.GitPolicy
	if !gp.Exists || len(gp.Rows) != 3 || gp.Rows[0] != (PolicyRow{"Commit", "on the operator's approval"}) {
		t.Fatalf("git policy = %+v", gp) // the {{placeholder}} row is dropped
	}

	all := must[SkillList](t)(s.ListSkills(root, "", 0))
	names := map[string]SkillSummary{}
	for _, sk := range all.Skills {
		names[sk.Name] = sk
	}
	if h := names["helper"]; h.Kind != "worker-skill" || h.Tier != "standard" || h.Source != "repo" ||
		!slices.Equal(h.Tags, []string{"go", "testing"}) || len(h.Issues) != 0 || h.Ref != "helper" {
		t.Fatalf("helper = %+v", h)
	}
	if _, ok := names["orch"]; !ok {
		t.Fatalf("orch missing from %+v", all.Skills)
	}
	if one := must[SkillList](t)(s.ListSkills(root, "", 1)); len(one.Skills) != 1 {
		t.Fatalf("limit 1 = %d skills", len(one.Skills))
	}
	hits := must[SkillList](t)(s.ListSkills(root, "helper", 5))
	if len(hits.Skills) == 0 || hits.Skills[0].Name != "helper" || hits.Skills[0].Score == 0 {
		t.Fatalf("search = %+v", hits.Skills)
	}
	det := must[SkillDetail](t)(s.GetSkill(root, "helper"))
	if det.Body != helperSkill || det.Truncated || det.Name != "helper" {
		t.Fatalf("detail = %+v", det)
	}
	_, err := s.GetSkill(root, "nope")
	wantCode(t, err, CodeNotFound)
	_, err = s.GetSkill(root, " ")
	wantCode(t, err, CodeUsage)
}

func TestParseTablesAndPolicy(t *testing.T) {
	md := "intro\n# Top\n| a | b |\n|:--|--:|\n| 1 | x \\| y |\n| 2 |\nafter\n## Next\n| c |\n| --- |\n| 3 |"
	got := parseTables(md)
	if len(got) != 2 || got[0].Heading != "Top" || !slices.Equal(got[0].Columns, []string{"a", "b"}) ||
		len(got[0].Rows) != 2 || got[0].Rows[0][1] != "x | y" || got[1].Heading != "Next" || len(got[1].Rows) != 1 {
		t.Fatalf("tables = %+v", got)
	}
	if got := parseTables("| not | a table |\nplain\n"); len(got) != 0 {
		t.Fatalf("no separator = %+v", got)
	}

	tmpl := filepath.Join(t.TempDir(), "git.md")
	writeT(t, tmpl, "| Convention | This repo |\n|---|---|\n| Worker merge | {{on the operator's request / after verification}} |\n| Message format | {{e.g. Conventional Commits}} |\n")
	if p := readGitPolicy(tmpl); !p.Exists || len(p.Rows) != 0 || p.Conventional || p.WorkerMerge != MergeOnRequest {
		t.Fatalf("template policy = %+v", p)
	}

	conv := GitPolicy{Path: "git.md", Conventional: true}
	for msg, ok := range map[string]bool{
		"feat(app): add x": true, "fix: y": true, "feat!: breaking": true, "refactor(a b): z\n\nbody": true,
		"": false, "Merge worker 001": false, "feat:missing space": false, "feat(): empty scope": false,
	} {
		if _, err := checkMergeMessage(msg, conv); (err == nil) != ok {
			t.Errorf("checkMergeMessage(%q) = %v, want ok=%v", msg, err, ok)
		}
	}
	if m, err := checkMergeMessage("  ", GitPolicy{}); err != nil || m != "" {
		t.Fatalf("free-form empty = %q, %v", m, err)
	}

	// Wails puts the error's JSON in a rejected call's cause.
	data, err := json.Marshal(coded(fmt.Errorf("wrapped: %w", ledger.ErrTransition)))
	if err != nil || string(data) != `{"code":"transition","message":"wrapped: illegal transition"}` {
		t.Fatalf("cause = %s, %v", data, err)
	}
}

func TestApexWatcher(t *testing.T) {
	isolateGit(t)
	root := newApexRepo(t, realTemp(t), true)
	s, rec := newApexSvc(t, root)
	if got := must[string](t)(s.WatchRepo(filepath.Join(root, ".agents"))); got != root {
		t.Fatalf("WatchRepo root = %q", got)
	}
	must[string](t)(s.WatchRepo(root))

	// Writes from outside the app (the CLI, an agent) are noticed.
	l, err := ledger.Open(root, "orch")
	if err != nil {
		t.Fatal(err)
	}
	n := len(rec.all())
	if _, _, err := l.Add("task", "From the terminal"); err != nil {
		t.Fatal(err)
	}
	rec.waitEvent(t, n, ApexChangedEvent{root, ScopeLedger})
	n = len(rec.all())
	if _, err := worker.New(root).Spawn(root, "ext", "", nil, ""); err != nil {
		t.Fatal(err)
	}
	rec.waitEvent(t, n, ApexChangedEvent{root, ScopeWorkers})

	// Watches are counted.
	if err := s.UnwatchRepo(root); err != nil {
		t.Fatal(err)
	}
	n = len(rec.all())
	if err := l.Start(1); err != nil {
		t.Fatal(err)
	}
	rec.waitEvent(t, n, ApexChangedEvent{root, ScopeLedger})
	if err := s.UnwatchRepo(root); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond) // let an in-flight poll finish
	n = len(rec.all())
	if err := l.Close(1, "done: test"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if got := rec.all()[n:]; len(got) != 0 {
		t.Fatalf("unwatched repo emitted %+v", got)
	}

	// Shutdown stops the poller; it is idempotent and later watches are inert.
	must[string](t)(s.WatchRepo(root))
	s.ServiceShutdown()
	s.ServiceShutdown()
	n = len(rec.all())
	if _, _, err := l.Add("task", "After shutdown"); err != nil {
		t.Fatal(err)
	}
	must[string](t)(s.WatchRepo(root))
	time.Sleep(100 * time.Millisecond)
	if got := rec.all()[n:]; len(got) != 0 {
		t.Fatalf("watcher emitted after shutdown: %+v", got)
	}
}

// TestApexConcurrentMutations runs ledger and worker mutations alongside reads and watches, for the race detector.
func TestApexConcurrentMutations(t *testing.T) {
	isolateGit(t)
	root := newApexRepo(t, realTemp(t), true)
	s, _ := newApexSvc(t, root)
	must[string](t)(s.WatchRepo(root))

	const adds, spawns = 16, 6
	var wg sync.WaitGroup
	errs := make(chan error, 2*(adds+spawns))
	for i := 0; i < adds; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, err := s.AddLedgerItem(root, "orch", "task", fmt.Sprintf("Item %d", i))
			errs <- err
		}()
		go func() {
			defer wg.Done()
			_, err := s.GetRepoOverview(root)
			errs <- err
		}()
	}
	for i := 0; i < spawns; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, err := s.SpawnWorker(SpawnWorkerRequest{RepoPath: root, Slug: fmt.Sprintf("w%d", i)})
			errs <- err
		}()
		go func() {
			defer wg.Done()
			_, err := s.ListWorkers(root, []string{"all"})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	ll := must[LedgerList](t)(s.ListLedgerItems(root, "orch"))
	ids := map[int]bool{}
	for _, it := range ll.Items {
		ids[it.ID] = true
	}
	if len(ll.Items) != adds || len(ids) != adds || !ids[1] || !ids[adds] {
		t.Fatalf("ledger ids = %v", ids)
	}
	wl := must[WorkerList](t)(s.ListWorkers(root, nil))
	if len(wl.Workers) != spawns || wl.Counts.Active != spawns {
		t.Fatalf("workers = %+v", wl)
	}
	for _, w := range wl.Workers {
		if w.WorktreeState != "ok" || w.LiveError != "" {
			t.Fatalf("worker = %+v", w)
		}
	}
}

func TestApexInputValidation(t *testing.T) {
	isolateGit(t)
	root := newApexRepo(t, realTemp(t), true)
	s, _ := newApexSvc(t, root)
	for _, req := range []SpawnWorkerRequest{
		{RepoPath: root, Slug: "Bad Slug"},
		{RepoPath: root, Slug: ""},
		{RepoPath: root, Slug: "ok", Skills: []string{"a,b"}},
		{RepoPath: root, Slug: "ok", Skills: []string{"Bad"}},
		{RepoPath: root, Slug: "ok", Item: "../1"},
		{RepoPath: root, Slug: "ok", Base: "main\nx"},
	} {
		_, err := s.SpawnWorker(req)
		wantCode(t, err, CodeUsage)
	}
	_, err := s.SpawnWorker(SpawnWorkerRequest{RepoPath: root, Slug: "ok", Base: "nope"})
	wantCode(t, err, CodeNotFound)
	for _, id := range []string{"", "x", "0", "-1", "../1"} {
		_, err := s.GetWorker(root, id)
		wantCode(t, err, CodeUsage)
	}
	_, err = s.GetWorker(root, "7")
	wantCode(t, err, CodeNotFound)
	_, err = s.ListWorkers(root, []string{"bogus"})
	wantCode(t, err, CodeUsage)
	_, err = s.MergeWorker(MergeWorkerRequest{RepoPath: root, ID: "1", Message: "a\x00b"})
	wantCode(t, err, CodeUsage)

	// Merging a worker with no commits is an illegal transition, reported before git is touched.
	must[WorkerInfo](t)(s.SpawnWorker(SpawnWorkerRequest{RepoPath: root, Slug: "idle"}))
	_, err = s.MergeWorker(MergeWorkerRequest{RepoPath: root, ID: "1"})
	wantCode(t, err, CodeTransition)
	if wl := must[WorkerList](t)(s.ListWorkers(root, []string{"active", "removed"})); len(wl.Workers) != 1 {
		t.Fatalf("filtered list = %+v", wl)
	}
}
