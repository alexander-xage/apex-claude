package envexec

import (
	"context"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"apex/internal/config"
)

func (m *Manager) execGuestScript(ctx context.Context, spec WorkspaceSpec, guestDir, body string, env []string, timeout time.Duration, maxOutput int) (ExecResult, error) {
	target := normalizedTarget(spec.Config.Target)
	switch target {
	case config.EnvWSL:
		return m.wslExecScript(ctx, spec, guestDir, body, env, timeout, maxOutput)
	case config.EnvTart, config.EnvVM, config.EnvRemote:
		return m.sshExecScript(ctx, spec, guestDir, body, env, timeout, maxOutput)
	default:
		return ExecResult{ExitCode: -1}, fmt.Errorf("envexec: remote exec unsupported for target %q", target)
	}
}

func (m *Manager) resolveGuestDir(spec WorkspaceSpec, guestPath string) (string, error) {
	p := strings.TrimSpace(guestPath)
	if p == "" {
		p = spec.Config.WorkDir
	}
	if p == "" {
		p = "/"
	}
	if err := ValidateBrowsePath(p); err != nil {
		return "", fmt.Errorf("envexec: %w", err)
	}
	return path.Clean(p), nil
}

func (m *Manager) remoteListDir(ctx context.Context, spec WorkspaceSpec, guestPath string, showHidden bool) ([]RemoteDirEntry, string, error) {
	dir, err := m.resolveGuestDir(spec, guestPath)
	if err != nil {
		return nil, "", err
	}
	hiddenFlag := 0
	if showHidden {
		hiddenFlag = 1
	}
	script := fmt.Sprintf(
		`d=%s
if [ ! -d "$d" ]; then echo "not a directory" >&2; exit 2; fi
for p in "$d"/* "$d"/.[!.]* "$d"/..?*; do
  [ -e "$p" ] || [ -L "$p" ] || continue
  name=${p##*/}
  if [ %d -eq 0 ] && [ "${name#.}" != "$name" ]; then continue; fi
  if [ -d "$p" ]; then kind=d; else kind=f; fi
  size=$(stat -c '%%s' "$p" 2>/dev/null || stat -f '%%z' "$p" 2>/dev/null || echo 0)
  mtime=$(stat -c '%%Y' "$p" 2>/dev/null || stat -f '%%m' "$p" 2>/dev/null || echo 0)
  printf '%%s\t%%s\t%%s\t%%s\n' "$kind" "$size" "$mtime" "$name"
done`,
		PosixQuote(dir),
		hiddenFlag,
	)
	res, err := m.execGuestScript(ctx, spec, "", script, nil, defaultExecTimeout, defaultExecMaxOutput)
	if err != nil && res.ExitCode != 0 {
		return nil, dir, fmt.Errorf("envexec: list remote dir %q: %s", dir, strings.TrimSpace(res.Stderr))
	}
	entries := []RemoteDirEntry{}
	for _, line := range strings.Split(strings.ReplaceAll(res.Stdout, "\r\n", "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 4)
		if len(parts) != 4 {
			continue
		}
		name := parts[3]
		if name == "" || name == "." || name == ".." || strings.ContainsRune(name, '/') || strings.ContainsRune(name, '\x00') {
			continue
		}
		size, _ := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		entries = append(entries, RemoteDirEntry{
			Name:    name,
			Path:    path.Clean(dir + "/" + name),
			IsDir:   parts[0] == "d",
			Size:    size,
			ModTime: formatUnixModTime(parts[2]),
		})
	}
	sortDirEntries(entries)
	return entries, dir, nil
}

func (m *Manager) remoteReadFile(ctx context.Context, spec WorkspaceSpec, guestPath string, maxBytes int64) (RemoteFileData, error) {
	if maxBytes <= 0 {
		maxBytes = defaultReadMaxBytes
	}
	p := strings.TrimSpace(guestPath)
	if p == "" {
		return RemoteFileData{}, fmt.Errorf("envexec: guestPath is required")
	}
	if err := ValidateBrowsePath(p); err != nil {
		return RemoteFileData{}, fmt.Errorf("envexec: %w", err)
	}
	clean := path.Clean(p)
	script := fmt.Sprintf(
		`p=%s
if [ -d "$p" ]; then echo "is a directory" >&2; exit 2; fi
if [ ! -f "$p" ]; then echo "file not found" >&2; exit 3; fi
size=$(stat -c '%%s' "$p" 2>/dev/null || stat -f '%%z' "$p" 2>/dev/null || wc -c < "$p" | tr -d ' ')
mtime=$(stat -c '%%Y' "$p" 2>/dev/null || stat -f '%%m' "$p" 2>/dev/null || echo 0)
printf '%%s\t%%s\n' "$size" "$mtime"
head -c %d "$p"`,
		PosixQuote(clean),
		maxBytes+1,
	)
	res, err := m.execGuestScript(ctx, spec, "", script, nil, defaultExecTimeout, int(maxBytes)+1024)
	if err != nil && res.ExitCode != 0 {
		return RemoteFileData{}, fmt.Errorf("envexec: read remote file %q: %s", clean, strings.TrimSpace(res.Stderr))
	}
	header, body, ok := splitFirstLineBytes([]byte(res.Stdout))
	if !ok {
		return RemoteFileData{}, fmt.Errorf("envexec: malformed response reading %q", clean)
	}
	parts := strings.SplitN(header, "\t", 2)
	var size int64
	var modTime string
	if len(parts) >= 1 {
		size, _ = strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
	}
	if len(parts) >= 2 {
		modTime = formatUnixModTime(parts[1])
	}
	truncated := int64(len(body)) > maxBytes || size > maxBytes
	if int64(len(body)) > maxBytes {
		body = body[:maxBytes]
	}
	return RemoteFileData{
		Path:      clean,
		Name:      path.Base(clean),
		Size:      size,
		ModTime:   modTime,
		Data:      body,
		Truncated: truncated,
	}, nil
}

func (m *Manager) remoteListFiles(ctx context.Context, spec WorkspaceSpec, guestDir, query string, limit int) ([]string, error) {
	if limit <= 0 {
		limit = defaultListFilesLimit
	}
	if limit > maxListFilesLimit {
		limit = maxListFilesLimit
	}
	dir, err := m.resolveGuestDir(spec, guestDir)
	if err != nil {
		return nil, err
	}
	// Never interpolate query into shell; filter safely in Go after listing.
	script := fmt.Sprintf(
		`d=%s
if command -v git >/dev/null 2>&1 && git -c core.fsmonitor=false -C "$d" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  git -c core.fsmonitor=false -C "$d" ls-files --cached --others --exclude-standard
else
  find "$d" -maxdepth 6 \( -name .git -o -name node_modules \) -prune -o -type f -print 2>/dev/null | while IFS= read -r p; do printf '%%s\n' "${p#"$d"/}"; done
fi`,
		PosixQuote(dir),
	)
	res, err := m.execGuestScript(ctx, spec, "", script, nil, defaultExecTimeout, defaultExecMaxOutput)
	if err != nil && res.Stdout == "" {
		return nil, fmt.Errorf("envexec: list remote files in %q: %s", dir, strings.TrimSpace(res.Stderr))
	}
	return filterAndLimitLines(res.Stdout, strings.ToLower(strings.TrimSpace(query)), limit), nil
}

func (m *Manager) remoteGitBranch(ctx context.Context, spec WorkspaceSpec, guestDir string) string {
	dir, err := m.resolveGuestDir(spec, guestDir)
	if err != nil || dir == "/" {
		return ""
	}
	script := fmt.Sprintf(`git -c core.fsmonitor=false -C %s rev-parse --abbrev-ref HEAD 2>/dev/null`, PosixQuote(dir))
	res, err := m.execGuestScript(ctx, spec, "", script, nil, 8*time.Second, 4096)
	if err != nil || res.ExitCode != 0 {
		return ""
	}
	return strings.TrimSpace(res.Stdout)
}

func (m *Manager) remoteGitStatus(ctx context.Context, spec WorkspaceSpec, guestDir string) (GitStatusResult, error) {
	dir, err := m.resolveGuestDir(spec, guestDir)
	if err != nil {
		return GitStatusResult{}, err
	}
	out := GitStatusResult{
		GuestDir: dir,
		Files:    []GitStatusEntry{},
	}
	out.Branch = m.remoteGitBranch(ctx, spec, dir)

	statusScript := fmt.Sprintf(`git -c core.fsmonitor=false -C %s status --porcelain=v1 -uall`, PosixQuote(dir))
	sres, err := m.execGuestScript(ctx, spec, "", statusScript, nil, defaultExecTimeout, defaultExecMaxOutput)
	if err != nil && sres.ExitCode != 0 {
		return out, fmt.Errorf("envexec: remote git status failed: %s", strings.TrimSpace(sres.Stderr))
	}
	out.Files = parseGitPorcelain(sres.Stdout)

	diffScript := fmt.Sprintf(`git -c core.fsmonitor=false -C %s diff --no-color --no-textconv --no-ext-diff`, PosixQuote(dir))
	dres, _ := m.execGuestScript(ctx, spec, "", diffScript, nil, defaultExecTimeout, defaultGitDiffMaxByte+1)
	if len(dres.Stdout) > defaultGitDiffMaxByte {
		out.Diff = dres.Stdout[:defaultGitDiffMaxByte]
		out.Truncated = true
	} else {
		out.Diff = dres.Stdout
	}
	return out, nil
}
