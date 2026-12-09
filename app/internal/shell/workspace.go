package shell

import (
	"path/filepath"

	"apex/internal/layout"
	"apex/internal/repo"
)

// WorkspaceInfo mirrors `apex where --json` key for key, plus workersEnabled. Workers is empty, and omitted, when
// the repo has no .apex/workers/ dir, exactly as the CLI omits it.
type WorkspaceInfo struct {
	Root           string `json:"root"`
	Layout         string `json:"layout"`
	State          string `json:"state"`
	Skills         string `json:"skills"`
	Framing        string `json:"framing"`
	Workers        string `json:"workers,omitempty"`
	WorkersEnabled bool   `json:"workersEnabled"`
	Live           string `json:"live"`
	Git            string `json:"git"`
	Tiers          string `json:"tiers"`
}

// Workspace resolves the apex paths for the repo containing dir, the same way `apex where` does.
func Workspace(dir string) (WorkspaceInfo, error) {
	root, err := repo.Main(dir)
	if err != nil {
		return WorkspaceInfo{}, err
	}
	lay := layout.ForRepo(root)
	info := WorkspaceInfo{
		Root:    root,
		Layout:  lay.Name,
		State:   filepath.Join(root, lay.State),
		Skills:  filepath.Join(root, lay.Skills),
		Framing: lay.FramingFile(root),
		Live:    lay.Shared(root, "LIVE.md"),
		Git:     lay.Shared(root, "git.md"),
		Tiers:   lay.Shared(root, "tiers.md"),
	}
	if layout.WorkersEnabled(root) {
		info.Workers = layout.Workers(root)
		info.WorkersEnabled = true
	}
	return info, nil
}
