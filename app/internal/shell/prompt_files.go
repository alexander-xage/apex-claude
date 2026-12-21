package shell

import (
	"bytes"
	"fmt"
	"io/fs"
	"mime"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"apex/app/internal/acp"
)

const (
	maxFileSearchEntries = 20000
	defaultFileLimit     = 40
	maxEmbeddedFileBytes = 256 << 10 // 256 KiB per embedded file
	maxPromptFiles       = 16
)

// FileMatch is one workspace file suggestion returned by ListThreadFiles for @file autocomplete.
type FileMatch struct {
	Path string `json:"path"` // forward-slash path relative to thread cwd
	Name string `json:"name"` // basename
	Dir  string `json:"dir,omitempty"`
	Size int64  `json:"size,omitempty"`
}

var ignoredSearchDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"dist":         true,
	"build":        true,
	".next":        true,
	".nuxt":        true,
	"vendor":       true,
	"target":       true,
	"__pycache__":  true,
	".venv":        true,
	"venv":         true,
	"Library":      true,
	".svelte-kit":  true,
	".cache":       true,
}

type scoredFileMatch struct {
	match FileMatch
	score int
}

// listWorkspaceFiles walks root and returns up to limit relative file paths matching query (case-insensitive).
func listWorkspaceFiles(root, query string, limit int) ([]FileMatch, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return []FileMatch{}, nil
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(absRoot)
	if err != nil || !info.IsDir() {
		return []FileMatch{}, nil
	}
	if limit <= 0 {
		limit = defaultFileLimit
	}
	q := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(query, "\\", "/")))

	var matches []scoredFileMatch
	visited := 0
	walkErr := filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path == absRoot {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if ignoredSearchDirs[name] {
				return filepath.SkipDir
			}
			// Skip .apex/workers worktrees to avoid noisy duplicate trees.
			if name == "workers" && filepath.Base(filepath.Dir(path)) == ".apex" {
				return filepath.SkipDir
			}
			return nil
		}
		visited++
		if visited > maxFileSearchEntries {
			return filepath.SkipAll
		}
		rel, relErr := filepath.Rel(absRoot, path)
		if relErr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		score, ok := scoreFilePath(relSlash, name, q)
		if !ok {
			return nil
		}
		var size int64
		if fi, statErr := d.Info(); statErr == nil {
			size = fi.Size()
		}
		dir := filepath.ToSlash(filepath.Dir(rel))
		if dir == "." {
			dir = ""
		}
		matches = append(matches, scoredFileMatch{
			match: FileMatch{Path: relSlash, Name: name, Dir: dir, Size: size},
			score: score,
		})
		return nil
	})
	if walkErr != nil && walkErr != filepath.SkipAll {
		return nil, walkErr
	}

	slices.SortFunc(matches, func(a, b scoredFileMatch) int {
		if a.score != b.score {
			return a.score - b.score
		}
		if len(a.match.Path) != len(b.match.Path) {
			return len(a.match.Path) - len(b.match.Path)
		}
		return strings.Compare(a.match.Path, b.match.Path)
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]FileMatch, len(matches))
	for i, m := range matches {
		out[i] = m.match
	}
	return out, nil
}

// fileMatchesFromRemotePaths scores, sorts, and converts relative POSIX paths returned from a remote/guest
// environment into FileMatch suggestions using the same ranking as listWorkspaceFiles.
func fileMatchesFromRemotePaths(paths []string, query string, limit int) []FileMatch {
	if len(paths) == 0 {
		return []FileMatch{}
	}
	if limit <= 0 {
		limit = defaultFileLimit
	}
	q := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(query, "\\", "/")))

	seen := make(map[string]bool, len(paths))
	matches := make([]scoredFileMatch, 0, len(paths))
	for _, raw := range paths {
		clean := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
		clean = strings.TrimPrefix(clean, "./")
		clean = strings.TrimPrefix(clean, "/")
		if clean == "" {
			continue
		}
		clean = path.Clean(clean)
		if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
			continue
		}
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		name := path.Base(clean)
		score, ok := scoreFilePath(clean, name, q)
		if !ok {
			continue
		}
		dir := path.Dir(clean)
		if dir == "." {
			dir = ""
		}
		matches = append(matches, scoredFileMatch{
			match: FileMatch{Path: clean, Name: name, Dir: dir},
			score: score,
		})
	}

	slices.SortFunc(matches, func(a, b scoredFileMatch) int {
		if a.score != b.score {
			return a.score - b.score
		}
		if len(a.match.Path) != len(b.match.Path) {
			return len(a.match.Path) - len(b.match.Path)
		}
		return strings.Compare(a.match.Path, b.match.Path)
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]FileMatch, len(matches))
	for i, m := range matches {
		out[i] = m.match
	}
	return out
}

func scoreFilePath(relSlash, name, q string) (int, bool) {
	if q == "" {
		// Prefer shallower files when query is empty.
		depth := strings.Count(relSlash, "/")
		return depth * 10, true
	}
	lowerPath := strings.ToLower(relSlash)
	lowerName := strings.ToLower(name)
	switch {
	case lowerName == q || lowerPath == q:
		return 0, true
	case strings.HasPrefix(lowerName, q):
		return 10, true
	case strings.HasPrefix(lowerPath, q):
		return 20, true
	case strings.Contains(lowerName, q):
		return 30 + strings.Index(lowerName, q), true
	case strings.Contains(lowerPath, q):
		return 50 + strings.Index(lowerPath, q), true
	case fuzzySubseq(lowerPath, q):
		return 100 + len(lowerPath), true
	default:
		return 0, false
	}
}

func fuzzySubseq(haystack, needle string) bool {
	ni := 0
	for hi := 0; hi < len(haystack) && ni < len(needle); hi++ {
		if haystack[hi] == needle[ni] {
			ni++
		}
	}
	return ni == len(needle)
}

// extractInlineFileMentions finds @path tokens in text that match existing files inside cwd.
func extractInlineFileMentions(cwd, text string) []string {
	if cwd == "" || !strings.Contains(text, "@") {
		return nil
	}
	var out []string
	for _, field := range strings.Fields(text) {
		if !strings.HasPrefix(field, "@") || len(field) < 2 {
			continue
		}
		raw := strings.TrimRight(field[1:], ".,;:!?)\"'`]")
		if raw == "" {
			continue
		}
		if _, _, err := resolveSafePromptFile(cwd, raw); err == nil {
			out = append(out, filepath.ToSlash(raw))
		}
	}
	return out
}

// resolveSafePromptFile resolves relPath inside cwd and rejects paths that escape cwd or are directories.
func resolveSafePromptFile(cwd, relPath string) (absPath, cleanRel string, err error) {
	absRoot, err := filepath.Abs(cwd)
	if err != nil {
		return "", "", err
	}
	cleaned := strings.TrimSpace(relPath)
	if cleaned == "" {
		return "", "", fmt.Errorf("empty file path")
	}
	var candidate string
	if filepath.IsAbs(cleaned) {
		candidate = filepath.Clean(cleaned)
	} else {
		candidate = filepath.Clean(filepath.Join(absRoot, filepath.FromSlash(cleaned)))
	}
	rel, err := filepath.Rel(absRoot, candidate)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("file %q is outside thread workspace", relPath)
	}
	info, err := os.Stat(candidate)
	if err != nil {
		return "", "", fmt.Errorf("file %q: %w", relPath, err)
	}
	if info.IsDir() {
		return "", "", fmt.Errorf("file %q is a directory", relPath)
	}
	return candidate, filepath.ToSlash(rel), nil
}

func pathToFileURI(absPath string) string {
	slash := filepath.ToSlash(absPath)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	u := url.URL{Scheme: "file", Path: slash}
	return u.String()
}

func detectFileMimeType(path string) string {
	if mt := mime.TypeByExtension(filepath.Ext(path)); mt != "" {
		if semi := strings.IndexByte(mt, ';'); semi > 0 {
			return strings.TrimSpace(mt[:semi])
		}
		return mt
	}
	return "text/plain"
}

// remoteFileReader reads a validated guest-relative file path for non-local environment threads.
type remoteFileReader func(cleanRel string) (guestAbsPath string, data []byte, truncated bool, err error)

// cleanSafeRelativeGuestFile validates a guest-relative file path for @file prompt attachment,
// rejecting empty strings, control characters, leading slashes, and any ".." traversal segment.
func cleanSafeRelativeGuestFile(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("empty file path")
	}
	if strings.ContainsFunc(trimmed, unicode.IsControl) {
		return "", fmt.Errorf("file %q contains control characters", raw)
	}
	slashed := strings.ReplaceAll(trimmed, "\\", "/")
	if strings.HasPrefix(slashed, "/") {
		return "", fmt.Errorf("file %q must be relative to workspace", raw)
	}
	for _, seg := range strings.Split(slashed, "/") {
		if seg == ".." {
			return "", fmt.Errorf("file %q is outside thread workspace", raw)
		}
	}
	cleaned := path.Clean(slashed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("file %q is outside thread workspace", raw)
	}
	return cleaned, nil
}

// buildPromptBlocks constructs ACP prompt ContentBlocks for text plus attached/mentioned files.
// When supportsEmbeddedContext is true, text files become ACP "resource" blocks (and binary/oversized files become
// "resource_link" blocks). Otherwise, file contents are appended inline to the text block as a clean fallback.
func buildPromptBlocks(cwd, text string, files []string, supportsEmbeddedContext bool) ([]acp.ContentBlock, error) {
	return buildPromptBlocksWithRemote(cwd, text, files, supportsEmbeddedContext, nil)
}

func buildPromptBlocksWithRemote(cwd, text string, files []string, supportsEmbeddedContext bool, readRemote remoteFileReader) ([]acp.ContentBlock, error) {
	combined := make([]string, 0, len(files)+4)
	combined = append(combined, files...)
	combined = append(combined, extractInlineFileMentions(cwd, text)...)

	seen := make(map[string]bool, len(combined))
	type resolvedFile struct {
		absPath   string
		relSlash  string
		isRemote  bool
		data      []byte
		truncated bool
	}
	var resolved []resolvedFile
	for _, f := range combined {
		explicit := slices.Contains(files, f)
		absPath, relSlash, err := resolveSafePromptFile(cwd, f)
		if err != nil {
			if readRemote != nil && explicit {
				cleanRel, relErr := cleanSafeRelativeGuestFile(f)
				if relErr != nil {
					return nil, relErr
				}
				key := strings.ToLower(cleanRel)
				if seen[key] {
					continue
				}
				guestAbs, data, truncated, rErr := readRemote(cleanRel)
				if rErr != nil {
					return nil, fmt.Errorf("file %q: %w", f, rErr)
				}
				seen[key] = true
				resolved = append(resolved, resolvedFile{
					absPath:   guestAbs,
					relSlash:  cleanRel,
					isRemote:  true,
					data:      data,
					truncated: truncated,
				})
				if len(resolved) >= maxPromptFiles {
					break
				}
				continue
			}
			// Explicit files must exist; inline mentions were already pre-validated.
			if explicit {
				return nil, err
			}
			continue
		}
		key := strings.ToLower(relSlash)
		if seen[key] {
			continue
		}
		seen[key] = true
		resolved = append(resolved, resolvedFile{absPath: absPath, relSlash: relSlash})
		if len(resolved) >= maxPromptFiles {
			break
		}
	}

	if len(resolved) == 0 {
		return []acp.ContentBlock{acp.TextBlock(text)}, nil
	}

	readData := func(rf resolvedFile) ([]byte, bool, error) {
		if rf.isRemote {
			return rf.data, rf.truncated, nil
		}
		data, err := os.ReadFile(rf.absPath)
		return data, false, err
	}

	if !supportsEmbeddedContext {
		var sb strings.Builder
		sb.WriteString(text)
		for _, rf := range resolved {
			data, truncated, err := readData(rf)
			if err != nil || truncated || len(data) > maxEmbeddedFileBytes || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
				sb.WriteString(fmt.Sprintf("\n\n[file: %s]", rf.relSlash))
				continue
			}
			sb.WriteString(fmt.Sprintf("\n\n--- %s ---\n%s", rf.relSlash, string(data)))
		}
		return []acp.ContentBlock{acp.TextBlock(sb.String())}, nil
	}

	blocks := make([]acp.ContentBlock, 0, 1+len(resolved))
	blocks = append(blocks, acp.TextBlock(text))
	for _, rf := range resolved {
		uri := pathToFileURI(rf.absPath)
		mt := detectFileMimeType(rf.relSlash)
		data, truncated, err := readData(rf)
		if err != nil || truncated || len(data) > maxEmbeddedFileBytes || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
			blocks = append(blocks, acp.ResourceLinkBlock(uri, rf.relSlash, mt))
			continue
		}
		blocks = append(blocks, acp.ResourceBlock(uri, mt, string(data)))
	}
	return blocks, nil
}
