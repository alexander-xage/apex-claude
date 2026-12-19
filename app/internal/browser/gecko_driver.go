package browser

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const (
	geckoSandboxName    = "apexcode"
	geckoWSReadLimit    = 32 << 20 // 32 MiB for high-res PNG screenshots
	geckoCommandTimeout = 30 * time.Second
)

var bidiListenRe = regexp.MustCompile(`ws://(?:127\.0\.0\.1|localhost|\[::1\]):\d+(?:/session)?`)

// GeckoDriverConfig configures the Mozilla Gecko WebDriver BiDi driver.
type GeckoDriverConfig struct {
	BinaryPath    string
	StateDir      string
	Profile       string // "ephemeral" | "workspace"
	Headless      bool
	CheckOutbound func(tabID, url, method, body string, headers map[string]string) (blocked bool, reason string)
}

type bidiCommand struct {
	ID     uint64 `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

type bidiResponse struct {
	Type    string          `json:"type"` // "success" | "error" | "event"
	ID      uint64          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   string          `json:"error,omitempty"`
	Message string          `json:"message,omitempty"`
}

type geckoTab struct {
	tabID        string
	contextID    string
	width        int
	height       int
	policy       NetworkPolicy
	interceptIDs []string
	seq          uint64
	lastLiveHash uint64
	lastLiveSeq  uint64
}

// GeckoBiDiDriver drives a real Mozilla Gecko runtime (Firefox / Firefox Developer Edition /
// LibreWolf / Waterfox / Camoufox) over WebDriver BiDi (RFC-aligned WebSocket JSON protocol).
// Uses an isolated SpiderMonkey sandbox ("apexcode") for DOM/AX capture, WeakSet-based
// VAULT_TAINTED node tracking that survives input.type="text" mutations, native
// HTMLInputElement.prototype.value setters for blind credential autofill, and
// network.addIntercept beforeRequestSent hooks for header/pattern/exfil enforcement.
type GeckoBiDiDriver struct {
	cfg        GeckoDriverConfig
	cmd        *exec.Cmd
	profileDir string
	ephemeral  bool
	conn       *websocket.Conn
	writeMu    sync.Mutex
	mu         sync.RWMutex
	pending    map[uint64]chan bidiResponse
	tabsByID   map[string]*geckoTab
	tabsByCtx  map[string]*geckoTab
	nextID     atomic.Uint64
	events     chan EngineEvent
	closed     atomic.Bool
	done       chan struct{}
	sessionID  string
}

// NewGeckoBiDiDriver spawns headless Firefox with a hardened user.js profile,
// connects over WebSocket to its WebDriver BiDi endpoint, starts a BiDi session,
// and subscribes to log, network, and browsingContext lifecycle events.
func NewGeckoBiDiDriver(cfg GeckoDriverConfig) (*GeckoBiDiDriver, error) {
	if strings.TrimSpace(cfg.BinaryPath) == "" {
		disc := DiscoverEngines(cfg.StateDir, "")
		cfg.BinaryPath = disc.GeckoBinary
	}
	if cfg.BinaryPath == "" {
		return nil, fmt.Errorf("%w: Mozilla Gecko binary not found", ErrEngineUnavailable)
	}

	profileDir, ephemeral, err := prepareGeckoProfile(cfg.StateDir, cfg.Profile)
	if err != nil {
		return nil, fmt.Errorf("%w: prepare Gecko profile: %v", ErrEngineUnavailable, err)
	}

	args := []string{
		"--headless",
		"--no-remote",
		"--profile", profileDir,
		"--remote-debugging-port=0",
		"about:blank",
	}
	if !cfg.Headless && os.Getenv("APEXCODE_GECKO_HEADFUL") == "1" {
		args = args[1:]
	}

	cmd := exec.Command(cfg.BinaryPath, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		if ephemeral {
			_ = os.RemoveAll(profileDir)
		}
		return nil, fmt.Errorf("%w: stdout pipe: %v", ErrEngineUnavailable, err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		if ephemeral {
			_ = os.RemoveAll(profileDir)
		}
		return nil, fmt.Errorf("%w: stderr pipe: %v", ErrEngineUnavailable, err)
	}

	if err := cmd.Start(); err != nil {
		if ephemeral {
			_ = os.RemoveAll(profileDir)
		}
		return nil, fmt.Errorf("%w: start Gecko (%s): %v", ErrEngineUnavailable, cfg.BinaryPath, err)
	}

	wsURLCh := make(chan string, 1)
	scanForWS := func(r io.Reader) {
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, 16<<10), 256<<10)
		for scanner.Scan() {
			line := scanner.Text()
			if m := bidiListenRe.FindString(line); m != "" {
				if !strings.HasSuffix(m, "/session") {
					m += "/session"
				}
				select {
				case wsURLCh <- m:
				default:
				}
			}
		}
	}
	go scanForWS(stderr)
	go scanForWS(stdout)

	var wsURL string
	select {
	case wsURL = <-wsURLCh:
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if ephemeral {
			_ = os.RemoveAll(profileDir)
		}
		return nil, fmt.Errorf("%w: timed out waiting for Gecko WebDriver BiDi endpoint", ErrEngineUnavailable)
	}

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 10*time.Second)
	conn, _, err := websocket.Dial(dialCtx, wsURL, nil)
	dialCancel()
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if ephemeral {
			_ = os.RemoveAll(profileDir)
		}
		return nil, fmt.Errorf("%w: dial BiDi websocket %s: %v", ErrEngineUnavailable, wsURL, err)
	}
	conn.SetReadLimit(geckoWSReadLimit)

	d := &GeckoBiDiDriver{
		cfg:        cfg,
		cmd:        cmd,
		profileDir: profileDir,
		ephemeral:  ephemeral,
		conn:       conn,
		pending:    make(map[uint64]chan bidiResponse),
		tabsByID:   make(map[string]*geckoTab),
		tabsByCtx:  make(map[string]*geckoTab),
		events:     make(chan EngineEvent, 512),
		done:       make(chan struct{}),
	}
	go d.readLoop()

	initCtx, initCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer initCancel()

	var sessRes struct {
		SessionID string `json:"sessionId"`
	}
	if err := d.send(initCtx, "session.new", map[string]any{
		"capabilities": map[string]any{
			"alwaysMatch": map[string]any{
				"acceptInsecureCerts": false,
			},
		},
	}, &sessRes); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("%w: BiDi session.new: %v", ErrEngineUnavailable, err)
	}
	d.sessionID = sessRes.SessionID

	_ = d.send(initCtx, "session.subscribe", map[string]any{
		"events": []string{
			"log.entryAdded",
			"network.beforeRequestSent",
			"network.responseCompleted",
			"browsingContext.navigationStarted",
			"browsingContext.domContentLoaded",
			"browsingContext.load",
		},
	}, nil)

	return d, nil
}

func prepareGeckoProfile(stateDir, profile string) (dir string, ephemeral bool, err error) {
	if strings.EqualFold(strings.TrimSpace(profile), "workspace") && strings.TrimSpace(stateDir) != "" {
		dir = filepath.Join(stateDir, "browser", "profiles", "gecko-workspace")
		if err = os.MkdirAll(dir, 0o700); err != nil {
			return "", false, err
		}
		ephemeral = false
	} else {
		dir, err = os.MkdirTemp("", "apexcode-gecko-*")
		if err != nil {
			return "", false, err
		}
		ephemeral = true
	}

	userJS := strings.Join([]string{
		`user_pref("remote.active-protocols", 1);`,
		`user_pref("browser.startup.page", 0);`,
		`user_pref("browser.startup.homepage", "about:blank");`,
		`user_pref("browser.shell.checkDefaultBrowser", false);`,
		`user_pref("browser.tabs.warnOnClose", false);`,
		`user_pref("browser.sessionstore.resume_from_crash", false);`,
		`user_pref("datareporting.healthreport.uploadEnabled", false);`,
		`user_pref("datareporting.policy.dataSubmissionEnabled", false);`,
		`user_pref("toolkit.telemetry.enabled", false);`,
		`user_pref("toolkit.telemetry.unified", false);`,
		`user_pref("toolkit.telemetry.archive.enabled", false);`,
		`user_pref("browser.newtabpage.enabled", false);`,
		`user_pref("browser.aboutwelcome.enabled", false);`,
		`user_pref("startup.homepage_welcome_url", "");`,
		`user_pref("startup.homepage_welcome_url.additional", "");`,
		`user_pref("dom.webnotifications.enabled", false);`,
		`user_pref("dom.push.enabled", false);`,
		`user_pref("media.autoplay.default", 5);`,
		`user_pref("signon.rememberSignons", false);`,
		`user_pref("signon.autofillForms", false);`,
		`user_pref("extensions.formautofill.creditCards.enabled", false);`,
		`user_pref("extensions.formautofill.addresses.enabled", false);`,
		`user_pref("app.update.auto", false);`,
		`user_pref("app.update.enabled", false);`,
		``,
	}, "\n")

	if err = os.WriteFile(filepath.Join(dir, "user.js"), []byte(userJS), 0o600); err != nil {
		if ephemeral {
			_ = os.RemoveAll(dir)
		}
		return "", false, err
	}
	return dir, ephemeral, nil
}

func (d *GeckoBiDiDriver) EngineName() string { return "gecko" }

func (d *GeckoBiDiDriver) Events() <-chan EngineEvent { return d.events }

func (d *GeckoBiDiDriver) send(ctx context.Context, method string, params, out any) error {
	if d.closed.Load() {
		return ErrEngineUnavailable
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), geckoCommandTimeout)
		defer cancel()
	}

	id := d.nextID.Add(1)
	ch := make(chan bidiResponse, 1)

	d.mu.Lock()
	d.pending[id] = ch
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.pending, id)
		d.mu.Unlock()
	}()

	payload, err := json.Marshal(bidiCommand{
		ID:     id,
		Method: method,
		Params: params,
	})
	if err != nil {
		return err
	}

	d.writeMu.Lock()
	err = d.conn.Write(ctx, websocket.MessageText, payload)
	d.writeMu.Unlock()
	if err != nil {
		return fmt.Errorf("%w: BiDi write %s: %v", ErrEngineUnavailable, method, err)
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return ErrEngineUnavailable
		}
		if resp.Type == "error" {
			return fmt.Errorf("gecko bidi error (%s): %s", resp.Error, resp.Message)
		}
		if out != nil && len(resp.Result) > 0 && string(resp.Result) != "null" {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("browser: decode BiDi %s result: %w", method, err)
			}
		}
		return nil
	case <-d.done:
		return ErrEngineUnavailable
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *GeckoBiDiDriver) readLoop() {
	defer func() {
		d.mu.Lock()
		for id, ch := range d.pending {
			close(ch)
			delete(d.pending, id)
		}
		d.mu.Unlock()
		if !d.closed.Load() {
			d.emit(EngineEvent{Kind: "crash", Reason: "gecko BiDi connection closed"})
		}
		close(d.done)
	}()

	for {
		_, data, err := d.conn.Read(context.Background())
		if err != nil {
			return
		}
		var resp bidiResponse
		if err := json.Unmarshal(data, &resp); err != nil {
			continue
		}
		if resp.Type == "event" {
			d.handleBiDiEvent(resp.Method, resp.Params)
			continue
		}
		d.mu.Lock()
		ch := d.pending[resp.ID]
		d.mu.Unlock()
		if ch != nil {
			select {
			case ch <- resp:
			default:
			}
		}
	}
}

func (d *GeckoBiDiDriver) handleBiDiEvent(method string, params json.RawMessage) {
	switch method {
	case "log.entryAdded":
		var p struct {
			Level  string `json:"level"`
			Text   string `json:"text"`
			Source struct {
				Context string `json:"context"`
			} `json:"source"`
			StackTrace any `json:"stackTrace"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		tabID := d.tabIDForContext(p.Source.Context)
		d.emit(EngineEvent{
			Kind:      "console",
			TabID:     tabID,
			Level:     p.Level,
			Text:      p.Text,
			Timestamp: time.Now().UTC(),
		})

	case "browsingContext.navigationStarted", "browsingContext.domContentLoaded", "browsingContext.load":
		var p struct {
			Context string `json:"context"`
			URL     string `json:"url"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		tabID := d.tabIDForContext(p.Context)
		orig, _ := ExtractOrigin(p.URL)
		d.emit(EngineEvent{
			Kind:      "navigation",
			TabID:     tabID,
			URL:       p.URL,
			Origin:    orig,
			Timestamp: time.Now().UTC(),
		})

	case "network.beforeRequestSent":
		var p struct {
			Context   string `json:"context"`
			IsBlocked bool   `json:"isBlocked"`
			Request   struct {
				Request string `json:"request"`
				URL     string `json:"url"`
				Method  string `json:"method"`
				Headers []struct {
					Name  string `json:"name"`
					Value struct {
						Type  string `json:"type"`
						Value string `json:"value"`
					} `json:"value"`
				} `json:"headers"`
			} `json:"request"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		headers := make(map[string]string, len(p.Request.Headers))
		for _, h := range p.Request.Headers {
			headers[h.Name] = h.Value.Value
		}
		d.mu.RLock()
		gt := d.tabsByCtx[p.Context]
		d.mu.RUnlock()
		tabID := ""
		var policy NetworkPolicy
		if gt != nil {
			tabID = gt.tabID
			policy = gt.policy
		}

		blocked := false
		blockReason := ""

		// Enforce SSRF policy on every redirect / subresource / fetch request.
		if err := ValidateOutboundRequestURL(p.Request.URL); err != nil {
			blocked = true
			blockReason = "ssrf_policy"
		}

		// Enforce URL block patterns.
		if !blocked {
			for _, pat := range policy.BlockPatterns {
				if matchURLPattern(pat, p.Request.URL) {
					blocked = true
					blockReason = "block_pattern"
					break
				}
			}
		}

		// Enforce cross-origin secret exfiltration tripwire.
		if !blocked && d.cfg.CheckOutbound != nil && tabID != "" {
			if b, reason := d.cfg.CheckOutbound(tabID, p.Request.URL, p.Request.Method, "", headers); b {
				blocked = true
				blockReason = reason
			}
		}

		d.emit(EngineEvent{
			Kind:        "network_request",
			TabID:       tabID,
			RequestID:   p.Request.Request,
			Method:      p.Request.Method,
			URL:         p.Request.URL,
			Headers:     headers,
			Blocked:     blocked,
			BlockReason: blockReason,
			Timestamp:   time.Now().UTC(),
		})

		if p.IsBlocked {
			// Must reply asynchronously so we never deadlock readLoop!
			reqID := p.Request.Request
			extraHeaders := policy.ExtraHeaders
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if blocked {
					_ = d.send(ctx, "network.failRequest", map[string]any{"request": reqID}, nil)
					return
				}
				params := map[string]any{"request": reqID}
				if len(extraHeaders) > 0 {
					var hdrs []map[string]any
					for k, v := range extraHeaders {
						hdrs = append(hdrs, map[string]any{
							"name":  k,
							"value": map[string]any{"type": "string", "value": v},
						})
					}
					params["headers"] = hdrs
				}
				_ = d.send(ctx, "network.continueRequest", params, nil)
			}()
		}

	case "network.responseCompleted":
		var p struct {
			Context string `json:"context"`
			Request struct {
				Request string `json:"request"`
				URL     string `json:"url"`
				Method  string `json:"method"`
			} `json:"request"`
			Response struct {
				Status   int    `json:"status"`
				MIMEType string `json:"mimeType"`
				Headers  []struct {
					Name  string `json:"name"`
					Value struct {
						Type  string `json:"type"`
						Value string `json:"value"`
					} `json:"value"`
				} `json:"headers"`
			} `json:"response"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		headers := make(map[string]string, len(p.Response.Headers))
		for _, h := range p.Response.Headers {
			headers[h.Name] = h.Value.Value
		}
		tabID := d.tabIDForContext(p.Context)
		d.emit(EngineEvent{
			Kind:        "network_response",
			TabID:       tabID,
			RequestID:   p.Request.Request,
			Method:      p.Request.Method,
			URL:         p.Request.URL,
			Status:      p.Response.Status,
			ContentType: p.Response.MIMEType,
			Headers:     headers,
			Timestamp:   time.Now().UTC(),
		})
	}
}

func (d *GeckoBiDiDriver) tabForContext(ctxID string) *geckoTab {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.tabsByCtx[ctxID]
}

func (d *GeckoBiDiDriver) tabIDForContext(ctxID string) string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if gt, ok := d.tabsByCtx[ctxID]; ok {
		return gt.tabID
	}
	return ""
}

func (d *GeckoBiDiDriver) resolveTab(tab TabHandle) (*geckoTab, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if gt, ok := d.tabsByID[tab.ID]; ok {
		return gt, nil
	}
	if tab.Context != "" {
		if gt, ok := d.tabsByCtx[tab.Context]; ok {
			return gt, nil
		}
	}
	return nil, ErrTabNotFound
}

func (d *GeckoBiDiDriver) emit(ev EngineEvent) {
	if d.closed.Load() {
		return
	}
	select {
	case d.events <- ev:
	default:
	}
}

func (d *GeckoBiDiDriver) CreateTab(ctx context.Context, opts TabOptions) (TabHandle, error) {
	var res struct {
		Context string `json:"context"`
	}
	if err := d.send(ctx, "browsingContext.create", map[string]any{"type": "tab"}, &res); err != nil {
		return TabHandle{}, err
	}
	w, h := opts.Width, opts.Height
	if w <= 0 {
		w = 1280
	}
	if h <= 0 {
		h = 800
	}
	_ = d.send(ctx, "browsingContext.setViewport", map[string]any{
		"context":  res.Context,
		"viewport": map[string]any{"width": w, "height": h},
	}, nil)

	id := opts.TabID
	if id == "" {
		id = res.Context
	}
	gt := &geckoTab{
		tabID:     id,
		contextID: res.Context,
		width:     w,
		height:    h,
	}
	d.mu.Lock()
	d.tabsByID[id] = gt
	d.tabsByCtx[res.Context] = gt
	d.mu.Unlock()

	return TabHandle{ID: id, Context: res.Context}, nil
}

func (d *GeckoBiDiDriver) CloseTab(ctx context.Context, tab TabHandle) error {
	gt, err := d.resolveTab(tab)
	if err != nil {
		return err
	}
	_ = d.removeIntercepts(ctx, gt)
	d.mu.Lock()
	delete(d.tabsByID, gt.tabID)
	delete(d.tabsByCtx, gt.contextID)
	d.mu.Unlock()
	return d.send(ctx, "browsingContext.close", map[string]any{"context": gt.contextID}, nil)
}

func (d *GeckoBiDiDriver) Navigate(ctx context.Context, tab TabHandle, act NavAction, rawURL string, wait WaitUntil) (CommittedNav, error) {
	gt, err := d.resolveTab(tab)
	if err != nil {
		return CommittedNav{}, err
	}
	bidiWait := "complete"
	switch wait {
	case WaitCommit:
		bidiWait = "none"
	case WaitDOMContentLoaded:
		bidiWait = "interactive"
	case WaitNetworkIdle:
		bidiWait = "complete"
	}

	switch act {
	case NavBack:
		if err := d.send(ctx, "browsingContext.traverseHistory", map[string]any{"context": gt.contextID, "delta": -1}, nil); err != nil {
			return CommittedNav{}, err
		}
	case NavForward:
		if err := d.send(ctx, "browsingContext.traverseHistory", map[string]any{"context": gt.contextID, "delta": 1}, nil); err != nil {
			return CommittedNav{}, err
		}
	case NavReload:
		if err := d.send(ctx, "browsingContext.reload", map[string]any{"context": gt.contextID, "wait": bidiWait}, nil); err != nil {
			return CommittedNav{}, err
		}
	default:
		if err := d.send(ctx, "browsingContext.navigate", map[string]any{
			"context": gt.contextID,
			"url":     rawURL,
			"wait":    bidiWait,
		}, nil); err != nil {
			return CommittedNav{}, err
		}
	}

	state, err := d.CommittedState(ctx, tab)
	if err != nil {
		return CommittedNav{}, err
	}
	return CommittedNav{
		URL:    state.TopURL,
		Origin: state.TopOrigin,
		Title:  state.Title,
		Status: 200,
	}, nil
}

func (d *GeckoBiDiDriver) CommittedState(ctx context.Context, tab TabHandle) (FrameOriginState, error) {
	gt, err := d.resolveTab(tab)
	if err != nil {
		return FrameOriginState{}, err
	}
	// Authoritative engine URL via browsingContext.getTree (never spoofable page JS).
	var tree struct {
		Contexts []struct {
			Context string `json:"context"`
			URL     string `json:"url"`
		} `json:"contexts"`
	}
	if err := d.send(ctx, "browsingContext.getTree", map[string]any{
		"root":     gt.contextID,
		"maxDepth": 0,
	}, &tree); err != nil {
		return FrameOriginState{}, err
	}
	topURL := ""
	if len(tree.Contexts) > 0 {
		topURL = tree.Contexts[0].URL
	}
	topOrigin, opaque := ExtractOrigin(topURL)

	// Read document.title from isolated sandbox.
	title := ""
	if out, err := d.evalInSandbox(ctx, gt.contextID, "document.title || ''"); err == nil {
		if s, ok := out.(string); ok {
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

func (d *GeckoBiDiDriver) evalInSandbox(ctx context.Context, contextID, expr string) (any, error) {
	var res struct {
		Type   string          `json:"type"`
		Result json.RawMessage `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := d.send(ctx, "script.evaluate", map[string]any{
		"expression": expr,
		"target": map[string]any{
			"context": contextID,
			"sandbox": geckoSandboxName,
		},
		"awaitPromise": true,
		"resultOwnership": "none",
	}, &res); err != nil {
		return nil, err
	}
	if res.ExceptionDetails != nil {
		return nil, errors.New(res.ExceptionDetails.Text)
	}
	return decodeBiDiRemoteValue(res.Result), nil
}

const geckoSandboxInitJS = `(() => {
	const g = globalThis;
	if (!g.__apexTainted) g.__apexTainted = new WeakSet();
	if (!g.__apexNodes) g.__apexNodes = new Map();
	if (!g.__apexIds) g.__apexIds = new WeakMap();
	if (!g.__apexNextId) g.__apexNextId = 1;
	if (!g.__apexInputValDesc) {
		g.__apexInputValDesc = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value');
		if (g.__apexInputValDesc && g.__apexInputValDesc.get && g.__apexInputValDesc.set) {
			const origGet = g.__apexInputValDesc.get;
			const origSet = g.__apexInputValDesc.set;
			Object.defineProperty(HTMLInputElement.prototype, 'value', {
				configurable: true,
				enumerable: g.__apexInputValDesc.enumerable,
				get() {
					if (g.__apexTainted && g.__apexTainted.has(this)) return '[REDACTED:vault]';
					return origGet.call(this);
				},
				set(v) {
					return origSet.call(this, v);
				}
			});
		}
	}
	if (!g.__apexAreaValDesc) {
		g.__apexAreaValDesc = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
		if (g.__apexAreaValDesc && g.__apexAreaValDesc.get && g.__apexAreaValDesc.set) {
			const origGet = g.__apexAreaValDesc.get;
			const origSet = g.__apexAreaValDesc.set;
			Object.defineProperty(HTMLTextAreaElement.prototype, 'value', {
				configurable: true,
				enumerable: g.__apexAreaValDesc.enumerable,
				get() {
					if (g.__apexTainted && g.__apexTainted.has(this)) return '[REDACTED:vault]';
					return origGet.call(this);
				},
				set(v) {
					return origSet.call(this, v);
				}
			});
		}
	}
	return true;
})()`

// CaptureDOMAndAX captures visible interactive DOM + accessibility hints from the isolated
// SpiderMonkey sandbox ("apexcode"). Tainted nodes tracked in globalThis.__apexTainted (WeakSet)
// ALWAYS serialize value="[REDACTED:vault]" even if page JS flips input.type = "text".
func (d *GeckoBiDiDriver) CaptureDOMAndAX(ctx context.Context, tab TabHandle, opts SnapshotOpts) (RawDOMSnapshot, error) {
	gt, err := d.resolveTab(tab)
	if err != nil {
		return RawDOMSnapshot{}, err
	}

	// Ensure isolated WeakSet, node registry, and value getter guards exist in the "apexcode" sandbox.
	_, _ = d.evalInSandbox(ctx, gt.contextID, geckoSandboxInitJS)

	const captureJS = `(() => {
		const g = globalThis;
		if (!g.__apexTainted) g.__apexTainted = new WeakSet();
		if (!g.__apexNodes) g.__apexNodes = new Map();
		if (!g.__apexNextId) g.__apexNextId = 1;
		if (!g.__apexIds) g.__apexIds = new WeakMap();

		const getId = (el) => {
			if (g.__apexIds.has(el)) return g.__apexIds.get(el);
			const id = g.__apexNextId++;
			g.__apexIds.set(el, id);
			g.__apexNodes.set(id, el);
			return id;
		};

		const sel = 'a,button,input,select,textarea,summary,[role="button"],[role="link"],[role="textbox"],[role="checkbox"],[role="radio"],[role="combobox"],[role="tab"],[tabindex]';
		const els = Array.from(document.querySelectorAll(sel));
		const nodes = [];
		for (const el of els) {
			const rect = el.getBoundingClientRect();
			const style = window.getComputedStyle(el);
			const visible = style.visibility !== 'hidden' && style.display !== 'none' && rect.width > 0 && rect.height > 0;
			const tag = (el.tagName || '').toLowerCase();
			const inputType = tag === 'input' ? (el.getAttribute('type') || 'text').toLowerCase() : '';
			const tainted = g.__apexTainted.has(el) || inputType === 'password';
			let label = el.getAttribute('aria-label') || '';
			if (!label && el.id) {
				const lbl = document.querySelector('label[for="' + CSS.escape(el.id) + '"]');
				if (lbl) label = (lbl.innerText || lbl.textContent || '').trim();
			}
			if (!label) label = (el.innerText || el.textContent || '').trim().slice(0, 120);
			let val = '';
			if (tainted) {
				val = '[REDACTED:vault]';
			} else if ('value' in el && el.value != null) {
				val = String(el.value).slice(0, 120);
			}
			nodes.push({
				backendNodeId: getId(el),
				role: el.getAttribute('role') || '',
				tag,
				name: el.getAttribute('name') || el.id || '',
				label,
				text: (el.textContent || '').trim().slice(0, 120),
				inputType,
				autocomplete: el.getAttribute('autocomplete') || '',
				placeholder: el.getAttribute('placeholder') || '',
				value: val,
				interactive: true,
				disabled: !!el.disabled,
				checked: !!el.checked,
				focused: document.activeElement === el,
				visible,
				tainted,
				frameOrigin: location.origin || '',
				rect: { x: rect.x, y: rect.y, width: rect.width, height: rect.height }
			});
		}

		const html = (document.documentElement && document.documentElement.innerHTML || '').toLowerCase();
		const text = (document.body && document.body.innerText || '').slice(0, 4000);
		return JSON.stringify({
			url: location.href,
			origin: location.origin || '',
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

	val, err := d.evalInSandbox(ctx, gt.contextID, captureJS)
	if err != nil {
		return RawDOMSnapshot{}, err
	}
	rawJSON, ok := val.(string)
	if !ok {
		return RawDOMSnapshot{}, fmt.Errorf("browser: unexpected snapshot payload from Gecko")
	}
	var snap RawDOMSnapshot
	if err := json.Unmarshal([]byte(rawJSON), &snap); err != nil {
		return RawDOMSnapshot{}, fmt.Errorf("browser: parse Gecko snapshot: %w", err)
	}
	// Replace URL/Origin with authoritative browsingContext.getTree state.
	if state, err := d.CommittedState(ctx, tab); err == nil {
		snap.URL = state.TopURL
		snap.Origin = state.TopOrigin
	}
	return snap, nil
}

func (d *GeckoBiDiDriver) DispatchInput(ctx context.Context, tab TabHandle, ev TrustedInputEvent) error {
	gt, err := d.resolveTab(tab)
	if err != nil {
		return err
	}

	switch ev.Kind {
	case "focus":
		if ev.NodeID != 0 {
			_, err := d.evalInSandbox(ctx, gt.contextID, fmt.Sprintf(`(() => {
				const el = globalThis.__apexNodes && globalThis.__apexNodes.get(%d);
				if (el) { el.scrollIntoView({block:'center', inline:'center'}); el.focus(); }
			})()`, ev.NodeID))
			return err
		}
		return nil

	case "clear":
		if ev.NodeID != 0 {
			_, _ = d.evalInSandbox(ctx, gt.contextID, geckoSandboxInitJS)
			_, err := d.evalInSandbox(ctx, gt.contextID, fmt.Sprintf(`(() => {
				const g = globalThis;
				const el = g.__apexNodes && g.__apexNodes.get(%d);
				if (el && 'value' in el) {
					const desc = (el instanceof HTMLTextAreaElement ? g.__apexAreaValDesc : g.__apexInputValDesc)
						|| Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), 'value')
						|| Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value');
					if (desc && desc.set) desc.set.call(el, '');
					else el.value = '';
					el.dispatchEvent(new Event('input', {bubbles: true}));
					el.dispatchEvent(new Event('change', {bubbles: true}));
				}
			})()`, ev.NodeID))
			return err
		}
		return nil

	case "click":
		btn := 0
		switch ev.Button {
		case "middle":
			btn = 1
		case "right":
			btn = 2
		}
		count := ev.ClickCount
		if count <= 0 {
			count = 1
		}
		x := int(math.Round(ev.X))
		y := int(math.Round(ev.Y))
		actions := []map[string]any{
			{"type": "pointerMove", "duration": 0, "x": x, "y": y, "origin": "viewport"},
		}
		for i := 0; i < count; i++ {
			actions = append(actions,
				map[string]any{"type": "pointerDown", "button": btn},
				map[string]any{"type": "pointerUp", "button": btn},
			)
		}
		return d.send(ctx, "input.performActions", map[string]any{
			"context": gt.contextID,
			"actions": []map[string]any{{
				"type":       "pointer",
				"id":         "mouse1",
				"parameters": map[string]any{"pointerType": "mouse"},
				"actions":    actions,
			}},
		}, nil)

	case "move":
		return d.send(ctx, "input.performActions", map[string]any{
			"context": gt.contextID,
			"actions": []map[string]any{{
				"type":       "pointer",
				"id":         "mouse1",
				"parameters": map[string]any{"pointerType": "mouse"},
				"actions": []map[string]any{
					{"type": "pointerMove", "duration": 0, "x": int(math.Round(ev.X)), "y": int(math.Round(ev.Y)), "origin": "viewport"},
				},
			}},
		}, nil)

	case "down":
		btn := 0
		if ev.Button == "right" {
			btn = 2
		} else if ev.Button == "middle" {
			btn = 1
		}
		return d.send(ctx, "input.performActions", map[string]any{
			"context": gt.contextID,
			"actions": []map[string]any{{
				"type":       "pointer",
				"id":         "mouse1",
				"parameters": map[string]any{"pointerType": "mouse"},
				"actions": []map[string]any{
					{"type": "pointerMove", "duration": 0, "x": int(math.Round(ev.X)), "y": int(math.Round(ev.Y)), "origin": "viewport"},
					{"type": "pointerDown", "button": btn},
				},
			}},
		}, nil)

	case "up":
		btn := 0
		if ev.Button == "right" {
			btn = 2
		} else if ev.Button == "middle" {
			btn = 1
		}
		return d.send(ctx, "input.performActions", map[string]any{
			"context": gt.contextID,
			"actions": []map[string]any{{
				"type":       "pointer",
				"id":         "mouse1",
				"parameters": map[string]any{"pointerType": "mouse"},
				"actions": []map[string]any{
					{"type": "pointerUp", "button": btn},
				},
			}},
		}, nil)

	case "wheel":
		return d.send(ctx, "input.performActions", map[string]any{
			"context": gt.contextID,
			"actions": []map[string]any{{
				"type": "wheel",
				"id":   "wheel1",
				"actions": []map[string]any{{
					"type":   "scroll",
					"x":      int(math.Round(ev.X)),
					"y":      int(math.Round(ev.Y)),
					"deltaX": int(math.Round(ev.DeltaX)),
					"deltaY": int(math.Round(ev.DeltaY)),
					"origin": "viewport",
				}},
			}},
		}, nil)

	case "type":
		if ev.NodeID != 0 {
			_ = d.DispatchInput(ctx, tab, TrustedInputEvent{Kind: "focus", NodeID: ev.NodeID})
		}
		if ev.Text == "" {
			return nil
		}
		var keyActions []map[string]any
		for _, r := range ev.Text {
			s := string(r)
			keyActions = append(keyActions,
				map[string]any{"type": "keyDown", "value": s},
				map[string]any{"type": "keyUp", "value": s},
			)
		}
		return d.send(ctx, "input.performActions", map[string]any{
			"context": gt.contextID,
			"actions": []map[string]any{{
				"type":    "key",
				"id":      "kbd1",
				"actions": keyActions,
			}},
		}, nil)

	case "key":
		k := mapWebDriverKey(ev.Key)
		if k == "" {
			return nil
		}
		return d.send(ctx, "input.performActions", map[string]any{
			"context": gt.contextID,
			"actions": []map[string]any{{
				"type": "key",
				"id":   "kbd1",
				"actions": []map[string]any{
					{"type": "keyDown", "value": k},
					{"type": "keyUp", "value": k},
				},
			}},
		}, nil)

	default:
		return nil
	}
}

// FillSecretField sets an <input> value via the native HTMLInputElement.prototype.value
// setter inside the isolated SpiderMonkey sandbox, records the element in the non-script-clearable
// WeakSet (__apexTainted), dispatches input/change events, and optionally submits the owning form.
func (d *GeckoBiDiDriver) FillSecretField(ctx context.Context, tab TabHandle, backendNodeID uint64, secret string, submit bool) error {
	gt, err := d.resolveTab(tab)
	if err != nil {
		return err
	}
	// Ensure native value descriptors are cached and sandbox value getters are guarded.
	_, _ = d.evalInSandbox(ctx, gt.contextID, geckoSandboxInitJS)

	var res struct {
		Type             string `json:"type"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	const fn = `(nodeId, secretVal, shouldSubmit) => {
		const g = globalThis;
		if (!g.__apexTainted) g.__apexTainted = new WeakSet();
		const el = g.__apexNodes && g.__apexNodes.get(nodeId);
		if (!el) throw new Error('target element not found');
		g.__apexTainted.add(el);
		const isArea = el instanceof HTMLTextAreaElement;
		const desc = (isArea ? g.__apexAreaValDesc : g.__apexInputValDesc)
			|| Object.getOwnPropertyDescriptor(isArea ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype, 'value');
		if (desc && desc.set) desc.set.call(el, secretVal);
		else el.value = secretVal;
		el.dispatchEvent(new Event('input', { bubbles: true }));
		el.dispatchEvent(new Event('change', { bubbles: true }));
		if (shouldSubmit && el.form) {
			if (typeof el.form.requestSubmit === 'function') el.form.requestSubmit();
			else el.form.submit();
		}
		return true;
	}`
	if err := d.send(ctx, "script.callFunction", map[string]any{
		"functionDeclaration": fn,
		"arguments": []map[string]any{
			{"type": "number", "value": backendNodeID},
			{"type": "string", "value": secret},
			{"type": "boolean", "value": submit},
		},
		"target": map[string]any{
			"context": gt.contextID,
			"sandbox": geckoSandboxName,
		},
		"awaitPromise": false,
	}, &res); err != nil {
		return err
	}
	if res.ExceptionDetails != nil {
		return fmt.Errorf("browser: fill secret field failed: %s", res.ExceptionDetails.Text)
	}
	return nil
}

func (d *GeckoBiDiDriver) EvalJS(ctx context.Context, tab TabHandle, expr string, isolatedWorld bool) (EvalOutcome, error) {
	gt, err := d.resolveTab(tab)
	if err != nil {
		return EvalOutcome{}, err
	}
	target := map[string]any{"context": gt.contextID}
	if isolatedWorld {
		target["sandbox"] = geckoSandboxName
		_, _ = d.evalInSandbox(ctx, gt.contextID, geckoSandboxInitJS)
	}
	var res struct {
		Type             string          `json:"type"`
		Result           json.RawMessage `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := d.send(ctx, "script.evaluate", map[string]any{
		"expression":      expr,
		"target":          target,
		"awaitPromise":    true,
		"resultOwnership": "none",
	}, &res); err != nil {
		return EvalOutcome{}, err
	}
	if res.ExceptionDetails != nil {
		return EvalOutcome{
			Exception:     res.ExceptionDetails.Text,
			IsolatedWorld: isolatedWorld,
		}, nil
	}
	val := decodeBiDiRemoteValue(res.Result)
	return EvalOutcome{
		Value:         val,
		Type:          fmt.Sprintf("%T", val),
		IsolatedWorld: isolatedWorld,
	}, nil
}

func (d *GeckoBiDiDriver) ReadFrame(ctx context.Context, tab TabHandle) (FrameBufferView, error) {
	gt, err := d.resolveTab(tab)
	if err != nil {
		return FrameBufferView{}, err
	}
	var shot struct {
		Data string `json:"data"`
	}
	if err := d.send(ctx, "browsingContext.captureScreenshot", map[string]any{
		"context": gt.contextID,
	}, &shot); err != nil {
		return FrameBufferView{}, err
	}
	pngBytes, err := base64.StdEncoding.DecodeString(shot.Data)
	if err != nil {
		return FrameBufferView{}, fmt.Errorf("browser: decode Gecko screenshot: %w", err)
	}

	// Capture sensitive rects (input[type=password] and WeakSet-tainted nodes) in isolated sandbox.
	var meta struct {
		Width  int     `json:"width"`
		Height int     `json:"height"`
		DPR    float64 `json:"dpr"`
		Rects  []Rect  `json:"rects"`
	}
	const rectJS = `(() => {
		const g = globalThis;
		const tainted = g.__apexTainted || new WeakSet();
		const rects = [];
		const inputs = document.querySelectorAll('input,textarea');
		for (const el of inputs) {
			const isPw = el.tagName === 'INPUT' && (el.getAttribute('type') || '').toLowerCase() === 'password';
			if (isPw || tainted.has(el)) {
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
	if v, err := d.evalInSandbox(ctx, gt.contextID, rectJS); err == nil {
		if s, ok := v.(string); ok {
			_ = json.Unmarshal([]byte(s), &meta)
		}
	}

	d.mu.Lock()
	gt.seq++
	seq := gt.seq
	d.mu.Unlock()

	if meta.Width <= 0 {
		meta.Width = gt.width
	}
	if meta.Height <= 0 {
		meta.Height = gt.height
	}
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

// ReadLiveFrame captures a fast JPEG viewport screenshot for the UI canvas stream,
// skipping sensitive-rect sandbox evaluation and deduplicating unchanged frames by hash.
// Falls back cleanly to PNG if the Gecko build rejects the JPEG format parameter.
func (d *GeckoBiDiDriver) ReadLiveFrame(ctx context.Context, tab TabHandle, lastSeq uint64, quality int) (LiveFrame, error) {
	gt, err := d.resolveTab(tab)
	if err != nil {
		return LiveFrame{}, err
	}
	if quality <= 0 || quality > 100 {
		quality = 75
	}
	var shot struct {
		Data string `json:"data"`
	}
	format := "jpeg"
	if err := d.send(ctx, "browsingContext.captureScreenshot", map[string]any{
		"context": gt.contextID,
		"format": map[string]any{
			"type":    "image/jpeg",
			"quality": float64(quality) / 100.0,
		},
	}, &shot); err != nil {
		format = "png"
		if pngErr := d.send(ctx, "browsingContext.captureScreenshot", map[string]any{
			"context": gt.contextID,
		}, &shot); pngErr != nil {
			return LiveFrame{}, pngErr
		}
	}
	data, err := base64.StdEncoding.DecodeString(shot.Data)
	if err != nil {
		return LiveFrame{}, fmt.Errorf("browser: decode Gecko live screenshot: %w", err)
	}

	h := fnv.New64a()
	_, _ = h.Write(data)
	hash := h.Sum64()

	d.mu.Lock()
	if lastSeq > 0 && hash == gt.lastLiveHash && gt.lastLiveSeq == lastSeq {
		w, hgt, seq := gt.width, gt.height, gt.lastLiveSeq
		d.mu.Unlock()
		return LiveFrame{
			Format:    format,
			Width:     w,
			Height:    hgt,
			DPR:       1,
			Seq:       seq,
			Unchanged: true,
		}, nil
	}
	gt.lastLiveHash = hash
	gt.seq++
	gt.lastLiveSeq = gt.seq
	w, hgt, seq := gt.width, gt.height, gt.seq
	d.mu.Unlock()

	return LiveFrame{
		Data:   data,
		Format: format,
		Width:  w,
		Height: hgt,
		DPR:    1,
		Seq:    seq,
	}, nil
}

func (d *GeckoBiDiDriver) SetNativeWindowVisible(_ context.Context, _ TabHandle, _ bool) error {
	// Headless Gecko BiDi does not dynamically attach a native OS window.
	return nil
}

func (d *GeckoBiDiDriver) ConfigureNetwork(ctx context.Context, tab TabHandle, rules NetworkPolicy) error {
	gt, err := d.resolveTab(tab)
	if err != nil {
		return err
	}
	_ = d.removeIntercepts(ctx, gt)

	d.mu.Lock()
	gt.policy = rules
	d.mu.Unlock()

	var res struct {
		Intercept string `json:"intercept"`
	}
	params := map[string]any{
		"phases":   []string{"beforeRequestSent"},
		"contexts": []string{gt.contextID},
	}
	// Avoid stalling every image/CSS/JS/font request on untainted tabs without custom headers or
	// glob block patterns by targeting only SSRF/metadata hosts and file: URLs.
	if len(rules.ExtraHeaders) == 0 && !rules.EnforceTripwire && len(rules.BlockPatterns) == 0 {
		params["urlPatterns"] = []map[string]any{
			{"type": "pattern", "hostname": "169.254.169.254"},
			{"type": "pattern", "hostname": "100.100.100.200"},
			{"type": "pattern", "hostname": "metadata.google.internal"},
			{"type": "pattern", "hostname": "metadata.goog"},
			{"type": "pattern", "hostname": "metadata"},
			{"type": "pattern", "hostname": "instance-data"},
			{"type": "pattern", "hostname": "[fd00:ec2::254]"},
			{"type": "pattern", "protocol": "file"},
		}
	}
	if err := d.send(ctx, "network.addIntercept", params, &res); err != nil {
		return err
	}
	if res.Intercept != "" {
		d.mu.Lock()
		gt.interceptIDs = append(gt.interceptIDs, res.Intercept)
		d.mu.Unlock()
	}
	return nil
}

func (d *GeckoBiDiDriver) removeIntercepts(ctx context.Context, gt *geckoTab) error {
	d.mu.Lock()
	ids := gt.interceptIDs
	gt.interceptIDs = nil
	d.mu.Unlock()
	for _, id := range ids {
		_ = d.send(ctx, "network.removeIntercept", map[string]any{"intercept": id}, nil)
	}
	return nil
}

func (d *GeckoBiDiDriver) Close() error {
	if !d.closed.CompareAndSwap(false, true) {
		return nil
	}
	if d.conn != nil {
		_ = d.conn.Close(websocket.StatusNormalClosure, "closing")
	}
	if d.cmd != nil && d.cmd.Process != nil {
		done := make(chan struct{})
		go func() {
			_ = d.cmd.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = d.cmd.Process.Kill()
			<-done
		}
	}
	if d.ephemeral && d.profileDir != "" {
		_ = os.RemoveAll(d.profileDir)
	}
	select {
	case <-d.done:
	case <-time.After(time.Second):
	}
	close(d.events)
	return nil
}

func mapWebDriverKey(k string) string {
	switch k {
	case "Enter":
		return "\uE007"
	case "Tab":
		return "\uE004"
	case "Backspace":
		return "\uE003"
	case "Escape":
		return "\uE00C"
	case "ArrowLeft":
		return "\uE012"
	case "ArrowUp":
		return "\uE013"
	case "ArrowRight":
		return "\uE014"
	case "ArrowDown":
		return "\uE015"
	case "Delete":
		return "\uE017"
	case "Home":
		return "\uE011"
	case "End":
		return "\uE010"
	case "PageUp":
		return "\uE00E"
	case "PageDown":
		return "\uE00F"
	default:
		if len([]rune(k)) == 1 {
			return k
		}
		return ""
	}
}

func decodeBiDiRemoteValue(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var rv struct {
		Type  string          `json:"type"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(raw, &rv); err != nil {
		return nil
	}
	switch rv.Type {
	case "string":
		var s string
		_ = json.Unmarshal(rv.Value, &s)
		return s
	case "number":
		var f float64
		_ = json.Unmarshal(rv.Value, &f)
		return f
	case "boolean":
		var b bool
		_ = json.Unmarshal(rv.Value, &b)
		return b
	case "null", "undefined":
		return nil
	default:
		var anyVal any
		_ = json.Unmarshal(rv.Value, &anyVal)
		return anyVal
	}
}

func matchURLPattern(pattern, rawURL string) bool {
	pat := strings.TrimSpace(pattern)
	if pat == "" {
		return false
	}
	if strings.Contains(pat, "*") {
		parts := strings.Split(pat, "*")
		pos := 0
		for i, part := range parts {
			if part == "" {
				continue
			}
			idx := strings.Index(rawURL[pos:], part)
			if idx < 0 {
				return false
			}
			if i == 0 && idx != 0 {
				return false
			}
			pos += idx + len(part)
		}
		return true
	}
	if strings.Contains(rawURL, pat) {
		return true
	}
	if u, err := url.Parse(rawURL); err == nil {
		if strings.EqualFold(u.Hostname(), pat) {
			return true
		}
	}
	return false
}

func decodeBase64Flexible(s string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}
