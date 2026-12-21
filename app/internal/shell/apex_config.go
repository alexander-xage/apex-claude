package shell

import (
	"errors"
	"os"
	"path/filepath"

	"apex/internal/config"
	"apex/internal/layout"
)

// ProjectConfigSnapshot represents a repo's static Apex configuration plus resolved directories.
type ProjectConfigSnapshot struct {
	Root               string        `json:"root"`
	Exists             bool          `json:"exists"`
	ConfigPath         string        `json:"configPath,omitempty"`
	UseRootFile        bool          `json:"useRootFile"`
	Config             config.Config `json:"config"`
	ResolvedStateDir   string        `json:"resolvedStateDir"`
	ResolvedWorkersDir string        `json:"resolvedWorkersDir"`
	ResolvedSkillsDir  string        `json:"resolvedSkillsDir"`
	Offloaded          bool          `json:"offloaded"`
	Error              string        `json:"error,omitempty"`
}

// SaveProjectConfigRequest writes or updates a repo's static Apex configuration.
type SaveProjectConfigRequest struct {
	RepoPath    string        `json:"repoPath"`
	Config      config.Config `json:"config"`
	UseRootFile bool          `json:"useRootFile"`
}

// OffloadApexStateRequest migrates a repo's Apex state (and optionally workers) to a target directory.
type OffloadApexStateRequest struct {
	RepoPath         string `json:"repoPath"`
	TargetStateDir   string `json:"targetStateDir"`
	TargetWorkersDir string `json:"targetWorkersDir,omitempty"`
	CopyOnly         bool   `json:"copyOnly,omitempty"`
	UseRootFile      bool   `json:"useRootFile,omitempty"`
}

// OffloadApexStateResult reports the outcome of OffloadApexState.
type OffloadApexStateResult struct {
	Root          string `json:"root"`
	ConfigPath    string `json:"configPath"`
	OldStateDir   string `json:"oldStateDir"`
	NewStateDir   string `json:"newStateDir"`
	OldWorkersDir string `json:"oldWorkersDir,omitempty"`
	NewWorkersDir string `json:"newWorkersDir,omitempty"`
	CopiedFiles   int    `json:"copiedFiles"`
	CopyOnly      bool   `json:"copyOnly"`
	Offloaded     bool   `json:"offloaded"`
}

// GetProjectConfig returns the repo's static config (if any), resolved paths, and any parse/validation error.
func (s *ApexService) GetProjectConfig(repoPath string) (ProjectConfigSnapshot, error) {
	r, err := s.resolve(repoPath)
	if err != nil {
		return ProjectConfigSnapshot{}, err
	}
	return buildProjectConfigSnapshot(r.root), nil
}

func buildProjectConfigSnapshot(root string) ProjectConfigSnapshot {
	snap := ProjectConfigSnapshot{
		Root:               root,
		Config:             config.Config{Version: config.CurrentVersion},
		ResolvedStateDir:   filepath.Join(root, layout.Apex.State),
		ResolvedWorkersDir: filepath.Join(root, layout.Apex.State, "workers"),
		ResolvedSkillsDir:  filepath.Join(root, layout.Apex.Skills),
	}
	cfg, cfgPath, err := config.Load(root)
	if err != nil {
		if cfgPath == "" {
			cfgPath, _ = config.Find(root)
		}
		snap.Exists = cfgPath != ""
		snap.ConfigPath = cfgPath
		snap.UseRootFile = cfgPath != "" && filepath.Base(cfgPath) == config.RootRelPath
		snap.Error = coded(err).Error()
		return snap
	}
	if cfg == nil {
		lay := layout.ForRepo(root)
		snap.ResolvedStateDir = lay.StateDir(root)
		snap.ResolvedSkillsDir = lay.SkillsDir(root)
		return snap
	}
	snap.Exists = true
	snap.ConfigPath = cfgPath
	snap.UseRootFile = filepath.Base(cfgPath) == config.RootRelPath
	snap.Config = *cfg
	if d, rerr := config.ResolvedStateDir(root, cfg); rerr == nil {
		snap.ResolvedStateDir = d
	}
	if d, rerr := config.ResolvedWorkersDir(root, cfg); rerr == nil {
		snap.ResolvedWorkersDir = d
	}
	if d, rerr := config.ResolvedSkillsDir(root, cfg); rerr == nil {
		snap.ResolvedSkillsDir = d
	}
	snap.Offloaded = config.IsOffloaded(root, cfg)
	return snap
}

// SaveProjectConfig validates and persists a repo's static Apex configuration. When switching between
// .apex/config.json and apex.config.json, the stale file is removed only after the new file is written cleanly.
func (s *ApexService) SaveProjectConfig(req SaveProjectConfigRequest) (ProjectConfigSnapshot, error) {
	r, err := s.resolve(req.RepoPath)
	if err != nil {
		return ProjectConfigSnapshot{}, err
	}
	cfg := req.Config
	if cfg.Version == 0 {
		cfg.Version = config.CurrentVersion
	}
	err = s.mutate(r, ScopeAll, func() error {
		oldPath, hadOld := config.Find(r.root)
		newPath, serr := config.Save(r.root, &cfg, req.UseRootFile)
		if serr != nil {
			return serr
		}
		if hadOld && filepath.Clean(oldPath) != filepath.Clean(newPath) {
			if rerr := os.Remove(oldPath); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				return rerr
			}
		}
		return nil
	})
	if err != nil {
		return ProjectConfigSnapshot{}, err
	}
	if s.workspaces != nil {
		s.workspaces.EmitChanged()
	}
	return buildProjectConfigSnapshot(r.root), nil
}

// OffloadApexState migrates a repo's Apex state directory (and optionally workers directory) to target paths and
// writes the updated static config file.
func (s *ApexService) OffloadApexState(req OffloadApexStateRequest) (OffloadApexStateResult, error) {
	r, err := s.resolve(req.RepoPath)
	if err != nil {
		return OffloadApexStateResult{}, err
	}
	var res config.OffloadResult
	err = s.mutate(r, ScopeAll, func() error {
		var oerr error
		res, oerr = config.OffloadState(r.root, config.OffloadOptions{
			StateDir:   req.TargetStateDir,
			WorkersDir: req.TargetWorkersDir,
			CopyOnly:   req.CopyOnly,
			RootFile:   req.UseRootFile,
		})
		return oerr
	})
	if err != nil {
		return OffloadApexStateResult{}, err
	}
	if s.workspaces != nil {
		s.workspaces.EmitChanged()
	}
	cfg, _, _ := config.Load(r.root)
	return OffloadApexStateResult{
		Root:          r.root,
		ConfigPath:    res.ConfigPath,
		OldStateDir:   res.OldStateDir,
		NewStateDir:   res.NewStateDir,
		OldWorkersDir: res.OldWorkersDir,
		NewWorkersDir: res.NewWorkersDir,
		CopiedFiles:   res.CopiedFiles,
		CopyOnly:      res.CopyOnly,
		Offloaded:     config.IsOffloaded(r.root, cfg),
	}, nil
}
