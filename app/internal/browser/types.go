package browser

import (
	"errors"
	"time"

	"apex/app/internal/vault"
)

// TabState describes the current lifecycle/interaction state of a browser tab.
type TabState string

const (
	StateActive        TabState = "active"
	StateAwaitingHuman TabState = "awaiting_human"
	StateCrashed       TabState = "crashed"
	StateClosed        TabState = "closed"
)

// InputMode controls whether pointer/key input comes from agents or the human operator.
type InputMode string

const (
	InputModeAgent InputMode = "agent"
	InputModeHuman InputMode = "human"
)

// NavAction specifies a navigation action.
type NavAction string

const (
	NavGoto    NavAction = "goto"
	NavBack    NavAction = "back"
	NavForward NavAction = "forward"
	NavReload  NavAction = "reload"
)

// WaitUntil specifies when a navigation should resolve.
type WaitUntil string

const (
	WaitCommit           WaitUntil = "commit"
	WaitDOMContentLoaded WaitUntil = "domcontentloaded"
	WaitNetworkIdle      WaitUntil = "networkidle"
)

// Common sentinel errors returned by browser operations.
var (
	ErrTabNotFound       = errors.New("browser: tab not found")
	ErrStaleSnapshot     = errors.New("browser: stale snapshot epoch; call browser_snapshot again")
	ErrRefNotFound       = errors.New("browser: element ref not found in snapshot")
	ErrBlockedURL        = errors.New("browser: URL blocked by security policy")
	ErrHumanRequired     = errors.New("browser: human verification required")
	ErrOriginMismatch    = errors.New("browser: target frame origin does not match top-level origin")
	ErrInsecureOrigin    = errors.New("browser: autofill requires HTTPS or loopback HTTP origin")
	ErrNoVault           = errors.New("browser: vault store is not configured")
	ErrEngineUnavailable = errors.New("browser: browser engine is unavailable")
	ErrExfilBlocked      = errors.New("browser: outbound request blocked by secret exfiltration tripwire")
)

// Rect is a layout bounding box in logical CSS pixels.
type Rect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// DOMRef represents a single indexed element ref (@e1..@eN) returned in snapshots.
type DOMRef struct {
	Ref             string `json:"ref"`
	Role            string `json:"role,omitempty"`
	Tag             string `json:"tag"`
	Name            string `json:"name,omitempty"`
	Label           string `json:"label,omitempty"`
	InputType       string `json:"inputType,omitempty"`
	Autocomplete    string `json:"autocomplete,omitempty"`
	Placeholder     string `json:"placeholder,omitempty"`
	Value           string `json:"value,omitempty"`
	Disabled        bool   `json:"disabled,omitempty"`
	Checked         bool   `json:"checked,omitempty"`
	Focused         bool   `json:"focused,omitempty"`
	Tainted         bool   `json:"tainted,omitempty"`
	FrameOrigin     string `json:"frameOrigin,omitempty"`
	Rect            Rect   `json:"rect"`
	BackendNodeID   uint64 `json:"-"`
	FormBackendID   uint64 `json:"-"`
	CrossOriginOnly bool   `json:"-"`
}

// TabInfo is the public metadata view of an open browser tab.
type TabInfo struct {
	TabID            string                   `json:"tabId"`
	Title            string                   `json:"title"`
	CommittedURL     string                   `json:"committedUrl"`
	Origin           string                   `json:"origin"`
	Profile          string                   `json:"profile"`
	State            TabState                 `json:"state"`
	InputMode        InputMode                `json:"inputMode"`
	SnapshotEpoch    uint64                   `json:"snapshotEpoch"`
	Width            int                      `json:"width"`
	Height           int                      `json:"height"`
	Engine           string                   `json:"engine"`
	HumanReason      string                   `json:"humanReason,omitempty"`
	VaultMatches     *vault.DomainMatchResult `json:"vaultMatches,omitempty"`
	HasTaintedFields bool                     `json:"hasTaintedFields,omitempty"`
	NativeWindowOpen bool                     `json:"nativeWindowOpen,omitempty"`
	Error            string                   `json:"error,omitempty"`
	CreatedAt        time.Time                `json:"createdAt"`
	UpdatedAt        time.Time                `json:"updatedAt"`
}

// EngineStatus describes discovered browser engines and current runtime state.
type EngineStatus struct {
	ConfiguredEngine string   `json:"configuredEngine"`
	ActiveEngine     string   `json:"activeEngine"`
	AvailableEngines []string `json:"availableEngines"`
	ServoBinary      string   `json:"servoBinary,omitempty"`
	GeckoBinary      string   `json:"geckoBinary,omitempty"`
	WorkerRunning    bool     `json:"workerRunning"`
	OpenTabs         int      `json:"openTabs"`
	LastError        string   `json:"lastError,omitempty"`
}

// TabOptions configures driver tab creation.
type TabOptions struct {
	TabID   string `json:"tabId"`
	Profile string `json:"profile,omitempty"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
}

// TabHandle identifies a driver-level tab handle.
type TabHandle struct {
	ID      string `json:"id"`
	Context string `json:"context,omitempty"`
}

// CommittedNav is the engine-authoritative result of a navigation.
type CommittedNav struct {
	URL            string `json:"url"`
	Origin         string `json:"origin"`
	Title          string `json:"title"`
	Status         int    `json:"status"`
	ChallengeHint  string `json:"challengeHint,omitempty"`
	HTMLSample     string `json:"htmlSample,omitempty"`
	ResponseHeader string `json:"responseHeader,omitempty"`
}

// FrameOriginState carries the engine-authoritative top-frame and target-frame origins.
// These values MUST come from the engine (never spoofable page JS).
type FrameOriginState struct {
	TopURL            string `json:"topUrl"`
	TopOrigin         string `json:"topOrigin"`
	TargetFrameOrigin string `json:"targetFrameOrigin"`
	Title             string `json:"title"`
	Opaque            bool   `json:"opaque"`
}

// SnapshotOpts configures driver DOM/AX capture.
type SnapshotOpts struct {
	Mode      string `json:"mode,omitempty"`
	ScopeNode uint64 `json:"scopeNode,omitempty"`
	MaxNodes  int    `json:"maxNodes,omitempty"`
}

// RawDOMNode is a raw DOM + accessibility node returned by an EngineDriver.
type RawDOMNode struct {
	BackendNodeID uint64 `json:"backendNodeId"`
	FormBackendID uint64 `json:"formBackendId,omitempty"`
	Role          string `json:"role,omitempty"`
	Tag           string `json:"tag"`
	Name          string `json:"name,omitempty"`
	Label         string `json:"label,omitempty"`
	Text          string `json:"text,omitempty"`
	InputType     string `json:"inputType,omitempty"`
	Autocomplete  string `json:"autocomplete,omitempty"`
	Placeholder   string `json:"placeholder,omitempty"`
	Value         string `json:"value,omitempty"`
	Href          string `json:"href,omitempty"`
	Interactive   bool   `json:"interactive,omitempty"`
	Disabled      bool   `json:"disabled,omitempty"`
	Checked       bool   `json:"checked,omitempty"`
	Focused       bool   `json:"focused,omitempty"`
	Visible       bool   `json:"visible"`
	Tainted       bool   `json:"tainted,omitempty"`
	FrameOrigin   string `json:"frameOrigin,omitempty"`
	Rect          Rect   `json:"rect"`
}

// RawDOMSnapshot is the raw snapshot payload returned by an EngineDriver.
type RawDOMSnapshot struct {
	URL            string       `json:"url"`
	Origin         string       `json:"origin"`
	Title          string       `json:"title"`
	Nodes          []RawDOMNode `json:"nodes"`
	TextContent    string       `json:"textContent,omitempty"`
	ChallengeHint  string       `json:"challengeHint,omitempty"`
	HasTurnstile   bool         `json:"hasTurnstile,omitempty"`
	HasRecaptcha   bool         `json:"hasRecaptcha,omitempty"`
	HasHcaptcha    bool         `json:"hasHcaptcha,omitempty"`
	HasArkose      bool         `json:"hasArkose,omitempty"`
	HasAWSWAF      bool         `json:"hasAwsWaf,omitempty"`
	HasWebAuthn    bool         `json:"hasWebAuthn,omitempty"`
	ScrollX        float64      `json:"scrollX,omitempty"`
	ScrollY        float64      `json:"scrollY,omitempty"`
	MaxScrollY     float64      `json:"maxScrollY,omitempty"`
	ViewportWidth  int          `json:"viewportWidth,omitempty"`
	ViewportHeight int          `json:"viewportHeight,omitempty"`
}

// SnapshotOptions configures Manager.Snapshot.
type SnapshotOptions struct {
	TabID    string `json:"tabId"`
	Mode     string `json:"mode,omitempty"`     // "interactive" | "full" | "text"
	ScopeRef string `json:"scopeRef,omitempty"` // optional @eN scoping root
	MaxNodes int    `json:"maxNodes,omitempty"` // default 400
}

// SnapshotResult is returned by Manager.Snapshot and browser_snapshot.
type SnapshotResult struct {
	TabID         string   `json:"tabId"`
	CommittedURL  string   `json:"committedUrl"`
	Origin        string   `json:"origin"`
	Title         string   `json:"title"`
	SnapshotEpoch uint64   `json:"snapshotEpoch"`
	Refs          []DOMRef `json:"refs"`
	TreeText      string   `json:"treeText"`
	HumanRequired bool     `json:"humanRequired,omitempty"`
	HumanReason   string   `json:"humanReason,omitempty"`
}

// TrustedInputEvent represents a native trusted input event dispatched through the engine.
type TrustedInputEvent struct {
	Kind       string   `json:"kind"` // "click" | "move" | "down" | "up" | "type" | "key" | "wheel" | "focus" | "clear"
	X          float64  `json:"x,omitempty"`
	Y          float64  `json:"y,omitempty"`
	Button     string   `json:"button,omitempty"` // "left" | "right" | "middle"
	ClickCount int      `json:"clickCount,omitempty"`
	Modifiers  []string `json:"modifiers,omitempty"`
	Text       string   `json:"text,omitempty"`
	Key        string   `json:"key,omitempty"`
	DeltaX     float64  `json:"deltaX,omitempty"`
	DeltaY     float64  `json:"deltaY,omitempty"`
	NodeID     uint64   `json:"nodeId,omitempty"`
}

// EvalOutcome is the result of evaluating JavaScript in an isolated or page world.
type EvalOutcome struct {
	Value         any    `json:"value,omitempty"`
	Type          string `json:"type,omitempty"`
	Exception     string `json:"exception,omitempty"`
	IsolatedWorld bool   `json:"isolatedWorld"`
	ScrubbedCount int    `json:"scrubbedCount,omitempty"`
}

// FrameBufferView holds a rendered PNG frame plus layout rects for sensitive fields.
type FrameBufferView struct {
	PNG            []byte  `json:"-"`
	Width          int     `json:"width"`
	Height         int     `json:"height"`
	DPR            float64 `json:"dpr"`
	Seq            uint64  `json:"seq"`
	SensitiveRects []Rect  `json:"sensitiveRects,omitempty"`
}

// NetworkPolicy configures per-tab request interception, extra headers, and block patterns.
type NetworkPolicy struct {
	ExtraHeaders   map[string]string `json:"extraHeaders,omitempty"`
	BlockPatterns  []string          `json:"blockPatterns,omitempty"`
	EnforceTripwire bool             `json:"enforceTripwire,omitempty"`
}

// ConsoleEntry is a scrubbed console log or uncaught JS exception entry.
type ConsoleEntry struct {
	Seq       uint64    `json:"seq"`
	Level     string    `json:"level"`
	Text      string    `json:"text"`
	SourceURL string    `json:"sourceUrl,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// NetworkEntry is a sanitized network request/response ring entry.
type NetworkEntry struct {
	RequestID       string            `json:"requestId"`
	Method          string            `json:"method"`
	URL             string            `json:"url"`
	Host            string            `json:"host,omitempty"`
	Status          int               `json:"status,omitempty"`
	ContentType     string            `json:"contentType,omitempty"`
	RequestHeaders  map[string]string `json:"requestHeaders,omitempty"`
	ResponseHeaders map[string]string `json:"responseHeaders,omitempty"`
	RequestBody     string            `json:"requestBody,omitempty"`
	ResponseBody    string            `json:"responseBody,omitempty"`
	Blocked         bool              `json:"blocked,omitempty"`
	BlockReason     string            `json:"blockReason,omitempty"`
	Timestamp       time.Time         `json:"timestamp"`
}

// OpenTabOptions configures Manager.Open.
type OpenTabOptions struct {
	URL      string `json:"url,omitempty"`
	Profile  string `json:"profile,omitempty"` // "ephemeral" | "workspace"
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	OpenPane *bool  `json:"openPane,omitempty"`
}

// NavigateOptions configures Manager.Navigate.
type NavigateOptions struct {
	TabID     string    `json:"tabId"`
	Action    NavAction `json:"action"`
	URL       string    `json:"url,omitempty"`
	WaitUntil WaitUntil `json:"waitUntil,omitempty"`
}

// NavigateResult is returned by Manager.Navigate and browser_navigate.
type NavigateResult struct {
	TabID          string                   `json:"tabId"`
	Status         string                   `json:"status"` // "ok" | "human_required"
	HTTPStatus     int                      `json:"httpStatus,omitempty"`
	CommittedURL   string                   `json:"committedUrl"`
	Origin         string                   `json:"origin"`
	Title          string                   `json:"title"`
	SnapshotEpoch  uint64                   `json:"snapshotEpoch"`
	VaultMatches   *vault.DomainMatchResult `json:"vaultMatches,omitempty"`
	HumanChallenge string                   `json:"humanChallenge,omitempty"`
}

// ClickOptions configures Manager.Click.
type ClickOptions struct {
	TabID         string   `json:"tabId"`
	Ref           string   `json:"ref"`
	SnapshotEpoch uint64   `json:"snapshotEpoch"`
	Button        string   `json:"button,omitempty"`
	ClickCount    int      `json:"clickCount,omitempty"`
	Modifiers     []string `json:"modifiers,omitempty"`
}

// TypeOptions configures Manager.Type.
type TypeOptions struct {
	TabID         string `json:"tabId"`
	Ref           string `json:"ref"`
	SnapshotEpoch uint64 `json:"snapshotEpoch"`
	Text          string `json:"text"`
	ClearFirst    *bool  `json:"clearFirst,omitempty"`
	Submit        bool   `json:"submit,omitempty"`
}

// ScrollOptions configures Manager.Scroll.
type ScrollOptions struct {
	TabID     string `json:"tabId"`
	Direction string `json:"direction,omitempty"` // "down" | "up" | "left" | "right"
	AmountPx  int    `json:"amountPx,omitempty"`
	Ref       string `json:"ref,omitempty"`
}

// ScrollResult is returned by Manager.Scroll.
type ScrollResult struct {
	TabID      string  `json:"tabId"`
	ScrollX    float64 `json:"scrollX"`
	ScrollY    float64 `json:"scrollY"`
	MaxScrollY float64 `json:"maxScrollY"`
}

// ScreenshotOptions configures Manager.Screenshot.
type ScreenshotOptions struct {
	TabID       string `json:"tabId"`
	Ref         string `json:"ref,omitempty"`
	FullPage    bool   `json:"fullPage,omitempty"`
	MaskSecrets bool   `json:"maskSecrets,omitempty"`
	ForAgent    bool   `json:"forAgent,omitempty"` // When true, masking is ALWAYS enforced.
}

// ScreenshotResult is returned by Manager.Screenshot.
type ScreenshotResult struct {
	TabID       string `json:"tabId"`
	MIMEType    string `json:"mimeType"`
	PNG         []byte `json:"-"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	MaskedRects int    `json:"maskedRects"`
}

// ConsoleOptions configures Manager.Console.
type ConsoleOptions struct {
	TabID    string `json:"tabId"`
	Level    string `json:"level,omitempty"` // "all" | "warn" | "error"
	SinceSeq uint64 `json:"sinceSeq,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Clear    bool   `json:"clear,omitempty"`
}

// NetworkOptions configures Manager.Network.
type NetworkOptions struct {
	TabID     string            `json:"tabId"`
	Action    string            `json:"action"` // "list" | "detail" | "set_headers" | "block_patterns"
	RequestID string            `json:"requestId,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Patterns  []string          `json:"patterns,omitempty"`
	Limit     int               `json:"limit,omitempty"`
}

// NetworkResult is returned by Manager.Network.
type NetworkResult struct {
	TabID         string         `json:"tabId"`
	Action        string         `json:"action"`
	Entries       []NetworkEntry `json:"entries,omitempty"`
	Detail        *NetworkEntry  `json:"detail,omitempty"`
	BlockPatterns []string       `json:"blockPatterns,omitempty"`
	HeaderCount   int            `json:"headerCount,omitempty"`
}

// FillLoginOptions configures blind origin-verified Vault login autofill.
// Intentionally has NO URL field — origin comes solely from the engine.
type FillLoginOptions struct {
	TabID         string `json:"tabId"`
	UsernameRef   string `json:"usernameRef,omitempty"`
	PasswordRef   string `json:"passwordRef"`
	SnapshotEpoch uint64 `json:"snapshotEpoch"`
	Credential    string `json:"credential,omitempty"`
	SubmitRef     string `json:"submitRef,omitempty"`
}

// FillLoginResult NEVER contains the password.
type FillLoginResult struct {
	Filled        bool   `json:"filled"`
	CredentialID  string `json:"credentialId"`
	MatchedDomain string `json:"matchedDomain"`
	Submitted     bool   `json:"submitted"`
}

// FillAuthCodeOptions configures blind origin-verified Vault TOTP autofill.
// Intentionally has NO URL field — origin comes solely from the engine.
type FillAuthCodeOptions struct {
	TabID               string `json:"tabId"`
	CodeRef             string `json:"codeRef"`
	SnapshotEpoch       uint64 `json:"snapshotEpoch"`
	Credential          string `json:"credential,omitempty"`
	MinRemainingSeconds int    `json:"minRemainingSeconds,omitempty"`
	SubmitRef           string `json:"submitRef,omitempty"`
}

// FillAuthCodeResult NEVER contains the TOTP seed or generated code.
type FillAuthCodeResult struct {
	Filled           bool   `json:"filled"`
	CredentialID     string `json:"credentialId"`
	ExpiresInSeconds int    `json:"expiresInSeconds"`
	Submitted        bool   `json:"submitted"`
}

// StreamEndpointInfo describes the authenticated loopback WebSocket stream for a tab.
type StreamEndpointInfo struct {
	URL   string `json:"url"`
	Token string `json:"token"`
	TabID string `json:"tabId"`
}

// EngineEvent is an asynchronous event emitted by an EngineDriver.
type EngineEvent struct {
	Kind          string            `json:"kind"` // "navigation" | "console" | "network_request" | "network_response" | "human_challenge" | "frame" | "crash"
	TabID         string            `json:"tabId"`
	URL           string            `json:"url,omitempty"`
	Title         string            `json:"title,omitempty"`
	Origin        string            `json:"origin,omitempty"`
	Level         string            `json:"level,omitempty"`
	Text          string            `json:"text,omitempty"`
	RequestID     string            `json:"requestId,omitempty"`
	Method        string            `json:"method,omitempty"`
	Status        int               `json:"status,omitempty"`
	ContentType   string            `json:"contentType,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
	Body          string            `json:"body,omitempty"`
	Reason        string            `json:"reason,omitempty"`
	Blocked       bool              `json:"blocked,omitempty"`
	BlockReason   string            `json:"blockReason,omitempty"`
	Timestamp     time.Time         `json:"timestamp"`
}

// BrowserEvent is emitted by Manager to observers (e.g., Wails shell bridge).
type BrowserEvent struct {
	Type          string              `json:"type"` // "changed" | "open" | "human_required"
	Tabs          []TabInfo           `json:"tabs,omitempty"`
	Open          *OpenPaneEvent      `json:"open,omitempty"`
	HumanRequired *HumanRequiredEvent `json:"humanRequired,omitempty"`
}

// OpenPaneEvent asks the UI shell to open or focus a BrowserPane for a tab.
type OpenPaneEvent struct {
	TabID string `json:"tabId"`
	URL   string `json:"url"`
	Title string `json:"title"`
}

// HumanRequiredEvent notifies the UI shell that a tab hit a CAPTCHA/SSO/WebAuthn gate.
type HumanRequiredEvent struct {
	TabID  string `json:"tabId"`
	URL    string `json:"url"`
	Reason string `json:"reason"`
}
