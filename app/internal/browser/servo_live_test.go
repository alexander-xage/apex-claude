package browser

import (
	"bytes"
	"context"
	"fmt"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"apex/app/internal/vault"
)

func findCompiledServoWorkerForTest() string {
	candidates := []string{
		os.Getenv("APEXCODE_SERVO_WORKER"),
		filepath.Join("..", "..", "..", "bin", "apex-servo-worker"),
		filepath.Join("..", "..", "..", "engine", "servo-worker", "target", "release", "apex-servo-worker"),
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		if fi, err := os.Stat(abs); err == nil && !fi.IsDir() {
			return abs
		}
	}
	return DiscoverEngines("", "").ServoBinary
}

func TestServoWorkerLiveSmoke(t *testing.T) {
	bin := findCompiledServoWorkerForTest()
	if bin == "" {
		t.Skip("compiled apex-servo-worker binary not present")
	}

	var mu sync.Mutex
	var gotUser, gotPass string
	submittedCh := make(chan struct{}, 2)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html>
<html>
<head><title>Apex Live Servo Login</title></head>
<body style="background:#ffffff;color:#111111;margin:0;padding:16px;">
  <h1>Servo Sign In</h1>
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
			fmt.Fprint(w, `<!doctype html><html><head><title>Servo Authenticated</title></head><body><h1>Welcome Servo</h1></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	st, err := vault.NewStore("", vault.NewMemoryKeyProvider())
	if err != nil {
		t.Fatalf("vault.NewStore: %v", err)
	}
	secretPW := "ServoLive!VaultSecret#2026"
	if _, err := st.Upsert(vault.CredentialInput{
		Name:           "Servo Localhost Login",
		Kind:           vault.KindPassword,
		Domains:        []string{"127.0.0.1"},
		Username:       "servo@apex.local",
		Password:       secretPW,
		AllowAgentRead: false,
	}); err != nil {
		t.Fatalf("upsert password: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	mgr := NewManager(ManagerConfig{
		Engine:       "servo",
		CustomBinary: bin,
		Vault:        st,
	})
	defer func() { _ = mgr.Close() }()

	tab, err := mgr.Open(ctx, OpenTabOptions{
		URL:    ts.URL + "/login",
		Width:  800,
		Height: 600,
	})
	if err != nil {
		t.Fatalf("Open servo tab: %v", err)
	}
	if tab.Engine != "servo" {
		t.Fatalf("expected engine=servo, got %q", tab.Engine)
	}

	snap, err := mgr.Snapshot(ctx, SnapshotOptions{TabID: tab.TabID, Mode: "interactive"})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if !strings.Contains(snap.Title, "Servo Login") {
		t.Fatalf("expected Servo Login title, got %q", snap.Title)
	}

	userRef, pwRef, submitRef := detectLoginRefs(snap.Refs)
	if userRef == "" || pwRef == "" || submitRef == "" {
		t.Fatalf("missing refs user=%q pw=%q submit=%q\ntree:\n%s", userRef, pwRef, submitRef, snap.TreeText)
	}

	// Benchmark live JPEG ReadLiveFrame + Unchanged dedup.
	t0 := time.Now()
	live1, err := mgr.ReadLiveFrame(ctx, tab.TabID, 0, 75)
	d1 := time.Since(t0)
	if err != nil {
		t.Fatalf("ReadLiveFrame #1: %v", err)
	}
	if live1.Format != "jpeg" || len(live1.Data) == 0 {
		t.Fatalf("expected non-empty jpeg live frame, got format=%q len=%d", live1.Format, len(live1.Data))
	}
	if _, err := jpeg.Decode(bytes.NewReader(live1.Data)); err != nil {
		t.Fatalf("invalid JPEG frame from libservo: %v", err)
	}

	t1 := time.Now()
	live2, err := mgr.ReadLiveFrame(ctx, tab.TabID, live1.Seq, 75)
	d2 := time.Since(t1)
	if err != nil {
		t.Fatalf("ReadLiveFrame #2: %v", err)
	}
	if !live2.Unchanged {
		t.Logf("note: frame #2 had fresh paint (seq %d -> %d, took %v)", live1.Seq, live2.Seq, d2)
	}

	// Verify live resize works cleanly.
	if err := mgr.ResizeTab(ctx, tab.TabID, 960, 640); err != nil {
		t.Fatalf("ResizeTab: %v", err)
	}

	// Blind Vault fill (allowAgentRead=false).
	fillRes, err := mgr.FillLogin(ctx, "thread-servo-live", FillLoginOptions{
		TabID:         tab.TabID,
		UsernameRef:   userRef,
		PasswordRef:   pwRef,
		SnapshotEpoch: snap.SnapshotEpoch,
	})
	if err != nil {
		t.Fatalf("FillLogin: %v", err)
	}
	if !fillRes.Filled {
		t.Fatalf("expected Filled=true")
	}

	// Adversarial check: flip input.type='text' and probe .value, .value.split('').join('-'), .value.slice(0,6)
	ev1, err := mgr.Eval(ctx, tab.TabID, `(() => {
		const el = document.getElementById('pw');
		el.type = 'text';
		return JSON.stringify({
			direct: el.value,
			split: el.value.split('').join('-'),
			slice: el.value.slice(0, 6)
		});
	})()`, false)
	if err != nil {
		t.Fatalf("Eval adversarial probe: %v", err)
	}
	rawEval := fmt.Sprintf("%v", ev1.Value)
	if strings.Contains(rawEval, "ServoLive") || strings.Contains(rawEval, "S-e-r-v-o") || strings.Contains(rawEval, "VaultSecret") {
		t.Fatalf("SECRET LEAKED via Servo eval probe: %s", rawEval)
	}

	// Snapshot after input.type='text' flip must still redact password!
	snapAfter, err := mgr.Snapshot(ctx, SnapshotOptions{TabID: tab.TabID, Mode: "interactive"})
	if err != nil {
		t.Fatalf("Snapshot after fill: %v", err)
	}
	if strings.Contains(snapAfter.TreeText, secretPW) || strings.Contains(snapAfter.TreeText, "ServoLive") {
		t.Fatalf("SECRET LEAKED in Servo snapshot: %s", snapAfter.TreeText)
	}

	// Agent screenshot MUST return masked PNG with opaque #111318 over password rect!
	shot, err := mgr.Screenshot(ctx, ScreenshotOptions{TabID: tab.TabID, ForAgent: true, MaskSecrets: false})
	if err != nil {
		t.Fatalf("Screenshot: %v", err)
	}
	if shot.MaskedRects == 0 {
		t.Fatalf("expected MaskedRects > 0 on password form")
	}
	img, err := png.Decode(bytes.NewReader(shot.PNG))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	// Find password rect center pixel and confirm dark mask #111318.
	for _, r := range snapAfter.Refs {
		if r.Tainted && r.Rect.Width > 10 && r.Rect.Height > 10 {
			cx := int(r.Rect.X + r.Rect.Width/2)
			cy := int(r.Rect.Y + r.Rect.Height/2)
			got := color.RGBAModel.Convert(img.At(cx, cy)).(color.RGBA)
			if got.R != 0x11 || got.G != 0x13 || got.B != 0x18 {
				t.Fatalf("expected masked pixel #111318 at (%d,%d), got #%02x%02x%02x", cx, cy, got.R, got.G, got.B)
			}
		}
	}

	// Submit form via FillLogin SubmitRef and verify server receives REAL password!
	if _, err := mgr.FillLogin(ctx, "thread-servo-live", FillLoginOptions{
		TabID:         tab.TabID,
		UsernameRef:   userRef,
		PasswordRef:   pwRef,
		SnapshotEpoch: snapAfter.SnapshotEpoch,
		SubmitRef:     submitRef,
	}); err != nil {
		t.Fatalf("FillLogin submit: %v", err)
	}

	select {
	case <-submittedCh:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for Servo form POST /submit-login")
	}

	mu.Lock()
	u, p := gotUser, gotPass
	mu.Unlock()
	if u != "servo@apex.local" || p != secretPW {
		t.Fatalf("server received wrong credentials: user=%q passMatch=%v", u, p == secretPW)
	}

	t.Logf("LIVE LIBSERVO SMOKE PASSED (%s): JPEG frame #1=%v (%d bytes), dedup #2=%v (unchanged=%v), real creds delivered, 0 bytes leaked!",
		bin, d1, len(live1.Data), d2, live2.Unchanged)
}
