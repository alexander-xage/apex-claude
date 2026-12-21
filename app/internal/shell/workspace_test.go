package shell

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"apex/internal/config"
)

func gitInit(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	// Resolve symlinks (macOS /var -> /private/var) the way git reports the toplevel.
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceApexLayout(t *testing.T) {
	root := gitInit(t)
	mkdir(t, filepath.Join(root, ".agents", "skills"))
	sub := filepath.Join(root, "a", "b")
	mkdir(t, sub)

	got, err := Workspace(sub)
	if err != nil {
		t.Fatal(err)
	}
	want := WorkspaceInfo{
		Root:    root,
		Layout:  "apex",
		State:   filepath.Join(root, ".apex"),
		Skills:  filepath.Join(root, ".agents", "skills"),
		Framing: filepath.Join(root, "AGENTS.md"),
		Live:    filepath.Join(root, ".apex", "LIVE.md"),
		Git:     filepath.Join(root, ".apex", "git.md"),
		Tiers:   filepath.Join(root, ".apex", "tiers.md"),
	}
	if got != want {
		t.Fatalf("Workspace = %+v\nwant        %+v", got, want)
	}

	mkdir(t, filepath.Join(root, ".apex", "workers"))
	got, err = Workspace(sub)
	if err != nil {
		t.Fatal(err)
	}
	if !got.WorkersEnabled || got.Workers != filepath.Join(root, ".apex", "workers") {
		t.Fatalf("with workers dir: %+v", got)
	}

	// Static config with offloaded state/workers/skills and environment target.
	extState := filepath.Join(realTemp(t), "state")
	extWorkers := filepath.Join(realTemp(t), "workers")
	extSkills := filepath.Join(realTemp(t), "skills")
	cfgPath, err := config.Save(root, &config.Config{
		Version: config.CurrentVersion,
		Directories: config.DirectoriesConfig{
			StateDir:   extState,
			WorkersDir: extWorkers,
			SkillsDir:  extSkills,
		},
		Environment: config.EnvironmentConfig{Target: config.EnvTart, VMName: "box"},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	mkdir(t, extWorkers)
	gotOff, err := Workspace(sub)
	if err != nil {
		t.Fatal(err)
	}
	if gotOff.Config != cfgPath || !gotOff.Offloaded || gotOff.Environment != config.EnvTart ||
		gotOff.State != extState || gotOff.Skills != extSkills || gotOff.Workers != extWorkers || !gotOff.WorkersEnabled {
		t.Fatalf("offloaded Workspace = %+v", gotOff)
	}

	// Corrupt config returns an error.
	if err := os.WriteFile(cfgPath, []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Workspace(sub); err == nil {
		t.Fatal("expected Workspace to return error on corrupt config")
	}
}

func TestWorkspaceJSONOmitsDisabledWorkers(t *testing.T) {
	data, err := json.Marshal(WorkspaceInfo{Root: "/r"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["workers"]; ok {
		t.Errorf("workers present while disabled: %s", data)
	}
	if v, ok := m["workersEnabled"]; !ok || v != false {
		t.Errorf("workersEnabled = %v, %v", v, ok)
	}
}

// TestWorkspaceMatchesApexWhere builds the real apex CLI from this workspace and checks that GetWorkspaceInfo's JSON,
// minus the GUI-only workersEnabled, equals `apex where --json` key for key and value for value.
func TestWorkspaceMatchesApexWhere(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the apex CLI")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not on PATH")
	}
	bin := filepath.Join(t.TempDir(), "apex")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, "apex/cmd/apex")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build apex/cmd/apex: %v\n%s", err, out)
	}

	for _, tc := range []struct {
		name string
		dirs []string
	}{
		{"apex", []string{".agents/skills"}},
		{"apex+workers", []string{".agents/skills", ".apex/workers"}},
		{"legacy", []string{".claude/ledger"}},
		{"bare", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := gitInit(t)
			for _, d := range tc.dirs {
				mkdir(t, filepath.Join(root, filepath.FromSlash(d)))
			}
			cmd := exec.Command(bin, "where", "--json")
			cmd.Dir = root
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("apex where --json: %v", err)
			}
			var cli map[string]any
			if err := json.Unmarshal(out, &cli); err != nil {
				t.Fatalf("parse CLI output: %v\n%s", err, out)
			}

			info, err := Workspace(root)
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(info)
			if err != nil {
				t.Fatal(err)
			}
			var gui map[string]any
			if err := json.Unmarshal(data, &gui); err != nil {
				t.Fatal(err)
			}
			_, cliHasWorkers := cli["workers"]
			if gui["workersEnabled"] != cliHasWorkers {
				t.Errorf("workersEnabled = %v, CLI lists workers: %v", gui["workersEnabled"], cliHasWorkers)
			}
			delete(gui, "workersEnabled")
			if !maps.Equal(gui, cli) {
				t.Errorf("GUI workspace info differs from apex where --json\n gui: %v\n cli: %v", gui, cli)
			}
		})
	}
}
