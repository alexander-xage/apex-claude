package shell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"apex/app/internal/envexec"
)

// FolderPicker opens a native OS directory selection dialog.
type FolderPicker interface {
	PickFolder(title string) (string, error)
}

// CloneWorkspaceRequest clones a remote git repository and registers it as a workspace.
type CloneWorkspaceRequest struct {
	URL       string `json:"url"`
	ParentDir string `json:"parentDir,omitempty"`
	Name      string `json:"name,omitempty"`
}

// WorkspaceService is the workspace registry bound to the frontend. Its Wails binding names are
// "apex/app/internal/shell.WorkspaceService.<Method>"; an error rejects the frontend promise with its message.
// Changes also arrive as EventWorkspacesChanged.
type WorkspaceService struct {
	reg      *WorkspaceRegistry
	sessions *SessionManager
	picker   FolderPicker
	env      *envexec.Manager
}

func NewWorkspaceService(reg *WorkspaceRegistry, sessions *SessionManager) *WorkspaceService {
	return &WorkspaceService{reg: reg, sessions: sessions}
}

func (s *WorkspaceService) SetFolderPicker(picker FolderPicker) {
	s.picker = picker
}

// SetEnvManager attaches the environment manager for guest filesystem browsing.
func (s *WorkspaceService) SetEnvManager(env *envexec.Manager) {
	s.env = env
}

// PickFolder opens the native OS folder chooser and returns the selected path (or "" if cancelled).
func (s *WorkspaceService) PickFolder(title string) (string, error) {
	if s.picker == nil {
		return "", errors.New("native folder picker unavailable")
	}
	if strings.TrimSpace(title) == "" {
		title = "Select Workspace Folder"
	}
	return s.picker.PickFolder(title)
}

// CloneWorkspace clones a git repository into ParentDir (default UIPref defaultProjectsDir, then ~/Documents/GitHub or ~) and registers it.
func (s *WorkspaceService) CloneWorkspace(req CloneWorkspaceRequest) (WorkspaceEntry, error) {
	parent := strings.TrimSpace(req.ParentDir)
	if parent == "" && s.reg != nil {
		parent = s.reg.defaultProjectsDir()
	}
	dest, err := cloneGitRepo(req.URL, parent, req.Name)
	if err != nil {
		return WorkspaceEntry{}, err
	}
	return s.reg.Add(AddWorkspaceRequest{
		Name:  strings.TrimSpace(req.Name),
		Roots: []string{dest},
	})
}

func cloneGitRepo(rawURL, parentDir, name string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", errors.New("git URL cannot be empty")
	}
	if strings.HasPrefix(rawURL, "-") {
		return "", errors.New("invalid git URL")
	}
	parent := resolveDefaultProjectsParent(parentDir)
	if parent == "" {
		return "", errors.New("resolve destination parent directory failed")
	}
	if strings.TrimSpace(parentDir) != "" {
		var err error
		parent, err = expandHomePath(parent)
		if err != nil {
			return "", fmt.Errorf("invalid parentDir: %w", err)
		}
	}
	cleanParent := filepath.Clean(parent)
	if !filepath.IsAbs(cleanParent) {
		return "", fmt.Errorf("parentDir %q is not an absolute path", parentDir)
	}
	if isFilesystemRoot(cleanParent) {
		return "", errors.New("parentDir cannot be a filesystem root")
	}
	if err := os.MkdirAll(cleanParent, 0o755); err != nil {
		return "", fmt.Errorf("create destination directory: %w", err)
	}

	repoName := deriveRepoNameFromURL(rawURL)
	if custom := strings.TrimSpace(name); custom != "" {
		if err := validateFolderName(custom); err != nil {
			return "", err
		}
		repoName = custom
	}
	dest := filepath.Join(cleanParent, repoName)
	if _, err := os.Lstat(dest); err == nil {
		return "", fmt.Errorf("destination %s already exists", dest)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "clone", "--", rawURL, dest)
	hideWindow(cmd)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return "", fmt.Errorf("git clone failed: %w (%s)", err, msg)
		}
		return "", fmt.Errorf("git clone failed: %w", err)
	}
	return dest, nil
}

func deriveRepoNameFromURL(rawURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(rawURL), `/\`)
	trimmed = strings.TrimSuffix(trimmed, ".git")
	if idx := strings.LastIndexAny(trimmed, `/\:`); idx >= 0 && idx+1 < len(trimmed) {
		trimmed = trimmed[idx+1:]
	}
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return "repo"
	}
	return trimmed
}

// ListWorkspaces returns the workspaces, pinned first.
func (s *WorkspaceService) ListWorkspaces() []WorkspaceEntry { return s.reg.List() }

// AddWorkspace registers a single repo, several repos or a plain directory.
func (s *WorkspaceService) AddWorkspace(req AddWorkspaceRequest) (WorkspaceEntry, error) {
	return s.reg.Add(req)
}

// RemoveWorkspace unregisters a workspace; it is refused while any thread belongs to it.
func (s *WorkspaceService) RemoveWorkspace(id string) error { return s.sessions.RemoveWorkspace(id) }

// PinWorkspace pins or unpins a workspace.
func (s *WorkspaceService) PinWorkspace(id string, pinned bool) error { return s.reg.Pin(id, pinned) }

// RenameWorkspace renames a workspace.
func (s *WorkspaceService) RenameWorkspace(id, name string) error { return s.reg.Rename(id, name) }

// GetActiveWorkspace returns the persisted active workspace id, or "" when none exists.
func (s *WorkspaceService) GetActiveWorkspace() string { return s.reg.ActiveID() }

// SetActiveWorkspace records id as the active workspace and persists it.
func (s *WorkspaceService) SetActiveWorkspace(id string) error { return s.reg.SetActive(id) }

// ServiceShutdown flushes pending workspace persistence when the app quits. Wails calls it; it is not bound.
func (s *WorkspaceService) ServiceShutdown() error {
	s.reg.mu.Lock()
	st := s.reg.store
	s.reg.mu.Unlock()
	if st != nil {
		_ = st.Flush()
	}
	return nil
}
