package browser

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// MockPage describes a synthetic page served by MockEngineDriver.
type MockPage struct {
	URL           string
	Origin        string
	Title         string
	Status        int
	Nodes         []RawDOMNode
	TextContent   string
	HTMLSample    string
	HasTurnstile  bool
	HasRecaptcha  bool
	HasHcaptcha   bool
	HasArkose     bool
	HasAWSWAF     bool
	HasWebAuthn   bool
	ChallengeHint string
	FrameOrigin   string // overrides TargetFrameOrigin in CommittedState when set
	OpaqueOrigin  bool
	OnSubmit      func(tabID string, values map[uint64]string)
	OnEval        func(tabID, expr string, isolated bool) EvalOutcome
}

type mockTab struct {
	id           string
	width        int
	height       int
	history      []string
	histIdx      int
	currentURL   string
	origin       string
	title        string
	nodes        []RawDOMNode
	values       map[uint64]string
	tainted      map[uint64]bool
	scrollX      float64
	scrollY      float64
	maxScrollY   float64
	nativeOpen   bool
	policy       NetworkPolicy
	frameOrigin  string
	opaqueOrigin bool
	page         *MockPage
	seq          uint64
}

// MockEngineDriver is an in-process deterministic EngineDriver for pure-Go unit,
// adversarial security, and integration tests without spawning a real browser binary.
type MockEngineDriver struct {
	mu       sync.RWMutex
	pages    map[string]*MockPage
	tabs     map[string]*mockTab
	events   chan EngineEvent
	closed   atomic.Bool
	crashed  atomic.Bool
	nextNode atomic.Uint64
	submits  []MockSubmitRecord

	// OnRequest is an optional hook fired when SimulateOutboundRequest runs.
	OnRequest func(tabID, rawURL, method, body string, headers map[string]string) (blocked bool, reason string)
}

// MockSubmitRecord records values submitted via a form inside MockEngineDriver.
type MockSubmitRecord struct {
	TabID  string
	URL    string
	Values map[uint64]string
}

// NewMockEngineDriver creates a ready-to-use MockEngineDriver.
func NewMockEngineDriver() *MockEngineDriver {
	d := &MockEngineDriver{
		pages:  make(map[string]*MockPage),
		tabs:   make(map[string]*mockTab),
		events: make(chan EngineEvent, 128),
	}
	d.nextNode.Store(100)
	return d
}

// RegisterPage registers a synthetic page returned when navigating to page.URL.
func (d *MockEngineDriver) RegisterPage(page MockPage) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := page
	if p.Origin == "" {
		if orig, opaque := ExtractOrigin(p.URL); !opaque {
			p.Origin = orig
		}
	}
	if p.Status == 0 {
		p.Status = 200
	}
	d.pages[p.URL] = &p
}

// Submits returns a copy of all form submissions captured by the mock driver.
func (d *MockEngineDriver) Submits() []MockSubmitRecord {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]MockSubmitRecord, len(d.submits))
	for i, s := range d.submits {
		vals := make(map[uint64]string, len(s.Values))
		for k, v := range s.Values {
			vals[k] = v
		}
		out[i] = MockSubmitRecord{TabID: s.TabID, URL: s.URL, Values: vals}
	}
	return out
}

// FlipInputType simulates hostile page JS changing input.type="password" to "text".
func (d *MockEngineDriver) FlipInputType(tabID string, nodeID uint64, newType string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	t, ok := d.tabs[tabID]
	if !ok {
		return
	}
	for i := range t.nodes {
		if t.nodes[i].BackendNodeID == nodeID {
			t.nodes[i].InputType = newType
			return
		}
	}
}

// EmitEvent injects an asynchronous EngineEvent for testing.
func (d *MockEngineDriver) EmitEvent(ev EngineEvent) {
	if d.closed.Load() {
		return
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	select {
	case d.events <- ev:
	default:
	}
}

// SimulateCrash simulates an unexpected renderer worker crash.
func (d *MockEngineDriver) SimulateCrash(tabID string) {
	d.crashed.Store(true)
	d.EmitEvent(EngineEvent{
		Kind:   "crash",
		TabID:  tabID,
		Reason: "simulated renderer crash",
	})
}

func (d *MockEngineDriver) EngineName() string { return "mock" }

func (d *MockEngineDriver) Events() <-chan EngineEvent { return d.events }

func (d *MockEngineDriver) CreateTab(_ context.Context, opts TabOptions) (TabHandle, error) {
	if d.closed.Load() || d.crashed.Load() {
		return TabHandle{}, ErrEngineUnavailable
	}
	w, h := opts.Width, opts.Height
	if w <= 0 {
		w = 1280
	}
	if h <= 0 {
		h = 800
	}
	id := opts.TabID
	if id == "" {
		id = fmt.Sprintf("mock-%d", time.Now().UnixNano())
	}
	d.mu.Lock()
	d.tabs[id] = &mockTab{
		id:         id,
		width:      w,
		height:     h,
		values:     make(map[uint64]string),
		tainted:    make(map[uint64]bool),
		maxScrollY: 1200,
	}
	d.mu.Unlock()
	return TabHandle{ID: id, Context: id}, nil
}

func (d *MockEngineDriver) CloseTab(_ context.Context, tab TabHandle) error {
	d.mu.Lock()
	delete(d.tabs, tab.ID)
	d.mu.Unlock()
	return nil
}

func (d *MockEngineDriver) Navigate(_ context.Context, tab TabHandle, act NavAction, rawURL string, _ WaitUntil) (CommittedNav, error) {
	if d.closed.Load() || d.crashed.Load() {
		return CommittedNav{}, ErrEngineUnavailable
	}
	d.mu.Lock()
	t, ok := d.tabs[tab.ID]
	if !ok {
		d.mu.Unlock()
		return CommittedNav{}, ErrTabNotFound
	}

	targetURL := rawURL
	switch act {
	case NavBack:
		if t.histIdx > 0 {
			t.histIdx--
			targetURL = t.history[t.histIdx]
		} else {
			targetURL = t.currentURL
		}
	case NavForward:
		if t.histIdx+1 < len(t.history) {
			t.histIdx++
			targetURL = t.history[t.histIdx]
		} else {
			targetURL = t.currentURL
		}
	case NavReload:
		targetURL = t.currentURL
	case NavGoto, "":
		if t.histIdx+1 < len(t.history) {
			t.history = t.history[:t.histIdx+1]
		}
		t.history = append(t.history, targetURL)
		t.histIdx = len(t.history) - 1
	}

	p := d.pages[targetURL]
	if p == nil {
		orig, _ := ExtractOrigin(targetURL)
		if u, err := url.Parse(targetURL); err == nil {
			p = &MockPage{
				URL:    targetURL,
				Origin: orig,
				Title:  u.Host,
				Status: 200,
			}
		} else {
			p = &MockPage{URL: targetURL, Origin: orig, Status: 200}
		}
	}

	t.currentURL = p.URL
	t.origin = p.Origin
	t.title = p.Title
	t.page = p
	t.frameOrigin = p.FrameOrigin
	t.opaqueOrigin = p.OpaqueOrigin
	t.nodes = make([]RawDOMNode, len(p.Nodes))
	copy(t.nodes, p.Nodes)
	t.values = make(map[uint64]string)
	t.tainted = make(map[uint64]bool)
	for _, n := range t.nodes {
		if n.Value != "" {
			t.values[n.BackendNodeID] = n.Value
		}
		if n.Tainted {
			t.tainted[n.BackendNodeID] = true
		}
	}
	t.scrollX = 0
	t.scrollY = 0
	nav := CommittedNav{
		URL:           p.URL,
		Origin:        p.Origin,
		Title:         p.Title,
		Status:        p.Status,
		ChallengeHint: p.ChallengeHint,
		HTMLSample:    p.HTMLSample,
	}
	d.mu.Unlock()

	d.EmitEvent(EngineEvent{
		Kind:   "navigation",
		TabID:  tab.ID,
		URL:    nav.URL,
		Origin: nav.Origin,
		Title:  nav.Title,
		Status: nav.Status,
	})
	return nav, nil
}

func (d *MockEngineDriver) CommittedState(_ context.Context, tab TabHandle) (FrameOriginState, error) {
	if d.closed.Load() || d.crashed.Load() {
		return FrameOriginState{}, ErrEngineUnavailable
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	t, ok := d.tabs[tab.ID]
	if !ok {
		return FrameOriginState{}, ErrTabNotFound
	}
	target := t.frameOrigin
	if target == "" {
		target = t.origin
	}
	return FrameOriginState{
		TopURL:            t.currentURL,
		TopOrigin:         t.origin,
		TargetFrameOrigin: target,
		Title:             t.title,
		Opaque:            t.opaqueOrigin,
	}, nil
}

func (d *MockEngineDriver) CaptureDOMAndAX(_ context.Context, tab TabHandle, _ SnapshotOpts) (RawDOMSnapshot, error) {
	if d.closed.Load() || d.crashed.Load() {
		return RawDOMSnapshot{}, ErrEngineUnavailable
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	t, ok := d.tabs[tab.ID]
	if !ok {
		return RawDOMSnapshot{}, ErrTabNotFound
	}
	nodes := make([]RawDOMNode, len(t.nodes))
	for i, n := range t.nodes {
		cp := n
		cp.Tainted = t.tainted[n.BackendNodeID] || n.Tainted
		if cp.Tainted || strings.EqualFold(cp.InputType, "password") {
			cp.Value = redactedVaultValue
		} else if v, exists := t.values[n.BackendNodeID]; exists {
			cp.Value = v
		}
		nodes[i] = cp
	}
	snap := RawDOMSnapshot{
		URL:            t.currentURL,
		Origin:         t.origin,
		Title:          t.title,
		Nodes:          nodes,
		ScrollX:        t.scrollX,
		ScrollY:        t.scrollY,
		MaxScrollY:     t.maxScrollY,
		ViewportWidth:  t.width,
		ViewportHeight: t.height,
	}
	if t.page != nil {
		snap.TextContent = t.page.TextContent
		snap.HasTurnstile = t.page.HasTurnstile
		snap.HasRecaptcha = t.page.HasRecaptcha
		snap.HasHcaptcha = t.page.HasHcaptcha
		snap.HasArkose = t.page.HasArkose
		snap.HasAWSWAF = t.page.HasAWSWAF
		snap.HasWebAuthn = t.page.HasWebAuthn
		snap.ChallengeHint = t.page.ChallengeHint
	}
	return snap, nil
}

func (d *MockEngineDriver) DispatchInput(_ context.Context, tab TabHandle, ev TrustedInputEvent) error {
	if d.closed.Load() || d.crashed.Load() {
		return ErrEngineUnavailable
	}
	d.mu.Lock()
	t, ok := d.tabs[tab.ID]
	if !ok {
		d.mu.Unlock()
		return ErrTabNotFound
	}

	var onSubmit func(string, map[uint64]string)
	var submittedVals map[uint64]string
	submittedURL := t.currentURL

	switch ev.Kind {
	case "clear":
		if ev.NodeID != 0 {
			t.values[ev.NodeID] = ""
		}
	case "type":
		if ev.NodeID != 0 {
			t.values[ev.NodeID] += ev.Text
		}
	case "wheel":
		t.scrollX += ev.DeltaX
		t.scrollY += ev.DeltaY
		if t.scrollX < 0 {
			t.scrollX = 0
		}
		if t.scrollY < 0 {
			t.scrollY = 0
		}
		if t.scrollY > t.maxScrollY {
			t.scrollY = t.maxScrollY
		}
	case "click":
		if ev.NodeID != 0 {
			for _, n := range t.nodes {
				if n.BackendNodeID == ev.NodeID && (n.Tag == "button" || n.InputType == "submit") {
					submittedVals = make(map[uint64]string, len(t.values))
					for k, v := range t.values {
						submittedVals[k] = v
					}
					d.submits = append(d.submits, MockSubmitRecord{
						TabID:  tab.ID,
						URL:    t.currentURL,
						Values: submittedVals,
					})
					if t.page != nil {
						onSubmit = t.page.OnSubmit
					}
					break
				}
			}
		}
	case "key":
		if ev.Key == "Enter" {
			submittedVals = make(map[uint64]string, len(t.values))
			for k, v := range t.values {
				submittedVals[k] = v
			}
			d.submits = append(d.submits, MockSubmitRecord{
				TabID:  tab.ID,
				URL:    t.currentURL,
				Values: submittedVals,
			})
			if t.page != nil {
				onSubmit = t.page.OnSubmit
			}
		}
	}
	d.mu.Unlock()

	if onSubmit != nil && submittedVals != nil {
		onSubmit(tab.ID, submittedVals)
		_ = submittedURL
	}
	return nil
}

func (d *MockEngineDriver) FillSecretField(_ context.Context, tab TabHandle, backendNodeID uint64, secret string, submit bool) error {
	if d.closed.Load() || d.crashed.Load() {
		return ErrEngineUnavailable
	}
	d.mu.Lock()
	t, ok := d.tabs[tab.ID]
	if !ok {
		d.mu.Unlock()
		return ErrTabNotFound
	}
	t.values[backendNodeID] = secret
	t.tainted[backendNodeID] = true
	for i := range t.nodes {
		if t.nodes[i].BackendNodeID == backendNodeID {
			t.nodes[i].Tainted = true
		}
	}
	var onSubmit func(string, map[uint64]string)
	var vals map[uint64]string
	if submit {
		vals = make(map[uint64]string, len(t.values))
		for k, v := range t.values {
			vals[k] = v
		}
		d.submits = append(d.submits, MockSubmitRecord{
			TabID:  tab.ID,
			URL:    t.currentURL,
			Values: vals,
		})
		if t.page != nil {
			onSubmit = t.page.OnSubmit
		}
	}
	d.mu.Unlock()

	if onSubmit != nil && vals != nil {
		onSubmit(tab.ID, vals)
	}
	return nil
}

func (d *MockEngineDriver) EvalJS(_ context.Context, tab TabHandle, expr string, isolatedWorld bool) (EvalOutcome, error) {
	if d.closed.Load() || d.crashed.Load() {
		return EvalOutcome{}, ErrEngineUnavailable
	}
	d.mu.RLock()
	t, ok := d.tabs[tab.ID]
	if !ok {
		d.mu.RUnlock()
		return EvalOutcome{}, ErrTabNotFound
	}
	page := t.page
	// Clone values for default eval handling.
	vals := make(map[uint64]string, len(t.values))
	for k, v := range t.values {
		if isolatedWorld && t.tainted[k] {
			vals[k] = redactedVaultValue
		} else {
			vals[k] = v
		}
	}
	title := t.title
	d.mu.RUnlock()

	if page != nil && page.OnEval != nil {
		return page.OnEval(tab.ID, expr, isolatedWorld), nil
	}
	if strings.TrimSpace(expr) == "document.title" {
		return EvalOutcome{Value: title, Type: "string", IsolatedWorld: isolatedWorld}, nil
	}
	if strings.Contains(expr, "values") {
		return EvalOutcome{Value: vals, Type: "object", IsolatedWorld: isolatedWorld}, nil
	}
	return EvalOutcome{Value: expr, Type: "string", IsolatedWorld: isolatedWorld}, nil
}

func (d *MockEngineDriver) ReadFrame(_ context.Context, tab TabHandle) (FrameBufferView, error) {
	if d.closed.Load() || d.crashed.Load() {
		return FrameBufferView{}, ErrEngineUnavailable
	}
	d.mu.Lock()
	t, ok := d.tabs[tab.ID]
	if !ok {
		d.mu.Unlock()
		return FrameBufferView{}, ErrTabNotFound
	}
	t.seq++
	seq := t.seq
	w, h := t.width, t.height
	var sensRects []Rect
	for _, n := range t.nodes {
		if (t.tainted[n.BackendNodeID] || n.Tainted || strings.EqualFold(n.InputType, "password")) &&
			n.Rect.Width > 0 && n.Rect.Height > 0 {
			sensRects = append(sensRects, n.Rect)
		}
	}
	d.mu.Unlock()

	// Paint a bright green/white synthetic frame so masking tests can verify pixels
	// inside sensitive rects are overwritten with #111318 / #e05d5d!
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{R: 0xfa, G: 0xfa, B: 0xfa, A: 0xff}), image.Point{}, draw.Src)
	for _, r := range sensRects {
		box := image.Rect(int(r.X), int(r.Y), int(r.X+r.Width), int(r.Y+r.Height)).Intersect(img.Bounds())
		draw.Draw(img, box, image.NewUniform(color.RGBA{R: 0x00, G: 0xff, B: 0x00, A: 0xff}), image.Point{}, draw.Src)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return FrameBufferView{}, err
	}
	return FrameBufferView{
		PNG:            buf.Bytes(),
		Width:          w,
		Height:         h,
		DPR:            1,
		Seq:            seq,
		SensitiveRects: sensRects,
	}, nil
}

func (d *MockEngineDriver) SetNativeWindowVisible(_ context.Context, tab TabHandle, visible bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	t, ok := d.tabs[tab.ID]
	if !ok {
		return ErrTabNotFound
	}
	t.nativeOpen = visible
	return nil
}

func (d *MockEngineDriver) ConfigureNetwork(_ context.Context, tab TabHandle, rules NetworkPolicy) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	t, ok := d.tabs[tab.ID]
	if !ok {
		return ErrTabNotFound
	}
	t.policy = rules
	return nil
}

func (d *MockEngineDriver) Close() error {
	if d.closed.CompareAndSwap(false, true) {
		close(d.events)
	}
	return nil
}

// SimulateOutboundRequest fires an outbound network event through the mock driver's
// exfiltration check hook if configured.
func (d *MockEngineDriver) SimulateOutboundRequest(tabID, reqID, method, rawURL, body string, headers map[string]string) (blocked bool, reason string) {
	if d.OnRequest != nil {
		blocked, reason = d.OnRequest(tabID, rawURL, method, body, headers)
	}
	d.EmitEvent(EngineEvent{
		Kind:        "network_request",
		TabID:       tabID,
		RequestID:   reqID,
		Method:      method,
		URL:         rawURL,
		Headers:     headers,
		Body:        body,
		Blocked:     blocked,
		BlockReason: reason,
	})
	return blocked, reason
}
