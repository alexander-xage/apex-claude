package shell

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"apex/app/internal/envexec"
	"apex/internal/config"
)

const (
	maxTextPreviewBytes   = 2 << 20  // 2 MiB for text/code previews
	maxImagePreviewBytes  = 20 << 20 // 20 MiB for image previews
	maxPDFPreviewBytes    = 25 << 20 // 25 MiB for PDF previews
	maxAudioPreviewBytes  = 25 << 20 // 25 MiB for audio previews
	maxVideoPreviewBytes  = 50 << 20 // 50 MiB for video previews
	maxDirectoryEntries   = 2000
	binarySniffSampleSize = 8192
)

// DirEntry describes one file or subdirectory inside a DirListing.
type DirEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size"`
	ModTime string `json:"modTime,omitempty"`
	Ext     string `json:"ext,omitempty"`
	Kind    string `json:"kind"` // "dir" | "text" | "image" | "pdf" | "audio" | "video" | "binary"
}

// DirListing is the response returned by WorkspaceService.ListDirectory and ListWorkspaceDirectory.
type DirListing struct {
	Path      string     `json:"path"`
	Parent    string     `json:"parent,omitempty"`
	Entries   []DirEntry `json:"entries"`
	Truncated bool       `json:"truncated,omitempty"`
	EnvTarget string     `json:"envTarget,omitempty"`
	EnvScope  string     `json:"envScope,omitempty"` // "host" | "guest"
}

// FilePreview is the response returned by WorkspaceService.ReadFilePreview and ReadWorkspaceFilePreview.
type FilePreview struct {
	Path       string `json:"path"`
	Name       string `json:"name"`
	Kind       string `json:"kind"` // "text" | "image" | "pdf" | "audio" | "video" | "binary"
	Mime       string `json:"mime"`
	Lang       string `json:"lang,omitempty"`
	Size       int64  `json:"size"`
	ModTime    string `json:"modTime,omitempty"`
	Text       string `json:"text,omitempty"`
	DataBase64 string `json:"dataBase64,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	Message    string `json:"message,omitempty"`
	EnvTarget  string `json:"envTarget,omitempty"`
	EnvScope   string `json:"envScope,omitempty"` // "host" | "guest"
}

// ListDirectory lists entries in dirPath (defaulting to the active workspace root or user home).
func (s *WorkspaceService) ListDirectory(dirPath string, showHidden bool) (DirListing, error) {
	resolved, err := s.resolveBrowsePath(dirPath)
	if err != nil {
		return DirListing{}, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return DirListing{}, fmt.Errorf("stat directory: %w", err)
	}
	if !info.IsDir() {
		resolved = filepath.Dir(resolved)
	}

	rawEntries, err := os.ReadDir(resolved)
	if err != nil {
		return DirListing{}, fmt.Errorf("read directory: %w", err)
	}

	entries := make([]DirEntry, 0, len(rawEntries))
	for _, de := range rawEntries {
		name := de.Name()
		if !showHidden && strings.HasPrefix(name, ".") {
			continue
		}
		fullPath := filepath.Join(resolved, name)
		isDir := de.IsDir()
		var size int64
		var modTime string
		if fi, statErr := de.Info(); statErr == nil {
			size = fi.Size()
			modTime = fi.ModTime().UTC().Format(time.RFC3339)
			if fi.Mode()&os.ModeSymlink != 0 {
				if targetInfo, tErr := os.Stat(fullPath); tErr == nil {
					isDir = targetInfo.IsDir()
					size = targetInfo.Size()
				}
			}
		}
		ext := ""
		kind := "dir"
		if !isDir {
			ext = strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
			kind = classifyFileExt(name, ext)
		}
		entries = append(entries, DirEntry{
			Name:    name,
			Path:    fullPath,
			IsDir:   isDir,
			Size:    size,
			ModTime: modTime,
			Ext:     ext,
			Kind:    kind,
		})
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})

	truncated := false
	if len(entries) > maxDirectoryEntries {
		entries = entries[:maxDirectoryEntries]
		truncated = true
	}

	parent := filepath.Dir(resolved)
	if parent == resolved {
		parent = ""
	}

	return DirListing{
		Path:      resolved,
		Parent:    parent,
		Entries:   entries,
		Truncated: truncated,
	}, nil
}

// ReadFilePreview reads a bounded preview of filePath for text/code, image, PDF, audio, or video viewing.
func (s *WorkspaceService) ReadFilePreview(filePath string) (FilePreview, error) {
	resolved, err := expandCleanPath(filePath)
	if err != nil {
		return FilePreview{}, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return FilePreview{}, fmt.Errorf("stat file: %w", err)
	}
	if info.IsDir() {
		return FilePreview{}, errors.New("path is a directory")
	}

	name := filepath.Base(resolved)
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	modTime := info.ModTime().UTC().Format(time.RFC3339)
	size := info.Size()

	preview := FilePreview{
		Path:    resolved,
		Name:    name,
		Size:    size,
		ModTime: modTime,
	}

	extKind := classifyFileExt(name, ext)

	// PDF preview
	if extKind == "pdf" {
		preview.Kind = "pdf"
		preview.Mime = "application/pdf"
		if size > maxPDFPreviewBytes {
			preview.Kind = "binary"
			preview.Truncated = true
			preview.Message = fmt.Sprintf("PDF exceeds %d MB preview limit", maxPDFPreviewBytes>>20)
			return preview, nil
		}
		data, err := os.ReadFile(resolved)
		if err != nil {
			return FilePreview{}, fmt.Errorf("read pdf: %w", err)
		}
		preview.DataBase64 = base64.StdEncoding.EncodeToString(data)
		return preview, nil
	}

	// Image preview
	if extKind == "image" {
		preview.Kind = "image"
		preview.Mime = imageMimeForExt(ext)
		if size > maxImagePreviewBytes {
			preview.Kind = "binary"
			preview.Truncated = true
			preview.Message = fmt.Sprintf("Image exceeds %d MB preview limit", maxImagePreviewBytes>>20)
			return preview, nil
		}
		data, err := os.ReadFile(resolved)
		if err != nil {
			return FilePreview{}, fmt.Errorf("read image: %w", err)
		}
		if preview.Mime == "" {
			preview.Mime = http.DetectContentType(data)
		}
		preview.DataBase64 = base64.StdEncoding.EncodeToString(data)
		return preview, nil
	}

	// Audio preview
	if extKind == "audio" {
		preview.Kind = "audio"
		preview.Mime = audioMimeForExt(ext)
		if size > maxAudioPreviewBytes {
			preview.Kind = "binary"
			preview.Truncated = true
			preview.Message = fmt.Sprintf("Audio exceeds %d MB preview limit", maxAudioPreviewBytes>>20)
			return preview, nil
		}
		data, err := os.ReadFile(resolved)
		if err != nil {
			return FilePreview{}, fmt.Errorf("read audio: %w", err)
		}
		if preview.Mime == "" {
			preview.Mime = http.DetectContentType(data)
		}
		preview.DataBase64 = base64.StdEncoding.EncodeToString(data)
		return preview, nil
	}

	// Video preview
	if extKind == "video" {
		preview.Kind = "video"
		preview.Mime = videoMimeForExt(ext)
		if size > maxVideoPreviewBytes {
			preview.Kind = "binary"
			preview.Truncated = true
			preview.Message = fmt.Sprintf("Video exceeds %d MB preview limit", maxVideoPreviewBytes>>20)
			return preview, nil
		}
		data, err := os.ReadFile(resolved)
		if err != nil {
			return FilePreview{}, fmt.Errorf("read video: %w", err)
		}
		if preview.Mime == "" {
			preview.Mime = http.DetectContentType(data)
		}
		preview.DataBase64 = base64.StdEncoding.EncodeToString(data)
		return preview, nil
	}

	// Sniff file header to distinguish text vs binary (and catch extensionless PDFs/images/audio/video).
	f, err := os.Open(resolved)
	if err != nil {
		return FilePreview{}, fmt.Errorf("open file: %w", err)
	}
	defer f.Close()

	sample := make([]byte, binarySniffSampleSize)
	n, _ := f.Read(sample)
	sample = sample[:n]
	detectedMime := "text/plain; charset=utf-8"
	if n > 0 {
		detectedMime = http.DetectContentType(sample)
	}

	if strings.HasPrefix(detectedMime, "application/pdf") {
		preview.Kind = "pdf"
		preview.Mime = "application/pdf"
		if size > maxPDFPreviewBytes {
			preview.Kind = "binary"
			preview.Truncated = true
			preview.Message = fmt.Sprintf("PDF exceeds %d MB preview limit", maxPDFPreviewBytes>>20)
			return preview, nil
		}
		data, err := os.ReadFile(resolved)
		if err != nil {
			return FilePreview{}, fmt.Errorf("read pdf: %w", err)
		}
		preview.DataBase64 = base64.StdEncoding.EncodeToString(data)
		return preview, nil
	}

	if strings.HasPrefix(detectedMime, "image/") {
		preview.Kind = "image"
		preview.Mime = detectedMime
		if size > maxImagePreviewBytes {
			preview.Kind = "binary"
			preview.Truncated = true
			preview.Message = fmt.Sprintf("Image exceeds %d MB preview limit", maxImagePreviewBytes>>20)
			return preview, nil
		}
		data, err := os.ReadFile(resolved)
		if err != nil {
			return FilePreview{}, fmt.Errorf("read image: %w", err)
		}
		preview.DataBase64 = base64.StdEncoding.EncodeToString(data)
		return preview, nil
	}

	if strings.HasPrefix(detectedMime, "audio/") {
		preview.Kind = "audio"
		preview.Mime = detectedMime
		if size > maxAudioPreviewBytes {
			preview.Kind = "binary"
			preview.Truncated = true
			preview.Message = fmt.Sprintf("Audio exceeds %d MB preview limit", maxAudioPreviewBytes>>20)
			return preview, nil
		}
		data, err := os.ReadFile(resolved)
		if err != nil {
			return FilePreview{}, fmt.Errorf("read audio: %w", err)
		}
		preview.DataBase64 = base64.StdEncoding.EncodeToString(data)
		return preview, nil
	}

	if strings.HasPrefix(detectedMime, "video/") {
		preview.Kind = "video"
		preview.Mime = detectedMime
		if size > maxVideoPreviewBytes {
			preview.Kind = "binary"
			preview.Truncated = true
			preview.Message = fmt.Sprintf("Video exceeds %d MB preview limit", maxVideoPreviewBytes>>20)
			return preview, nil
		}
		data, err := os.ReadFile(resolved)
		if err != nil {
			return FilePreview{}, fmt.Errorf("read video: %w", err)
		}
		preview.DataBase64 = base64.StdEncoding.EncodeToString(data)
		return preview, nil
	}

	if isLikelyBinary(sample) && extKind != "text" {
		preview.Kind = "binary"
		preview.Mime = detectedMime
		preview.Message = "Binary file preview is not supported"
		return preview, nil
	}

	// Text / code preview (bounded to maxTextPreviewBytes).
	if _, err := f.Seek(0, 0); err != nil {
		return FilePreview{}, fmt.Errorf("seek file: %w", err)
	}
	readLimit := int64(maxTextPreviewBytes)
	truncated := false
	if size > readLimit {
		truncated = true
	} else {
		readLimit = size
	}
	buf := make([]byte, readLimit)
	readN := 0
	for readN < len(buf) {
		nr, rErr := f.Read(buf[readN:])
		readN += nr
		if rErr != nil {
			break
		}
	}
	buf = buf[:readN]
	if isLikelyBinary(buf) {
		preview.Kind = "binary"
		preview.Mime = detectedMime
		preview.Message = "Binary file preview is not supported"
		return preview, nil
	}

	preview.Kind = "text"
	preview.Mime = "text/plain; charset=utf-8"
	preview.Lang = langHintForFile(name, ext)
	preview.Text = string(buf)
	preview.Truncated = truncated
	if truncated {
		preview.Message = fmt.Sprintf("Showing first %d MB of file", maxTextPreviewBytes>>20)
	}
	return preview, nil
}

func (s *WorkspaceService) resolveBrowsePath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if s.reg != nil {
			for _, ws := range s.reg.List() {
				if len(ws.Roots) > 0 && ws.Roots[0] != "" {
					return filepath.Clean(ws.Roots[0]), nil
				}
			}
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory: %w", err)
		}
		return filepath.Clean(home), nil
	}
	return expandCleanPath(trimmed)
}

func expandCleanPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("path cannot be empty")
	}
	if trimmed == "~" || strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory: %w", err)
		}
		if trimmed == "~" {
			trimmed = home
		} else {
			trimmed = filepath.Join(home, trimmed[2:])
		}
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}
	return filepath.Clean(abs), nil
}

func classifyFileExt(name, ext string) string {
	if ext == "pdf" {
		return "pdf"
	}
	switch ext {
	case "png", "jpg", "jpeg", "gif", "webp", "svg", "bmp", "ico", "avif":
		return "image"
	case "mp3", "wav", "m4a", "aac", "ogg", "opus", "flac", "weba":
		return "audio"
	case "mp4", "webm", "mov", "m4v", "ogv":
		return "video"
	case "zip", "tar", "gz", "tgz", "bz2", "xz", "7z", "rar",
		"dmg", "pkg", "exe", "dll", "so", "dylib", "wasm", "o", "a",
		"mkv", "avi",
		"ttf", "otf", "woff", "woff2", "eot", "sqlite", "db", "icns":
		return "binary"
	case "ts", "tsx", "mts", "cts", "js", "jsx", "mjs", "cjs",
		"go", "py", "rs", "rb", "php", "java", "kt", "swift", "c", "cc", "cpp", "h", "hpp", "zig",
		"svelte", "vue", "html", "htm", "xml", "css", "scss", "less",
		"json", "jsonc", "yaml", "yml", "toml", "ini", "cfg", "conf", "env",
		"md", "markdown", "txt", "text", "log", "csv", "tsv",
		"sh", "bash", "zsh", "fish", "ps1", "sql", "graphql", "proto", "diff", "patch":
		return "text"
	}
	lower := strings.ToLower(name)
	switch lower {
	case "makefile", "dockerfile", "license", "readme", "changelog", "justfile", "gemfile", "rakefile":
		return "text"
	}
	return "text"
}

func imageMimeForExt(ext string) string {
	switch ext {
	case "png":
		return "image/png"
	case "jpg", "jpeg":
		return "image/jpeg"
	case "gif":
		return "image/gif"
	case "webp":
		return "image/webp"
	case "svg":
		return "image/svg+xml"
	case "bmp":
		return "image/bmp"
	case "ico":
		return "image/x-icon"
	case "avif":
		return "image/avif"
	default:
		return ""
	}
}

func audioMimeForExt(ext string) string {
	switch ext {
	case "mp3":
		return "audio/mpeg"
	case "wav":
		return "audio/wav"
	case "m4a":
		return "audio/mp4"
	case "aac":
		return "audio/aac"
	case "ogg":
		return "audio/ogg"
	case "opus":
		return "audio/opus"
	case "flac":
		return "audio/flac"
	case "weba":
		return "audio/webm"
	default:
		return ""
	}
}

func videoMimeForExt(ext string) string {
	switch ext {
	case "mp4", "m4v":
		return "video/mp4"
	case "webm":
		return "video/webm"
	case "mov":
		return "video/quicktime"
	case "ogv":
		return "video/ogg"
	default:
		return ""
	}
}

func langHintForFile(name, ext string) string {
	if ext != "" {
		return ext
	}
	switch strings.ToLower(name) {
	case "makefile":
		return "sh"
	case "dockerfile":
		return "sh"
	default:
		return "text"
	}
}

func isLikelyBinary(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return true
	}
	if utf8.Valid(data) {
		return false
	}
	// Allow a trailing incomplete UTF-8 sequence when sniffing a prefix slice.
	if len(data) >= 4 && utf8.Valid(data[:len(data)-3]) {
		return false
	}
	return true
}

const remoteBrowseTimeout = 20 * time.Second

// ListWorkspaceDirectory lists entries for workspaceID in either host or guest scope.
// scope may be "" / "auto" (uses guest when workspace has a non-local env and dirPath is empty or a guest path),
// "host", or "guest".
func (s *WorkspaceService) ListWorkspaceDirectory(workspaceID, dirPath string, showHidden bool, scope string) (DirListing, error) {
	sc, err := normalizeBrowseScope(scope)
	if err != nil {
		return DirListing{}, err
	}

	wsID := strings.TrimSpace(workspaceID)
	var (
		spec      envexec.WorkspaceSpec
		hasSpec   bool
		envTarget string
		hostRoots []string
	)
	if wsID != "" && s.reg != nil {
		spec, err = resolveWorkspaceEnvSpec(s.reg, wsID)
		if err != nil {
			return DirListing{}, err
		}
		hasSpec = true
		envTarget = strings.ToLower(strings.TrimSpace(spec.Config.Target))
		if envTarget == "" {
			envTarget = config.EnvLocal
		}
		hostRoots, _ = s.reg.roots(wsID)
	}

	nonLocal := hasSpec && envTarget != "" && envTarget != config.EnvLocal
	useGuest := false
	switch sc {
	case "guest":
		if !nonLocal {
			return DirListing{}, errors.New("workspace does not have a non-local guest environment")
		}
		if s.env == nil {
			return DirListing{}, errors.New("environment manager unavailable")
		}
		useGuest = true
	case "auto":
		if nonLocal && s.env != nil {
			trimmed := strings.TrimSpace(dirPath)
			if trimmed == "" || isGuestBrowsePath(trimmed, spec, hostRoots) {
				useGuest = true
			}
		}
	}

	if useGuest {
		ctx, cancel := context.WithTimeout(context.Background(), remoteBrowseTimeout)
		defer cancel()
		rawEntries, resolvedPath, listErr := s.env.ListDir(ctx, spec, strings.TrimSpace(dirPath), showHidden)
		if listErr != nil {
			return DirListing{}, listErr
		}
		entries := make([]DirEntry, 0, len(rawEntries))
		for _, re := range rawEntries {
			name := re.Name
			if name == "" {
				name = path.Base(re.Path)
			}
			if !showHidden && strings.HasPrefix(name, ".") {
				continue
			}
			ext := ""
			kind := "dir"
			if !re.IsDir {
				ext = strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
				kind = classifyFileExt(name, ext)
			}
			entries = append(entries, DirEntry{
				Name:    name,
				Path:    re.Path,
				IsDir:   re.IsDir,
				Size:    re.Size,
				ModTime: re.ModTime,
				Ext:     ext,
				Kind:    kind,
			})
		}
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].IsDir != entries[j].IsDir {
				return entries[i].IsDir
			}
			return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
		})
		truncated := false
		if len(entries) > maxDirectoryEntries {
			entries = entries[:maxDirectoryEntries]
			truncated = true
		}
		cleanPath := path.Clean(strings.TrimSpace(resolvedPath))
		if cleanPath == "." {
			cleanPath = ""
		}
		parent := ""
		if cleanPath != "" {
			p := path.Dir(cleanPath)
			if p != cleanPath {
				parent = p
			}
		}
		return DirListing{
			Path:      cleanPath,
			Parent:    parent,
			Entries:   entries,
			Truncated: truncated,
			EnvTarget: envTarget,
			EnvScope:  "guest",
		}, nil
	}

	hostPath := strings.TrimSpace(dirPath)
	if hostPath == "" && len(hostRoots) > 0 {
		hostPath = hostRoots[0]
	}
	listing, err := s.ListDirectory(hostPath, showHidden)
	if err != nil {
		return DirListing{}, err
	}
	listing.EnvScope = "host"
	if envTarget != "" {
		listing.EnvTarget = envTarget
	}
	return listing, nil
}

// ReadWorkspaceFilePreview reads a bounded file preview for workspaceID in host or guest scope.
func (s *WorkspaceService) ReadWorkspaceFilePreview(workspaceID, filePath, scope string) (FilePreview, error) {
	sc, err := normalizeBrowseScope(scope)
	if err != nil {
		return FilePreview{}, err
	}
	wsID := strings.TrimSpace(workspaceID)
	var (
		spec      envexec.WorkspaceSpec
		hasSpec   bool
		envTarget string
		hostRoots []string
	)
	if wsID != "" && s.reg != nil {
		spec, err = resolveWorkspaceEnvSpec(s.reg, wsID)
		if err != nil {
			return FilePreview{}, err
		}
		hasSpec = true
		envTarget = strings.ToLower(strings.TrimSpace(spec.Config.Target))
		if envTarget == "" {
			envTarget = config.EnvLocal
		}
		hostRoots, _ = s.reg.roots(wsID)
	}

	nonLocal := hasSpec && envTarget != "" && envTarget != config.EnvLocal
	useGuest := false
	switch sc {
	case "guest":
		if !nonLocal {
			return FilePreview{}, errors.New("workspace does not have a non-local guest environment")
		}
		if s.env == nil {
			return FilePreview{}, errors.New("environment manager unavailable")
		}
		useGuest = true
	case "auto":
		if nonLocal && s.env != nil && isGuestBrowsePath(strings.TrimSpace(filePath), spec, hostRoots) {
			useGuest = true
		}
	}

	if useGuest {
		cleanGuest := strings.TrimSpace(filePath)
		if cleanGuest == "" {
			return FilePreview{}, errors.New("path cannot be empty")
		}
		name := path.Base(cleanGuest)
		ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
		limit := int64(maxTextPreviewBytes)
		switch classifyFileExt(name, ext) {
		case "pdf":
			limit = maxPDFPreviewBytes
		case "image":
			limit = maxImagePreviewBytes
		case "audio":
			limit = maxAudioPreviewBytes
		case "video":
			limit = maxVideoPreviewBytes
		}
		ctx, cancel := context.WithTimeout(context.Background(), remoteBrowseTimeout)
		defer cancel()
		rf, readErr := s.env.ReadFile(ctx, spec, cleanGuest, limit)
		if readErr != nil {
			return FilePreview{}, readErr
		}
		preview := buildFilePreviewFromBytes(rf.Path, rf.Name, rf.Size, rf.ModTime, rf.Data, rf.Truncated)
		preview.EnvTarget = envTarget
		preview.EnvScope = "guest"
		return preview, nil
	}

	preview, err := s.ReadFilePreview(filePath)
	if err != nil {
		return FilePreview{}, err
	}
	preview.EnvScope = "host"
	if envTarget != "" {
		preview.EnvTarget = envTarget
	}
	return preview, nil
}

func normalizeBrowseScope(raw string) (string, error) {
	sc := strings.ToLower(strings.TrimSpace(raw))
	switch sc {
	case "", "auto":
		return "auto", nil
	case "host", "guest":
		return sc, nil
	default:
		return "", fmt.Errorf("invalid browse scope %q (expected auto, host, or guest)", raw)
	}
}

func isGuestBrowsePath(rawPath string, spec envexec.WorkspaceSpec, hostRoots []string) bool {
	p := strings.TrimSpace(rawPath)
	if p == "" || !strings.HasPrefix(p, "/") {
		return false
	}
	// If the path clearly lives under one of the workspace's host roots, prefer host scope in auto mode.
	cleanHost := filepath.Clean(p)
	for _, root := range hostRoots {
		if rel, err := filepath.Rel(root, cleanHost); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return false
		}
	}
	cleanGuest := path.Clean(p)
	if wd := strings.TrimSpace(spec.Config.WorkDir); wd != "" {
		cleanWD := path.Clean(wd)
		if cleanGuest == cleanWD || strings.HasPrefix(cleanGuest, strings.TrimRight(cleanWD, "/")+"/") {
			return true
		}
	}
	if mounts, err := config.ParseMounts(spec.RepoRoot, spec.Config.Mounts); err == nil {
		for _, m := range mounts {
			gp := path.Clean(m.GuestPath)
			if cleanGuest == gp || strings.HasPrefix(cleanGuest, strings.TrimRight(gp, "/")+"/") {
				return true
			}
		}
	}
	// On macOS/Linux, a POSIX path that does not exist on the host filesystem is treated as a guest path in auto mode.
	if _, err := os.Stat(cleanHost); err != nil {
		return true
	}
	return false
}

// buildFilePreviewFromBytes classifies raw file bytes using the same rules as local ReadFilePreview.
func buildFilePreviewFromBytes(filePath, name string, size int64, modTime string, data []byte, truncated bool) FilePreview {
	if strings.TrimSpace(name) == "" {
		name = path.Base(filePath)
	}
	if size == 0 && len(data) > 0 {
		size = int64(len(data))
	}
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	preview := FilePreview{
		Path:    filePath,
		Name:    name,
		Size:    size,
		ModTime: modTime,
	}

	extKind := classifyFileExt(name, ext)
	if extKind == "pdf" {
		preview.Kind = "pdf"
		preview.Mime = "application/pdf"
		if size > maxPDFPreviewBytes || truncated {
			preview.Kind = "binary"
			preview.Truncated = true
			preview.Message = fmt.Sprintf("PDF exceeds %d MB preview limit", maxPDFPreviewBytes>>20)
			return preview
		}
		preview.DataBase64 = base64.StdEncoding.EncodeToString(data)
		return preview
	}
	if extKind == "image" {
		preview.Kind = "image"
		preview.Mime = imageMimeForExt(ext)
		if size > maxImagePreviewBytes || truncated {
			preview.Kind = "binary"
			preview.Truncated = true
			preview.Message = fmt.Sprintf("Image exceeds %d MB preview limit", maxImagePreviewBytes>>20)
			return preview
		}
		if preview.Mime == "" {
			preview.Mime = http.DetectContentType(data)
		}
		preview.DataBase64 = base64.StdEncoding.EncodeToString(data)
		return preview
	}
	if extKind == "audio" {
		preview.Kind = "audio"
		preview.Mime = audioMimeForExt(ext)
		if size > maxAudioPreviewBytes || truncated {
			preview.Kind = "binary"
			preview.Truncated = true
			preview.Message = fmt.Sprintf("Audio exceeds %d MB preview limit", maxAudioPreviewBytes>>20)
			return preview
		}
		if preview.Mime == "" {
			preview.Mime = http.DetectContentType(data)
		}
		preview.DataBase64 = base64.StdEncoding.EncodeToString(data)
		return preview
	}
	if extKind == "video" {
		preview.Kind = "video"
		preview.Mime = videoMimeForExt(ext)
		if size > maxVideoPreviewBytes || truncated {
			preview.Kind = "binary"
			preview.Truncated = true
			preview.Message = fmt.Sprintf("Video exceeds %d MB preview limit", maxVideoPreviewBytes>>20)
			return preview
		}
		if preview.Mime == "" {
			preview.Mime = http.DetectContentType(data)
		}
		preview.DataBase64 = base64.StdEncoding.EncodeToString(data)
		return preview
	}

	sample := data
	if len(sample) > binarySniffSampleSize {
		sample = sample[:binarySniffSampleSize]
	}
	detectedMime := "text/plain; charset=utf-8"
	if len(sample) > 0 {
		detectedMime = http.DetectContentType(sample)
	}

	if strings.HasPrefix(detectedMime, "application/pdf") {
		preview.Kind = "pdf"
		preview.Mime = "application/pdf"
		if size > maxPDFPreviewBytes || truncated {
			preview.Kind = "binary"
			preview.Truncated = true
			preview.Message = fmt.Sprintf("PDF exceeds %d MB preview limit", maxPDFPreviewBytes>>20)
			return preview
		}
		preview.DataBase64 = base64.StdEncoding.EncodeToString(data)
		return preview
	}

	if strings.HasPrefix(detectedMime, "image/") {
		preview.Kind = "image"
		preview.Mime = detectedMime
		if size > maxImagePreviewBytes || truncated {
			preview.Kind = "binary"
			preview.Truncated = true
			preview.Message = fmt.Sprintf("Image exceeds %d MB preview limit", maxImagePreviewBytes>>20)
			return preview
		}
		preview.DataBase64 = base64.StdEncoding.EncodeToString(data)
		return preview
	}

	if strings.HasPrefix(detectedMime, "audio/") {
		preview.Kind = "audio"
		preview.Mime = detectedMime
		if size > maxAudioPreviewBytes || truncated {
			preview.Kind = "binary"
			preview.Truncated = true
			preview.Message = fmt.Sprintf("Audio exceeds %d MB preview limit", maxAudioPreviewBytes>>20)
			return preview
		}
		preview.DataBase64 = base64.StdEncoding.EncodeToString(data)
		return preview
	}

	if strings.HasPrefix(detectedMime, "video/") {
		preview.Kind = "video"
		preview.Mime = detectedMime
		if size > maxVideoPreviewBytes || truncated {
			preview.Kind = "binary"
			preview.Truncated = true
			preview.Message = fmt.Sprintf("Video exceeds %d MB preview limit", maxVideoPreviewBytes>>20)
			return preview
		}
		preview.DataBase64 = base64.StdEncoding.EncodeToString(data)
		return preview
	}

	if isLikelyBinary(sample) && extKind != "text" {
		preview.Kind = "binary"
		preview.Mime = detectedMime
		preview.Message = "Binary file preview is not supported"
		return preview
	}

	buf := data
	wasTruncated := truncated
	if len(buf) > maxTextPreviewBytes {
		buf = buf[:maxTextPreviewBytes]
		wasTruncated = true
	}
	if isLikelyBinary(buf) {
		preview.Kind = "binary"
		preview.Mime = detectedMime
		preview.Message = "Binary file preview is not supported"
		return preview
	}

	preview.Kind = "text"
	preview.Mime = "text/plain; charset=utf-8"
	preview.Lang = langHintForFile(name, ext)
	preview.Text = string(buf)
	preview.Truncated = wasTruncated
	if wasTruncated {
		preview.Message = fmt.Sprintf("Showing first %d MB of file", maxTextPreviewBytes>>20)
	}
	return preview
}
