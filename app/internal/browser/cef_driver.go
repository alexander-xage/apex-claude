package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// EmbeddedBounds describes the logical DIP viewport rectangle and visibility
// of a native in-pane embedded Chromium overlay view inside a host shell window.
type EmbeddedBounds struct {
	X       int  `json:"x"`
	Y       int  `json:"y"`
	Width   int  `json:"width"`
	Height  int  `json:"height"`
	Visible bool `json:"visible"`
}

// CEFBackend is the pure-Go seam implemented by the host's CEF C-API bridge
// (app/cefhost_adapter.go). Keeping this interface free of cgo allows
// `go test -race ./internal/browser/...` to run without the CEF SDK.
type CEFBackend interface {
	CreateEmbeddedTab(ctx context.Context, tabID, windowID, profile, initialURL string, bounds EmbeddedBounds) error
	SyncEmbeddedBounds(tabID, windowID string, bounds EmbeddedBounds) error
	CloseEmbeddedTab(ctx context.Context, tabID string) error
	FocusEmbeddedTab(tabID string) error
	ToggleDevTools(tabID string) error
	SendDevToolsMessage(tabID string, rawJSON []byte) error
	SetCallbacks(cb CEFCallbacks)
}

// CEFCallbacks carries asynchronous events and synchronous pre-flight
// network-layer policy hooks from the CEF backend back into ChromiumCEFDriver.
type CEFCallbacks struct {
	OnDevToolsMessage    func(tabID string, rawJSON []byte)
	OnNavigation         func(tabID, rawURL, title string)
	OnTabClosed          func(tabID string)
	OnBeforeResourceLoad func(tabID, rawURL, method string, isNavigation bool) (blocked bool, reason string)
}

// CEFDriverConfig configures a ChromiumCEFDriver instance.
type CEFDriverConfig struct {
	Backend         CEFBackend
	BlockedPorts    []int
	DefaultWindowID string
	CheckOutbound   func(tabID, url, method, body string, headers map[string]string) (blocked bool, reason string)
}

type pendingCEFResponse struct {
	tabID string
	ch    chan cdpMessage
}

// ChromiumCEFDriver drives embedded in-pane Chromium tabs via CEF's in-process
// DevTools message pipe with zero open TCP debugging ports.
//
// Security architecture (reusing ChromiumCDPDriver primitives):
//   - C-level OnBeforeResourceLoad blocks SSRF targets, non-http(s) schemes,
//     external->private/loopback loads, BlockPatterns, CheckOutbound, and
//     BlockedPorts (ApexCode's loopback RPC server) BEFORE Chromium sends a byte.
//   - Per-tab CDP Fetch.enable interception reinforces SSRF/exfil/header/pattern
//     checks with full request postData and headers.
//   - Closure-encapsulated V8 isolated world (chromiumIsolatedInitJS,
//     grantUniveralAccess: false) with private WeakSet taint tracking,
//     non-configurable value getters, and guarded FormData.
//   - Authoritative committed URL and securityOrigin from CDP Page.getFrameTree.
//   - ReadFrame fails closed if sensitive-rect capture fails.
type ChromiumCEFDriver struct {
	cfg             CEFDriverConfig
	backend         CEFBackend
	blockedPorts    []int
	defaultWindowID string

	mu            sync.RWMutex
	pending       map[uint64]pendingCEFResponse
	tabsByID      map[string]*chromiumTab
	childSessions map[string]*chromiumTab // child/OOPIF/worker CDP sessionId -> owning tab
	tabWindows    map[string]string       // tabID -> windowID
	tabBounds     map[string]EmbeddedBounds
	pendingNav    map[string]string       // tabID -> explicit NavGoto target URL in flight

	nextID       atomic.Uint64
	eventsMu     sync.RWMutex
	eventsClosed bool
	events       chan EngineEvent
	closed       atomic.Bool
}

// NewChromiumCEFDriver constructs a ChromiumCEFDriver wired to cfg.Backend and
// registers its CEFCallbacks immediately.
func NewChromiumCEFDriver(cfg CEFDriverConfig) (*ChromiumCEFDriver, error) {
	if cfg.Backend == nil {
		return nil, fmt.Errorf("%w: CEF backend is nil", ErrEngineUnavailable)
	}
	winID := strings.TrimSpace(cfg.DefaultWindowID)
	if winID == "" {
		winID = "main"
	}
	ports := make([]int, 0, len(cfg.BlockedPorts))
	for _, p := range cfg.BlockedPorts {
		if p > 0 {
			ports = append(ports, p)
		}
	}

	d := &ChromiumCEFDriver{
		cfg:             cfg,
		backend:         cfg.Backend,
		blockedPorts:    ports,
		defaultWindowID: winID,
		pending:         make(map[uint64]pendingCEFResponse),
		tabsByID:        make(map[string]*chromiumTab),
		childSessions:   make(map[string]*chromiumTab),
		tabWindows:      make(map[string]string),
		tabBounds:       make(map[string]EmbeddedBounds),
		pendingNav:      make(map[string]string),
		events:          make(chan EngineEvent, 512),
	}

	cfg.Backend.SetCallbacks(CEFCallbacks{
		OnDevToolsMessage:    d.handleDevToolsMessage,
		OnNavigation:         d.handleNavigation,
		OnTabClosed:          d.handleTabClosed,
		OnBeforeResourceLoad: d.handleBeforeResourceLoad,
	})
	return d, nil
}

func (d *ChromiumCEFDriver) EngineName() string { return "chromium-cef" }

func (d *ChromiumCEFDriver) IsEmbedded() bool { return true }

func (d *ChromiumCEFDriver) Events() <-chan EngineEvent { return d.events }

func (d *ChromiumCEFDriver) emit(ev EngineEvent) {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	d.eventsMu.RLock()
	defer d.eventsMu.RUnlock()
	if d.eventsClosed {
		return
	}
	select {
	case d.events <- ev:
	default:
	}
}

// normalizeHostForIPCheck strips trailing dot, IPv6 brackets, and any RFC 4007 zone ID (%...).
// It also reports whether a zone ID was present.
func normalizeHostForIPCheck(rawHost string) (clean string, hasZone bool) {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rawHost), "."))
	h = strings.TrimPrefix(strings.TrimSuffix(h, "]"), "[")
	if idx := strings.IndexByte(h, '%'); idx >= 0 {
		return h[:idx], true
	}
	return h, false
}

// extractEmbeddedIPv4 extracts the IPv4 address from both IPv4-mapped (::ffff:a.b.c.d)
// and deprecated IPv4-compatible (::a.b.c.d, excluding :: and ::1) IPv6 addresses.
func extractEmbeddedIPv4(ip net.IP) net.IP {
	if ip == nil {
		return nil
	}
	if v4 := ip.To4(); v4 != nil {
		return v4
	}
	if len(ip) == net.IPv6len {
		allZeroPrefix := true
		for i := 0; i < 12; i++ {
			if ip[i] != 0 {
				allZeroPrefix = false
				break
			}
		}
		if allZeroPrefix && !ip.IsUnspecified() && !ip.IsLoopback() {
			return net.IPv4(ip[12], ip[13], ip[14], ip[15])
		}
	}
	return nil
}

// isBlockedLoopbackPort checks whether rawURL targets a loopback or unspecified
// host (including *.localhost, decimal/hex/octal/short IPv4, IPv4-mapped/compatible
// IPv6, and IPv6 zone-ID variants) on any port in blockedPorts.
func isBlockedLoopbackPort(rawURL string, blockedPorts []int) bool {
	if len(blockedPorts) == 0 {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host, _ := normalizeHostForIPCheck(u.Hostname())
	if host == "" {
		return false
	}

	isLocal := host == "localhost" || strings.HasSuffix(host, ".localhost") || IsLoopbackHost(host)
	if !isLocal {
		ip := net.ParseIP(host)
		if ip == nil {
			ip = parseIPv4Lenient(host)
		}
		if ip != nil {
			if v4 := extractEmbeddedIPv4(ip); v4 != nil {
				isLocal = v4.IsLoopback() || v4.IsUnspecified()
			} else {
				isLocal = ip.IsLoopback() || ip.IsUnspecified()
			}
		}
	}
	if !isLocal {
		return false
	}

	port := 0
	if portStr := u.Port(); portStr != "" {
		p, err := strconv.Atoi(portStr)
		if err != nil || p <= 0 {
			return false
		}
		port = p
	} else {
		switch strings.ToLower(u.Scheme) {
		case "http", "ws":
			port = 80
		case "https", "wss":
			port = 443
		}
	}
	if port <= 0 {
		return false
	}
	for _, bp := range blockedPorts {
		if bp > 0 && port == bp {
			return true
		}
	}
	return false
}

// isLocalOrPrivateHost handles *.localhost, zone-ID-stripped IPv6, lenient IPv4,
// and IPv4-mapped / IPv4-compatible IPv6 forms for external-origin SSRF enforcement.
func isLocalOrPrivateHost(host string) bool {
	h, _ := normalizeHostForIPCheck(host)
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || IsLoopbackHost(h) {
		return true
	}
	ip := net.ParseIP(h)
	if ip == nil {
		ip = parseIPv4Lenient(h)
	}
	if ip == nil {
		return false
	}
	if v4 := extractEmbeddedIPv4(ip); v4 != nil {
		return v4.IsLoopback() || v4.IsUnspecified() || v4.IsPrivate() || isBlockedMetadataIP(v4)
	}
	return ip.IsLoopback() || ip.IsUnspecified() || ip.IsPrivate() || isBlockedMetadataIP(ip)
}

// isExternalPublicCEFOrigin extends isExternalPublicOrigin to treat *.localhost
// origins as local rather than external public origins.
func isExternalPublicCEFOrigin(origin string) bool {
	if !isExternalPublicOrigin(origin) {
		return false
	}
	if u, err := url.Parse(strings.TrimSpace(origin)); err == nil {
		if h := u.Hostname(); h != "" && isLocalOrPrivateHost(h) {
			return false
		}
	}
	return true
}

func urlsMatchForNav(a, b string) bool {
	ua, err := url.Parse(strings.TrimSpace(a))
	if err != nil || ua.Host == "" {
		return false
	}
	ub, err := url.Parse(strings.TrimSpace(b))
	if err != nil || ub.Host == "" {
		return false
	}
	schemeA := strings.ToLower(ua.Scheme)
	schemeB := strings.ToLower(ub.Scheme)
	if schemeA != schemeB {
		return false
	}
	normPort := func(scheme, port string) string {
		if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
			return ""
		}
		return port
	}
	if !strings.EqualFold(ua.Hostname(), ub.Hostname()) || normPort(schemeA, ua.Port()) != normPort(schemeB, ub.Port()) {
		return false
	}
	pathA := ua.EscapedPath()
	if pathA == "" {
		pathA = "/"
	}
	pathB := ub.EscapedPath()
	if pathB == "" {
		pathB = "/"
	}
	return pathA == pathB && ua.RawQuery == ub.RawQuery
}

func validateCEFURL(rawURL, tabOrigin string, blockedPorts []int, isOutbound bool) error {
	if isBlockedLoopbackPort(rawURL, blockedPorts) {
		return fmt.Errorf("%w: access to host loopback RPC port is blocked", ErrBlockedURL)
	}
	if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil {
		rawHost := u.Hostname()
		if rawHost != "" {
			cleanHost, hasZone := normalizeHostForIPCheck(rawHost)
			if hasZone {
				return fmt.Errorf("%w: IPv6 zone ID in host %q is blocked by SSRF policy", ErrBlockedURL, rawHost)
			}
			if ip := net.ParseIP(cleanHost); ip != nil {
				if v4 := extractEmbeddedIPv4(ip); v4 != nil {
					if v4.IsUnspecified() || isBlockedMetadataIP(v4) {
						return fmt.Errorf("%w: IP %q is blocked by SSRF policy", ErrBlockedURL, rawHost)
					}
				}
			}
		}
	}
	if err := validateChromiumURL(rawURL, tabOrigin, 0, isOutbound); err != nil {
		return err
	}
	if isOutbound && isExternalPublicCEFOrigin(tabOrigin) {
		if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil {
			host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
			if host != "" && isLocalOrPrivateHost(host) {
				return fmt.Errorf("%w: external origin %q cannot access private/loopback host %q", ErrBlockedURL, tabOrigin, host)
			}
		}
	}
	return nil
}

func (d *ChromiumCEFDriver) resolveTab(tab TabHandle) (*chromiumTab, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if ct, ok := d.tabsByID[tab.ID]; ok {
		return ct, nil
	}
	if tab.Context != "" {
		if ct, ok := d.tabsByID[tab.Context]; ok {
			return ct, nil
		}
	}
	return nil, ErrTabNotFound
}

func (d *ChromiumCEFDriver) lookupTabByID(tabID string) *chromiumTab {
	if tabID == "" {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.tabsByID[tabID]
}

func (d *ChromiumCEFDriver) failPendingForTabLocked(tabID string) {
	for id, p := range d.pending {
		if p.tabID == tabID {
			close(p.ch)
			delete(d.pending, id)
		}
	}
}

func (d *ChromiumCEFDriver) send(ctx context.Context, ct *chromiumTab, sessionID, method string, params, out any) error {
	if d.closed.Load() {
		return ErrEngineUnavailable
	}
	if ct == nil {
		return ErrTabNotFound
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), chromiumCommandTimeout)
		defer cancel()
	}

	id := d.nextID.Add(1)
	ch := make(chan cdpMessage, 1)

	d.mu.Lock()
	if d.closed.Load() {
		d.mu.Unlock()
		return ErrEngineUnavailable
	}
	d.pending[id] = pendingCEFResponse{tabID: ct.tabID, ch: ch}
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.pending, id)
		d.mu.Unlock()
	}()

	payload, err := json.Marshal(cdpCommand{
		ID:        id,
		SessionID: sessionID,
		Method:    method,
		Params:    params,
	})
	if err != nil {
		return err
	}

	if err := d.backend.SendDevToolsMessage(ct.tabID, payload); err != nil {
		return fmt.Errorf("%w: CEF DevTools send %s: %v", ErrEngineUnavailable, method, err)
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return ErrEngineUnavailable
		}
		if resp.Error != nil {
			return resp.Error
		}
		if out != nil && len(resp.Result) > 0 && string(resp.Result) != "null" {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("browser: decode CEF CDP %s result: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// handleBeforeResourceLoad runs synchronously inside CEF's C-level resource
// request handler before Chromium initiates any network connection.
// Must never call SendDevToolsMessage or block on network I/O.
func (d *ChromiumCEFDriver) handleBeforeResourceLoad(tabID, rawURL, method string, isNavigation bool) (bool, string) {
	if d.closed.Load() {
		return true, "driver_closed"
	}

	// Allow CEF's internal initial about:blank navigation.
	if isNavigation && strings.EqualFold(strings.TrimSpace(rawURL), "about:blank") {
		return false, ""
	}

	tabOrigin := ""
	var policy NetworkPolicy
	if ct := d.lookupTabByID(tabID); ct != nil {
		ct.mu.Lock()
		tabOrigin = ct.origin
		policy = ct.policy
		ct.mu.Unlock()
	}

	blocked := false
	reason := ""

	if err := validateCEFURL(rawURL, tabOrigin, d.blockedPorts, !isNavigation); err != nil {
		blocked = true
		if isBlockedLoopbackPort(rawURL, d.blockedPorts) {
			reason = "rpc_port_blocked"
		} else {
			reason = "ssrf_policy"
		}
	}

	if !blocked {
		for _, pat := range policy.BlockPatterns {
			if matchURLPattern(pat, rawURL) {
				blocked = true
				reason = "block_pattern"
				break
			}
		}
	}

	if !blocked && d.cfg.CheckOutbound != nil && tabID != "" {
		if b, r := d.cfg.CheckOutbound(tabID, rawURL, method, "", nil); b {
			blocked = true
			reason = r
		}
	}

	if blocked {
		d.emit(EngineEvent{
			Kind:        "network_request",
			TabID:       tabID,
			RequestID:   fmt.Sprintf("cef-block-%d", d.nextID.Add(1)),
			Method:      method,
			URL:         rawURL,
			Blocked:     true,
			BlockReason: reason,
		})
	}
	return blocked, reason
}

func (d *ChromiumCEFDriver) handleNavigation(tabID, rawURL, title string) {
	if d.closed.Load() {
		return
	}
	ct := d.lookupTabByID(tabID)
	if ct == nil {
		return
	}
	orig, opaque := ExtractOrigin(rawURL)
	if opaque {
		orig = ""
	}
	ct.mu.Lock()
	changed := (rawURL != "" && rawURL != ct.url) || (title != "" && title != ct.title)
	if rawURL != "" {
		ct.url = rawURL
		ct.origin = orig
	}
	if title != "" {
		ct.title = title
	}
	curURL := ct.url
	curOrig := ct.origin
	curTitle := ct.title
	ct.mu.Unlock()
	if changed {
		d.emit(EngineEvent{
			Kind:   "navigated",
			TabID:  tabID,
			URL:    curURL,
			Origin: curOrig,
			Title:  curTitle,
		})
	}
}

func (d *ChromiumCEFDriver) handleTabClosed(tabID string) {
	if d.closed.Load() {
		return
	}
	d.mu.Lock()
	ct := d.tabsByID[tabID]
	delete(d.tabsByID, tabID)
	delete(d.tabWindows, tabID)
	delete(d.tabBounds, tabID)
	delete(d.pendingNav, tabID)
	if ct != nil {
		for sid, owner := range d.childSessions {
			if owner == ct {
				delete(d.childSessions, sid)
			}
		}
	}
	d.failPendingForTabLocked(tabID)
	d.mu.Unlock()
	if ct != nil {
		d.emit(EngineEvent{
			Kind:  "closed",
			TabID: tabID,
		})
	}
}

func (d *ChromiumCEFDriver) handleDevToolsMessage(tabID string, rawJSON []byte) {
	if d.closed.Load() {
		return
	}
	var msg cdpMessage
	if err := json.Unmarshal(rawJSON, &msg); err != nil {
		return
	}
	if msg.ID == 0 && msg.Method != "" {
		ct := d.lookupTabByID(tabID)
		if ct == nil {
			return
		}
		d.handleCDPEvent(ct, msg.SessionID, msg.Method, msg.Params)
		return
	}
	d.mu.Lock()
	p, ok := d.pending[msg.ID]
	d.mu.Unlock()
	if !ok || (p.tabID != "" && p.tabID != tabID) {
		return
	}
	select {
	case p.ch <- msg:
	default:
	}
}

func (d *ChromiumCEFDriver) handleCDPEvent(ct *chromiumTab, sessionID, method string, params json.RawMessage) {
	switch method {
	case "Fetch.requestPaused":
		raw := append(json.RawMessage(nil), params...)
		go d.handleRequestPaused(ct, sessionID, raw)

	case "Target.attachedToTarget":
		raw := append(json.RawMessage(nil), params...)
		go d.handleAttachedToTarget(ct, raw)

	case "Target.detachedFromTarget":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		d.mu.Lock()
		delete(d.childSessions, p.SessionID)
		d.mu.Unlock()

	case "Page.frameNavigated":
		if sessionID != "" {
			return
		}
		var p struct {
			Frame struct {
				ID       string `json:"id"`
				ParentID string `json:"parentId"`
				URL      string `json:"url"`
			} `json:"frame"`
		}
		if err := json.Unmarshal(params, &p); err != nil || p.Frame.ParentID != "" {
			return
		}
		orig, opaque := ExtractOrigin(p.Frame.URL)
		if opaque {
			orig = ""
		}
		ct.mu.Lock()
		ct.mainFrameID = p.Frame.ID
		ct.isolatedCtxID = 0
		ct.taintedNodes = make(map[uint64]bool)
		ct.url = p.Frame.URL
		ct.origin = orig
		tabID := ct.tabID
		title := ct.title
		ct.mu.Unlock()
		d.emit(EngineEvent{
			Kind:   "navigated",
			TabID:  tabID,
			URL:    p.Frame.URL,
			Origin: orig,
			Title:  title,
		})

	case "Page.navigatedWithinDocument":
		if sessionID != "" {
			return
		}
		var p struct {
			FrameID string `json:"frameId"`
			URL     string `json:"url"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		ct.mu.Lock()
		if ct.mainFrameID != "" && p.FrameID != "" && p.FrameID != ct.mainFrameID {
			ct.mu.Unlock()
			return
		}
		orig, opaque := ExtractOrigin(p.URL)
		if opaque {
			orig = ""
		}
		ct.url = p.URL
		ct.origin = orig
		tabID := ct.tabID
		title := ct.title
		ct.mu.Unlock()
		d.emit(EngineEvent{
			Kind:   "navigated",
			TabID:  tabID,
			URL:    p.URL,
			Origin: orig,
			Title:  title,
		})

	case "Page.loadEventFired":
		if sessionID == "" {
			go d.refreshTitleAndEmitNavigated(ct)
		}

	case "Runtime.executionContextCreated":
		if sessionID != "" {
			return
		}
		var p struct {
			Context struct {
				ID      int64  `json:"id"`
				Name    string `json:"name"`
				AuxData struct {
					FrameID   string `json:"frameId"`
					IsDefault bool   `json:"isDefault"`
				} `json:"auxData"`
			} `json:"context"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		if p.Context.Name == chromiumIsolatedWorldName && !p.Context.AuxData.IsDefault {
			ct.mu.Lock()
			if ct.isolatedCtxID == 0 && (ct.mainFrameID == "" || p.Context.AuxData.FrameID == ct.mainFrameID) {
				ct.isolatedCtxID = p.Context.ID
			}
			ct.mu.Unlock()
		}

	case "Runtime.executionContextDestroyed":
		if sessionID != "" {
			return
		}
		var p struct {
			ExecutionContextID int64 `json:"executionContextId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		ct.mu.Lock()
		if ct.isolatedCtxID == p.ExecutionContextID {
			ct.isolatedCtxID = 0
		}
		ct.mu.Unlock()

	case "Runtime.executionContextsCleared":
		if sessionID != "" {
			return
		}
		ct.mu.Lock()
		ct.isolatedCtxID = 0
		ct.mu.Unlock()

	case "Runtime.consoleAPICalled":
		var p struct {
			Type string `json:"type"`
			Args []struct {
				Type        string `json:"type"`
				Value       any    `json:"value"`
				Description string `json:"description"`
			} `json:"args"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		parts := make([]string, 0, len(p.Args))
		for _, a := range p.Args {
			switch {
			case a.Value != nil:
				if s, ok := a.Value.(string); ok {
					parts = append(parts, s)
				} else if b, err := json.Marshal(a.Value); err == nil {
					parts = append(parts, string(b))
				}
			case a.Description != "":
				parts = append(parts, a.Description)
			case a.Type != "":
				parts = append(parts, a.Type)
			}
		}
		d.emit(EngineEvent{
			Kind:  "console",
			TabID: ct.tabID,
			Level: p.Type,
			Text:  strings.Join(parts, " "),
		})

	case "Runtime.exceptionThrown":
		var p struct {
			ExceptionDetails struct {
				Text      string `json:"text"`
				Exception struct {
					Description string `json:"description"`
				} `json:"exception"`
			} `json:"exceptionDetails"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		text := p.ExceptionDetails.Exception.Description
		if text == "" {
			text = p.ExceptionDetails.Text
		}
		d.emit(EngineEvent{
			Kind:  "console",
			TabID: ct.tabID,
			Level: "error",
			Text:  text,
		})

	case "Network.responseReceived":
		var p struct {
			RequestID string `json:"requestId"`
			Response  struct {
				URL      string            `json:"url"`
				Status   int               `json:"status"`
				MIMEType string            `json:"mimeType"`
				Headers  map[string]string `json:"headers"`
			} `json:"response"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		ct.mu.Lock()
		meta := ct.reqMeta[p.RequestID]
		delete(ct.reqMeta, p.RequestID)
		ct.mu.Unlock()
		d.emit(EngineEvent{
			Kind:        "network_response",
			TabID:       ct.tabID,
			RequestID:   p.RequestID,
			Method:      meta.method,
			URL:         p.Response.URL,
			Status:      p.Response.Status,
			ContentType: p.Response.MIMEType,
			Headers:     p.Response.Headers,
		})
	}
}

func (d *ChromiumCEFDriver) handleAttachedToTarget(owner *chromiumTab, raw json.RawMessage) {
	if d.closed.Load() {
		return
	}
	var p struct {
		SessionID          string `json:"sessionId"`
		WaitingForDebugger bool   `json:"waitingForDebugger"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.SessionID == "" {
		return
	}
	d.mu.Lock()
	d.childSessions[p.SessionID] = owner
	d.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = d.send(ctx, owner, p.SessionID, "Fetch.enable", map[string]any{
		"patterns": []map[string]any{
			{"urlPattern": "*", "requestStage": "Request"},
		},
	}, nil)
	_ = d.send(ctx, owner, p.SessionID, "Target.setAutoAttach", map[string]any{
		"autoAttach":             true,
		"waitForDebuggerOnStart": true,
		"flatten":                true,
	}, nil)
	if p.WaitingForDebugger {
		_ = d.send(ctx, owner, p.SessionID, "Runtime.runIfWaitingForDebugger", nil, nil)
	}
}

func (d *ChromiumCEFDriver) refreshTitleAndEmitNavigated(ct *chromiumTab) {
	if d.closed.Load() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	state, err := d.committedStateForTab(ctx, ct)
	if err != nil {
		return
	}
	ct.mu.Lock()
	ct.url = state.TopURL
	if !state.Opaque && state.TopOrigin != "" {
		ct.origin = state.TopOrigin
	}
	if state.Title != "" {
		ct.title = state.Title
	}
	tabID := ct.tabID
	title := ct.title
	ct.mu.Unlock()
	d.emit(EngineEvent{
		Kind:   "navigated",
		TabID:  tabID,
		URL:    state.TopURL,
		Origin: state.TopOrigin,
		Title:  title,
	})
}

func (d *ChromiumCEFDriver) handleRequestPaused(ct *chromiumTab, sessionID string, raw json.RawMessage) {
	if d.closed.Load() {
		return
	}
	var p struct {
		RequestID    string `json:"requestId"`
		NetworkID    string `json:"networkId"`
		ResourceType string `json:"resourceType"`
		Request      struct {
			URL             string            `json:"url"`
			Method          string            `json:"method"`
			Headers         map[string]string `json:"headers"`
			PostData        string            `json:"postData"`
			HasPostData     bool              `json:"hasPostData"`
			PostDataEntries []struct {
				Bytes string `json:"bytes"`
			} `json:"postDataEntries"`
		} `json:"request"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	postData := p.Request.PostData
	if postData == "" && len(p.Request.PostDataEntries) > 0 {
		var sb strings.Builder
		for _, entry := range p.Request.PostDataEntries {
			if decoded, err := base64.StdEncoding.DecodeString(entry.Bytes); err == nil {
				sb.Write(decoded)
			}
		}
		postData = sb.String()
	}
	if postData == "" && p.Request.HasPostData {
		var pd struct {
			PostData string `json:"postData"`
		}
		if err := d.send(ctx, ct, sessionID, "Fetch.getRequestPostData", map[string]any{"requestId": p.RequestID}, &pd); err == nil {
			postData = pd.PostData
		}
	}

	ct.mu.Lock()
	tabID := ct.tabID
	tabOrigin := ct.origin
	policy := ct.policy
	if p.NetworkID != "" {
		if ct.reqMeta == nil {
			ct.reqMeta = make(map[string]chromiumReqMeta)
		}
		if len(ct.reqMeta) > 2000 {
			ct.reqMeta = make(map[string]chromiumReqMeta)
		}
		ct.reqMeta[p.NetworkID] = chromiumReqMeta{url: p.Request.URL, method: p.Request.Method}
	}
	ct.mu.Unlock()

	blocked := false
	blockReason := ""

	// 1) Enforce SSRF + blocked loopback RPC port + external->private/loopback policy.
	// Allow an already-validated explicit NavGoto top-level Document request to transition
	// from a public origin to a local dev server (e.g. http://localhost:3000) while still
	// enforcing blocked RPC ports, metadata SSRF rules, and non-http(s) scheme blocks.
	isOutboundCheck := true
	effectiveOrigin := tabOrigin
	if sessionID == "" && strings.EqualFold(p.ResourceType, "Document") && tabID != "" {
		d.mu.Lock()
		if target, ok := d.pendingNav[tabID]; ok && urlsMatchForNav(target, p.Request.URL) {
			delete(d.pendingNav, tabID)
			isOutboundCheck = false
			effectiveOrigin = ""
		}
		d.mu.Unlock()
	}
	if err := validateCEFURL(p.Request.URL, effectiveOrigin, d.blockedPorts, isOutboundCheck); err != nil {
		blocked = true
		if isBlockedLoopbackPort(p.Request.URL, d.blockedPorts) {
			blockReason = "rpc_port_blocked"
		} else {
			blockReason = "ssrf_policy"
		}
	}

	// 2) Enforce custom URL block patterns.
	if !blocked {
		for _, pat := range policy.BlockPatterns {
			if matchURLPattern(pat, p.Request.URL) {
				blocked = true
				blockReason = "block_pattern"
				break
			}
		}
	}

	// 3) Enforce cross-origin secret exfiltration tripwire on URL, headers, and postData.
	if !blocked && d.cfg.CheckOutbound != nil && tabID != "" {
		if b, reason := d.cfg.CheckOutbound(tabID, p.Request.URL, p.Request.Method, postData, p.Request.Headers); b {
			blocked = true
			blockReason = reason
		}
	}

	emitReqID := p.NetworkID
	if emitReqID == "" {
		emitReqID = p.RequestID
	}
	d.emit(EngineEvent{
		Kind:        "network_request",
		TabID:       tabID,
		RequestID:   emitReqID,
		Method:      p.Request.Method,
		URL:         p.Request.URL,
		Headers:     p.Request.Headers,
		Body:        postData,
		Blocked:     blocked,
		BlockReason: blockReason,
	})

	if blocked {
		_ = d.send(ctx, ct, sessionID, "Fetch.failRequest", map[string]any{
			"requestId":   p.RequestID,
			"errorReason": "BlockedByClient",
		}, nil)
		return
	}

	contParams := map[string]any{"requestId": p.RequestID}
	if len(policy.ExtraHeaders) > 0 {
		merged := make(map[string]struct {
			name  string
			value string
		}, len(p.Request.Headers)+len(policy.ExtraHeaders))
		for k, v := range p.Request.Headers {
			merged[strings.ToLower(k)] = struct {
				name  string
				value string
			}{name: k, value: v}
		}
		for k, v := range policy.ExtraHeaders {
			merged[strings.ToLower(k)] = struct {
				name  string
				value string
			}{name: k, value: v}
		}
		hdrs := make([]map[string]string, 0, len(merged))
		for _, hv := range merged {
			hdrs = append(hdrs, map[string]string{"name": hv.name, "value": hv.value})
		}
		contParams["headers"] = hdrs
	}
	_ = d.send(ctx, ct, sessionID, "Fetch.continueRequest", contParams, nil)
}

func (d *ChromiumCEFDriver) CreateTab(ctx context.Context, opts TabOptions) (TabHandle, error) {
	if d.closed.Load() {
		return TabHandle{}, ErrEngineUnavailable
	}
	w, h := opts.Width, opts.Height
	if w <= 0 {
		w = 1280
	}
	if h <= 0 {
		h = 800
	}
	id := strings.TrimSpace(opts.TabID)
	if id == "" {
		id = generateTabID()
	}
	profile := strings.TrimSpace(opts.Profile)
	if profile == "" {
		profile = "ephemeral"
	}
	bounds := EmbeddedBounds{
		X:       0,
		Y:       0,
		Width:   w,
		Height:  h,
		Visible: false, // UI reveals overlay once slot bounds are synced
	}

	ct := &chromiumTab{
		tabID:        id,
		targetID:     id,
		width:        w,
		height:       h,
		taintedNodes: make(map[uint64]bool),
		reqMeta:      make(map[string]chromiumReqMeta),
	}

	// Register before CreateEmbeddedTab so early OnBeforeResourceLoad callbacks resolve immediately.
	d.mu.Lock()
	d.tabsByID[id] = ct
	d.tabWindows[id] = d.defaultWindowID
	d.tabBounds[id] = bounds
	d.mu.Unlock()

	cleanup := func() {
		d.mu.Lock()
		delete(d.tabsByID, id)
		delete(d.tabWindows, id)
		delete(d.tabBounds, id)
		delete(d.pendingNav, id)
		d.failPendingForTabLocked(id)
		d.mu.Unlock()
	}

	if err := d.backend.CreateEmbeddedTab(ctx, id, d.defaultWindowID, profile, "about:blank", bounds); err != nil {
		cleanup()
		return TabHandle{}, err
	}

	for _, domain := range []string{"Page.enable", "Runtime.enable", "Network.enable", "DOM.enable", "Accessibility.enable"} {
		if err := d.send(ctx, ct, "", domain, nil, nil); err != nil {
			_ = d.backend.CloseEmbeddedTab(ctx, id)
			cleanup()
			return TabHandle{}, fmt.Errorf("browser: enable CEF CDP %s: %w", domain, err)
		}
	}

	_ = d.send(ctx, ct, "", "Page.addScriptToEvaluateOnNewDocument", map[string]any{
		"source":    chromiumIsolatedInitJS,
		"worldName": chromiumIsolatedWorldName,
	}, nil)

	if err := d.send(ctx, ct, "", "Fetch.enable", map[string]any{
		"patterns": []map[string]any{
			{"urlPattern": "*", "requestStage": "Request"},
		},
	}, nil); err != nil {
		_ = d.backend.CloseEmbeddedTab(ctx, id)
		cleanup()
		return TabHandle{}, fmt.Errorf("browser: enable CEF CDP Fetch: %w", err)
	}

	_ = d.send(ctx, ct, "", "Target.setAutoAttach", map[string]any{
		"autoAttach":             true,
		"waitForDebuggerOnStart": true,
		"flatten":                true,
	}, nil)

	_, _ = d.ensureIsolatedWorld(ctx, ct)

	return TabHandle{ID: id, Context: id}, nil
}

func (d *ChromiumCEFDriver) CloseTab(ctx context.Context, tab TabHandle) error {
	ct, err := d.resolveTab(tab)
	if err != nil {
		return err
	}
	d.mu.Lock()
	delete(d.tabsByID, ct.tabID)
	delete(d.tabWindows, ct.tabID)
	delete(d.tabBounds, ct.tabID)
	delete(d.pendingNav, ct.tabID)
	for sid, owner := range d.childSessions {
		if owner == ct {
			delete(d.childSessions, sid)
		}
	}
	d.failPendingForTabLocked(ct.tabID)
	d.mu.Unlock()
	return d.backend.CloseEmbeddedTab(ctx, ct.tabID)
}

func (d *ChromiumCEFDriver) Navigate(ctx context.Context, tab TabHandle, act NavAction, rawURL string, wait WaitUntil) (CommittedNav, error) {
	ct, err := d.resolveTab(tab)
	if err != nil {
		return CommittedNav{}, err
	}
	if act == "" {
		act = NavGoto
	}
	if act == NavGoto {
		if err := validateCEFURL(rawURL, "", d.blockedPorts, false); err != nil {
			return CommittedNav{}, err
		}
	}

	switch act {
	case NavBack:
		if err := d.navigateHistory(ctx, ct, -1); err != nil {
			return CommittedNav{}, err
		}
	case NavForward:
		if err := d.navigateHistory(ctx, ct, 1); err != nil {
			return CommittedNav{}, err
		}
	case NavReload:
		if err := d.send(ctx, ct, "", "Page.reload", map[string]any{}, nil); err != nil {
			return CommittedNav{}, err
		}
	default:
		d.mu.Lock()
		d.pendingNav[ct.tabID] = rawURL
		d.mu.Unlock()
		defer func() {
			d.mu.Lock()
			if d.pendingNav[ct.tabID] == rawURL {
				delete(d.pendingNav, ct.tabID)
			}
			d.mu.Unlock()
		}()
		var navRes struct {
			FrameID   string `json:"frameId"`
			ErrorText string `json:"errorText"`
		}
		if err := d.send(ctx, ct, "", "Page.navigate", map[string]any{"url": rawURL}, &navRes); err != nil {
			return CommittedNav{}, err
		}
		if navRes.ErrorText != "" {
			return CommittedNav{}, fmt.Errorf("%w: %s", ErrBlockedURL, navRes.ErrorText)
		}
		if navRes.FrameID != "" {
			ct.mu.Lock()
			ct.mainFrameID = navRes.FrameID
			ct.isolatedCtxID = 0
			ct.taintedNodes = make(map[uint64]bool)
			ct.mu.Unlock()
		}
	}

	d.waitForReady(ctx, ct, wait)

	state, err := d.committedStateForTab(ctx, ct)
	if err != nil {
		return CommittedNav{}, err
	}
	ct.mu.Lock()
	ct.url = state.TopURL
	if !state.Opaque {
		ct.origin = state.TopOrigin
	} else {
		ct.origin = ""
	}
	if state.Title != "" {
		ct.title = state.Title
	}
	ct.mu.Unlock()

	return CommittedNav{
		URL:    state.TopURL,
		Origin: state.TopOrigin,
		Title:  state.Title,
		Status: 200,
	}, nil
}

func (d *ChromiumCEFDriver) navigateHistory(ctx context.Context, ct *chromiumTab, delta int) error {
	var hist struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			ID int `json:"id"`
		} `json:"entries"`
	}
	if err := d.send(ctx, ct, "", "Page.getNavigationHistory", nil, &hist); err != nil {
		return err
	}
	targetIdx := hist.CurrentIndex + delta
	if targetIdx < 0 || targetIdx >= len(hist.Entries) {
		return nil
	}
	return d.send(ctx, ct, "", "Page.navigateToHistoryEntry", map[string]any{
		"entryId": hist.Entries[targetIdx].ID,
	}, nil)
}

func (d *ChromiumCEFDriver) waitForReady(ctx context.Context, ct *chromiumTab, wait WaitUntil) {
	if wait == WaitCommit {
		return
	}
	target := "interactive"
	if wait == WaitNetworkIdle {
		target = "complete"
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return
		}
		v, err := d.evalInIsolatedWorld(ctx, ct, "document.readyState")
		if err == nil {
			if rs, ok := v.(string); ok {
				if rs == "complete" || (target == "interactive" && rs == "interactive") {
					return
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (d *ChromiumCEFDriver) CommittedState(ctx context.Context, tab TabHandle) (FrameOriginState, error) {
	ct, err := d.resolveTab(tab)
	if err != nil {
		return FrameOriginState{}, err
	}
	return d.committedStateForTab(ctx, ct)
}

func (d *ChromiumCEFDriver) committedStateForTab(ctx context.Context, ct *chromiumTab) (FrameOriginState, error) {
	var tree struct {
		FrameTree struct {
			Frame struct {
				ID             string `json:"id"`
				URL            string `json:"url"`
				SecurityOrigin string `json:"securityOrigin"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := d.send(ctx, ct, "", "Page.getFrameTree", nil, &tree); err != nil {
		return FrameOriginState{}, err
	}
	topURL := tree.FrameTree.Frame.URL
	if tree.FrameTree.Frame.ID != "" {
		ct.mu.Lock()
		ct.mainFrameID = tree.FrameTree.Frame.ID
		ct.mu.Unlock()
	}
	topOrigin, opaque := ExtractOrigin(topURL)

	secOrig := strings.TrimSpace(tree.FrameTree.Frame.SecurityOrigin)
	if secOrig == "" || strings.EqualFold(secOrig, "null") || secOrig == "://" {
		opaque = true
	} else if !opaque {
		if secNorm, secOpaque := ExtractOrigin(secOrig); secOpaque || !strings.EqualFold(secNorm, topOrigin) {
			opaque = true
		}
	}
	if opaque {
		topOrigin = ""
	}

	title := ""
	if v, err := d.evalInIsolatedWorld(ctx, ct, "document.title || ''"); err == nil {
		if s, ok := v.(string); ok {
			title = s
		}
	}

	return FrameOriginState{
		TopURL:            topURL,
		TopOrigin:         topOrigin,
		TargetFrameOrigin: topOrigin,
		Title:             title,
		Opaque:            opaque,
	}, nil
}

func (d *ChromiumCEFDriver) ensureIsolatedWorld(ctx context.Context, ct *chromiumTab) (int64, error) {
	ct.worldMu.Lock()
	defer ct.worldMu.Unlock()

	ct.mu.Lock()
	ctxID := ct.isolatedCtxID
	frameID := ct.mainFrameID
	ct.mu.Unlock()
	if ctxID != 0 {
		return ctxID, nil
	}

	if frameID == "" {
		var tree struct {
			FrameTree struct {
				Frame struct {
					ID string `json:"id"`
				} `json:"frame"`
			} `json:"frameTree"`
		}
		if err := d.send(ctx, ct, "", "Page.getFrameTree", nil, &tree); err != nil {
			return 0, err
		}
		frameID = tree.FrameTree.Frame.ID
		ct.mu.Lock()
		ct.mainFrameID = frameID
		ct.mu.Unlock()
	}

	var world struct {
		ExecutionContextID int64 `json:"executionContextId"`
	}
	if err := d.send(ctx, ct, "", "Page.createIsolatedWorld", map[string]any{
		"frameId":             frameID,
		"worldName":           chromiumIsolatedWorldName,
		"grantUniveralAccess": false, // CDP protocol spelling
	}, &world); err != nil {
		return 0, err
	}

	ct.mu.Lock()
	if ct.isolatedCtxID == 0 {
		ct.isolatedCtxID = world.ExecutionContextID
	}
	activeID := ct.isolatedCtxID
	ct.mu.Unlock()

	_ = d.send(ctx, ct, "", "Runtime.evaluate", map[string]any{
		"expression":    chromiumIsolatedInitJS,
		"contextId":     activeID,
		"returnByValue": true,
	}, nil)

	return activeID, nil
}

func (d *ChromiumCEFDriver) evalInIsolatedWorld(ctx context.Context, ct *chromiumTab, expr string) (any, error) {
	out, err := d.evalInIsolatedWorldOnce(ctx, ct, expr)
	if err != nil && isStaleContextErr(err) {
		ct.worldMu.Lock()
		ct.mu.Lock()
		ct.isolatedCtxID = 0
		ct.mu.Unlock()
		ct.worldMu.Unlock()
		return d.evalInIsolatedWorldOnce(ctx, ct, expr)
	}
	return out, err
}

func (d *ChromiumCEFDriver) evalInIsolatedWorldOnce(ctx context.Context, ct *chromiumTab, expr string) (any, error) {
	ctxID, err := d.ensureIsolatedWorld(ctx, ct)
	if err != nil {
		return nil, err
	}
	_ = d.send(ctx, ct, "", "Runtime.evaluate", map[string]any{
		"expression":    chromiumIsolatedInitJS,
		"contextId":     ctxID,
		"returnByValue": true,
	}, nil)

	var res struct {
		Result struct {
			Type        string `json:"type"`
			Value       any    `json:"value"`
			Description string `json:"description"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := d.send(ctx, ct, "", "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"contextId":     ctxID,
		"returnByValue": true,
		"awaitPromise":  true,
	}, &res); err != nil {
		return nil, err
	}
	if res.ExceptionDetails != nil {
		msg := res.ExceptionDetails.Exception.Description
		if msg == "" {
			msg = res.ExceptionDetails.Text
		}
		return nil, errors.New(msg)
	}
	return res.Result.Value, nil
}

func (d *ChromiumCEFDriver) CaptureDOMAndAX(ctx context.Context, tab TabHandle, _ SnapshotOpts) (RawDOMSnapshot, error) {
	ct, err := d.resolveTab(tab)
	if err != nil {
		return RawDOMSnapshot{}, err
	}

	const captureJS = `(() => {
		const bridge = globalThis.__apexBridge;
		if (!bridge) throw new Error('apex isolated bridge missing');

		const sel = 'a,button,input,select,textarea,summary,[role="button"],[role="link"],[role="textbox"],[role="checkbox"],[role="radio"],[role="combobox"],[role="tab"],[tabindex]';
		const els = Array.from(document.querySelectorAll(sel));
		const nodes = [];
		for (const el of els) {
			const rect = el.getBoundingClientRect();
			const style = window.getComputedStyle(el);
			const visible = style.visibility !== 'hidden' && style.display !== 'none' && rect.width > 0 && rect.height > 0;
			const tag = (el.tagName || '').toLowerCase();
			const inputType = tag === 'input' ? (el.getAttribute('type') || 'text').toLowerCase() : '';
			const tainted = bridge.isTainted(el);
			let label = el.getAttribute('aria-label') || '';
			if (!label && el.id) {
				const lbl = document.querySelector('label[for="' + CSS.escape(el.id) + '"]');
				if (lbl) label = (lbl.innerText || lbl.textContent || '').trim();
			}
			if (!label) label = (el.innerText || el.textContent || '').trim().slice(0, 120);
			nodes.push({
				backendNodeId: bridge.registerNode(el),
				role: el.getAttribute('role') || '',
				tag,
				name: el.getAttribute('name') || el.id || '',
				label,
				text: (el.textContent || '').trim().slice(0, 120),
				inputType,
				autocomplete: el.getAttribute('autocomplete') || '',
				placeholder: el.getAttribute('placeholder') || '',
				value: bridge.safeValue(el),
				interactive: true,
				disabled: !!el.disabled,
				checked: !!el.checked,
				focused: document.activeElement === el,
				visible,
				tainted,
				rect: { x: rect.x, y: rect.y, width: rect.width, height: rect.height }
			});
		}

		const html = (document.documentElement && document.documentElement.innerHTML || '').toLowerCase();
		const text = (document.body && document.body.innerText || '').slice(0, 4000);
		return JSON.stringify({
			title: document.title || '',
			nodes,
			textContent: text,
			hasTurnstile: html.includes('challenges.cloudflare.com/turnstile') || html.includes('cf-turnstile'),
			hasRecaptcha: html.includes('google.com/recaptcha') || html.includes('g-recaptcha'),
			hasHcaptcha: html.includes('hcaptcha.com') || html.includes('h-captcha'),
			hasArkose: html.includes('arkoselabs.com') || html.includes('funcaptcha'),
			hasAwsWaf: html.includes('awswaf.com/captcha') || html.includes('aws-waf-captcha'),
			scrollX: window.scrollX || 0,
			scrollY: window.scrollY || 0,
			maxScrollY: Math.max(0, (document.documentElement.scrollHeight || 0) - window.innerHeight),
			viewportWidth: window.innerWidth || 0,
			viewportHeight: window.innerHeight || 0
		});
	})()`

	val, err := d.evalInIsolatedWorld(ctx, ct, captureJS)
	if err != nil {
		return RawDOMSnapshot{}, err
	}
	rawJSON, ok := val.(string)
	if !ok {
		return RawDOMSnapshot{}, fmt.Errorf("browser: unexpected snapshot payload from CEF Chromium")
	}
	var snap RawDOMSnapshot
	if err := json.Unmarshal([]byte(rawJSON), &snap); err != nil {
		return RawDOMSnapshot{}, fmt.Errorf("browser: parse CEF Chromium snapshot: %w", err)
	}

	var axTree struct {
		Nodes []struct {
			Ignored bool `json:"ignored"`
			Role    struct {
				Value string `json:"value"`
			} `json:"role"`
			Name struct {
				Value string `json:"value"`
			} `json:"name"`
		} `json:"nodes"`
	}
	if err := d.send(ctx, ct, "", "Accessibility.getFullAXTree", nil, &axTree); err == nil {
		axByName := make(map[string]string, len(axTree.Nodes))
		for _, an := range axTree.Nodes {
			if an.Ignored || an.Name.Value == "" || an.Role.Value == "" || an.Role.Value == "generic" {
				continue
			}
			axByName[strings.ToLower(strings.TrimSpace(an.Name.Value))] = an.Role.Value
		}
		for i := range snap.Nodes {
			if snap.Nodes[i].Role == "" {
				key := strings.ToLower(strings.TrimSpace(snap.Nodes[i].Label))
				if role, found := axByName[key]; found {
					snap.Nodes[i].Role = role
				}
			}
		}
	}

	state, err := d.committedStateForTab(ctx, ct)
	if err != nil {
		return RawDOMSnapshot{}, err
	}
	snap.URL = state.TopURL
	snap.Origin = state.TopOrigin
	if state.Title != "" {
		snap.Title = state.Title
	}
	ct.mu.Lock()
	for i := range snap.Nodes {
		snap.Nodes[i].FrameOrigin = state.TopOrigin
		if ct.taintedNodes[snap.Nodes[i].BackendNodeID] {
			snap.Nodes[i].Tainted = true
			snap.Nodes[i].Value = redactedVaultValue
		}
	}
	ct.mu.Unlock()

	return snap, nil
}

func (d *ChromiumCEFDriver) DispatchInput(ctx context.Context, tab TabHandle, ev TrustedInputEvent) error {
	ct, err := d.resolveTab(tab)
	if err != nil {
		return err
	}

	switch ev.Kind {
	case "focus":
		if ev.NodeID != 0 {
			_, err := d.evalInIsolatedWorld(ctx, ct, fmt.Sprintf(`globalThis.__apexBridge && globalThis.__apexBridge.focusNode(%d)`, ev.NodeID))
			return err
		}
		return nil

	case "clear":
		if ev.NodeID != 0 {
			_, err := d.evalInIsolatedWorld(ctx, ct, fmt.Sprintf(`globalThis.__apexBridge && globalThis.__apexBridge.clearNode(%d)`, ev.NodeID))
			return err
		}
		return nil

	case "click":
		btn, btnMask := cdpMouseButton(ev.Button)
		mods := cdpModifiers(ev.Modifiers)
		count := ev.ClickCount
		if count <= 0 {
			count = 1
		}
		x := math.Round(ev.X)
		y := math.Round(ev.Y)
		if err := d.send(ctx, ct, "", "Input.dispatchMouseEvent", map[string]any{
			"type":      "mouseMoved",
			"x":         x,
			"y":         y,
			"modifiers": mods,
		}, nil); err != nil {
			return err
		}
		for i := 1; i <= count; i++ {
			if err := d.send(ctx, ct, "", "Input.dispatchMouseEvent", map[string]any{
				"type":       "mousePressed",
				"x":          x,
				"y":          y,
				"button":     btn,
				"buttons":    btnMask,
				"clickCount": i,
				"modifiers":  mods,
			}, nil); err != nil {
				return err
			}
			if err := d.send(ctx, ct, "", "Input.dispatchMouseEvent", map[string]any{
				"type":       "mouseReleased",
				"x":          x,
				"y":          y,
				"button":     btn,
				"buttons":    0,
				"clickCount": i,
				"modifiers":  mods,
			}, nil); err != nil {
				return err
			}
		}
		return nil

	case "move":
		return d.send(ctx, ct, "", "Input.dispatchMouseEvent", map[string]any{
			"type":      "mouseMoved",
			"x":         math.Round(ev.X),
			"y":         math.Round(ev.Y),
			"modifiers": cdpModifiers(ev.Modifiers),
		}, nil)

	case "down":
		btn, btnMask := cdpMouseButton(ev.Button)
		return d.send(ctx, ct, "", "Input.dispatchMouseEvent", map[string]any{
			"type":       "mousePressed",
			"x":          math.Round(ev.X),
			"y":          math.Round(ev.Y),
			"button":     btn,
			"buttons":    btnMask,
			"clickCount": 1,
			"modifiers":  cdpModifiers(ev.Modifiers),
		}, nil)

	case "up":
		btn, _ := cdpMouseButton(ev.Button)
		return d.send(ctx, ct, "", "Input.dispatchMouseEvent", map[string]any{
			"type":       "mouseReleased",
			"x":          math.Round(ev.X),
			"y":          math.Round(ev.Y),
			"button":     btn,
			"buttons":    0,
			"clickCount": 1,
			"modifiers":  cdpModifiers(ev.Modifiers),
		}, nil)

	case "wheel":
		return d.send(ctx, ct, "", "Input.dispatchMouseEvent", map[string]any{
			"type":   "mouseWheel",
			"x":      math.Round(ev.X),
			"y":      math.Round(ev.Y),
			"deltaX": ev.DeltaX,
			"deltaY": ev.DeltaY,
		}, nil)

	case "type":
		if ev.NodeID != 0 {
			_ = d.DispatchInput(ctx, tab, TrustedInputEvent{Kind: "focus", NodeID: ev.NodeID})
		}
		if ev.Text == "" {
			return nil
		}
		return d.send(ctx, ct, "", "Input.insertText", map[string]any{"text": ev.Text}, nil)

	case "key":
		keyName, code, vk, text := mapCDPKey(ev.Key)
		if keyName == "" {
			return nil
		}
		mods := cdpModifiers(ev.Modifiers)
		down := map[string]any{
			"type":                  "keyDown",
			"key":                   keyName,
			"code":                  code,
			"windowsVirtualKeyCode": vk,
			"nativeVirtualKeyCode":  vk,
			"modifiers":             mods,
		}
		if text != "" {
			down["text"] = text
		}
		if err := d.send(ctx, ct, "", "Input.dispatchKeyEvent", down, nil); err != nil {
			return err
		}
		return d.send(ctx, ct, "", "Input.dispatchKeyEvent", map[string]any{
			"type":                  "keyUp",
			"key":                   keyName,
			"code":                  code,
			"windowsVirtualKeyCode": vk,
			"nativeVirtualKeyCode":  vk,
			"modifiers":             mods,
		}, nil)

	default:
		return nil
	}
}

func (d *ChromiumCEFDriver) FillSecretField(ctx context.Context, tab TabHandle, backendNodeID uint64, secret string, submit bool) error {
	ct, err := d.resolveTab(tab)
	if err != nil {
		return err
	}
	if err := d.fillSecretFieldOnce(ctx, ct, backendNodeID, secret, submit); err != nil {
		if isStaleContextErr(err) {
			ct.worldMu.Lock()
			ct.mu.Lock()
			ct.isolatedCtxID = 0
			ct.mu.Unlock()
			ct.worldMu.Unlock()
			return d.fillSecretFieldOnce(ctx, ct, backendNodeID, secret, submit)
		}
		return err
	}
	return nil
}

func (d *ChromiumCEFDriver) fillSecretFieldOnce(ctx context.Context, ct *chromiumTab, backendNodeID uint64, secret string, submit bool) error {
	ctxID, err := d.ensureIsolatedWorld(ctx, ct)
	if err != nil {
		return err
	}

	_ = d.send(ctx, ct, "", "Runtime.evaluate", map[string]any{
		"expression":    chromiumIsolatedInitJS,
		"contextId":     ctxID,
		"returnByValue": true,
	}, nil)

	var globRes struct {
		Result struct {
			ObjectID string `json:"objectId"`
		} `json:"result"`
	}
	if err := d.send(ctx, ct, "", "Runtime.evaluate", map[string]any{
		"expression":    "globalThis",
		"contextId":     ctxID,
		"returnByValue": false,
	}, &globRes); err != nil {
		return err
	}
	if globRes.Result.ObjectID == "" {
		return fmt.Errorf("browser: failed to acquire isolated world global object")
	}
	defer func() {
		_ = d.send(ctx, ct, "", "Runtime.releaseObject", map[string]any{"objectId": globRes.Result.ObjectID}, nil)
	}()

	const fn = `function(nodeId, secretVal, shouldSubmit) {
		const bridge = globalThis.__apexBridge;
		if (!bridge) throw new Error('apex isolated bridge missing');
		return bridge.fillSecret(nodeId, secretVal, shouldSubmit);
	}`

	var callRes struct {
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := d.send(ctx, ct, "", "Runtime.callFunctionOn", map[string]any{
		"objectId":            globRes.Result.ObjectID,
		"functionDeclaration": fn,
		"arguments": []map[string]any{
			{"value": backendNodeID},
			{"value": secret},
			{"value": submit},
		},
		"returnByValue": true,
	}, &callRes); err != nil {
		return err
	}
	if callRes.ExceptionDetails != nil {
		msg := callRes.ExceptionDetails.Exception.Description
		if msg == "" {
			msg = callRes.ExceptionDetails.Text
		}
		return fmt.Errorf("browser: fill secret field failed: %s", msg)
	}

	ct.mu.Lock()
	ct.taintedNodes[backendNodeID] = true
	ct.mu.Unlock()
	return nil
}

func (d *ChromiumCEFDriver) EvalJS(ctx context.Context, tab TabHandle, expr string, isolatedWorld bool) (EvalOutcome, error) {
	ct, err := d.resolveTab(tab)
	if err != nil {
		return EvalOutcome{}, err
	}
	if isolatedWorld {
		val, err := d.evalInIsolatedWorld(ctx, ct, expr)
		if err != nil {
			return EvalOutcome{
				Exception:     err.Error(),
				IsolatedWorld: true,
			}, nil
		}
		return EvalOutcome{
			Value:         val,
			Type:          fmt.Sprintf("%T", val),
			IsolatedWorld: true,
		}, nil
	}

	var res struct {
		Result struct {
			Type  string `json:"type"`
			Value any    `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := d.send(ctx, ct, "", "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
		"awaitPromise":  true,
	}, &res); err != nil {
		return EvalOutcome{}, err
	}
	if res.ExceptionDetails != nil {
		msg := res.ExceptionDetails.Exception.Description
		if msg == "" {
			msg = res.ExceptionDetails.Text
		}
		return EvalOutcome{
			Exception:     msg,
			IsolatedWorld: false,
		}, nil
	}
	return EvalOutcome{
		Value:         res.Result.Value,
		Type:          fmt.Sprintf("%T", res.Result.Value),
		IsolatedWorld: false,
	}, nil
}

func (d *ChromiumCEFDriver) ReadFrame(ctx context.Context, tab TabHandle) (FrameBufferView, error) {
	ct, err := d.resolveTab(tab)
	if err != nil {
		return FrameBufferView{}, err
	}
	var shot struct {
		Data string `json:"data"`
	}
	if err := d.send(ctx, ct, "", "Page.captureScreenshot", map[string]any{
		"format": "png",
	}, &shot); err != nil {
		return FrameBufferView{}, err
	}
	pngBytes, err := base64.StdEncoding.DecodeString(shot.Data)
	if err != nil {
		return FrameBufferView{}, fmt.Errorf("browser: decode CEF Chromium screenshot: %w", err)
	}

	// Capture sensitive rects via isolated bridge and FAIL CLOSED if eval or JSON decode fails.
	var meta struct {
		Width  int     `json:"width"`
		Height int     `json:"height"`
		DPR    float64 `json:"dpr"`
		Rects  []Rect  `json:"rects"`
	}
	const rectJS = `(() => {
		const bridge = globalThis.__apexBridge;
		if (!bridge) throw new Error('apex isolated bridge missing');
		const rects = [];
		const inputs = document.querySelectorAll('input,textarea');
		for (const el of inputs) {
			if (bridge.isTainted(el)) {
				const r = el.getBoundingClientRect();
				if (r.width > 0 && r.height > 0) {
					rects.push({ x: r.x, y: r.y, width: r.width, height: r.height });
				}
			}
		}
		return JSON.stringify({
			width: window.innerWidth || 0,
			height: window.innerHeight || 0,
			dpr: window.devicePixelRatio || 1,
			rects
		});
	})()`
	v, err := d.evalInIsolatedWorld(ctx, ct, rectJS)
	if err != nil {
		return FrameBufferView{}, fmt.Errorf("browser: capture sensitive rects failed (failing closed): %w", err)
	}
	s, ok := v.(string)
	if !ok {
		return FrameBufferView{}, fmt.Errorf("browser: unexpected sensitive rects payload (failing closed)")
	}
	if err := json.Unmarshal([]byte(s), &meta); err != nil {
		return FrameBufferView{}, fmt.Errorf("browser: parse sensitive rects failed (failing closed): %w", err)
	}

	ct.mu.Lock()
	ct.seq++
	seq := ct.seq
	if meta.Width <= 0 {
		meta.Width = ct.width
	}
	if meta.Height <= 0 {
		meta.Height = ct.height
	}
	ct.mu.Unlock()
	if meta.DPR <= 0 {
		meta.DPR = 1
	}

	return FrameBufferView{
		PNG:            pngBytes,
		Width:          meta.Width,
		Height:         meta.Height,
		DPR:            meta.DPR,
		Seq:            seq,
		SensitiveRects: meta.Rects,
	}, nil
}

func (d *ChromiumCEFDriver) SetNativeWindowVisible(_ context.Context, tab TabHandle, visible bool) error {
	ct, err := d.resolveTab(tab)
	if err != nil {
		return err
	}
	if visible {
		return d.backend.FocusEmbeddedTab(ct.tabID)
	}
	d.mu.RLock()
	winID := d.tabWindows[ct.tabID]
	bounds := d.tabBounds[ct.tabID]
	d.mu.RUnlock()
	if winID == "" {
		winID = d.defaultWindowID
	}
	bounds.Visible = false
	return d.backend.SyncEmbeddedBounds(ct.tabID, winID, bounds)
}

func (d *ChromiumCEFDriver) SyncEmbeddedBounds(tab TabHandle, windowID string, bounds EmbeddedBounds) error {
	ct, err := d.resolveTab(tab)
	if err != nil {
		return err
	}
	winID := strings.TrimSpace(windowID)
	if winID == "" {
		winID = d.defaultWindowID
	}
	d.mu.Lock()
	d.tabWindows[ct.tabID] = winID
	d.tabBounds[ct.tabID] = bounds
	d.mu.Unlock()
	if bounds.Width > 0 && bounds.Height > 0 {
		ct.mu.Lock()
		ct.width = bounds.Width
		ct.height = bounds.Height
		ct.mu.Unlock()
	}
	return d.backend.SyncEmbeddedBounds(ct.tabID, winID, bounds)
}

func (d *ChromiumCEFDriver) ToggleDevTools(tab TabHandle) error {
	ct, err := d.resolveTab(tab)
	if err != nil {
		return err
	}
	return d.backend.ToggleDevTools(ct.tabID)
}

func (d *ChromiumCEFDriver) ConfigureNetwork(ctx context.Context, tab TabHandle, rules NetworkPolicy) error {
	ct, err := d.resolveTab(tab)
	if err != nil {
		return err
	}
	ct.mu.Lock()
	ct.policy = rules
	ct.mu.Unlock()

	return d.send(ctx, ct, "", "Fetch.enable", map[string]any{
		"patterns": []map[string]any{
			{"urlPattern": "*", "requestStage": "Request"},
		},
	}, nil)
}

func (d *ChromiumCEFDriver) Close() error {
	if !d.closed.CompareAndSwap(false, true) {
		return nil
	}
	d.backend.SetCallbacks(CEFCallbacks{})

	d.mu.Lock()
	tabIDs := make([]string, 0, len(d.tabsByID))
	for id := range d.tabsByID {
		tabIDs = append(tabIDs, id)
	}
	d.tabsByID = make(map[string]*chromiumTab)
	d.childSessions = make(map[string]*chromiumTab)
	d.tabWindows = make(map[string]string)
	d.tabBounds = make(map[string]EmbeddedBounds)
	d.pendingNav = make(map[string]string)
	for id, p := range d.pending {
		close(p.ch)
		delete(d.pending, id)
	}
	d.mu.Unlock()

	if len(tabIDs) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		for _, id := range tabIDs {
			_ = d.backend.CloseEmbeddedTab(ctx, id)
		}
		cancel()
	}

	d.eventsMu.Lock()
	if !d.eventsClosed {
		d.eventsClosed = true
		close(d.events)
	}
	d.eventsMu.Unlock()
	return nil
}
