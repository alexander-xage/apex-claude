package shell

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func newTestRegistry(t *testing.T) (*WorkspaceRegistry, *recorder) {
	t.Helper()
	rec := &recorder{}
	return NewWorkspaceRegistry(rec), rec
}

// gitRepoAt makes dir a git repo on branch main.
func gitRepoAt(t *testing.T, dir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	mkdir(t, dir)
	if out, err := exec.Command("git", "init", "-q", "-b", "main", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
}

func realTemp(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestWorkspaceKinds(t *testing.T) {
	reg, _ := newTestRegistry(t)

	// A single repo, added by a subdirectory: one root inside git.
	single := filepath.Join(realTemp(t), "app")
	gitRepoAt(t, single)
	sub := filepath.Join(single, "src")
	mkdir(t, sub)
	e, err := reg.Add(AddWorkspaceRequest{Roots: []string{sub}})
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != "w1" || e.Kind != KindSingleRepo || e.Name != "src" || len(e.Repos) != 1 || e.Repos[0].Path != single ||
		e.Repos[0].Name != "app" || e.Repos[0].Branch != "main" || e.Pinned {
		t.Fatalf("single = %+v", e)
	}

	// Several repos as separate roots.
	a, b := filepath.Join(realTemp(t), "api"), filepath.Join(realTemp(t), "web")
	gitRepoAt(t, a)
	gitRepoAt(t, b)
	e, err = reg.Add(AddWorkspaceRequest{Name: "stack", Roots: []string{a, b}})
	if err != nil {
		t.Fatal(err)
	}
	if e.Kind != KindMultiRepo || e.Name != "stack" || len(e.Roots) != 2 || e.Roots[0] != a || len(e.Repos) != 2 {
		t.Fatalf("multi roots = %+v", e)
	}

	// A plain parent directory holding several repos (hidden and non-repo dirs ignored).
	parent := realTemp(t)
	gitRepoAt(t, filepath.Join(parent, "one"))
	gitRepoAt(t, filepath.Join(parent, "two"))
	gitRepoAt(t, filepath.Join(parent, ".hidden"))
	mkdir(t, filepath.Join(parent, "notes"))
	e, err = reg.Add(AddWorkspaceRequest{Roots: []string{parent}})
	if err != nil {
		t.Fatal(err)
	}
	if e.Kind != KindMultiRepo || len(e.Repos) != 2 || e.Repos[0].Name != "one" || e.Repos[1].Name != "two" {
		t.Fatalf("multi parent = %+v", e)
	}

	// A plain directory with no git anywhere.
	plain := realTemp(t)
	mkdir(t, filepath.Join(plain, "docs"))
	e, err = reg.Add(AddWorkspaceRequest{Roots: []string{plain}})
	if err != nil {
		t.Fatal(err)
	}
	if e.Kind != KindDirectory || e.Repos == nil || len(e.Repos) != 0 {
		t.Fatalf("directory = %+v", e)
	}

	// A plain directory holding exactly one repo is still a directory workspace, but lists the repo.
	one := realTemp(t)
	gitRepoAt(t, filepath.Join(one, "only"))
	e, err = reg.Add(AddWorkspaceRequest{Roots: []string{one}})
	if err != nil {
		t.Fatal(err)
	}
	if e.Kind != KindDirectory || len(e.Repos) != 1 {
		t.Fatalf("directory with one repo = %+v", e)
	}
	if n := len(reg.List()); n != 5 {
		t.Fatalf("list has %d", n)
	}
}

func TestAddWorkspaceValidation(t *testing.T) {
	reg, rec := newTestRegistry(t)
	dir := realTemp(t)
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for name, roots := range map[string][]string{
		"none":     nil,
		"blank":    {"  "},
		"relative": {"rel/dir"},
		"missing":  {filepath.Join(dir, "missing")},
		"file":     {file},
	} {
		if _, err := reg.Add(AddWorkspaceRequest{Roots: roots}); err == nil {
			t.Errorf("%s roots accepted", name)
		}
	}
	if _, err := reg.Add(AddWorkspaceRequest{Roots: nil}); !errors.Is(err, ErrNoRoots) {
		t.Fatalf("no roots err = %v", err)
	}
	// Roots are cleaned, de-duplicated and symlink-resolved; the same set again is a duplicate in any order.
	other := realTemp(t)
	link := filepath.Join(realTemp(t), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	e, err := reg.Add(AddWorkspaceRequest{Roots: []string{dir + "/", link, other}})
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Roots) != 2 || e.Roots[0] != dir || e.Roots[1] != other {
		t.Fatalf("roots = %v", e.Roots)
	}
	if _, err := reg.Add(AddWorkspaceRequest{Roots: []string{other, link}}); !errors.Is(err, ErrDuplicateWorkspace) {
		t.Fatalf("duplicate err = %v", err)
	}
	// Only the successful add emitted.
	if n := len(rec.workspaces); n != 1 {
		t.Fatalf("emitted %d workspace lists", n)
	}
}

func TestWorkspacePinRenameRemove(t *testing.T) {
	reg, rec := newTestRegistry(t)
	var ids []string
	for range 3 {
		e, err := reg.Add(AddWorkspaceRequest{Roots: []string{realTemp(t)}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, e.ID)
	}
	if err := reg.Pin(ids[2], true); err != nil {
		t.Fatal(err)
	}
	if err := reg.Pin("w9", true); !errors.Is(err, ErrUnknownWorkspace) {
		t.Fatalf("pin unknown err = %v", err)
	}
	order := func() string {
		var out []string
		for _, e := range reg.List() {
			out = append(out, e.ID)
		}
		return strings.Join(out, ",")
	}
	if got := order(); got != "w3,w1,w2" {
		t.Fatalf("pinned-first order = %s", got)
	}
	if err := reg.Rename(ids[0], "  core  "); err != nil {
		t.Fatal(err)
	}
	if err := reg.Rename(ids[0], " "); !errors.Is(err, ErrEmptyName) {
		t.Fatalf("empty rename err = %v", err)
	}
	if got := reg.List()[1]; got.Name != "core" {
		t.Fatalf("renamed = %+v", got)
	}
	if err := reg.Remove(ids[1]); err != nil {
		t.Fatal(err)
	}
	if err := reg.Remove(ids[1]); !errors.Is(err, ErrUnknownWorkspace) {
		t.Fatalf("double remove err = %v", err)
	}
	if err := reg.Pin(ids[2], false); err != nil {
		t.Fatal(err)
	}
	if got := order(); got != "w1,w3" {
		t.Fatalf("order after unpin = %s", got)
	}
	// Every successful change emitted the full list, the last one matching List.
	if n := len(rec.workspaces); n != 3+1+1+1+1 {
		t.Fatalf("emitted %d lists", n)
	}
	if last := rec.workspaces[len(rec.workspaces)-1]; len(last) != 2 || last[0].ID != "w1" || last[1].Pinned {
		t.Fatalf("last emitted = %+v", last)
	}
	// New ids never reuse removed ones.
	if e, _ := reg.Add(AddWorkspaceRequest{Roots: []string{realTemp(t)}}); e.ID != "w4" {
		t.Fatalf("new id = %s", e.ID)
	}
}

func TestSeedUsesGitToplevelAndSkipsDuplicates(t *testing.T) {
	reg, rec := newTestRegistry(t)
	repo := filepath.Join(realTemp(t), "proj")
	gitRepoAt(t, repo)
	sub := filepath.Join(repo, "a", "b")
	mkdir(t, sub)
	plain := realTemp(t)
	if err := reg.Seed(sub, "", repo, plain); err != nil {
		t.Fatal(err)
	}
	list := reg.List()
	if len(list) != 2 || list[0].Roots[0] != repo || list[0].Kind != KindSingleRepo || list[0].Name != "proj" ||
		list[1].Roots[0] != plain || list[1].Kind != KindDirectory {
		t.Fatalf("seeded = %+v", list)
	}
	if len(rec.workspaces) != 0 {
		t.Fatal("Seed must not emit (it runs before the app exists)")
	}
	if err := reg.Seed(filepath.Join(plain, "missing")); err == nil {
		t.Fatal("seeding a missing dir succeeded")
	}
}

func TestWithinRoots(t *testing.T) {
	a, b := realTemp(t), realTemp(t)
	sub := filepath.Join(b, "x", "y")
	mkdir(t, sub)
	sibling := a + "-sibling"
	mkdir(t, sibling)
	t.Cleanup(func() { _ = os.RemoveAll(sibling) })
	escape := filepath.Join(realTemp(t), "escape")
	if err := os.Symlink(realTemp(t), escape); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	inside := filepath.Join(a, "link-out")
	if err := os.Symlink(realTemp(t), inside); err != nil {
		t.Fatal(err)
	}
	roots := []string{a, b}
	for cwd, want := range map[string]string{"": a, a: a, sub: sub, filepath.Join(sub, ".."): filepath.Join(b, "x")} {
		if got, err := withinRoots(cwd, roots); err != nil || got != want {
			t.Errorf("withinRoots(%q) = %q, %v; want %q", cwd, got, err, want)
		}
	}
	for _, cwd := range []string{sibling, filepath.Join(a, ".."), escape, inside} {
		if _, err := withinRoots(cwd, roots); !errors.Is(err, ErrCwdOutsideWorkspace) {
			t.Errorf("withinRoots(%q) err = %v", cwd, err)
		}
	}
	if _, err := withinRoots("rel", roots); err == nil {
		t.Error("relative cwd accepted")
	}
}

func TestWorkspaceRegistryConcurrentUse(t *testing.T) {
	reg, rec := newTestRegistry(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e, err := reg.Add(AddWorkspaceRequest{Roots: []string{realTemp(t)}})
			if err != nil {
				t.Error(err)
				return
			}
			_ = reg.Pin(e.ID, true)
			_ = reg.Rename(e.ID, "n")
			_ = reg.List()
			_ = reg.Remove(e.ID)
		}()
	}
	wg.Wait()
	if n := len(reg.List()); n != 0 {
		t.Fatalf("left %d", n)
	}
	if last := rec.workspaces[len(rec.workspaces)-1]; len(last) != 0 {
		t.Fatalf("last emitted list is stale: %+v", last)
	}
}

func TestWorkspaceServiceDelegates(t *testing.T) {
	reg, _ := newTestRegistry(t)
	m := NewSessionManager(&recorder{}, reg)
	t.Cleanup(m.Shutdown)
	s := NewWorkspaceService(reg, m)
	e, err := s.AddWorkspace(AddWorkspaceRequest{Name: "n", Roots: []string{realTemp(t)}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PinWorkspace(e.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameWorkspace(e.ID, "m"); err != nil {
		t.Fatal(err)
	}
	if got := s.ListWorkspaces(); len(got) != 1 || got[0].Name != "m" || !got[0].Pinned {
		t.Fatalf("list = %+v", got)
	}
	if err := s.RemoveWorkspace(e.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveWorkspace(e.ID); !errors.Is(err, ErrUnknownWorkspace) {
		t.Fatalf("remove unknown err = %v", err)
	}
}

func TestWorkspaceRegistrySkipsAndPrunesFilesystemRoot(t *testing.T) {
	reg, _ := newTestRegistry(t)
	if err := reg.Seed("/"); err != nil {
		t.Fatalf("Seed(/): %v", err)
	}
	if got := reg.List(); len(got) != 0 {
		t.Fatalf("Seed(/) added workspace: %+v", got)
	}

	// Simulate a persisted workspaces.json containing "/" and verify AttachStore prunes it.
	stateDir := t.TempDir()
	raw := `{"version":1,"nextId":2,"activeWorkspaceId":"w2","workspaces":[{"id":"w2","name":"/","roots":["/"],"pinned":false}]}`
	if err := os.WriteFile(filepath.Join(stateDir, "workspaces.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewStateStore(stateDir)
	defer store.Close()

	reg2, _ := newTestRegistry(t)
	if restored := reg2.AttachStore(store); restored {
		t.Fatalf("AttachStore restored root workspace: %+v", reg2.List())
	}
	if got := reg2.List(); len(got) != 0 {
		t.Fatalf("AttachStore left root workspace: %+v", got)
	}
}
