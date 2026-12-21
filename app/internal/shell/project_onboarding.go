package shell

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode"

	"apex/internal/config"
	"apex/internal/layout"
	"apex/internal/repo"
)

// ProjectInspection summarizes an existing directory before onboarding or adding it as a workspace.
type ProjectInspection struct {
	Path                string         `json:"path"`
	Root                string         `json:"root"`
	Name                string         `json:"name"`
	IsGit               bool           `json:"isGit"`
	Branch              string         `json:"branch"`
	Layout              string         `json:"layout"`
	HasApex             bool           `json:"hasApex"`
	Agents              []string       `json:"agents"`
	HasConfig           bool           `json:"hasConfig"`
	ConfigPath          string         `json:"configPath,omitempty"`
	ConfigError         string         `json:"configError,omitempty"`
	Config              *config.Config `json:"config,omitempty"`
	ResolvedStateDir    string         `json:"resolvedStateDir"`
	ResolvedWorkersDir  string         `json:"resolvedWorkersDir"`
	ResolvedSkillsDir   string         `json:"resolvedSkillsDir"`
	Offloaded           bool           `json:"offloaded"`
	AlreadyRegisteredID string         `json:"alreadyRegisteredId,omitempty"`
	SuggestedOffloadDir string         `json:"suggestedOffloadDir,omitempty"`
	DefaultProjectsDir  string         `json:"defaultProjectsDir"`
	DefaultOffloadRoot  string         `json:"defaultOffloadRoot,omitempty"`
}

// OnboardProjectRequest configures guided onboarding of an existing, cloned, or newly created project.
type OnboardProjectRequest struct {
	Source               string                   `json:"source"` // "existing" | "clone" | "new"
	Path                 string                   `json:"path,omitempty"`
	ParentDir            string                   `json:"parentDir,omitempty"`
	CloneURL             string                   `json:"cloneUrl,omitempty"`
	Name                 string                   `json:"name,omitempty"`
	InitGit              bool                     `json:"initGit,omitempty"`
	StateMode            string                   `json:"stateMode"` // "local" | "offloaded" | "keep"
	OffloadStateDir      string                   `json:"offloadStateDir,omitempty"`
	OffloadWorkersDir    string                   `json:"offloadWorkersDir,omitempty"`
	SkillsDir            string                   `json:"skillsDir,omitempty"`
	RootConfigFile       bool                     `json:"rootConfigFile,omitempty"`
	MigrateExistingState bool                     `json:"migrateExistingState,omitempty"`
	WriteConfig          bool                     `json:"writeConfig"`
	Workflow             string                   `json:"workflow,omitempty"`
	DefaultHarness       string                   `json:"defaultHarness,omitempty"`
	DefaultModel         string                   `json:"defaultModel,omitempty"`
	DefaultEffort        string                   `json:"defaultEffort,omitempty"`
	Tiers                map[string]string        `json:"tiers,omitempty"`
	Environment          config.EnvironmentConfig `json:"environment,omitempty"`
	Description          string                   `json:"description,omitempty"`
	Tags                 []string                 `json:"tags,omitempty"`
}

// OnboardProjectResult reports the workspace and config outcome after OnboardProject succeeds.
type OnboardProjectResult struct {
	Workspace        WorkspaceEntry `json:"workspace"`
	Root             string         `json:"root"`
	ConfigPath       string         `json:"configPath,omitempty"`
	ResolvedStateDir string         `json:"resolvedStateDir"`
	Offloaded        bool           `json:"offloaded"`
	MigratedFiles    int            `json:"migratedFiles,omitempty"`
	NeedsApexInit    bool           `json:"needsApexInit"`
	ApexInitPrompt   string         `json:"apexInitPrompt"`
}

// RelocateWorkspaceRequest moves, copies, or relinks a single-root workspace directory.
type RelocateWorkspaceRequest struct {
	WorkspaceID    string `json:"workspaceId"`
	TargetDir      string `json:"targetDir"`
	TargetIsParent bool   `json:"targetIsParent,omitempty"`
	Mode           string `json:"mode"` // "move" | "copy" | "relink"
	UpdateConfig   bool   `json:"updateConfig,omitempty"`
}

// RelocateWorkspaceResult reports the outcome of RelocateWorkspace.
type RelocateWorkspaceResult struct {
	Workspace      WorkspaceEntry `json:"workspace"`
	OldRoot        string         `json:"oldRoot"`
	NewRoot        string         `json:"newRoot"`
	Mode           string         `json:"mode"`
	Moved          bool           `json:"moved"`
	UpdatedThreads int            `json:"updatedThreads"`
}

// InspectProjectPath performs a read-only inspection of dirPath for the onboarding wizard.
func (s *WorkspaceService) InspectProjectPath(dirPath string) (ProjectInspection, error) {
	expanded, err := expandHomePath(dirPath)
	if err != nil {
		return ProjectInspection{}, err
	}
	if isFilesystemRoot(expanded) {
		return ProjectInspection{}, errors.New("cannot inspect filesystem root")
	}
	canon, err := canonicalDir(expanded)
	if err != nil {
		return ProjectInspection{}, err
	}
	_, isGit := gitToplevel(canon)
	root, err := repo.Main(canon)
	if err != nil || strings.TrimSpace(root) == "" {
		root = canon
	} else if real, rerr := filepath.EvalSymlinks(root); rerr == nil {
		root = real
	}
	if isFilesystemRoot(root) {
		return ProjectInspection{}, errors.New("resolved repository root cannot be filesystem root")
	}

	name := filepath.Base(root)
	defProjects := ""
	defOffload := ""
	alreadyID := ""
	if s.reg != nil {
		defProjects = s.reg.defaultProjectsDir()
		defOffload = s.reg.defaultOffloadRoot()
		alreadyID = s.reg.findByRoot(root)
		if alreadyID == "" {
			alreadyID = s.reg.findByRoot(canon)
		}
	}
	if defProjects == "" {
		defProjects = resolveDefaultProjectsParent("")
	}

	insp := ProjectInspection{
		Path:                canon,
		Root:                root,
		Name:                name,
		IsGit:               isGit,
		Agents:              []string{},
		ResolvedStateDir:    filepath.Join(root, layout.Apex.State),
		ResolvedWorkersDir:  filepath.Join(root, layout.Apex.State, "workers"),
		ResolvedSkillsDir:   filepath.Join(root, layout.Apex.Skills),
		AlreadyRegisteredID: alreadyID,
		DefaultProjectsDir:  defProjects,
		DefaultOffloadRoot:  defOffload,
	}
	if isGit {
		insp.Branch = gitBranch(root)
	}
	if defOffload != "" {
		insp.SuggestedOffloadDir = filepath.Join(defOffload, slugifyProjectName(name))
	}

	lay, cfg, cfgPath, cfgErr := layout.ForRepoChecked(root)
	if cfgErr != nil {
		insp.Layout = layout.Apex.Name
		if cfgPath == "" {
			cfgPath, _ = config.Find(root)
		}
		insp.HasConfig = cfgPath != ""
		insp.ConfigPath = cfgPath
		insp.ConfigError = coded(cfgErr).Error()
	} else {
		insp.Layout = lay.Name
		insp.ResolvedStateDir = lay.StateDir(root)
		insp.ResolvedSkillsDir = lay.SkillsDir(root)
		insp.Offloaded = lay.Offloaded
		if cfg != nil {
			insp.HasConfig = true
			insp.ConfigPath = cfgPath
			insp.Config = cfg
			if d, rerr := config.ResolvedWorkersDir(root, cfg); rerr == nil {
				insp.ResolvedWorkersDir = d
			}
		} else {
			insp.ResolvedWorkersDir = layout.Workers(root)
		}
	}

	if fi, serr := os.Stat(insp.ResolvedStateDir); serr == nil && fi.IsDir() {
		insp.HasApex = true
	}
	if agents := agentNames(root); len(agents) > 0 {
		insp.Agents = agents
	}
	return insp, nil
}

// OnboardProject sets up an existing, cloned, or new project directory, optionally offloads state and writes
// static per-repo config, and registers the workspace.
func (s *WorkspaceService) OnboardProject(req OnboardProjectRequest) (OnboardProjectResult, error) {
	source := strings.ToLower(strings.TrimSpace(req.Source))
	if source == "" {
		source = "existing"
	}
	stateMode := strings.ToLower(strings.TrimSpace(req.StateMode))
	if stateMode == "" {
		if req.WriteConfig {
			stateMode = "local"
		} else {
			stateMode = "keep"
		}
	}
	switch stateMode {
	case "local", "offloaded", "keep":
	default:
		return OnboardProjectResult{}, fmt.Errorf("invalid stateMode %q: must be local, offloaded, or keep", req.StateMode)
	}

	var targetDir string
	var err error
	switch source {
	case "existing":
		targetDir, err = expandHomePath(req.Path)
		if err != nil {
			return OnboardProjectResult{}, err
		}
		if isFilesystemRoot(targetDir) {
			return OnboardProjectResult{}, errors.New("project path cannot be a filesystem root")
		}
		targetDir, err = canonicalDir(targetDir)
		if err != nil {
			return OnboardProjectResult{}, err
		}
	case "clone":
		parent := strings.TrimSpace(req.ParentDir)
		if parent == "" && s.reg != nil {
			parent = s.reg.defaultProjectsDir()
		}
		if parent != "" {
			parent, err = expandHomePath(parent)
			if err != nil {
				return OnboardProjectResult{}, err
			}
		}
		targetDir, err = cloneGitRepo(req.CloneURL, parent, req.Name)
		if err != nil {
			return OnboardProjectResult{}, err
		}
		targetDir, err = canonicalDir(targetDir)
		if err != nil {
			return OnboardProjectResult{}, err
		}
	case "new":
		targetDir, err = createNewProjectDir(req.Path, req.ParentDir, req.Name, s.reg, req.InitGit)
		if err != nil {
			return OnboardProjectResult{}, err
		}
	default:
		return OnboardProjectResult{}, fmt.Errorf("invalid source %q: must be existing, clone, or new", req.Source)
	}

	root, err := repo.Main(targetDir)
	if err != nil || strings.TrimSpace(root) == "" {
		root = targetDir
	} else if real, rerr := filepath.EvalSymlinks(root); rerr == nil {
		root = real
	}
	if isFilesystemRoot(root) {
		return OnboardProjectResult{}, errors.New("resolved repository root cannot be filesystem root")
	}

	var offloadStateDir, offloadWorkersDir, skillsDir string
	if stateMode == "offloaded" {
		if strings.TrimSpace(req.OffloadStateDir) == "" {
			return OnboardProjectResult{}, errors.New("offloadStateDir is required when stateMode is offloaded")
		}
		offloadStateDir, err = expandHomePath(req.OffloadStateDir)
		if err != nil {
			return OnboardProjectResult{}, fmt.Errorf("invalid offloadStateDir: %w", err)
		}
		if isFilesystemRoot(offloadStateDir) || isBareHome(offloadStateDir) {
			return OnboardProjectResult{}, errors.New("offloadStateDir cannot be filesystem root or home directory")
		}
		if strings.TrimSpace(req.OffloadWorkersDir) != "" {
			offloadWorkersDir, err = expandHomePath(req.OffloadWorkersDir)
			if err != nil {
				return OnboardProjectResult{}, fmt.Errorf("invalid offloadWorkersDir: %w", err)
			}
			if isFilesystemRoot(offloadWorkersDir) || isBareHome(offloadWorkersDir) {
				return OnboardProjectResult{}, errors.New("offloadWorkersDir cannot be filesystem root or home directory")
			}
		}
	}
	if strings.TrimSpace(req.SkillsDir) != "" {
		skillsDir, err = expandHomePath(req.SkillsDir)
		if err != nil {
			return OnboardProjectResult{}, fmt.Errorf("invalid skillsDir: %w", err)
		}
	}

	migratedFiles := 0
	var cfgPath string
	if stateMode == "offloaded" && req.MigrateExistingState {
		oldLay, oldCfg, _, oldErr := layout.ForRepoChecked(root)
		oldStateDir := filepath.Join(root, layout.Apex.State)
		if oldErr == nil {
			oldStateDir = oldLay.StateDir(root)
		}
		shouldMigrate := dirHasNonConfigFiles(oldStateDir)
		if oldErr == nil && oldCfg != nil && sameCleanPath(oldStateDir, offloadStateDir) {
			shouldMigrate = false
		}
		if shouldMigrate {
			res, oerr := config.OffloadState(root, config.OffloadOptions{
				StateDir:   offloadStateDir,
				WorkersDir: offloadWorkersDir,
				RootFile:   req.RootConfigFile,
			})
			if oerr != nil {
				return OnboardProjectResult{}, oerr
			}
			migratedFiles = res.CopiedFiles
			cfgPath = res.ConfigPath
		}
	}

	shouldWrite := req.WriteConfig || stateMode == "offloaded"
	if shouldWrite {
		existingCfg, oldCfgPath, _ := config.Load(root)
		cfg := &config.Config{Version: config.CurrentVersion}
		if existingCfg != nil {
			cp := *existingCfg
			cfg = &cp
		}
		if cfg.Version == 0 {
			cfg.Version = config.CurrentVersion
		}
		if name := strings.TrimSpace(req.Name); name != "" {
			cfg.Project.Name = name
		} else if cfg.Project.Name == "" {
			cfg.Project.Name = filepath.Base(root)
		}
		if req.Description != "" {
			cfg.Project.Description = strings.TrimSpace(req.Description)
		}
		if req.Workflow != "" {
			cfg.Project.Workflow = strings.TrimSpace(req.Workflow)
		}
		if len(req.Tags) > 0 {
			cfg.Project.Tags = req.Tags
		}
		cfg.Directories.ProjectDir = root
		switch stateMode {
		case "offloaded":
			cfg.Directories.StateDir = offloadStateDir
			if offloadWorkersDir != "" {
				cfg.Directories.WorkersDir = offloadWorkersDir
			}
		case "local":
			cfg.Directories.StateDir = ""
			cfg.Directories.WorkersDir = ""
		}
		if skillsDir != "" {
			cfg.Directories.SkillsDir = skillsDir
		}
		if req.DefaultHarness != "" {
			cfg.Defaults.Harness = strings.TrimSpace(req.DefaultHarness)
		}
		if req.DefaultModel != "" {
			cfg.Defaults.Model = strings.TrimSpace(req.DefaultModel)
		}
		if req.DefaultEffort != "" {
			cfg.Defaults.Effort = strings.TrimSpace(req.DefaultEffort)
		}
		if len(req.Tiers) > 0 {
			cfg.Defaults.Tiers = req.Tiers
		}
		if isNonEmptyEnvironmentConfig(req.Environment) {
			cfg.Environment = req.Environment
		}

		useRootFile := req.RootConfigFile
		if !useRootFile && oldCfgPath != "" && filepath.Base(oldCfgPath) == config.RootRelPath {
			useRootFile = false
		}
		savedPath, serr := config.Save(root, cfg, useRootFile)
		if serr != nil {
			return OnboardProjectResult{}, serr
		}
		if oldCfgPath != "" && filepath.Clean(oldCfgPath) != filepath.Clean(savedPath) {
			if rerr := os.Remove(oldCfgPath); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				return OnboardProjectResult{}, rerr
			}
		}
		cfgPath = savedPath
	}

	// Register or reuse existing workspace.
	var entry WorkspaceEntry
	if existingID := s.reg.findByRoot(root); existingID != "" {
		found := false
		for _, w := range s.reg.List() {
			if w.ID == existingID {
				entry = w
				found = true
				break
			}
		}
		if !found {
			entry, err = s.reg.Add(AddWorkspaceRequest{Name: strings.TrimSpace(req.Name), Roots: []string{root}})
			if err != nil {
				return OnboardProjectResult{}, err
			}
		} else {
			s.reg.EmitChanged()
		}
	} else {
		entry, err = s.reg.Add(AddWorkspaceRequest{Name: strings.TrimSpace(req.Name), Roots: []string{root}})
		if err != nil {
			return OnboardProjectResult{}, err
		}
	}

	lay, finalCfg, finalCfgPath, _ := layout.ForRepoChecked(root)
	if cfgPath == "" {
		cfgPath = finalCfgPath
	}
	resolvedState := lay.StateDir(root)
	offloaded := lay.Offloaded
	if finalCfg != nil {
		offloaded = config.IsOffloaded(root, finalCfg)
	}

	agents := agentNames(root)
	hasLedger := dirHasLedgerItems(filepath.Join(resolvedState, "ledger"))
	needsInit := len(agents) == 0 || !hasLedger
	initPrompt := buildApexInitPrompt(req.Workflow, cfgPath, resolvedState, offloaded)

	return OnboardProjectResult{
		Workspace:        entry,
		Root:             root,
		ConfigPath:       cfgPath,
		ResolvedStateDir: resolvedState,
		Offloaded:        offloaded,
		MigratedFiles:    migratedFiles,
		NeedsApexInit:    needsInit,
		ApexInitPrompt:   initPrompt,
	}, nil
}

// RelocateWorkspace moves, copies, or relinks a single-root workspace directory safely.
func (s *WorkspaceService) RelocateWorkspace(req RelocateWorkspaceRequest) (RelocateWorkspaceResult, error) {
	wsID := strings.TrimSpace(req.WorkspaceID)
	if wsID == "" {
		return RelocateWorkspaceResult{}, fmt.Errorf("%w: empty workspaceId", ErrUnknownWorkspace)
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	switch mode {
	case "move", "copy", "relink":
	default:
		return RelocateWorkspaceResult{}, fmt.Errorf("invalid relocation mode %q: must be move, copy, or relink", req.Mode)
	}
	roots, err := s.reg.roots(wsID)
	if err != nil {
		return RelocateWorkspaceResult{}, err
	}
	if len(roots) != 1 {
		return RelocateWorkspaceResult{}, fmt.Errorf("relocation only supports single-root workspaces (workspace %s has %d roots)", wsID, len(roots))
	}
	oldRoot := filepath.Clean(roots[0])
	canonOldRoot := canonicalBestEffort(oldRoot)

	if s.sessions != nil {
		release, rerr := s.sessions.BeginWorkspaceRelocation(wsID)
		if rerr != nil {
			return RelocateWorkspaceResult{}, rerr
		}
		defer release()
	}
	if s.env != nil && s.env.HasRunningBackgroundProc(wsID) {
		return RelocateWorkspaceResult{}, fmt.Errorf("%w: stop running environment VM/process before relocating workspace %s", ErrWorkspaceInUse, wsID)
	}

	var (
		preCfg     *config.Config
		preCfgPath string
	)
	if req.UpdateConfig {
		loaded, lpath, lerr := config.Load(oldRoot)
		if lerr != nil {
			return RelocateWorkspaceResult{}, fmt.Errorf("load project config before relocation: %w", lerr)
		}
		preCfg = loaded
		preCfgPath = lpath
	}

	targetDir, err := expandHomePath(req.TargetDir)
	if err != nil {
		return RelocateWorkspaceResult{}, fmt.Errorf("invalid targetDir: %w", err)
	}
	newRoot := filepath.Clean(targetDir)
	if req.TargetIsParent {
		newRoot = filepath.Join(newRoot, filepath.Base(oldRoot))
	}
	if isFilesystemRoot(newRoot) || isBareHome(newRoot) {
		return RelocateWorkspaceResult{}, errors.New("target directory cannot be filesystem root or home directory")
	}
	if sameCleanPath(oldRoot, newRoot) {
		return RelocateWorkspaceResult{}, errors.New("target directory must differ from current workspace root")
	}
	if pathsOverlapStrict(oldRoot, newRoot) {
		return RelocateWorkspaceResult{}, errors.New("target directory must not overlap current workspace root")
	}

	if existing := s.reg.findByRoot(newRoot); existing != "" && existing != wsID {
		return RelocateWorkspaceResult{}, fmt.Errorf("%w: %s", ErrDuplicateWorkspace, existing)
	}

	moved := false
	copiedToNew := false
	renamed := false
	dstExisted := false
	switch mode {
	case "relink":
		canonNew, rerr := canonicalDir(newRoot)
		if rerr != nil {
			return RelocateWorkspaceResult{}, fmt.Errorf("relink target must be an existing directory: %w", rerr)
		}
		newRoot = canonNew
	case "copy":
		if _, rerr := canonicalDir(oldRoot); rerr != nil {
			return RelocateWorkspaceResult{}, fmt.Errorf("source workspace root is missing: %w", rerr)
		}
		if err := ensureRelocateTargetAbsentOrEmpty(newRoot); err != nil {
			return RelocateWorkspaceResult{}, err
		}
		if err := copyDirTreeSafe(oldRoot, newRoot); err != nil {
			return RelocateWorkspaceResult{}, err
		}
		if canonNew, rerr := canonicalDir(newRoot); rerr == nil {
			newRoot = canonNew
		}
	case "move":
		if _, rerr := canonicalDir(oldRoot); rerr != nil {
			return RelocateWorkspaceResult{}, fmt.Errorf("source workspace root is missing: %w", rerr)
		}
		if err := ensureRelocateTargetAbsentOrEmpty(newRoot); err != nil {
			return RelocateWorkspaceResult{}, err
		}
		if err := os.MkdirAll(filepath.Dir(newRoot), 0o755); err != nil {
			return RelocateWorkspaceResult{}, fmt.Errorf("create target parent: %w", err)
		}
		_, dstStatErr := os.Lstat(newRoot)
		dstExisted = dstStatErr == nil
		if !dstExisted {
			if rerr := renameDirFn(oldRoot, newRoot); rerr == nil {
				renamed = true
				moved = true
			} else if !errors.Is(rerr, syscall.EXDEV) {
				return RelocateWorkspaceResult{}, fmt.Errorf("move %s to %s: %w", oldRoot, newRoot, rerr)
			}
		}
		if !renamed {
			if err := copyDirTreeSafe(oldRoot, newRoot); err != nil {
				return RelocateWorkspaceResult{}, err
			}
			copiedToNew = true
			if err := verifyCopiedTree(oldRoot, newRoot); err != nil {
				if !dstExisted {
					removeTreeForce(newRoot)
				}
				return RelocateWorkspaceResult{}, fmt.Errorf("move verification failed (source untouched): %w", err)
			}
		}
		if canonNew, rerr := canonicalDir(newRoot); rerr == nil {
			newRoot = canonNew
		}
	}

	entry, err := s.reg.replaceRoot(wsID, oldRoot, newRoot)
	if err != nil {
		if renamed {
			_ = renameDirFn(newRoot, oldRoot)
		} else if copiedToNew && !dstExisted {
			removeTreeForce(newRoot)
		}
		return RelocateWorkspaceResult{}, err
	}

	updatedThreads := 0
	if s.sessions != nil {
		updatedThreads = s.sessions.MigrateWorkspaceRoot(wsID, oldRoot, newRoot)
	}

	if req.UpdateConfig {
		cfgToSave := preCfg
		cfgPathToSave := preCfgPath
		if cfgToSave == nil && mode == "relink" {
			loaded, lpath, lerr := config.Load(newRoot)
			if lerr != nil {
				return RelocateWorkspaceResult{}, fmt.Errorf("load project config at relocated root: %w", lerr)
			}
			cfgToSave = loaded
			cfgPathToSave = lpath
		}
		if cfgToSave != nil {
			if rewriteConfigPathsForRelocation(cfgToSave, canonOldRoot, newRoot) {
				if _, serr := config.Save(newRoot, cfgToSave, filepath.Base(cfgPathToSave) == config.RootRelPath); serr != nil {
					return RelocateWorkspaceResult{}, fmt.Errorf("save relocated project config: %w", serr)
				}
				for _, w := range s.reg.List() {
					if w.ID == wsID {
						entry = w
						break
					}
				}
			}
		}
	}

	if err := s.reg.flushStore(); err != nil {
		if copiedToNew {
			return RelocateWorkspaceResult{}, fmt.Errorf("relocated metadata not flushed (source preserved at %s): %w", oldRoot, err)
		}
	}

	if copiedToNew {
		if err := removeTreeForce(oldRoot); err != nil {
			return RelocateWorkspaceResult{}, fmt.Errorf("copied and persisted %s but failed to remove old directory %s: %w", newRoot, oldRoot, err)
		}
		moved = true
	}

	s.reg.EmitChanged()
	return RelocateWorkspaceResult{
		Workspace:      entry,
		OldRoot:        oldRoot,
		NewRoot:        newRoot,
		Mode:           mode,
		Moved:          moved,
		UpdatedThreads: updatedThreads,
	}, nil
}

// ---- Helpers ----

func isNonEmptyEnvironmentConfig(e config.EnvironmentConfig) bool {
	return strings.TrimSpace(e.Target) != "" ||
		strings.TrimSpace(e.Distro) != "" ||
		strings.TrimSpace(e.VMName) != "" ||
		strings.TrimSpace(e.Host) != "" ||
		strings.TrimSpace(e.User) != "" ||
		e.Port != 0 ||
		strings.TrimSpace(e.WorkDir) != "" ||
		len(e.Mounts) > 0 ||
		len(e.Metadata) > 0 ||
		strings.TrimSpace(e.CredentialID) != "" ||
		strings.TrimSpace(e.HostKeyPolicy) != "" ||
		strings.TrimSpace(e.KnownHostsPath) != "" ||
		strings.TrimSpace(e.HostFingerprint) != "" ||
		e.ForwardMCP != nil ||
		e.Headless != nil ||
		e.AutoStart ||
		len(e.EnvAllowlist) > 0 ||
		e.Sandbox != nil ||
		strings.TrimSpace(e.HelperMode) != "" ||
		strings.TrimSpace(e.HelperPath) != "" ||
		strings.TrimSpace(e.RemoteDaemonAddr) != "" ||
		strings.TrimSpace(e.RemoteTLSCACert) != ""
}

func rewritePathPrefixForRelocation(raw, oldRoot, newRoot string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw, false
	}
	expanded := trimmed
	if trimmed == "~" || strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if trimmed == "~" {
				expanded = home
			} else {
				expanded = filepath.Join(home, trimmed[2:])
			}
		}
	}
	if !filepath.IsAbs(expanded) {
		return raw, false
	}
	cleanOld := canonicalBestEffort(oldRoot)
	cleanVal := canonicalBestEffort(expanded)
	rel, err := filepath.Rel(cleanOld, cleanVal)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return raw, false
	}
	if rel == "." {
		return newRoot, newRoot != raw
	}
	next := filepath.Join(newRoot, rel)
	return next, next != raw
}

func rewriteConfigPathsForRelocation(cfg *config.Config, oldRoot, newRoot string) bool {
	if cfg == nil {
		return false
	}
	changed := false
	if strings.TrimSpace(cfg.Directories.ProjectDir) != "" && cfg.Directories.ProjectDir != newRoot {
		cfg.Directories.ProjectDir = newRoot
		changed = true
	}
	if next, ok := rewritePathPrefixForRelocation(cfg.Directories.StateDir, oldRoot, newRoot); ok {
		cfg.Directories.StateDir = next
		changed = true
	}
	if next, ok := rewritePathPrefixForRelocation(cfg.Directories.WorkersDir, oldRoot, newRoot); ok {
		cfg.Directories.WorkersDir = next
		changed = true
	}
	if next, ok := rewritePathPrefixForRelocation(cfg.Directories.SkillsDir, oldRoot, newRoot); ok {
		cfg.Directories.SkillsDir = next
		changed = true
	}
	if next, ok := rewritePathPrefixForRelocation(cfg.Environment.KnownHostsPath, oldRoot, newRoot); ok {
		cfg.Environment.KnownHostsPath = next
		changed = true
	}
	if next, ok := rewritePathPrefixForRelocation(cfg.Environment.RemoteTLSCACert, oldRoot, newRoot); ok {
		cfg.Environment.RemoteTLSCACert = next
		changed = true
	}
	for i, rawMount := range cfg.Environment.Mounts {
		rawTrim := strings.TrimSpace(rawMount)
		isWinDrive := len(rawTrim) >= 3 &&
			((rawTrim[0] >= 'A' && rawTrim[0] <= 'Z') || (rawTrim[0] >= 'a' && rawTrim[0] <= 'z')) &&
			rawTrim[1] == ':' && (rawTrim[2] == '\\' || rawTrim[2] == '/')
		isAbsOrHome := strings.HasPrefix(rawTrim, "/") || strings.HasPrefix(rawTrim, `\\`) ||
			strings.HasPrefix(rawTrim, "~/") || strings.HasPrefix(rawTrim, `~\`) ||
			isWinDrive
		if !isAbsOrHome {
			continue
		}
		m, err := config.ParseMountSpec(oldRoot, rawMount)
		if err != nil {
			continue
		}
		if nextHost, ok := rewritePathPrefixForRelocation(m.HostPath, oldRoot, newRoot); ok {
			mode := "ro"
			if !m.ReadOnly {
				mode = "rw"
			}
			cfg.Environment.Mounts[i] = nextHost + ":" + m.GuestPath + ":" + mode
			changed = true
		}
	}
	if cfg.Environment.Sandbox != nil {
		rewriteSlice := func(items []string) {
			for i, p := range items {
				if next, ok := rewritePathPrefixForRelocation(p, oldRoot, newRoot); ok {
					items[i] = next
					changed = true
				}
			}
		}
		rewriteSlice(cfg.Environment.Sandbox.ReadOnlyPaths)
		rewriteSlice(cfg.Environment.Sandbox.WritablePaths)
		rewriteSlice(cfg.Environment.Sandbox.DenyPaths)
	}
	return changed
}

func expandHomePath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("path cannot be empty")
	}
	if strings.ContainsFunc(p, unicode.IsControl) {
		return "", errors.New("path contains invalid control characters")
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", fmt.Errorf("cannot resolve home directory: %w", err)
		}
		if p == "~" {
			p = home
		} else {
			p = filepath.Join(home, p[2:])
		}
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("path %q must be absolute", raw)
	}
	return filepath.Clean(p), nil
}

func resolveDefaultProjectsParent(parentDir string) string {
	parent := strings.TrimSpace(parentDir)
	if parent != "" {
		return parent
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	gh := filepath.Join(home, "Documents", "GitHub")
	if st, err := os.Stat(gh); err == nil && st.IsDir() {
		return gh
	}
	return home
}

func isBareHome(p string) bool {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	return sameCleanPath(p, home)
}

func sameCleanPath(a, b string) bool {
	ca := canonicalBestEffort(a)
	cb := canonicalBestEffort(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func pathsOverlapStrict(a, b string) bool {
	ca := canonicalBestEffort(a)
	cb := canonicalBestEffort(b)
	if runtime.GOOS == "windows" {
		ca = strings.ToLower(ca)
		cb = strings.ToLower(cb)
	}
	if ca == cb {
		return true
	}
	if isPathWithin(ca, cb) || isPathWithin(cb, ca) {
		return true
	}
	return false
}

func canonicalBestEffort(p string) string {
	clean := filepath.Clean(p)
	var tail []string
	cur := clean
	for {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			if len(tail) == 0 {
				return real
			}
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return real
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func isPathWithin(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func validateFolderName(name string) error {
	n := strings.TrimSpace(name)
	if n == "" {
		return errors.New("folder name cannot be empty")
	}
	if strings.ContainsFunc(n, unicode.IsControl) {
		return errors.New("folder name contains invalid control characters")
	}
	if n == "." || n == ".." || strings.ContainsAny(n, `/\`) {
		return fmt.Errorf("invalid folder name %q: must not contain path separators or traversal", name)
	}
	return nil
}

func slugifyProjectName(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "project"
	}
	return out
}

func createNewProjectDir(explicitPath, parentDir, name string, reg *WorkspaceRegistry, initGit bool) (string, error) {
	var target string
	if strings.TrimSpace(explicitPath) != "" {
		var err error
		target, err = expandHomePath(explicitPath)
		if err != nil {
			return "", err
		}
		if err := ensureRelocateTargetAbsentOrEmpty(target); err != nil {
			return "", err
		}
	} else {
		if err := validateFolderName(name); err != nil {
			return "", err
		}
		parent := strings.TrimSpace(parentDir)
		if parent == "" && reg != nil {
			parent = reg.defaultProjectsDir()
		}
		if parent == "" {
			parent = resolveDefaultProjectsParent("")
		}
		var err error
		parent, err = expandHomePath(parent)
		if err != nil {
			return "", err
		}
		if isFilesystemRoot(parent) {
			return "", errors.New("parentDir cannot be a filesystem root")
		}
		target = filepath.Join(parent, strings.TrimSpace(name))
		if err := ensureRelocateTargetAbsentOrEmpty(target); err != nil {
			return "", err
		}
	}
	if isFilesystemRoot(target) || isBareHome(target) {
		return "", errors.New("new project directory cannot be filesystem root or home directory")
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return "", fmt.Errorf("create project directory: %w", err)
	}
	if initGit {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "git", "init", "-q", target)
		hideWindow(cmd)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			msg := strings.TrimSpace(string(out))
			if msg != "" {
				return "", fmt.Errorf("git init failed: %w (%s)", err, msg)
			}
			return "", fmt.Errorf("git init failed: %w", err)
		}
	}
	return canonicalDir(target)
}

func dirHasNonConfigFiles(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Name() == "config.json" && !e.IsDir() {
			continue
		}
		return true
	}
	return false
}

func dirHasLedgerItems(ledgerRoot string) bool {
	found := false
	_ = filepath.WalkDir(ledgerRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasSuffix(d.Name(), ".md") {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

func buildApexInitPrompt(workflow, cfgPath, stateDir string, offloaded bool) string {
	var parts []string
	parts = append(parts, "/apex-init")
	if w := strings.TrimSpace(workflow); w != "" {
		parts = append(parts, fmt.Sprintf("Use %s workflow.", w))
	}
	if cfgPath != "" {
		parts = append(parts, fmt.Sprintf("Honor existing static config at %s.", cfgPath))
	}
	if offloaded && stateDir != "" {
		parts = append(parts, fmt.Sprintf("State is offloaded to %s.", stateDir))
	}
	return strings.Join(parts, " ")
}

func ensureRelocateTargetAbsentOrEmpty(target string) error {
	info, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat target %s: %w", target, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("target %s cannot be a symlink", target)
	}
	if !info.IsDir() {
		return fmt.Errorf("target %s already exists and is not a directory", target)
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return fmt.Errorf("read target %s: %w", target, err)
	}
	if len(entries) > 0 {
		return fmt.Errorf("target %s already exists and is not empty", target)
	}
	return nil
}

// renameDirFn is overridable in tests to simulate cross-device EXDEV moves deterministically.
var renameDirFn = os.Rename

func removeTreeForce(root string) error {
	if err := os.RemoveAll(root); err == nil {
		return nil
	}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		if d.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	return os.RemoveAll(root)
}

func copyDirTreeSafe(srcRoot, dstRoot string) error {
	srcCanon, err := canonicalDir(srcRoot)
	if err != nil {
		return err
	}
	_, dstStatErr := os.Lstat(dstRoot)
	dstExisted := dstStatErr == nil
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		return fmt.Errorf("create target directory: %w", err)
	}
	type dirMode struct {
		path string
		perm fs.FileMode
	}
	var createdPaths []string
	var createdDirs []dirMode
	var rootPerm fs.FileMode
	hasRootPerm := false
	rollback := func() {
		for i := len(createdDirs) - 1; i >= 0; i-- {
			_ = os.Chmod(createdDirs[i].path, 0o700)
		}
		_ = os.Chmod(dstRoot, 0o700)
		for i := len(createdPaths) - 1; i >= 0; i-- {
			_ = os.Remove(createdPaths[i])
		}
		if !dstExisted {
			removeTreeForce(dstRoot)
		}
	}

	walkErr := filepath.WalkDir(srcCanon, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		rel, err := filepath.Rel(srcCanon, path)
		if err != nil {
			return err
		}
		if rel == "." {
			if fi, serr := os.Stat(srcCanon); serr == nil {
				rootPerm = fi.Mode().Perm()
				hasRootPerm = true
				_ = os.Chmod(dstRoot, rootPerm|0o700)
			}
			return nil
		}
		dstPath := filepath.Join(dstRoot, rel)
		linfo, err := os.Lstat(path)
		if err != nil {
			return err
		}
		mode := linfo.Mode()
		switch {
		case mode&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			resolvedClean, err := resolveSymlinkWithinRoot(srcCanon, path, target)
			if err != nil {
				return err
			}
			linkVal := target
			if filepath.IsAbs(target) {
				if relTarget, rerr := filepath.Rel(filepath.Dir(path), resolvedClean); rerr == nil {
					linkVal = relTarget
				}
			}
			if err := os.Symlink(linkVal, dstPath); err != nil {
				return err
			}
			createdPaths = append(createdPaths, dstPath)
			return nil
		case mode.IsDir():
			// Create writable during copy so read-only (0555) subdirs can accept children and roll back cleanly.
			if err := os.MkdirAll(dstPath, mode.Perm()|0o700); err != nil {
				return err
			}
			createdPaths = append(createdPaths, dstPath)
			createdDirs = append(createdDirs, dirMode{path: dstPath, perm: mode.Perm()})
			return nil
		case mode.IsRegular():
			if err := copyRegularFile(path, dstPath, mode.Perm()); err != nil {
				return err
			}
			createdPaths = append(createdPaths, dstPath)
			return nil
		default:
			return fmt.Errorf("unsupported file type at %s (%v)", path, mode)
		}
	})
	if walkErr != nil {
		rollback()
		return walkErr
	}
	// Restore original directory modes deepest-first after all children are written.
	for i := len(createdDirs) - 1; i >= 0; i-- {
		if err := os.Chmod(createdDirs[i].path, createdDirs[i].perm); err != nil {
			rollback()
			return err
		}
	}
	if hasRootPerm {
		if err := os.Chmod(dstRoot, rootPerm); err != nil {
			rollback()
			return err
		}
	}
	return nil
}

func resolveSymlinkWithinRoot(srcCanon, linkPath, initialTarget string) (string, error) {
	const maxSymlinkHops = 40
	visited := map[string]bool{filepath.Clean(linkPath): true}
	cur := initialTarget
	if !filepath.IsAbs(cur) {
		cur = filepath.Join(filepath.Dir(linkPath), cur)
	}
	for hops := 0; hops < maxSymlinkHops; hops++ {
		cur = filepath.Clean(cur)
		if !isPathWithin(srcCanon, cur) {
			return "", fmt.Errorf("refusing symlink %s pointing outside source root (%s)", linkPath, initialTarget)
		}
		if cur == srcCanon {
			return cur, nil
		}
		rel, err := filepath.Rel(srcCanon, cur)
		if err != nil {
			return "", err
		}
		parts := strings.Split(rel, string(filepath.Separator))
		walk := srcCanon
		followed := false
		for i, part := range parts {
			if part == "" || part == "." {
				continue
			}
			walk = filepath.Join(walk, part)
			info, lerr := os.Lstat(walk)
			if errors.Is(lerr, os.ErrNotExist) {
				// Remaining path is inside srcCanon and does not exist yet.
				return cur, nil
			}
			if lerr != nil {
				return "", lerr
			}
			if info.Mode()&os.ModeSymlink != 0 {
				if visited[walk] {
					return "", fmt.Errorf("refusing circular symlink at %s", linkPath)
				}
				visited[walk] = true
				next, rerr := os.Readlink(walk)
				if rerr != nil {
					return "", rerr
				}
				if !filepath.IsAbs(next) {
					next = filepath.Join(filepath.Dir(walk), next)
				}
				if i+1 < len(parts) {
					next = filepath.Join(append([]string{next}, parts[i+1:]...)...)
				}
				cur = next
				followed = true
				break
			}
		}
		if !followed {
			return cur, nil
		}
	}
	return "", fmt.Errorf("refusing symlink %s: too many symlink hops", linkPath)
}

func copyRegularFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	return nil
}

func verifyCopiedTree(srcRoot, dstRoot string) error {
	srcCanon, err := canonicalDir(srcRoot)
	if err != nil {
		return err
	}
	return filepath.WalkDir(srcCanon, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		rel, err := filepath.Rel(srcCanon, path)
		if err != nil || rel == "." {
			return err
		}
		srcInfo, err := os.Lstat(path)
		if err != nil {
			return err
		}
		dstPath := filepath.Join(dstRoot, rel)
		dstInfo, err := os.Lstat(dstPath)
		if err != nil {
			return fmt.Errorf("missing copied entry %s: %w", rel, err)
		}
		if srcInfo.Mode().Type() != dstInfo.Mode().Type() {
			return fmt.Errorf("entry type mismatch at %s", rel)
		}
		if srcInfo.Mode().IsRegular() && srcInfo.Size() != dstInfo.Size() {
			return fmt.Errorf("size mismatch at %s: got %d want %d", rel, dstInfo.Size(), srcInfo.Size())
		}
		return nil
	})
}
