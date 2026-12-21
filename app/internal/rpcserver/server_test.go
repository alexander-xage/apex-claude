package rpcserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
)

type testPayload struct {
	Name  string   `json:"name"`
	Count int      `json:"count"`
	Tags  []string `json:"tags"`
}

type testService struct {
	mu   sync.Mutex
	last string
}

func (s *testService) Ping() {
	s.mu.Lock()
	s.last = "ping"
	s.mu.Unlock()
}

func (s *testService) Add(a, b int) int {
	return a + b
}

func (s *testService) Echo(p testPayload, suffix string) (testPayload, error) {
	if p.Name == "fail" {
		return testPayload{}, errors.New("boom")
	}
	p.Name += suffix
	return p, nil
}

func (s *testService) FailOnly(flag bool) error {
	if flag {
		return errors.New("only-error")
	}
	return nil
}

func (s *testService) Panic() string {
	panic("secret internal panic")
}

func (s *testService) ServiceShutdown() error {
	panic("must never be callable")
}

func (s *testService) SetMCPStore(v *testPayload) {
	panic("must never be callable")
}

func (s *testService) WithFunc(fn func()) {}

func (s *testService) LeakToken(tok string) error {
	return errors.New("leak: " + tok)
}

func testAssets() fstest.MapFS {
	return fstest.MapFS{
		"index.html": {
			Data: []byte("<!doctype html><html><head><title>ApexCode</title></head><body><div id=\"app\"></div></body></html>"),
		},
		"assets/app.js": {
			Data: []byte("console.log('apex');"),
		},
		"assets/app.css": {
			Data: []byte("body { margin: 0; }"),
		},
	}
}

var bootstrapRe = regexp.MustCompile(`<script>window\.__APEX_RPC__=Object\.freeze\((\{[^<]+\})\);</script>`)

type bootstrapCfg struct {
	RPCURL string `json:"rpcUrl"`
	WSURL  string `json:"wsUrl"`
	Token  string `json:"token"`
}

func fetchBootstrap(t *testing.T, srv *Server) (bootstrapCfg, *http.Response, string) {
	t.Helper()
	resp, err := http.Get(srv.URL() + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	body := string(bodyBytes)
	m := bootstrapRe.FindStringSubmatch(body)
	if len(m) != 2 {
		t.Fatalf("bootstrap script not found in index.html: %s", body)
	}
	var cfg bootstrapCfg
	if err := json.Unmarshal([]byte(m[1]), &cfg); err != nil {
		t.Fatalf("parse bootstrap JSON: %v", err)
	}
	return cfg, resp, body
}

func postRPC(t *testing.T, srv *Server, origin, token string, body string) (*http.Response, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL()+"/rpc", strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if token != "" {
		req.Header.Set("X-Apex-Token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /rpc: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var parsed map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&parsed)
	return resp, parsed
}

func TestIndexInjectionAndStaticSecurity(t *testing.T) {
	srv, err := New(testAssets())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = srv.Close() }()

	if srv.Port() <= 0 {
		t.Fatalf("expected positive ephemeral port, got %d", srv.Port())
	}
	if want := fmt.Sprintf("http://127.0.0.1:%d", srv.Port()); srv.URL() != want {
		t.Fatalf("URL() = %q, want %q", srv.URL(), want)
	}

	cfg, resp, body := fetchBootstrap(t, srv)
	if cfg.RPCURL != "/rpc" {
		t.Fatalf("rpcUrl = %q, want /rpc", cfg.RPCURL)
	}
	wantWS := fmt.Sprintf("ws://127.0.0.1:%d/events", srv.Port())
	if cfg.WSURL != wantWS {
		t.Fatalf("wsUrl = %q, want %q", cfg.WSURL, wantWS)
	}
	if len(cfg.Token) != 64 {
		t.Fatalf("expected 64-hex-char 256-bit token, got len %d", len(cfg.Token))
	}
	if !strings.Contains(body, "</script></head>") {
		t.Fatalf("expected script immediately before </head>, got: %s", body)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := resp.Header.Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("X-Frame-Options = %q, want DENY", got)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}

	// SPA fallback for extensionless path serves index.html with bootstrap script.
	spaResp, err := http.Get(srv.URL() + "/settings/vault")
	if err != nil {
		t.Fatalf("GET /settings/vault: %v", err)
	}
	spaBody, _ := io.ReadAll(spaResp.Body)
	_ = spaResp.Body.Close()
	if spaResp.StatusCode != http.StatusOK || !bootstrapRe.Match(spaBody) {
		t.Fatalf("SPA fallback failed: status=%d body=%s", spaResp.StatusCode, spaBody)
	}

	// Static JS asset must NOT contain token.
	jsResp, err := http.Get(srv.URL() + "/assets/app.js")
	if err != nil {
		t.Fatalf("GET /assets/app.js: %v", err)
	}
	jsBody, _ := io.ReadAll(jsResp.Body)
	_ = jsResp.Body.Close()
	if jsResp.StatusCode != http.StatusOK {
		t.Fatalf("app.js status = %d", jsResp.StatusCode)
	}
	if bytes.Contains(jsBody, []byte(cfg.Token)) {
		t.Fatalf("static JS asset leaked session token")
	}

	// Missing asset with extension returns 404 (not SPA HTML).
	missResp, err := http.Get(srv.URL() + "/assets/missing.js")
	if err != nil {
		t.Fatalf("GET missing.js: %v", err)
	}
	_ = missResp.Body.Close()
	if missResp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing.js status = %d, want 404", missResp.StatusCode)
	}

	// Reject iframe / cross-site navigation on /.
	for _, tc := range []struct {
		name   string
		header string
		val    string
	}{
		{"iframe", "Sec-Fetch-Dest", "iframe"},
		{"cross-site", "Sec-Fetch-Site", "cross-site"},
		{"bad-origin", "Origin", "https://evil.example"},
	} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL()+"/", nil)
		req.Header.Set(tc.header, tc.val)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s request: %v", tc.name, err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("%s status = %d, want 403", tc.name, r.StatusCode)
		}
	}

	// Reject DNS rebinding Host header on /.
	rebindReq, _ := http.NewRequest(http.MethodGet, srv.URL()+"/", nil)
	rebindReq.Host = "evil.example"
	rebindResp, err := http.DefaultClient.Do(rebindReq)
	if err != nil {
		t.Fatalf("rebind request: %v", err)
	}
	_ = rebindResp.Body.Close()
	if rebindResp.StatusCode != http.StatusForbidden {
		t.Fatalf("rebind Host status = %d, want 403", rebindResp.StatusCode)
	}
}

func TestRPCDispatchAndSecurity(t *testing.T) {
	srv, err := New(testAssets())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = srv.Close() }()

	svc := &testService{}
	if err := srv.RegisterService("apex/test.Svc", svc); err != nil {
		t.Fatalf("RegisterService: %v", err)
	}

	cfg, _, _ := fetchBootstrap(t, srv)

	// 403 rejections: missing token, wrong token, wrong origin, missing origin.
	cases := []struct {
		name   string
		origin string
		token  string
	}{
		{"missing token", srv.URL(), ""},
		{"wrong token", srv.URL(), strings.Repeat("a", 64)},
		{"short token", srv.URL(), "nope"},
		{"wrong origin", "http://evil.example", cfg.Token},
		{"missing origin", "", cfg.Token},
	}
	for _, tc := range cases {
		resp, _ := postRPC(t, srv, tc.origin, tc.token, `{"method":"apex/test.Svc.Add","args":[1,2]}`)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s: status = %d, want 403", tc.name, resp.StatusCode)
		}
	}

	// Void return.
	resp, body := postRPC(t, srv, srv.URL(), cfg.Token, `{"method":"apex/test.Svc.Ping","args":[]}`)
	if resp.StatusCode != http.StatusOK || body["error"] != nil {
		t.Fatalf("Ping: status=%d body=%v", resp.StatusCode, body)
	}
	svc.mu.Lock()
	last := svc.last
	svc.mu.Unlock()
	if last != "ping" {
		t.Fatalf("Ping side effect missing: last=%q", last)
	}

	// Value return + primitive args.
	resp, body = postRPC(t, srv, srv.URL(), cfg.Token, `{"method":"apex/test.Svc.Add","args":[19,23]}`)
	if resp.StatusCode != http.StatusOK || body["result"] != float64(42) {
		t.Fatalf("Add: status=%d body=%v", resp.StatusCode, body)
	}

	// Missing trailing args become zero values.
	resp, body = postRPC(t, srv, srv.URL(), cfg.Token, `{"method":"apex/test.Svc.Add","args":[7]}`)
	if resp.StatusCode != http.StatusOK || body["result"] != float64(7) {
		t.Fatalf("Add trailing zero: status=%d body=%v", resp.StatusCode, body)
	}

	// Struct + slice args, (T, error) success and error.
	resp, body = postRPC(t, srv, srv.URL(), cfg.Token, `{"method":"apex/test.Svc.Echo","args":[{"name":"hi","count":3,"tags":["a","b"]},"!"]}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Echo ok status=%d", resp.StatusCode)
	}
	resMap, ok := body["result"].(map[string]any)
	if !ok || resMap["name"] != "hi!" || resMap["count"] != float64(3) {
		t.Fatalf("Echo unexpected result: %v", body)
	}
	resp, body = postRPC(t, srv, srv.URL(), cfg.Token, `{"method":"apex/test.Svc.Echo","args":[{"name":"fail"},"!"]}`)
	if resp.StatusCode != http.StatusOK || body["error"] != "boom" {
		t.Fatalf("Echo err: status=%d body=%v", resp.StatusCode, body)
	}

	// (error) return shape.
	resp, body = postRPC(t, srv, srv.URL(), cfg.Token, `{"method":"apex/test.Svc.FailOnly","args":[false]}`)
	if resp.StatusCode != http.StatusOK || body["error"] != nil {
		t.Fatalf("FailOnly(false): status=%d body=%v", resp.StatusCode, body)
	}
	resp, body = postRPC(t, srv, srv.URL(), cfg.Token, `{"method":"apex/test.Svc.FailOnly","args":[true]}`)
	if resp.StatusCode != http.StatusOK || body["error"] != "only-error" {
		t.Fatalf("FailOnly(true): status=%d body=%v", resp.StatusCode, body)
	}

	// Token scrubbing in returned errors.
	resp, body = postRPC(t, srv, srv.URL(), cfg.Token, fmt.Sprintf(`{"method":"apex/test.Svc.LeakToken","args":[%q]}`, cfg.Token))
	if resp.StatusCode != http.StatusOK || strings.Contains(fmt.Sprint(body["error"]), cfg.Token) {
		t.Fatalf("LeakToken failed to scrub token: status=%d body=%v", resp.StatusCode, body)
	}

	// Blocked lifecycle/internal/func methods must 404.
	for _, blocked := range []string{
		"apex/test.Svc.ServiceShutdown",
		"apex/test.Svc.SetMCPStore",
		"apex/test.Svc.WithFunc",
		"apex/test.Svc.DoesNotExist",
	} {
		resp, _ = postRPC(t, srv, srv.URL(), cfg.Token, fmt.Sprintf(`{"method":%q,"args":[]}`, blocked))
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("blocked method %s status = %d, want 404", blocked, resp.StatusCode)
		}
	}

	// Panic recovery returns 500 without leaking panic string.
	resp, body = postRPC(t, srv, srv.URL(), cfg.Token, `{"method":"apex/test.Svc.Panic","args":[]}`)
	if resp.StatusCode != http.StatusInternalServerError || body["error"] != "internal server error" {
		t.Fatalf("Panic: status=%d body=%v", resp.StatusCode, body)
	}

	// Bad JSON / wrong arg type / too many args return 400.
	for _, badBody := range []string{
		`{not json`,
		`{"method":"","args":[]}`,
		`{"method":"apex/test.Svc.Add","args":["oops",2]}`,
		`{"method":"apex/test.Svc.Add","args":[1,2,3]}`,
		`{"method":"apex/test.Svc.Add","args":[1,2]} {"extra":true}`,
	} {
		resp, _ = postRPC(t, srv, srv.URL(), cfg.Token, badBody)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("bad body %q: status=%d, want 400", badBody, resp.StatusCode)
		}
	}

	// Body > 16 MiB rejected with 413.
	big := `{"method":"apex/test.Svc.Echo","args":[{"name":"` + strings.Repeat("x", maxRPCBodyBytes) + `"}]}`
	resp, _ = postRPC(t, srv, srv.URL(), cfg.Token, big)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status=%d, want 413", resp.StatusCode)
	}
}

func TestEventsWebSocketAuthAndBroadcast(t *testing.T) {
	srv, err := New(testAssets())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cfg, _, _ := fetchBootstrap(t, srv)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Reject missing/wrong token and wrong Origin.
	for _, tc := range []struct {
		name   string
		query  string
		origin string
	}{
		{"missing token", "", srv.URL()},
		{"wrong token", "?token=" + strings.Repeat("f", 64), srv.URL()},
		{"wrong origin", "?token=" + url.QueryEscape(cfg.Token), "http://evil.example"},
		{"missing origin", "?token=" + url.QueryEscape(cfg.Token), ""},
	} {
		opts := &websocket.DialOptions{HTTPHeader: http.Header{}}
		if tc.origin != "" {
			opts.HTTPHeader.Set("Origin", tc.origin)
		}
		conn, resp, err := websocket.Dial(ctx, cfg.WSURL+tc.query, opts)
		if err == nil {
			_ = conn.CloseNow()
			t.Fatalf("%s: expected dial rejection", tc.name)
		}
		if resp == nil || resp.StatusCode != http.StatusForbidden {
			status := 0
			if resp != nil {
				status = resp.StatusCode
			}
			t.Fatalf("%s: status = %d, want 403 (err=%v)", tc.name, status, err)
		}
	}

	// Concurrent valid clients (one via query param, one via X-Apex-Token header).
	dial := func(useHeader bool) *websocket.Conn {
		t.Helper()
		opts := &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {srv.URL()}}}
		target := cfg.WSURL
		if useHeader {
			opts.HTTPHeader.Set("X-Apex-Token", cfg.Token)
		} else {
			target += "?token=" + url.QueryEscape(cfg.Token)
		}
		conn, _, err := websocket.Dial(ctx, target, opts)
		if err != nil {
			t.Fatalf("valid dial (header=%v): %v", useHeader, err)
		}
		return conn
	}

	c1 := dial(false)
	c2 := dial(true)
	defer func() {
		_ = c1.CloseNow()
		_ = c2.CloseNow()
	}()

	srv.Emit("browser:changed", map[string]any{"count": 2})

	for idx, conn := range []*websocket.Conn{c1, c2} {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("client %d read: %v", idx, err)
		}
		if typ != websocket.MessageText {
			t.Fatalf("client %d type = %v, want text", idx, typ)
		}
		var env struct {
			Event string         `json:"event"`
			Data  map[string]any `json:"data"`
		}
		if err := json.Unmarshal(data, &env); err != nil {
			t.Fatalf("client %d unmarshal: %v", idx, err)
		}
		if env.Event != "browser:changed" || env.Data["count"] != float64(2) {
			t.Fatalf("client %d unexpected envelope: %+v", idx, env)
		}
	}

	// Concurrent emits + connect/disconnect under -race.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				srv.Emit("stress", map[string]int{"g": id, "i": i})
			}
		}(g)
	}
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			opts := &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {srv.URL()}}}
			conn, _, err := websocket.Dial(ctx, cfg.WSURL+"?token="+url.QueryEscape(cfg.Token), opts)
			if err != nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
			_ = conn.Close(websocket.StatusNormalClosure, "done")
		}()
	}
	wg.Wait()

	// Clean Close() is idempotent and closes cleanly.
	if err := srv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := srv.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}
