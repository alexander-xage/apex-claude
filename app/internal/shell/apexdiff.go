package shell

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"apex/internal/worker"
)

// Diff caps. A patch is streamed from git and cut at the last whole line under its cap, so a huge diff never sits in
// memory or crosses the bridge whole.
const (
	maxDiffBytes         = 1 << 20
	maxDiffFiles         = 2000
	maxWorkTreeDiffBytes = 256 << 10
	maxWorkTreeEntries   = 500
)

// DiffFile is one changed file. Status is git's: A, M, D, R, C or T. OldPath is set for a rename or copy; Binary
// files have no line counts.
type DiffFile struct {
	Path      string `json:"path"`
	OldPath   string `json:"oldPath,omitempty"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Binary    bool   `json:"binary"`
}

// WorkTreeFile is one uncommitted path in a worker's worktree; Status is git's two-letter porcelain code ("??" for
// untracked).
type WorkTreeFile struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

// WorkTreeDiff is a worktree's uncommitted state: its status entries and its tracked changes against HEAD.
type WorkTreeDiff struct {
	Files     []WorkTreeFile `json:"files"`
	Diff      string         `json:"diff"`
	Truncated bool           `json:"truncated"`
}

// WorkerDiff is what a worker changes. For an active worker it is From = merge-base(base, branch) to To = the branch
// tip (git diff base...branch); for a merged one, the merge commit's first parent to the merge commit, exactly what
// landed. Diff is the unified patch, cut at 1MiB (Truncated); Files is capped at 2000 (FilesTruncated).
type WorkerDiff struct {
	Worker         WorkerInfo   `json:"worker"`
	From           string       `json:"from"`
	To             string       `json:"to"`
	Files          []DiffFile   `json:"files"`
	Diff           string       `json:"diff"`
	DiffBytes      int          `json:"diffBytes"`
	Truncated      bool         `json:"truncated"`
	FilesTruncated bool         `json:"filesTruncated"`
	WorkingTree    WorkTreeDiff `json:"workingTree"`
}

var shaRe = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// GetWorkerDiff returns a worker's committed changes and its worktree's uncommitted ones. It only reads.
func (s *ApexService) GetWorkerDiff(repoPath, id string) (WorkerDiff, error) {
	n, err := parseWorkerID(id)
	if err != nil {
		return WorkerDiff{}, err
	}
	r, m, err := s.workers(repoPath)
	if err != nil {
		return WorkerDiff{}, err
	}
	mf, err := m.Get(n)
	if err != nil {
		return WorkerDiff{}, coded(err)
	}
	from, to, err := diffRange(r.root, mf)
	if err != nil {
		return WorkerDiff{}, err
	}
	d := WorkerDiff{Worker: workerInfo(m, mf), From: from, To: to, Files: []DiffFile{},
		WorkingTree: WorkTreeDiff{Files: []WorkTreeFile{}}}
	if d.Files, d.FilesTruncated, err = diffFiles(r.root, from, to); err != nil {
		return WorkerDiff{}, coded(err)
	}
	if d.Diff, d.Truncated, err = gitCapped(r.root, maxDiffBytes, "diff", "--no-color", "--no-ext-diff",
		"--no-textconv", "-M", from, to); err != nil {
		return WorkerDiff{}, coded(err)
	}
	d.DiffBytes = len(d.Diff)
	if wt := d.Worker.WorktreePath; mf.State != worker.StateRemoved && worktreeExists(wt) {
		if d.WorkingTree, err = workTreeDiff(wt); err != nil {
			return WorkerDiff{}, coded(err)
		}
	}
	return d, nil
}

// diffRange picks the commits a worker's diff spans.
func diffRange(root string, mf worker.Manifest) (string, string, error) {
	switch mf.State {
	case worker.StateRemoved:
		return "", "", apexErr(CodeTransition, "worker %s is removed; it has no diff", mf.ID)
	case worker.StateMerged:
		if !shaRe.MatchString(mf.MergedSHA) {
			return "", "", apexErr(CodeCorrupt, "worker %s has merged_sha %q", mf.ID, mf.MergedSHA)
		}
		from, err := apexGit(root, "rev-parse", "-q", "--verify", mf.MergedSHA+"^1^{commit}")
		if err != nil {
			return "", "", apexErr(CodeNotFound, "merge commit %s of worker %s is gone", mf.MergedSHA, mf.ID)
		}
		return from, mf.MergedSHA, nil
	}
	to, err := apexGit(root, "rev-parse", "-q", "--verify", "refs/heads/"+mf.Branch+"^{commit}")
	if err != nil {
		return "", "", apexErr(CodeTransition, "worker %s branch %s is gone", mf.ID, mf.Branch)
	}
	base := "refs/heads/" + mf.Base
	if _, err := apexGit(root, "rev-parse", "-q", "--verify", base+"^{commit}"); err != nil {
		if !shaRe.MatchString(mf.BaseSHA) {
			return "", "", apexErr(CodeCorrupt, "worker %s has base_sha %q", mf.ID, mf.BaseSHA)
		}
		base = mf.BaseSHA
	}
	from, err := apexGit(root, "merge-base", base, to)
	if err != nil { // unrelated histories
		if !shaRe.MatchString(mf.BaseSHA) {
			return "", "", apexErr(CodeCorrupt, "worker %s has base_sha %q", mf.ID, mf.BaseSHA)
		}
		from = mf.BaseSHA
	}
	return from, to, nil
}

// diffFiles joins git's name-status and numstat for from..to.
func diffFiles(root, from, to string) ([]DiffFile, bool, error) {
	ns, err := gitRaw(root, "diff", "--no-color", "--no-ext-diff", "-M", "--name-status", "-z", from, to)
	if err != nil {
		return nil, false, err
	}
	num, err := gitRaw(root, "diff", "--no-color", "--no-ext-diff", "-M", "--numstat", "-z", from, to)
	if err != nil {
		return nil, false, err
	}
	type counts struct {
		add, del int
		binary   bool
	}
	stats := map[string]counts{}
	tok := strings.Split(num, "\x00")
	for i := 0; i < len(tok); i++ {
		f := strings.SplitN(tok[i], "\t", 3)
		if len(f) != 3 {
			continue
		}
		path := f[2]
		if path == "" && i+2 < len(tok) { // rename: "a\td\t\0old\0new\0"
			path = tok[i+2]
			i += 2
		}
		c := counts{binary: f[0] == "-" && f[1] == "-"}
		c.add, _ = strconv.Atoi(f[0])
		c.del, _ = strconv.Atoi(f[1])
		stats[path] = c
	}
	files := []DiffFile{}
	truncated := false
	tok = strings.Split(ns, "\x00")
	for i := 0; i+1 < len(tok); i += 2 {
		st := tok[i]
		if st == "" {
			break
		}
		df := DiffFile{Status: st[:1], Path: tok[i+1]}
		if (df.Status == "R" || df.Status == "C") && i+2 < len(tok) {
			df.OldPath, df.Path = tok[i+1], tok[i+2]
			i++
		}
		if len(files) == maxDiffFiles {
			truncated = true
			break
		}
		c := stats[df.Path]
		df.Additions, df.Deletions, df.Binary = c.add, c.del, c.binary
		files = append(files, df)
	}
	return files, truncated, nil
}

// workTreeDiff reads a worktree's porcelain status and its tracked changes against HEAD.
func workTreeDiff(wt string) (WorkTreeDiff, error) {
	out := WorkTreeDiff{Files: []WorkTreeFile{}}
	st, err := gitRaw(wt, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return out, err
	}
	tok := strings.Split(st, "\x00")
	for i := 0; i < len(tok); i++ {
		e := tok[i]
		if len(e) < 4 {
			continue
		}
		if len(out.Files) == maxWorkTreeEntries {
			out.Truncated = true
			break
		}
		out.Files = append(out.Files, WorkTreeFile{Status: e[:2], Path: e[3:]})
		if e[0] == 'R' || e[0] == 'C' {
			i++ // the original path follows
		}
	}
	patch, cut, err := gitCapped(wt, maxWorkTreeDiffBytes, "diff", "--no-color", "--no-ext-diff", "--no-textconv",
		"HEAD")
	if err != nil {
		return out, err
	}
	out.Diff, out.Truncated = patch, out.Truncated || cut
	return out, nil
}

// gitEnv keeps git's messages parseable and stops read-only commands from taking optional locks (git status would
// otherwise refresh the index).
func gitEnv() []string { return append(os.Environ(), "LC_ALL=C", "GIT_OPTIONAL_LOCKS=0") }

// gitRaw runs git in dir and returns its untrimmed stdout.
func gitRaw(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	hideWindow(cmd)
	cmd.Env = gitEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", &ApexError{Code: CodeEnv, Err: &gitFailure{args: args, err: err, stderr: strings.TrimSpace(stderr.String())}}
	}
	return string(out), nil
}

// apexGit is gitRaw trimmed.
func apexGit(dir string, args ...string) (string, error) {
	out, err := gitRaw(dir, args...)
	return strings.TrimSpace(out), err
}

// gitCapped runs git in dir and reads at most max bytes of its stdout, cut back to the last whole line. When the
// output is longer, git is killed and truncated is true.
func gitCapped(dir string, max int, args ...string) (string, bool, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	hideWindow(cmd)
	cmd.Env = gitEnv()
	cmd.WaitDelay = 2 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", false, err
	}
	if err := cmd.Start(); err != nil {
		return "", false, err
	}
	data, rerr := io.ReadAll(io.LimitReader(stdout, int64(max)+1))
	if len(data) > max {
		_ = stdout.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		data = data[:max]
		if i := bytes.LastIndexByte(data, '\n'); i >= 0 {
			data = data[:i+1]
		}
		return string(data), true, nil
	}
	werr := cmd.Wait()
	if rerr != nil {
		return "", false, rerr
	}
	if werr != nil {
		return "", false, &ApexError{Code: CodeEnv, Err: &gitFailure{args: args, err: werr, stderr: strings.TrimSpace(stderr.String())}}
	}
	return string(data), false, nil
}

type gitFailure struct {
	args   []string
	err    error
	stderr string
}

func (e *gitFailure) Error() string {
	return "git " + strings.Join(e.args, " ") + ": " + e.err.Error() + ": " + e.stderr
}

func (e *gitFailure) Unwrap() error { return e.err }
