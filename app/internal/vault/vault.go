package vault

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	vaultFilename = "vault.enc"
	auditFilename = "vault_audit.jsonl"
	maxAuditItems = 500
	maxTOTPWait   = 5 * time.Second
)

var envVarPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type vaultPayload struct {
	Version     int                `json:"version"`
	Credentials []CredentialRecord `json:"credentials"`
}

// Store manages encrypted vault credentials and bounded audit logging.
// It is safe for concurrent use by multiple goroutines.
type Store struct {
	mu             sync.RWMutex
	stateDir       string
	keyProvider    KeyProvider
	key            []byte
	storageBackend string
	initialized    bool
	records        map[string]CredentialRecord
	audit          []AuditEntry
	auditFileLines int
	nowFn          func() time.Time
}

// NewStore opens or initializes an encrypted Vault store rooted at stateDir.
// Passing stateDir == "" creates a memory-only store suitable for tests.
// If keyProvider is nil, DefaultKeyProvider(stateDir) is used for disk-backed stores
// and NewMemoryKeyProvider() for memory-only stores.
func NewStore(stateDir string, keyProvider KeyProvider) (*Store, error) {
	cleanDir := strings.TrimSpace(stateDir)
	s := &Store{
		stateDir: cleanDir,
		records:  make(map[string]CredentialRecord),
		audit:    make([]AuditEntry, 0, 64),
		nowFn:    time.Now,
	}

	if cleanDir == "" {
		if keyProvider == nil {
			keyProvider = NewMemoryKeyProvider()
		}
		key, err := keyProvider.GetOrCreateKey()
		if err != nil {
			return nil, err
		}
		if len(key) != vaultKeySize {
			return nil, ErrKeyUnavailable
		}
		s.keyProvider = keyProvider
		s.key = key
		s.storageBackend = "memory"
		s.initialized = true
		return s, nil
	}

	if err := os.MkdirAll(cleanDir, 0o700); err != nil {
		return nil, fmt.Errorf("vault: failed to create state dir: %w", err)
	}
	if keyProvider == nil {
		keyProvider = DefaultKeyProvider(cleanDir)
	}
	key, err := keyProvider.GetOrCreateKey()
	if err != nil {
		return nil, err
	}
	if len(key) != vaultKeySize {
		return nil, ErrKeyUnavailable
	}
	s.keyProvider = keyProvider
	s.key = key
	s.storageBackend = providerBackendName(keyProvider)

	if err := s.loadEncryptedLocked(); err != nil {
		return nil, err
	}
	s.loadAuditLocked()
	s.initialized = true
	return s, nil
}

func (s *Store) loadEncryptedLocked() error {
	path := filepath.Join(s.stateDir, vaultFilename)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("vault: failed to read %s: %w", vaultFilename, err)
	}
	plain, err := decryptEnvelope(s.key, data)
	if err != nil {
		return err
	}
	var payload vaultPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return fmt.Errorf("%w: invalid payload JSON", ErrCorruptVault)
	}
	for _, rec := range payload.Credentials {
		if rec.ID != "" {
			s.records[rec.ID] = rec
		}
	}
	return nil
}

func (s *Store) saveEncryptedLocked() error {
	if s.stateDir == "" {
		return nil
	}
	list := make([]CredentialRecord, 0, len(s.records))
	for _, rec := range s.records {
		list = append(list, rec)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].ID < list[j].ID
	})
	plain, err := json.Marshal(vaultPayload{
		Version:     vaultFileVersion,
		Credentials: list,
	})
	if err != nil {
		return err
	}
	sealed, err := encryptEnvelope(s.key, plain)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(s.stateDir, vaultFilename), sealed, 0o600)
}

func (s *Store) loadAuditLocked() {
	path := filepath.Join(s.stateDir, auditFilename)
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	entries := make([]AuditEntry, 0, 64)
	lines := 0
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64<<10), 256<<10)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		lines++
		var entry AuditEntry
		if err := json.Unmarshal([]byte(line), &entry); err == nil {
			entries = append(entries, entry)
		}
	}
	if len(entries) > maxAuditItems {
		entries = entries[len(entries)-maxAuditItems:]
	}
	s.audit = entries
	s.auditFileLines = lines
}

func (s *Store) recordAudit(entry AuditEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if entry.ID == "" {
		entry.ID = generateID("aud")
	}
	if entry.Timestamp.IsZero() {
		entry.Timestamp = s.nowFn().UTC()
	}
	s.audit = append(s.audit, entry)
	if len(s.audit) > maxAuditItems {
		s.audit = s.audit[len(s.audit)-maxAuditItems:]
	}

	if s.stateDir == "" {
		return
	}
	path := filepath.Join(s.stateDir, auditFilename)
	s.auditFileLines++
	if s.auditFileLines > maxAuditItems {
		s.rewriteAuditLocked(path)
		return
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(raw, '\n'))
}

func (s *Store) rewriteAuditLocked(path string) {
	var b strings.Builder
	for _, e := range s.audit {
		raw, err := json.Marshal(e)
		if err != nil {
			continue
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	if err := writeFileAtomic(path, []byte(b.String()), 0o600); err == nil {
		s.auditFileLines = len(s.audit)
	}
}

func generateID(prefix string) string {
	b, err := randomBytes(8)
	if err != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return prefix + "_" + hex.EncodeToString(b)
}

func toSummary(rec CredentialRecord) CredentialSummary {
	hasSecret := false
	switch rec.Kind {
	case KindSecret:
		hasSecret = rec.Value != ""
	case KindPassword:
		hasSecret = rec.Password != ""
	case KindAuthCode:
		hasSecret = rec.Seed != ""
	case KindSSHKey:
		hasSecret = rec.SSHPrivateKey != ""
	}
	var domains []string
	if len(rec.Domains) > 0 {
		domains = append([]string(nil), rec.Domains...)
	}
	var allowedHosts []string
	if len(rec.AllowedHosts) > 0 {
		allowedHosts = append([]string(nil), rec.AllowedHosts...)
	}
	return CredentialSummary{
		ID:                rec.ID,
		Name:              rec.Name,
		Kind:              rec.Kind,
		Scope:             rec.Scope,
		EnvTag:            rec.EnvTag,
		Notes:             rec.Notes,
		HasSecret:         hasSecret,
		CreatedAt:         rec.CreatedAt,
		UpdatedAt:         rec.UpdatedAt,
		EnvVar:            rec.EnvVar,
		AutoInjectShell:   rec.AutoInjectShell,
		Domains:           domains,
		Username:          rec.Username,
		LinkedAuthCodeID:  rec.LinkedAuthCodeID,
		AllowAgentRead:    rec.AllowAgentRead,
		Issuer:            rec.Issuer,
		Account:           rec.Account,
		Digits:            rec.Digits,
		Period:            rec.Period,
		Algorithm:         rec.Algorithm,
		SSHPublicKey:      rec.SSHPublicKey,
		SSHKeyFingerprint: rec.SSHKeyFingerprint,
		HasPassphrase:     rec.SSHPassphrase != "",
		AllowedHosts:      allowedHosts,
	}
}

// Status returns initialization state, storage backend, and credential counts.
func (s *Store) Status() VaultStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()

	st := VaultStatus{
		Initialized:     s.initialized,
		StorageBackend:  s.storageBackend,
		CredentialCount: len(s.records),
	}
	for _, rec := range s.records {
		switch rec.Kind {
		case KindSecret:
			st.SecretCount++
		case KindPassword:
			st.PasswordCount++
		case KindAuthCode:
			st.AuthCodeCount++
		case KindSSHKey:
			st.SSHKeyCount++
		}
	}
	return st
}

// List returns non-secret summaries matching filter, sorted by name.
func (s *Store) List(filter ListFilter) []CredentialSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()

	query := strings.ToLower(strings.TrimSpace(filter.Query))
	scopeFilter := strings.TrimSpace(filter.Scope)
	domainFilter := strings.TrimSpace(filter.Domain)

	out := make([]CredentialSummary, 0, len(s.records))
	for _, rec := range s.records {
		if filter.Kind != "" && rec.Kind != filter.Kind {
			continue
		}
		if scopeFilter != "" && rec.Scope != "global" && rec.Scope != scopeFilter {
			continue
		}
		if domainFilter != "" {
			if len(rec.Domains) == 0 {
				continue
			}
			if _, matched := DomainMatchesURL(rec.Domains, domainFilter); !matched {
				continue
			}
		}
		if query != "" && !matchesQuery(rec, query) {
			continue
		}
		out = append(out, toSummary(rec))
	}
	sort.Slice(out, func(i, j int) bool {
		li, lj := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if li != lj {
			return li < lj
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func matchesQuery(rec CredentialRecord, q string) bool {
	if strings.Contains(strings.ToLower(rec.Name), q) ||
		strings.Contains(strings.ToLower(rec.Notes), q) ||
		strings.Contains(strings.ToLower(rec.EnvVar), q) ||
		strings.Contains(strings.ToLower(rec.Username), q) ||
		strings.Contains(strings.ToLower(rec.Issuer), q) ||
		strings.Contains(strings.ToLower(rec.Account), q) ||
		strings.Contains(strings.ToLower(rec.EnvTag), q) ||
		strings.Contains(strings.ToLower(rec.SSHKeyFingerprint), q) ||
		strings.Contains(strings.ToLower(rec.SSHPublicKey), q) {
		return true
	}
	for _, d := range rec.Domains {
		if strings.Contains(strings.ToLower(d), q) {
			return true
		}
	}
	for _, h := range rec.AllowedHosts {
		if strings.Contains(strings.ToLower(h), q) {
			return true
		}
	}
	return false
}

// GetSummary returns the non-secret summary for a credential looked up by ID or case-insensitive name.
func (s *Store) GetSummary(idOrName string) (CredentialSummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rec, ok := s.findLocked(idOrName)
	if !ok {
		return CredentialSummary{}, ErrNotFound
	}
	return toSummary(rec), nil
}

// RevealForUI returns the full credential including secret material.
// It is intended ONLY for the local Wails UI and MUST NEVER be exposed over MCP.
func (s *Store) RevealForUI(id string) (CredentialDetail, error) {
	s.mu.RLock()
	rec, ok := s.records[strings.TrimSpace(id)]
	s.mu.RUnlock()
	if !ok {
		return CredentialDetail{}, ErrNotFound
	}

	s.recordAudit(AuditEntry{
		Action:         "reveal_ui",
		Outcome:        "ok",
		Caller:         "ui",
		CredentialID:   rec.ID,
		CredentialName: rec.Name,
		CredentialKind: rec.Kind,
	})

	return CredentialDetail{
		CredentialSummary: toSummary(rec),
		Value:             rec.Value,
		Password:          rec.Password,
		Seed:              rec.Seed,
		SSHPrivateKey:     rec.SSHPrivateKey,
		SSHPassphrase:     rec.SSHPassphrase,
	}, nil
}

// Upsert validates and creates or updates a credential.
// When updating an existing credential (in.ID matches a stored record), omitting or passing
// empty Value/Password/Seed/SSHPrivateKey preserves the existing encrypted secret.
// For KindSSHKey updates, when SSHPrivateKey is empty and SSHPassphrase is empty, the
// existing passphrase is preserved; when SSHPrivateKey is provided, SSHPassphrase is set
// to in.SSHPassphrase (allowing replacement or clearing).
func (s *Store) Upsert(in CredentialInput) (CredentialSummary, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return CredentialSummary{}, fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	scope := strings.TrimSpace(in.Scope)
	if scope == "" {
		scope = "global"
	}
	envTag := strings.ToLower(strings.TrimSpace(in.EnvTag))
	switch envTag {
	case EnvTagNone, EnvTagDev, EnvTagStaging, EnvTagProd:
	default:
		return CredentialSummary{}, fmt.Errorf("%w: invalid envTag %q", ErrInvalidInput, in.EnvTag)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var (
		existing CredentialRecord
		isUpdate bool
	)
	if id := strings.TrimSpace(in.ID); id != "" {
		if rec, ok := s.records[id]; ok {
			existing = rec
			isUpdate = true
		}
	}

	if isUpdate && in.Kind != "" && in.Kind != existing.Kind {
		return CredentialSummary{}, ErrKindChangeDenied
	}
	kind := in.Kind
	if isUpdate && kind == "" {
		kind = existing.Kind
	}

	// Enforce case-insensitive unique credential names to prevent ambiguous lookups.
	for id, rec := range s.records {
		if isUpdate && id == existing.ID {
			continue
		}
		if strings.EqualFold(rec.Name, name) {
			return CredentialSummary{}, fmt.Errorf("%w: %q", ErrDuplicateName, name)
		}
	}

	now := s.nowFn().UTC()
	rec := CredentialRecord{
		ID:        strings.TrimSpace(in.ID),
		Name:      name,
		Kind:      kind,
		Scope:     scope,
		EnvTag:    envTag,
		Notes:     strings.TrimSpace(in.Notes),
		CreatedAt: now,
		UpdatedAt: now,
	}
	if isUpdate {
		rec.ID = existing.ID
		rec.CreatedAt = existing.CreatedAt
	} else if rec.ID == "" {
		rec.ID = generateID("cred")
	}

	switch kind {
	case KindSecret:
		envVar := strings.TrimSpace(in.EnvVar)
		if !envVarPattern.MatchString(envVar) {
			return CredentialSummary{}, fmt.Errorf("%w: invalid envVar %q", ErrInvalidInput, in.EnvVar)
		}
		val := in.Value
		if val == "" && isUpdate {
			val = existing.Value
		}
		if val == "" {
			return CredentialSummary{}, fmt.Errorf("%w: secret value is required", ErrInvalidInput)
		}
		rec.EnvVar = envVar
		rec.Value = val
		rec.AutoInjectShell = in.AutoInjectShell

	case KindPassword:
		domains, err := NormalizeDomains(in.Domains)
		if err != nil {
			return CredentialSummary{}, err
		}
		if len(domains) == 0 {
			return CredentialSummary{}, fmt.Errorf("%w: at least one domain is required for password credentials", ErrInvalidInput)
		}
		pw := in.Password
		if pw == "" && isUpdate {
			pw = existing.Password
		}
		if pw == "" {
			return CredentialSummary{}, fmt.Errorf("%w: password is required", ErrInvalidInput)
		}
		username, err := validateUsername(in.Username, false)
		if err != nil {
			return CredentialSummary{}, err
		}
		rec.Domains = domains
		rec.Username = username
		rec.Password = pw
		rec.LinkedAuthCodeID = strings.TrimSpace(in.LinkedAuthCodeID)
		rec.AllowAgentRead = in.AllowAgentRead

	case KindAuthCode:
		domains, err := NormalizeDomains(in.Domains)
		if err != nil {
			return CredentialSummary{}, err
		}
		seedInput := in.Seed
		var normSeed string
		if seedInput == "" && isUpdate {
			normSeed = existing.Seed
		} else {
			ns, _, err := NormalizeTOTPSeed(seedInput)
			if err != nil {
				return CredentialSummary{}, err
			}
			normSeed = ns
		}
		if isUpdate {
			if in.Digits == 0 {
				in.Digits = existing.Digits
			}
			if in.Period == 0 {
				in.Period = existing.Period
			}
			if in.Algorithm == "" {
				in.Algorithm = existing.Algorithm
			}
		}
		digits, period, alg, err := NormalizeTOTPParams(in.Digits, in.Period, in.Algorithm)
		if err != nil {
			return CredentialSummary{}, err
		}
		rec.Issuer = strings.TrimSpace(in.Issuer)
		rec.Account = strings.TrimSpace(in.Account)
		rec.Domains = domains
		rec.Seed = normSeed
		rec.Digits = digits
		rec.Period = period
		rec.Algorithm = alg

	case KindSSHKey:
		allowedHosts, err := normalizeAllowedHosts(in.AllowedHosts)
		if err != nil {
			return CredentialSummary{}, err
		}
		var (
			privKey    string
			passphrase string
		)
		if strings.TrimSpace(in.SSHPrivateKey) == "" && isUpdate {
			privKey = existing.SSHPrivateKey
			if in.SSHPassphrase == "" {
				passphrase = existing.SSHPassphrase
			} else {
				passphrase = in.SSHPassphrase
			}
		} else {
			normKey, err := normalizeSSHPrivateKey(in.SSHPrivateKey)
			if err != nil {
				return CredentialSummary{}, err
			}
			privKey = normKey
			passphrase = in.SSHPassphrase
		}
		if privKey == "" {
			return CredentialSummary{}, fmt.Errorf("%w: SSH private key is required", ErrInvalidInput)
		}
		username, err := validateUsername(in.Username, true)
		if err != nil {
			return CredentialSummary{}, err
		}
		pubKey := strings.TrimSpace(in.SSHPublicKey)
		rec.Username = username
		rec.SSHPrivateKey = privKey
		rec.SSHPassphrase = passphrase
		rec.SSHPublicKey = pubKey
		rec.SSHKeyFingerprint = computeSSHKeyFingerprint(privKey, pubKey)
		rec.AllowedHosts = allowedHosts

	default:
		return CredentialSummary{}, fmt.Errorf("%w: unknown credential kind %q", ErrInvalidInput, kind)
	}

	prev, hadPrev := s.records[rec.ID]
	s.records[rec.ID] = rec
	if err := s.saveEncryptedLocked(); err != nil {
		if hadPrev {
			s.records[rec.ID] = prev
		} else {
			delete(s.records, rec.ID)
		}
		return CredentialSummary{}, err
	}
	return toSummary(rec), nil
}

// Delete removes a credential by ID and persists the updated encrypted vault.
func (s *Store) Delete(id string) error {
	cleanID := strings.TrimSpace(id)
	s.mu.Lock()
	defer s.mu.Unlock()

	prev, ok := s.records[cleanID]
	if !ok {
		return ErrNotFound
	}
	delete(s.records, cleanID)
	if err := s.saveEncryptedLocked(); err != nil {
		s.records[cleanID] = prev
		return err
	}
	return nil
}

// GetAuthCode resolves an auth_code credential (by ID, name, or matching domain/URL),
// verifies domain matching if rawURL is provided and the credential specifies domains,
// optionally waits up to 5 seconds when remainingSec < minRemainingSec, and logs an audit entry.
func (s *Store) GetAuthCode(ctx context.Context, idOrNameOrDomain, rawURL, caller string, minRemainingSec int) (AuthCodeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	s.mu.RLock()
	rec, err := s.resolveAuthCodeLocked(idOrNameOrDomain, rawURL)
	s.mu.RUnlock()
	if err != nil {
		s.recordAudit(AuditEntry{
			Action:  "get_auth_code",
			Outcome: "denied",
			Caller:  caller,
			Target:  nonEmpty(rawURL, idOrNameOrDomain),
			Detail:  err.Error(),
		})
		return AuthCodeResult{}, err
	}

	// Verify rawURL against credential's domain allowlist when both are present.
	if strings.TrimSpace(rawURL) != "" && len(rec.Domains) > 0 {
		if _, matched := DomainMatchesURL(rec.Domains, rawURL); !matched {
			s.recordAudit(AuditEntry{
				Action:         "get_auth_code",
				Outcome:        "denied",
				Caller:         caller,
				CredentialID:   rec.ID,
				CredentialName: rec.Name,
				CredentialKind: rec.Kind,
				Target:         rawURL,
				Detail:         ErrDomainMismatch.Error(),
			})
			return AuthCodeResult{}, ErrDomainMismatch
		}
	}

	res, err := s.computeAuthCodeWithWait(ctx, rec, minRemainingSec)
	if err != nil {
		return AuthCodeResult{}, err
	}

	s.recordAudit(AuditEntry{
		Action:         "get_auth_code",
		Outcome:        "ok",
		Caller:         caller,
		CredentialID:   rec.ID,
		CredentialName: rec.Name,
		CredentialKind: rec.Kind,
		Target:         rawURL,
		Detail:         fmt.Sprintf("expiresIn=%ds", res.ExpiresInSeconds),
	})
	return res, nil
}

// PeekAuthCodeForUI computes the current TOTP code for a credential ID without writing
// an audit entry, avoiding audit ring flooding from 1-second UI countdown ticks.
func (s *Store) PeekAuthCodeForUI(id string) (AuthCodeResult, error) {
	s.mu.RLock()
	rec, ok := s.records[strings.TrimSpace(id)]
	now := s.nowFn()
	s.mu.RUnlock()
	if !ok {
		return AuthCodeResult{}, ErrNotFound
	}
	if rec.Kind != KindAuthCode {
		return AuthCodeResult{}, ErrWrongKind
	}
	code, remaining, err := GenerateTOTP(rec.Seed, rec.Digits, rec.Period, rec.Algorithm, now)
	if err != nil {
		return AuthCodeResult{}, err
	}
	return AuthCodeResult{
		CredentialID:     rec.ID,
		Name:             rec.Name,
		Issuer:           rec.Issuer,
		Account:          rec.Account,
		Code:             code,
		ExpiresInSeconds: remaining,
		Period:           rec.Period,
	}, nil
}

func (s *Store) computeAuthCodeWithWait(ctx context.Context, rec CredentialRecord, minRemainingSec int) (AuthCodeResult, error) {
	now := s.nowFn()
	code, remaining, err := GenerateTOTP(rec.Seed, rec.Digits, rec.Period, rec.Algorithm, now)
	if err != nil {
		return AuthCodeResult{}, err
	}

	if minRemainingSec > 0 && remaining < minRemainingSec {
		waitDur := time.Duration(remaining)*time.Second + 50*time.Millisecond
		if waitDur <= maxTOTPWait {
			timer := time.NewTimer(waitDur)
			select {
			case <-ctx.Done():
				timer.Stop()
				return AuthCodeResult{}, ctx.Err()
			case <-timer.C:
			}
			now = s.nowFn()
			code, remaining, err = GenerateTOTP(rec.Seed, rec.Digits, rec.Period, rec.Algorithm, now)
			if err != nil {
				return AuthCodeResult{}, err
			}
		}
	}

	return AuthCodeResult{
		CredentialID:     rec.ID,
		Name:             rec.Name,
		Issuer:           rec.Issuer,
		Account:          rec.Account,
		Code:             code,
		ExpiresInSeconds: remaining,
		Period:           rec.Period,
	}, nil
}

func (s *Store) resolveAuthCodeLocked(idOrNameOrDomain, rawURL string) (CredentialRecord, error) {
	query := strings.TrimSpace(idOrNameOrDomain)
	if query != "" {
		if rec, ok := s.findLocked(query); ok {
			if rec.Kind != KindAuthCode {
				return CredentialRecord{}, ErrWrongKind
			}
			return rec, nil
		}
		if rec, ok := s.findAuthCodeByDomainLocked(query); ok {
			return rec, nil
		}
		return CredentialRecord{}, ErrNotFound
	}
	if strings.TrimSpace(rawURL) != "" {
		if rec, ok := s.findAuthCodeByDomainLocked(rawURL); ok {
			return rec, nil
		}
		return CredentialRecord{}, ErrNotFound
	}
	return CredentialRecord{}, fmt.Errorf("%w: credential identifier or URL is required", ErrInvalidInput)
}

func (s *Store) findAuthCodeByDomainLocked(rawURL string) (CredentialRecord, bool) {
	var matches []CredentialRecord
	for _, rec := range s.records {
		if rec.Kind != KindAuthCode || len(rec.Domains) == 0 {
			continue
		}
		if _, matched := DomainMatchesURL(rec.Domains, rawURL); matched {
			matches = append(matches, rec)
		}
	}
	if len(matches) == 0 {
		return CredentialRecord{}, false
	}
	sort.Slice(matches, func(i, j int) bool {
		return strings.ToLower(matches[i].Name) < strings.ToLower(matches[j].Name)
	})
	return matches[0], true
}

// GetPasswordForAgent returns a password credential ONLY when rawURL matches the
// credential's allowed domains AND allowAgentRead is explicitly true. Fails closed
// otherwise and always writes an audit entry.
func (s *Store) GetPasswordForAgent(idOrName, rawURL, caller string) (PasswordResult, error) {
	s.mu.RLock()
	rec, ok := s.findLocked(idOrName)
	s.mu.RUnlock()
	if !ok {
		s.recordAudit(AuditEntry{
			Action:  "get_password",
			Outcome: "denied",
			Caller:  caller,
			Target:  rawURL,
			Detail:  ErrNotFound.Error(),
		})
		return PasswordResult{}, ErrNotFound
	}
	if rec.Kind != KindPassword {
		s.recordAudit(AuditEntry{
			Action:         "get_password",
			Outcome:        "denied",
			Caller:         caller,
			CredentialID:   rec.ID,
			CredentialName: rec.Name,
			CredentialKind: rec.Kind,
			Target:         rawURL,
			Detail:         ErrWrongKind.Error(),
		})
		return PasswordResult{}, ErrWrongKind
	}

	host, matched := DomainMatchesURL(rec.Domains, rawURL)
	if !matched {
		s.recordAudit(AuditEntry{
			Action:         "get_password",
			Outcome:        "denied",
			Caller:         caller,
			CredentialID:   rec.ID,
			CredentialName: rec.Name,
			CredentialKind: rec.Kind,
			Target:         nonEmpty(host, rawURL),
			Detail:         ErrDomainMismatch.Error(),
		})
		return PasswordResult{}, fmt.Errorf("%w: %q does not match allowed domains for %q", ErrDomainMismatch, rawURL, rec.Name)
	}

	if !rec.AllowAgentRead {
		s.recordAudit(AuditEntry{
			Action:         "get_password",
			Outcome:        "denied",
			Caller:         caller,
			CredentialID:   rec.ID,
			CredentialName: rec.Name,
			CredentialKind: rec.Kind,
			Target:         host,
			Detail:         ErrAgentReadDenied.Error(),
		})
		return PasswordResult{}, fmt.Errorf("%w: %q", ErrAgentReadDenied, rec.Name)
	}

	s.recordAudit(AuditEntry{
		Action:         "get_password",
		Outcome:        "ok",
		Caller:         caller,
		CredentialID:   rec.ID,
		CredentialName: rec.Name,
		CredentialKind: rec.Kind,
		Target:         host,
	})
	return PasswordResult{
		CredentialID:     rec.ID,
		Name:             rec.Name,
		Host:             host,
		Username:         rec.Username,
		Password:         rec.Password,
		LinkedAuthCodeID: rec.LinkedAuthCodeID,
	}, nil
}

// ResolveLoginForAutofill resolves a KindPassword credential strictly for ApexCode's
// trusted internal browser control plane to perform blind origin-verified DOM autofill.
// Unlike GetPasswordForAgent, this succeeds even when AllowAgentRead is false because
// the password remains inside trusted Go/Engine IPC.
func (s *Store) ResolveLoginForAutofill(idOrNameOrDomain, verifiedOriginURL, caller string) (AutofillLogin, error) {
	origin := strings.TrimSpace(verifiedOriginURL)
	query := strings.TrimSpace(idOrNameOrDomain)
	if origin == "" {
		err := fmt.Errorf("%w: verified origin URL is required", ErrInvalidInput)
		s.recordAudit(AuditEntry{
			Action:  "browser_fill_login",
			Outcome: "denied",
			Caller:  caller,
			Target:  query,
			Detail:  err.Error(),
		})
		return AutofillLogin{}, err
	}

	s.mu.RLock()
	var (
		rec   CredentialRecord
		found bool
		err   error
	)
	if query != "" {
		if candidate, ok := s.findLocked(query); ok {
			if candidate.Kind != KindPassword {
				rec = candidate
				err = ErrWrongKind
			} else {
				rec = candidate
				found = true
			}
		} else if candidate, ok := s.findPasswordByDomainLocked(query); ok {
			rec = candidate
			found = true
		} else {
			err = ErrNotFound
		}
	} else {
		if candidate, ok := s.findPasswordByDomainLocked(origin); ok {
			rec = candidate
			found = true
		} else {
			err = ErrNotFound
		}
	}
	s.mu.RUnlock()

	if err != nil {
		entry := AuditEntry{
			Action:  "browser_fill_login",
			Outcome: "denied",
			Caller:  caller,
			Target:  nonEmpty(origin, query),
			Detail:  err.Error(),
		}
		if errors.Is(err, ErrWrongKind) {
			entry.CredentialID = rec.ID
			entry.CredentialName = rec.Name
			entry.CredentialKind = rec.Kind
		}
		s.recordAudit(entry)
		return AutofillLogin{}, err
	}
	if !found {
		s.recordAudit(AuditEntry{
			Action:  "browser_fill_login",
			Outcome: "denied",
			Caller:  caller,
			Target:  nonEmpty(origin, query),
			Detail:  ErrNotFound.Error(),
		})
		return AutofillLogin{}, ErrNotFound
	}

	matchedDomain, ok := DomainMatchesURL(rec.Domains, origin)
	if !ok {
		s.recordAudit(AuditEntry{
			Action:         "browser_fill_login",
			Outcome:        "denied",
			Caller:         caller,
			CredentialID:   rec.ID,
			CredentialName: rec.Name,
			CredentialKind: rec.Kind,
			Target:         origin,
			Detail:         ErrDomainMismatch.Error(),
		})
		return AutofillLogin{}, ErrDomainMismatch
	}

	var allowedDomains []string
	if len(rec.Domains) > 0 {
		allowedDomains = append([]string(nil), rec.Domains...)
	}

	s.recordAudit(AuditEntry{
		Action:         "browser_fill_login",
		Outcome:        "ok",
		Caller:         caller,
		CredentialID:   rec.ID,
		CredentialName: rec.Name,
		CredentialKind: KindPassword,
		Target:         origin,
		Detail:         "matched=" + matchedDomain,
	})

	return AutofillLogin{
		CredentialID:     rec.ID,
		CredentialName:   rec.Name,
		MatchedDomain:    matchedDomain,
		Username:         rec.Username,
		Password:         rec.Password,
		LinkedAuthCodeID: rec.LinkedAuthCodeID,
		AllowedDomains:   allowedDomains,
	}, nil
}

func (s *Store) findPasswordByDomainLocked(rawURL string) (CredentialRecord, bool) {
	var matches []CredentialRecord
	for _, rec := range s.records {
		if rec.Kind != KindPassword || len(rec.Domains) == 0 {
			continue
		}
		if _, matched := DomainMatchesURL(rec.Domains, rawURL); matched {
			matches = append(matches, rec)
		}
	}
	if len(matches) == 0 {
		return CredentialRecord{}, false
	}
	sort.Slice(matches, func(i, j int) bool {
		return strings.ToLower(matches[i].Name) < strings.ToLower(matches[j].Name)
	})
	return matches[0], true
}

// RecordSecurityAudit records a security audit event (e.g., denied_exfil,
// browser_fill_auth_code) directly into the vault audit log.
func (s *Store) RecordSecurityAudit(action, outcome, caller, credID, credName, target, detail string) {
	action = strings.TrimSpace(action)
	if action == "" {
		action = "browser_security"
	}
	outcome = strings.TrimSpace(outcome)
	if outcome == "" {
		outcome = "denied"
	}
	s.recordAudit(AuditEntry{
		Action:         action,
		Outcome:        outcome,
		Caller:         caller,
		CredentialID:   credID,
		CredentialName: credName,
		Target:         target,
		Detail:         detail,
	})
}

// ResolveForDomain returns non-secret summaries of all password and auth_code credentials
// matching rawURL.
func (s *Store) ResolveForDomain(rawURL string) DomainMatchResult {
	host, ok := extractHost(rawURL)
	res := DomainMatchResult{
		Host:      host,
		Valid:     ok,
		Passwords: []CredentialSummary{},
		AuthCodes: []CredentialSummary{},
	}
	if !ok {
		return res
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, rec := range s.records {
		if len(rec.Domains) == 0 {
			continue
		}
		if _, matched := DomainMatchesURL(rec.Domains, rawURL); !matched {
			continue
		}
		switch rec.Kind {
		case KindPassword:
			res.Passwords = append(res.Passwords, toSummary(rec))
		case KindAuthCode:
			res.AuthCodes = append(res.AuthCodes, toSummary(rec))
		}
	}
	sort.Slice(res.Passwords, func(i, j int) bool {
		return strings.ToLower(res.Passwords[i].Name) < strings.ToLower(res.Passwords[j].Name)
	})
	sort.Slice(res.AuthCodes, func(i, j int) bool {
		return strings.ToLower(res.AuthCodes[i].Name) < strings.ToLower(res.AuthCodes[j].Name)
	})
	return res
}

// ShellEnvForWorkspace returns sorted "ENV_VAR=value" entries for all secret credentials
// with AutoInjectShell == true matching "global" or workspaceID. Workspace-scoped entries
// take precedence over global entries with the same EnvVar.
func (s *Store) ShellEnvForWorkspace(workspaceID string) []string {
	ws := strings.TrimSpace(workspaceID)
	s.mu.RLock()
	defer s.mu.RUnlock()

	env := make(map[string]string)
	// First apply global entries.
	for _, rec := range s.records {
		if rec.Kind != KindSecret || !rec.AutoInjectShell || rec.Scope != "global" || rec.EnvVar == "" {
			continue
		}
		env[rec.EnvVar] = rec.Value
	}
	// Workspace-scoped entries override global entries with the same EnvVar.
	if ws != "" && ws != "global" {
		for _, rec := range s.records {
			if rec.Kind != KindSecret || !rec.AutoInjectShell || rec.Scope != ws || rec.EnvVar == "" {
				continue
			}
			env[rec.EnvVar] = rec.Value
		}
	}

	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}

// ListAudit returns up to limit audit entries (newest first).
// If limit <= 0, all retained entries (up to 500) are returned.
func (s *Store) ListAudit(limit int) []AuditEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	n := len(s.audit)
	if n == 0 {
		return []AuditEntry{}
	}
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]AuditEntry, limit)
	for i := 0; i < limit; i++ {
		e := s.audit[n-1-i]
		if len(e.CredentialIDs) > 0 {
			e.CredentialIDs = append([]string(nil), e.CredentialIDs...)
		}
		out[i] = e
	}
	return out
}

func (s *Store) findLocked(idOrName string) (CredentialRecord, bool) {
	q := strings.TrimSpace(idOrName)
	if q == "" {
		return CredentialRecord{}, false
	}
	if rec, ok := s.records[q]; ok {
		return rec, true
	}
	for _, rec := range s.records {
		if strings.EqualFold(rec.Name, q) {
			return rec, true
		}
	}
	return CredentialRecord{}, false
}

func (s *Store) resolveSecretsForWorkspace(refs []string, workspaceID string) ([]CredentialRecord, error) {
	ws := strings.TrimSpace(workspaceID)
	s.mu.RLock()
	defer s.mu.RUnlock()

	seen := make(map[string]struct{}, len(refs))
	out := make([]CredentialRecord, 0, len(refs))
	for _, ref := range refs {
		rec, ok := s.findLocked(ref)
		if !ok {
			return nil, fmt.Errorf("%w: %q", ErrNotFound, strings.TrimSpace(ref))
		}
		if rec.Kind != KindSecret {
			return nil, fmt.Errorf("%w: %q is %s, expected secret", ErrWrongKind, rec.Name, rec.Kind)
		}
		if rec.Scope != "global" && rec.Scope != ws {
			return nil, fmt.Errorf("%w: %q is scoped to %q", ErrScopeDenied, rec.Name, rec.Scope)
		}
		if _, dup := seen[rec.ID]; dup {
			continue
		}
		seen[rec.ID] = struct{}{}
		out = append(out, rec)
	}
	return out, nil
}

func nonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func validateUsername(raw string, strictSSH bool) (string, error) {
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("%w: username must not contain control characters", ErrInvalidInput)
		}
	}
	username := strings.TrimSpace(raw)
	if !strictSSH || username == "" {
		return username, nil
	}
	if strings.HasPrefix(username, "-") {
		return "", fmt.Errorf("%w: SSH username must not start with '-'", ErrInvalidInput)
	}
	for _, r := range username {
		if unicode.IsSpace(r) {
			return "", fmt.Errorf("%w: SSH username must not contain whitespace", ErrInvalidInput)
		}
	}
	return username, nil
}
