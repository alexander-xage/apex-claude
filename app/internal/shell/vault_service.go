package shell

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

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
)

const (
	vaultMCPConfigFileName = "vault_mcp.json"
	vaultMCPFileVersion    = 1
	maxVaultMCPFileSize    = 64 << 10
	minVaultExternalPort   = 1024
	maxVaultExternalPort   = 65535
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

	workspaceResolver func(threadID string) string
	runPolicy         func(threadID, cwd string) (bool, *sandbox.Policy, string)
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
		stateDir: strings.TrimSpace(stateDir),
		store:    store,
		emitter:  emitter,
		cfg:      DefaultVaultMCPConfig(),
	}
	m.loadConfigLocked()

	srv, err := vaultmcp.Start(store, vaultmcp.Options{
		InternalEnabled:   m.cfg.InternalEnabled,
		WorkspaceResolver: m.resolveWorkspace,
		RunPolicy:         m.evaluateRunPolicy,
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

// RevokeThread invalidates the per-thread vault MCP bearer token for threadID.
func (m *VaultManager) RevokeThread(threadID string) {
	if m == nil || m.server == nil {
		return
	}
	m.server.RevokeThreadToken(threadID)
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

// Shutdown revokes all issued tokens and stops both internal and external vault MCP listeners.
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

// ServiceShutdown stops vault MCP listeners when Wails exits; it is not bound to the frontend.
func (s *VaultService) ServiceShutdown() error {
	s.manager.Shutdown()
	return nil
}
