package shell

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxTextPreviewBytes   = 2 << 20  // 2 MiB for text/code previews
	maxImagePreviewBytes  = 20 << 20 // 20 MiB for image previews
	maxPDFPreviewBytes    = 25 << 20 // 25 MiB for PDF previews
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
	Kind    string `json:"kind"` // "dir" | "text" | "image" | "pdf" | "binary"
}

// DirListing is the response returned by WorkspaceService.ListDirectory.
type DirListing struct {
	Path      string     `json:"path"`
	Parent    string     `json:"parent,omitempty"`
	Entries   []DirEntry `json:"entries"`
	Truncated bool       `json:"truncated,omitempty"`
}

// FilePreview is the response returned by WorkspaceService.ReadFilePreview.
type FilePreview struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	Kind      string `json:"kind"` // "text" | "image" | "pdf" | "binary"
	Mime      string `json:"mime"`
	Lang      string `json:"lang,omitempty"`
	Size      int64  `json:"size"`
	ModTime   string `json:"modTime,omitempty"`
	Text      string `json:"text,omitempty"`
	DataBase64 string `json:"dataBase64,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Message   string `json:"message,omitempty"`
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

// ReadFilePreview reads a bounded preview of filePath for text/code, image, or PDF viewing.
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

	// Sniff file header to distinguish text vs binary (and catch extensionless PDFs/images).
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
	case "zip", "tar", "gz", "tgz", "bz2", "xz", "7z", "rar",
		"dmg", "pkg", "exe", "dll", "so", "dylib", "wasm", "o", "a",
		"mp3", "wav", "ogg", "flac", "mp4", "mov", "webm", "mkv", "avi",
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
