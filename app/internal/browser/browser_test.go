package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"apex/app/internal/vault"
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
	t.Logf("discovered: chromium=%q gecko=%q avail=%v", disc.ChromiumBinary, disc.GeckoBinary, disc.Available)
	if disc.ChromiumBinary != "" && (len(disc.Available) == 0 || disc.Available[0] != "chromium") {
		t.Errorf("expected chromium to be first in Available when discovered, got %v", disc.Available)
	}
}

func TestDiscoverEnginesCustomBinaryClassification(t *testing.T) {
	tmp := t.TempDir()
	writeExec := func(name string) string {
		p := tmp + "/" + name
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatalf("create exec %s: %v", name, err)
		}
		return p
	}
	ffPath := writeExec("firefox-custom")
	d1 := DiscoverEngines("", ffPath)
	if d1.GeckoBinary != ffPath {
		t.Errorf("expected firefox-custom to classify as GeckoBinary, got %+v", d1)
	}
	chPath := writeExec("my-custom-browser")
	d2 := DiscoverEngines("", chPath)
	if d2.ChromiumBinary != chPath {
		t.Errorf("expected my-custom-browser to classify as ChromiumBinary, got %+v", d2)
	}
}

func TestDiscoverEnginesWindowsPaths(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-specific discovery paths")
	}
	tmp := t.TempDir()
	localAppData := filepath.Join(tmp, "LocalAppData")
	progFiles := filepath.Join(tmp, "ProgramFiles")
	progFiles86 := filepath.Join(tmp, "ProgramFilesX86")

	t.Setenv("APEXCODE_CHROMIUM_BIN", "")
	t.Setenv("APEXCODE_GECKO_BIN", "")
	t.Setenv("LOCALAPPDATA", localAppData)
	t.Setenv("LocalAppData", localAppData)
	t.Setenv("ProgramFiles", progFiles)
	t.Setenv("ProgramFiles(x86)", progFiles86)
	t.Setenv("PATH", "")

	// 1) Playwright cache under %LOCALAPPDATA%\ms-playwright\chromium-* takes precedence over standard installs.
	pwChrome := filepath.Join(localAppData, "ms-playwright", "chromium-1200", "chrome-win", "chrome.exe")
	stdChrome := filepath.Join(progFiles, "Google", "Chrome", "Application", "chrome.exe")
	stdFirefox := filepath.Join(progFiles, "Mozilla Firefox", "firefox.exe")
	for _, p := range []string{pwChrome, stdChrome, stdFirefox} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("fake"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	d1 := DiscoverEngines("", "")
	if d1.ChromiumBinary != pwChrome {
		t.Fatalf("expected Playwright chrome %q, got %q", pwChrome, d1.ChromiumBinary)
	}
	if d1.GeckoBinary != stdFirefox {
		t.Fatalf("expected standard Firefox %q, got %q", stdFirefox, d1.GeckoBinary)
	}

	// 2) Removing Playwright falls back to standard Chrome path.
	if err := os.Remove(pwChrome); err != nil {
		t.Fatal(err)
	}
	d2 := DiscoverEngines("", "")
	if d2.ChromiumBinary != stdChrome {
		t.Fatalf("expected standard Chrome %q, got %q", stdChrome, d2.ChromiumBinary)
	}
}

func TestManagerLegacyServoMapsToAuto(t *testing.T) {
	mgr := NewManager(ManagerConfig{Engine: "servo"})
	defer mgr.Close()
	if st := mgr.Status(); st.ConfiguredEngine != "auto" {
		t.Fatalf("expected legacy 'servo' to map to 'auto', got %q", st.ConfiguredEngine)
	}
	if err := mgr.Configure("servo", ""); err != nil {
		t.Fatalf("Configure('servo'): %v", err)
	}
	if st := mgr.Status(); st.ConfiguredEngine != "auto" {
		t.Fatalf("expected Configure('servo') to map to 'auto', got %q", st.ConfiguredEngine)
	}
	if err := mgr.Configure("chromium", ""); err != nil {
		t.Fatalf("Configure('chromium'): %v", err)
	}
	if st := mgr.Status(); st.ConfiguredEngine != "chromium" {
		t.Fatalf("expected Configure('chromium'), got %q", st.ConfiguredEngine)
	}
	if err := mgr.Configure("bogus-engine", ""); !errors.Is(err, ErrEngineUnavailable) {
		t.Fatalf("expected ErrEngineUnavailable for bogus engine, got %v", err)
	}
}

func TestManagerNavigatedLiveSyncAndClosedEvent(t *testing.T) {
	st := newTestVault(t)
	_, err := st.Upsert(vault.CredentialInput{
		Name:     "GitHub",
		Kind:     vault.KindPassword,
		Domains:  []string{"github.com"},
		Username: "octocat",
		Password: "OctoPassword!2026",
	})
	if err != nil {
		t.Fatal(err)
	}

	mock := NewMockEngineDriver()
	mock.RegisterPage(MockPage{
		URL:   "https://example.com/",
		Title: "Example",
	})

	changedCh := make(chan TabInfo, 16)
	mgr := NewManager(ManagerConfig{
		Driver: mock,
		Vault:  st,
		OnEvent: func(ev BrowserEvent) {
			if ev.Type == "changed" && len(ev.Tabs) > 0 {
				select {
				case changedCh <- ev.Tabs[0]:
				default:
				}
			}
		},
	})
	defer mgr.Close()

	ctx := context.Background()
	tab, err := mgr.Open(ctx, OpenTabOptions{URL: "https://example.com/"})
	if err != nil {
		t.Fatal(err)
	}
	initialEpoch := tab.SnapshotEpoch

	// Simulate user manually navigating inside the real Chromium window!
	mock.EmitEvent(EngineEvent{
		Kind:   "navigated",
		TabID:  tab.TabID,
		URL:    "https://github.com/login",
		Origin: "https://github.com",
		Title:  "Sign in to GitHub",
	})

	deadline := time.After(2 * time.Second)
	synced := false
	for !synced {
		select {
		case ti := <-changedCh:
			if ti.CommittedURL == "https://github.com/login" && ti.Title == "Sign in to GitHub" && ti.Origin == "https://github.com" {
				if ti.SnapshotEpoch <= initialEpoch {
					t.Fatalf("expected snapshotEpoch bump on navigated event (%d <= %d)", ti.SnapshotEpoch, initialEpoch)
				}
				if ti.VaultMatches == nil || len(ti.VaultMatches.Passwords) != 1 {
					t.Fatalf("expected VaultMatches to refresh for github.com, got %+v", ti.VaultMatches)
				}
				synced = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for navigated event sync")
		}
	}

	// Simulate user closing tab directly in Chromium.
	mock.EmitEvent(EngineEvent{Kind: "closed", TabID: tab.TabID})
	deadline2 := time.After(2 * time.Second)
	closed := false
	for !closed {
		select {
		case ti := <-changedCh:
			if ti.State == StateClosed {
				closed = true
			}
		case <-deadline2:
			t.Fatal("timed out waiting for closed event sync")
		}
	}
}

func TestScreenshotDataBase64Populated(t *testing.T) {
	mock := NewMockEngineDriver()
	mock.RegisterPage(MockPage{URL: "http://127.0.0.1:9001/"})
	mgr := NewManager(ManagerConfig{Driver: mock})
	defer mgr.Close()

	ctx := context.Background()
	tab, err := mgr.Open(ctx, OpenTabOptions{URL: "http://127.0.0.1:9001/"})
	if err != nil {
		t.Fatal(err)
	}
	shot, err := mgr.Screenshot(ctx, ScreenshotOptions{TabID: tab.TabID, ForAgent: true})
	if err != nil {
		t.Fatal(err)
	}
	if shot.DataBase64 == "" {
		t.Fatalf("expected DataBase64 to be populated")
	}
	decoded, err := base64.StdEncoding.DecodeString(shot.DataBase64)
	if err != nil || !bytes.Equal(decoded, shot.PNG) {
		t.Fatalf("DataBase64 mismatch: err=%v len=%d/%d", err, len(decoded), len(shot.PNG))
	}
}

func TestChromiumCDPHelpers(t *testing.T) {
	if btn, mask := cdpMouseButton("right"); btn != "right" || mask != 2 {
		t.Errorf("right button = (%q, %d)", btn, mask)
	}
	if mods := cdpModifiers([]string{"alt", "ctrl", "meta", "shift"}); mods != 15 {
		t.Errorf("mods = %d, want 15", mods)
	}
	if key, code, vk, text := mapCDPKey("Enter"); key != "Enter" || code != "Enter" || vk != 13 || text != "\r" {
		t.Errorf("Enter mapping = (%q, %q, %d, %q)", key, code, vk, text)
	}
	if !isGeckoBinaryName("/Applications/Firefox.app/Contents/MacOS/firefox") {
		t.Error("expected Firefox to be classified as gecko")
	}
	if isGeckoBinaryName("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome") {
		t.Error("did not expect Google Chrome to be classified as gecko")
	}
}

func TestValidateChromiumURLAndLenientIP(t *testing.T) {
	blocked := []struct {
		name      string
		url       string
		tabOrigin string
		cdpPort   int
		outbound  bool
	}{
		{"self_cdp_127", "http://127.0.0.1:9222/json/list", "", 9222, false},
		{"self_cdp_localhost_outbound", "http://localhost:9222/devtools/browser/abc", "http://127.0.0.1:8080", 9222, true},
		{"self_cdp_ipv6", "http://[::1]:9222/json", "", 9222, true},
		{"unspec_v4", "http://0.0.0.0:8080/", "", 9222, true},
		{"unspec_v6", "http://[::]:8080/", "", 9222, true},
		{"decimal_meta", "http://2852039166/latest/meta-data/", "", 9222, true},
		{"hex_meta", "http://0xa9fea9fe/latest/meta-data/", "", 9222, true},
		{"octal_meta", "http://0251.0376.0251.0376/latest/meta-data/", "", 9222, true},
		{"ext_to_loopback", "http://127.0.0.1:8080/internal", "https://evil.example.com", 9222, true},
		{"ext_to_hex_loopback", "http://0x7f000001:8080/internal", "https://evil.example.com", 9222, true},
		{"ext_to_short_loopback", "http://127.1:8080/internal", "https://evil.example.com", 9222, true},
		{"ext_to_rfc1918_10", "http://10.0.0.5/admin", "https://evil.example.com", 9222, true},
		{"ext_to_rfc1918_192", "http://192.168.1.1/", "https://evil.example.com", 9222, true},
		{"ext_to_rfc1918_172", "http://172.16.0.1/", "https://evil.example.com", 9222, true},
	}
	for _, tc := range blocked {
		if err := validateChromiumURL(tc.url, tc.tabOrigin, tc.cdpPort, tc.outbound); !errors.Is(err, ErrBlockedURL) {
			t.Errorf("%s: expected ErrBlockedURL for %q (origin=%q), got %v", tc.name, tc.url, tc.tabOrigin, err)
		}
	}

	allowed := []struct {
		name      string
		url       string
		tabOrigin string
		cdpPort   int
		outbound  bool
	}{
		{"loopback_to_loopback", "http://127.0.0.1:8080/api", "http://127.0.0.1:3000", 9222, true},
		{"fresh_nav_loopback", "http://127.0.0.1:3000/login", "", 9222, false},
		{"ext_to_ext", "https://cdn.example.com/app.js", "https://app.example.com", 9222, true},
		{"data_uri", "data:image/png;base64,AAAA", "https://evil.example.com", 9222, true},
	}
	for _, tc := range allowed {
		if err := validateChromiumURL(tc.url, tc.tabOrigin, tc.cdpPort, tc.outbound); err != nil {
			t.Errorf("%s: expected allowed for %q (origin=%q), got %v", tc.name, tc.url, tc.tabOrigin, err)
		}
	}
}
