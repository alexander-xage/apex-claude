package envexec

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"apex/app/internal/acp"
	"apex/internal/config"
	"apex/internal/sandbox"
)

func (m *Manager) localStatus(spec WorkspaceSpec) Status {
	st := Status{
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
	if isSandboxActive(spec.Config) {
		caps := sandbox.DetectCapabilitiesFor(m.hostOS, runtime.GOARCH, m.runner.LookPath)
		st.SandboxMode = spec.Config.Sandbox.Mode
		st.SandboxNetwork = effectiveSandboxNetwork(spec.Config)
		st.SandboxBackend = caps.Backend
	}
	m.applyStatusMetadata(spec, &st)
	return st
}

func (m *Manager) localProbe(ctx context.Context, spec WorkspaceSpec) (ProbeResult, error) {
	st := m.localStatus(spec)
	caps := sandbox.DetectCapabilitiesFor(m.hostOS, runtime.GOARCH, m.runner.LookPath)
	res := ProbeResult{
		Status:          st,
		Reachable:       true,
		GuestOS:         m.hostOS,
		AvailableAgents: []string{},
		SandboxCaps:     &caps,
	}
	if info, ok := m.getCachedHelper(workspaceKey(spec)); ok && info.Installed {
		res.HelperInstalled = true
		res.HelperVersion = info.Version
		res.HelperPath = info.Path
	} else if bin, _, err := m.findVerifiedBundledHelper(m.hostOS, runtime.GOARCH); err == nil {
		res.HelperInstalled = true
		res.HelperPath = bin.Path
		res.HelperVersion = m.HelperBundleStatus().Version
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

func (m *Manager) localPrepareACPLaunch(spec WorkspaceSpec, agent acp.AgentConfig, hostCwd string, vaultShellEnv []string) (LaunchSpec, error) {
	if isSandboxActive(spec.Config) {
		// Keep WorkspaceRoot anchored at spec.RepoRoot so worktree .git and .apex/config.json
		// remain accessible and repo-relative sandbox paths resolve consistently.
		root := spec.RepoRoot
		if root == "" {
			root = hostCwd
		}
		extraEnv := make([]string, 0, len(agent.Env)+len(vaultShellEnv))
		extraEnv = append(extraEnv, agent.Env...)
		extraEnv = append(extraEnv, vaultShellEnv...)
		policy := sandbox.PolicyFromConfig(root, spec.Config, extraEnv)
		// Resolve ~/ and repo-relative sandbox paths against root so sandbox.ValidatePolicy
		// receives canonical absolute paths.
		resolveSlice := func(in []string) ([]string, error) {
			if len(in) == 0 {
				return nil, nil
			}
			out := make([]string, 0, len(in))
			for _, raw := range in {
				p, rerr := resolveLocalSandboxPath(root, raw)
				if rerr != nil {
					return nil, rerr
				}
				out = append(out, p)
			}
			return out, nil
		}
		var rerr error
		if policy.ReadOnlyPaths, rerr = resolveSlice(policy.ReadOnlyPaths); rerr != nil {
			return LaunchSpec{}, fmt.Errorf("envexec: resolve local sandbox readOnlyPaths: %w", rerr)
		}
		if policy.WritablePaths, rerr = resolveSlice(policy.WritablePaths); rerr != nil {
			return LaunchSpec{}, fmt.Errorf("envexec: resolve local sandbox writablePaths: %w", rerr)
		}
		if policy.DenyPaths, rerr = resolveSlice(policy.DenyPaths); rerr != nil {
			return LaunchSpec{}, fmt.Errorf("envexec: resolve local sandbox denyPaths: %w", rerr)
		}
		sysRO, sysRW := computeTrustedLocalSandboxPaths(spec, agent, extraEnv, root, hostCwd)
		policy.SystemReadOnlyPaths = sysRO
		policy.SystemWritablePaths = sysRW
		var extraPathDirs []string
		if d := filepath.Dir(agent.Command); d != "" && d != "." {
			extraPathDirs = append(extraPathDirs, d)
		}
		prep, err := sandbox.PrepareFor(m.hostOS, m.runner.LookPath, acp.EnrichedEnviron(extraPathDirs...), policy, agent.Command, agent.Args)
		if err != nil {
			return LaunchSpec{}, fmt.Errorf("envexec: prepare local sandbox: %w", err)
		}
		oldCleanup := agent.OnCleanup
		prepCleanup := prep.Cleanup
		var once sync.Once
		agent.OnCleanup = func() {
			once.Do(func() {
				if prepCleanup != nil {
					prepCleanup()
				}
				if oldCleanup != nil {
					oldCleanup()
				}
			})
		}
		agent.Command = prep.Command
		agent.Args = prep.Args
		agent.Env = prep.Env
		agent.Alternates = nil
		dir := hostCwd
		if dir == "" {
			dir = prep.Dir
		}
		mcpFwd := true
		mcpNotice := ""
		if prep.NetworkPolicy == config.NetworkDeny || (prep.Backend == sandbox.BackendBubblewrap && prep.NetworkPolicy == config.NetworkLoopback) {
			mcpFwd = false
			mcpNotice = fmt.Sprintf("MCP forwarding is disabled under local sandbox network policy %q (%s); host localhost MCP servers are unreachable.", prep.NetworkPolicy, prep.Backend)
		}
		return LaunchSpec{
			AgentConfig:    agent,
			HostDir:        dir,
			GuestWorkDir:   dir,
			EnvTarget:      config.EnvLocal,
			EnvSummary:     "Local",
			MCPForwarded:   mcpFwd,
			MCPNotice:      mcpNotice,
			SandboxMode:    spec.Config.Sandbox.Mode,
			SandboxBackend: prep.Backend,
		}, nil
	}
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
	}, nil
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
	res, err := m.runner.Run(gctx, "git", []string{"-c", "core.fsmonitor=false", "-C", dir, "ls-files", "--cached", "--others", "--exclude-standard"}, "", acp.SanitizedEnviron(), defaultExecMaxOutput)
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
	res, err := m.runner.Run(bctx, "git", []string{"-c", "core.fsmonitor=false", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD"}, "", acp.SanitizedEnviron(), 4096)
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
	res, err := m.runner.Run(sctx, "git", []string{"-c", "core.fsmonitor=false", "-C", dir, "status", "--porcelain=v1", "-uall"}, "", acp.SanitizedEnviron(), defaultExecMaxOutput)
	if err != nil && res.ExitCode != 0 {
		return out, fmt.Errorf("envexec: git status failed: %w", err)
	}
	out.Files = parseGitPorcelain(res.Stdout)

	dctx, dcancel := context.WithTimeout(ctx, 8*time.Second)
	defer dcancel()
	dres, _ := m.runner.Run(dctx, "git", []string{"-c", "core.fsmonitor=false", "-C", dir, "diff", "--no-color", "--no-textconv", "--no-ext-diff"}, "", acp.SanitizedEnviron(), defaultGitDiffMaxByte+1)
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

func computeTrustedLocalSandboxPaths(spec WorkspaceSpec, agent acp.AgentConfig, extraEnv []string, root, hostCwd string) (sysRO, sysRW []string) {
	home, _ := os.UserHomeDir()
	cleanHome := ""
	if home != "" {
		cleanHome = filepath.Clean(home)
	}
	seenRO := map[string]bool{}
	seenRW := map[string]bool{}
	isSafeDir := func(raw string) (string, bool) {
		if strings.TrimSpace(raw) == "" {
			return "", false
		}
		clean := filepath.Clean(raw)
		if !filepath.IsAbs(clean) || clean == "/" || clean == `\` {
			return "", false
		}
		if cleanHome != "" && clean == cleanHome {
			return "", false
		}
		info, err := os.Stat(clean)
		if err != nil || !info.IsDir() {
			return "", false
		}
		return clean, true
	}
	addRO := func(raw string) {
		d, ok := isSafeDir(raw)
		if !ok || seenRO[d] {
			return
		}
		seenRO[d] = true
		sysRO = append(sysRO, d)
	}
	addRW := func(raw string) {
		d, ok := isSafeDir(raw)
		if !ok || seenRW[d] {
			return
		}
		seenRW[d] = true
		sysRW = append(sysRW, d)
	}

	addHarnessDir := func(rawPath string) {
		if rawPath == "" || !filepath.IsAbs(rawPath) {
			return
		}
		cmdDir := filepath.Dir(filepath.Clean(rawPath))
		switch cmdDir {
		case "/bin", "/usr/bin", "/sbin", "/usr/sbin":
		default:
			addRO(cmdDir)
			// If installed under .../harnesses/bin/<harness>/..., grant the <harness> dir read-only.
			parts := strings.Split(filepath.ToSlash(cmdDir), "/")
			for i := 0; i+2 < len(parts); i++ {
				if parts[i] == "harnesses" && parts[i+1] == "bin" {
					addRO(filepath.FromSlash(strings.Join(parts[:i+3], "/")))
					break
				}
			}
		}
	}

	// Harness binary directory (plus managed harness root under harnesses/bin/<id>),
	// inspecting both agent.Command and script entrypoint args (e.g. `node .../harnesses/bin/claude/claude-sdk-acp.mjs`
	// or `node .../harnesses/bin/codex/node_modules/@agentclientprotocol/codex-acp/dist/index.js`).
	addHarnessDir(agent.Command)
	for _, arg := range agent.Args {
		if !filepath.IsAbs(arg) {
			continue
		}
		if strings.Contains(filepath.ToSlash(arg), "/harnesses/bin/") {
			addHarnessDir(arg)
		}
	}
	if cleanHome != "" {
		addRO(filepath.Join(cleanHome, ".local", "bin"))
		addRO(filepath.Join(cleanHome, ".agents", "skills"))
	}
	addRO(spec.ResolvedSkillsDir)

	// Writable hostCwd when outside spec.RepoRoot (e.g. offloaded worker worktree).
	if hostCwd != "" && root != "" {
		cleanRoot := filepath.Clean(root)
		cleanCwd := filepath.Clean(hostCwd)
		if cleanCwd != cleanRoot && !strings.HasPrefix(cleanCwd, cleanRoot+string(filepath.Separator)) {
			addRW(cleanCwd)
		}
	}
	// Thread-specific harness account dirs (never the whole ApexCode stateDir).
	for _, entry := range extraEnv {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || v == "" {
			continue
		}
		if k == "CLAUDE_CONFIG_DIR" || k == "CODEX_HOME" {
			addRW(v)
		}
	}
	for i := 0; i+1 < len(agent.Args); i++ {
		if agent.Args[i] == "--gemini-dir" && agent.Args[i+1] != "" {
			addRW(agent.Args[i+1])
		}
	}
	// Offloaded Apex state / workers dirs (112).
	addRW(spec.ResolvedStateDir)
	addRW(spec.ResolvedWorkersDir)
	return sysRO, sysRW
}
