package envexec

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"apex/app/internal/acp"
	"apex/internal/config"
)

func (m *Manager) localStatus(spec WorkspaceSpec) Status {
	return Status{
		WorkspaceID:     spec.WorkspaceID,
		RepoRoot:        spec.RepoRoot,
		Target:          config.EnvLocal,
		State:           StateReady,
		Summary:         "Local",
		HostOS:          m.hostOS,
		SupportedOnHost: true,
		GuestWorkDir:    spec.RepoRoot,
		ForwardMCP:      true,
		CheckedAt:       nowRFC3339(),
	}
}

func (m *Manager) localProbe(ctx context.Context, spec WorkspaceSpec) (ProbeResult, error) {
	st := m.localStatus(spec)
	res := ProbeResult{
		Status:          st,
		Reachable:       true,
		GuestOS:         m.hostOS,
		AvailableAgents: []string{},
	}
	if spec.RepoRoot != "" {
		if info, err := os.Stat(spec.RepoRoot); err == nil && info.IsDir() {
			res.GuestWorkDirOK = true
			res.GitBranch = m.localGitBranch(ctx, spec.RepoRoot)
		} else {
			res.Warnings = append(res.Warnings, fmt.Sprintf("repo root %q not accessible", spec.RepoRoot))
		}
	}
	for _, a := range acp.Agents() {
		if _, err := acp.Lookup(a.ID); err == nil {
			res.AvailableAgents = append(res.AvailableAgents, a.ID)
		}
	}
	return res, nil
}

func (m *Manager) localPrepareACPLaunch(spec WorkspaceSpec, agent acp.AgentConfig, hostCwd string, vaultShellEnv []string) LaunchSpec {
	if len(vaultShellEnv) > 0 {
		agent.Env = append(append([]string(nil), agent.Env...), vaultShellEnv...)
	}
	return LaunchSpec{
		AgentConfig:  agent,
		HostDir:      hostCwd,
		GuestWorkDir: hostCwd,
		EnvTarget:    config.EnvLocal,
		EnvSummary:   "Local",
		MCPForwarded: true,
	}
}

func localListDir(dir string, showHidden bool) ([]RemoteDirEntry, string, error) {
	clean := filepath.Clean(dir)
	items, err := os.ReadDir(clean)
	if err != nil {
		return nil, clean, err
	}
	entries := make([]RemoteDirEntry, 0, len(items))
	for _, item := range items {
		name := item.Name()
		if !showHidden && strings.HasPrefix(name, ".") {
			continue
		}
		var size int64
		var modTime string
		if info, err := item.Info(); err == nil {
			size = info.Size()
			modTime = info.ModTime().UTC().Format(time.RFC3339)
		}
		entries = append(entries, RemoteDirEntry{
			Name:    name,
			Path:    filepath.Join(clean, name),
			IsDir:   item.IsDir(),
			Size:    size,
			ModTime: modTime,
		})
	}
	sortDirEntries(entries)
	return entries, clean, nil
}

func localReadFile(filePath string, maxBytes int64) (RemoteFileData, error) {
	if maxBytes <= 0 {
		maxBytes = defaultReadMaxBytes
	}
	clean := filepath.Clean(filePath)
	f, err := os.Open(clean)
	if err != nil {
		return RemoteFileData{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return RemoteFileData{}, err
	}
	if info.IsDir() {
		return RemoteFileData{}, fmt.Errorf("envexec: %q is a directory", clean)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return RemoteFileData{}, err
	}
	truncated := int64(len(data)) > maxBytes
	if truncated {
		data = data[:maxBytes]
	}
	return RemoteFileData{
		Path:      clean,
		Name:      filepath.Base(clean),
		Size:      info.Size(),
		ModTime:   info.ModTime().UTC().Format(time.RFC3339),
		Data:      data,
		Truncated: truncated,
	}, nil
}

func (m *Manager) localListFiles(ctx context.Context, dir, query string, limit int) ([]string, error) {
	if limit <= 0 {
		limit = defaultListFilesLimit
	}
	if limit > maxListFilesLimit {
		limit = maxListFilesLimit
	}
	q := strings.ToLower(strings.TrimSpace(query))

	// Try git ls-files first for clean ignore-respecting results.
	gctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	res, err := m.runner.Run(gctx, "git", []string{"-C", dir, "ls-files", "--cached", "--others", "--exclude-standard"}, "", acp.SanitizedEnviron(), defaultExecMaxOutput)
	cancel()
	if err == nil && res.ExitCode == 0 {
		return filterAndLimitLines(res.Stdout, q, limit), nil
	}

	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || len(out) >= limit {
			if len(out) >= limit {
				return filepath.SkipAll
			}
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(dir, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if q == "" || strings.Contains(strings.ToLower(rel), q) {
			out = append(out, rel)
		}
		return nil
	})
	if out == nil {
		out = []string{}
	}
	return out, nil
}

func (m *Manager) localGitBranch(ctx context.Context, dir string) string {
	if dir == "" {
		return ""
	}
	bctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	res, err := m.runner.Run(bctx, "git", []string{"-C", dir, "rev-parse", "--abbrev-ref", "HEAD"}, "", acp.SanitizedEnviron(), 4096)
	if err != nil || res.ExitCode != 0 {
		return ""
	}
	return strings.TrimSpace(res.Stdout)
}

func (m *Manager) localGitStatus(ctx context.Context, dir string) (GitStatusResult, error) {
	out := GitStatusResult{
		GuestDir: dir,
		Files:    []GitStatusEntry{},
	}
	out.Branch = m.localGitBranch(ctx, dir)
	sctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	res, err := m.runner.Run(sctx, "git", []string{"-C", dir, "status", "--porcelain=v1", "-uall"}, "", acp.SanitizedEnviron(), defaultExecMaxOutput)
	if err != nil && res.ExitCode != 0 {
		return out, fmt.Errorf("envexec: git status failed: %w", err)
	}
	out.Files = parseGitPorcelain(res.Stdout)

	dctx, dcancel := context.WithTimeout(ctx, 8*time.Second)
	defer dcancel()
	dres, _ := m.runner.Run(dctx, "git", []string{"-C", dir, "diff", "--no-color"}, "", acp.SanitizedEnviron(), defaultGitDiffMaxByte+1)
	if len(dres.Stdout) > defaultGitDiffMaxByte {
		out.Diff = dres.Stdout[:defaultGitDiffMaxByte]
		out.Truncated = true
	} else {
		out.Diff = dres.Stdout
	}
	return out, nil
}

func sortDirEntries(entries []RemoteDirEntry) {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
}

func filterAndLimitLines(stdout, queryLower string, limit int) []string {
	out := []string{}
	for _, raw := range strings.Split(stdout, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if queryLower != "" && !strings.Contains(strings.ToLower(line), queryLower) {
			continue
		}
		out = append(out, line)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func parseGitPorcelain(stdout string) []GitStatusEntry {
	entries := []GitStatusEntry{}
	for _, line := range strings.Split(stdout, "\n") {
		if len(line) < 4 {
			continue
		}
		status := strings.TrimSpace(line[:2])
		filePath := strings.TrimSpace(line[3:])
		if filePath == "" {
			continue
		}
		// Handle rename lines "old -> new".
		if idx := strings.Index(filePath, " -> "); idx >= 0 {
			filePath = filePath[idx+4:]
		}
		entries = append(entries, GitStatusEntry{Path: filePath, Status: status})
	}
	return entries
}

func formatUnixModTime(raw string) string {
	sec, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || sec <= 0 {
		return ""
	}
	return time.Unix(sec, 0).UTC().Format(time.RFC3339)
}

func splitFirstLineBytes(b []byte) (string, []byte, bool) {
	idx := bytes.IndexByte(b, '\n')
	if idx < 0 {
		return "", b, false
	}
	return strings.TrimSuffix(string(b[:idx]), "\r"), b[idx+1:], true
}
