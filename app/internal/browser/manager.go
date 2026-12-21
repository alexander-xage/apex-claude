package browser

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"apex/app/internal/vault"
)

const (
	maxConsoleRing = 500
	maxNetworkRing = 500
)

// ManagerConfig configures a browser.Manager instance.
type ManagerConfig struct {
	StateDir             string
	Engine               string // "auto" | "cef" | "chromium" | "gecko" | "mock" (legacy "servo" maps to "auto")
	CustomBinary         string
	Profile              string // "ephemeral" | "workspace"
	Headless             bool   // default false: launches a visible headful Chromium window
	CEFBackend           CEFBackend
	BlockedLoopbackPorts []int
	Vault                VaultProvider
	Driver               EngineDriver // Optional pre-built driver (e.g. MockEngineDriver in tests)
	OnEvent              func(BrowserEvent)
}

type managedTab struct {
	mu               sync.RWMutex
	handle           TabHandle
	info             TabInfo
	taint            *TabTaintSet
	refs             map[string]DOMRef
	refList          []DOMRef
	console          []ConsoleEntry
	consoleSeq       uint64
	network          []NetworkEntry
	netByID          map[string]int
	policy           NetworkPolicy
	linkedAuthCodeID string
	linkedOrigin     string
	lastLoginCredID  string
}

// Manager is the pure-Go Agentic Browser control plane managing lazy engine startup,
// crash recovery, tab lifecycle, @eN ref indexing, multi-layer Vault tainting/scrubbing,
// and human-in-the-loop CAPTCHA/SSO handoff.
type Manager struct {
	mu          sync.RWMutex
	cfg         ManagerConfig
	vault       VaultProvider
	onEvent     func(BrowserEvent)
	driver      EngineDriver
	driverOwn   bool // true if Manager created driver and should replace it on Configure
	eventCancel context.CancelFunc
	tabs        map[string]*managedTab
	tabOrder    []string
	lastErr     string
	closed      atomic.Bool
}

// NewManager creates a Manager with lazy on-demand engine worker startup.
func NewManager(cfg ManagerConfig) *Manager {
	cfg.Engine = normalizeEngineMode(cfg.Engine)
	if strings.TrimSpace(cfg.Profile) == "" {
		cfg.Profile = "ephemeral"
	}
	m := &Manager{
		cfg:     cfg,
		vault:   cfg.Vault,
		onEvent: cfg.OnEvent,
		tabs:    make(map[string]*managedTab),
	}
	if cfg.Driver != nil {
		m.driver = cfg.Driver
		m.driverOwn = false
		m.startEventPump(cfg.Driver)
	}
	return m
}

// SetVault updates the VaultProvider used for origin-verified autofill and domain badges.
func (m *Manager) SetVault(v VaultProvider) {
	m.mu.Lock()
	m.vault = v
	m.mu.Unlock()
}

// SetEventHandler installs an event observer callback for BrowserEvent notifications.
func (m *Manager) SetEventHandler(fn func(BrowserEvent)) {
	m.mu.Lock()
	m.onEvent = fn
	m.mu.Unlock()
}

// Configure updates engine selection and custom binary path, shutting down the previous
// managed worker if the selection changed. Legacy "servo" maps silently to "auto".
func (m *Manager) Configure(engine, customBinary string) error {
	mode := normalizeEngineMode(engine)
	switch mode {
	case "auto", "cef", "chromium", "gecko", "mock":
	default:
		return fmt.Errorf("%w: unknown engine %q", ErrEngineUnavailable, mode)
	}

	m.mu.Lock()
	changed := m.cfg.Engine != mode || m.cfg.CustomBinary != strings.TrimSpace(customBinary)
	m.cfg.Engine = mode
	m.cfg.CustomBinary = strings.TrimSpace(customBinary)
	var oldDriver EngineDriver
	var cancel context.CancelFunc
	if changed && m.driverOwn && m.driver != nil {
		oldDriver = m.driver
		cancel = m.eventCancel
		m.driver = nil
		m.eventCancel = nil
	}
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if oldDriver != nil {
		_ = oldDriver.Close()
	}
	return nil
}

// Status returns discovered browser engines and current runtime status.
func (m *Manager) Status() EngineStatus {
	m.mu.RLock()
	cfg := m.cfg
	drv := m.driver
	openTabs := len(m.tabs)
	lastErr := m.lastErr
	m.mu.RUnlock()

	disc := DiscoverEngines(cfg.StateDir, cfg.CustomBinary)
	active := ""
	running := drv != nil
	if drv != nil {
		active = drv.EngineName()
	}
	return EngineStatus{
		ConfiguredEngine: cfg.Engine,
		ActiveEngine:     active,
		AvailableEngines: disc.Available,
		ChromiumBinary:   disc.ChromiumBinary,
		GeckoBinary:      disc.GeckoBinary,
		EmbeddedCEF:      cfg.CEFBackend != nil,
		WorkerRunning:    running,
		OpenTabs:         openTabs,
		LastError:        lastErr,
	}
}

func (m *Manager) isHeadless() bool {
	if m.cfg.Headless {
		return true
	}
	v := strings.ToLower(strings.TrimSpace(os.Getenv("APEXCODE_BROWSER_HEADLESS")))
	return v == "1" || v == "true" || v == "yes"
}

func (m *Manager) ensureDriver() (EngineDriver, error) {
	if m.closed.Load() {
		return nil, ErrEngineUnavailable
	}
	m.mu.RLock()
	drv := m.driver
	m.mu.RUnlock()
	if drv != nil {
		return drv, nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.driver != nil {
		return m.driver, nil
	}
	created, err := NewEngineDriver(EngineConfig{
		Engine:               m.cfg.Engine,
		StateDir:             m.cfg.StateDir,
		CustomBinary:         m.cfg.CustomBinary,
		Profile:              m.cfg.Profile,
		Headless:             m.isHeadless(),
		CEFBackend:           m.cfg.CEFBackend,
		BlockedLoopbackPorts: m.cfg.BlockedLoopbackPorts,
		CheckOutbound:        m.CheckOutbound,
	})
	if err != nil {
		m.lastErr = err.Error()
		return nil, err
	}
	m.lastErr = ""
	m.driver = created
	m.driverOwn = true
	m.startEventPump(created)
	return created, nil
}

func (m *Manager) startEventPump(drv EngineDriver) {
	ctx, cancel := context.WithCancel(context.Background())
	m.eventCancel = cancel
	ch := drv.Events()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				m.handleEngineEvent(ev)
			}
		}
	}()
}

func (m *Manager) handleEngineEvent(ev EngineEvent) {
	if ev.Kind == "crash" {
		m.handleWorkerCrash(ev.TabID, ev.Reason)
		return
	}

	mt, ok := m.lookupTab(ev.TabID)
	if !ok {
		return
	}

	switch ev.Kind {
	case "console":
		text, _ := mt.taint.Scrub(ev.Text)
		mt.mu.Lock()
		mt.consoleSeq++
		mt.console = append(mt.console, ConsoleEntry{
			Seq:       mt.consoleSeq,
			Level:     normalizeConsoleLevel(ev.Level),
			Text:      text,
			Timestamp: nonZeroTime(ev.Timestamp),
		})
		if len(mt.console) > maxConsoleRing {
			mt.console = mt.console[len(mt.console)-maxConsoleRing:]
		}
		mt.mu.Unlock()

	case "network_request":
		scrubURL, _ := mt.taint.Scrub(ev.URL)
		scrubBody, _ := mt.taint.Scrub(ev.Body)
		scrubHdrs, _ := mt.taint.ScrubMap(ev.Headers)
		host := ""
		if u, err := url.Parse(ev.URL); err == nil {
			host = u.Hostname()
		}
		mt.mu.Lock()
		if mt.netByID == nil {
			mt.netByID = make(map[string]int)
		}
		entry := NetworkEntry{
			RequestID:      ev.RequestID,
			Method:         ev.Method,
			URL:            scrubURL,
			Host:           host,
			RequestHeaders: scrubHdrs,
			RequestBody:    scrubBody,
			Blocked:        ev.Blocked,
			BlockReason:    ev.BlockReason,
			Timestamp:      nonZeroTime(ev.Timestamp),
		}
		if idx, exists := mt.netByID[ev.RequestID]; exists && idx < len(mt.network) {
			mt.network[idx] = entry
		} else {
			if len(mt.network) >= maxNetworkRing {
				mt.network = mt.network[1:]
				mt.netByID = make(map[string]int, len(mt.network))
				for i, e := range mt.network {
					mt.netByID[e.RequestID] = i
				}
			}
			mt.netByID[ev.RequestID] = len(mt.network)
			mt.network = append(mt.network, entry)
		}
		mt.mu.Unlock()

	case "network_response":
		scrubHdrs, _ := mt.taint.ScrubMap(ev.Headers)
		scrubURL, _ := mt.taint.Scrub(ev.URL)
		mt.mu.Lock()
		if idx, exists := mt.netByID[ev.RequestID]; exists && idx < len(mt.network) {
			mt.network[idx].Status = ev.Status
			mt.network[idx].ContentType = ev.ContentType
			mt.network[idx].ResponseHeaders = scrubHdrs
		} else {
			if len(mt.network) >= maxNetworkRing {
				mt.network = mt.network[1:]
				mt.netByID = make(map[string]int, len(mt.network))
				for i, e := range mt.network {
					mt.netByID[e.RequestID] = i
				}
			}
			mt.netByID[ev.RequestID] = len(mt.network)
			mt.network = append(mt.network, NetworkEntry{
				RequestID:       ev.RequestID,
				Method:          ev.Method,
				URL:             scrubURL,
				Status:          ev.Status,
				ContentType:     ev.ContentType,
				ResponseHeaders: scrubHdrs,
				Timestamp:       nonZeroTime(ev.Timestamp),
			})
		}
		mt.mu.Unlock()

	case "navigation", "navigated":
		var urlChanged, titleChanged bool
		mt.mu.Lock()
		if ev.URL != "" && ev.URL != mt.info.CommittedURL {
			mt.info.CommittedURL = ev.URL
			orig := ev.Origin
			if orig == "" {
				orig, _ = ExtractOrigin(ev.URL)
			}
			mt.info.Origin = orig
			if ev.Title != "" {
				mt.info.Title = ev.Title
			}
			mt.info.SnapshotEpoch++
			mt.refs = make(map[string]DOMRef)
			mt.refList = nil
			if mt.linkedOrigin != "" && !strings.EqualFold(mt.linkedOrigin, orig) {
				mt.linkedAuthCodeID = ""
				mt.linkedOrigin = ""
				mt.lastLoginCredID = ""
			}
			mt.info.UpdatedAt = time.Now().UTC()
			urlChanged = true
		} else if ev.Title != "" && ev.Title != mt.info.Title {
			mt.info.Title = ev.Title
			mt.info.UpdatedAt = time.Now().UTC()
			titleChanged = true
		}
		mt.mu.Unlock()
		if urlChanged {
			m.refreshVaultMatches(mt)
			m.emitChanged()
		} else if titleChanged {
			m.emitChanged()
		}

	case "closed":
		mt.mu.Lock()
		mt.info.State = StateClosed
		mt.info.NativeWindowOpen = false
		mt.info.UpdatedAt = time.Now().UTC()
		mt.mu.Unlock()
		m.emitChanged()

	case "human_challenge":
		m.markHumanRequired(mt, ev.Reason)
	}
}

func (m *Manager) handleWorkerCrash(tabID, reason string) {
	if reason == "" {
		reason = "renderer crashed"
	}
	m.mu.Lock()
	m.lastErr = reason
	for _, mt := range m.tabs {
		if tabID != "" && mt.info.TabID != tabID {
			continue
		}
		mt.mu.Lock()
		mt.info.State = StateCrashed
		mt.info.Error = "[Renderer crashed — click or call browser_navigate(reload) to recover]"
		mt.info.UpdatedAt = time.Now().UTC()
		mt.mu.Unlock()
	}
	if m.driverOwn {
		old := m.driver
		m.driver = nil
		if m.eventCancel != nil {
			m.eventCancel()
			m.eventCancel = nil
		}
		if old != nil {
			go func() { _ = old.Close() }()
		}
	}
	m.mu.Unlock()
	m.emitChanged()
}

// CheckOutbound inspects outbound requests from any engine driver against the tab's
// Vault taint set, logging denied_exfil entries to the Vault audit log when blocked.
func (m *Manager) CheckOutbound(tabID, rawURL, method, body string, headers map[string]string) (bool, string) {
	mt, ok := m.lookupTab(tabID)
	if !ok {
		return false, ""
	}
	blocked, credID, credName, reason := mt.taint.CheckOutboundRequest(rawURL, body, headers)
	if !blocked {
		return false, ""
	}
	m.mu.RLock()
	v := m.vault
	m.mu.RUnlock()
	if v != nil {
		targetHost := rawURL
		if u, err := url.Parse(rawURL); err == nil {
			targetHost = u.Hostname()
		}
		v.RecordSecurityAudit(
			"denied_exfil",
			"denied",
			"browser-tripwire",
			credID,
			credName,
			targetHost,
			fmt.Sprintf("method=%s reason=%s", method, reason),
		)
	}
	return true, reason
}

// ListTabs returns metadata snapshots of all open browser tabs.
func (m *Manager) ListTabs() []TabInfo {
	m.mu.RLock()
	order := append([]string(nil), m.tabOrder...)
	tabs := make([]*managedTab, 0, len(order))
	for _, id := range order {
		if mt, ok := m.tabs[id]; ok {
			tabs = append(tabs, mt)
		}
	}
	m.mu.RUnlock()

	out := make([]TabInfo, 0, len(tabs))
	for _, mt := range tabs {
		out = append(out, m.snapshotTabInfo(mt))
	}
	return out
}

// GetTab returns metadata for a single tab.
func (m *Manager) GetTab(tabID string) (TabInfo, error) {
	mt, ok := m.lookupTab(tabID)
	if !ok {
		return TabInfo{}, ErrTabNotFound
	}
	return m.snapshotTabInfo(mt), nil
}

// Open lazily starts the engine worker if needed, creates a tab, optionally emits
// an OpenPaneEvent, and navigates if opts.URL is set.
func (m *Manager) Open(ctx context.Context, opts OpenTabOptions) (TabInfo, error) {
	if opts.URL != "" {
		if err := ValidateNavigationURL(opts.URL); err != nil {
			return TabInfo{}, err
		}
	}

	drv, err := m.ensureDriver()
	if err != nil {
		return TabInfo{}, err
	}

	w, h := opts.Width, opts.Height
	if w <= 0 {
		w = 1280
	}
	if h <= 0 {
		h = 800
	}
	profile := strings.TrimSpace(opts.Profile)
	if profile == "" {
		profile = m.cfg.Profile
	}

	tabID := generateTabID()
	handle, err := drv.CreateTab(ctx, TabOptions{
		TabID:   tabID,
		Profile: profile,
		Width:   w,
		Height:  h,
	})
	if err != nil {
		return TabInfo{}, err
	}

	ec, hasEC := drv.(EmbeddedController)
	isEmbedded := hasEC && ec.IsEmbedded()
	now := time.Now().UTC()
	mt := &managedTab{
		handle:  handle,
		taint:   NewTabTaintSet(),
		refs:    make(map[string]DOMRef),
		netByID: make(map[string]int),
		policy:  NetworkPolicy{EnforceTripwire: false},
		info: TabInfo{
			TabID:            tabID,
			Profile:          profile,
			State:            StateActive,
			InputMode:        InputModeAgent,
			SnapshotEpoch:    1,
			Width:            w,
			Height:           h,
			Engine:           drv.EngineName(),
			Embedded:         isEmbedded,
			NativeWindowOpen: drv.EngineName() == "chromium" && !isEmbedded && !m.isHeadless(),
			CreatedAt:        now,
			UpdatedAt:        now,
		},
	}

	_ = drv.ConfigureNetwork(ctx, handle, mt.policy)

	m.mu.Lock()
	m.tabs[tabID] = mt
	m.tabOrder = append(m.tabOrder, tabID)
	m.mu.Unlock()

	if opts.URL != "" {
		if _, err := m.Navigate(ctx, NavigateOptions{
			TabID:     tabID,
			Action:    NavGoto,
			URL:       opts.URL,
			WaitUntil: WaitDOMContentLoaded,
		}); err != nil {
			if !errors.Is(err, ErrHumanRequired) {
				_ = m.CloseTab(ctx, tabID)
				return TabInfo{}, err
			}
		}
	}

	info := m.snapshotTabInfo(mt)
	openPane := true
	if opts.OpenPane != nil {
		openPane = *opts.OpenPane
	}
	if openPane {
		m.emitEvent(BrowserEvent{
			Type: "open",
			Open: &OpenPaneEvent{
				TabID: info.TabID,
				URL:   info.CommittedURL,
				Title: info.Title,
			},
		})
	}
	m.emitChanged()
	return info, nil
}

// CloseTab closes a tab and cleans up its in-memory state.
func (m *Manager) CloseTab(ctx context.Context, tabID string) error {
	m.mu.Lock()
	mt, ok := m.tabs[tabID]
	if ok {
		delete(m.tabs, tabID)
		for i, id := range m.tabOrder {
			if id == tabID {
				m.tabOrder = append(m.tabOrder[:i], m.tabOrder[i+1:]...)
				break
			}
		}
	}
	drv := m.driver
	m.mu.Unlock()

	if !ok {
		return ErrTabNotFound
	}
	if drv != nil {
		_ = drv.CloseTab(ctx, mt.handle)
	}
	m.emitChanged()
	return nil
}

// Navigate navigates a tab (goto/back/forward/reload), enforces URL SSRF policy,
// increments snapshotEpoch, refreshes Vault domain matches, and checks for human challenges.
func (m *Manager) Navigate(ctx context.Context, opts NavigateOptions) (NavigateResult, error) {
	mt, ok := m.lookupTab(opts.TabID)
	if !ok {
		return NavigateResult{}, ErrTabNotFound
	}

	act := opts.Action
	if act == "" {
		act = NavGoto
	}
	if act == NavGoto {
		if err := ValidateNavigationURL(opts.URL); err != nil {
			return NavigateResult{}, err
		}
	}

	// Automatic crash recovery on reload.
	mt.mu.RLock()
	crashed := mt.info.State == StateCrashed
	prevURL := mt.info.CommittedURL
	w, h := mt.info.Width, mt.info.Height
	profile := mt.info.Profile
	mt.mu.RUnlock()

	drv, err := m.ensureDriver()
	if err != nil {
		return NavigateResult{}, err
	}
	if crashed && m.driverOwn {
		handle, cerr := drv.CreateTab(ctx, TabOptions{TabID: opts.TabID, Profile: profile, Width: w, Height: h})
		if cerr != nil {
			return NavigateResult{}, cerr
		}
		ec, hasEC := drv.(EmbeddedController)
		mt.mu.Lock()
		mt.handle = handle
		mt.info.State = StateActive
		mt.info.Error = ""
		mt.info.Engine = drv.EngineName()
		mt.info.Embedded = hasEC && ec.IsEmbedded()
		mt.mu.Unlock()
		if act == NavReload && prevURL != "" {
			act = NavGoto
			opts.URL = prevURL
		}
	}

	wait := opts.WaitUntil
	if wait == "" {
		wait = WaitDOMContentLoaded
	}

	nav, err := drv.Navigate(ctx, mt.handle, act, opts.URL, wait)
	if err != nil {
		return NavigateResult{}, err
	}

	orig := nav.Origin
	if orig == "" {
		orig, _ = ExtractOrigin(nav.URL)
	}

	mt.mu.Lock()
	mt.info.CommittedURL = nav.URL
	mt.info.Origin = orig
	mt.info.Title = nav.Title
	mt.info.SnapshotEpoch++
	epoch := mt.info.SnapshotEpoch
	mt.info.State = StateActive
	mt.info.HumanReason = ""
	mt.info.Error = ""
	mt.info.UpdatedAt = time.Now().UTC()
	mt.refs = make(map[string]DOMRef)
	mt.refList = nil
	// Clear linked auth code if origin changed!
	if mt.linkedOrigin != "" && !strings.EqualFold(mt.linkedOrigin, orig) {
		mt.linkedAuthCodeID = ""
		mt.linkedOrigin = ""
		mt.lastLoginCredID = ""
	}
	mt.mu.Unlock()

	vm := m.refreshVaultMatches(mt)

	// Check for human-required challenge gates immediately after navigation.
	challenge := false
	reason := ""
	if nav.ChallengeHint != "" {
		challenge = true
		reason = nav.ChallengeHint
	} else if c, r := DetectHumanChallengeText(nav.URL, nav.Title, nav.HTMLSample); c {
		challenge = true
		reason = r
	}
	if !challenge {
		if snap, serr := drv.CaptureDOMAndAX(ctx, mt.handle, SnapshotOpts{Mode: "interactive", MaxNodes: 50}); serr == nil {
			challenge, reason = DetectHumanChallenge(snap)
		}
	}

	res := NavigateResult{
		TabID:         opts.TabID,
		Status:        "ok",
		HTTPStatus:    nav.Status,
		CommittedURL:  nav.URL,
		Origin:        orig,
		Title:         nav.Title,
		SnapshotEpoch: epoch,
		VaultMatches:  vm,
	}

	if challenge {
		m.markHumanRequired(mt, reason)
		res.Status = "human_required"
		res.HumanChallenge = reason
		return res, nil
	}

	m.emitChanged()
	return res, nil
}

// Snapshot captures DOM+AX from the engine, builds @e1..@eN refs with Vault taint masking
// and multi-encoding scrubbing, and transitions to StateAwaitingHuman if a CAPTCHA/SSO gate appears.
func (m *Manager) Snapshot(ctx context.Context, opts SnapshotOptions) (SnapshotResult, error) {
	mt, ok := m.lookupTab(opts.TabID)
	if !ok {
		return SnapshotResult{}, ErrTabNotFound
	}
	drv, err := m.ensureDriver()
	if err != nil {
		return SnapshotResult{}, err
	}

	var scopeNode uint64
	if opts.ScopeRef != "" {
		mt.mu.RLock()
		r, found := mt.refs[opts.ScopeRef]
		mt.mu.RUnlock()
		if !found {
			return SnapshotResult{}, fmt.Errorf("%w: %s", ErrRefNotFound, opts.ScopeRef)
		}
		scopeNode = r.BackendNodeID
	}

	raw, err := drv.CaptureDOMAndAX(ctx, mt.handle, SnapshotOpts{
		Mode:      opts.Mode,
		ScopeNode: scopeNode,
		MaxNodes:  opts.MaxNodes,
	})
	if err != nil {
		return SnapshotResult{}, err
	}

	mt.mu.Lock()
	epoch := mt.info.SnapshotEpoch
	if raw.URL != "" {
		mt.info.CommittedURL = raw.URL
	}
	if raw.Origin != "" {
		mt.info.Origin = raw.Origin
	}
	if raw.Title != "" {
		mt.info.Title = raw.Title
	}
	mt.mu.Unlock()

	snap, refMap := BuildSnapshot(raw, SnapshotBuildOptions{
		TabID:    opts.TabID,
		Epoch:    epoch,
		Mode:     opts.Mode,
		MaxNodes: opts.MaxNodes,
	}, mt.taint)

	mt.mu.Lock()
	mt.refs = refMap
	mt.refList = append([]DOMRef(nil), snap.Refs...)
	mt.info.UpdatedAt = time.Now().UTC()
	mt.mu.Unlock()

	if snap.HumanRequired {
		m.markHumanRequired(mt, snap.HumanReason)
	}
	return snap, nil
}

// Click verifies snapshotEpoch and dispatches a native trusted pointer click on ref.
func (m *Manager) Click(ctx context.Context, opts ClickOptions) error {
	mt, dr, err := m.resolveRefWithEpoch(opts.TabID, opts.Ref, opts.SnapshotEpoch)
	if err != nil {
		return err
	}
	if err := m.requireAgentInteractive(mt); err != nil {
		return err
	}
	drv, err := m.ensureDriver()
	if err != nil {
		return err
	}

	x := dr.Rect.X + dr.Rect.Width/2
	y := dr.Rect.Y + dr.Rect.Height/2
	btn := opts.Button
	if btn == "" {
		btn = "left"
	}
	cnt := opts.ClickCount
	if cnt <= 0 {
		cnt = 1
	}

	_ = drv.DispatchInput(ctx, mt.handle, TrustedInputEvent{Kind: "focus", NodeID: dr.BackendNodeID})
	return drv.DispatchInput(ctx, mt.handle, TrustedInputEvent{
		Kind:       "click",
		X:          x,
		Y:          y,
		Button:     btn,
		ClickCount: cnt,
		Modifiers:  opts.Modifiers,
		NodeID:     dr.BackendNodeID,
	})
}

// Type verifies snapshotEpoch, focuses ref, optionally clears it, types text, and optionally presses Enter.
func (m *Manager) Type(ctx context.Context, opts TypeOptions) error {
	mt, dr, err := m.resolveRefWithEpoch(opts.TabID, opts.Ref, opts.SnapshotEpoch)
	if err != nil {
		return err
	}
	if err := m.requireAgentInteractive(mt); err != nil {
		return err
	}
	drv, err := m.ensureDriver()
	if err != nil {
		return err
	}

	clearFirst := true
	if opts.ClearFirst != nil {
		clearFirst = *opts.ClearFirst
	}
	if err := drv.DispatchInput(ctx, mt.handle, TrustedInputEvent{Kind: "focus", NodeID: dr.BackendNodeID}); err != nil {
		return err
	}
	if clearFirst {
		_ = drv.DispatchInput(ctx, mt.handle, TrustedInputEvent{Kind: "clear", NodeID: dr.BackendNodeID})
	}
	if err := drv.DispatchInput(ctx, mt.handle, TrustedInputEvent{Kind: "type", NodeID: dr.BackendNodeID, Text: opts.Text}); err != nil {
		return err
	}
	if opts.Submit {
		return drv.DispatchInput(ctx, mt.handle, TrustedInputEvent{Kind: "key", Key: "Enter", NodeID: dr.BackendNodeID})
	}
	return nil
}

// Scroll scrolls the viewport or target ref element using a native wheel event.
func (m *Manager) Scroll(ctx context.Context, opts ScrollOptions) (ScrollResult, error) {
	mt, ok := m.lookupTab(opts.TabID)
	if !ok {
		return ScrollResult{}, ErrTabNotFound
	}
	if err := m.requireAgentInteractive(mt); err != nil {
		return ScrollResult{}, err
	}
	drv, err := m.ensureDriver()
	if err != nil {
		return ScrollResult{}, err
	}

	amount := opts.AmountPx
	if amount <= 0 {
		amount = 600
	}
	var dx, dy float64
	switch strings.ToLower(strings.TrimSpace(opts.Direction)) {
	case "up":
		dy = -float64(amount)
	case "left":
		dx = -float64(amount)
	case "right":
		dx = float64(amount)
	default:
		dy = float64(amount)
	}

	var x, y float64 = 100, 100
	var nodeID uint64
	if opts.Ref != "" {
		mt.mu.RLock()
		dr, found := mt.refs[opts.Ref]
		mt.mu.RUnlock()
		if !found {
			return ScrollResult{}, fmt.Errorf("%w: %s", ErrRefNotFound, opts.Ref)
		}
		x = dr.Rect.X + dr.Rect.Width/2
		y = dr.Rect.Y + dr.Rect.Height/2
		nodeID = dr.BackendNodeID
	}

	if err := drv.DispatchInput(ctx, mt.handle, TrustedInputEvent{
		Kind:   "wheel",
		X:      x,
		Y:      y,
		DeltaX: dx,
		DeltaY: dy,
		NodeID: nodeID,
	}); err != nil {
		return ScrollResult{}, err
	}

	res := ScrollResult{TabID: opts.TabID}
	if raw, err := drv.CaptureDOMAndAX(ctx, mt.handle, SnapshotOpts{Mode: "interactive", MaxNodes: 1}); err == nil {
		res.ScrollX = raw.ScrollX
		res.ScrollY = raw.ScrollY
		res.MaxScrollY = raw.MaxScrollY
	}
	return res, nil
}

// Screenshot captures a PNG frame from the engine. When opts.ForAgent is true (all MCP calls)
// OR opts.MaskSecrets is true, opaque #111318 boxes with #e05d5d borders are ALWAYS painted
// over every password and vault-tainted element rect.
func (m *Manager) Screenshot(ctx context.Context, opts ScreenshotOptions) (ScreenshotResult, error) {
	mt, ok := m.lookupTab(opts.TabID)
	if !ok {
		return ScreenshotResult{}, ErrTabNotFound
	}
	drv, err := m.ensureDriver()
	if err != nil {
		return ScreenshotResult{}, err
	}

	frame, err := drv.ReadFrame(ctx, mt.handle)
	if err != nil {
		return ScreenshotResult{}, err
	}

	rects := append([]Rect(nil), frame.SensitiveRects...)
	// Also union any tainted/password refs from our last snapshot in case a mutation moved/hid type.
	mt.mu.RLock()
	for _, r := range mt.refList {
		if (r.Tainted || strings.EqualFold(r.InputType, "password")) && r.Rect.Width > 0 && r.Rect.Height > 0 {
			rects = append(rects, r.Rect)
		}
	}
	var cropRect *Rect
	if opts.Ref != "" {
		if dr, found := mt.refs[opts.Ref]; found && dr.Rect.Width > 0 && dr.Rect.Height > 0 {
			rc := dr.Rect
			cropRect = &rc
		} else {
			mt.mu.RUnlock()
			return ScreenshotResult{}, fmt.Errorf("%w: %s", ErrRefNotFound, opts.Ref)
		}
	}
	mt.mu.RUnlock()

	pngBytes := frame.PNG
	maskedCount := 0
	if opts.ForAgent || opts.MaskSecrets {
		if len(rects) > 0 {
			masked, err := MaskScreenshotPNG(pngBytes, rects, frame.DPR)
			if err != nil {
				return ScreenshotResult{}, err
			}
			pngBytes = masked
			maskedCount = len(rects)
		}
	}

	w, h := frame.Width, frame.Height
	if cropRect != nil {
		cropped, cw, ch, err := CropScreenshotPNG(pngBytes, *cropRect, frame.DPR)
		if err != nil {
			return ScreenshotResult{}, err
		}
		pngBytes = cropped
		w, h = cw, ch
	}

	return ScreenshotResult{
		TabID:       opts.TabID,
		MIMEType:    "image/png",
		PNG:         pngBytes,
		DataBase64:  base64.StdEncoding.EncodeToString(pngBytes),
		Width:       w,
		Height:      h,
		MaskedRects: maskedCount,
	}, nil
}

// Console returns scrubbed console/error ring entries for a tab.
func (m *Manager) Console(_ context.Context, opts ConsoleOptions) ([]ConsoleEntry, error) {
	mt, ok := m.lookupTab(opts.TabID)
	if !ok {
		return nil, ErrTabNotFound
	}
	level := strings.ToLower(strings.TrimSpace(opts.Level))
	if level == "" {
		level = "all"
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 100
	}

	mt.mu.Lock()
	defer mt.mu.Unlock()

	out := make([]ConsoleEntry, 0, minInt(len(mt.console), limit))
	for _, e := range mt.console {
		if opts.SinceSeq > 0 && e.Seq <= opts.SinceSeq {
			continue
		}
		if level != "all" && !strings.EqualFold(e.Level, level) {
			continue
		}
		text, _ := mt.taint.Scrub(e.Text)
		e.Text = text
		out = append(out, e)
		if len(out) >= limit {
			break
		}
	}
	if opts.Clear {
		mt.console = nil
	}
	return out, nil
}

// Network handles inspecting sanitized network entries or configuring per-tab headers/block patterns.
func (m *Manager) Network(ctx context.Context, opts NetworkOptions) (NetworkResult, error) {
	mt, ok := m.lookupTab(opts.TabID)
	if !ok {
		return NetworkResult{}, ErrTabNotFound
	}
	action := strings.ToLower(strings.TrimSpace(opts.Action))
	if action == "" {
		action = "list"
	}

	switch action {
	case "list":
		limit := opts.Limit
		if limit <= 0 {
			limit = 100
		}
		mt.mu.RLock()
		n := len(mt.network)
		start := 0
		if n > limit {
			start = n - limit
		}
		out := make([]NetworkEntry, 0, n-start)
		for _, e := range mt.network[start:] {
			out = append(out, scrubNetworkEntry(mt.taint, e))
		}
		mt.mu.RUnlock()
		return NetworkResult{TabID: opts.TabID, Action: action, Entries: out}, nil

	case "detail":
		mt.mu.RLock()
		idx, found := mt.netByID[opts.RequestID]
		var entry NetworkEntry
		if found && idx < len(mt.network) {
			entry = scrubNetworkEntry(mt.taint, mt.network[idx])
		}
		mt.mu.RUnlock()
		if !found {
			return NetworkResult{}, fmt.Errorf("browser: network request %q not found", opts.RequestID)
		}
		return NetworkResult{TabID: opts.TabID, Action: action, Detail: &entry}, nil

	case "set_headers":
		drv, err := m.ensureDriver()
		if err != nil {
			return NetworkResult{}, err
		}
		mt.mu.Lock()
		mt.policy.ExtraHeaders = cloneMap(opts.Headers)
		mt.policy.EnforceTripwire = true
		pol := mt.policy
		mt.mu.Unlock()
		if err := drv.ConfigureNetwork(ctx, mt.handle, pol); err != nil {
			return NetworkResult{}, err
		}
		return NetworkResult{TabID: opts.TabID, Action: action, HeaderCount: len(pol.ExtraHeaders)}, nil

	case "block_patterns":
		drv, err := m.ensureDriver()
		if err != nil {
			return NetworkResult{}, err
		}
		mt.mu.Lock()
		mt.policy.BlockPatterns = append([]string(nil), opts.Patterns...)
		mt.policy.EnforceTripwire = true
		pol := mt.policy
		mt.mu.Unlock()
		if err := drv.ConfigureNetwork(ctx, mt.handle, pol); err != nil {
			return NetworkResult{}, err
		}
		return NetworkResult{TabID: opts.TabID, Action: action, BlockPatterns: pol.BlockPatterns}, nil

	default:
		return NetworkResult{}, fmt.Errorf("browser: unknown network action %q", action)
	}
}

// Eval evaluates JS (isolated SpiderMonkey compartment by default) and scrubs all output
// through the tab's Vault taint set.
func (m *Manager) Eval(ctx context.Context, tabID, expression string, isolatedWorld bool) (EvalOutcome, error) {
	mt, ok := m.lookupTab(tabID)
	if !ok {
		return EvalOutcome{}, ErrTabNotFound
	}
	drv, err := m.ensureDriver()
	if err != nil {
		return EvalOutcome{}, err
	}
	if mt.taint.HasSecrets() {
		isolatedWorld = true
	}
	out, err := drv.EvalJS(ctx, mt.handle, expression, isolatedWorld)
	if err != nil {
		return EvalOutcome{}, err
	}

	scrubbed := 0
	if out.Exception != "" {
		s, n := mt.taint.Scrub(out.Exception)
		out.Exception = s
		scrubbed += n
	}
	if out.Value != nil {
		val, n := scrubAny(mt.taint, out.Value)
		out.Value = val
		scrubbed += n
	}
	out.ScrubbedCount = scrubbed
	return out, nil
}

// FillLogin performs blind origin-verified Vault login autofill.
// Never accepts a caller-supplied URL; queries engine-authoritative CommittedState.
// Never returns the password.
func (m *Manager) FillLogin(ctx context.Context, caller string, opts FillLoginOptions) (FillLoginResult, error) {
	m.mu.RLock()
	v := m.vault
	m.mu.RUnlock()
	if v == nil {
		return FillLoginResult{}, ErrNoVault
	}

	mt, pwRef, err := m.resolveRefWithEpoch(opts.TabID, opts.PasswordRef, opts.SnapshotEpoch)
	if err != nil {
		return FillLoginResult{}, err
	}
	if caller != "ui" {
		if err := m.requireAgentInteractive(mt); err != nil {
			return FillLoginResult{}, err
		}
	}
	var userRef *DOMRef
	if opts.UsernameRef != "" {
		_, ur, err := m.resolveRefWithEpoch(opts.TabID, opts.UsernameRef, opts.SnapshotEpoch)
		if err != nil {
			return FillLoginResult{}, err
		}
		userRef = &ur
	}
	var submitRef *DOMRef
	if opts.SubmitRef != "" {
		_, sr, err := m.resolveRefWithEpoch(opts.TabID, opts.SubmitRef, opts.SnapshotEpoch)
		if err != nil {
			return FillLoginResult{}, err
		}
		submitRef = &sr
	}

	drv, err := m.ensureDriver()
	if err != nil {
		return FillLoginResult{}, err
	}

	// Authoritative engine origin verification (blocks cross-origin iframes and insecure HTTP).
	state, err := drv.CommittedState(ctx, mt.handle)
	if err != nil {
		return FillLoginResult{}, err
	}
	// Also bind target frame origin to the password ref's frameOrigin when captured.
	if pwRef.FrameOrigin != "" && state.TargetFrameOrigin == state.TopOrigin {
		state.TargetFrameOrigin = pwRef.FrameOrigin
	}
	verifiedOrigin, err := ValidateAutofillOrigin(state)
	if err != nil {
		v.RecordSecurityAudit("browser_fill_login", "denied", caller, "", opts.Credential, state.TopOrigin, err.Error())
		return FillLoginResult{}, err
	}

	// Also verify username ref isn't in a cross-origin frame!
	if userRef != nil && userRef.FrameOrigin != "" {
		uState := state
		uState.TargetFrameOrigin = userRef.FrameOrigin
		if _, uerr := ValidateAutofillOrigin(uState); uerr != nil {
			v.RecordSecurityAudit("browser_fill_login", "denied", caller, "", opts.Credential, userRef.FrameOrigin, uerr.Error())
			return FillLoginResult{}, uerr
		}
	}

	login, err := v.ResolveLoginForAutofill(opts.Credential, verifiedOrigin, caller)
	if err != nil {
		return FillLoginResult{}, err
	}

	// Register password taint BEFORE injecting into the engine!
	mt.taint.Add(login.CredentialID, login.CredentialName, login.Password, login.AllowedDomains)
	m.enableTripwire(ctx, drv, mt)

	// Fill username if ref provided and login has username.
	if userRef != nil && login.Username != "" {
		_ = drv.DispatchInput(ctx, mt.handle, TrustedInputEvent{Kind: "focus", NodeID: userRef.BackendNodeID})
		_ = drv.DispatchInput(ctx, mt.handle, TrustedInputEvent{Kind: "clear", NodeID: userRef.BackendNodeID})
		if err := drv.DispatchInput(ctx, mt.handle, TrustedInputEvent{Kind: "type", NodeID: userRef.BackendNodeID, Text: login.Username}); err != nil {
			return FillLoginResult{}, err
		}
	}

	// Inject password via native engine setter + mark node VAULT_TAINTED.
	if err := drv.FillSecretField(ctx, mt.handle, pwRef.BackendNodeID, login.Password, false); err != nil {
		return FillLoginResult{}, err
	}

	// Mark the password ref tainted in our cached snapshot immediately for screenshot masking.
	mt.mu.Lock()
	if dr, ok := mt.refs[pwRef.Ref]; ok {
		dr.Tainted = true
		dr.Value = redactedVaultValue
		mt.refs[pwRef.Ref] = dr
	}
	for i := range mt.refList {
		if mt.refList[i].Ref == pwRef.Ref {
			mt.refList[i].Tainted = true
			mt.refList[i].Value = redactedVaultValue
		}
	}
	mt.info.HasTaintedFields = true
	mt.lastLoginCredID = login.CredentialID
	mt.linkedAuthCodeID = login.LinkedAuthCodeID
	mt.linkedOrigin = verifiedOrigin
	mt.mu.Unlock()

	submitted := false
	if submitRef != nil {
		x := submitRef.Rect.X + submitRef.Rect.Width/2
		y := submitRef.Rect.Y + submitRef.Rect.Height/2
		if err := drv.DispatchInput(ctx, mt.handle, TrustedInputEvent{
			Kind:   "click",
			X:      x,
			Y:      y,
			Button: "left",
			NodeID: submitRef.BackendNodeID,
		}); err == nil {
			submitted = true
		}
	}

	m.emitChanged()
	return FillLoginResult{
		Filled:        true,
		CredentialID:  login.CredentialID,
		MatchedDomain: login.MatchedDomain,
		Submitted:     submitted,
	}, nil
}

// FillAuthCode performs blind origin-verified Vault TOTP autofill.
// Never accepts a caller-supplied URL and NEVER returns the TOTP seed or generated code.
func (m *Manager) FillAuthCode(ctx context.Context, caller string, opts FillAuthCodeOptions) (FillAuthCodeResult, error) {
	m.mu.RLock()
	v := m.vault
	m.mu.RUnlock()
	if v == nil {
		return FillAuthCodeResult{}, ErrNoVault
	}

	mt, codeRef, err := m.resolveRefWithEpoch(opts.TabID, opts.CodeRef, opts.SnapshotEpoch)
	if err != nil {
		return FillAuthCodeResult{}, err
	}
	if caller != "ui" {
		if err := m.requireAgentInteractive(mt); err != nil {
			return FillAuthCodeResult{}, err
		}
	}
	var submitRef *DOMRef
	if opts.SubmitRef != "" {
		_, sr, err := m.resolveRefWithEpoch(opts.TabID, opts.SubmitRef, opts.SnapshotEpoch)
		if err != nil {
			return FillAuthCodeResult{}, err
		}
		submitRef = &sr
	}

	drv, err := m.ensureDriver()
	if err != nil {
		return FillAuthCodeResult{}, err
	}

	state, err := drv.CommittedState(ctx, mt.handle)
	if err != nil {
		return FillAuthCodeResult{}, err
	}
	if codeRef.FrameOrigin != "" && state.TargetFrameOrigin == state.TopOrigin {
		state.TargetFrameOrigin = codeRef.FrameOrigin
	}
	verifiedOrigin, err := ValidateAutofillOrigin(state)
	if err != nil {
		v.RecordSecurityAudit("browser_fill_auth_code", "denied", caller, "", opts.Credential, state.TopOrigin, err.Error())
		return FillAuthCodeResult{}, err
	}

	query := strings.TrimSpace(opts.Credential)
	if query == "" {
		mt.mu.RLock()
		if mt.linkedAuthCodeID != "" && strings.EqualFold(mt.linkedOrigin, verifiedOrigin) {
			query = mt.linkedAuthCodeID
		}
		mt.mu.RUnlock()
	}

	minRem := opts.MinRemainingSeconds
	if minRem <= 0 {
		minRem = 5
	}
	res, err := v.GetAuthCode(ctx, query, verifiedOrigin, caller, minRem)
	if err != nil {
		return FillAuthCodeResult{}, err
	}

	// Enforce strict domain binding even for domainless auth_code credentials
	// (e.g., otpauth:// imports linked via LinkedAuthCodeID).
	dm := v.ResolveForDomain(verifiedOrigin)
	originAllowed := false
	for _, a := range dm.AuthCodes {
		if a.ID == res.CredentialID {
			originAllowed = true
			break
		}
	}
	if !originAllowed {
		for _, pw := range dm.Passwords {
			if pw.LinkedAuthCodeID == res.CredentialID {
				originAllowed = true
				break
			}
		}
	}
	if !originAllowed {
		mt.mu.RLock()
		if mt.linkedAuthCodeID == res.CredentialID && strings.EqualFold(mt.linkedOrigin, verifiedOrigin) {
			originAllowed = true
		}
		mt.mu.RUnlock()
	}
	if !originAllowed {
		v.RecordSecurityAudit("browser_fill_auth_code", "denied", caller, res.CredentialID, res.Name, verifiedOrigin, vault.ErrDomainMismatch.Error())
		return FillAuthCodeResult{}, vault.ErrDomainMismatch
	}

	// Register the live TOTP code in the tab's taint set before injecting!
	allowedDomains := []string{}
	if u, err := url.Parse(verifiedOrigin); err == nil && u.Hostname() != "" {
		allowedDomains = append(allowedDomains, u.Hostname())
	}
	mt.taint.Add(res.CredentialID, res.Name, res.Code, allowedDomains)
	m.enableTripwire(ctx, drv, mt)

	if err := drv.FillSecretField(ctx, mt.handle, codeRef.BackendNodeID, res.Code, false); err != nil {
		return FillAuthCodeResult{}, err
	}

	mt.mu.Lock()
	if dr, ok := mt.refs[codeRef.Ref]; ok {
		dr.Tainted = true
		dr.Value = redactedVaultValue
		mt.refs[codeRef.Ref] = dr
	}
	for i := range mt.refList {
		if mt.refList[i].Ref == codeRef.Ref {
			mt.refList[i].Tainted = true
			mt.refList[i].Value = redactedVaultValue
		}
	}
	mt.info.HasTaintedFields = true
	mt.mu.Unlock()

	submitted := false
	if submitRef != nil {
		x := submitRef.Rect.X + submitRef.Rect.Width/2
		y := submitRef.Rect.Y + submitRef.Rect.Height/2
		if err := drv.DispatchInput(ctx, mt.handle, TrustedInputEvent{
			Kind:   "click",
			X:      x,
			Y:      y,
			Button: "left",
			NodeID: submitRef.BackendNodeID,
		}); err == nil {
			submitted = true
		}
	}

	v.RecordSecurityAudit("browser_fill_auth_code", "ok", caller, res.CredentialID, res.Name, verifiedOrigin, fmt.Sprintf("expiresIn=%ds", res.ExpiresInSeconds))
	m.emitChanged()
	return FillAuthCodeResult{
		Filled:           true,
		CredentialID:     res.CredentialID,
		ExpiresInSeconds: res.ExpiresInSeconds,
		Submitted:        submitted,
	}, nil
}

// FillLoginUI performs 1-click UI login autofill by automatically detecting the password,
// username, and submit refs from the active page snapshot.
func (m *Manager) FillLoginUI(ctx context.Context, tabID, credential string) (FillLoginResult, error) {
	snap, err := m.Snapshot(ctx, SnapshotOptions{TabID: tabID, Mode: "interactive", MaxNodes: 400})
	if err != nil {
		return FillLoginResult{}, err
	}
	userRef, pwRef, submitRef := detectLoginRefs(snap.Refs)
	if pwRef == "" {
		return FillLoginResult{}, fmt.Errorf("%w: no password input field detected on current page", ErrRefNotFound)
	}
	return m.FillLogin(ctx, "ui", FillLoginOptions{
		TabID:         tabID,
		UsernameRef:   userRef,
		PasswordRef:   pwRef,
		SnapshotEpoch: snap.SnapshotEpoch,
		Credential:    credential,
		SubmitRef:     submitRef,
	})
}

// FillAuthCodeUI performs 1-click UI TOTP autofill by automatically detecting the OTP input ref.
func (m *Manager) FillAuthCodeUI(ctx context.Context, tabID, credential string) (FillAuthCodeResult, error) {
	snap, err := m.Snapshot(ctx, SnapshotOptions{TabID: tabID, Mode: "interactive", MaxNodes: 400})
	if err != nil {
		return FillAuthCodeResult{}, err
	}
	codeRef, submitRef := detectAuthCodeRefs(snap.Refs)
	if codeRef == "" {
		return FillAuthCodeResult{}, fmt.Errorf("%w: no verification code input field detected on current page", ErrRefNotFound)
	}
	return m.FillAuthCode(ctx, "ui", FillAuthCodeOptions{
		TabID:               tabID,
		CodeRef:             codeRef,
		SnapshotEpoch:       snap.SnapshotEpoch,
		Credential:          credential,
		MinRemainingSeconds: 5,
		SubmitRef:           submitRef,
	})
}

// SetInputMode toggles between Agent and Human input control for a tab.
func (m *Manager) SetInputMode(tabID string, mode InputMode) (TabInfo, error) {
	mt, ok := m.lookupTab(tabID)
	if !ok {
		return TabInfo{}, ErrTabNotFound
	}
	switch mode {
	case InputModeAgent, InputModeHuman:
	default:
		return TabInfo{}, fmt.Errorf("browser: invalid input mode %q", mode)
	}
	mt.mu.Lock()
	mt.info.InputMode = mode
	mt.info.UpdatedAt = time.Now().UTC()
	mt.mu.Unlock()
	m.emitChanged()
	return m.snapshotTabInfo(mt), nil
}

// ResumeAgent clears StateAwaitingHuman and returns the tab to Agent input mode.
func (m *Manager) ResumeAgent(tabID string) (TabInfo, error) {
	mt, ok := m.lookupTab(tabID)
	if !ok {
		return TabInfo{}, ErrTabNotFound
	}
	mt.mu.Lock()
	if mt.info.State == StateAwaitingHuman {
		mt.info.State = StateActive
		mt.info.HumanReason = ""
	}
	mt.info.InputMode = InputModeAgent
	mt.info.SnapshotEpoch++
	mt.info.UpdatedAt = time.Now().UTC()
	mt.mu.Unlock()
	m.emitChanged()
	return m.snapshotTabInfo(mt), nil
}

// SetNativeWindowVisible toggles or focuses the engine's native OS window (when supported by the driver).
func (m *Manager) SetNativeWindowVisible(ctx context.Context, tabID string, visible bool) error {
	mt, ok := m.lookupTab(tabID)
	if !ok {
		return ErrTabNotFound
	}
	drv, err := m.ensureDriver()
	if err != nil {
		return err
	}
	if err := drv.SetNativeWindowVisible(ctx, mt.handle, visible); err != nil {
		return err
	}
	mt.mu.Lock()
	mt.info.NativeWindowOpen = visible
	mt.info.UpdatedAt = time.Now().UTC()
	mt.mu.Unlock()
	m.emitChanged()
	return nil
}

// SyncEmbeddedBounds updates the native DIP overlay bounds and visibility for an embedded CEF tab.
func (m *Manager) SyncEmbeddedBounds(tabID, windowID string, bounds EmbeddedBounds) error {
	mt, ok := m.lookupTab(tabID)
	if !ok {
		return ErrTabNotFound
	}
	m.mu.RLock()
	drv := m.driver
	m.mu.RUnlock()
	if drv == nil {
		return ErrEngineUnavailable
	}
	ec, ok := drv.(EmbeddedController)
	if !ok || !ec.IsEmbedded() {
		return fmt.Errorf("%w: active engine does not support embedded views", ErrEngineUnavailable)
	}
	if err := ec.SyncEmbeddedBounds(mt.handle, windowID, bounds); err != nil {
		return err
	}
	if bounds.Width > 0 && bounds.Height > 0 {
		mt.mu.Lock()
		mt.info.Width = bounds.Width
		mt.info.Height = bounds.Height
		mt.mu.Unlock()
	}
	return nil
}

// ToggleDevTools opens or closes Chromium DevTools for an embedded CEF tab.
func (m *Manager) ToggleDevTools(tabID string) error {
	mt, ok := m.lookupTab(tabID)
	if !ok {
		return ErrTabNotFound
	}
	m.mu.RLock()
	drv := m.driver
	m.mu.RUnlock()
	if drv == nil {
		return ErrEngineUnavailable
	}
	ec, ok := drv.(EmbeddedController)
	if !ok || !ec.IsEmbedded() {
		return fmt.Errorf("%w: active engine does not support embedded DevTools", ErrEngineUnavailable)
	}
	return ec.ToggleDevTools(mt.handle)
}

// Close shuts down the event pump and managed engine driver.
func (m *Manager) Close() error {
	if !m.closed.CompareAndSwap(false, true) {
		return nil
	}
	m.mu.Lock()
	cancel := m.eventCancel
	m.eventCancel = nil
	drv := m.driver
	own := m.driverOwn
	m.driver = nil
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if drv != nil && own {
		_ = drv.Close()
	}
	return nil
}

func (m *Manager) enableTripwire(ctx context.Context, drv EngineDriver, mt *managedTab) {
	mt.mu.Lock()
	need := !mt.policy.EnforceTripwire
	if need {
		mt.policy.EnforceTripwire = true
	}
	pol := mt.policy
	handle := mt.handle
	mt.mu.Unlock()
	if need {
		_ = drv.ConfigureNetwork(ctx, handle, pol)
	}
}

func (m *Manager) lookupTab(tabID string) (*managedTab, bool) {
	m.mu.RLock()
	mt, ok := m.tabs[tabID]
	m.mu.RUnlock()
	return mt, ok
}

func (m *Manager) resolveRefWithEpoch(tabID, ref string, epoch uint64) (*managedTab, DOMRef, error) {
	mt, ok := m.lookupTab(tabID)
	if !ok {
		return nil, DOMRef{}, ErrTabNotFound
	}
	mt.mu.RLock()
	curEpoch := mt.info.SnapshotEpoch
	dr, found := mt.refs[ref]
	mt.mu.RUnlock()

	if epoch > 0 && curEpoch != epoch {
		return nil, DOMRef{}, fmt.Errorf("%w: expected %d, current %d", ErrStaleSnapshot, epoch, curEpoch)
	}
	if !found {
		return nil, DOMRef{}, fmt.Errorf("%w: %s", ErrRefNotFound, ref)
	}
	return mt, dr, nil
}

func (m *Manager) requireAgentInteractive(mt *managedTab) error {
	mt.mu.RLock()
	state := mt.info.State
	reason := mt.info.HumanReason
	mt.mu.RUnlock()
	if state == StateAwaitingHuman {
		return fmt.Errorf("%w: %s", ErrHumanRequired, reason)
	}
	if state == StateCrashed {
		return fmt.Errorf("%w: renderer crashed; call browser_navigate(reload)", ErrEngineUnavailable)
	}
	return nil
}

func (m *Manager) markHumanRequired(mt *managedTab, reason string) {
	if reason == "" {
		reason = "captcha_or_sso_gate"
	}
	mt.mu.Lock()
	already := mt.info.State == StateAwaitingHuman && mt.info.HumanReason == reason
	mt.info.State = StateAwaitingHuman
	mt.info.HumanReason = reason
	mt.info.InputMode = InputModeHuman
	mt.info.UpdatedAt = time.Now().UTC()
	tabID := mt.info.TabID
	urlStr := mt.info.CommittedURL
	mt.mu.Unlock()

	if !already {
		m.emitEvent(BrowserEvent{
			Type: "human_required",
			HumanRequired: &HumanRequiredEvent{
				TabID:  tabID,
				URL:    urlStr,
				Reason: reason,
			},
		})
		m.emitChanged()
		if !m.isHeadless() {
			m.mu.RLock()
			drv := m.driver
			m.mu.RUnlock()
			if drv != nil && (drv.EngineName() == "chromium" || drv.EngineName() == "chromium-cef") {
				mt.mu.RLock()
				h := mt.handle
				mt.mu.RUnlock()
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					_ = drv.SetNativeWindowVisible(ctx, h, true)
				}()
			}
		}
	}
}

func (m *Manager) refreshVaultMatches(mt *managedTab) *vault.DomainMatchResult {
	m.mu.RLock()
	v := m.vault
	m.mu.RUnlock()
	if v == nil {
		return nil
	}
	mt.mu.RLock()
	rawURL := mt.info.CommittedURL
	mt.mu.RUnlock()
	if rawURL == "" {
		return nil
	}
	res := v.ResolveForDomain(rawURL)
	mt.mu.Lock()
	mt.info.VaultMatches = &res
	mt.mu.Unlock()
	return &res
}

func (m *Manager) snapshotTabInfo(mt *managedTab) TabInfo {
	mt.mu.RLock()
	cp := mt.info
	if mt.info.VaultMatches != nil {
		vm := *mt.info.VaultMatches
		cp.VaultMatches = &vm
	}
	mt.mu.RUnlock()
	return cp
}

func (m *Manager) emitChanged() {
	m.emitEvent(BrowserEvent{
		Type: "changed",
		Tabs: m.ListTabs(),
	})
}

func (m *Manager) emitEvent(ev BrowserEvent) {
	m.mu.RLock()
	fn := m.onEvent
	m.mu.RUnlock()
	if fn != nil {
		fn(ev)
	}
}

func detectLoginRefs(refs []DOMRef) (userRef, pwRef, submitRef string) {
	for _, r := range refs {
		if r.Tag != "input" && r.Tag != "button" {
			continue
		}
		ac := strings.ToLower(r.Autocomplete)
		it := strings.ToLower(r.InputType)
		nm := strings.ToLower(r.Name + " " + r.Label + " " + r.Placeholder)
		if pwRef == "" && (it == "password" || ac == "current-password" || ac == "new-password") {
			pwRef = r.Ref
			continue
		}
		if userRef == "" && r.Tag == "input" && it != "password" && it != "submit" && it != "button" && it != "hidden" && it != "checkbox" {
			if it == "email" || ac == "username" || ac == "email" ||
				strings.Contains(nm, "user") || strings.Contains(nm, "email") || strings.Contains(nm, "login") {
				userRef = r.Ref
				continue
			}
		}
		if submitRef == "" && (r.Tag == "button" || it == "submit") {
			if strings.Contains(nm, "sign in") || strings.Contains(nm, "log in") || strings.Contains(nm, "login") || strings.Contains(nm, "submit") || it == "submit" {
				submitRef = r.Ref
			}
		}
	}
	return userRef, pwRef, submitRef
}

func detectAuthCodeRefs(refs []DOMRef) (codeRef, submitRef string) {
	for _, r := range refs {
		ac := strings.ToLower(r.Autocomplete)
		it := strings.ToLower(r.InputType)
		nm := strings.ToLower(r.Name + " " + r.Label + " " + r.Placeholder)
		if codeRef == "" && r.Tag == "input" && it != "password" && it != "submit" && it != "button" && it != "hidden" {
			if ac == "one-time-code" ||
				strings.Contains(nm, "otp") || strings.Contains(nm, "totp") ||
				strings.Contains(nm, "code") || strings.Contains(nm, "2fa") ||
				strings.Contains(nm, "mfa") || strings.Contains(nm, "authenticator") {
				codeRef = r.Ref
				continue
			}
		}
		if submitRef == "" && (r.Tag == "button" || it == "submit") {
			if strings.Contains(nm, "verify") || strings.Contains(nm, "confirm") || strings.Contains(nm, "submit") || strings.Contains(nm, "continue") || it == "submit" {
				submitRef = r.Ref
			}
		}
	}
	if codeRef == "" {
		for _, r := range refs {
			it := strings.ToLower(r.InputType)
			if r.Tag == "input" && (it == "text" || it == "tel" || it == "number" || it == "") {
				codeRef = r.Ref
				break
			}
		}
	}
	return codeRef, submitRef
}

func scrubNetworkEntry(t *TabTaintSet, e NetworkEntry) NetworkEntry {
	cp := e
	cp.URL, _ = t.Scrub(e.URL)
	cp.RequestBody, _ = t.Scrub(e.RequestBody)
	cp.ResponseBody, _ = t.Scrub(e.ResponseBody)
	cp.RequestHeaders, _ = t.ScrubMap(e.RequestHeaders)
	cp.ResponseHeaders, _ = t.ScrubMap(e.ResponseHeaders)
	return cp
}

func scrubAny(t *TabTaintSet, v any) (any, int) {
	if v == nil || !t.HasSecrets() {
		return v, 0
	}
	switch val := v.(type) {
	case string:
		return t.Scrub(val)
	case []byte:
		s, n := t.Scrub(string(val))
		return s, n
	default:
		raw, err := json.Marshal(val)
		if err != nil {
			return v, 0
		}
		scrubbed, n := t.Scrub(string(raw))
		if n == 0 {
			return v, 0
		}
		var out any
		if err := json.Unmarshal([]byte(scrubbed), &out); err != nil {
			return scrubbed, n
		}
		return out, n
	}
}

func normalizeConsoleLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "error", "err", "exception":
		return "error"
	case "warn", "warning":
		return "warn"
	case "debug":
		return "debug"
	default:
		return "info"
	}
}

func cloneMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func nonZeroTime(t time.Time) time.Time {
	if t.IsZero() {
		return time.Now().UTC()
	}
	return t
}

func generateTabID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("tab_%d", time.Now().UnixNano())
	}
	return "tab_" + hex.EncodeToString(b[:])
}
