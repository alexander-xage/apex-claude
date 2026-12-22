package vault

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"
)

const (
	// MaxBrowserCSVBytes caps browser password CSV uploads to 4 MiB.
	MaxBrowserCSVBytes = 4 << 20
	// MaxBrowserCSVRows caps imported data rows to 2000 per CSV import.
	MaxBrowserCSVRows = 2000

	maxImportWarnings = 50
)

// BrowserImportPreviewEntry describes a single validated row from a browser CSV export.
// It NEVER contains raw password or TOTP seed material.
type BrowserImportPreviewEntry struct {
	Row       int      `json:"row"`
	Name      string   `json:"name"`
	Domains   []string `json:"domains"`
	Username  string   `json:"username,omitempty"`
	HasTOTP   bool     `json:"hasTOTP,omitempty"`
	Duplicate bool     `json:"duplicate,omitempty"`
}

// BrowserImportPreview summarizes a parsed browser password CSV before import.
// It NEVER contains raw passwords or TOTP seeds.
type BrowserImportPreview struct {
	DetectedFormat string                      `json:"detectedFormat"`
	TotalRows      int                         `json:"totalRows"`
	ValidRows      int                         `json:"validRows"`
	DuplicateCount int                         `json:"duplicateCount"`
	SkippedCount   int                         `json:"skippedCount"`
	Entries        []BrowserImportPreviewEntry `json:"entries"`
	Warnings       []string                    `json:"warnings,omitempty"`
}

// BrowserImportRequest configures ImportBrowserPasswordCSV.
type BrowserImportRequest struct {
	CSVText        string `json:"csvText"`
	Scope          string `json:"scope,omitempty"`
	DuplicateMode  string `json:"duplicateMode,omitempty"`  // "skip" (default) or "update"
	AllowAgentRead bool   `json:"allowAgentRead,omitempty"` // default false
}

// BrowserImportResult reports counts and safe warnings from ImportBrowserPasswordCSV.
type BrowserImportResult struct {
	DetectedFormat    string   `json:"detectedFormat"`
	Imported          int      `json:"imported"`
	Updated           int      `json:"updated"`
	Skipped           int      `json:"skipped"`
	AuthCodesImported int      `json:"authCodesImported"`
	Warnings          []string `json:"warnings,omitempty"`
}

type csvColumnMap struct {
	name             int
	url              int
	formActionOrigin int
	username         int
	password         int
	notes            int
	totp             int
	itemType         int
	format           string
}

type parsedBrowserRow struct {
	rowNum   int
	name     string
	domains  []string
	username string
	password string
	notes    string
	totp     *OTPAuthParams
}

type parsedBrowserCSV struct {
	format       string
	totalRows    int
	skippedCount int
	rows         []parsedBrowserRow
	warnings     []string
	extraWarn    int
}

func (p *parsedBrowserCSV) addWarning(msg string) {
	if len(p.warnings) < maxImportWarnings {
		p.warnings = append(p.warnings, msg)
	} else {
		p.extraWarn++
	}
}

func (p *parsedBrowserCSV) finalizeWarnings() []string {
	if len(p.warnings) == 0 {
		return nil
	}
	out := append([]string(nil), p.warnings...)
	if p.extraWarn > 0 {
		out = append(out, fmt.Sprintf("...and %d more warnings", p.extraWarn))
	}
	return out
}

func stripUTF8BOM(s string) string {
	return strings.TrimPrefix(s, "\xef\xbb\xbf")
}

func normalizeCSVNewlines(s string) string {
	// Convert lone CR (\r) to LF (\n) while preserving CRLF (\r\n -> \n) so encoding/csv parses cleanly.
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return s
}

func normalizeHeaderKey(h string) string {
	s := strings.ToLower(strings.TrimSpace(stripUTF8BOM(h)))
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "_", "")
	s = strings.ReplaceAll(s, "-", "")
	return s
}

func mapBrowserCSVHeaders(header []string) (csvColumnMap, error) {
	cols := csvColumnMap{
		name:             -1,
		url:              -1,
		formActionOrigin: -1,
		username:         -1,
		password:         -1,
		notes:            -1,
		totp:             -1,
		itemType:         -1,
	}

	rawSet := make(map[string]bool, len(header))
	for i, raw := range header {
		key := normalizeHeaderKey(raw)
		if key == "" {
			continue
		}
		rawSet[key] = true
		switch key {
		case "name", "title":
			if cols.name < 0 {
				cols.name = i
			}
		case "url", "loginuri", "website", "uri", "originurl":
			if cols.url < 0 {
				cols.url = i
			}
		case "formactionorigin", "actionurl":
			if cols.formActionOrigin < 0 {
				cols.formActionOrigin = i
			}
		case "username", "loginusername", "user", "email":
			if cols.username < 0 {
				cols.username = i
			}
		case "password", "loginpassword":
			if cols.password < 0 {
				cols.password = i
			}
		case "note", "notes", "comment", "comments":
			if cols.notes < 0 {
				cols.notes = i
			}
		case "otpauth", "logintotp", "totp", "otp":
			if cols.totp < 0 {
				cols.totp = i
			}
		case "type":
			if cols.itemType < 0 {
				cols.itemType = i
			}
		}
	}

	if cols.url < 0 && cols.formActionOrigin >= 0 {
		cols.url = cols.formActionOrigin
	}
	if cols.url < 0 || cols.password < 0 {
		return csvColumnMap{}, fmt.Errorf("%w: CSV header must contain URL and password columns (Chrome/Edge/Brave, Firefox, Safari, 1Password, or Bitwarden format)", ErrInvalidInput)
	}

	switch {
	case rawSet["loginuri"] || rawSet["loginpassword"] || rawSet["logintotp"]:
		cols.format = "bitwarden"
	case rawSet["httprealm"] || rawSet["formactionorigin"] || rawSet["timecreated"] || rawSet["guid"]:
		cols.format = "firefox"
	case rawSet["website"] && rawSet["title"]:
		cols.format = "1password"
	case rawSet["title"] && rawSet["url"] && rawSet["otpauth"]:
		cols.format = "safari"
	case rawSet["title"] && rawSet["url"]:
		cols.format = "safari"
	case rawSet["name"] && rawSet["url"]:
		cols.format = "chrome"
	default:
		cols.format = "generic"
	}

	return cols, nil
}

func cellAt(rec []string, idx int) string {
	if idx < 0 || idx >= len(rec) {
		return ""
	}
	return rec[idx]
}

func isBlankRecord(rec []string) bool {
	for _, field := range rec {
		if strings.TrimSpace(field) != "" {
			return false
		}
	}
	return true
}

func extractImportDomains(raw string) ([]string, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, "missing URL"
	}

	// Fast path: single URL/domain with no internal whitespace or newlines.
	candidates := splitURICandidates(trimmed)
	seen := make(map[string]struct{}, len(candidates))
	domains := make([]string, 0, len(candidates))
	var skippedScheme string

	for _, cand := range candidates {
		cand = strings.TrimSpace(cand)
		if cand == "" {
			continue
		}
		if idx := strings.Index(cand, "://"); idx > 0 {
			scheme := strings.ToLower(cand[:idx])
			if scheme != "http" && scheme != "https" {
				if skippedScheme == "" {
					skippedScheme = scheme
				}
				continue
			}
		} else if colon := strings.IndexByte(cand, ':'); colon > 0 && !strings.HasPrefix(cand, "[") {
			// Detect opaque non-web schemes such as about:, javascript:, mailto:, data:, chrome:.
			prefix := strings.ToLower(cand[:colon])
			if isAlphaScheme(prefix) && !strings.HasPrefix(cand[colon+1:], "//") {
				rest := cand[colon+1:]
				if !isLeadingPort(rest) {
					if skippedScheme == "" {
						skippedScheme = prefix
					}
					continue
				}
			}
		}

		host, ok := extractHost(cand)
		if !ok {
			if norm, err := NormalizeDomain(cand); err == nil {
				host = norm
				ok = true
			}
		}
		if !ok {
			continue
		}
		if _, dup := seen[host]; !dup {
			seen[host] = struct{}{}
			domains = append(domains, host)
		}
	}

	if len(domains) > 0 {
		return domains, ""
	}
	if skippedScheme != "" {
		return nil, fmt.Sprintf("non-web scheme %q", skippedScheme)
	}
	// Check if raw URL parses to a non-web scheme.
	if u, err := url.Parse(trimmed); err == nil && u.Scheme != "" {
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			return nil, fmt.Sprintf("non-web scheme %q", scheme)
		}
	}
	return nil, "invalid or unsupported URL"
}

func splitURICandidates(raw string) []string {
	// Split multi-URI fields on newlines or whitespace (common in 1Password/Bitwarden).
	// Also split comma-separated URL lists when commas separate explicit URLs or bare domains.
	lines := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\n' || r == '\r' || r == '\t' || r == ' '
	})
	if len(lines) == 0 {
		return nil
	}
	out := make([]string, 0, len(lines))
	for _, tok := range lines {
		// Only split on commas if the token does not have query/fragment components where commas are legal data,
		// OR if every comma-separated part looks like a URL/domain.
		if strings.Contains(tok, ",") && !strings.ContainsAny(tok, "?#") {
			for _, part := range strings.Split(tok, ",") {
				if p := strings.TrimSpace(part); p != "" {
					out = append(out, p)
				}
			}
			continue
		}
		out = append(out, tok)
	}
	return out
}

func isAlphaScheme(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlpha := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isAlpha {
			return false
		}
		if !isAlpha && !isDigit && c != '+' && c != '-' && c != '.' {
			return false
		}
	}
	return true
}

func isLeadingPort(s string) bool {
	if s == "" {
		return false
	}
	end := len(s)
	for i := 0; i < len(s); i++ {
		if s[i] == '/' || s[i] == '?' || s[i] == '#' || s[i] == '@' {
			end = i
			break
		}
	}
	port := s[:end]
	if port == "" {
		return false
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return false
		}
	}
	return true
}

func parseImportTOTP(raw string) (*OTPAuthParams, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "otpauth://") {
		p, err := ParseOTPAuthURI(trimmed)
		if err != nil {
			return nil, err
		}
		return &p, nil
	}
	// Bitwarden and some password managers store a bare Base32 TOTP secret in login_totp.
	if strings.Contains(trimmed, "://") {
		return nil, ErrInvalidOTPAuth
	}
	normSeed, _, err := NormalizeTOTPSeed(trimmed)
	if err != nil {
		return nil, err
	}
	return &OTPAuthParams{
		Seed:      normSeed,
		Digits:    6,
		Period:    30,
		Algorithm: "SHA1",
	}, nil
}

func parseBrowserPasswordCSV(csvText string) (*parsedBrowserCSV, error) {
	if len(csvText) > MaxBrowserCSVBytes {
		return nil, fmt.Errorf("%w: CSV exceeds maximum size of %d bytes", ErrInvalidInput, MaxBrowserCSVBytes)
	}
	cleaned := normalizeCSVNewlines(stripUTF8BOM(csvText))
	if strings.TrimSpace(cleaned) == "" {
		return nil, fmt.Errorf("%w: CSV input is empty", ErrInvalidInput)
	}

	r := csv.NewReader(strings.NewReader(cleaned))
	r.FieldsPerRecord = -1

	var header []string
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%w: CSV has no header row", ErrInvalidInput)
		}
		if err != nil {
			return nil, fmt.Errorf("%w: malformed CSV header: %v", ErrInvalidInput, err)
		}
		if isBlankRecord(rec) {
			continue
		}
		header = rec
		break
	}

	cols, err := mapBrowserCSVHeaders(header)
	if err != nil {
		return nil, err
	}

	parsed := &parsedBrowserCSV{
		format: cols.format,
		rows:   make([]parsedBrowserRow, 0, 32),
	}

	rowIndex := 1 // 1-based data row index (excluding header)
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			// Never include raw record contents in errors/warnings (could contain plaintext passwords).
			if errors.Is(err, csv.ErrQuote) || errors.Is(err, csv.ErrBareQuote) {
				return nil, fmt.Errorf("%w: malformed CSV quoting near row %d", ErrInvalidInput, rowIndex)
			}
			return nil, fmt.Errorf("%w: failed to parse CSV near row %d", ErrInvalidInput, rowIndex)
		}
		if isBlankRecord(rec) {
			continue
		}

		parsed.totalRows++
		if parsed.totalRows > MaxBrowserCSVRows {
			return nil, fmt.Errorf("%w: CSV exceeds maximum of %d rows", ErrInvalidInput, MaxBrowserCSVRows)
		}

		currentRow := rowIndex
		rowIndex++

		// Bitwarden CSVs include non-login entries (notes, cards, identities). Skip cleanly.
		if cols.itemType >= 0 {
			itemType := strings.ToLower(strings.TrimSpace(cellAt(rec, cols.itemType)))
			if itemType != "" && itemType != "login" {
				parsed.skippedCount++
				parsed.addWarning(fmt.Sprintf("row %d: skipped non-login entry (type %q)", currentRow, itemType))
				continue
			}
		}

		rawURL := strings.TrimSpace(cellAt(rec, cols.url))
		if rawURL == "" && cols.formActionOrigin >= 0 {
			rawURL = strings.TrimSpace(cellAt(rec, cols.formActionOrigin))
		}
		domains, skipReason := extractImportDomains(rawURL)
		if len(domains) == 0 {
			parsed.skippedCount++
			parsed.addWarning(fmt.Sprintf("row %d: skipped (%s)", currentRow, skipReason))
			continue
		}

		pw := cellAt(rec, cols.password)
		if pw == "" {
			parsed.skippedCount++
			parsed.addWarning(fmt.Sprintf("row %d (%s): skipped (empty password)", currentRow, domains[0]))
			continue
		}

		username, userErr := validateUsername(cellAt(rec, cols.username), false)
		if userErr != nil {
			parsed.skippedCount++
			parsed.addWarning(fmt.Sprintf("row %d (%s): skipped (invalid username)", currentRow, domains[0]))
			continue
		}

		name := sanitizeDisplayName(cellAt(rec, cols.name))
		if name == "" {
			if username != "" {
				name = fmt.Sprintf("%s (%s)", domains[0], username)
			} else {
				name = domains[0]
			}
		}

		var totpParams *OTPAuthParams
		if cols.totp >= 0 {
			rawTOTP := strings.TrimSpace(cellAt(rec, cols.totp))
			if rawTOTP != "" {
				p, totpErr := parseImportTOTP(rawTOTP)
				if totpErr != nil {
					// Never log or echo rawTOTP (it contains the Base32 TOTP seed).
					parsed.addWarning(fmt.Sprintf("row %d (%s): ignored invalid TOTP value", currentRow, domains[0]))
				} else {
					totpParams = p
				}
			}
		}

		parsed.rows = append(parsed.rows, parsedBrowserRow{
			rowNum:   currentRow,
			name:     name,
			domains:  domains,
			username: username,
			password: pw,
			notes:    strings.TrimSpace(cellAt(rec, cols.notes)),
			totp:     totpParams,
		})
	}

	return parsed, nil
}

func sanitizeDisplayName(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func duplicateKey(domain, username string) string {
	return strings.ToLower(strings.TrimSpace(domain)) + "\x00" + strings.ToLower(strings.TrimSpace(username))
}

func buildExistingPasswordIndex(existing []CredentialSummary) (byKey map[string]string, usedNames map[string]struct{}) {
	byKey = make(map[string]string, len(existing)*2)
	usedNames = make(map[string]struct{}, len(existing))
	for _, item := range existing {
		if item.Name != "" {
			usedNames[strings.ToLower(item.Name)] = struct{}{}
		}
		if item.Kind != KindPassword {
			continue
		}
		for _, d := range item.Domains {
			k := duplicateKey(d, item.Username)
			if _, exists := byKey[k]; !exists {
				byKey[k] = item.ID
			}
		}
	}
	return byKey, usedNames
}

func findDuplicatePasswordID(byKey map[string]string, domains []string, username string) (string, bool) {
	for _, d := range domains {
		if id, ok := byKey[duplicateKey(d, username)]; ok {
			return id, true
		}
	}
	return "", false
}

func allocateUniqueName(baseName, username string, usedNames map[string]struct{}) string {
	base := strings.TrimSpace(baseName)
	if base == "" {
		base = "Imported Login"
	}
	if _, taken := usedNames[strings.ToLower(base)]; !taken {
		usedNames[strings.ToLower(base)] = struct{}{}
		return base
	}
	if u := strings.TrimSpace(username); u != "" {
		candidate := fmt.Sprintf("%s (%s)", base, u)
		if _, taken := usedNames[strings.ToLower(candidate)]; !taken {
			usedNames[strings.ToLower(candidate)] = struct{}{}
			return candidate
		}
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s (%d)", base, i)
		if _, taken := usedNames[strings.ToLower(candidate)]; !taken {
			usedNames[strings.ToLower(candidate)] = struct{}{}
			return candidate
		}
	}
}

func mergeDomains(existing, incoming []string) []string {
	seen := make(map[string]struct{}, len(existing)+len(incoming))
	out := make([]string, 0, len(existing)+len(incoming))
	for _, list := range [][]string{existing, incoming} {
		for _, d := range list {
			norm, err := NormalizeDomain(d)
			if err != nil {
				continue
			}
			if _, ok := seen[norm]; !ok {
				seen[norm] = struct{}{}
				out = append(out, norm)
			}
		}
	}
	return out
}

// PreviewBrowserPasswordCSV parses csvText across Chrome/Edge/Brave, Firefox, Safari, 1Password,
// and Bitwarden formats and returns a safe metadata-only preview with duplicate detection.
// Raw passwords and TOTP seeds are NEVER returned.
func PreviewBrowserPasswordCSV(existing []CredentialSummary, csvText string) (BrowserImportPreview, error) {
	parsed, err := parseBrowserPasswordCSV(csvText)
	if err != nil {
		return BrowserImportPreview{}, err
	}

	dupIndex, usedNames := buildExistingPasswordIndex(existing)
	entries := make([]BrowserImportPreviewEntry, 0, len(parsed.rows))
	dupCount := 0

	for _, row := range parsed.rows {
		_, isDup := findDuplicatePasswordID(dupIndex, row.domains, row.username)
		displayName := row.name
		if isDup {
			dupCount++
		} else {
			displayName = allocateUniqueName(row.name, row.username, usedNames)
			for _, d := range row.domains {
				dupIndex[duplicateKey(d, row.username)] = "pending"
			}
		}
		entries = append(entries, BrowserImportPreviewEntry{
			Row:       row.rowNum,
			Name:      displayName,
			Domains:   append([]string(nil), row.domains...),
			Username:  row.username,
			HasTOTP:   row.totp != nil,
			Duplicate: isDup,
		})
	}

	return BrowserImportPreview{
		DetectedFormat: parsed.format,
		TotalRows:      parsed.totalRows,
		ValidRows:      len(entries),
		DuplicateCount: dupCount,
		SkippedCount:   parsed.skippedCount,
		Entries:        entries,
		Warnings:       parsed.finalizeWarnings(),
	}, nil
}

// ImportBrowserPasswordCSV imports browser-exported password CSV rows into store as encrypted
// KindPassword entries (and optional linked KindAuthCode entries when valid otpauth:// or Base32
// TOTP data is present). DuplicateMode defaults to "skip" (also accepts "update").
// AllowAgentRead defaults to false so imported logins work with blind browser autofill while
// preventing direct password reads by agents.
func ImportBrowserPasswordCSV(store *Store, req BrowserImportRequest) (BrowserImportResult, error) {
	if store == nil {
		return BrowserImportResult{}, fmt.Errorf("%w: nil vault store", ErrInvalidInput)
	}
	mode := strings.ToLower(strings.TrimSpace(req.DuplicateMode))
	if mode == "" {
		mode = "skip"
	}
	if mode != "skip" && mode != "update" {
		return BrowserImportResult{}, fmt.Errorf("%w: duplicateMode must be \"skip\" or \"update\", got %q", ErrInvalidInput, req.DuplicateMode)
	}
	scope := strings.TrimSpace(req.Scope)
	if scope == "" {
		scope = "global"
	}

	parsed, err := parseBrowserPasswordCSV(req.CSVText)
	if err != nil {
		return BrowserImportResult{}, err
	}

	res := BrowserImportResult{
		DetectedFormat: parsed.format,
		Skipped:        parsed.skippedCount,
	}

	store.mu.Lock()

	// Snapshot records map so persistence failure rolls back atomically.
	prevRecords := make(map[string]CredentialRecord, len(store.records))
	existingSummaries := make([]CredentialSummary, 0, len(store.records))
	for id, rec := range store.records {
		prevRecords[id] = rec
		existingSummaries = append(existingSummaries, toSummary(rec))
	}

	dupIndex, usedNames := buildExistingPasswordIndex(existingSummaries)
	now := store.nowFn().UTC()

	for _, row := range parsed.rows {
		dupID, isDup := findDuplicatePasswordID(dupIndex, row.domains, row.username)
		if isDup && mode == "skip" {
			res.Skipped++
			continue
		}

		if isDup && mode == "update" {
			existing, ok := store.records[dupID]
			if !ok {
				// Defensive fallback: treat as new entry if map entry vanished.
				isDup = false
			} else {
				existing.Domains = mergeDomains(existing.Domains, row.domains)
				existing.Username = row.username
				existing.Password = row.password
				if row.notes != "" {
					existing.Notes = row.notes
				}
				if req.AllowAgentRead {
					existing.AllowAgentRead = true
				}
				existing.UpdatedAt = now

				if row.totp != nil {
					if existing.LinkedAuthCodeID != "" {
						if authRec, authOK := store.records[existing.LinkedAuthCodeID]; authOK && authRec.Kind == KindAuthCode {
							authRec.Seed = row.totp.Seed
							authRec.Digits = row.totp.Digits
							authRec.Period = row.totp.Period
							authRec.Algorithm = row.totp.Algorithm
							if row.totp.Issuer != "" {
								authRec.Issuer = row.totp.Issuer
							}
							if row.totp.Account != "" {
								authRec.Account = row.totp.Account
							}
							authRec.Domains = mergeDomains(authRec.Domains, row.domains)
							authRec.UpdatedAt = now
							store.records[authRec.ID] = authRec
							res.AuthCodesImported++
						} else {
							authID := createLinkedAuthCodeLocked(store, existing.Name, scope, row, usedNames, now)
							existing.LinkedAuthCodeID = authID
							res.AuthCodesImported++
						}
					} else {
						authID := createLinkedAuthCodeLocked(store, existing.Name, scope, row, usedNames, now)
						existing.LinkedAuthCodeID = authID
						res.AuthCodesImported++
					}
				}

				store.records[existing.ID] = existing
				for _, d := range existing.Domains {
					dupIndex[duplicateKey(d, existing.Username)] = existing.ID
				}
				res.Updated++
				continue
			}
		}

		// Create new password credential (and optional linked auth_code credential).
		pwName := allocateUniqueName(row.name, row.username, usedNames)
		linkedAuthID := ""
		if row.totp != nil {
			linkedAuthID = createLinkedAuthCodeLocked(store, pwName, scope, row, usedNames, now)
			res.AuthCodesImported++
		}

		pwID := generateID("cred")
		rec := CredentialRecord{
			ID:               pwID,
			Name:             pwName,
			Kind:             KindPassword,
			Scope:            scope,
			Notes:            row.notes,
			CreatedAt:        now,
			UpdatedAt:        now,
			Domains:          append([]string(nil), row.domains...),
			Username:         row.username,
			Password:         row.password,
			LinkedAuthCodeID: linkedAuthID,
			AllowAgentRead:   req.AllowAgentRead,
		}
		store.records[pwID] = rec
		for _, d := range rec.Domains {
			dupIndex[duplicateKey(d, rec.Username)] = pwID
		}
		res.Imported++
	}

	if res.Imported > 0 || res.Updated > 0 || res.AuthCodesImported > 0 {
		if err := store.saveEncryptedLocked(); err != nil {
			store.records = prevRecords
			store.mu.Unlock()
			return BrowserImportResult{}, err
		}
	}
	store.mu.Unlock()

	res.Warnings = parsed.finalizeWarnings()
	store.recordAudit(AuditEntry{
		Action:      "import_browser_csv",
		Outcome:     "ok",
		Caller:      "ui",
		WorkspaceID: scope,
		Detail: fmt.Sprintf("format=%s imported=%d updated=%d skipped=%d authCodes=%d",
			res.DetectedFormat, res.Imported, res.Updated, res.Skipped, res.AuthCodesImported),
	})
	return res, nil
}

func createLinkedAuthCodeLocked(
	store *Store,
	pwName string,
	scope string,
	row parsedBrowserRow,
	usedNames map[string]struct{},
	now time.Time,
) string {
	authName := allocateUniqueName(pwName+" 2FA", row.username, usedNames)
	issuer := strings.TrimSpace(row.totp.Issuer)
	if issuer == "" {
		issuer = pwName
	}
	account := strings.TrimSpace(row.totp.Account)
	if account == "" {
		account = row.username
	}
	authID := generateID("cred")
	store.records[authID] = CredentialRecord{
		ID:        authID,
		Name:      authName,
		Kind:      KindAuthCode,
		Scope:     scope,
		CreatedAt: now,
		UpdatedAt: now,
		Domains:   append([]string(nil), row.domains...),
		Issuer:    issuer,
		Account:   account,
		Seed:      row.totp.Seed,
		Digits:    row.totp.Digits,
		Period:    row.totp.Period,
		Algorithm: row.totp.Algorithm,
	}
	return authID
}
