package shell

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"apex/app/internal/acp"
	"apex/app/internal/browser"
	"apex/app/internal/browsermcp"
)

// Event names emitted by BrowserManager / BrowserService.
const (
	// EventBrowserChanged broadcasts updated []browser.TabInfo when tabs open, navigate, change mode/state, or close.
	EventBrowserChanged = "browser:changed"
	// EventBrowserOpen asks the desktop shell UI to open or focus a BrowserPane for a tab.
	EventBrowserOpen = "browser:open"
	// EventBrowserHumanRequired notifies the UI that a tab hit a CAPTCHA/SSO/WebAuthn gate.
	EventBrowserHumanRequired = "browser:human-required"
	// EventBrowserConfigChanged broadcasts updated BrowserMCPStatus (with externalToken redacted) after config changes.
	EventBrowserConfigChanged = "browser:config-changed"
)

const (
	browserMCPConfigFileName = "browser_mcp.json"
	browserMCPFileVersion    = 1
	maxBrowserMCPFileSize    = 64 << 10
	minBrowserExternalPort   = 1024
	maxBrowserExternalPort   = 65535
	browserRPCTimeout        = 60 * time.Second
)

// BrowserMCPConfig is the user-configurable browser & MCP toggle set persisted in <stateDir>/browser_mcp.json.
type BrowserMCPConfig struct {
	InternalEnabled  bool   `json:"internalEnabled"`
	ExternalEnabled  bool   `json:"externalEnabled"`
	ExternalPort     int    `json:"externalPort"`
	Engine           string `json:"engine"`
	CustomBinaryPath string `json:"customBinaryPath,omitempty"`
}

// DefaultBrowserMCPConfig returns the safe default browser MCP configuration (internal off, external off, auto engine).
func DefaultBrowserMCPConfig() BrowserMCPConfig {
	return BrowserMCPConfig{
		InternalEnabled: false,
		ExternalEnabled: false,
		ExternalPort:    browsermcp.DefaultExternalPort,
		Engine:          "auto",
	}
}

// BrowserMCPStatus is the live status snapshot returned to Settings -> MCP and BrowserPane.
// ExternalToken is included on direct RPC responses (GetBrowserMCPStatus, UpdateBrowserMCPConfig,
// RotateBrowserExternalToken) for copyable local client configs, but ALWAYS stripped from
// EventBrowserConfigChanged broadcasts and never logged.
type BrowserMCPStatus struct {
	InternalEnabled  bool     `json:"internalEnabled"`
	InternalURL      string   `json:"internalUrl,omitempty"`
	ExternalEnabled  bool     `json:"externalEnabled"`
	ExternalPort     int      `json:"externalPort"`
	ExternalURL      string   `json:"externalUrl,omitempty"`
	ExternalToken    string   `json:"externalToken,omitempty"`
	ExternalRunning  bool     `json:"externalRunning"`
	ExternalError    string   `json:"externalError,omitempty"`
	Engine           string   `json:"engine"`
	CustomBinaryPath string   `json:"customBinaryPath,omitempty"`
	ActiveEngine     string   `json:"activeEngine"`
	AvailableEngines []string `json:"availableEngines"`
	ChromiumBinary   string   `json:"chromiumBinary,omitempty"`
	GeckoBinary      string   `json:"geckoBinary,omitempty"`
	EmbeddedCEF      bool     `json:"embeddedCef,omitempty"`
	OpenTabs         int      `json:"openTabs"`
}

type browserMCPFile struct {
	Version       int              `json:"version"`
	Config        BrowserMCPConfig `json:"config"`
	ExternalToken string           `json:"externalToken,omitempty"`
}

func normalizeBrowserMCPConfig(in BrowserMCPConfig) (BrowserMCPConfig, error) {
	out := in
	if out.ExternalPort == 0 {
		out.ExternalPort = browsermcp.DefaultExternalPort
	}
	if out.ExternalPort < minBrowserExternalPort || out.ExternalPort > maxBrowserExternalPort {
		return BrowserMCPConfig{}, fmt.Errorf("external browser MCP port %d out of range (%d-%d)", out.ExternalPort, minBrowserExternalPort, maxBrowserExternalPort)
	}
	eng := strings.ToLower(strings.TrimSpace(out.Engine))
	if eng == "" || eng == "servo" {
		// Silently upgrade empty or legacy "servo" preferences to "auto" (Chromium-first).
		eng = "auto"
	}
	switch eng {
	case "auto", "cef", "chromium", "gecko", "mock":
	default:
		return BrowserMCPConfig{}, fmt.Errorf("unsupported browser engine %q (expected auto, cef, chromium, or gecko)", out.Engine)
	}
	out.Engine = eng
	out.CustomBinaryPath = strings.TrimSpace(out.CustomBinaryPath)
	return out, nil
}

// BrowserManager owns ApexCode's pure-Go browser.Manager, the dual-mode browsermcp.Server, and persisted browser_mcp.json.
type BrowserManager struct {
	stateDir string
	browser  *browser.Manager
	server   *browsermcp.Server

	opMu    sync.Mutex // serializes config mutations, token rotation, and shutdown
	writeMu sync.Mutex // serializes atomic JSON persistence
	mu      sync.RWMutex
	emitter Emitter
	cfg     BrowserMCPConfig
	extTok  string
	extErr  string
	closed  bool
}

// NewBrowserManager constructs a BrowserManager wired to vaultMgr.Store() (when available),
// loads <stateDir>/browser_mcp.json (seeding initial internal/external toggles from vault_mcp.json
// when browser_mcp.json does not exist yet), and starts configured browser MCP listeners.
func NewBrowserManager(stateDir string, vaultMgr *VaultManager, emitter Emitter) (*BrowserManager, error) {
	return newBrowserManager(stateDir, vaultMgr, nil, nil, nil, emitter)
}

// NewBrowserManagerWithDriver constructs a BrowserManager backed by an optional pre-built EngineDriver
// (such as browser.NewMockEngineDriver() in tests).
func NewBrowserManagerWithDriver(stateDir string, vaultMgr *VaultManager, driver browser.EngineDriver, emitter Emitter) (*BrowserManager, error) {
	return newBrowserManager(stateDir, vaultMgr, driver, nil, nil, emitter)
}

// NewBrowserManagerWithCEF constructs a BrowserManager wired to an in-process CEFBackend
// for native in-pane embedded Chromium tabs, blocking access to blockedPorts (e.g. the shell RPC port).
func NewBrowserManagerWithCEF(stateDir string, vaultMgr *VaultManager, cefBackend browser.CEFBackend, blockedPorts []int, emitter Emitter) (*BrowserManager, error) {
	return newBrowserManager(stateDir, vaultMgr, nil, cefBackend, blockedPorts, emitter)
}

func newBrowserManager(stateDir string, vaultMgr *VaultManager, driver browser.EngineDriver, cefBackend browser.CEFBackend, blockedPorts []int, emitter Emitter) (*BrowserManager, error) {
	dir := strings.TrimSpace(stateDir)
	m := &BrowserManager{
		stateDir: dir,
		emitter:  emitter,
		cfg:      DefaultBrowserMCPConfig(),
	}
	m.loadConfigLocked(vaultMgr)

	var vp browser.VaultProvider
	if vaultMgr != nil {
		if st := vaultMgr.Store(); st != nil {
			vp = st
		}
	}

	m.browser = browser.NewManager(browser.ManagerConfig{
		StateDir:             dir,
		Engine:               m.cfg.Engine,
		CustomBinary:         m.cfg.CustomBinaryPath,
		CEFBackend:           cefBackend,
		BlockedLoopbackPorts: append([]int(nil), blockedPorts...),
		Vault:                vp,
		Driver:               driver,
		OnEvent:              m.handleBrowserEvent,
	})

	srv, err := browsermcp.Start(m.browser, browsermcp.Options{
		InternalEnabled: m.cfg.InternalEnabled,
	})
	if err != nil {
		_ = m.browser.Close()
		return nil, err
	}
	m.server = srv

	if m.cfg.ExternalEnabled {
		if !browsermcp.IsValidToken(m.extTok) {
			tok, genErr := browsermcp.GenerateToken()
			if genErr != nil {
				m.extErr = genErr.Error()
			} else {
				m.extTok = tok
				if persistErr := m.persistConfig(m.cfg, m.extTok); persistErr != nil {
					log.Printf("apexcode: failed to persist browser_mcp.json: %v", persistErr)
				}
			}
		}
		if browsermcp.IsValidToken(m.extTok) {
			if _, startErr := m.server.StartExternal(m.cfg.ExternalPort, m.extTok); startErr != nil {
				m.extErr = startErr.Error()
				log.Printf("apexcode: failed to start external browser MCP on 127.0.0.1:%d: %v", m.cfg.ExternalPort, startErr)
			}
		}
	}
	return m, nil
}

// SetEmitter replaces the event emitter used for browser:* events.
func (m *BrowserManager) SetEmitter(emitter Emitter) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.emitter = emitter
	m.mu.Unlock()
}

func (m *BrowserManager) configPath() string {
	if m.stateDir == "" {
		return ""
	}
	return filepath.Join(m.stateDir, browserMCPConfigFileName)
}

func (m *BrowserManager) loadConfigLocked(vaultMgr *VaultManager) {
	seedFromVault := func() {
		if vaultMgr == nil {
			return
		}
		vst := vaultMgr.GetVaultMCPStatus()
		m.cfg.InternalEnabled = vst.BrowserInternalEnabled
		m.cfg.ExternalEnabled = vst.BrowserExternalEnabled
	}

	path := m.configPath()
	if path == "" {
		seedFromVault()
		return
	}
	f, err := readVersionedJSON[browserMCPFile](path, maxBrowserMCPFileSize, func(v browserMCPFile) int { return v.Version })
	switch {
	case errors.Is(err, os.ErrNotExist):
		seedFromVault()
		return
	case err != nil:
		// Never log file contents or tokens.
		log.Printf("apexcode: ignoring corrupt browser MCP config %s: %v", path, err)
		seedFromVault()
		return
	}
	cfg, normErr := normalizeBrowserMCPConfig(f.Config)
	if normErr != nil {
		log.Printf("apexcode: invalid browser MCP config %s, using defaults: %v", path, normErr)
		cfg = DefaultBrowserMCPConfig()
		cfg.InternalEnabled = f.Config.InternalEnabled
	}
	m.cfg = cfg
	if tok := strings.TrimSpace(f.ExternalToken); browsermcp.IsValidToken(tok) {
		m.extTok = tok
	}
}

func (m *BrowserManager) persistConfig(cfg BrowserMCPConfig, extTok string) error {
	path := m.configPath()
	if path == "" {
		return nil
	}
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	return writeAtomicJSON(path, browserMCPFile{
		Version:       browserMCPFileVersion,
		Config:        cfg,
		ExternalToken: extTok,
	})
}

func (m *BrowserManager) emit(event string, payload any) {
	m.mu.RLock()
	em := m.emitter
	m.mu.RUnlock()
	if em != nil {
		em.Emit(event, payload)
	}
}

func (m *BrowserManager) handleBrowserEvent(ev browser.BrowserEvent) {
	if m == nil {
		return
	}
	switch ev.Type {
	case "changed":
		tabs := ev.Tabs
		if tabs == nil {
			tabs = []browser.TabInfo{}
		}
		m.emit(EventBrowserChanged, tabs)
	case "open":
		if ev.Open != nil {
			m.emit(EventBrowserOpen, *ev.Open)
		}
	case "human_required":
		if ev.HumanRequired != nil {
			m.emit(EventBrowserHumanRequired, *ev.HumanRequired)
		}
	}
}

func (m *BrowserManager) buildStatus(includeToken bool) BrowserMCPStatus {
	m.mu.RLock()
	cfg := m.cfg
	extTok := m.extTok
	extErr := m.extErr
	srv := m.server
	br := m.browser
	m.mu.RUnlock()

	st := BrowserMCPStatus{
		InternalEnabled:  cfg.InternalEnabled,
		ExternalEnabled:  cfg.ExternalEnabled,
		ExternalPort:     cfg.ExternalPort,
		ExternalError:    extErr,
		Engine:           cfg.Engine,
		CustomBinaryPath: cfg.CustomBinaryPath,
		AvailableEngines: []string{},
	}
	if includeToken {
		st.ExternalToken = extTok
	}
	if srv != nil {
		st.InternalURL = srv.InternalURL()
		st.ExternalRunning = srv.ExternalRunning()
		st.ExternalURL = srv.ExternalURL()
	}
	if br != nil {
		eng := br.Status()
		st.ActiveEngine = eng.ActiveEngine
		if eng.AvailableEngines != nil {
			st.AvailableEngines = eng.AvailableEngines
		}
		st.ChromiumBinary = eng.ChromiumBinary
		st.GeckoBinary = eng.GeckoBinary
		st.EmbeddedCEF = eng.EmbeddedCEF
		st.OpenTabs = eng.OpenTabs
	}
	return st
}

// GetBrowserStatus returns discovered Chromium (and optional Gecko) engines and current browser runtime state.
func (m *BrowserManager) GetBrowserStatus() browser.EngineStatus {
	if m == nil || m.browser == nil {
		return browser.EngineStatus{
			ConfiguredEngine: "auto",
			AvailableEngines: []string{},
		}
	}
	st := m.browser.Status()
	if st.AvailableEngines == nil {
		st.AvailableEngines = []string{}
	}
	return st
}

// GetBrowserMCPStatus returns live internal/external browser MCP status including ExternalToken for Settings UI.
func (m *BrowserManager) GetBrowserMCPStatus() BrowserMCPStatus {
	if m == nil {
		return BrowserMCPStatus{
			ExternalPort:     browsermcp.DefaultExternalPort,
			Engine:           "auto",
			AvailableEngines: []string{},
		}
	}
	return m.buildStatus(true)
}

// UpdateBrowserMCPConfig validates and persists cfg, immediately updating engine selection and
// starting/stopping internal and external browser MCP listeners.
func (m *BrowserManager) UpdateBrowserMCPConfig(cfg BrowserMCPConfig) (BrowserMCPStatus, error) {
	if m == nil || m.server == nil || m.browser == nil {
		return BrowserMCPStatus{}, errors.New("browser is unavailable")
	}
	clean, err := normalizeBrowserMCPConfig(cfg)
	if err != nil {
		return BrowserMCPStatus{}, err
	}

	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.RLock()
	closed := m.closed
	extTok := m.extTok
	m.mu.RUnlock()
	if closed {
		return BrowserMCPStatus{}, browsermcp.ErrServerClosed
	}

	if clean.ExternalEnabled && !browsermcp.IsValidToken(extTok) {
		tok, genErr := browsermcp.GenerateToken()
		if genErr != nil {
			return BrowserMCPStatus{}, genErr
		}
		extTok = tok
	}

	var opErrs []error
	if cfgErr := m.browser.Configure(clean.Engine, clean.CustomBinaryPath); cfgErr != nil {
		opErrs = append(opErrs, cfgErr)
	}
	if inErr := m.server.SetInternalEnabled(clean.InternalEnabled); inErr != nil && !(!clean.InternalEnabled && errors.Is(inErr, net.ErrClosed)) {
		opErrs = append(opErrs, inErr)
	}

	var extErrStr string
	if clean.ExternalEnabled {
		if _, extErr := m.server.StartExternal(clean.ExternalPort, extTok); extErr != nil {
			extErrStr = extErr.Error()
			opErrs = append(opErrs, extErr)
		}
	} else {
		if stopErr := m.server.StopExternal(); stopErr != nil && !errors.Is(stopErr, net.ErrClosed) {
			opErrs = append(opErrs, stopErr)
		}
	}

	m.mu.Lock()
	m.cfg = clean
	m.extTok = extTok
	m.extErr = extErrStr
	m.mu.Unlock()

	if persistErr := m.persistConfig(clean, extTok); persistErr != nil {
		opErrs = append(opErrs, persistErr)
	}

	fullStatus := m.buildStatus(true)
	broadcastStatus := m.buildStatus(false)
	m.emit(EventBrowserConfigChanged, broadcastStatus)
	return fullStatus, errors.Join(opErrs...)
}

// RotateBrowserExternalToken generates a new 256-bit bearer token for external browser MCP,
// persists browser_mcp.json (0600), and atomically swaps the token on the running external listener.
func (m *BrowserManager) RotateBrowserExternalToken() (BrowserMCPStatus, error) {
	if m == nil || m.server == nil {
		return BrowserMCPStatus{}, errors.New("browser is unavailable")
	}
	newTok, err := browsermcp.GenerateToken()
	if err != nil {
		return BrowserMCPStatus{}, err
	}

	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.RLock()
	closed := m.closed
	cfg := m.cfg
	m.mu.RUnlock()
	if closed {
		return BrowserMCPStatus{}, browsermcp.ErrServerClosed
	}

	if m.server.ExternalRunning() {
		if setErr := m.server.SetExternalToken(newTok); setErr != nil {
			return BrowserMCPStatus{}, setErr
		}
	}
	if persistErr := m.persistConfig(cfg, newTok); persistErr != nil {
		return BrowserMCPStatus{}, persistErr
	}

	m.mu.Lock()
	m.extTok = newTok
	m.mu.Unlock()

	fullStatus := m.buildStatus(true)
	broadcastStatus := m.buildStatus(false)
	m.emit(EventBrowserConfigChanged, broadcastStatus)
	return fullStatus, nil
}

// MCPServerForThread issues a per-thread Streamable HTTP MCP descriptor for apexcode-browser when internal MCP is enabled.
func (m *BrowserManager) MCPServerForThread(threadID string) (acp.McpServer, bool) {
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
		Name: browsermcp.ServerName,
		URL:  url,
		Headers: []acp.HTTPHeader{
			{Name: "Authorization", Value: "Bearer " + tok},
		},
	}, true
}

// RevokeThread invalidates the per-thread browser MCP bearer token for threadID.
func (m *BrowserManager) RevokeThread(threadID string) {
	if m == nil || m.server == nil {
		return
	}
	m.server.RevokeThreadToken(threadID)
}

// ListTabs returns metadata for all open browser tabs.
func (m *BrowserManager) ListTabs() []browser.TabInfo {
	if m == nil || m.browser == nil {
		return []browser.TabInfo{}
	}
	tabs := m.browser.ListTabs()
	if tabs == nil {
		return []browser.TabInfo{}
	}
	return tabs
}

// OpenTab opens a new browser tab from the desktop UI (does not re-emit browser:open back to the caller).
func (m *BrowserManager) OpenTab(rawURL, profile string) (browser.TabInfo, error) {
	if m == nil || m.browser == nil {
		return browser.TabInfo{}, errors.New("browser is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), browserRPCTimeout)
	defer cancel()
	openPane := false
	return m.browser.Open(ctx, browser.OpenTabOptions{
		URL:      strings.TrimSpace(rawURL),
		Profile:  strings.TrimSpace(profile),
		OpenPane: &openPane,
	})
}

// CloseTab closes an open browser tab by ID.
func (m *BrowserManager) CloseTab(tabID string) error {
	if m == nil || m.browser == nil {
		return errors.New("browser is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), browserRPCTimeout)
	defer cancel()
	return m.browser.CloseTab(ctx, strings.TrimSpace(tabID))
}

// Navigate navigates a tab (goto, back, forward, reload).
func (m *BrowserManager) Navigate(tabID, action, rawURL string) (browser.NavigateResult, error) {
	if m == nil || m.browser == nil {
		return browser.NavigateResult{}, errors.New("browser is unavailable")
	}
	act := browser.NavAction(strings.ToLower(strings.TrimSpace(action)))
	if act == "" {
		act = browser.NavGoto
	}
	ctx, cancel := context.WithTimeout(context.Background(), browserRPCTimeout)
	defer cancel()
	return m.browser.Navigate(ctx, browser.NavigateOptions{
		TabID:     strings.TrimSpace(tabID),
		Action:    act,
		URL:       strings.TrimSpace(rawURL),
		WaitUntil: browser.WaitDOMContentLoaded,
	})
}

// GetSnapshot captures a scrubbed DOM/AX ref snapshot for a tab.
func (m *BrowserManager) GetSnapshot(tabID, mode string) (browser.SnapshotResult, error) {
	if m == nil || m.browser == nil {
		return browser.SnapshotResult{}, errors.New("browser is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), browserRPCTimeout)
	defer cancel()
	res, err := m.browser.Snapshot(ctx, browser.SnapshotOptions{
		TabID: strings.TrimSpace(tabID),
		Mode:  strings.TrimSpace(mode),
	})
	if err != nil {
		return browser.SnapshotResult{}, err
	}
	if res.Refs == nil {
		res.Refs = []browser.DOMRef{}
	}
	return res, nil
}

// GetConsole returns up to limit scrubbed console entries for a tab.
func (m *BrowserManager) GetConsole(tabID string, limit int) ([]browser.ConsoleEntry, error) {
	if m == nil || m.browser == nil {
		return nil, errors.New("browser is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), browserRPCTimeout)
	defer cancel()
	entries, err := m.browser.Console(ctx, browser.ConsoleOptions{
		TabID: strings.TrimSpace(tabID),
		Limit: limit,
	})
	if err != nil {
		return nil, err
	}
	if entries == nil {
		return []browser.ConsoleEntry{}, nil
	}
	return entries, nil
}

// GetNetwork returns up to limit sanitized network entries for a tab.
func (m *BrowserManager) GetNetwork(tabID string, limit int) ([]browser.NetworkEntry, error) {
	if m == nil || m.browser == nil {
		return nil, errors.New("browser is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), browserRPCTimeout)
	defer cancel()
	res, err := m.browser.Network(ctx, browser.NetworkOptions{
		TabID:  strings.TrimSpace(tabID),
		Action: "list",
		Limit:  limit,
	})
	if err != nil {
		return nil, err
	}
	if res.Entries == nil {
		return []browser.NetworkEntry{}, nil
	}
	return res.Entries, nil
}

// SetInputMode toggles a tab between "agent" and "human" input mode.
func (m *BrowserManager) SetInputMode(tabID, mode string) (browser.TabInfo, error) {
	if m == nil || m.browser == nil {
		return browser.TabInfo{}, errors.New("browser is unavailable")
	}
	return m.browser.SetInputMode(strings.TrimSpace(tabID), browser.InputMode(strings.ToLower(strings.TrimSpace(mode))))
}

// ResumeAgent returns a tab from awaiting_human / human mode back to active agent control.
func (m *BrowserManager) ResumeAgent(tabID string) (browser.TabInfo, error) {
	if m == nil || m.browser == nil {
		return browser.TabInfo{}, errors.New("browser is unavailable")
	}
	return m.browser.ResumeAgent(strings.TrimSpace(tabID))
}

// FillVaultLoginUI performs 1-click blind Vault login autofill on the tab's engine-verified origin.
func (m *BrowserManager) FillVaultLoginUI(tabID, credential string) (browser.FillLoginResult, error) {
	if m == nil || m.browser == nil {
		return browser.FillLoginResult{}, errors.New("browser is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), browserRPCTimeout)
	defer cancel()
	return m.browser.FillLoginUI(ctx, strings.TrimSpace(tabID), strings.TrimSpace(credential))
}

// FillVaultAuthCodeUI performs 1-click blind Vault TOTP autofill on the tab's engine-verified origin.
func (m *BrowserManager) FillVaultAuthCodeUI(tabID, credential string) (browser.FillAuthCodeResult, error) {
	if m == nil || m.browser == nil {
		return browser.FillAuthCodeResult{}, errors.New("browser is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), browserRPCTimeout)
	defer cancel()
	return m.browser.FillAuthCodeUI(ctx, strings.TrimSpace(tabID), strings.TrimSpace(credential))
}

// CaptureScreenshot captures an on-demand Vault-redacted PNG screenshot for the user's Snapshot tab in BrowserPane.
func (m *BrowserManager) CaptureScreenshot(tabID string) (browser.ScreenshotResult, error) {
	if m == nil || m.browser == nil {
		return browser.ScreenshotResult{}, errors.New("browser is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), browserRPCTimeout)
	defer cancel()
	res, err := m.browser.Screenshot(ctx, browser.ScreenshotOptions{
		TabID:       strings.TrimSpace(tabID),
		MaskSecrets: true,
	})
	if err != nil {
		return browser.ScreenshotResult{}, err
	}
	if res.DataBase64 == "" && len(res.PNG) > 0 {
		res.DataBase64 = base64.StdEncoding.EncodeToString(res.PNG)
	}
	return res, nil
}

// SetNativeWindowVisible raises/focuses (visible=true) or minimizes (visible=false) the native Chromium/Gecko window for a tab.
func (m *BrowserManager) SetNativeWindowVisible(tabID string, visible bool) error {
	if m == nil || m.browser == nil {
		return errors.New("browser is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), browserRPCTimeout)
	defer cancel()
	return m.browser.SetNativeWindowVisible(ctx, strings.TrimSpace(tabID), visible)
}

// SyncEmbeddedBounds updates the native in-pane CEF overlay rectangle and visibility for an embedded tab.
func (m *BrowserManager) SyncEmbeddedBounds(tabID, windowID string, x, y, width, height int, visible bool) error {
	if m == nil || m.browser == nil {
		return errors.New("browser is unavailable")
	}
	return m.browser.SyncEmbeddedBounds(strings.TrimSpace(tabID), strings.TrimSpace(windowID), browser.EmbeddedBounds{
		X:       x,
		Y:       y,
		Width:   width,
		Height:  height,
		Visible: visible,
	})
}

// ToggleDevTools opens or closes Chromium DevTools for an embedded CEF tab.
func (m *BrowserManager) ToggleDevTools(tabID string) error {
	if m == nil || m.browser == nil {
		return errors.New("browser is unavailable")
	}
	return m.browser.ToggleDevTools(strings.TrimSpace(tabID))
}

// Shutdown revokes all browser MCP tokens, stops internal/external MCP listeners, and closes the browser engine.
func (m *BrowserManager) Shutdown() {
	if m == nil {
		return
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	srv := m.server
	br := m.browser
	m.mu.Unlock()

	if srv != nil {
		_ = srv.Close()
	}
	if br != nil {
		_ = br.Close()
	}
}

// BrowserService is the Go service bound to the Wails frontend. Its binding names are
// "apex/app/internal/shell.BrowserService.<Method>".
type BrowserService struct {
	manager *BrowserManager
}

// NewBrowserService wraps manager for Wails RPC exposure.
func NewBrowserService(manager *BrowserManager) *BrowserService {
	return &BrowserService{manager: manager}
}

func (s *BrowserService) GetBrowserStatus() browser.EngineStatus {
	return s.manager.GetBrowserStatus()
}

func (s *BrowserService) GetBrowserMCPStatus() BrowserMCPStatus {
	return s.manager.GetBrowserMCPStatus()
}

func (s *BrowserService) UpdateBrowserMCPConfig(cfg BrowserMCPConfig) (BrowserMCPStatus, error) {
	return s.manager.UpdateBrowserMCPConfig(cfg)
}

func (s *BrowserService) RotateBrowserExternalToken() (BrowserMCPStatus, error) {
	return s.manager.RotateBrowserExternalToken()
}

func (s *BrowserService) ListTabs() []browser.TabInfo {
	return s.manager.ListTabs()
}

func (s *BrowserService) OpenTab(url string, profile string) (browser.TabInfo, error) {
	return s.manager.OpenTab(url, profile)
}

func (s *BrowserService) CloseTab(tabID string) error {
	return s.manager.CloseTab(tabID)
}

func (s *BrowserService) Navigate(tabID string, action string, url string) (browser.NavigateResult, error) {
	return s.manager.Navigate(tabID, action, url)
}

func (s *BrowserService) GetSnapshot(tabID string, mode string) (browser.SnapshotResult, error) {
	return s.manager.GetSnapshot(tabID, mode)
}

func (s *BrowserService) GetConsole(tabID string, limit int) ([]browser.ConsoleEntry, error) {
	return s.manager.GetConsole(tabID, limit)
}

func (s *BrowserService) GetNetwork(tabID string, limit int) ([]browser.NetworkEntry, error) {
	return s.manager.GetNetwork(tabID, limit)
}

func (s *BrowserService) SetInputMode(tabID string, mode string) (browser.TabInfo, error) {
	return s.manager.SetInputMode(tabID, mode)
}

func (s *BrowserService) ResumeAgent(tabID string) (browser.TabInfo, error) {
	return s.manager.ResumeAgent(tabID)
}

func (s *BrowserService) FillVaultLoginUI(tabID string, credential string) (browser.FillLoginResult, error) {
	return s.manager.FillVaultLoginUI(tabID, credential)
}

func (s *BrowserService) FillVaultAuthCodeUI(tabID string, credential string) (browser.FillAuthCodeResult, error) {
	return s.manager.FillVaultAuthCodeUI(tabID, credential)
}

func (s *BrowserService) CaptureScreenshot(tabID string) (browser.ScreenshotResult, error) {
	return s.manager.CaptureScreenshot(tabID)
}

func (s *BrowserService) SetNativeWindowVisible(tabID string, visible bool) error {
	return s.manager.SetNativeWindowVisible(tabID, visible)
}

func (s *BrowserService) SyncEmbeddedBounds(tabID string, windowID string, x int, y int, width int, height int, visible bool) error {
	return s.manager.SyncEmbeddedBounds(tabID, windowID, x, y, width, height, visible)
}

func (s *BrowserService) ToggleDevTools(tabID string) error {
	return s.manager.ToggleDevTools(tabID)
}

// ServiceShutdown stops browser MCP listeners and the browser engine when Wails exits; it is not bound to the frontend.
func (s *BrowserService) ServiceShutdown() error {
	s.manager.Shutdown()
	return nil
}
