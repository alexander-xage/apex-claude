// Package layout resolves where an Agent's files live. A repo is on the apex layout (.apex/ state, .agents/skills/,
// AGENTS.md) or the legacy Claude-only layout (.claude/ state and skills, CLAUDE.md); each Agent is found by its skill.
package layout

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"apex/internal/config"
	"apex/internal/exit"
)

type Layout struct {
	Name       string // apex | legacy
	State      string // default relative state dir
	Skills     string // default relative skills dir
	Framing    string
	StateAbs   string // optional resolved absolute state dir (from static config)
	SkillsAbs  string // optional resolved absolute skills dir (from static config)
	ConfigPath string // optional config file path
	Offloaded  bool   // true when state/workers live outside <root>/.apex
}

var (
	Apex   = Layout{Name: "apex", State: ".apex", Skills: filepath.Join(".agents", "skills"), Framing: "AGENTS.md"}
	Legacy = Layout{Name: "legacy", State: ".claude", Skills: filepath.Join(".claude", "skills"), Framing: "CLAUDE.md"}
)

// Reserved names are directories of .apex/ itself, so on the apex layout an Agent's private dir would collide.
var Reserved = []string{"ledger", "workers", "worktrees"}

// StateDir returns the resolved absolute state directory for root.
func (l Layout) StateDir(root string) string {
	if l.StateAbs != "" {
		return l.StateAbs
	}
	return filepath.Join(root, l.State)
}

// SkillsDir returns the resolved absolute skills directory for root.
func (l Layout) SkillsDir(root string) string {
	if l.SkillsAbs != "" {
		return l.SkillsAbs
	}
	return filepath.Join(root, l.Skills)
}

func (l Layout) Skill(root, agent string) string {
	return filepath.Join(l.SkillsDir(root), agent, "SKILL.md")
}

func (l Layout) Ledger(root, agent string) string {
	return filepath.Join(l.StateDir(root), "ledger", agent)
}

// Private is the Agent's own notes dir.
func (l Layout) Private(root, agent string) string {
	if l.Name == Legacy.Name {
		return filepath.Join(root, ".claude", "apex", agent)
	}
	return filepath.Join(l.StateDir(root), agent)
}

// Shared is a repo-wide state file such as LIVE.md, git.md or tiers.md.
func (l Layout) Shared(root, file string) string { return filepath.Join(l.StateDir(root), file) }

func (l Layout) FramingFile(root string) string { return filepath.Join(root, l.Framing) }

// Workers is where worker worktrees and their manifests live, honoring static config when present.
func Workers(root string) string {
	if cfg, _, err := config.Load(root); err == nil && cfg != nil {
		if dir, err := config.ResolvedWorkersDir(root, cfg); err == nil {
			return dir
		}
	}
	return filepath.Join(root, ".apex", "workers")
}

// WorkersEnabled reports whether repo-level apex worker tracking is initialized (the resolved workers dir exists).
func WorkersEnabled(root string) bool {
	info, err := os.Stat(Workers(root))
	return err == nil && info.IsDir()
}

func configuredApex(root string, cfg *config.Config, cfgPath string) (Layout, error) {
	lay := Apex
	if cfg == nil {
		return lay, nil
	}
	stateDir, err := config.ResolvedStateDir(root, cfg)
	if err != nil {
		return Layout{}, fmt.Errorf("%w: invalid stateDir in %s: %v", exit.Corrupt, cfgPath, err)
	}
	skillsDir, err := config.ResolvedSkillsDir(root, cfg)
	if err != nil {
		return Layout{}, fmt.Errorf("%w: invalid skillsDir in %s: %v", exit.Corrupt, cfgPath, err)
	}
	lay.StateAbs = stateDir
	lay.SkillsAbs = skillsDir
	lay.ConfigPath = cfgPath
	lay.Offloaded = config.IsOffloaded(root, cfg)
	return lay, nil
}

// ForAgent picks the layout of agent (already validated as a path segment) by where its skill lives, apex first. A
// ledger left behind on the other layout is a split ledger: reading one half would silently lose the other.
func ForAgent(root, agent string) (Layout, error) {
	cfg, cfgPath, err := config.Load(root)
	if err != nil {
		return Layout{}, err
	}
	apexLay, err := configuredApex(root, cfg, cfgPath)
	if err != nil {
		return Layout{}, err
	}
	for _, pair := range [][2]Layout{{apexLay, Legacy}, {Legacy, apexLay}} {
		l, other := pair[0], pair[1]
		ok, err := exists(l.Skill(root, agent))
		if err != nil {
			return Layout{}, err
		}
		if !ok {
			continue
		}
		if l.Name == Apex.Name && slices.Contains(Reserved, agent) {
			return Layout{}, fmt.Errorf("%w: agent name %q is reserved on the apex layout", exit.Usage, agent)
		}
		split, err := exists(other.Ledger(root, agent))
		if err != nil {
			return Layout{}, err
		}
		if split {
			return Layout{}, fmt.Errorf("%w: split ledger: %s has its skill at %s but a ledger at %s",
				exit.Corrupt, agent, l.Skill(root, agent), other.Ledger(root, agent))
		}
		return l, nil
	}
	return Layout{}, fmt.Errorf("%w: no agent %q (missing %s and %s): %w",
		exit.NotFound, agent, apexLay.Skill(root, agent), Legacy.Skill(root, agent), fs.ErrNotExist)
}

// ForRepoChecked resolves the repo layout and returns any static config (and its error if corrupt).
func ForRepoChecked(root string) (Layout, *config.Config, string, error) {
	cfg, cfgPath, err := config.Load(root)
	if err != nil {
		return Layout{}, nil, cfgPath, err
	}
	if cfg != nil {
		lay, err := configuredApex(root, cfg, cfgPath)
		if err != nil {
			return Layout{}, nil, cfgPath, err
		}
		return lay, cfg, cfgPath, nil
	}
	if ok, _ := exists(filepath.Join(root, Apex.Skills)); ok {
		return Apex, nil, "", nil
	}
	entries, _ := os.ReadDir(filepath.Join(root, ".apex"))
	for _, e := range entries {
		if e.Name() != "workers" {
			return Apex, nil, "", nil
		}
	}
	for _, p := range []string{filepath.Join(".claude", "ledger"), filepath.Join(".claude", "apex")} {
		if ok, _ := exists(filepath.Join(root, p)); ok {
			return Legacy, nil, "", nil
		}
	}
	return Apex, nil, "", nil
}

// ForRepo picks the layout for repo-wide paths: apex once anything of it exists, legacy if only legacy state does,
// apex for a fresh repo. Workers live under .apex/ on either layout, so .apex/workers alone does not count.
func ForRepo(root string) Layout {
	lay, _, _, err := ForRepoChecked(root)
	if err != nil {
		return Apex
	}
	return lay
}

type Root struct {
	Path   string
	Source string // repo | repo-claude | env | user | user-claude | user-codex | user-gemini
}

// Sources are the Root.Source values, in precedence order.
var Sources = []string{"repo", "repo-claude", "env", "user", "user-claude", "user-codex", "user-gemini"}

// SkillRoots lists every place skills are discovered, highest precedence first.
func SkillRoots(root string) []Root {
	repoSkills := filepath.Join(root, Apex.Skills)
	if cfg, _, err := config.Load(root); err == nil && cfg != nil {
		if dir, err := config.ResolvedSkillsDir(root, cfg); err == nil {
			repoSkills = dir
		}
	}
	roots := []Root{
		{repoSkills, "repo"},
		{filepath.Join(root, Legacy.Skills), "repo-claude"},
	}
	for _, p := range filepath.SplitList(os.Getenv("APEX_SKILLS_DIR")) {
		if p != "" {
			roots = append(roots, Root{p, "env"})
		}
	}
	home, _ := os.UserHomeDir()
	under := func(env string, rel ...string) string {
		if v := os.Getenv(env); env != "" && v != "" {
			return filepath.Join(v, "skills")
		}
		if home == "" {
			return ""
		}
		return filepath.Join(append([]string{home}, rel...)...)
	}
	for _, r := range []Root{
		{under("", ".agents", "skills"), "user"},
		{under("CLAUDE_CONFIG_DIR", ".claude", "skills"), "user-claude"},
		{under("CODEX_HOME", ".codex", "skills"), "user-codex"},
		{under("GEMINI_CONFIG_DIR", ".gemini", "config", "skills"), "user-gemini"},
	} {
		if r.Path != "" {
			roots = append(roots, r)
		}
	}
	return roots
}

func exists(p string) (bool, error) {
	_, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
