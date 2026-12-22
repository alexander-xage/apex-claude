package vault

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	// MaxDotEnvBytes caps .env file/paste imports to 1 MiB.
	MaxDotEnvBytes = 1 << 20
	// MaxDotEnvEntries caps parsed entries per .env import.
	MaxDotEnvEntries = 1000

	maxDotEnvScanDepth    = 2
	maxDotEnvDiscovered   = 40
	maxDotEnvImportWarn   = 50
)

var dotEnvKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// DotEnvScanRoot identifies a workspace root directory to scan for .env files.
type DotEnvScanRoot struct {
	WorkspaceID   string `json:"workspaceId"`
	WorkspaceName string `json:"workspaceName"`
	RootPath      string `json:"rootPath"`
}

// DiscoveredDotEnvFile describes a .env file found inside a workspace.
// It NEVER contains raw secret values.
type DiscoveredDotEnvFile struct {
	Path           string    `json:"path"`
	RelPath        string    `json:"relPath"`
	Filename       string    `json:"filename"`
	WorkspaceID    string    `json:"workspaceId,omitempty"`
	WorkspaceName  string    `json:"workspaceName,omitempty"`
	InferredEnvTag string    `json:"inferredEnvTag,omitempty"`
	TotalKeys      int       `json:"totalKeys"`
	SecretKeys     int       `json:"secretKeys"`
	DuplicateCount int       `json:"duplicateCount"`
	SizeBytes      int64     `json:"sizeBytes"`
	ModTime        time.Time `json:"modTime"`
}

// DotEnvPreviewEntry describes one parsed variable from a .env file or pasted text.
// It NEVER contains the raw secret value.
type DotEnvPreviewEntry struct {
	Line          int    `json:"line"`
	Key           string `json:"key"`
	SuggestedName string `json:"suggestedName"`
	LikelySecret  bool   `json:"likelySecret"`
	Duplicate     bool   `json:"duplicate,omitempty"`
	Empty         bool   `json:"empty,omitempty"`
	ValueLength   int    `json:"valueLength"`
}

// DotEnvImportPreview summarizes parsed .env entries before import (zero raw secret values).
type DotEnvImportPreview struct {
	FilePath       string               `json:"filePath,omitempty"`
	Filename       string               `json:"filename,omitempty"`
	InferredEnvTag string               `json:"inferredEnvTag,omitempty"`
	TotalLines     int                  `json:"totalLines"`
	ValidKeys      int                  `json:"validKeys"`
	SecretKeys     int                  `json:"secretKeys"`
	DuplicateCount int                  `json:"duplicateCount"`
	SkippedCount   int                  `json:"skippedCount"`
	Entries        []DotEnvPreviewEntry `json:"entries"`
	Warnings       []string             `json:"warnings,omitempty"`
}

// DotEnvImportRequest configures ImportDotEnv (accepts either FilePath on disk or raw EnvText).
type DotEnvImportRequest struct {
	FilePath        string   `json:"filePath,omitempty"`
	EnvText         string   `json:"envText,omitempty"`
	FilenameHint    string   `json:"filenameHint,omitempty"`
	Scope           string   `json:"scope,omitempty"`
	EnvTag          string   `json:"envTag,omitempty"`
	DuplicateMode   string   `json:"duplicateMode,omitempty"` // "skip" (default) or "update"
	AutoInjectShell bool     `json:"autoInjectShell,omitempty"`
	SecretsOnly     bool     `json:"secretsOnly,omitempty"`
	SelectedKeys    []string `json:"selectedKeys,omitempty"`
	NamePrefix      string   `json:"namePrefix,omitempty"`
}

// DotEnvImportResult reports counts and safe warnings from ImportDotEnv (zero raw secret values).
type DotEnvImportResult struct {
	Filename string   `json:"filename,omitempty"`
	Imported int      `json:"imported"`
	Updated  int      `json:"updated"`
	Skipped  int      `json:"skipped"`
	Warnings []string `json:"warnings,omitempty"`
}

type parsedDotEnvEntry struct {
	line         int
	key          string
	value        string
	likelySecret bool
	empty        bool
}

type parsedDotEnv struct {
	totalLines   int
	skippedCount int
	entries      []parsedDotEnvEntry
	warnings     []string
	extraWarn    int
}

func (p *parsedDotEnv) addWarning(msg string) {
	if len(p.warnings) < maxDotEnvImportWarn {
		p.warnings = append(p.warnings, msg)
	} else {
		p.extraWarn++
	}
}

func (p *parsedDotEnv) finalizeWarnings() []string {
	if len(p.warnings) == 0 {
		return nil
	}
	out := append([]string(nil), p.warnings...)
	if p.extraWarn > 0 {
		out = append(out, fmt.Sprintf("...and %d more warnings", p.extraWarn))
	}
	return out
}

// InferEnvTagFromFilename maps standard .env file naming conventions to Vault environment tags.
func InferEnvTagFromFilename(filename string) string {
	lower := strings.ToLower(strings.TrimSpace(filepath.Base(filename)))
	switch {
	case strings.Contains(lower, "prod"):
		return EnvTagProd
	case strings.Contains(lower, "stag"):
		return EnvTagStaging
	case strings.Contains(lower, "dev") || strings.Contains(lower, "local") || strings.Contains(lower, "test"):
		return EnvTagDev
	default:
		return EnvTagNone
	}
}

func isDotEnvCandidateFilename(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	// Skip template/example files so placeholder files don't clutter auto-discovery.
	for _, skipSuffix := range []string{".example", ".sample", ".template", ".dist", ".bak", ".orig"} {
		if strings.HasSuffix(lower, skipSuffix) || strings.Contains(lower, skipSuffix+".") {
			return false
		}
	}
	if lower == ".env" || strings.HasPrefix(lower, ".env.") {
		return true
	}
	return strings.HasSuffix(lower, ".env") && lower != "example.env" && lower != "sample.env"
}

func isSkippedDotEnvDir(name string) bool {
	switch strings.ToLower(name) {
	case ".git", ".hg", ".svn", ".apex", "node_modules", "vendor", "dist", "build", "target", ".next", ".nuxt", ".venv", "venv", "__pycache__", ".cache", "coverage", "out":
		return true
	default:
		return false
	}
}

// LooksLikeSecret heuristically classifies whether a .env KEY=VALUE pair is likely a secret/credential
// rather than plain non-sensitive app config (like PORT=3000 or NODE_ENV=development).
func LooksLikeSecret(key, value string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	val := strings.TrimSpace(value)
	if upper == "" || val == "" {
		return false
	}
	// Well-known secret value prefixes strongly indicate credentials regardless of key name.
	for _, prefix := range []string{
		"sk-", "sk_", "pk_live_", "rk_live_", "whsec_",
		"ghp_", "gho_", "ghu_", "ghs_", "github_pat_",
		"glpat-", "xoxb-", "xoxp-", "xoxa-", "AKIA", "ASIA",
		"AIza", "hf_", "npm_", "pypi-", "SG.", "-----BEGIN ",
	} {
		if strings.HasPrefix(val, prefix) {
			return true
		}
	}
	// Connection strings with embedded credentials (scheme://user:pass@host).
	if strings.Contains(val, "://") && strings.Contains(val, "@") {
		return true
	}
	// Explicitly non-secret plain config keys unless matched above.
	switch upper {
	case "PORT", "HOST", "HOSTNAME", "NODE_ENV", "ENV", "APP_ENV", "GO_ENV", "RAILS_ENV",
		"DEBUG", "LOG_LEVEL", "TZ", "APP_NAME", "APP_URL", "BASE_URL", "PUBLIC_URL",
		"NEXT_TELEMETRY_DISABLED", "CI", "LANG":
		return false
	}
	for _, token := range []string{
		"SECRET", "TOKEN", "API_KEY", "APIKEY", "PASSWORD", "PASSWD", "_PASS", "PWD",
		"PRIVATE", "CREDENTIAL", "AUTH", "SIGNING", "ENCRYPTION", "CIPHER", "SALT",
		"WEBHOOK", "DSN", "DATABASE_URL", "DB_URL", "REDIS_URL", "MONGO", "POSTGRES", "MYSQL",
		"CONNECTION_STRING", "CONN_STR", "BEARER", "OAUTH", "CLIENT_SECRET", "ACCESS_KEY",
		"SMTP_PASS", "CERT", "PEM", "KEY",
		"OPENAI", "ANTHROPIC", "GEMINI", "STRIPE", "TWILIO", "SENDGRID", "SUPABASE", "SENTRY",
		"CLOUDFLARE", "VERCEL", "DATADOG", "POSTHOG", "CLERK", "RESEND", "SLACK", "DISCORD",
	} {
		if strings.Contains(upper, token) {
			return true
		}
	}
	return false
}

// parseDotEnv parses standard .env content supporting comments, optional `export` prefix,
// single quotes, double quotes with escape sequences, multiline quoted values, and inline comments.
func parseDotEnv(raw string) (*parsedDotEnv, error) {
	if len(raw) > MaxDotEnvBytes {
		return nil, fmt.Errorf("%w: .env payload exceeds %d byte limit", ErrInvalidInput, MaxDotEnvBytes)
	}
	clean := normalizeCSVNewlines(stripUTF8BOM(raw))
	if strings.TrimSpace(clean) == "" {
		return nil, fmt.Errorf("%w: .env content is empty", ErrInvalidInput)
	}

	res := &parsedDotEnv{}
	seenKeys := make(map[string]int) // key -> index in res.entries (last-wins within file)
	i := 0
	lineNum := 1
	n := len(clean)

	for i < n {
		// Record starting line number of this statement.
		stmtLine := lineNum
		// Skip horizontal whitespace.
		for i < n && (clean[i] == ' ' || clean[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		if clean[i] == '\n' {
			i++
			lineNum++
			continue
		}
		res.totalLines++
		// Comment line.
		if clean[i] == '#' {
			for i < n && clean[i] != '\n' {
				i++
			}
			if i < n && clean[i] == '\n' {
				i++
				lineNum++
			}
			continue
		}

		// Read up to '=' or '\n'.
		lineStart := i
		eqIdx := -1
		for i < n && clean[i] != '\n' {
			if clean[i] == '=' && eqIdx < 0 {
				eqIdx = i
				break
			}
			i++
		}
		if eqIdx < 0 {
			res.skippedCount++
			res.addWarning(fmt.Sprintf("line %d: skipped line without '=' assignment", stmtLine))
			if i < n && clean[i] == '\n' {
				i++
				lineNum++
			}
			continue
		}

		rawKey := strings.TrimSpace(clean[lineStart:eqIdx])
		if strings.HasPrefix(rawKey, "export ") || strings.HasPrefix(rawKey, "export\t") {
			rawKey = strings.TrimSpace(rawKey[len("export"):])
		}
		if !dotEnvKeyPattern.MatchString(rawKey) {
			res.skippedCount++
			res.addWarning(fmt.Sprintf("line %d: skipped invalid variable name %q", stmtLine, rawKey))
			// Advance to end of line.
			for i < n && clean[i] != '\n' {
				i++
			}
			if i < n && clean[i] == '\n' {
				i++
				lineNum++
			}
			continue
		}

		// Move past '=' and horizontal whitespace before value.
		i = eqIdx + 1
		for i < n && (clean[i] == ' ' || clean[i] == '\t') {
			i++
		}

		var val string
		if i < n && (clean[i] == '"' || clean[i] == '\'') {
			quote := clean[i]
			i++
			var sb strings.Builder
			closed := false
			for i < n {
				ch := clean[i]
				if ch == '\n' {
					lineNum++
				}
				if quote == '"' && ch == '\\' && i+1 < n {
					next := clean[i+1]
					switch next {
					case 'n':
						sb.WriteByte('\n')
					case 'r':
						sb.WriteByte('\r')
					case 't':
						sb.WriteByte('\t')
					case '"':
						sb.WriteByte('"')
					case '\\':
						sb.WriteByte('\\')
					default:
						sb.WriteByte('\\')
						sb.WriteByte(next)
					}
					i += 2
					continue
				}
				if ch == quote {
					closed = true
					i++
					break
				}
				sb.WriteByte(ch)
				i++
			}
			val = sb.String()
			if !closed {
				res.addWarning(fmt.Sprintf("line %d (%s): unterminated quoted value", stmtLine, rawKey))
			}
			// Skip remainder of line after closing quote (trailing whitespace / comment).
			for i < n && clean[i] != '\n' {
				i++
			}
			if i < n && clean[i] == '\n' {
				i++
				lineNum++
			}
		} else {
			// Unquoted value: stops at newline or unescaped ' #' / '\t#' inline comment.
			valStart := i
			valEnd := i
			for i < n && clean[i] != '\n' {
				if clean[i] == '#' && i > valStart && (clean[i-1] == ' ' || clean[i-1] == '\t') {
					valEnd = i
					for i < n && clean[i] != '\n' {
						i++
					}
					break
				}
				i++
				valEnd = i
			}
			val = strings.TrimSpace(clean[valStart:valEnd])
			if i < n && clean[i] == '\n' {
				i++
				lineNum++
			}
		}

		if len(res.entries) >= MaxDotEnvEntries {
			res.skippedCount++
			res.addWarning(fmt.Sprintf("line %d: stopped after %d entries limit", stmtLine, MaxDotEnvEntries))
			break
		}

		entry := parsedDotEnvEntry{
			line:         stmtLine,
			key:          rawKey,
			value:        val,
			likelySecret: LooksLikeSecret(rawKey, val),
			empty:        val == "",
		}
		if prevIdx, exists := seenKeys[rawKey]; exists {
			res.entries[prevIdx] = entry
		} else {
			seenKeys[rawKey] = len(res.entries)
			res.entries = append(res.entries, entry)
		}
	}

	return res, nil
}

func buildExistingSecretIndex(existing []CredentialSummary, scope string) (byEnvVar map[string]string, usedNames map[string]struct{}) {
	byEnvVar = make(map[string]string, len(existing))
	usedNames = make(map[string]struct{}, len(existing))
	normScope := strings.TrimSpace(scope)
	for _, item := range existing {
		if item.Name != "" {
			usedNames[strings.ToLower(item.Name)] = struct{}{}
		}
		if item.Kind != KindSecret || item.EnvVar == "" {
			continue
		}
		if normScope == "" || item.Scope == normScope {
			if _, exists := byEnvVar[item.EnvVar]; !exists {
				byEnvVar[item.EnvVar] = item.ID
			}
		}
	}
	return byEnvVar, usedNames
}

// PreviewDotEnvText parses .env text and returns a safe metadata-only preview (zero raw secret values).
func PreviewDotEnvText(existing []CredentialSummary, envText, filenameHint string) (DotEnvImportPreview, error) {
	parsed, err := parseDotEnv(envText)
	if err != nil {
		return DotEnvImportPreview{}, err
	}
	byEnvVar, _ := buildExistingSecretIndex(existing, "")
	inferredTag := InferEnvTagFromFilename(filenameHint)

	preview := DotEnvImportPreview{
		Filename:       strings.TrimSpace(filepath.Base(filenameHint)),
		InferredEnvTag: inferredTag,
		TotalLines:     parsed.totalLines,
		SkippedCount:   parsed.skippedCount,
		Entries:        make([]DotEnvPreviewEntry, 0, len(parsed.entries)),
		Warnings:       parsed.finalizeWarnings(),
	}
	if preview.Filename == "." {
		preview.Filename = ""
	}

	for _, e := range parsed.entries {
		_, isDup := byEnvVar[e.key]
		if !e.empty {
			preview.ValidKeys++
			if e.likelySecret {
				preview.SecretKeys++
			}
			if isDup {
				preview.DuplicateCount++
			}
		}
		preview.Entries = append(preview.Entries, DotEnvPreviewEntry{
			Line:          e.line,
			Key:           e.key,
			SuggestedName: e.key,
			LikelySecret:  e.likelySecret,
			Duplicate:     isDup,
			Empty:         e.empty,
			ValueLength:   len(e.value),
		})
	}
	return preview, nil
}

// PreviewDotEnvFile reads a .env file from disk and returns a safe metadata-only preview (zero raw secrets).
func PreviewDotEnvFile(existing []CredentialSummary, filePath string) (DotEnvImportPreview, error) {
	clean := filepath.Clean(strings.TrimSpace(filePath))
	if clean == "" || clean == "." {
		return DotEnvImportPreview{}, fmt.Errorf("%w: filePath is required", ErrInvalidInput)
	}
	info, err := os.Stat(clean)
	if err != nil {
		return DotEnvImportPreview{}, fmt.Errorf("%w: reading .env file: %v", ErrInvalidInput, err)
	}
	if !info.Mode().IsRegular() {
		return DotEnvImportPreview{}, fmt.Errorf("%w: .env path must be a regular file", ErrInvalidInput)
	}
	if info.Size() > MaxDotEnvBytes {
		return DotEnvImportPreview{}, fmt.Errorf("%w: .env file exceeds %d byte limit", ErrInvalidInput, MaxDotEnvBytes)
	}
	raw, err := os.ReadFile(clean)
	if err != nil {
		return DotEnvImportPreview{}, fmt.Errorf("vault: reading .env file: %w", err)
	}
	preview, err := PreviewDotEnvText(existing, string(raw), filepath.Base(clean))
	if err != nil {
		return DotEnvImportPreview{}, err
	}
	preview.FilePath = clean
	return preview, nil
}

// ScanDotEnvFiles discovers .env files across workspace roots (up to depth 2, skipping build/vendor/template files)
// and returns non-secret metadata counts for each discovered file.
func ScanDotEnvFiles(existing []CredentialSummary, roots []DotEnvScanRoot) []DiscoveredDotEnvFile {
	found := make([]DiscoveredDotEnvFile, 0, 8)
	seen := make(map[string]struct{})

	for _, root := range roots {
		cleanRoot := filepath.Clean(strings.TrimSpace(root.RootPath))
		if cleanRoot == "" || cleanRoot == "." || !dirExists(cleanRoot) {
			continue
		}
		_ = filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if len(found) >= maxDotEnvDiscovered {
				return fs.SkipAll
			}
			rel, relErr := filepath.Rel(cleanRoot, path)
			if relErr != nil {
				return nil
			}
			if d.IsDir() {
				if rel == "." {
					return nil
				}
				if isSkippedDotEnvDir(d.Name()) {
					return filepath.SkipDir
				}
				depth := strings.Count(filepath.ToSlash(rel), "/") + 1
				if depth > maxDotEnvScanDepth {
					return filepath.SkipDir
				}
				return nil
			}
			if !isDotEnvCandidateFilename(d.Name()) {
				return nil
			}
			cleanPath := filepath.Clean(path)
			key := strings.ToLower(cleanPath)
			if _, dup := seen[key]; dup {
				return nil
			}
			seen[key] = struct{}{}

			info, infoErr := d.Info()
			if infoErr != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > MaxDotEnvBytes {
				return nil
			}
			raw, readErr := os.ReadFile(cleanPath)
			if readErr != nil || len(raw) > MaxDotEnvBytes {
				return nil
			}
			prev, prevErr := PreviewDotEnvText(existing, string(raw), d.Name())
			if prevErr != nil || prev.ValidKeys == 0 {
				return nil
			}
			found = append(found, DiscoveredDotEnvFile{
				Path:           cleanPath,
				RelPath:        filepath.ToSlash(rel),
				Filename:       d.Name(),
				WorkspaceID:    root.WorkspaceID,
				WorkspaceName:  root.WorkspaceName,
				InferredEnvTag: prev.InferredEnvTag,
				TotalKeys:      prev.ValidKeys,
				SecretKeys:     prev.SecretKeys,
				DuplicateCount: prev.DuplicateCount,
				SizeBytes:      info.Size(),
				ModTime:        info.ModTime().UTC(),
			})
			return nil
		})
	}

	sort.Slice(found, func(i, j int) bool {
		if found[i].WorkspaceName != found[j].WorkspaceName {
			return found[i].WorkspaceName < found[j].WorkspaceName
		}
		if found[i].RelPath != found[j].RelPath {
			return found[i].RelPath < found[j].RelPath
		}
		return found[i].Path < found[j].Path
	})
	return found
}

// ImportDotEnv parses and imports secrets from either req.FilePath (read directly on disk so raw
// secrets never cross the IPC boundary) or req.EnvText into the encrypted Vault as KindSecret entries.
func ImportDotEnv(store *Store, req DotEnvImportRequest) (DotEnvImportResult, error) {
	if store == nil {
		return DotEnvImportResult{}, errors.New("vault: nil store")
	}

	dupMode := strings.ToLower(strings.TrimSpace(req.DuplicateMode))
	if dupMode == "" {
		dupMode = "skip"
	}
	if dupMode != "skip" && dupMode != "update" {
		return DotEnvImportResult{}, fmt.Errorf("%w: duplicateMode must be \"skip\" or \"update\"", ErrInvalidInput)
	}

	rawText := req.EnvText
	filename := strings.TrimSpace(req.FilenameHint)
	if fp := strings.TrimSpace(req.FilePath); fp != "" {
		clean := filepath.Clean(fp)
		info, err := os.Stat(clean)
		if err != nil {
			return DotEnvImportResult{}, fmt.Errorf("%w: reading .env file: %v", ErrInvalidInput, err)
		}
		if !info.Mode().IsRegular() {
			return DotEnvImportResult{}, fmt.Errorf("%w: .env path must be a regular file", ErrInvalidInput)
		}
		if info.Size() > MaxDotEnvBytes {
			return DotEnvImportResult{}, fmt.Errorf("%w: .env file exceeds %d byte limit", ErrInvalidInput, MaxDotEnvBytes)
		}
		data, err := os.ReadFile(clean)
		if err != nil {
			return DotEnvImportResult{}, fmt.Errorf("vault: reading .env file: %w", err)
		}
		rawText = string(data)
		if filename == "" {
			filename = filepath.Base(clean)
		}
	}

	parsed, err := parseDotEnv(rawText)
	if err != nil {
		return DotEnvImportResult{}, err
	}

	scope := strings.TrimSpace(req.Scope)
	if scope == "" {
		scope = "global"
	}
	envTag := strings.TrimSpace(req.EnvTag)
	if envTag == "" && filename != "" {
		envTag = InferEnvTagFromFilename(filename)
	}
	namePrefix := strings.TrimSpace(req.NamePrefix)

	var selectedSet map[string]struct{}
	if len(req.SelectedKeys) > 0 {
		selectedSet = make(map[string]struct{}, len(req.SelectedKeys))
		for _, k := range req.SelectedKeys {
			if tk := strings.TrimSpace(k); tk != "" {
				selectedSet[tk] = struct{}{}
			}
		}
	}

	existing := store.List(ListFilter{})
	byEnvVar, usedNames := buildExistingSecretIndex(existing, scope)
	existingByID := make(map[string]CredentialSummary, len(existing))
	for _, item := range existing {
		existingByID[item.ID] = item
	}

	res := DotEnvImportResult{
		Filename: filename,
		Skipped:  parsed.skippedCount,
		Warnings: parsed.finalizeWarnings(),
	}

	for _, e := range parsed.entries {
		if e.empty {
			res.Skipped++
			continue
		}
		if selectedSet != nil {
			if _, ok := selectedSet[e.key]; !ok {
				res.Skipped++
				continue
			}
		} else if req.SecretsOnly && !e.likelySecret {
			res.Skipped++
			continue
		}

		if existingID, isDup := byEnvVar[e.key]; isDup {
			if dupMode == "skip" {
				res.Skipped++
				continue
			}
			cur := existingByID[existingID]
			in := CredentialInput{
				ID:              existingID,
				Name:            cur.Name,
				Kind:            KindSecret,
				Scope:           cur.Scope,
				EnvTag:          envTag,
				Notes:           cur.Notes,
				EnvVar:          e.key,
				Value:           e.value,
				AutoInjectShell: req.AutoInjectShell || cur.AutoInjectShell,
			}
			if in.EnvTag == "" {
				in.EnvTag = cur.EnvTag
			}
			if _, err := store.Upsert(in); err != nil {
				res.Skipped++
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s: update failed (%v)", e.key, err))
				continue
			}
			res.Updated++
			continue
		}

		baseName := e.key
		if namePrefix != "" {
			baseName = namePrefix + " / " + e.key
		}
		uniqueName := allocateUniqueName(baseName, "", usedNames)
		notes := ""
		if filename != "" {
			notes = fmt.Sprintf("Imported from %s", filename)
		}
		saved, err := store.Upsert(CredentialInput{
			Name:            uniqueName,
			Kind:            KindSecret,
			Scope:           scope,
			EnvTag:          envTag,
			Notes:           notes,
			EnvVar:          e.key,
			Value:           e.value,
			AutoInjectShell: req.AutoInjectShell,
		})
		if err != nil {
			res.Skipped++
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s: import failed (%v)", e.key, err))
			continue
		}
		byEnvVar[e.key] = saved.ID
		existingByID[saved.ID] = saved
		res.Imported++
	}

	return res, nil
}
