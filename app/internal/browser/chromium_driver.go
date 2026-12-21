package browser

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

const (
	chromiumIsolatedWorldName = "apexcode_isolated"
	chromiumWSReadLimit       = 32 << 20 // 32 MiB for high-res PNG screenshots
	chromiumCommandTimeout    = 30 * time.Second
)

var cdpListenRe = regexp.MustCompile(`DevTools listening on (ws://127\.0\.0\.1:\d+/devtools/browser/[A-Za-z0-9._-]+)`)

// ChromiumDriverConfig configures the managed Chromium Chrome DevTools Protocol (CDP) driver.
type ChromiumDriverConfig struct {
	BinaryPath    string
	StateDir      string
	Profile       string // "ephemeral" | "workspace"
	Headless      bool
	CheckOutbound func(tabID, url, method, body string, headers map[string]string) (blocked bool, reason string)
}

type cdpCommand struct {
	ID        uint64 `json:"id"`
	SessionID string `json:"sessionId,omitempty"`
	Method    string `json:"method"`
	Params    any    `json:"params,omitempty"`
}

type cdpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

func (e *cdpError) Error() string {
	if e == nil {
		return ""
	}
	if e.Data != "" {
		return fmt.Sprintf("cdp error %d: %s (%s)", e.Code, e.Message, e.Data)
	}
	return fmt.Sprintf("cdp error %d: %s", e.Code, e.Message)
}

type cdpMessage struct {
	ID        uint64          `json:"id,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *cdpError       `json:"error,omitempty"`
}

type chromiumTab struct {
	mu            sync.Mutex
	worldMu       sync.Mutex // serializes isolated-world creation so concurrent callers never clobber node maps/taint WeakSet
	tabID         string
	targetID      string
	sessionID     string
	mainFrameID   string
	isolatedCtxID int64
	width         int
	height        int
	url           string
	origin        string
	title         string
	policy        NetworkPolicy
	seq           uint64
	taintedNodes  map[uint64]bool
	reqMeta       map[string]chromiumReqMeta
}

type chromiumReqMeta struct {
	url    string
	method string
}

// ChromiumCDPDriver drives a real headful (or headless for CI/tests) Chromium browser
// over Chrome DevTools Protocol (CDP) using a browser-level WebSocket with flattened
// session multiplexing.
//
// Security architecture:
//   - Always spawns with an isolated --user-data-dir (never the user's personal Chrome profile)
//     and loopback-only --remote-debugging-address=127.0.0.1 --remote-debugging-port=0.
//   - Authoritative URL/origin/securityOrigin from CDP Page.getFrameTree (never spoofable page JS).
//   - True V8 isolated world ("apexcode_isolated", grantUniveralAccess: false) with closure-encapsulated
//     WeakSet taint tracking, non-configurable HTMLInputElement/HTMLTextAreaElement.prototype.value
//     getters returning "[REDACTED:vault]", and guarded FormData — no raw getters or WeakSet exposed.
//   - Browser-wide Target.setAutoAttach + Fetch.enable interception across tabs, popups, OOPIFs,
//     workers, redirects, and subresources enforcing self-CDP port blocking, non-canonical IP /
//     unspecified / metadata SSRF checks, external->private blocking, BlockPatterns, ExtraHeaders,
//     and CheckOutbound cross-origin secret exfiltration checks asynchronously.
//   - ReadFrame fails closed if sensitive-rect capture fails.
//   - Clean process-group teardown ensuring zero orphan Chromium helper processes on Close().
type ChromiumCDPDriver struct {
	cfg        ChromiumDriverConfig
	cmd        *exec.Cmd
	pid        int
	pgid       int
	cdpPort    int
	profileDir string
	ephemeral  bool
	conn       *websocket.Conn
	writeMu    sync.Mutex

	mu                 sync.RWMutex
	pending            map[uint64]chan cdpMessage
	tabsByID           map[string]*chromiumTab
	tabsBySession      map[string]*chromiumTab
	tabsByTarget       map[string]*chromiumTab
	childSessions      map[string]*chromiumTab // child/popup/OOPIF/worker sessionId -> owning chromiumTab
	childTargets       map[string]*chromiumTab // child/popup/OOPIF/worker targetId -> owning chromiumTab
	sessionTargets     map[string]string       // any attached sessionId -> targetId (prevents auto-attach race)
	targetAutoSessions map[string][]string     // auto-attached sessionIds per targetId before CreateTab attaches

	nextID       atomic.Uint64
	eventsMu     sync.RWMutex
	eventsClosed bool
	events       chan EngineEvent
	closed       atomic.Bool
	done         chan struct{}
}

// NewChromiumCDPDriver spawns an isolated Chromium instance, connects to its browser-level
// CDP WebSocket endpoint, enables target discovery, and enables auto-attach so popups,
// OOPIFs, and workers are intercepted before their first network request fires.
func NewChromiumCDPDriver(cfg ChromiumDriverConfig) (*ChromiumCDPDriver, error) {
	if strings.TrimSpace(cfg.BinaryPath) == "" {
		disc := DiscoverEngines(cfg.StateDir, "")
		cfg.BinaryPath = disc.ChromiumBinary
	}
	if cfg.BinaryPath == "" {
		return nil, fmt.Errorf("%w: Chromium binary not found", ErrEngineUnavailable)
	}

	profileDir, ephemeral, err := prepareChromiumProfile(cfg.StateDir, cfg.Profile)
	if err != nil {
		return nil, fmt.Errorf("%w: prepare Chromium profile: %v", ErrEngineUnavailable, err)
	}

	args := []string{
		"--user-data-dir=" + profileDir,
		"--remote-debugging-port=0",
		"--remote-debugging-address=127.0.0.1",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-sync",
		"--password-store=basic",
		"--use-mock-keychain",
		"--window-size=1280,840",
	}
	if cfg.Headless {
		args = append(args, "--headless=new")
	}
	args = append(args, "about:blank")

	cmd := exec.Command(cfg.BinaryPath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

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
		return nil, fmt.Errorf("%w: start Chromium (%s): %v", ErrEngineUnavailable, cfg.BinaryPath, err)
	}

	pid := cmd.Process.Pid
	pgid := pid
	if g, err := syscall.Getpgid(pid); err == nil && g > 0 {
		pgid = g
	}

	cleanupProcess := func() {
		killProcessGroup(cmd, pgid)
		if ephemeral {
			_ = os.RemoveAll(profileDir)
		}
	}

	wsURLCh := make(chan string, 1)
	scanForWS := func(r io.Reader) {
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, 16<<10), 256<<10)
		for scanner.Scan() {
			line := scanner.Text()
			if m := cdpListenRe.FindStringSubmatch(line); len(m) == 2 {
				select {
				case wsURLCh <- m[1]:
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
		cleanupProcess()
		return nil, fmt.Errorf("%w: timed out waiting for Chromium CDP endpoint", ErrEngineUnavailable)
	}

	cdpPort := 0
	if u, err := url.Parse(wsURL); err == nil {
		if p, err := strconv.Atoi(u.Port()); err == nil && p > 0 {
			cdpPort = p
		}
	}

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 10*time.Second)
	conn, _, err := websocket.Dial(dialCtx, wsURL, nil)
	dialCancel()
	if err != nil {
		cleanupProcess()
		return nil, fmt.Errorf("%w: dial Chromium CDP websocket %s: %v", ErrEngineUnavailable, wsURL, err)
	}
	conn.SetReadLimit(chromiumWSReadLimit)

	d := &ChromiumCDPDriver{
		cfg:           cfg,
		cmd:           cmd,
		pid:           pid,
		pgid:          pgid,
		cdpPort:       cdpPort,
		profileDir:    profileDir,
		ephemeral:     ephemeral,
		conn:          conn,
		pending:       make(map[uint64]chan cdpMessage),
		tabsByID:      make(map[string]*chromiumTab),
		tabsBySession:      make(map[string]*chromiumTab),
		tabsByTarget:       make(map[string]*chromiumTab),
		childSessions:      make(map[string]*chromiumTab),
		childTargets:       make(map[string]*chromiumTab),
		sessionTargets:     make(map[string]string),
		targetAutoSessions: make(map[string][]string),
		events:        make(chan EngineEvent, 512),
		done:          make(chan struct{}),
	}
	go d.readLoop()

	initCtx, initCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer initCancel()
	if err := d.send(initCtx, "", "Target.setDiscoverTargets", map[string]any{"discover": true}, nil); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("%w: Target.setDiscoverTargets: %v", ErrEngineUnavailable, err)
	}
	if err := d.send(initCtx, "", "Target.setAutoAttach", map[string]any{
		"autoAttach":             true,
		"waitForDebuggerOnStart": true,
		"flatten":                true,
	}, nil); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("%w: Target.setAutoAttach: %v", ErrEngineUnavailable, err)
	}
	return d, nil
}

// PID returns the root Chromium OS process ID (primarily for tests verifying zero orphans).
func (d *ChromiumCDPDriver) PID() int { return d.pid }

// CDPPort returns the loopback DevTools debugging port owned by this Chromium instance.
func (d *ChromiumCDPDriver) CDPPort() int { return d.cdpPort }

func prepareChromiumProfile(stateDir, profile string) (dir string, ephemeral bool, err error) {
	if strings.EqualFold(strings.TrimSpace(profile), "workspace") && strings.TrimSpace(stateDir) != "" {
		dir = filepath.Join(stateDir, "browser-profiles", "chromium-workspace")
		if err = os.MkdirAll(dir, 0o700); err != nil {
			return "", false, err
		}
		return dir, false, nil
	}
	dir, err = os.MkdirTemp("", "apexcode-chromium-*")
	if err != nil {
		return "", false, err
	}
	return dir, true, nil
}

func killProcessGroup(cmd *exec.Cmd, pgid int) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()

	if pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
	} else {
		_ = cmd.Process.Signal(syscall.SIGTERM)
	}

	select {
	case <-done:
		return
	case <-time.After(2 * time.Second):
	}

	if pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	} else {
		_ = cmd.Process.Kill()
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

// parseIPv4Lenient detects decimal-integer, hex, octal, and short-form dotted IPv4 literals
// (such as 0x7f000001, 2130706433, 0177.0.0.1, 127.1, 0xa9fea9fe, 2852039166).
func parseIPv4Lenient(host string) net.IP {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" || strings.Contains(h, ":") {
		return nil
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.To4()
	}
	parts := strings.Split(h, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return nil
	}
	parsePart := func(s string) (uint64, bool) {
		if s == "" {
			return 0, false
		}
		base := 10
		if strings.HasPrefix(s, "0x") {
			base = 16
			s = s[2:]
			if s == "" {
				return 0, false
			}
		} else if len(s) > 1 && s[0] == '0' {
			base = 8
		}
		v, err := strconv.ParseUint(s, base, 32)
		if err != nil {
			return 0, false
		}
		return v, true
	}
	vals := make([]uint64, len(parts))
	for i, p := range parts {
		v, ok := parsePart(p)
		if !ok {
			return nil
		}
		vals[i] = v
	}
	var full uint32
	switch len(vals) {
	case 1:
		full = uint32(vals[0])
	case 2:
		if vals[0] > 0xff || vals[1] > 0xffffff {
			return nil
		}
		full = uint32(vals[0]<<24 | vals[1])
	case 3:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xffff {
			return nil
		}
		full = uint32(vals[0]<<24 | vals[1]<<16 | vals[2])
	case 4:
		for _, v := range vals {
			if v > 0xff {
				return nil
			}
		}
		full = uint32(vals[0]<<24 | vals[1]<<16 | vals[2]<<8 | vals[3])
	}
	return net.IPv4(byte(full>>24), byte(full>>16), byte(full>>8), byte(full))
}

func isExternalPublicOrigin(origin string) bool {
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" || IsLoopbackHost(host) {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
			return false
		}
	} else if ip4 := parseIPv4Lenient(host); ip4 != nil {
		if ip4.IsLoopback() || ip4.IsPrivate() || ip4.IsLinkLocalUnicast() || ip4.IsUnspecified() {
			return false
		}
	}
	return true
}

func validateChromiumURL(rawURL, tabOrigin string, cdpPort int, isOutbound bool) error {
	if isOutbound {
		s := strings.TrimSpace(rawURL)
		if s == "" {
			return nil
		}
		lower := strings.ToLower(s)
		if lower == "about:blank" || strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "blob:") {
			return nil
		}
		if err := ValidateOutboundRequestURL(s); err != nil {
			return err
		}
	} else {
		if err := ValidateNavigationURL(rawURL); err != nil {
			return err
		}
	}

	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("%w: invalid URL syntax", ErrBlockedURL)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return fmt.Errorf("%w: missing host", ErrBlockedURL)
	}

	ip := net.ParseIP(host)
	if ip == nil {
		ip = parseIPv4Lenient(host)
	}
	if ip != nil {
		if ip.IsUnspecified() {
			return fmt.Errorf("%w: unspecified IP %q is blocked by SSRF policy", ErrBlockedURL, host)
		}
		if isBlockedMetadataIP(ip) {
			return fmt.Errorf("%w: IP %q is blocked by SSRF policy", ErrBlockedURL, host)
		}
	}

	isLoopbackOrUnspec := IsLoopbackHost(host) || (ip != nil && (ip.IsLoopback() || ip.IsUnspecified()))

	// Block access to Chromium's own loopback DevTools CDP control port.
	if cdpPort > 0 && isLoopbackOrUnspec {
		if portStr := u.Port(); portStr != "" {
			if p, err := strconv.Atoi(portStr); err == nil && p == cdpPort {
				return fmt.Errorf("%w: Chromium CDP control port %d is blocked", ErrBlockedURL, cdpPort)
			}
		}
	}

	// Block external public origins from making outbound requests/redirects to loopback or RFC1918 private hosts.
	if isOutbound && isExternalPublicOrigin(tabOrigin) {
		if isLoopbackOrUnspec || (ip != nil && ip.IsPrivate()) {
			return fmt.Errorf("%w: external origin %q cannot access private/loopback host %q", ErrBlockedURL, tabOrigin, host)
		}
	}

	return nil
}

func (d *ChromiumCDPDriver) EngineName() string { return "chromium" }

func (d *ChromiumCDPDriver) Events() <-chan EngineEvent { return d.events }

func (d *ChromiumCDPDriver) emit(ev EngineEvent) {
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

func (d *ChromiumCDPDriver) send(ctx context.Context, sessionID, method string, params, out any) error {
	if d.closed.Load() {
		return ErrEngineUnavailable
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), chromiumCommandTimeout)
		defer cancel()
	}

	id := d.nextID.Add(1)
	ch := make(chan cdpMessage, 1)

	d.mu.Lock()
	d.pending[id] = ch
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

	d.writeMu.Lock()
	err = d.conn.Write(ctx, websocket.MessageText, payload)
	d.writeMu.Unlock()
	if err != nil {
		return fmt.Errorf("%w: CDP write %s: %v", ErrEngineUnavailable, method, err)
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
				return fmt.Errorf("browser: decode CDP %s result: %w", method, err)
			}
		}
		return nil
	case <-d.done:
		return ErrEngineUnavailable
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *ChromiumCDPDriver) readLoop() {
	defer func() {
		d.mu.Lock()
		for id, ch := range d.pending {
			close(ch)
			delete(d.pending, id)
		}
		d.mu.Unlock()
		if !d.closed.Load() {
			d.emit(EngineEvent{Kind: "crash", Reason: "chromium CDP connection closed"})
		}
		close(d.done)
	}()

	for {
		_, data, err := d.conn.Read(context.Background())
		if err != nil {
			return
		}
		var msg cdpMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		if msg.ID == 0 && msg.Method != "" {
			d.handleCDPEvent(msg.SessionID, msg.Method, msg.Params)
			continue
		}
		d.mu.Lock()
		ch := d.pending[msg.ID]
		d.mu.Unlock()
		if ch != nil {
			select {
			case ch <- msg:
			default:
			}
		}
	}
}

func (d *ChromiumCDPDriver) tabBySessionID(sessionID string) *chromiumTab {
	if sessionID == "" {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if ct, ok := d.tabsBySession[sessionID]; ok {
		return ct
	}
	if ct, ok := d.childSessions[sessionID]; ok {
		return ct
	}
	if tid, ok := d.sessionTargets[sessionID]; ok {
		if ct, ok := d.tabsByTarget[tid]; ok {
			return ct
		}
		return d.childTargets[tid]
	}
	return nil
}

func (d *ChromiumCDPDriver) mainTabBySessionID(sessionID string) *chromiumTab {
	if sessionID == "" {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.tabsBySession[sessionID]
}

func (d *ChromiumCDPDriver) tabByTargetID(targetID string) *chromiumTab {
	if targetID == "" {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.tabsByTarget[targetID]
}

func (d *ChromiumCDPDriver) resolveTab(tab TabHandle) (*chromiumTab, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if ct, ok := d.tabsByID[tab.ID]; ok {
		return ct, nil
	}
	if tab.Context != "" {
		if ct, ok := d.tabsByTarget[tab.Context]; ok {
			return ct, nil
		}
		if ct, ok := d.tabsBySession[tab.Context]; ok {
			return ct, nil
		}
	}
	return nil, ErrTabNotFound
}

func (d *ChromiumCDPDriver) handleCDPEvent(sessionID, method string, params json.RawMessage) {
	switch method {
	case "Fetch.requestPaused":
		// Handle asynchronously so the CDP readLoop NEVER deadlocks awaiting CDP replies.
		raw := append(json.RawMessage(nil), params...)
		go d.handleRequestPaused(sessionID, raw)

	case "Target.attachedToTarget":
		// Handle asynchronously so we enable Fetch interception on popups/OOPIFs/workers
		// before resuming them from waitForDebuggerOnStart.
		raw := append(json.RawMessage(nil), params...)
		go d.handleAttachedToTarget(sessionID, raw)

	case "Target.detachedFromTarget":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		d.mu.Lock()
		delete(d.childSessions, p.SessionID)
		if tid, ok := d.sessionTargets[p.SessionID]; ok {
			delete(d.sessionTargets, p.SessionID)
			if sids := d.targetAutoSessions[tid]; len(sids) > 0 {
				kept := sids[:0]
				for _, s := range sids {
					if s != p.SessionID {
						kept = append(kept, s)
					}
				}
				if len(kept) == 0 {
					delete(d.targetAutoSessions, tid)
				} else {
					d.targetAutoSessions[tid] = kept
				}
			}
		}
		d.mu.Unlock()

	case "Page.frameNavigated":
		ct := d.mainTabBySessionID(sessionID)
		if ct == nil {
			return
		}
		var p struct {
			Frame struct {
				ID       string `json:"id"`
				ParentID string `json:"parentId"`
				URL      string `json:"url"`
			} `json:"frame"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		if p.Frame.ParentID != "" {
			return // ignore subframe navigations for top-level tab URL sync
		}
		orig, _ := ExtractOrigin(p.Frame.URL)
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
		ct := d.mainTabBySessionID(sessionID)
		if ct == nil {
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
		orig, _ := ExtractOrigin(p.URL)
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
		ct := d.mainTabBySessionID(sessionID)
		if ct == nil {
			return
		}
		go d.refreshTitleAndEmitNavigated(ct)

	case "Runtime.executionContextCreated":
		ct := d.mainTabBySessionID(sessionID)
		if ct == nil {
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
			// Never overwrite an active non-zero isolatedCtxID mid-document (prevents clobbering
			// node maps and WeakSet taint tracking).
			if ct.isolatedCtxID == 0 && (ct.mainFrameID == "" || p.Context.AuxData.FrameID == ct.mainFrameID) {
				ct.isolatedCtxID = p.Context.ID
			}
			ct.mu.Unlock()
		}

	case "Runtime.executionContextDestroyed":
		ct := d.mainTabBySessionID(sessionID)
		if ct == nil {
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
		ct := d.mainTabBySessionID(sessionID)
		if ct == nil {
			return
		}
		ct.mu.Lock()
		ct.isolatedCtxID = 0
		ct.mu.Unlock()

	case "Runtime.consoleAPICalled":
		ct := d.tabBySessionID(sessionID)
		if ct == nil {
			return
		}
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
		ct := d.tabBySessionID(sessionID)
		if ct == nil {
			return
		}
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
		ct := d.tabBySessionID(sessionID)
		if ct == nil {
			return
		}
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

	case "Target.targetInfoChanged":
		var p struct {
			TargetInfo struct {
				TargetID string `json:"targetId"`
				Type     string `json:"type"`
				Title    string `json:"title"`
				URL      string `json:"url"`
			} `json:"targetInfo"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		if p.TargetInfo.Type != "page" {
			return
		}
		ct := d.tabByTargetID(p.TargetInfo.TargetID)
		if ct == nil {
			return
		}
		ct.mu.Lock()
		changed := (p.TargetInfo.Title != "" && p.TargetInfo.Title != ct.title) ||
			(p.TargetInfo.URL != "" && p.TargetInfo.URL != ct.url)
		if p.TargetInfo.Title != "" {
			ct.title = p.TargetInfo.Title
		}
		if p.TargetInfo.URL != "" {
			ct.url = p.TargetInfo.URL
			ct.origin, _ = ExtractOrigin(p.TargetInfo.URL)
		}
		tabID := ct.tabID
		u := ct.url
		orig := ct.origin
		title := ct.title
		ct.mu.Unlock()
		if changed {
			d.emit(EngineEvent{
				Kind:   "navigated",
				TabID:  tabID,
				URL:    u,
				Origin: orig,
				Title:  title,
			})
		}

	case "Target.targetDestroyed":
		var p struct {
			TargetID string `json:"targetId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		d.mu.Lock()
		delete(d.targetAutoSessions, p.TargetID)
		for sid, tid := range d.sessionTargets {
			if tid == p.TargetID {
				delete(d.sessionTargets, sid)
			}
		}
		if _, isChild := d.childTargets[p.TargetID]; isChild {
			delete(d.childTargets, p.TargetID)
			d.mu.Unlock()
			return
		}
		ct := d.tabsByTarget[p.TargetID]
		if ct != nil {
			delete(d.tabsByTarget, ct.targetID)
			delete(d.tabsBySession, ct.sessionID)
			delete(d.tabsByID, ct.tabID)
			for sid, owner := range d.childSessions {
				if owner == ct {
					delete(d.childSessions, sid)
				}
			}
			for tid, owner := range d.childTargets {
				if owner == ct {
					delete(d.childTargets, tid)
				}
			}
		}
		d.mu.Unlock()
		if ct != nil {
			d.emit(EngineEvent{
				Kind:  "closed",
				TabID: ct.tabID,
			})
		}
	}
}

func (d *ChromiumCDPDriver) handleAttachedToTarget(parentSessionID string, raw json.RawMessage) {
	if d.closed.Load() {
		return
	}
	var p struct {
		SessionID  string `json:"sessionId"`
		TargetInfo struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
			OpenerID string `json:"openerId"`
			URL      string `json:"url"`
		} `json:"targetInfo"`
		WaitingForDebugger bool `json:"waitingForDebugger"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.SessionID == "" {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Check if this target is already a managed main tab (registered by CreateTab),
	// and always track sessionID -> targetID so tabBySessionID resolves even across races.
	d.mu.Lock()
	if p.TargetInfo.TargetID != "" {
		d.sessionTargets[p.SessionID] = p.TargetInfo.TargetID
	}
	mainTab, isMain := d.tabsByTarget[p.TargetInfo.TargetID]
	ownerTab := d.tabsByTarget[p.TargetInfo.OpenerID]
	if ownerTab == nil && parentSessionID != "" {
		ownerTab = d.tabsBySession[parentSessionID]
		if ownerTab == nil {
			ownerTab = d.childSessions[parentSessionID]
		}
	}
	// Do not misattribute a brand-new top-level page target (Type=="page" with empty OpenerID)
	// created by Target.createTarget to an unrelated existing tab.
	isTopLevelNewPage := p.TargetInfo.Type == "page" && p.TargetInfo.OpenerID == "" && parentSessionID == ""
	if ownerTab == nil && mainTab == nil && !isTopLevelNewPage && len(d.tabsByTarget) == 1 {
		for _, t := range d.tabsByTarget {
			ownerTab = t
		}
	}
	if !isMain && isTopLevelNewPage && p.TargetInfo.TargetID != "" {
		d.targetAutoSessions[p.TargetInfo.TargetID] = append(d.targetAutoSessions[p.TargetInfo.TargetID], p.SessionID)
	}
	if !isMain && ownerTab != nil {
		d.childSessions[p.SessionID] = ownerTab
		d.childTargets[p.TargetInfo.TargetID] = ownerTab
	}
	d.mu.Unlock()

	if isMain {
		if p.WaitingForDebugger {
			_ = d.send(ctx, p.SessionID, "Runtime.runIfWaitingForDebugger", nil, nil)
		}
		// Detach any duplicate auto-attached session on an already-managed main tab so
		// only the tab's primary Fetch.enable session intercepts its requests.
		if p.SessionID != mainTab.sessionID {
			_ = d.send(ctx, "", "Target.detachFromTarget", map[string]any{"sessionId": p.SessionID}, nil)
		}
		return
	}

	// Immediately enable Fetch interception on the child target BEFORE resuming execution.
	_ = d.send(ctx, p.SessionID, "Fetch.enable", map[string]any{
		"patterns": []map[string]any{
			{"urlPattern": "*", "requestStage": "Request"},
		},
	}, nil)

	// Block popup targets opened directly to a forbidden URL (e.g. window.open("http://169.254.169.254/...")).
	if p.TargetInfo.Type == "page" && p.TargetInfo.URL != "" && p.TargetInfo.URL != "about:blank" {
		ownerOrigin := ""
		if ownerTab != nil {
			ownerTab.mu.Lock()
			ownerOrigin = ownerTab.origin
			ownerTab.mu.Unlock()
		}
		blocked := validateChromiumURL(p.TargetInfo.URL, ownerOrigin, d.cdpPort, true) != nil
		if !blocked && d.cfg.CheckOutbound != nil && ownerTab != nil {
			if b, _ := d.cfg.CheckOutbound(ownerTab.tabID, p.TargetInfo.URL, "GET", "", nil); b {
				blocked = true
			}
		}
		if blocked {
			tabID := ""
			if ownerTab != nil {
				tabID = ownerTab.tabID
			}
			d.emit(EngineEvent{
				Kind:        "network_request",
				TabID:       tabID,
				RequestID:   "popup-" + p.TargetInfo.TargetID,
				Method:      "GET",
				URL:         p.TargetInfo.URL,
				Blocked:     true,
				BlockReason: "popup_policy_blocked",
			})
			_ = d.send(ctx, "", "Target.closeTarget", map[string]any{"targetId": p.TargetInfo.TargetID}, nil)
			return
		}
	}

	// Recursively auto-attach grandchildren if supported.
	_ = d.send(ctx, p.SessionID, "Target.setAutoAttach", map[string]any{
		"autoAttach":             true,
		"waitForDebuggerOnStart": true,
		"flatten":                true,
	}, nil)

	if p.WaitingForDebugger {
		_ = d.send(ctx, p.SessionID, "Runtime.runIfWaitingForDebugger", nil, nil)
	}
}

func (d *ChromiumCDPDriver) refreshTitleAndEmitNavigated(ct *chromiumTab) {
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

func (d *ChromiumCDPDriver) handleRequestPaused(sessionID string, raw json.RawMessage) {
	if d.closed.Load() {
		return
	}
	var p struct {
		RequestID string `json:"requestId"`
		NetworkID string `json:"networkId"`
		Request   struct {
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
		if err := d.send(ctx, sessionID, "Fetch.getRequestPostData", map[string]any{"requestId": p.RequestID}, &pd); err == nil {
			postData = pd.PostData
		}
	}

	ct := d.tabBySessionID(sessionID)
	tabID := ""
	tabOrigin := ""
	var policy NetworkPolicy
	if ct != nil {
		ct.mu.Lock()
		tabID = ct.tabID
		tabOrigin = ct.origin
		policy = ct.policy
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
	}

	blocked := false
	blockReason := ""

	// 1) Enforce SSRF policy (self-CDP port, non-canonical IPs, unspecified, metadata,
	//    and external->private/loopback) on ALL requests (tabs, popups, OOPIFs, workers,
	//    initial navs, redirects, and subresources).
	if err := validateChromiumURL(p.Request.URL, tabOrigin, d.cdpPort, true); err != nil {
		blocked = true
		blockReason = "ssrf_policy"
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

	// 3) Enforce cross-origin secret exfiltration tripwire on URL, headers, AND postData body.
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
		_ = d.send(ctx, sessionID, "Fetch.failRequest", map[string]any{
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
	_ = d.send(ctx, sessionID, "Fetch.continueRequest", contParams, nil)
}

func (d *ChromiumCDPDriver) CreateTab(ctx context.Context, opts TabOptions) (TabHandle, error) {
	w, h := opts.Width, opts.Height
	if w <= 0 {
		w = 1280
	}
	if h <= 0 {
		h = 840
	}

	// Reuse the initial about:blank target on first tab so headful Chromium has no extra blank tab.
	targetID := ""
	createdNew := false
	d.mu.RLock()
	noTabs := len(d.tabsByTarget) == 0
	d.mu.RUnlock()
	if noTabs {
		var targets struct {
			TargetInfos []struct {
				TargetID string `json:"targetId"`
				Type     string `json:"type"`
				URL      string `json:"url"`
			} `json:"targetInfos"`
		}
		if err := d.send(ctx, "", "Target.getTargets", nil, &targets); err == nil {
			for _, ti := range targets.TargetInfos {
				if ti.Type == "page" && ti.URL == "about:blank" {
					targetID = ti.TargetID
					break
				}
			}
		}
	}

	if targetID == "" {
		var res struct {
			TargetID string `json:"targetId"`
		}
		if err := d.send(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"}, &res); err != nil {
			return TabHandle{}, err
		}
		targetID = res.TargetID
		createdNew = true
	}

	cleanupTarget := func() {
		if createdNew && targetID != "" {
			_ = d.send(ctx, "", "Target.closeTarget", map[string]any{"targetId": targetID}, nil)
		}
	}

	var attachRes struct {
		SessionID string `json:"sessionId"`
	}
	if err := d.send(ctx, "", "Target.attachToTarget", map[string]any{
		"targetId": targetID,
		"flatten":  true,
	}, &attachRes); err != nil {
		cleanupTarget()
		return TabHandle{}, err
	}
	sid := attachRes.SessionID

	id := opts.TabID
	if id == "" {
		id = targetID
	}
	ct := &chromiumTab{
		tabID:        id,
		targetID:     targetID,
		sessionID:    sid,
		width:        w,
		height:       h,
		taintedNodes: make(map[uint64]bool),
		reqMeta:      make(map[string]chromiumReqMeta),
	}

	// Register tab before enabling domains so any auto-attach / event callbacks map immediately.
	d.mu.Lock()
	d.tabsByID[id] = ct
	d.tabsBySession[sid] = ct
	d.tabsByTarget[targetID] = ct
	d.sessionTargets[sid] = targetID
	staleAuto := append([]string(nil), d.targetAutoSessions[targetID]...)
	delete(d.targetAutoSessions, targetID)
	d.mu.Unlock()

	// Resume and detach any prior auto-attached session on targetID so this tab has exactly one Fetch.enable session.
	for _, autoSID := range staleAuto {
		if autoSID != "" && autoSID != sid {
			_ = d.send(ctx, autoSID, "Runtime.runIfWaitingForDebugger", nil, nil)
			_ = d.send(ctx, "", "Target.detachFromTarget", map[string]any{"sessionId": autoSID}, nil)
			d.mu.Lock()
			delete(d.childSessions, autoSID)
			delete(d.sessionTargets, autoSID)
			d.mu.Unlock()
		}
	}

	cleanupTab := func() {
		d.mu.Lock()
		delete(d.tabsByID, ct.tabID)
		delete(d.tabsBySession, ct.sessionID)
		delete(d.tabsByTarget, ct.targetID)
		d.mu.Unlock()
		cleanupTarget()
	}

	if d.cfg.Headless {
		_ = d.send(ctx, sid, "Emulation.setDeviceMetricsOverride", map[string]any{
			"width":             w,
			"height":            h,
			"deviceScaleFactor": 1,
			"mobile":            false,
		}, nil)
	}

	for _, domain := range []string{"Page.enable", "Runtime.enable", "Network.enable", "DOM.enable", "Accessibility.enable"} {
		if err := d.send(ctx, sid, domain, nil, nil); err != nil {
			cleanupTab()
			return TabHandle{}, fmt.Errorf("browser: enable CDP %s: %w", domain, err)
		}
	}

	// Pre-install isolated-world closure-encapsulated taint WeakSet, non-configurable value getters,
	// and FormData guard on every new document before any script executes.
	_ = d.send(ctx, sid, "Page.addScriptToEvaluateOnNewDocument", map[string]any{
		"source":    chromiumIsolatedInitJS,
		"worldName": chromiumIsolatedWorldName,
	}, nil)

	// Enable full Fetch request interception (initial navs, redirects, and subresources).
	if err := d.send(ctx, sid, "Fetch.enable", map[string]any{
		"patterns": []map[string]any{
			{"urlPattern": "*", "requestStage": "Request"},
		},
	}, nil); err != nil {
		cleanupTab()
		return TabHandle{}, fmt.Errorf("browser: enable CDP Fetch: %w", err)
	}

	// Resume if browser-level setAutoAttach paused this newly created target.
	_ = d.send(ctx, sid, "Runtime.runIfWaitingForDebugger", nil, nil)

	// Initialize isolated world immediately for the initial about:blank document.
	_, _ = d.ensureIsolatedWorld(ctx, ct)

	return TabHandle{ID: id, Context: targetID}, nil
}

func (d *ChromiumCDPDriver) CloseTab(ctx context.Context, tab TabHandle) error {
	ct, err := d.resolveTab(tab)
	if err != nil {
		return err
	}
	d.mu.Lock()
	delete(d.tabsByID, ct.tabID)
	delete(d.tabsBySession, ct.sessionID)
	delete(d.tabsByTarget, ct.targetID)
	for sid, owner := range d.childSessions {
		if owner == ct {
			delete(d.childSessions, sid)
		}
	}
	for tid, owner := range d.childTargets {
		if owner == ct {
			delete(d.childTargets, tid)
		}
	}
	d.mu.Unlock()
	return d.send(ctx, "", "Target.closeTarget", map[string]any{"targetId": ct.targetID}, nil)
}

func (d *ChromiumCDPDriver) Navigate(ctx context.Context, tab TabHandle, act NavAction, rawURL string, wait WaitUntil) (CommittedNav, error) {
	ct, err := d.resolveTab(tab)
	if err != nil {
		return CommittedNav{}, err
	}
	if act == "" {
		act = NavGoto
	}
	if act == NavGoto {
		if err := validateChromiumURL(rawURL, "", d.cdpPort, false); err != nil {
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
		if err := d.send(ctx, ct.sessionID, "Page.reload", map[string]any{}, nil); err != nil {
			return CommittedNav{}, err
		}
	default:
		var navRes struct {
			FrameID   string `json:"frameId"`
			ErrorText string `json:"errorText"`
		}
		if err := d.send(ctx, ct.sessionID, "Page.navigate", map[string]any{"url": rawURL}, &navRes); err != nil {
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

	// Wait briefly for DOM ready state according to WaitUntil.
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

func (d *ChromiumCDPDriver) navigateHistory(ctx context.Context, ct *chromiumTab, delta int) error {
	var hist struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			ID int `json:"id"`
		} `json:"entries"`
	}
	if err := d.send(ctx, ct.sessionID, "Page.getNavigationHistory", nil, &hist); err != nil {
		return err
	}
	targetIdx := hist.CurrentIndex + delta
	if targetIdx < 0 || targetIdx >= len(hist.Entries) {
		return nil
	}
	return d.send(ctx, ct.sessionID, "Page.navigateToHistoryEntry", map[string]any{
		"entryId": hist.Entries[targetIdx].ID,
	}, nil)
}

func (d *ChromiumCDPDriver) waitForReady(ctx context.Context, ct *chromiumTab, wait WaitUntil) {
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

func (d *ChromiumCDPDriver) CommittedState(ctx context.Context, tab TabHandle) (FrameOriginState, error) {
	ct, err := d.resolveTab(tab)
	if err != nil {
		return FrameOriginState{}, err
	}
	return d.committedStateForTab(ctx, ct)
}

func (d *ChromiumCDPDriver) committedStateForTab(ctx context.Context, ct *chromiumTab) (FrameOriginState, error) {
	// Authoritative browser-side URL + securityOrigin from CDP Page.getFrameTree (never spoofable page JS).
	var tree struct {
		FrameTree struct {
			Frame struct {
				ID             string `json:"id"`
				URL            string `json:"url"`
				SecurityOrigin string `json:"securityOrigin"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := d.send(ctx, ct.sessionID, "Page.getFrameTree", nil, &tree); err != nil {
		return FrameOriginState{}, err
	}
	topURL := tree.FrameTree.Frame.URL
	if tree.FrameTree.Frame.ID != "" {
		ct.mu.Lock()
		ct.mainFrameID = tree.FrameTree.Frame.ID
		ct.mu.Unlock()
	}
	topOrigin, opaque := ExtractOrigin(topURL)

	// Respect CDP's authoritative securityOrigin (catches CSP: sandbox opaque origins!).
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

// chromiumIsolatedInitJS keeps the taint WeakSet, node maps, and original native value
// descriptors strictly inside the IIFE closure — never exposed on globalThis.
// Value descriptors are locked non-configurable and FormData is wrapped so even
// globalThis.__apexInputValDesc.get, __apexTainted.delete, and new FormData(form)
// cannot extract tainted secrets in the isolated world.
const chromiumIsolatedInitJS = `(() => {
	const g = globalThis;
	if (g.__apexBridge) return true;

	const tainted = new WeakSet();
	const nodes = new Map();
	const ids = new WeakMap();
	let nextId = 1;

	const wsAdd = Function.prototype.call.bind(WeakSet.prototype.add, tainted);
	const wsHas = Function.prototype.call.bind(WeakSet.prototype.has, tainted);
	const mapGet = Function.prototype.call.bind(Map.prototype.get, nodes);
	const mapSet = Function.prototype.call.bind(Map.prototype.set, nodes);
	const wmGet = Function.prototype.call.bind(WeakMap.prototype.get, ids);
	const wmSet = Function.prototype.call.bind(WeakMap.prototype.set, ids);

	const origInputDesc = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value');
	const origAreaDesc = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
	const origInputGet = origInputDesc && origInputDesc.get;
	const origInputSet = origInputDesc && origInputDesc.set;
	const origAreaGet = origAreaDesc && origAreaDesc.get;
	const origAreaSet = origAreaDesc && origAreaDesc.set;

	const isSensitive = (el) => {
		if (!el) return false;
		if (wsHas(el)) return true;
		if (el.tagName === 'INPUT') {
			const t = (el.getAttribute('type') || '').toLowerCase();
			if (t === 'password') return true;
		}
		return false;
	};

	if (origInputGet && origInputSet) {
		Object.defineProperty(HTMLInputElement.prototype, 'value', {
			configurable: false,
			enumerable: origInputDesc.enumerable,
			get() {
				if (isSensitive(this)) return '[REDACTED:vault]';
				return origInputGet.call(this);
			},
			set(v) {
				return origInputSet.call(this, v);
			}
		});
	}

	if (origAreaGet && origAreaSet) {
		Object.defineProperty(HTMLTextAreaElement.prototype, 'value', {
			configurable: false,
			enumerable: origAreaDesc.enumerable,
			get() {
				if (isSensitive(this)) return '[REDACTED:vault]';
				return origAreaGet.call(this);
			},
			set(v) {
				return origAreaSet.call(this, v);
			}
		});
	}

	// Guard FormData in the isolated world because native FormData(form) reads C++
	// HTMLInputElement::Value() directly, bypassing the JS prototype getter.
	const OrigFormData = g.FormData;
	if (typeof OrigFormData === 'function') {
		const fdSet = Function.prototype.call.bind(OrigFormData.prototype.set);
		const fdHas = Function.prototype.call.bind(OrigFormData.prototype.has);
		const GuardedFormData = function FormData(form, submitter) {
			const fd = submitter !== undefined
				? new OrigFormData(form, submitter)
				: (form !== undefined ? new OrigFormData(form) : new OrigFormData());
			if (form && form.elements) {
				const seen = new Set();
				for (const el of form.elements) {
					if (!el || !el.name || !isSensitive(el)) continue;
					if (!seen.has(el.name) && fdHas(fd, el.name)) {
						fdSet(fd, el.name, '[REDACTED:vault]');
						seen.add(el.name);
					}
				}
			}
			return fd;
		};
		GuardedFormData.prototype = OrigFormData.prototype;
		try {
			Object.defineProperty(OrigFormData.prototype, 'constructor', {
				value: GuardedFormData,
				writable: false,
				configurable: false,
				enumerable: false
			});
		} catch (_) {}
		try {
			Object.defineProperty(g, 'FormData', {
				value: GuardedFormData,
				writable: false,
				configurable: false,
				enumerable: false
			});
		} catch (_) {}
	}

	// Frozen, non-configurable, non-writable capability bridge: never returns raw secret values
	// and never exposes taint removal.
	const bridge = Object.freeze({
		isTainted(el) {
			return isSensitive(el);
		},
		registerNode(el) {
			const existing = wmGet(el);
			if (existing !== undefined) return existing;
			const id = nextId++;
			wmSet(el, id);
			mapSet(id, el);
			return id;
		},
		focusNode(nodeId) {
			const el = mapGet(nodeId);
			if (el) {
				el.scrollIntoView({ block: 'center', inline: 'center' });
				el.focus();
			}
		},
		clearNode(nodeId) {
			const el = mapGet(nodeId);
			if (el && 'value' in el) {
				if (el instanceof HTMLTextAreaElement && origAreaSet) origAreaSet.call(el, '');
				else if (el instanceof HTMLInputElement && origInputSet) origInputSet.call(el, '');
				else el.value = '';
				el.dispatchEvent(new Event('input', { bubbles: true }));
				el.dispatchEvent(new Event('change', { bubbles: true }));
			}
		},
		fillSecret(nodeId, secretVal, shouldSubmit) {
			const el = mapGet(nodeId);
			if (!el) throw new Error('target element not found');
			wsAdd(el);
			if (el instanceof HTMLTextAreaElement && origAreaSet) origAreaSet.call(el, secretVal);
			else if (el instanceof HTMLInputElement && origInputSet) origInputSet.call(el, secretVal);
			else el.value = secretVal;
			el.dispatchEvent(new Event('input', { bubbles: true }));
			el.dispatchEvent(new Event('change', { bubbles: true }));
			if (shouldSubmit && el.form) {
				if (typeof el.form.requestSubmit === 'function') el.form.requestSubmit();
				else el.form.submit();
			}
			return true;
		},
		safeValue(el) {
			if (isSensitive(el)) return '[REDACTED:vault]';
			if ('value' in el && el.value != null) return String(el.value).slice(0, 120);
			return '';
		}
	});

	Object.defineProperty(g, '__apexBridge', {
		value: bridge,
		writable: false,
		configurable: false,
		enumerable: false
	});
	return true;
})()`

func (d *ChromiumCDPDriver) ensureIsolatedWorld(ctx context.Context, ct *chromiumTab) (int64, error) {
	// Serialize isolated-world creation per tab so concurrent callers (e.g. Page.loadEventFired
	// vs Snapshot/FillSecretField) never create duplicate worlds or clobber node maps / WeakSet taint.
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
		if err := d.send(ctx, ct.sessionID, "Page.getFrameTree", nil, &tree); err != nil {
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
	if err := d.send(ctx, ct.sessionID, "Page.createIsolatedWorld", map[string]any{
		"frameId":             frameID,
		"worldName":           chromiumIsolatedWorldName,
		"grantUniveralAccess": false, // CDP protocol spelling
	}, &world); err != nil {
		return 0, err
	}

	// Re-check under ct.mu in case executionContextCreated populated it concurrently (unlikely under worldMu).
	ct.mu.Lock()
	if ct.isolatedCtxID == 0 {
		ct.isolatedCtxID = world.ExecutionContextID
	}
	activeID := ct.isolatedCtxID
	ct.mu.Unlock()

	_ = d.send(ctx, ct.sessionID, "Runtime.evaluate", map[string]any{
		"expression":    chromiumIsolatedInitJS,
		"contextId":     activeID,
		"returnByValue": true,
	}, nil)

	return activeID, nil
}

func isStaleContextErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "cannot find context with specified id") ||
		strings.Contains(msg, "execution context was destroyed")
}

func (d *ChromiumCDPDriver) evalInIsolatedWorld(ctx context.Context, ct *chromiumTab, expr string) (any, error) {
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

func (d *ChromiumCDPDriver) evalInIsolatedWorldOnce(ctx context.Context, ct *chromiumTab, expr string) (any, error) {
	ctxID, err := d.ensureIsolatedWorld(ctx, ct)
	if err != nil {
		return nil, err
	}
	// Ensure redaction bridge is installed (idempotent no-op if already present).
	_ = d.send(ctx, ct.sessionID, "Runtime.evaluate", map[string]any{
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
	if err := d.send(ctx, ct.sessionID, "Runtime.evaluate", map[string]any{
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

func (d *ChromiumCDPDriver) CaptureDOMAndAX(ctx context.Context, tab TabHandle, _ SnapshotOpts) (RawDOMSnapshot, error) {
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
		return RawDOMSnapshot{}, fmt.Errorf("browser: unexpected snapshot payload from Chromium")
	}
	var snap RawDOMSnapshot
	if err := json.Unmarshal([]byte(rawJSON), &snap); err != nil {
		return RawDOMSnapshot{}, fmt.Errorf("browser: parse Chromium snapshot: %w", err)
	}

	// Best-effort CDP Accessibility tree enrichment.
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
	if err := d.send(ctx, ct.sessionID, "Accessibility.getFullAXTree", nil, &axTree); err == nil {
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

	// Authoritative URL/Origin/SecurityOrigin strictly from CDP Page.getFrameTree (never page JS).
	state, err := d.committedStateForTab(ctx, ct)
	if err != nil {
		return RawDOMSnapshot{}, err
	}
	snap.URL = state.TopURL
	snap.Origin = state.TopOrigin
	if state.Title != "" {
		snap.Title = state.Title
	}
	// Mark every captured top-frame node with authoritative TopOrigin and belt-and-suspenders taint.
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

func cdpMouseButton(btn string) (string, int) {
	switch strings.ToLower(strings.TrimSpace(btn)) {
	case "right":
		return "right", 2
	case "middle":
		return "middle", 4
	default:
		return "left", 1
	}
}

func cdpModifiers(mods []string) int {
	mask := 0
	for _, m := range mods {
		switch strings.ToLower(strings.TrimSpace(m)) {
		case "alt", "option":
			mask |= 1
		case "ctrl", "control":
			mask |= 2
		case "meta", "cmd", "command":
			mask |= 4
		case "shift":
			mask |= 8
		}
	}
	return mask
}

func (d *ChromiumCDPDriver) DispatchInput(ctx context.Context, tab TabHandle, ev TrustedInputEvent) error {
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
		if err := d.send(ctx, ct.sessionID, "Input.dispatchMouseEvent", map[string]any{
			"type":      "mouseMoved",
			"x":         x,
			"y":         y,
			"modifiers": mods,
		}, nil); err != nil {
			return err
		}
		for i := 1; i <= count; i++ {
			if err := d.send(ctx, ct.sessionID, "Input.dispatchMouseEvent", map[string]any{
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
			if err := d.send(ctx, ct.sessionID, "Input.dispatchMouseEvent", map[string]any{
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
		return d.send(ctx, ct.sessionID, "Input.dispatchMouseEvent", map[string]any{
			"type":      "mouseMoved",
			"x":         math.Round(ev.X),
			"y":         math.Round(ev.Y),
			"modifiers": cdpModifiers(ev.Modifiers),
		}, nil)

	case "down":
		btn, btnMask := cdpMouseButton(ev.Button)
		return d.send(ctx, ct.sessionID, "Input.dispatchMouseEvent", map[string]any{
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
		return d.send(ctx, ct.sessionID, "Input.dispatchMouseEvent", map[string]any{
			"type":       "mouseReleased",
			"x":          math.Round(ev.X),
			"y":          math.Round(ev.Y),
			"button":     btn,
			"buttons":    0,
			"clickCount": 1,
			"modifiers":  cdpModifiers(ev.Modifiers),
		}, nil)

	case "wheel":
		return d.send(ctx, ct.sessionID, "Input.dispatchMouseEvent", map[string]any{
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
		return d.send(ctx, ct.sessionID, "Input.insertText", map[string]any{"text": ev.Text}, nil)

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
		if err := d.send(ctx, ct.sessionID, "Input.dispatchKeyEvent", down, nil); err != nil {
			return err
		}
		return d.send(ctx, ct.sessionID, "Input.dispatchKeyEvent", map[string]any{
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

func mapCDPKey(k string) (key, code string, vk int, text string) {
	switch k {
	case "Enter":
		return "Enter", "Enter", 13, "\r"
	case "Tab":
		return "Tab", "Tab", 9, ""
	case "Backspace":
		return "Backspace", "Backspace", 8, ""
	case "Escape":
		return "Escape", "Escape", 27, ""
	case "ArrowLeft":
		return "ArrowLeft", "ArrowLeft", 37, ""
	case "ArrowUp":
		return "ArrowUp", "ArrowUp", 38, ""
	case "ArrowRight":
		return "ArrowRight", "ArrowRight", 39, ""
	case "ArrowDown":
		return "ArrowDown", "ArrowDown", 40, ""
	case "Delete":
		return "Delete", "Delete", 46, ""
	case "Home":
		return "Home", "Home", 36, ""
	case "End":
		return "End", "End", 35, ""
	case "PageUp":
		return "PageUp", "PageUp", 33, ""
	case "PageDown":
		return "PageDown", "PageDown", 34, ""
	case " ":
		return " ", "Space", 32, " "
	default:
		runes := []rune(k)
		if len(runes) == 1 {
			return k, "", int(runes[0]), k
		}
		return "", "", 0, ""
	}
}

// FillSecretField sets an input/textarea value via the closure-encapsulated native prototype
// setter inside the V8 isolated world, marks the element tainted in the private WeakSet,
// fires input/change events, and optionally submits the owning form. Never logs or echoes secret.
func (d *ChromiumCDPDriver) FillSecretField(ctx context.Context, tab TabHandle, backendNodeID uint64, secret string, submit bool) error {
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

func (d *ChromiumCDPDriver) fillSecretFieldOnce(ctx context.Context, ct *chromiumTab, backendNodeID uint64, secret string, submit bool) error {
	ctxID, err := d.ensureIsolatedWorld(ctx, ct)
	if err != nil {
		return err
	}

	_ = d.send(ctx, ct.sessionID, "Runtime.evaluate", map[string]any{
		"expression":    chromiumIsolatedInitJS,
		"contextId":     ctxID,
		"returnByValue": true,
	}, nil)

	var globRes struct {
		Result struct {
			ObjectID string `json:"objectId"`
		} `json:"result"`
	}
	if err := d.send(ctx, ct.sessionID, "Runtime.evaluate", map[string]any{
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
		_ = d.send(ctx, ct.sessionID, "Runtime.releaseObject", map[string]any{"objectId": globRes.Result.ObjectID}, nil)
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
	if err := d.send(ctx, ct.sessionID, "Runtime.callFunctionOn", map[string]any{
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

func (d *ChromiumCDPDriver) EvalJS(ctx context.Context, tab TabHandle, expr string, isolatedWorld bool) (EvalOutcome, error) {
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
	if err := d.send(ctx, ct.sessionID, "Runtime.evaluate", map[string]any{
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

func (d *ChromiumCDPDriver) ReadFrame(ctx context.Context, tab TabHandle) (FrameBufferView, error) {
	ct, err := d.resolveTab(tab)
	if err != nil {
		return FrameBufferView{}, err
	}
	var shot struct {
		Data string `json:"data"`
	}
	if err := d.send(ctx, ct.sessionID, "Page.captureScreenshot", map[string]any{
		"format": "png",
	}, &shot); err != nil {
		return FrameBufferView{}, err
	}
	pngBytes, err := base64.StdEncoding.DecodeString(shot.Data)
	if err != nil {
		return FrameBufferView{}, fmt.Errorf("browser: decode Chromium screenshot: %w", err)
	}

	// Capture sensitive rects via isolated bridge and FAIL CLOSED if evaluation or parsing fails.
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

func (d *ChromiumCDPDriver) SetNativeWindowVisible(ctx context.Context, tab TabHandle, visible bool) error {
	if d.cfg.Headless {
		return nil
	}
	ct, err := d.resolveTab(tab)
	if err != nil {
		return err
	}

	var win struct {
		WindowID int `json:"windowId"`
	}
	hasWin := d.send(ctx, "", "Browser.getWindowForTarget", map[string]any{
		"targetId": ct.targetID,
	}, &win) == nil

	if visible {
		if hasWin {
			_ = d.send(ctx, "", "Browser.setWindowBounds", map[string]any{
				"windowId": win.WindowID,
				"bounds":   map[string]any{"windowState": "normal"},
			}, nil)
		}
		if err := d.send(ctx, "", "Target.activateTarget", map[string]any{
			"targetId": ct.targetID,
		}, nil); err != nil {
			return err
		}
		if runtime.GOOS == "darwin" && d.pid > 0 {
			pid := d.pid
			go func() {
				osaCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				script := fmt.Sprintf(`tell application "System Events" to set frontmost of (first process whose unix id is %d) to true`, pid)
				_ = exec.CommandContext(osaCtx, "osascript", "-e", script).Run()
			}()
		}
		return nil
	}

	if hasWin {
		return d.send(ctx, "", "Browser.setWindowBounds", map[string]any{
			"windowId": win.WindowID,
			"bounds":   map[string]any{"windowState": "minimized"},
		}, nil)
	}
	return nil
}

func (d *ChromiumCDPDriver) ConfigureNetwork(ctx context.Context, tab TabHandle, rules NetworkPolicy) error {
	ct, err := d.resolveTab(tab)
	if err != nil {
		return err
	}
	ct.mu.Lock()
	ct.policy = rules
	ct.mu.Unlock()

	// Ensure Fetch interception remains enabled for all requests.
	return d.send(ctx, ct.sessionID, "Fetch.enable", map[string]any{
		"patterns": []map[string]any{
			{"urlPattern": "*", "requestStage": "Request"},
		},
	}, nil)
}

func (d *ChromiumCDPDriver) Close() error {
	if !d.closed.CompareAndSwap(false, true) {
		return nil
	}
	if d.conn != nil {
		// Send Browser.close directly on the socket (d.send checks d.closed).
		if payload, err := json.Marshal(cdpCommand{ID: d.nextID.Add(1), Method: "Browser.close"}); err == nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 750*time.Millisecond)
			d.writeMu.Lock()
			_ = d.conn.Write(closeCtx, websocket.MessageText, payload)
			d.writeMu.Unlock()
			cancel()
		}
		_ = d.conn.Close(websocket.StatusNormalClosure, "closing")
	}
	killProcessGroup(d.cmd, d.pgid)
	if d.ephemeral && d.profileDir != "" {
		_ = os.RemoveAll(d.profileDir)
	}
	select {
	case <-d.done:
	case <-time.After(1 * time.Second):
	}
	d.eventsMu.Lock()
	if !d.eventsClosed {
		d.eventsClosed = true
		close(d.events)
	}
	d.eventsMu.Unlock()
	return nil
}
