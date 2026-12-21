package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"apex/internal/exit"
)

func evalTemp(t *testing.T) string {
	t.Helper()
	p, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFindLoadSavePrecedenceAndRoundTrip(t *testing.T) {
	root := evalTemp(t)
	if p, ok := Find(root); ok || p != "" {
		t.Fatalf("Find fresh = (%q, %v), want empty", p, ok)
	}
	if cfg, p, err := Load(root); err != nil || cfg != nil || p != "" {
		t.Fatalf("Load fresh = (%v, %q, %v), want nil", cfg, p, err)
	}

	rootCfg := &Config{
		Project: ProjectMeta{
			Name:        "root-cfg",
			Description: "repo root config",
			Workflow:    WorkflowMonoHarness,
			Tags:        []string{"go", "cli"},
		},
		Defaults: DefaultsConfig{
			Harness: "claude",
			Model:   "sonnet",
			Effort:  "high",
			Tiers:   map[string]string{"fast": "haiku"},
		},
		Environment: EnvironmentConfig{
			Target:   EnvWSL,
			Distro:   "Ubuntu",
			Port:     2222,
			Mounts:   []string{"/src:/src"},
			Metadata: map[string]string{"owner": "team"},
		},
	}
	rootPath, err := Save(root, rootCfg, true)
	if err != nil {
		t.Fatalf("Save root: %v", err)
	}
	if rootPath != filepath.Join(root, RootRelPath) {
		t.Fatalf("rootPath = %s", rootPath)
	}
	if rootCfg.Version != CurrentVersion {
		t.Fatalf("Save did not populate Version: %d", rootCfg.Version)
	}

	loaded, gotPath, err := Load(root)
	if err != nil || gotPath != rootPath || loaded.Project.Name != "root-cfg" {
		t.Fatalf("Load root = (%+v, %q, %v)", loaded, gotPath, err)
	}
	if loaded.Environment.Port != 2222 || loaded.Defaults.Tiers["fast"] != "haiku" {
		t.Fatalf("round-trip mismatch: %+v", loaded)
	}

	// Canonical .apex/config.json takes precedence over apex.config.json.
	canonCfg := &Config{Version: CurrentVersion, Project: ProjectMeta{Name: "canon-cfg"}}
	canonPath, err := Save(root, canonCfg, false)
	if err != nil {
		t.Fatalf("Save canon: %v", err)
	}
	if canonPath != filepath.Join(root, filepath.FromSlash(CanonicalRelPath)) {
		t.Fatalf("canonPath = %s", canonPath)
	}
	loaded, gotPath, err = Load(root)
	if err != nil || gotPath != canonPath || loaded.Project.Name != "canon-cfg" {
		t.Fatalf("Load canon = (%+v, %q, %v)", loaded, gotPath, err)
	}
}

func TestParseAndValidateStrict(t *testing.T) {
	home, _ := os.UserHomeDir()
	fsRoot := "/"
	if runtime.GOOS == "windows" {
		fsRoot = filepath.VolumeName(home) + `\`
	}

	cases := []struct {
		name string
		data []byte
	}{
		{"empty", []byte("")},
		{"array", []byte("[]")},
		{"null", []byte("null")},
		{"trailing", []byte(`{"version":1}{}`)},
		{"unknown field", []byte(`{"version":1,"bogus":true}`)},
		{"bad version", []byte(`{"version":2}`)},
		{"zero version", []byte(`{"version":0}`)},
		{"bad workflow", []byte(`{"version":1,"project":{"workflow":"chaos"}}`)},
		{"bad env target", []byte(`{"version":1,"environment":{"target":"docker"}}`)},
		{"port negative", []byte(`{"version":1,"environment":{"port":-1}}`)},
		{"port too high", []byte(`{"version":1,"environment":{"port":70000}}`)},
		{"control char name", []byte(`{"version":1,"project":{"name":"bad\nname"}}`)},
		{"control char tag", []byte(`{"version":1,"project":{"tags":["ok","bad\t"]}}`)},
		{"empty tier key", []byte(`{"version":1,"defaults":{"tiers":{"":"sonnet"}}}`)},
		{"empty metadata key", []byte(`{"version":1,"environment":{"metadata":{"":"v"}}}`)},
		{"fs root stateDir", mustJSON(t, map[string]any{"version": 1, "directories": map[string]string{"stateDir": fsRoot}})},
		{"tilde stateDir", []byte(`{"version":1,"directories":{"stateDir":"~"}}`)},
		{"tilde slash stateDir", []byte(`{"version":1,"directories":{"stateDir":"~/"}}`)},
		{"blank stateDir", []byte(`{"version":1,"directories":{"stateDir":"   "}}`)},
		{"oversized", bytes.Repeat([]byte("a"), MaxConfigBytes+1)},
	}
	if home != "" {
		cases = append(cases, struct {
			name string
			data []byte
		}{"bare home stateDir", mustJSON(t, map[string]any{"version": 1, "directories": map[string]string{"stateDir": home}})})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse(tc.data); !errors.Is(err, exit.Corrupt) {
				t.Fatalf("Parse(%s): err = %v, want exit.Corrupt", tc.name, err)
			}
		})
	}
}

func TestLoadRejectsOversizedAndDanglingSymlink(t *testing.T) {
	root := evalTemp(t)
	cfgDir := filepath.Join(root, ".apex")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(cfgDir, "config.json")
	if err := os.WriteFile(cfgPath, bytes.Repeat([]byte(" "), MaxConfigBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(root); !errors.Is(err, exit.Corrupt) {
		t.Fatalf("oversized Load err = %v, want exit.Corrupt", err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Remove(cfgPath)
		if err := os.Symlink(filepath.Join(root, "missing.json"), cfgPath); err != nil {
			t.Fatal(err)
		}
		if _, _, err := Load(root); !errors.Is(err, exit.Corrupt) {
			t.Fatalf("dangling symlink Load err = %v, want exit.Corrupt", err)
		}
		_ = os.Remove(cfgPath)
		if err := os.Mkdir(cfgPath, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, _, err := Load(root); !errors.Is(err, exit.Corrupt) {
			t.Fatalf("directory at .apex/config.json Load err = %v, want exit.Corrupt", err)
		}
	}
	// Directory at apex.config.json must also return exit.Corrupt.
	root2 := evalTemp(t)
	if err := os.Mkdir(filepath.Join(root2, RootRelPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(root2); !errors.Is(err, exit.Corrupt) {
		t.Fatalf("directory at apex.config.json Load err = %v, want exit.Corrupt", err)
	}
}

func TestLoadAndSaveRejectRelativeDirsResolvingToRootOrHome(t *testing.T) {
	fakeHome := evalTemp(t)
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)
	root := filepath.Join(fakeHome, "repo")
	if err := os.MkdirAll(filepath.Join(root, ".apex"), 0o755); err != nil {
		t.Fatal(err)
	}

	toRoot := strings.Repeat("../", 20)
	toRoot = strings.TrimSuffix(toRoot, "/")

	for _, field := range []string{"projectDir", "stateDir", "workersDir", "skillsDir"} {
		for _, tc := range []struct {
			name string
			val  string
		}{
			{"resolves_to_fs_root", toRoot},
			{"resolves_to_home", ".."},
		} {
			t.Run(field+"_"+tc.name, func(t *testing.T) {
				cfg := &Config{Version: CurrentVersion}
				switch field {
				case "projectDir":
					cfg.Directories.ProjectDir = tc.val
				case "stateDir":
					cfg.Directories.StateDir = tc.val
				case "workersDir":
					cfg.Directories.WorkersDir = tc.val
				case "skillsDir":
					cfg.Directories.SkillsDir = tc.val
				}
				if _, err := Save(root, cfg, false); !errors.Is(err, exit.Corrupt) {
					t.Fatalf("Save(%s=%q) err = %v, want exit.Corrupt", field, tc.val, err)
				}
				raw := mustJSON(t, cfg)
				if err := os.WriteFile(filepath.Join(root, ".apex", "config.json"), raw, 0o644); err != nil {
					t.Fatal(err)
				}
				if _, _, err := Load(root); !errors.Is(err, exit.Corrupt) {
					t.Fatalf("Load(%s=%q) err = %v, want exit.Corrupt", field, tc.val, err)
				}
			})
		}
	}
}

func TestOffloadStateRoundTripBackToDotApex(t *testing.T) {
	root := evalTemp(t)
	writeFile(t, filepath.Join(root, ".apex", "LIVE.md"), "round-trip\n", 0o644)
	writeFile(t, filepath.Join(root, ".apex", "ledger", "dev", "001.md"), "task\n", 0o644)
	ext := filepath.Join(evalTemp(t), "offloaded")

	if _, err := OffloadState(root, OffloadOptions{StateDir: ext}); err != nil {
		t.Fatalf("offload out: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".apex", "config.json")); err != nil {
		t.Fatalf("expected canonical config.json pointer to remain: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".apex", "LIVE.md")); !os.IsNotExist(err) {
		t.Fatalf("expected LIVE.md moved out of .apex")
	}

	// Move back into .apex (which still holds config.json).
	res, err := OffloadState(root, OffloadOptions{StateDir: ".apex"})
	if err != nil {
		t.Fatalf("offload back to .apex: %v", err)
	}
	if res.NewStateDir != filepath.Join(root, ".apex") {
		t.Fatalf("NewStateDir = %s", res.NewStateDir)
	}
	if b, err := os.ReadFile(filepath.Join(root, ".apex", "LIVE.md")); err != nil || string(b) != "round-trip\n" {
		t.Fatalf("restored LIVE.md = %q, %v", b, err)
	}
	cfg, _, err := Load(root)
	if err != nil {
		t.Fatalf("Load after round-trip: %v", err)
	}
	if IsOffloaded(root, cfg) {
		t.Fatal("expected IsOffloaded == false after moving back to .apex")
	}

	// If .apex holds anything else besides regular config.json, moving back must fail.
	if _, err := OffloadState(root, OffloadOptions{StateDir: filepath.Join(evalTemp(t), "offloaded2")}); err != nil {
		t.Fatalf("second offload out: %v", err)
	}
	writeFile(t, filepath.Join(root, ".apex", "user.txt"), "keep", 0o644)
	if _, err := OffloadState(root, OffloadOptions{StateDir: ".apex"}); err == nil {
		t.Fatal("offload back into .apex with extra file should fail")
	}
}

func TestResolvePathAndIsOffloaded(t *testing.T) {
	root := evalTemp(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}

	if got, err := ResolvePath(root, "custom/state"); err != nil || got != filepath.Join(root, "custom", "state") {
		t.Fatalf("relative ResolvePath = (%q, %v)", got, err)
	}
	if got, err := ResolvePath(root, "~/apex-state/demo"); err != nil || got != filepath.Join(home, "apex-state", "demo") {
		t.Fatalf("tilde ResolvePath = (%q, %v)", got, err)
	}
	for _, bad := range []string{"", "  ", "a\nb", "/", "~", "~/", home} {
		if got, err := ResolvePath(root, bad); err == nil {
			t.Errorf("ResolvePath(%q) = %q, want error", bad, got)
		}
	}

	cfg := &Config{Version: CurrentVersion, Directories: DirectoriesConfig{StateDir: ".apex"}}
	if IsOffloaded(root, cfg) {
		t.Fatal("default .apex should not be offloaded")
	}
	cfg.Directories.StateDir = "../external-state"
	if !IsOffloaded(root, cfg) {
		t.Fatal("external stateDir should be offloaded")
	}
	cfg.Directories.StateDir = ""
	cfg.Directories.WorkersDir = filepath.Join(root, ".apex", "workers")
	if IsOffloaded(root, cfg) {
		t.Fatal("default workersDir should not be offloaded")
	}
	cfg.Directories.WorkersDir = filepath.Join(evalTemp(t), "workers")
	if !IsOffloaded(root, cfg) {
		t.Fatal("external workersDir should be offloaded")
	}
}

func TestOffloadStateMoveAndRootFile(t *testing.T) {
	root := evalTemp(t)
	oldState := filepath.Join(root, ".apex")
	writeFile(t, filepath.Join(oldState, "ledger", "main", "001.md"), "item one\n", 0o644)
	writeFile(t, filepath.Join(oldState, "workers", "001.json"), `{"id":"001"}`, 0o600)
	writeFile(t, filepath.Join(oldState, "LIVE.md"), "live\n", 0o644)

	// Start with canonical .apex/config.json.
	if _, err := Save(root, &Config{
		Version: CurrentVersion,
		Project: ProjectMeta{Name: "demo", Workflow: WorkflowMonoHarness},
	}, false); err != nil {
		t.Fatal(err)
	}

	newState := filepath.Join(evalTemp(t), "state")
	newWorkers := filepath.Join(evalTemp(t), "workers")

	res, err := OffloadState(root, OffloadOptions{
		StateDir:   newState,
		WorkersDir: newWorkers,
		CopyOnly:   false,
		RootFile:   true,
	})
	if err != nil {
		t.Fatalf("OffloadState: %v", err)
	}
	if res.ConfigPath != filepath.Join(root, RootRelPath) {
		t.Fatalf("ConfigPath = %s, want root file", res.ConfigPath)
	}
	if res.CopiedFiles != 3 {
		t.Fatalf("CopiedFiles = %d, want 3", res.CopiedFiles)
	}
	if _, err := os.Stat(filepath.Join(root, ".apex", "config.json")); !os.IsNotExist(err) {
		t.Fatalf("stale .apex/config.json should be removed when moving to root file")
	}
	// Verify files arrived and workers were not duplicated inside newState/workers.
	if b, err := os.ReadFile(filepath.Join(newState, "ledger", "main", "001.md")); err != nil || string(b) != "item one\n" {
		t.Fatalf("migrated ledger missing: %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(newState, "workers")); !os.IsNotExist(err) {
		t.Fatalf("workers should not be duplicated under newState/workers")
	}
	wPath := filepath.Join(newWorkers, "001.json")
	info, err := os.Stat(wPath)
	if err != nil {
		t.Fatalf("migrated worker missing: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("worker perm = %o, want 600", info.Mode().Perm())
	}
	// Old files should be gone after move.
	if _, err := os.Stat(filepath.Join(oldState, "LIVE.md")); !os.IsNotExist(err) {
		t.Fatalf("old LIVE.md should have been removed after move")
	}
	cfg, cfgPath, err := Load(root)
	if err != nil || cfgPath != filepath.Join(root, RootRelPath) {
		t.Fatalf("Load after offload = (%v, %s, %v)", cfg, cfgPath, err)
	}
	if !IsOffloaded(root, cfg) || cfg.Directories.StateDir != newState || cfg.Directories.WorkersDir != newWorkers {
		t.Fatalf("unexpected saved config: %+v", cfg)
	}
}

func TestOffloadStateCopyOnlyKeepsSourceAndCanonicalConfig(t *testing.T) {
	root := evalTemp(t)
	oldState := filepath.Join(root, ".apex")
	writeFile(t, filepath.Join(oldState, "LIVE.md"), "live\n", 0o644)
	if _, err := Save(root, &Config{Version: CurrentVersion}, false); err != nil {
		t.Fatal(err)
	}
	newState := filepath.Join(evalTemp(t), "state-copy")
	res, err := OffloadState(root, OffloadOptions{StateDir: newState, CopyOnly: true})
	if err != nil {
		t.Fatalf("OffloadState copy-only: %v", err)
	}
	if !res.CopyOnly || res.ConfigPath != filepath.Join(root, filepath.FromSlash(CanonicalRelPath)) {
		t.Fatalf("unexpected result: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(oldState, "LIVE.md")); err != nil {
		t.Fatalf("copy-only removed source file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(newState, "config.json")); !os.IsNotExist(err) {
		t.Fatalf("canonical config.json should not be copied into offloaded state dir")
	}
	if _, err := os.Stat(filepath.Join(newState, "LIVE.md")); err != nil {
		t.Fatalf("copied LIVE.md missing: %v", err)
	}
}

func TestOffloadStateSafetyGuards(t *testing.T) {
	root := evalTemp(t)
	oldState := filepath.Join(root, ".apex")
	writeFile(t, filepath.Join(oldState, "LIVE.md"), "keep\n", 0o644)

	nonEmpty := evalTemp(t)
	writeFile(t, filepath.Join(nonEmpty, "user.txt"), "do not touch\n", 0o644)

	badTargets := []struct {
		name string
		dir  string
	}{
		{"empty", ""},
		{"same", oldState},
		{"descendant", filepath.Join(oldState, "sub")},
		{"ancestor", root},
		{"root", "/"},
		{"home", "~"},
		{"non-empty", nonEmpty},
	}
	for _, tc := range badTargets {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := OffloadState(root, OffloadOptions{StateDir: tc.dir}); err == nil {
				t.Fatalf("OffloadState(%q) succeeded, want error", tc.dir)
			}
		})
	}

	// Ensure user data in nonEmpty and source data in oldState remain untouched.
	if b, err := os.ReadFile(filepath.Join(nonEmpty, "user.txt")); err != nil || string(b) != "do not touch\n" {
		t.Fatalf("non-empty dir was altered: %q, %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(oldState, "LIVE.md")); err != nil || string(b) != "keep\n" {
		t.Fatalf("old state was altered: %q, %v", b, err)
	}

	// Target symlink must be rejected.
	if runtime.GOOS != "windows" {
		linkTarget := evalTemp(t)
		linkPath := filepath.Join(evalTemp(t), "link")
		if err := os.Symlink(linkTarget, linkPath); err != nil {
			t.Fatal(err)
		}
		if _, err := OffloadState(root, OffloadOptions{StateDir: linkPath}); err == nil {
			t.Fatal("OffloadState to symlink succeeded, want error")
		}
	}
}

func TestOffloadStateRejectsEscapingSymlinkAndRollsBack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}
	root := evalTemp(t)
	outside := evalTemp(t)
	secret := filepath.Join(outside, "secret.txt")
	writeFile(t, secret, "secret", 0o644)

	oldState := filepath.Join(root, ".apex")
	writeFile(t, filepath.Join(oldState, "LIVE.md"), "ok\n", 0o644)
	if err := os.Symlink(secret, filepath.Join(oldState, "escape")); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(evalTemp(t), "dest")
	if _, err := OffloadState(root, OffloadOptions{StateDir: target}); !errors.Is(err, exit.Corrupt) {
		t.Fatalf("escaping symlink err = %v, want exit.Corrupt", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("failed offload should roll back created target %s", target)
	}
	if _, err := os.Stat(filepath.Join(oldState, "LIVE.md")); err != nil {
		t.Fatalf("failed offload removed source file: %v", err)
	}
	if _, ok := Find(root); ok {
		t.Fatal("failed offload must not write config file")
	}
}

func TestOffloadStateRejectsCircularAndChainedDanglingSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	t.Run("self_circular", func(t *testing.T) {
		root := evalTemp(t)
		oldState := filepath.Join(root, ".apex")
		if err := os.MkdirAll(oldState, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("self", filepath.Join(oldState, "self")); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(evalTemp(t), "dest")
		if _, err := OffloadState(root, OffloadOptions{StateDir: target}); !errors.Is(err, exit.Corrupt) {
			t.Fatalf("self circular symlink err = %v, want exit.Corrupt", err)
		}
	})

	t.Run("mutual_circular", func(t *testing.T) {
		root := evalTemp(t)
		oldState := filepath.Join(root, ".apex")
		if err := os.MkdirAll(oldState, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("b", filepath.Join(oldState, "a")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("a", filepath.Join(oldState, "b")); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(evalTemp(t), "dest")
		if _, err := OffloadState(root, OffloadOptions{StateDir: target}); !errors.Is(err, exit.Corrupt) {
			t.Fatalf("mutual circular symlink err = %v, want exit.Corrupt", err)
		}
	})

	t.Run("chained_dangling_escape", func(t *testing.T) {
		root := evalTemp(t)
		oldState := filepath.Join(root, ".apex")
		if err := os.MkdirAll(filepath.Join(oldState, "workers"), 0o755); err != nil {
			t.Fatal(err)
		}
		outsideMissing := filepath.Join(evalTemp(t), "nonexistent_victim_dir")
		if err := os.Symlink(outsideMissing, filepath.Join(oldState, "workers", "esc")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("workers", "esc", "foo"), filepath.Join(oldState, "a_link")); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(evalTemp(t), "dest")
		if _, err := OffloadState(root, OffloadOptions{StateDir: target}); !errors.Is(err, exit.Corrupt) {
			t.Fatalf("chained dangling escaping symlink err = %v, want exit.Corrupt", err)
		}
	})

	t.Run("chained_dangling_relative_escape", func(t *testing.T) {
		root := evalTemp(t)
		oldState := filepath.Join(root, ".apex")
		if err := os.MkdirAll(oldState, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../../nonexistent_outside", filepath.Join(oldState, "sub")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("sub/foo", filepath.Join(oldState, "link")); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(evalTemp(t), "dest")
		if _, err := OffloadState(root, OffloadOptions{StateDir: target}); !errors.Is(err, exit.Corrupt) {
			t.Fatalf("chained dangling relative escape err = %v, want exit.Corrupt", err)
		}
	})
}

func TestOffloadStatePreservesInternalRelativeSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}
	root := evalTemp(t)
	oldState := filepath.Join(root, ".apex")
	writeFile(t, filepath.Join(oldState, "target.txt"), "hello", 0o644)
	if err := os.Symlink("target.txt", filepath.Join(oldState, "link.txt")); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(evalTemp(t), "dest")
	if _, err := OffloadState(root, OffloadOptions{StateDir: dest}); err != nil {
		t.Fatalf("OffloadState internal symlink: %v", err)
	}
	got, err := os.Readlink(filepath.Join(dest, "link.txt"))
	if err != nil || got != "target.txt" {
		t.Fatalf("Readlink = (%q, %v), want target.txt", got, err)
	}
}

func TestOffloadStateSecondHopMovesFromPreviousOffload(t *testing.T) {
	root := evalTemp(t)
	writeFile(t, filepath.Join(root, ".apex", "LIVE.md"), "hop\n", 0o644)
	hop1 := filepath.Join(evalTemp(t), "hop1")
	hop2 := filepath.Join(evalTemp(t), "hop2")
	if _, err := OffloadState(root, OffloadOptions{StateDir: hop1}); err != nil {
		t.Fatalf("hop1: %v", err)
	}
	res, err := OffloadState(root, OffloadOptions{StateDir: hop2})
	if err != nil {
		t.Fatalf("hop2: %v", err)
	}
	if res.OldStateDir != hop1 || res.NewStateDir != hop2 {
		t.Fatalf("unexpected hop2 dirs: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(hop2, "LIVE.md")); err != nil {
		t.Fatalf("hop2 LIVE.md missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(hop1, "LIVE.md")); !os.IsNotExist(err) {
		t.Fatalf("hop1 LIVE.md should be removed after second hop")
	}
	if !strings.HasSuffix(res.ConfigPath, filepath.FromSlash(CanonicalRelPath)) {
		t.Fatalf("unexpected config path: %s", res.ConfigPath)
	}
}

func TestEnvironmentSecurityValidation(t *testing.T) {
	validFP := "SHA256:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU"
	forward := true
	headless := false

	okCfg := &Config{
		Version: CurrentVersion,
		Environment: EnvironmentConfig{
			Target:          EnvRemote,
			Distro:          "Ubuntu-24.04",
			VMName:          "apex-dev_1",
			Host:            "[::1]",
			User:            "dev",
			Port:            2222,
			WorkDir:         "/workspace/apex",
			Mounts:          []string{"./sub:/workspace/sub:rw"},
			CredentialID:    "cred_ssh_01",
			HostKeyPolicy:   HostKeyPinned,
			KnownHostsPath:  "~/.ssh/known_hosts",
			HostFingerprint: validFP,
			ForwardMCP:      &forward,
			AutoStart:       true,
			Headless:        &headless,
			EnvAllowlist:    []string{"GOFLAGS", "APEX_MODE", "NODE_ENV"},
		},
	}
	if _, err := Parse(mustJSON(t, okCfg)); err != nil {
		t.Fatalf("valid extended env config rejected: %v", err)
	}

	// Helpers directly.
	if !ValidHostKeyPolicy("") || !ValidHostKeyPolicy(HostKeyAcceptNew) ||
		!ValidHostKeyPolicy(HostKeyStrict) || !ValidHostKeyPolicy(HostKeyPinned) ||
		ValidHostKeyPolicy("ignore") {
		t.Fatal("ValidHostKeyPolicy mismatch")
	}
	for _, bad := range []string{"-oProxyCommand=id", "foo;id", "a|b", "a&b", "$(id)", "`id`", "a b", "a\nb", "a\"b", "a'b", "a\\b", "a<b", "a>b", "a(b)", "a..b", "foo@bar"} {
		if err := ValidateEnvIdentifier("environment.distro", bad); !errors.Is(err, exit.Corrupt) {
			t.Errorf("ValidateEnvIdentifier(distro, %q) err = %v, want exit.Corrupt", bad, err)
		}
	}
	if err := ValidateEnvIdentifier("environment.vmName", "vm@evil"); !errors.Is(err, exit.Corrupt) {
		t.Errorf("vmName with '@' should be rejected, got err = %v", err)
	}
	if err := ValidateEnvIdentifier("environment.distro", "[::1]"); !errors.Is(err, exit.Corrupt) {
		t.Errorf("brackets should only be allowed on host fields, got err = %v", err)
	}
	if err := ValidateEnvIdentifier("environment.host", "[2001:db8::1]"); err != nil {
		t.Errorf("IPv6 host rejected: %v", err)
	}
	for _, badHost := range []string{"user@host", "host/path", "host~1", "host+1", "[not-ipv6]", "[127.0.0.1]", "a[b]", "[[::1]]", "host..local"} {
		if err := ValidateEnvIdentifier("environment.host", badHost); !errors.Is(err, exit.Corrupt) {
			t.Errorf("ValidateEnvIdentifier(host, %q) err = %v, want exit.Corrupt", badHost, err)
		}
	}
	for _, bad := range []string{"relative", "/", "///", "/a/../b", "/a\nb"} {
		if err := ValidateGuestWorkDir(bad); !errors.Is(err, exit.Corrupt) {
			t.Errorf("ValidateGuestWorkDir(%q) err = %v, want exit.Corrupt", bad, err)
		}
	}
	for _, blocked := range []string{
		"ANTHROPIC_API_KEY", "anthropic_api_key", "ANTHROPIC_AUTH_TOKEN",
		"OPENAI_API_KEY", "CODEX_API_KEY", "GEMINI_API_KEY",
		"GOOGLE_API_KEY", "GOOGLE_GENAI_API_KEY", "CLAUDE_API_KEY",
		"ANTIGRAVITY_API_KEY", "XAI_API_KEY", "OPENROUTER_API_KEY",
		"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN",
		"GITHUB_TOKEN", "GH_TOKEN", "NPM_TOKEN",
		"SSH_AUTH_SOCK", "SSH_AGENT_PID", "SSH_ASKPASS", "SSH_ASKPASS_REQUIRE",
		"GIT_ASKPASS", "GIT_SSH_COMMAND",
		"BASH_ENV", "ENV", "PROMPT_COMMAND",
		"LD_PRELOAD", "LD_LIBRARY_PATH", "DYLD_INSERT_LIBRARIES",
		"DYLD_LIBRARY_PATH", "DYLD_FRAMEWORK_PATH", "WSLENV",
		"1BAD", "FOO-BAR", "",
	} {
		if err := ValidateEnvVarAllowlistEntry(blocked); !errors.Is(err, exit.Corrupt) {
			t.Errorf("ValidateEnvVarAllowlistEntry(%q) err = %v, want exit.Corrupt", blocked, err)
		}
	}

	// Config.Validate checks.
	badConfigs := []struct {
		name string
		env  EnvironmentConfig
	}{
		{"bad host key policy", EnvironmentConfig{HostKeyPolicy: "no"}},
		{"pinned missing fp", EnvironmentConfig{HostKeyPolicy: HostKeyPinned}},
		{"bad fp format", EnvironmentConfig{HostKeyPolicy: HostKeyPinned, HostFingerprint: "MD5:abc"}},
		{"bad fp with strict", EnvironmentConfig{HostKeyPolicy: HostKeyStrict, HostFingerprint: "bad"}},
		{"raw pem in cred id", EnvironmentConfig{CredentialID: "-----BEGINOPENSSHPRIVATEKEY-----"}},
		{"space in cred id", EnvironmentConfig{CredentialID: "cred id"}},
		{"bad distro flag", EnvironmentConfig{Distro: "--exec"}},
		{"bad vm shell", EnvironmentConfig{VMName: "vm;reboot"}},
		{"bad user", EnvironmentConfig{User: "root$(id)"}},
		{"bad workdir", EnvironmentConfig{WorkDir: "/work/../etc"}},
		{"root known hosts", EnvironmentConfig{KnownHostsPath: "/"}},
		{"blocked env var", EnvironmentConfig{EnvAllowlist: []string{"ANTHROPIC_API_KEY"}}},
		{"sensitive mount", EnvironmentConfig{Mounts: []string{"/etc:/etc-copy"}}},
	}
	for _, tc := range badConfigs {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &Config{Version: CurrentVersion, Environment: tc.env}
			if _, err := Parse(mustJSON(t, cfg)); !errors.Is(err, exit.Corrupt) {
				t.Fatalf("Parse(%s) err = %v, want exit.Corrupt", tc.name, err)
			}
		})
	}
}

func writeFile(t *testing.T, p, content string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
