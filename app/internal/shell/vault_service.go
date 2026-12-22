package shell

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"apex/app/internal/acp"
	"apex/app/internal/vault"
	"apex/app/internal/vaultmcp"
	"apex/internal/sandbox"
)

// Event names emitted by VaultManager / VaultService.
const (
	// EventVaultChanged broadcasts updated vault.VaultStatus (counts only, zero secrets) after credential mutations.
	EventVaultChanged = "vault:changed"
	// EventVaultConfigChanged broadcasts updated VaultMCPStatus (with externalToken redacted) after MCP config changes.
	EventVaultConfigChanged = "vault:config-changed"
	// EventVaultRequestsChanged broadcasts the ordered slice of pending vaultmcp.VaultEntryRequest items (zero secrets).
	EventVaultRequestsChanged = "vault:requests-changed"
)

const (
	vaultMCPConfigFileName     = "vault_mcp.json"
	vaultMCPFileVersion        = 1
	maxVaultMCPFileSize        = 64 << 10
	minVaultExternalPort       = 1024
	maxVaultExternalPort       = 65535
	defaultVaultRequestTimeout = 5 * time.Minute
	maxPendingVaultRequests    = 64
)

// VaultMCPConfig is the user-configurable toggle set persisted in <stateDir>/vault_mcp.json.
type VaultMCPConfig struct {
	InternalEnabled        bool `json:"internalEnabled"`
	ExternalEnabled        bool `json:"externalEnabled"`
	ExternalPort           int  `json:"externalPort"`
	BrowserInternalEnabled bool `json:"browserInternalEnabled"`
	BrowserExternalEnabled bool `json:"browserExternalEnabled"`
}

// DefaultVaultMCPConfig returns the safe default MCP configuration (internal on, external off).
func DefaultVaultMCPConfig() VaultMCPConfig {
	return VaultMCPConfig{
		InternalEnabled:        true,
		ExternalEnabled:        false,
		ExternalPort:           vaultmcp.DefaultExternalPort,
		BrowserInternalEnabled: false,
		BrowserExternalEnabled: false,
	}
}

// VaultMCPStatus is the live status snapshot returned to Settings and VaultPane.
// ExternalToken is included on direct RPC responses (GetVaultMCPStatus, UpdateVaultMCPConfig, RotateExternalToken)
// for copyable local client configs, but stripped from EventVaultConfigChanged broadcasts and never logged.
type VaultMCPStatus struct {
	InternalEnabled        bool   `json:"internalEnabled"`
	InternalURL            string `json:"internalUrl,omitempty"`
	ExternalEnabled        bool   `json:"externalEnabled"`
	ExternalPort           int    `json:"externalPort"`
	ExternalURL            string `json:"externalUrl,omitempty"`
	ExternalToken          string `json:"externalToken,omitempty"`
	ExternalRunning        bool   `json:"externalRunning"`
	ExternalError          string `json:"externalError,omitempty"`
	BrowserInternalEnabled bool   `json:"browserInternalEnabled"`
	BrowserExternalEnabled bool   `json:"browserExternalEnabled"`
}

type vaultMCPFile struct {
	Version       int            `json:"version"`
	Config        VaultMCPConfig `json:"config"`
	ExternalToken string         `json:"externalToken,omitempty"`
}

func normalizeVaultMCPConfig(in VaultMCPConfig) (VaultMCPConfig, error) {
	out := in
	if out.ExternalPort == 0 {
		out.ExternalPort = vaultmcp.DefaultExternalPort
	}
	if out.ExternalPort < minVaultExternalPort || out.ExternalPort > maxVaultExternalPort {
		return VaultMCPConfig{}, fmt.Errorf("external MCP port %d out of range (%d-%d)", out.ExternalPort, minVaultExternalPort, maxVaultExternalPort)
	}
	return out, nil
}

// ResolveVaultRequestInput carries the user's decision on a pending vault entry request.
// Credential contains the form fields entered directly in the local masked UI prompt.
type ResolveVaultRequestInput struct {
	RequestID  string                 `json:"requestId"`
	Approved   bool                   `json:"approved"`
	Reason     string                 `json:"reason,omitempty"`
	Credential *vault.CredentialInput `json:"credential,omitempty"`
}

// ResolveVaultRequestResult summarizes the resolution of a pending vault entry request (zero secrets).
type ResolveVaultRequestResult struct {
	RequestID  string                   `json:"requestId"`
	Approved   bool                     `json:"approved"`
	Reason     string                   `json:"reason,omitempty"`
	Credential *vault.CredentialSummary `json:"credential,omitempty"`
}

type pendingVaultReq struct {
	req       vaultmcp.VaultEntryRequest
	ch        chan vaultmcp.VaultEntryRequestResult
	cancelCh  chan struct{}
	resolving bool
	closed    bool
}

func (p *pendingVaultReq) cancelLocked() {
	if p != nil && !p.closed {
		p.closed = true
		close(p.cancelCh)
	}
}

// VaultManager owns ApexCode's encrypted vault.Store, the dual-mode vaultmcp.Server, and persisted vault_mcp.json.
type VaultManager struct {
	stateDir string
	store    *vault.Store
	server   *vaultmcp.Server

	writeMu sync.Mutex
	mu      sync.RWMutex
	emitter Emitter
	cfg     VaultMCPConfig
	extTok  string
	extErr  string
	closed  bool

	pendingMu      sync.Mutex
	pendingReqs    map[string]*pendingVaultReq
	requestTimeout time.Duration

	workspaceResolver      func(threadID string) string
	workspaceRootsResolver func() []vault.DotEnvScanRoot
	runPolicy              func(threadID, cwd string) (bool, *sandbox.Policy, string)
}

// NewVaultManager opens the encrypted vault store using the OS keychain provider isolated by build channel
// ("active" vs "canary"), loads <stateDir>/vault_mcp.json, and starts configured MCP listeners.
func NewVaultManager(stateDir string, emitter Emitter) (*VaultManager, error) {
	dir := strings.TrimSpace(stateDir)
	store, err := vault.NewStore(dir, vault.DefaultKeyProviderForChannel(dir, ChannelName()))
	if err != nil {
		return nil, err
	}
	return NewVaultManagerWithStore(dir, store, emitter)
}

// NewVaultManagerWithStore constructs a VaultManager backed by an existing *vault.Store (useful for tests).
func NewVaultManagerWithStore(stateDir string, store *vault.Store, emitter Emitter) (*VaultManager, error) {
	if store == nil {
		return nil, errors.New("shell: nil vault store")
	}
	m := &VaultManager{
		stateDir:       strings.TrimSpace(stateDir),
		store:          store,
		emitter:        emitter,
		cfg:            DefaultVaultMCPConfig(),
		pendingReqs:    make(map[string]*pendingVaultReq),
		requestTimeout: defaultVaultRequestTimeout,
	}
	m.loadConfigLocked()

	srv, err := vaultmcp.Start(store, vaultmcp.Options{
		InternalEnabled:    m.cfg.InternalEnabled,
		WorkspaceResolver:  m.resolveWorkspace,
		RunPolicy:          m.evaluateRunPolicy,
		RequestEntryBroker: m.RequestVaultEntry,
	})
	if err != nil {
		return nil, err
	}
	m.server = srv

	if m.cfg.ExternalEnabled {
		if !vaultmcp.IsValidToken(m.extTok) {
			tok, genErr := vaultmcp.GenerateToken()
			if genErr != nil {
				m.extErr = genErr.Error()
			} else {
				m.extTok = tok
				if persistErr := m.persistConfigLocked(); persistErr != nil {
					log.Printf("apexcode: failed to persist vault_mcp.json: %v", persistErr)
				}
			}
		}
		if vaultmcp.IsValidToken(m.extTok) {
			if _, startErr := m.server.StartExternal(m.cfg.ExternalPort, m.extTok); startErr != nil {
				m.extErr = startErr.Error()
				log.Printf("apexcode: failed to start external vault MCP on 127.0.0.1:%d: %v", m.cfg.ExternalPort, startErr)
			}
		}
	}
	return m, nil
}

// Store returns the underlying encrypted *vault.Store (nil-safe).
func (m *VaultManager) Store() *vault.Store {
	if m == nil {
		return nil
	}
	return m.store
}

// SetEmitter replaces the event emitter used for EventVaultChanged and EventVaultConfigChanged.
func (m *VaultManager) SetEmitter(emitter Emitter) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.emitter = emitter
	m.mu.Unlock()
}

// SetWorkspaceResolver sets a callback mapping an internal ACP threadID to its workspaceID for secret scoping.
func (m *VaultManager) SetWorkspaceResolver(fn func(threadID string) string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.workspaceResolver = fn
	m.mu.Unlock()
}

// SetWorkspaceRootsResolver sets a callback returning registered workspace roots for automatic .env discovery.
func (m *VaultManager) SetWorkspaceRootsResolver(fn func() []vault.DotEnvScanRoot) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.workspaceRootsResolver = fn
	m.mu.Unlock()
}

func (m *VaultManager) resolveWorkspace(threadID string) string {
	m.mu.RLock()
	fn := m.workspaceResolver
	m.mu.RUnlock()
	if fn == nil {
		return ""
	}
	return fn(threadID)
}

// SetRunPolicy installs a callback that gates vault_run for internal ACP threads
// (e.g. denying non-local guest threads and enforcing workspace sandboxing on local sandboxed threads).
func (m *VaultManager) SetRunPolicy(fn func(threadID, cwd string) (bool, *sandbox.Policy, string)) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.runPolicy = fn
	m.mu.Unlock()
}

func (m *VaultManager) evaluateRunPolicy(threadID, cwd string) (bool, *sandbox.Policy, string) {
	m.mu.RLock()
	fn := m.runPolicy
	m.mu.RUnlock()
	if fn == nil {
		return true, nil, ""
	}
	return fn(threadID, cwd)
}

func (m *VaultManager) configPath() string {
	if m.stateDir == "" {
		return ""
	}
	return filepath.Join(m.stateDir, vaultMCPConfigFileName)
}

func (m *VaultManager) loadConfigLocked() {
	path := m.configPath()
	if path == "" {
		return
	}
	f, err := readVersionedJSON[vaultMCPFile](path, maxVaultMCPFileSize, func(v vaultMCPFile) int { return v.Version })
	switch {
	case errors.Is(err, os.ErrNotExist):
		return
	case err != nil:
		// Never log file contents or tokens.
		log.Printf("apexcode: ignoring corrupt vault MCP config %s: %v", path, err)
		return
	}
	cfg, normErr := normalizeVaultMCPConfig(f.Config)
	if normErr != nil {
		log.Printf("apexcode: invalid port in vault MCP config %s, using defaults: %v", path, normErr)
		cfg = DefaultVaultMCPConfig()
		cfg.InternalEnabled = f.Config.InternalEnabled
		cfg.BrowserInternalEnabled = f.Config.BrowserInternalEnabled
		cfg.BrowserExternalEnabled = f.Config.BrowserExternalEnabled
	}
	m.cfg = cfg
	if tok := strings.TrimSpace(f.ExternalToken); vaultmcp.IsValidToken(tok) {
		m.extTok = tok
	}
}

func (m *VaultManager) persistConfigLocked() error {
	path := m.configPath()
	if path == "" {
		return nil
	}
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	return writeAtomicJSON(path, vaultMCPFile{
		Version:       vaultMCPFileVersion,
		Config:        m.cfg,
		ExternalToken: m.extTok,
	})
}

func (m *VaultManager) emit(event string, payload any) {
	m.mu.RLock()
	em := m.emitter
	m.mu.RUnlock()
	if em != nil {
		em.Emit(event, payload)
	}
}

func (m *VaultManager) statusLocked(includeToken bool) VaultMCPStatus {
	st := VaultMCPStatus{
		InternalEnabled:        m.cfg.InternalEnabled,
		ExternalEnabled:        m.cfg.ExternalEnabled,
		ExternalPort:           m.cfg.ExternalPort,
		ExternalError:          m.extErr,
		BrowserInternalEnabled: m.cfg.BrowserInternalEnabled,
		BrowserExternalEnabled: m.cfg.BrowserExternalEnabled,
	}
	if includeToken {
		st.ExternalToken = m.extTok
	}
	if m.server != nil {
		st.InternalURL = m.server.InternalURL()
		st.ExternalRunning = m.server.ExternalRunning()
		st.ExternalURL = m.server.ExternalURL()
	}
	return st
}

// ListCredentials returns non-secret metadata for credentials, optionally filtered by kind.
func (m *VaultManager) ListCredentials(kind string) []vault.CredentialSummary {
	if m == nil || m.store == nil {
		return []vault.CredentialSummary{}
	}
	items := m.store.List(vault.ListFilter{Kind: vault.CredentialKind(strings.TrimSpace(kind))})
	if items == nil {
		return []vault.CredentialSummary{}
	}
	return items
}

// RevealCredential returns full credential details including secret material for the local Wails UI ONLY.
func (m *VaultManager) RevealCredential(id string) (vault.CredentialDetail, error) {
	if m == nil || m.store == nil {
		return vault.CredentialDetail{}, errors.New("vault is unavailable")
	}
	return m.store.RevealForUI(strings.TrimSpace(id))
}

// SaveCredential creates or updates a credential and broadcasts EventVaultChanged.
func (m *VaultManager) SaveCredential(in vault.CredentialInput) (vault.CredentialSummary, error) {
	if m == nil || m.store == nil {
		return vault.CredentialSummary{}, errors.New("vault is unavailable")
	}
	summary, err := m.store.Upsert(in)
	if err != nil {
		return vault.CredentialSummary{}, err
	}
	m.emit(EventVaultChanged, m.store.Status())
	return summary, nil
}

// DeleteCredential deletes a credential by id and broadcasts EventVaultChanged.
func (m *VaultManager) DeleteCredential(id string) error {
	if m == nil || m.store == nil {
		return errors.New("vault is unavailable")
	}
	if err := m.store.Delete(strings.TrimSpace(id)); err != nil {
		return err
	}
	m.emit(EventVaultChanged, m.store.Status())
	return nil
}

// ParseOTPAuthURI parses an otpauth://totp/... URI for quick-import in the Vault UI.
func (m *VaultManager) ParseOTPAuthURI(uri string) (vault.OTPAuthParams, error) {
	return vault.ParseOTPAuthURI(strings.TrimSpace(uri))
}

// PreviewBrowserImport parses a browser password CSV export and returns safe metadata-only preview rows.
func (m *VaultManager) PreviewBrowserImport(csvText string) (vault.BrowserImportPreview, error) {
	if m == nil || m.store == nil {
		return vault.BrowserImportPreview{}, errors.New("vault is unavailable")
	}
	return vault.PreviewBrowserPasswordCSV(m.store.List(vault.ListFilter{}), csvText)
}

// ImportBrowserPasswords imports browser password CSV entries into the encrypted Vault and emits EventVaultChanged.
func (m *VaultManager) ImportBrowserPasswords(req vault.BrowserImportRequest) (vault.BrowserImportResult, error) {
	if m == nil || m.store == nil {
		return vault.BrowserImportResult{}, errors.New("vault is unavailable")
	}
	res, err := vault.ImportBrowserPasswordCSV(m.store, req)
	if err != nil {
		return vault.BrowserImportResult{}, err
	}
	if res.Imported > 0 || res.Updated > 0 || res.AuthCodesImported > 0 {
		m.emit(EventVaultChanged, m.store.Status())
	}
	return res, nil
}

// DetectBrowsers detects installed primary web browsers and their official password export workflows.
func (m *VaultManager) DetectBrowsers() []vault.DetectedBrowser {
	list := vault.DetectInstalledBrowsers()
	if list == nil {
		return []vault.DetectedBrowser{}
	}
	return list
}

// ScanBrowserExports scans standard export folders (Downloads, Desktop) for valid browser password CSV exports.
func (m *VaultManager) ScanBrowserExports() []vault.DiscoveredBrowserCSV {
	var existing []vault.CredentialSummary
	if m != nil && m.store != nil {
		existing = m.store.List(vault.ListFilter{})
	}
	found := vault.ScanBrowserExportCSVs(existing)
	if found == nil {
		return []vault.DiscoveredBrowserCSV{}
	}
	return found
}

// LaunchBrowserExport opens a detected browser directly to its official password export UI.
func (m *VaultManager) LaunchBrowserExport(browserID string) (vault.LaunchBrowserExportResult, error) {
	return vault.LaunchBrowserExport(browserID)
}

// PreviewBrowserImportFile reads a local browser export CSV on disk and returns metadata-only preview rows.
func (m *VaultManager) PreviewBrowserImportFile(filePath string) (vault.BrowserImportPreview, error) {
	if m == nil || m.store == nil {
		return vault.BrowserImportPreview{}, errors.New("vault is unavailable")
	}
	return vault.PreviewBrowserPasswordCSVFile(m.store.List(vault.ListFilter{}), filePath)
}

// ImportBrowserPasswordFile imports a local browser export CSV directly on disk into the encrypted Vault.
func (m *VaultManager) ImportBrowserPasswordFile(req vault.BrowserFileImportRequest) (vault.BrowserImportResult, error) {
	if m == nil || m.store == nil {
		return vault.BrowserImportResult{}, errors.New("vault is unavailable")
	}
	res, err := vault.ImportBrowserPasswordCSVFile(m.store, req)
	if err != nil {
		return vault.BrowserImportResult{}, err
	}
	if res.Imported > 0 || res.Updated > 0 || res.AuthCodesImported > 0 {
		m.emit(EventVaultChanged, m.store.Status())
	}
	return res, nil
}

// ScanDotEnvFiles discovers .env files across registered workspaces (plus optional extraDirs).
func (m *VaultManager) ScanDotEnvFiles(extraDirs []string) []vault.DiscoveredDotEnvFile {
	var existing []vault.CredentialSummary
	var roots []vault.DotEnvScanRoot
	if m != nil {
		if m.store != nil {
			existing = m.store.List(vault.ListFilter{})
		}
		m.mu.RLock()
		resolver := m.workspaceRootsResolver
		m.mu.RUnlock()
		if resolver != nil {
			roots = append(roots, resolver()...)
		}
	}
	for _, rawDir := range extraDirs {
		if trimmed := strings.TrimSpace(rawDir); trimmed != "" {
			roots = append(roots, vault.DotEnvScanRoot{
				WorkspaceName: filepath.Base(trimmed),
				RootPath:      trimmed,
			})
		}
	}
	found := vault.ScanDotEnvFiles(existing, roots)
	if found == nil {
		return []vault.DiscoveredDotEnvFile{}
	}
	return found
}

// PreviewDotEnv parses pasted/uploaded .env text and returns a safe metadata-only preview (zero secrets).
func (m *VaultManager) PreviewDotEnv(envText, filenameHint string) (vault.DotEnvImportPreview, error) {
	if m == nil || m.store == nil {
		return vault.DotEnvImportPreview{}, errors.New("vault is unavailable")
	}
	return vault.PreviewDotEnvText(m.store.List(vault.ListFilter{}), envText, filenameHint)
}

// PreviewDotEnvFile reads a local .env file on disk and returns a safe metadata-only preview (zero secrets).
func (m *VaultManager) PreviewDotEnvFile(filePath string) (vault.DotEnvImportPreview, error) {
	if m == nil || m.store == nil {
		return vault.DotEnvImportPreview{}, errors.New("vault is unavailable")
	}
	return vault.PreviewDotEnvFile(m.store.List(vault.ListFilter{}), filePath)
}

// ImportDotEnv imports selected .env secrets into the encrypted Vault and emits EventVaultChanged.
func (m *VaultManager) ImportDotEnv(req vault.DotEnvImportRequest) (vault.DotEnvImportResult, error) {
	if m == nil || m.store == nil {
		return vault.DotEnvImportResult{}, errors.New("vault is unavailable")
	}
	res, err := vault.ImportDotEnv(m.store, req)
	if err != nil {
		return vault.DotEnvImportResult{}, err
	}
	if res.Imported > 0 || res.Updated > 0 {
		m.emit(EventVaultChanged, m.store.Status())
	}
	return res, nil
}

func (m *VaultManager) listPendingRequestsLocked() []vaultmcp.VaultEntryRequest {
	out := make([]vaultmcp.VaultEntryRequest, 0, len(m.pendingReqs))
	for _, p := range m.pendingReqs {
		cp := p.req
		if len(cp.Domains) > 0 {
			cp.Domains = append([]string(nil), cp.Domains...)
		}
		if len(cp.AllowedHosts) > 0 {
			cp.AllowedHosts = append([]string(nil), cp.AllowedHosts...)
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ListPendingRequests returns all currently pending agent vault entry requests (oldest first, zero secrets).
func (m *VaultManager) ListPendingRequests() []vaultmcp.VaultEntryRequest {
	if m == nil {
		return []vaultmcp.VaultEntryRequest{}
	}
	m.pendingMu.Lock()
	defer m.pendingMu.Unlock()
	return m.listPendingRequestsLocked()
}

// RequestVaultEntry registers a pending agent credential request, broadcasts EventVaultRequestsChanged,
// and blocks until the user resolves it via ResolvePendingRequest, ctx cancels, timeout expires, or Shutdown runs.
func (m *VaultManager) RequestVaultEntry(ctx context.Context, req vaultmcp.VaultEntryRequest) (vaultmcp.VaultEntryRequestResult, error) {
	if m == nil || m.store == nil {
		return vaultmcp.VaultEntryRequestResult{}, errors.New("vault is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	m.mu.RLock()
	isClosed := m.closed
	m.mu.RUnlock()
	if isClosed {
		return vaultmcp.VaultEntryRequestResult{}, vaultmcp.ErrServerClosed
	}

	if strings.TrimSpace(req.ID) == "" {
		req.ID = fmt.Sprintf("vreq_%d", time.Now().UnixNano())
	}
	if req.CreatedAt.IsZero() {
		req.CreatedAt = time.Now().UTC()
	}

	pending := &pendingVaultReq{
		req:      req,
		ch:       make(chan vaultmcp.VaultEntryRequestResult, 1),
		cancelCh: make(chan struct{}),
	}

	m.pendingMu.Lock()
	m.mu.RLock()
	isClosed = m.closed
	m.mu.RUnlock()
	if isClosed {
		m.pendingMu.Unlock()
		return vaultmcp.VaultEntryRequestResult{}, vaultmcp.ErrServerClosed
	}
	if len(m.pendingReqs) >= maxPendingVaultRequests {
		m.pendingMu.Unlock()
		return vaultmcp.VaultEntryRequestResult{}, errors.New("too many pending vault entry requests")
	}
	m.pendingReqs[req.ID] = pending
	timeout := m.requestTimeout
	if timeout <= 0 {
		timeout = defaultVaultRequestTimeout
	}
	snapshot := m.listPendingRequestsLocked()
	m.pendingMu.Unlock()

	m.emit(EventVaultRequestsChanged, snapshot)

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	removeIfPending := func() {
		m.pendingMu.Lock()
		cur, exists := m.pendingReqs[req.ID]
		var next []vaultmcp.VaultEntryRequest
		if exists && cur == pending {
			delete(m.pendingReqs, req.ID)
			next = m.listPendingRequestsLocked()
		}
		m.pendingMu.Unlock()
		if next != nil {
			m.emit(EventVaultRequestsChanged, next)
		}
	}

	select {
	case res := <-pending.ch:
		return res, nil
	case <-pending.cancelCh:
		return vaultmcp.VaultEntryRequestResult{}, vaultmcp.ErrServerClosed
	case <-ctx.Done():
		removeIfPending()
		return vaultmcp.VaultEntryRequestResult{}, ctx.Err()
	case <-timer.C:
		removeIfPending()
		return vaultmcp.VaultEntryRequestResult{}, context.DeadlineExceeded
	}
}

// ResolvePendingRequest approves or denies a pending vault entry request from the local masked UI.
// On approval, the credential is encrypted and saved into vault.Store before unblocking the waiting
// MCP tool call with non-secret metadata only.
func (m *VaultManager) ResolvePendingRequest(in ResolveVaultRequestInput) (ResolveVaultRequestResult, error) {
	if m == nil || m.store == nil {
		return ResolveVaultRequestResult{}, errors.New("vault is unavailable")
	}
	reqID := strings.TrimSpace(in.RequestID)
	if reqID == "" {
		return ResolveVaultRequestResult{}, errors.New("requestId is required")
	}

	m.pendingMu.Lock()
	pending, ok := m.pendingReqs[reqID]
	if !ok {
		m.pendingMu.Unlock()
		return ResolveVaultRequestResult{}, errors.New("pending vault request not found or already resolved")
	}
	if pending.resolving {
		m.pendingMu.Unlock()
		return ResolveVaultRequestResult{}, errors.New("vault request is already being resolved")
	}
	pending.resolving = true
	origReq := pending.req
	m.pendingMu.Unlock()

	resetResolving := func() {
		m.pendingMu.Lock()
		if cur, exists := m.pendingReqs[reqID]; exists && cur == pending {
			pending.resolving = false
		}
		m.pendingMu.Unlock()
	}

	reason := strings.TrimSpace(in.Reason)

	if !in.Approved {
		if reason == "" {
			reason = "user denied vault entry request"
		}
		m.pendingMu.Lock()
		var snapshot []vaultmcp.VaultEntryRequest
		if cur, exists := m.pendingReqs[reqID]; exists && cur == pending {
			delete(m.pendingReqs, reqID)
			snapshot = m.listPendingRequestsLocked()
		}
		m.pendingMu.Unlock()

		select {
		case pending.ch <- vaultmcp.VaultEntryRequestResult{Approved: false, Reason: reason}:
		default:
		}
		m.store.RecordSecurityAudit("request_entry", "denied", origReq.Caller, "", origReq.Name, origReq.ThreadID, reason)
		if snapshot != nil {
			m.emit(EventVaultRequestsChanged, snapshot)
		}
		return ResolveVaultRequestResult{
			RequestID: reqID,
			Approved:  false,
			Reason:    reason,
		}, nil
	}

	if in.Credential == nil {
		resetResolving()
		return ResolveVaultRequestResult{}, errors.New("credential input is required when approving a vault request")
	}

	credIn := *in.Credential
	if credIn.Kind == "" {
		credIn.Kind = origReq.Kind
	}
	if strings.TrimSpace(credIn.Name) == "" {
		credIn.Name = origReq.Name
	}
	if strings.TrimSpace(credIn.Scope) == "" {
		credIn.Scope = origReq.Scope
	}
	switch credIn.Kind {
	case vault.KindSecret:
		if strings.TrimSpace(credIn.EnvVar) == "" {
			credIn.EnvVar = origReq.EnvVar
		}
	case vault.KindPassword:
		if len(credIn.Domains) == 0 && len(origReq.Domains) > 0 {
			credIn.Domains = append([]string(nil), origReq.Domains...)
		}
		if strings.TrimSpace(credIn.Username) == "" {
			credIn.Username = origReq.Username
		}
	case vault.KindAuthCode:
		if len(credIn.Domains) == 0 && len(origReq.Domains) > 0 {
			credIn.Domains = append([]string(nil), origReq.Domains...)
		}
		if strings.TrimSpace(credIn.Issuer) == "" {
			credIn.Issuer = origReq.Issuer
		}
		if strings.TrimSpace(credIn.Account) == "" {
			credIn.Account = origReq.Account
		}
	case vault.KindSSHKey:
		if strings.TrimSpace(credIn.Username) == "" {
			credIn.Username = origReq.Username
		}
		if len(credIn.AllowedHosts) == 0 && len(origReq.AllowedHosts) > 0 {
			credIn.AllowedHosts = append([]string(nil), origReq.AllowedHosts...)
		}
	}

	summary, err := m.store.Upsert(credIn)
	if err != nil {
		resetResolving()
		return ResolveVaultRequestResult{}, err
	}

	m.pendingMu.Lock()
	var snapshot []vaultmcp.VaultEntryRequest
	if cur, exists := m.pendingReqs[reqID]; exists && cur == pending {
		delete(m.pendingReqs, reqID)
		snapshot = m.listPendingRequestsLocked()
	}
	m.pendingMu.Unlock()

	summaryCopy := summary
	select {
	case pending.ch <- vaultmcp.VaultEntryRequestResult{
		Approved:   true,
		Reason:     reason,
		Credential: &summaryCopy,
	}:
	default:
	}

	m.store.RecordSecurityAudit("request_entry", "ok", origReq.Caller, summary.ID, summary.Name, origReq.ThreadID, "approved")
	m.emit(EventVaultChanged, m.store.Status())
	if snapshot != nil {
		m.emit(EventVaultRequestsChanged, snapshot)
	}

	return ResolveVaultRequestResult{
		RequestID:  reqID,
		Approved:   true,
		Reason:     reason,
		Credential: &summaryCopy,
	}, nil
}

// GetLiveAuthCode computes the current ticking TOTP code for an auth_code credential without spamming the agent audit log.
func (m *VaultManager) GetLiveAuthCode(id string) (vault.AuthCodeResult, error) {
	if m == nil || m.store == nil {
		return vault.AuthCodeResult{}, errors.New("vault is unavailable")
	}
	return m.store.PeekAuthCodeForUI(strings.TrimSpace(id))
}

// ListAudit returns up to limit recent vault audit entries (newest first).
func (m *VaultManager) ListAudit(limit int) []vault.AuditEntry {
	if m == nil || m.store == nil {
		return []vault.AuditEntry{}
	}
	entries := m.store.ListAudit(limit)
	if entries == nil {
		return []vault.AuditEntry{}
	}
	return entries
}

// GetVaultStatus returns vault initialization state, storage backend, and credential counts.
func (m *VaultManager) GetVaultStatus() vault.VaultStatus {
	if m == nil || m.store == nil {
		return vault.VaultStatus{}
	}
	return m.store.Status()
}

// GetVaultMCPStatus returns the live internal/external MCP status including the local ExternalToken for Settings UI.
func (m *VaultManager) GetVaultMCPStatus() VaultMCPStatus {
	if m == nil {
		return VaultMCPStatus{}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.statusLocked(true)
}

// UpdateVaultMCPConfig validates and persists cfg, immediately starting/stopping internal and external MCP listeners.
func (m *VaultManager) UpdateVaultMCPConfig(cfg VaultMCPConfig) (VaultMCPStatus, error) {
	if m == nil || m.server == nil {
		return VaultMCPStatus{}, errors.New("vault is unavailable")
	}
	clean, err := normalizeVaultMCPConfig(cfg)
	if err != nil {
		return VaultMCPStatus{}, err
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return VaultMCPStatus{}, vaultmcp.ErrServerClosed
	}

	if clean.ExternalEnabled && !vaultmcp.IsValidToken(m.extTok) {
		tok, genErr := vaultmcp.GenerateToken()
		if genErr != nil {
			m.mu.Unlock()
			return VaultMCPStatus{}, genErr
		}
		m.extTok = tok
	}

	var opErrs []error
	if inErr := m.server.SetInternalEnabled(clean.InternalEnabled); inErr != nil {
		opErrs = append(opErrs, inErr)
	}

	if clean.ExternalEnabled {
		if _, extErr := m.server.StartExternal(clean.ExternalPort, m.extTok); extErr != nil {
			m.extErr = extErr.Error()
			opErrs = append(opErrs, extErr)
		} else {
			m.extErr = ""
		}
	} else {
		m.extErr = ""
		if stopErr := m.server.StopExternal(); stopErr != nil {
			opErrs = append(opErrs, stopErr)
		}
	}

	m.cfg = clean
	if persistErr := m.persistConfigLocked(); persistErr != nil {
		opErrs = append(opErrs, persistErr)
	}
	fullStatus := m.statusLocked(true)
	broadcastStatus := m.statusLocked(false)
	m.mu.Unlock()

	m.emit(EventVaultConfigChanged, broadcastStatus)
	return fullStatus, errors.Join(opErrs...)
}

// RotateExternalToken generates a new 256-bit bearer token for external MCP, persists vault_mcp.json (0600),
// and atomically swaps the token on the running external listener (immediately invalidating the old token).
func (m *VaultManager) RotateExternalToken() (VaultMCPStatus, error) {
	if m == nil || m.server == nil {
		return VaultMCPStatus{}, errors.New("vault is unavailable")
	}
	newTok, err := vaultmcp.GenerateToken()
	if err != nil {
		return VaultMCPStatus{}, err
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return VaultMCPStatus{}, vaultmcp.ErrServerClosed
	}
	m.extTok = newTok
	if m.server.ExternalRunning() {
		if setErr := m.server.SetExternalToken(newTok); setErr != nil {
			m.mu.Unlock()
			return VaultMCPStatus{}, setErr
		}
	}
	if err := m.persistConfigLocked(); err != nil {
		m.mu.Unlock()
		return VaultMCPStatus{}, err
	}
	fullStatus := m.statusLocked(true)
	broadcastStatus := m.statusLocked(false)
	m.mu.Unlock()

	m.emit(EventVaultConfigChanged, broadcastStatus)
	return fullStatus, nil
}

// MCPServerForThread issues a per-thread Streamable HTTP MCP descriptor for apexcode-vault when internal MCP is enabled.
func (m *VaultManager) MCPServerForThread(threadID string) (acp.McpServer, bool) {
	if m == nil {
		return acp.McpServer{}, false
	}
	m.mu.RLock()
	enabled := m.cfg.InternalEnabled && !m.closed
	srv := m.server
	m.mu.RUnlock()
	if !enabled || srv == nil {
		return acp.McpServer{}, false
	}
	url, tok, err := srv.IssueThreadToken(threadID)
	if err != nil {
		return acp.McpServer{}, false
	}
	return acp.McpServer{
		Type: "http",
		Name: vaultmcp.ServerName,
		URL:  url,
		Headers: []acp.HTTPHeader{
			{Name: "Authorization", Value: "Bearer " + tok},
		},
	}, true
}

// RevokeThread invalidates the per-thread vault MCP bearer token for threadID
// and cancels any pending vault entry requests created by that thread.
func (m *VaultManager) RevokeThread(threadID string) {
	if m == nil {
		return
	}
	tid := strings.TrimSpace(threadID)
	if m.server != nil {
		m.server.RevokeThreadToken(tid)
	}
	if tid == "" {
		return
	}
	m.pendingMu.Lock()
	removed := false
	for id, p := range m.pendingReqs {
		if p.req.ThreadID == tid {
			p.cancelLocked()
			delete(m.pendingReqs, id)
			removed = true
		}
	}
	var snapshot []vaultmcp.VaultEntryRequest
	if removed {
		snapshot = m.listPendingRequestsLocked()
	}
	m.pendingMu.Unlock()
	if removed {
		m.emit(EventVaultRequestsChanged, snapshot)
	}
}

// ShellEnvForWorkspace returns EnvVar=Value entries for secret credentials with AutoInjectShell == true
// scoped to "global" or workspaceID. Never includes passwords, auth codes, or SSH keys.
func (m *VaultManager) ShellEnvForWorkspace(workspaceID string) []string {
	if m == nil || m.store == nil {
		return nil
	}
	return m.store.ShellEnvForWorkspace(workspaceID)
}

// ResolveEnvCredential resolves a KindSSHKey or KindPassword credential for ApexCode's
// trusted internal environment transport ONLY. It is intentionally NOT bound on VaultService
// (frontend Wails RPC) or exposed over vaultmcp.
func (m *VaultManager) ResolveEnvCredential(idOrName, workspaceID, targetHost, caller string) (vault.EnvCredentialMaterial, error) {
	if m == nil || m.store == nil {
		return vault.EnvCredentialMaterial{}, errors.New("vault is unavailable")
	}
	return m.store.ResolveEnvCredential(idOrName, workspaceID, targetHost, caller)
}

// Shutdown revokes all issued tokens, cancels pending entry requests, and stops both vault MCP listeners.
func (m *VaultManager) Shutdown() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	srv := m.server
	m.mu.Unlock()

	m.pendingMu.Lock()
	hadPending := len(m.pendingReqs) > 0
	for _, p := range m.pendingReqs {
		p.cancelLocked()
	}
	clear(m.pendingReqs)
	m.pendingMu.Unlock()
	if hadPending {
		m.emit(EventVaultRequestsChanged, []vaultmcp.VaultEntryRequest{})
	}

	if srv != nil {
		_ = srv.Close()
	}
}

// VaultService is the Go service bound to the Wails frontend. Its binding names are
// "apex/app/internal/shell.VaultService.<Method>".
type VaultService struct {
	manager *VaultManager
}

// NewVaultService wraps manager for Wails RPC exposure.
func NewVaultService(manager *VaultManager) *VaultService {
	return &VaultService{manager: manager}
}

func (s *VaultService) ListCredentials(kind string) []vault.CredentialSummary {
	return s.manager.ListCredentials(kind)
}

func (s *VaultService) RevealCredential(id string) (vault.CredentialDetail, error) {
	return s.manager.RevealCredential(id)
}

func (s *VaultService) SaveCredential(in vault.CredentialInput) (vault.CredentialSummary, error) {
	return s.manager.SaveCredential(in)
}

func (s *VaultService) DeleteCredential(id string) error {
	return s.manager.DeleteCredential(id)
}

func (s *VaultService) ParseOTPAuthURI(uri string) (vault.OTPAuthParams, error) {
	return s.manager.ParseOTPAuthURI(uri)
}

func (s *VaultService) GetLiveAuthCode(id string) (vault.AuthCodeResult, error) {
	return s.manager.GetLiveAuthCode(id)
}

func (s *VaultService) ListAudit(limit int) []vault.AuditEntry {
	return s.manager.ListAudit(limit)
}

func (s *VaultService) GetVaultStatus() vault.VaultStatus {
	return s.manager.GetVaultStatus()
}

func (s *VaultService) GetVaultMCPStatus() VaultMCPStatus {
	return s.manager.GetVaultMCPStatus()
}

func (s *VaultService) UpdateVaultMCPConfig(cfg VaultMCPConfig) (VaultMCPStatus, error) {
	return s.manager.UpdateVaultMCPConfig(cfg)
}

func (s *VaultService) RotateExternalToken() (VaultMCPStatus, error) {
	return s.manager.RotateExternalToken()
}

func (s *VaultService) PreviewBrowserImport(csvText string) (vault.BrowserImportPreview, error) {
	return s.manager.PreviewBrowserImport(csvText)
}

func (s *VaultService) ImportBrowserPasswords(req vault.BrowserImportRequest) (vault.BrowserImportResult, error) {
	return s.manager.ImportBrowserPasswords(req)
}

func (s *VaultService) DetectBrowsers() []vault.DetectedBrowser {
	return s.manager.DetectBrowsers()
}

func (s *VaultService) ScanBrowserExports() []vault.DiscoveredBrowserCSV {
	return s.manager.ScanBrowserExports()
}

func (s *VaultService) LaunchBrowserExport(browserID string) (vault.LaunchBrowserExportResult, error) {
	return s.manager.LaunchBrowserExport(browserID)
}

func (s *VaultService) PreviewBrowserImportFile(filePath string) (vault.BrowserImportPreview, error) {
	return s.manager.PreviewBrowserImportFile(filePath)
}

func (s *VaultService) ImportBrowserPasswordFile(req vault.BrowserFileImportRequest) (vault.BrowserImportResult, error) {
	return s.manager.ImportBrowserPasswordFile(req)
}

func (s *VaultService) ScanDotEnvFiles(extraDirs []string) []vault.DiscoveredDotEnvFile {
	return s.manager.ScanDotEnvFiles(extraDirs)
}

func (s *VaultService) PreviewDotEnv(envText, filenameHint string) (vault.DotEnvImportPreview, error) {
	return s.manager.PreviewDotEnv(envText, filenameHint)
}

func (s *VaultService) PreviewDotEnvFile(filePath string) (vault.DotEnvImportPreview, error) {
	return s.manager.PreviewDotEnvFile(filePath)
}

func (s *VaultService) ImportDotEnv(req vault.DotEnvImportRequest) (vault.DotEnvImportResult, error) {
	return s.manager.ImportDotEnv(req)
}

func (s *VaultService) ListPendingRequests() []vaultmcp.VaultEntryRequest {
	return s.manager.ListPendingRequests()
}

func (s *VaultService) ResolvePendingRequest(resp ResolveVaultRequestInput) (ResolveVaultRequestResult, error) {
	return s.manager.ResolvePendingRequest(resp)
}

// ServiceShutdown stops vault MCP listeners when Wails exits; it is not bound to the frontend.
func (s *VaultService) ServiceShutdown() error {
	s.manager.Shutdown()
	return nil
}
