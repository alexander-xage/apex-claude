package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"apex/app/internal/vault"
)

func TestGeckoBiDiDriverLiveSmoke(t *testing.T) {
	disc := DiscoverEngines("", "")
	if disc.GeckoBinary == "" {
		t.Skip("no Mozilla Gecko binary installed on this host")
	}

	var mu sync.Mutex
	var gotUser, gotPass, gotOTP string
	submittedCh := make(chan struct{}, 2)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html>
<html>
<head><title>Apex Live Gecko Login</title></head>
<body>
  <h1>Sign In</h1>
  <form id="login-form" method="POST" action="/submit-login">
    <label for="user">Username</label>
    <input id="user" name="username" type="email" autocomplete="username" style="display:block;width:240px;height:32px;margin:8px 0;">
    <label for="pw">Password</label>
    <input id="pw" name="password" type="password" autocomplete="current-password" style="display:block;width:240px;height:32px;margin:8px 0;background:#00ff00;color:#000;">
    <button id="reveal" type="button" onclick="document.getElementById('pw').type='text'">Show</button>
    <button id="signin" type="submit">Sign in</button>
  </form>
</body>
</html>`)
		case "/submit-login":
			_ = r.ParseForm()
			mu.Lock()
			gotUser = r.FormValue("username")
			gotPass = r.FormValue("password")
			mu.Unlock()
			select {
			case submittedCh <- struct{}{}:
			default:
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html>
<html>
<head><title>Two-Factor Verification</title></head>
<body>
  <h1>Enter 2FA Code</h1>
  <form id="otp-form" method="POST" action="/submit-otp">
    <label for="otp">Code</label>
    <input id="otp" name="code" type="text" autocomplete="one-time-code" style="display:block;width:180px;height:32px;margin:8px 0;">
    <button id="verify" type="submit">Verify</button>
  </form>
</body>
</html>`)
		case "/submit-otp":
			_ = r.ParseForm()
			mu.Lock()
			gotOTP = r.FormValue("code")
			mu.Unlock()
			select {
			case submittedCh <- struct{}{}:
			default:
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><html><head><title>Authenticated</title></head><body><h1>Welcome</h1></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	st, err := vault.NewStore("", vault.NewMemoryKeyProvider())
	if err != nil {
		t.Fatalf("vault.NewStore: %v", err)
	}
	authSum, err := st.Upsert(vault.CredentialInput{
		Name:    "Localhost 2FA",
		Kind:    vault.KindAuthCode,
		Domains: []string{"127.0.0.1"},
		Seed:    "JBSWY3DPEHPK3PXP",
		Digits:  6,
		Period:  30,
	})
	if err != nil {
		t.Fatalf("upsert auth_code: %v", err)
	}
	secretPW := "GeckoLive!VaultSecret#2026"
	if _, err := st.Upsert(vault.CredentialInput{
		Name:             "Localhost Login",
		Kind:             vault.KindPassword,
		Domains:          []string{"127.0.0.1"},
		Username:         "gecko@apex.local",
		Password:         secretPW,
		LinkedAuthCodeID: authSum.ID,
		AllowAgentRead:   false,
	}); err != nil {
		t.Fatalf("upsert password: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	drv, err := NewGeckoBiDiDriver(GeckoDriverConfig{
		BinaryPath: disc.GeckoBinary,
		Profile:    "ephemeral",
		Headless:   true,
	})
	if err != nil {
		t.Fatalf("NewGeckoBiDiDriver (%s): %v", disc.GeckoBinary, err)
	}
	defer drv.Close()

	mgr := NewManager(ManagerConfig{
		Driver: drv,
		Vault:  st,
	})
	defer mgr.Close()

	tab, err := mgr.Open(ctx, OpenTabOptions{URL: ts.URL + "/login", Width: 1024, Height: 768})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	snap, err := mgr.Snapshot(ctx, SnapshotOptions{TabID: tab.TabID})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snap.Refs) < 3 {
		t.Fatalf("expected >= 3 interactive refs on login page, got %d:\n%s", len(snap.Refs), snap.TreeText)
	}

	userRef, pwRef, submitRef := detectLoginRefs(snap.Refs)
	if userRef == "" || pwRef == "" || submitRef == "" {
		t.Fatalf("could not detect login refs (user=%q pw=%q submit=%q):\n%s", userRef, pwRef, submitRef, snap.TreeText)
	}

	// Fill WITHOUT submitting first so we can test reveal-password flip + screenshot mask!
	fillRes, err := mgr.FillLogin(ctx, "live-smoke", FillLoginOptions{
		TabID:         tab.TabID,
		UsernameRef:   userRef,
		PasswordRef:   pwRef,
		SnapshotEpoch: snap.SnapshotEpoch,
	})
	if err != nil {
		t.Fatalf("FillLogin: %v", err)
	}
	if !fillRes.Filled || fillRes.MatchedDomain != "127.0.0.1" {
		t.Fatalf("unexpected FillLogin result: %+v", fillRes)
	}

	// Hostile page JS flips input.type = "text"!
	if _, err := mgr.Eval(ctx, tab.TabID, `document.getElementById('pw').type = 'text'; 'flipped'`, false); err != nil {
		t.Fatalf("flip type: %v", err)
	}

	// Snapshot must STILL redact the revealed password!
	snapAfterFlip, err := mgr.Snapshot(ctx, SnapshotOptions{TabID: tab.TabID})
	if err != nil {
		t.Fatalf("Snapshot after flip: %v", err)
	}
	if strings.Contains(snapAfterFlip.TreeText, secretPW) {
		t.Fatalf("LIVE LEAK in snapshot after type flip:\n%s", snapAfterFlip.TreeText)
	}

	// Isolated eval reading .value directly, char-split, or sliced must ALL return redacted/zero secret!
	splitPW := strings.Join(strings.Split(secretPW, ""), "-")
	prefixPW := secretPW[:6]
	for _, expr := range []string{
		`document.getElementById('pw').value`,
		`document.getElementById('pw').value.split('').join('-')`,
		`document.getElementById('pw').value.slice(0, 6)`,
	} {
		for _, isolated := range []bool{true, false} {
			evalOut, err := mgr.Eval(ctx, tab.TabID, expr, isolated)
			if err != nil {
				t.Fatalf("Eval (%s, isolated=%v): %v", expr, isolated, err)
			}
			if !evalOut.IsolatedWorld {
				t.Fatalf("expected Eval to force isolatedWorld=true on tainted tab (expr=%s)", expr)
			}
			evalJSON, _ := json.Marshal(evalOut)
			s := string(evalJSON)
			if strings.Contains(s, secretPW) || strings.Contains(s, splitPW) || strings.Contains(s, prefixPW) {
				t.Fatalf("LIVE LEAK in eval (%s, isolated=%v): %s", expr, isolated, s)
			}
		}
	}

	// Agent screenshot MUST mask the revealed password rect with opaque #111318!
	shot, err := mgr.Screenshot(ctx, ScreenshotOptions{TabID: tab.TabID, ForAgent: true})
	if err != nil {
		t.Fatalf("Screenshot: %v", err)
	}
	if shot.MaskedRects == 0 {
		t.Fatalf("expected MaskedRects > 0 for tainted field")
	}
	img, err := png.Decode(bytes.NewReader(shot.PNG))
	if err != nil {
		t.Fatalf("decode live screenshot: %v", err)
	}
	var pwRect Rect
	for _, r := range snapAfterFlip.Refs {
		if r.Name == "password" {
			pwRect = r.Rect
			break
		}
	}
	if pwRect.Width > 0 && pwRect.Height > 0 {
		cx := int(pwRect.X + pwRect.Width/2)
		cy := int(pwRect.Y + pwRect.Height/2)
		px := color.RGBAModel.Convert(img.At(cx, cy)).(color.RGBA)
		if px != (color.RGBA{R: 0x11, G: 0x13, B: 0x18, A: 0xff}) {
			t.Fatalf("live screenshot pixel at (%d,%d) = %+v, want masked #111318", cx, cy, px)
		}
	}

	// Now submit login form via real trusted click!
	if err := mgr.Click(ctx, ClickOptions{
		TabID:         tab.TabID,
		Ref:           submitRef,
		SnapshotEpoch: snapAfterFlip.SnapshotEpoch,
	}); err != nil {
		t.Fatalf("Click submit: %v", err)
	}
	select {
	case <-submittedCh:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for live login POST to httptest server")
	}
	mu.Lock()
	u, p := gotUser, gotPass
	mu.Unlock()
	if u != "gecko@apex.local" || p != secretPW {
		t.Fatalf("live login form received user=%q pass=%q (want gecko@apex.local / %q)", u, p, secretPW)
	}

	// Wait briefly for 2FA page to finish loading, then blind-fill TOTP!
	time.Sleep(500 * time.Millisecond)
	otpSnap, err := mgr.Snapshot(ctx, SnapshotOptions{TabID: tab.TabID})
	if err != nil {
		t.Fatalf("2FA Snapshot: %v", err)
	}
	codeRef, verifyRef := detectAuthCodeRefs(otpSnap.Refs)
	if codeRef == "" || verifyRef == "" {
		t.Fatalf("could not detect 2FA refs (code=%q verify=%q):\n%s", codeRef, verifyRef, otpSnap.TreeText)
	}
	otpRes, err := mgr.FillAuthCode(ctx, "live-smoke", FillAuthCodeOptions{
		TabID:               tab.TabID,
		CodeRef:             codeRef,
		SnapshotEpoch:       otpSnap.SnapshotEpoch,
		MinRemainingSeconds: 5,
		SubmitRef:           verifyRef,
	})
	if err != nil {
		t.Fatalf("FillAuthCode: %v", err)
	}
	if !otpRes.Filled || !otpRes.Submitted {
		t.Fatalf("unexpected FillAuthCode result: %+v", otpRes)
	}

	select {
	case <-submittedCh:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for live 2FA POST to httptest server")
	}
	mu.Lock()
	code := gotOTP
	mu.Unlock()
	if len(code) != 6 {
		t.Fatalf("expected 6-digit TOTP code on live submit, got %q", code)
	}

	// Ensure OTP code never leaked in FillAuthCodeResult JSON.
	otpJSON, _ := json.Marshal(otpRes)
	if strings.Contains(string(otpJSON), code) {
		t.Fatalf("LIVE LEAK of TOTP code in FillAuthCodeResult: %s", otpJSON)
	}
	t.Logf("LIVE GECKO SMOKE PASSED with %s: real creds + TOTP delivered, 0 bytes leaked!", disc.GeckoBinary)
}
