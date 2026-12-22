package shell

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"apex/app/internal/envexec"
	"apex/internal/config"
)

func TestInspectProjectPath(t *testing.T) {
	isolateGit(t)
	parent := realTemp(t)
	repoDir := filepath.Join(parent, "My Cool App")
	gitRepoAt(t, repoDir)
	writeT(t, filepath.Join(repoDir, ".agents", "skills", "orch", "SKILL.md"), orchSkill)
	writeT(t, filepath.Join(repoDir, ".apex", "ledger", "orch", "001.md"), "---\nid: 1\ntitle: hi\nkind: task\nstatus: open\ncreated: 2026-01-01\n---\n\nbody\n")

	offloadRoot := filepath.Join(realTemp(t), "offloads")
	projectsRoot := filepath.Join(realTemp(t), "projects")
	store := newStateStore(t.TempDir(), t.Logf)
	t.Cleanup(store.Close)
	if err := store.SaveUIPrefs(UIPrefs{
		Theme:              ThemeDarkTUI,
		FontSize:           13,
		DefaultProjectsDir: projectsRoot,
		DefaultOffloadRoot: offloadRoot,
	}); err != nil {
		t.Fatal(err)
	}

	reg, _ := newTestRegistry(t)
	reg.AttachStore(store)
	ws, err := reg.Add(AddWorkspaceRequest{Roots: []string{repoDir}})
	if err != nil {
		t.Fatal(err)
	}
	sm := NewSessionManager(&recorder{}, reg)
	t.Cleanup(sm.Shutdown)
	svc := NewWorkspaceService(reg, sm)

	// Reject filesystem root & non-directory.
	if _, err := svc.InspectProjectPath("/"); err == nil {
		t.Fatal("expected filesystem root inspection rejected")
	}
	if _, err := svc.InspectProjectPath(filepath.Join(parent, "missing")); err == nil {
		t.Fatal("expected missing dir rejected")
	}
	if _, err := svc.InspectProjectPath("rel/path"); err == nil {
		t.Fatal("expected relative path rejected")
	}

	insp, err := svc.InspectProjectPath(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	if !insp.IsGit || insp.Root != repoDir || !insp.HasApex || insp.Layout != "apex" {
		t.Fatalf("unexpected inspection: %+v", insp)
	}
	if len(insp.Agents) != 1 || insp.Agents[0] != "orch" {
		t.Fatalf("agents = %v, want [orch]", insp.Agents)
	}
	if insp.AlreadyRegisteredID != ws.ID {
		t.Fatalf("alreadyRegisteredId = %q, want %q", insp.AlreadyRegisteredID, ws.ID)
	}
	if insp.DefaultProjectsDir != projectsRoot || insp.DefaultOffloadRoot != offloadRoot {
		t.Fatalf("default dirs = %+v", insp)
	}
	if insp.SuggestedOffloadDir != filepath.Join(offloadRoot, "my-cool-app") {
		t.Fatalf("suggestedOffloadDir = %q", insp.SuggestedOffloadDir)
	}

	// Corrupt config surfaces configError cleanly.
	writeT(t, filepath.Join(repoDir, ".apex", "config.json"), "{not-json")
	inspCorrupt, err := svc.InspectProjectPath(repoDir)
	if err != nil {
		t.Fatalf("InspectProjectPath should not crash on corrupt config: %v", err)
	}
	if !inspCorrupt.HasConfig || inspCorrupt.ConfigError == "" {
		t.Fatalf("expected hasConfig + configError, got %+v", inspCorrupt)
	}
}

func TestOnboardProjectExistingOffloadedNewAndClone(t *testing.T) {
	isolateGit(t)
	projectsRoot := filepath.Join(realTemp(t), "projects")
	mkdir(t, projectsRoot)
	offloadRoot := filepath.Join(realTemp(t), "offloads")

	store := newStateStore(t.TempDir(), t.Logf)
	t.Cleanup(store.Close)
	if err := store.SaveUIPrefs(UIPrefs{
		Theme:              ThemeDarkTUI,
		FontSize:           13,
		DefaultProjectsDir: projectsRoot,
		DefaultOffloadRoot: offloadRoot,
	}); err != nil {
		t.Fatal(err)
	}

	reg, rec := newTestRegistry(t)
	reg.AttachStore(store)
	sm := NewSessionManager(rec, reg)
	t.Cleanup(sm.Shutdown)
	svc := NewWorkspaceService(reg, sm)

	// 1. Existing project with state migration to offloaded dir + root config file.
	existing := filepath.Join(realTemp(t), "legacy-proj")
	gitRepoAt(t, existing)
	writeT(t, filepath.Join(existing, ".apex", "ledger", "orch", "001.md"), "---\nid: 1\ntitle: item\nkind: task\nstatus: open\ncreated: 2026-01-01\n---\n\nbody\n")
	targetOffload := filepath.Join(offloadRoot, "legacy-proj")

	res, err := svc.OnboardProject(OnboardProjectRequest{
		Source:               "existing",
		Path:                 existing,
		StateMode:            "offloaded",
		OffloadStateDir:      targetOffload,
		RootConfigFile:       true,
		MigrateExistingState: true,
		WriteConfig:          true,
		Workflow:             config.WorkflowMonoHarness,
		DefaultHarness:       "claude",
		Environment:          config.EnvironmentConfig{Target: config.EnvTart, VMName: "dev-vm"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Offloaded || res.MigratedFiles == 0 || res.ConfigPath != filepath.Join(existing, "apex.config.json") {
		t.Fatalf("existing onboard result = %+v", res)
	}
	if res.ResolvedStateDir != targetOffload || res.Workspace.EnvTarget != config.EnvTart || !res.Workspace.Offloaded {
		t.Fatalf("existing onboard workspace = %+v", res)
	}
	if res.NeedsApexInit || !strings.Contains(res.ApexInitPrompt, "/apex-init") {
		t.Fatalf("expected existing repo with ledger item to have NeedsApexInit=false, got %+v", res)
	}

	// 2. New project under defaultProjectsDir with git init.
	newRes, err := svc.OnboardProject(OnboardProjectRequest{
		Source:      "new",
		Name:        "fresh-app",
		InitGit:     true,
		StateMode:   "local",
		WriteConfig: true,
		Workflow:    config.WorkflowMultiHarness,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !newRes.NeedsApexInit || !strings.Contains(newRes.ApexInitPrompt, "/apex-init") {
		t.Fatalf("expected new project to have NeedsApexInit=true and prompt, got %+v", newRes)
	}
	wantNew := filepath.Join(projectsRoot, "fresh-app")
	if newRes.Root != wantNew {
		t.Fatalf("new project root = %q, want %q", newRes.Root, wantNew)
	}
	if _, err := os.Stat(filepath.Join(wantNew, ".git")); err != nil {
		t.Fatalf("expected git init .git dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wantNew, ".apex", "config.json")); err != nil {
		t.Fatalf("expected .apex/config.json: %v", err)
	}

	// Refuse traversal folder name and non-empty existing directory for source=new.
	if _, err := svc.OnboardProject(OnboardProjectRequest{Source: "new", Name: "../escape", StateMode: "local"}); err == nil {
		t.Fatal("expected traversal folder name rejected")
	}
	nonEmpty := filepath.Join(projectsRoot, "non-empty")
	writeT(t, filepath.Join(nonEmpty, "keep.txt"), "hello")
	if _, err := svc.OnboardProject(OnboardProjectRequest{Source: "new", Name: "non-empty", StateMode: "local"}); err == nil {
		t.Fatal("expected non-empty dir rejected for source=new")
	}

	// 3. Clone rejects flag-prefixed URL and uses defaultProjectsDir for a local git repo.
	if _, err := svc.OnboardProject(OnboardProjectRequest{Source: "clone", CloneURL: "--upload-pack=evil"}); err == nil {
		t.Fatal("expected flag-prefixed URL rejected")
	}
	if _, err := svc.CloneWorkspace(CloneWorkspaceRequest{URL: "-bad"}); err == nil {
		t.Fatal("expected CloneWorkspace to reject flag-prefixed URL")
	}

	srcRepo := filepath.Join(realTemp(t), "upstream")
	gitRepoAt(t, srcRepo)
	writeT(t, filepath.Join(srcRepo, "README.md"), "hi\n")
	gitT(t, srcRepo, "add", "README.md")
	gitT(t, srcRepo, "commit", "-q", "-m", "init")

	clonedEntry, err := svc.CloneWorkspace(CloneWorkspaceRequest{URL: "file://" + srcRepo})
	if err != nil {
		t.Fatal(err)
	}
	if clonedEntry.Roots[0] != filepath.Join(projectsRoot, "upstream") {
		t.Fatalf("CloneWorkspace did not use defaultProjectsDir: %+v", clonedEntry)
	}
	// Verify clone via OnboardProject works with custom name.
	cloneRes, err := svc.OnboardProject(OnboardProjectRequest{
		Source:      "clone",
		CloneURL:    "file://" + srcRepo,
		Name:        "cloned-copy",
		StateMode:   "local",
		WriteConfig: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if cloneRes.Root != filepath.Join(projectsRoot, "cloned-copy") {
		t.Fatalf("cloned root = %q", cloneRes.Root)
	}
}

func TestRelocateWorkspaceGuardsCopyMoveAndRelink(t *testing.T) {
	isolateGit(t)
	base := realTemp(t)
	wsRoot := filepath.Join(base, "proj")
	gitRepoAt(t, wsRoot)
	writeT(t, filepath.Join(wsRoot, "hello.txt"), "world")
	if err := os.Chmod(filepath.Join(wsRoot, "hello.txt"), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Save(wsRoot, &config.Config{
		Version:     config.CurrentVersion,
		Directories: config.DirectoriesConfig{ProjectDir: wsRoot},
	}, false); err != nil {
		t.Fatal(err)
	}
	// Add internal relative symlink.
	internalLink := filepath.Join(wsRoot, "hello-link.txt")
	if err := os.Symlink("hello.txt", internalLink); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	rec := &recorder{}
	reg := NewWorkspaceRegistry(rec)
	reg.branch = func(string) string { return "main" }
	ws, err := reg.Add(AddWorkspaceRequest{Roots: []string{wsRoot}})
	if err != nil {
		t.Fatal(err)
	}
	multiA, multiB := filepath.Join(base, "ma"), filepath.Join(base, "mb")
	mkdir(t, multiA)
	mkdir(t, multiB)
	multiWS, err := reg.Add(AddWorkspaceRequest{Name: "multi", Roots: []string{multiA, multiB}})
	if err != nil {
		t.Fatal(err)
	}

	sm := NewSessionManager(rec, reg)
	sm.lookup = fakeLookup
	sm.branch = func(string) string { return "main" }
	t.Cleanup(sm.Shutdown)
	svc := NewWorkspaceService(reg, sm)

	// Guard: multi-root rejected.
	if _, err := svc.RelocateWorkspace(RelocateWorkspaceRequest{
		WorkspaceID: multiWS.ID,
		TargetDir:   filepath.Join(base, "dest-multi"),
		Mode:        "move",
	}); err == nil {
		t.Fatal("expected multi-root relocation refused")
	}

	// Guard: fs root, same dir, overlap rejected.
	for _, target := range []string{"/", wsRoot, filepath.Join(wsRoot, "sub")} {
		if _, err := svc.RelocateWorkspace(RelocateWorkspaceRequest{
			WorkspaceID: ws.ID,
			TargetDir:   target,
			Mode:        "copy",
		}); err == nil {
			t.Fatalf("expected target %q rejected", target)
		}
	}

	// Guard: active thread refuses relocation.
	th := createThread(t, sm, CreateThreadRequest{WorkspaceID: ws.ID, Harness: "fake"})
	waitThreadState(t, sm, th.ThreadID, StateIdle)
	if _, err := svc.RelocateWorkspace(RelocateWorkspaceRequest{
		WorkspaceID: ws.ID,
		TargetDir:   filepath.Join(base, "copied-proj"),
		Mode:        "move",
	}); !errors.Is(err, ErrWorkspaceInUse) {
		t.Fatalf("expected ErrWorkspaceInUse for active thread, got %v", err)
	}

	// Stop thread so relocation is allowed and cwd migrates.
	if err := sm.StopThread(th.ThreadID); err != nil {
		t.Fatal(err)
	}
	waitThreadState(t, sm, th.ThreadID, StateStopped)

	// Guard: non-empty destination rejected for copy/move.
	nonEmpty := filepath.Join(base, "occupied")
	writeT(t, filepath.Join(nonEmpty, "keep.txt"), "data")
	if _, err := svc.RelocateWorkspace(RelocateWorkspaceRequest{
		WorkspaceID: ws.ID,
		TargetDir:   nonEmpty,
		Mode:        "copy",
	}); err == nil {
		t.Fatal("expected non-empty destination rejected")
	}

	// 1. Copy succeeds, preserves mode & internal symlink, migrates stopped thread cwd, updates config projectDir.
	copyDest := filepath.Join(base, "copied-proj")
	copyRes, err := svc.RelocateWorkspace(RelocateWorkspaceRequest{
		WorkspaceID:  ws.ID,
		TargetDir:    copyDest,
		Mode:         "copy",
		UpdateConfig: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if copyRes.Moved || copyRes.NewRoot != copyDest || copyRes.UpdatedThreads != 1 {
		t.Fatalf("copy result = %+v", copyRes)
	}
	if fi, err := os.Stat(filepath.Join(copyDest, "hello.txt")); err != nil || fi.Mode().Perm() != 0o640 {
		t.Fatalf("copied file perm mismatch: %v, %+v", err, fi)
	}
	if linkTarget, err := os.Readlink(filepath.Join(copyDest, "hello-link.txt")); err != nil || linkTarget != "hello.txt" {
		t.Fatalf("copied symlink mismatch: target=%q err=%v", linkTarget, err)
	}
	if cfg, _, err := config.Load(copyDest); err != nil || cfg.Directories.ProjectDir != copyDest {
		t.Fatalf("expected config projectDir updated to %q, got %+v err=%v", copyDest, cfg, err)
	}
	snap, err := sm.Snapshot(th.ThreadID)
	if err != nil || snap.Cwd != copyDest {
		t.Fatalf("thread cwd not migrated: %+v err=%v", snap, err)
	}

	// 2. Relink back to original root.
	relinkRes, err := svc.RelocateWorkspace(RelocateWorkspaceRequest{
		WorkspaceID: ws.ID,
		TargetDir:   wsRoot,
		Mode:        "relink",
	})
	if err != nil {
		t.Fatal(err)
	}
	if relinkRes.NewRoot != wsRoot || relinkRes.UpdatedThreads != 1 {
		t.Fatalf("relink result = %+v", relinkRes)
	}

	// 3. Move using targetIsParent=true moves directory and updates workspace & thread.
	newParent := filepath.Join(base, "moved-parent")
	mkdir(t, newParent)
	moveRes, err := svc.RelocateWorkspace(RelocateWorkspaceRequest{
		WorkspaceID:    ws.ID,
		TargetDir:      newParent,
		TargetIsParent: true,
		Mode:           "move",
		UpdateConfig:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	wantMoved := filepath.Join(newParent, "proj")
	if !moveRes.Moved || moveRes.NewRoot != wantMoved || moveRes.UpdatedThreads != 1 {
		t.Fatalf("move result = %+v", moveRes)
	}
	if _, err := os.Stat(wsRoot); !os.IsNotExist(err) {
		t.Fatalf("expected old root moved away, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(wantMoved, "hello.txt")); err != nil {
		t.Fatalf("expected moved file present: %v", err)
	}

	// 4. Escaping symlink is rejected by copyDirTreeSafe without leaving partial target behind.
	outsideFile := filepath.Join(base, "secret.txt")
	writeT(t, outsideFile, "secret")
	if err := os.Symlink(outsideFile, filepath.Join(wantMoved, "escape-link")); err != nil {
		t.Fatal(err)
	}
	escDest := filepath.Join(base, "esc-dest")
	if _, err := svc.RelocateWorkspace(RelocateWorkspaceRequest{
		WorkspaceID: ws.ID,
		TargetDir:   escDest,
		Mode:        "copy",
	}); err == nil {
		t.Fatal("expected escaping symlink rejected")
	}
	if _, err := os.Stat(escDest); !os.IsNotExist(err) {
		t.Fatalf("expected rolled-back escaping copy target, err=%v", err)
	}

	// 5. Circular symlink is rejected cleanly without leaving partial target behind.
	_ = os.Remove(filepath.Join(wantMoved, "escape-link"))
	if err := os.Symlink("loop-b", filepath.Join(wantMoved, "loop-a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("loop-a", filepath.Join(wantMoved, "loop-b")); err != nil {
		t.Fatal(err)
	}
	loopDest := filepath.Join(base, "loop-dest")
	if _, err := svc.RelocateWorkspace(RelocateWorkspaceRequest{
		WorkspaceID: ws.ID,
		TargetDir:   loopDest,
		Mode:        "copy",
	}); err == nil {
		t.Fatal("expected circular symlink rejected")
	}
	if _, err := os.Stat(loopDest); !os.IsNotExist(err) {
		t.Fatalf("expected rolled-back circular copy target, err=%v", err)
	}
}

func TestRelocateMultiLevelSymlinkOverlapReadOnlyEXDEVAndLocking(t *testing.T) {
	isolateGit(t)
	base := realTemp(t)
	wsRoot := filepath.Join(base, "proj")
	gitRepoAt(t, wsRoot)

	// Create a read-only subdir (0555) containing a read-only file (0444).
	roDir := filepath.Join(wsRoot, "readonly")
	mkdir(t, roDir)
	roFile := filepath.Join(roDir, "locked.txt")
	if err := os.WriteFile(roFile, []byte("immutable"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(roDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(roDir, 0o755)
		_ = os.Chmod(roFile, 0o644)
	})

	storeDir := t.TempDir()
	store := newStateStore(storeDir, t.Logf)
	t.Cleanup(store.Close)
	rec := &recorder{}
	reg := NewWorkspaceRegistry(rec)
	reg.AttachStore(store)
	ws, err := reg.Add(AddWorkspaceRequest{Roots: []string{wsRoot}})
	if err != nil {
		t.Fatal(err)
	}
	sm := NewSessionManager(rec, reg)
	sm.lookup = fakeLookup
	sm.branch = func(string) string { return "main" }
	sm.AttachStore(store)
	t.Cleanup(sm.Shutdown)
	svc := NewWorkspaceService(reg, sm)

	// 1. Multi-level non-existent path through symlink to root must be rejected as overlapping.
	symToRoot := filepath.Join(base, "proj-link")
	if err := os.Symlink(wsRoot, symToRoot); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := svc.RelocateWorkspace(RelocateWorkspaceRequest{
		WorkspaceID: ws.ID,
		TargetDir:   filepath.Join(symToRoot, "a", "b"),
		Mode:        "copy",
	}); err == nil {
		t.Fatal("expected multi-level symlinked overlap rejected")
	}

	// 2. Copy preserves 0555 dir and 0444 file without EACCES.
	copyRO := filepath.Join(base, "copy-ro")
	if _, err := svc.RelocateWorkspace(RelocateWorkspaceRequest{
		WorkspaceID: ws.ID,
		TargetDir:   copyRO,
		Mode:        "copy",
	}); err != nil {
		t.Fatalf("copy with 0555 dir failed: %v", err)
	}
	t.Cleanup(func() { _ = removeTreeForce(copyRO) })
	if fi, err := os.Stat(filepath.Join(copyRO, "readonly")); err != nil || fi.Mode().Perm() != 0o555 {
		t.Fatalf("expected copied dir perm 0555, got err=%v fi=%+v", err, fi)
	}
	if fi, err := os.Stat(filepath.Join(copyRO, "readonly", "locked.txt")); err != nil || fi.Mode().Perm() != 0o444 {
		t.Fatalf("expected copied file perm 0444, got err=%v fi=%+v", err, fi)
	}

	// 3. Create & stop a thread, then simulate EXDEV move and verify state flushed before deleting oldRoot.
	th := createThread(t, sm, CreateThreadRequest{WorkspaceID: ws.ID, Harness: "fake"})
	waitThreadState(t, sm, th.ThreadID, StateIdle)
	if err := sm.StopThread(th.ThreadID); err != nil {
		t.Fatal(err)
	}
	waitThreadState(t, sm, th.ThreadID, StateStopped)

	// Guard against concurrent CreateThread / ResumeThread / RestartThread / RemoveWorkspace / RelocateWorkspace.
	release, err := sm.BeginWorkspaceRelocation(ws.ID)
	if err != nil {
		t.Fatalf("BeginWorkspaceRelocation failed: %v", err)
	}
	if _, err := sm.CreateThread(CreateThreadRequest{WorkspaceID: ws.ID, Harness: "fake"}); !errors.Is(err, ErrWorkspaceInUse) {
		t.Fatalf("expected CreateThread refused during relocation, got %v", err)
	}
	if _, err := sm.ResumeThread(th.ThreadID); !errors.Is(err, ErrWorkspaceInUse) {
		t.Fatalf("expected ResumeThread refused during relocation, got %v", err)
	}
	if _, err := sm.RestartThread(th.ThreadID); !errors.Is(err, ErrWorkspaceInUse) {
		t.Fatalf("expected RestartThread refused during relocation, got %v", err)
	}
	if err := sm.RemoveWorkspace(ws.ID); !errors.Is(err, ErrWorkspaceInUse) {
		t.Fatalf("expected RemoveWorkspace refused during relocation, got %v", err)
	}
	if _, err := svc.RelocateWorkspace(RelocateWorkspaceRequest{
		WorkspaceID: ws.ID,
		TargetDir:   filepath.Join(base, "concurrent-dest"),
		Mode:        "copy",
	}); !errors.Is(err, ErrWorkspaceInUse) {
		t.Fatalf("expected concurrent RelocateWorkspace refused, got %v", err)
	}
	release()

	// Simulate EXDEV move.
	origRename := renameDirFn
	renameDirFn = func(oldp, newp string) error {
		return &os.LinkError{Op: "rename", Old: oldp, New: newp, Err: syscall.EXDEV}
	}
	t.Cleanup(func() { renameDirFn = origRename })

	exdevDest := filepath.Join(base, "exdev-dest")
	moveRes, err := svc.RelocateWorkspace(RelocateWorkspaceRequest{
		WorkspaceID: ws.ID,
		TargetDir:   exdevDest,
		Mode:        "move",
	})
	if err != nil {
		t.Fatalf("EXDEV move failed: %v", err)
	}
	t.Cleanup(func() { _ = removeTreeForce(exdevDest) })
	if !moveRes.Moved || moveRes.NewRoot != exdevDest || moveRes.UpdatedThreads != 1 {
		t.Fatalf("EXDEV move result = %+v", moveRes)
	}
	if _, err := os.Stat(copyRO); !os.IsNotExist(err) {
		t.Fatalf("expected active root (%s) removed after EXDEV move + flush, stat err=%v", copyRO, err)
	}
	if _, err := os.Stat(wsRoot); err != nil {
		t.Fatalf("expected original source root (%s) untouched after earlier copy, stat err=%v", wsRoot, err)
	}
	// Reload persisted store files to verify newRoot was flushed.
	reloadedStore := newStateStore(storeDir, t.Logf)
	t.Cleanup(reloadedStore.Close)
	wf, ok := reloadedStore.LoadWorkspaces()
	if !ok || len(wf.Workspaces) != 1 || wf.Workspaces[0].Roots[0] != exdevDest {
		t.Fatalf("persisted workspaces after EXDEV move = %+v (ok=%v)", wf, ok)
	}
	_, loadedThreads, tok := reloadedStore.LoadThreads()
	if !tok || len(loadedThreads) != 1 || loadedThreads[0].Meta.Cwd != exdevDest {
		t.Fatalf("persisted threads after EXDEV move = %+v (ok=%v)", loadedThreads, tok)
	}
}

func TestOnboardPreservesSeparateWorkersDir(t *testing.T) {
	isolateGit(t)
	base := realTemp(t)
	proj := filepath.Join(base, "proj")
	gitRepoAt(t, proj)
	extState := filepath.Join(base, "ext-state")
	extWorkers := filepath.Join(base, "ext-workers")
	if _, err := config.Save(proj, &config.Config{
		Version: config.CurrentVersion,
		Directories: config.DirectoriesConfig{
			StateDir:   extState,
			WorkersDir: extWorkers,
		},
	}, false); err != nil {
		t.Fatal(err)
	}

	reg, rec := newTestRegistry(t)
	sm := NewSessionManager(rec, reg)
	t.Cleanup(sm.Shutdown)
	svc := NewWorkspaceService(reg, sm)

	if _, err := svc.OnboardProject(OnboardProjectRequest{
		Source:          "existing",
		Path:            proj,
		StateMode:       "offloaded",
		OffloadStateDir: extState,
		WriteConfig:     true,
		Workflow:        config.WorkflowMultiHarness,
	}); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := config.Load(proj)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Directories.WorkersDir != extWorkers {
		t.Fatalf("expected existing workersDir preserved (%q), got %q", extWorkers, cfg.Directories.WorkersDir)
	}
}

func TestOnboardProjectPreservesSandboxOnlyEnvironmentConfig(t *testing.T) {
	isolateGit(t)
	base := realTemp(t)
	proj := filepath.Join(base, "proj-sbx")
	gitRepoAt(t, proj)

	reg, rec := newTestRegistry(t)
	sm := NewSessionManager(rec, reg)
	t.Cleanup(sm.Shutdown)
	svc := NewWorkspaceService(reg, sm)

	res, err := svc.OnboardProject(OnboardProjectRequest{
		Source:      "existing",
		Path:        proj,
		WriteConfig: true,
		Environment: config.EnvironmentConfig{
			// Target intentionally empty (defaults to local) — Sandbox must NOT be silently dropped!
			Sandbox: &config.SandboxConfig{
				Mode:    config.SandboxWorkspace,
				Network: config.NetworkLoopback,
			},
		},
	})
	if err != nil {
		t.Fatalf("OnboardProject: %v", err)
	}
	if res.Workspace.SandboxMode != config.SandboxWorkspace {
		t.Fatalf("WorkspaceEntry.SandboxMode = %q, want %q", res.Workspace.SandboxMode, config.SandboxWorkspace)
	}
	cfg, _, err := config.Load(proj)
	if err != nil {
		t.Fatal(err)
	}
	if cfg == nil || cfg.Environment.Sandbox == nil || cfg.Environment.Sandbox.Mode != config.SandboxWorkspace || cfg.Environment.Sandbox.Network != config.NetworkLoopback {
		t.Fatalf("saved config dropped sandbox-only environment: %+v", cfg)
	}
}

func TestRelocateWorkspaceRewritesConfigPathsBlocksRunningVMAndPopulatesResolvedDirs(t *testing.T) {
	isolateGit(t)
	base := realTemp(t)
	oldRoot := filepath.Join(base, "old-proj")
	gitRepoAt(t, oldRoot)
	mkdir(t, filepath.Join(oldRoot, "certs"))
	mkdir(t, filepath.Join(oldRoot, "extra-ro"))
	mkdir(t, filepath.Join(oldRoot, "extra-rw"))
	mkdir(t, filepath.Join(oldRoot, "custom-state"))
	mkdir(t, filepath.Join(oldRoot, "custom-workers"))
	mkdir(t, filepath.Join(oldRoot, "custom-skills"))
	writeT(t, filepath.Join(oldRoot, "certs", "ca.pem"), "-----BEGIN CERTIFICATE-----\nFAKE\n-----END CERTIFICATE-----\n")
	writeT(t, filepath.Join(oldRoot, "known_hosts"), "10.0.0.1 ssh-ed25519 AAAA\n")

	if _, err := config.Save(oldRoot, &config.Config{
		Version: config.CurrentVersion,
		Directories: config.DirectoriesConfig{
			ProjectDir: oldRoot,
			StateDir:   filepath.Join(oldRoot, "custom-state"),
			WorkersDir: filepath.Join(oldRoot, "custom-workers"),
			SkillsDir:  filepath.Join(oldRoot, "custom-skills"),
		},
		Environment: config.EnvironmentConfig{
			Target:          config.EnvTart,
			VMName:          "dev-vm",
			WorkDir:         "/workspace",
			Mounts:          []string{oldRoot + ":/workspace:rw", ".:/rel:ro"},
			KnownHostsPath:  filepath.Join(oldRoot, "known_hosts"),
			RemoteTLSCACert: filepath.Join(oldRoot, "certs", "ca.pem"),
			Sandbox: &config.SandboxConfig{
				Mode:          config.SandboxWorkspace,
				ReadOnlyPaths: []string{filepath.Join(oldRoot, "extra-ro")},
				WritablePaths: []string{filepath.Join(oldRoot, "extra-rw")},
				DenyPaths:     []string{filepath.Join(oldRoot, "secret")},
			},
		},
	}, false); err != nil {
		t.Fatal(err)
	}

	reg, rec := newTestRegistry(t)
	ws, err := reg.Add(AddWorkspaceRequest{Name: "reloc-vm", Roots: []string{oldRoot}})
	if err != nil {
		t.Fatal(err)
	}

	// Verify resolveWorkspaceEnvSpec populates ResolvedStateDir / ResolvedWorkersDir / ResolvedSkillsDir.
	spec, err := resolveWorkspaceEnvSpec(reg, ws.ID)
	if err != nil {
		t.Fatalf("resolveWorkspaceEnvSpec: %v", err)
	}
	if spec.ResolvedStateDir != filepath.Join(oldRoot, "custom-state") ||
		spec.ResolvedWorkersDir != filepath.Join(oldRoot, "custom-workers") ||
		spec.ResolvedSkillsDir != filepath.Join(oldRoot, "custom-skills") {
		t.Fatalf("resolved dirs mismatch: state=%q workers=%q skills=%q",
			spec.ResolvedStateDir, spec.ResolvedWorkersDir, spec.ResolvedSkillsDir)
	}

	// Start a background Tart VM in envMgr and confirm RelocateWorkspace refuses while VM is running.
	vmStarted := false
	runner := &stubEnvRunner{
		bins: map[string]string{"tart": "/opt/homebrew/bin/tart"},
		runFn: func(ctx context.Context, name string, args []string, dir string, env []string, maxOutput int) (envexec.ExecResult, error) {
			joined := strings.Join(args, " ")
			switch {
			case strings.Contains(joined, "list"):
				st := "stopped"
				if vmStarted {
					st = "running"
				}
				return envexec.ExecResult{Stdout: `[{"Name":"dev-vm","Source":"oci","State":"` + st + `","Disk":20}]`}, nil
			case strings.HasPrefix(joined, "ip "):
				return envexec.ExecResult{Stdout: "192.168.64.9\n"}, nil
			case strings.HasPrefix(joined, "stop "):
				vmStarted = false
				return envexec.ExecResult{}, nil
			default:
				return envexec.ExecResult{}, nil
			}
		},
		bgFn: func(name string, args []string, env []string) (envexec.ProcessHandle, error) {
			vmStarted = true
			done := make(chan struct{})
			return &stubProcHandle{
				done: done,
				stop: func() error {
					vmStarted = false
					select {
					case <-done:
					default:
						close(done)
					}
					return nil
				},
			}, nil
		},
	}
	envMgr := envexec.NewManagerWithRunner(t.TempDir(), nil, rec, runner, "darwin")
	t.Cleanup(envMgr.Shutdown)
	startSpec := spec
	if runtime.GOOS == "windows" {
		// Tart is macOS-only and forbids ':' (Windows drive letters) in mount host paths;
		// omit mounts for the mocked start/stop lifecycle calls while keeping mounts in
		// config.json so relocation rewriting is still verified below.
		startSpec.Config.Mounts = nil
	}
	if _, err := envMgr.Start(context.Background(), startSpec); err != nil {
		t.Fatalf("envMgr.Start: %v", err)
	}

	sm := NewSessionManager(rec, reg)
	t.Cleanup(sm.Shutdown)
	svc := NewWorkspaceService(reg, sm)
	svc.SetEnvManager(envMgr)

	newRoot := filepath.Join(base, "new-proj")
	if _, err := svc.RelocateWorkspace(RelocateWorkspaceRequest{
		WorkspaceID:  ws.ID,
		TargetDir:    newRoot,
		Mode:         "move",
		UpdateConfig: true,
	}); !errors.Is(err, ErrWorkspaceInUse) {
		t.Fatalf("expected ErrWorkspaceInUse while background VM running, got %v", err)
	}

	// Stop the VM, then relocate and confirm every oldRoot-prefixed path was rewritten cleanly!
	if _, err := envMgr.Stop(context.Background(), startSpec); err != nil {
		t.Fatalf("envMgr.Stop: %v", err)
	}
	relocRes, err := svc.RelocateWorkspace(RelocateWorkspaceRequest{
		WorkspaceID:  ws.ID,
		TargetDir:    newRoot,
		Mode:         "move",
		UpdateConfig: true,
	})
	if err != nil {
		t.Fatalf("RelocateWorkspace: %v", err)
	}
	if !relocRes.Moved || relocRes.NewRoot != newRoot {
		t.Fatalf("relocRes = %+v", relocRes)
	}

	cfg, _, err := config.Load(newRoot)
	if err != nil {
		t.Fatalf("config.Load(newRoot): %v", err)
	}
	if cfg.Directories.ProjectDir != newRoot ||
		cfg.Directories.StateDir != filepath.Join(newRoot, "custom-state") ||
		cfg.Directories.WorkersDir != filepath.Join(newRoot, "custom-workers") ||
		cfg.Directories.SkillsDir != filepath.Join(newRoot, "custom-skills") {
		t.Fatalf("rewritten directories = %+v", cfg.Directories)
	}
	if cfg.Environment.KnownHostsPath != filepath.Join(newRoot, "known_hosts") ||
		cfg.Environment.RemoteTLSCACert != filepath.Join(newRoot, "certs", "ca.pem") {
		t.Fatalf("rewritten env paths: knownHosts=%q tlsCA=%q", cfg.Environment.KnownHostsPath, cfg.Environment.RemoteTLSCACert)
	}
	if len(cfg.Environment.Mounts) != 2 || cfg.Environment.Mounts[0] != newRoot+":/workspace:rw" || cfg.Environment.Mounts[1] != ".:/rel:ro" {
		t.Fatalf("rewritten mounts = %v", cfg.Environment.Mounts)
	}
	if cfg.Environment.Sandbox == nil ||
		cfg.Environment.Sandbox.ReadOnlyPaths[0] != filepath.Join(newRoot, "extra-ro") ||
		cfg.Environment.Sandbox.WritablePaths[0] != filepath.Join(newRoot, "extra-rw") ||
		cfg.Environment.Sandbox.DenyPaths[0] != filepath.Join(newRoot, "secret") {
		t.Fatalf("rewritten sandbox paths = %+v", cfg.Environment.Sandbox)
	}
}

func TestDeriveRepoNameFromURL(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"https://github.com/org/apex-claude.git", "apex-claude"},
		{"git@github.com:org/apex-claude.git", "apex-claude"},
		{"file:///tmp/upstream/", "upstream"},
		{`file://C:\Users\dev\Temp\upstream`, "upstream"},
		{`file://C:\Users\dev\Temp\upstream.git\`, "upstream"},
		{`C:\work\my-repo\`, "my-repo"},
	}
	for _, tc := range cases {
		if got := deriveRepoNameFromURL(tc.raw); got != tc.want {
			t.Errorf("deriveRepoNameFromURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
