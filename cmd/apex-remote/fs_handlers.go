package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"apex/internal/remoteproto"
)

const gitTimeout = 15 * time.Second

func (s *Server) handleFSList(_ context.Context, params json.RawMessage) (any, error) {
	var p remoteproto.FSListParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, err.Error())
		}
	}
	dir, err := confinePath(s.root, p.Path)
	if err != nil {
		return nil, err
	}
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, remoteproto.NewRPCError(remoteproto.CodeNotFound, "directory not found")
		}
		return nil, remoteproto.NewRPCError(remoteproto.CodeInternalError, err.Error())
	}

	entries := make([]remoteproto.FSEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		if !p.ShowHidden && strings.HasPrefix(name, ".") {
			continue
		}
		fullPath := filepath.Join(dir, name)
		info, iErr := de.Info()
		if iErr != nil {
			continue
		}
		isDir := de.IsDir()
		var size int64
		if !isDir {
			size = info.Size()
		}
		entries = append(entries, remoteproto.FSEntry{
			Name:    name,
			Path:    fullPath,
			IsDir:   isDir,
			Size:    size,
			ModTime: info.ModTime().UTC().Format(time.RFC3339),
		})
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		li := strings.ToLower(entries[i].Name)
		lj := strings.ToLower(entries[j].Name)
		if li != lj {
			return li < lj
		}
		return entries[i].Name < entries[j].Name
	})

	truncated := false
	if len(entries) > remoteproto.MaxDirEntries {
		entries = entries[:remoteproto.MaxDirEntries]
		truncated = true
	}

	parent := ""
	if !sameOSPath(dir, s.root) {
		cand := filepath.Dir(dir)
		if isWithinOSPath(s.root, cand) {
			parent = cand
		}
	}

	return remoteproto.FSListResult{
		Path:      dir,
		Parent:    parent,
		Entries:   entries,
		Truncated: truncated,
	}, nil
}

func (s *Server) handleFSRead(_ context.Context, params json.RawMessage) (any, error) {
	var p remoteproto.FSReadParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, err.Error())
	}
	if p.Path == "" {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "path is required")
	}
	target, err := confinePath(s.root, p.Path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(target)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, remoteproto.NewRPCError(remoteproto.CodeNotFound, "file not found")
		}
		return nil, remoteproto.NewRPCError(remoteproto.CodeInternalError, err.Error())
	}
	if info.IsDir() {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "path is a directory")
	}

	maxBytes := p.MaxBytes
	if maxBytes <= 0 || maxBytes > remoteproto.MaxFileBytes {
		maxBytes = remoteproto.MaxFileBytes
	}

	f, err := os.Open(target)
	if err != nil {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInternalError, err.Error())
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInternalError, err.Error())
	}
	truncated := false
	if int64(len(data)) > maxBytes {
		data = data[:maxBytes]
		truncated = true
	}

	return remoteproto.FSReadResult{
		Path:       target,
		Name:       filepath.Base(target),
		Size:       info.Size(),
		ModTime:    info.ModTime().UTC().Format(time.RFC3339),
		DataBase64: base64.StdEncoding.EncodeToString(data),
		Truncated:  truncated,
	}, nil
}

func (s *Server) handleFSFind(ctx context.Context, params json.RawMessage) (any, error) {
	var p remoteproto.FSFindParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, err.Error())
		}
	}
	base, err := confinePath(s.root, p.RelDir)
	if err != nil {
		return nil, err
	}
	limit := p.Limit
	if limit <= 0 || limit > remoteproto.MaxFindEntries {
		limit = remoteproto.MaxFindEntries
	}
	query := strings.ToLower(p.Query)

	var paths []string
	errLimitReached := errors.New("find limit reached")
	walkErr := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		// Never follow symlinks escaping root; skip symlink entries pointing outside.
		if d.Type()&os.ModeSymlink != 0 {
			if _, cErr := confinePath(s.root, path); cErr != nil {
				return nil
			}
		}
		rel, rErr := filepath.Rel(base, path)
		if rErr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if query != "" && !strings.Contains(strings.ToLower(relSlash), query) {
			return nil
		}
		paths = append(paths, relSlash)
		if len(paths) >= limit {
			return errLimitReached
		}
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, errLimitReached) {
		if errors.Is(walkErr, context.Canceled) || errors.Is(walkErr, context.DeadlineExceeded) {
			return nil, remoteproto.NewRPCError(remoteproto.CodeInternalError, walkErr.Error())
		}
		return nil, remoteproto.NewRPCError(remoteproto.CodeInternalError, walkErr.Error())
	}
	if paths == nil {
		paths = []string{}
	}
	return remoteproto.FSFindResult{Paths: paths}, nil
}

func (s *Server) handleGitBranch(ctx context.Context, params json.RawMessage) (any, error) {
	var p remoteproto.GitBranchParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, err.Error())
		}
	}
	dir, err := confinePath(s.root, p.RelDir)
	if err != nil {
		return nil, err
	}
	branch, err := runGitBranch(ctx, dir)
	if err != nil {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInternalError, err.Error())
	}
	return remoteproto.GitBranchResult{Branch: branch}, nil
}

func (s *Server) handleGitStatus(ctx context.Context, params json.RawMessage) (any, error) {
	var p remoteproto.GitStatusParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, err.Error())
		}
	}
	dir, err := confinePath(s.root, p.RelDir)
	if err != nil {
		return nil, err
	}
	maxDiff := p.MaxDiffBytes
	if maxDiff <= 0 || maxDiff > remoteproto.MaxDiffBytes {
		maxDiff = remoteproto.MaxDiffBytes
	}

	branch, _ := runGitBranch(ctx, dir)
	statusOut, _, code, err := runGitCommand(ctx, dir, 512<<10, "status", "--porcelain=v1", "-z")
	if err != nil {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInternalError, err.Error())
	}
	if code != 0 {
		return nil, remoteproto.NewRPCError(remoteproto.CodeInternalError, "git status failed")
	}
	files := parseGitStatusPorcelainZ(statusOut)

	diffOut, diffTrunc, diffCode, diffErr := runGitCommand(ctx, dir, maxDiff, "diff", "--no-textconv", "--no-ext-diff", "--no-color", "HEAD")
	if diffErr != nil || diffCode != 0 {
		// Unborn repo without HEAD: fall back to unstaged diff.
		diffOut, diffTrunc, _, _ = runGitCommand(ctx, dir, maxDiff, "diff", "--no-textconv", "--no-ext-diff", "--no-color")
	}

	return remoteproto.GitStatusResult{
		Branch:    branch,
		Dir:       dir,
		Files:     files,
		Diff:      diffOut,
		Truncated: diffTrunc,
	}, nil
}

func runGitBranch(ctx context.Context, dir string) (string, error) {
	out, _, code, err := runGitCommand(ctx, dir, 4096, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", errors.New("not a git repository or HEAD unresolved")
	}
	return strings.TrimSpace(out), nil
}

func runGitCommand(parentCtx context.Context, dir string, maxBytes int, args ...string) (string, bool, int, error) {
	ctx, cancel := context.WithTimeout(parentCtx, gitTimeout)
	defer cancel()

	fullArgs := append([]string{"-c", "core.fsmonitor=false", "-C", dir}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	env := scrubTokenEnv(os.Environ())
	env = append(env, "LC_ALL=C", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	cmd.Env = env

	stdout := newLimitedBuffer(maxBytes)
	stderr := newLimitedBuffer(16 << 10)
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err := cmd.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return "", false, -1, err
		}
	}
	return stdout.String(), stdout.Truncated(), exitCode, nil
}

func parseGitStatusPorcelainZ(raw string) []remoteproto.GitFileStatus {
	if raw == "" {
		return []remoteproto.GitFileStatus{}
	}
	parts := strings.Split(raw, "\x00")
	files := make([]remoteproto.GitFileStatus, 0, len(parts))
	for i := 0; i < len(parts); i++ {
		rec := parts[i]
		if len(rec) < 4 {
			continue
		}
		status := strings.TrimSpace(rec[:2])
		path := rec[3:]
		// Rename/copy entries are followed by the original path record in -z format.
		if len(rec) >= 2 && (rec[0] == 'R' || rec[0] == 'C') && i+1 < len(parts) {
			i++
		}
		files = append(files, remoteproto.GitFileStatus{
			Path:   path,
			Status: status,
		})
	}
	return files
}

type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func newLimitedBuffer(limit int) *limitedBuffer {
	if limit <= 0 {
		limit = 1
	}
	return &limitedBuffer{limit: limit}
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rem := b.limit - b.buf.Len()
	if rem <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > rem {
		b.buf.Write(p[:rem])
		b.truncated = true
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *limitedBuffer) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}
