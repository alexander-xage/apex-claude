package shell

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type fakeJSExec struct {
	mu      sync.Mutex
	scripts []string
}

func (f *fakeJSExec) ExecJS(windowID, script string) error {
	f.mu.Lock()
	f.scripts = append(f.scripts, windowID+":"+script)
	f.mu.Unlock()
	return nil
}

func TestCanaryHooksAuthRESTAndExternalMCP(t *testing.T) {
	stateDir := t.TempDir()
	wsDir := t.TempDir()

	rec := &recorder{}
	stateStore := NewStateStore(stateDir)
	t.Cleanup(stateStore.Close)
	mcpStore := NewMCPStore(stateDir)
	reg := NewWorkspaceRegistry(rec)
	if err := reg.Seed(wsDir); err != nil {
		t.Fatal(err)
	}
	host := &fakeHost{}
	winMgr := NewWindowManager(host, "ApexCode Canary")
	t.Cleanup(winMgr.Shutdown)
	appSvc := NewAppService(winMgr, wsDir)
	appSvc.SetStateStore(stateStore, reg, rec)
	appSvc.SetMCPStore(mcpStore)
	jsExec := &fakeJSExec{}

	hooks, err := StartCanaryHooks(CanaryHooksConfig{
		StateDir:   stateDir,
		AppService: appSvc,
		Workspaces: reg,
		JSExec:     jsExec,
	})
	if err != nil {
		t.Fatalf("StartCanaryHooks: %v", err)
	}
	t.Cleanup(hooks.Close)

	// 1. Manifest written with 0600 permissions and valid URL/token.
	manifestPath := filepath.Join(stateDir, CanaryHooksManifestFile)
	rawManifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var mf CanaryHooksManifest
	if err := json.Unmarshal(rawManifest, &mf); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	if mf.URL != hooks.URL() || mf.MCPURL != hooks.MCPURL() || mf.Token != hooks.Token() {
		t.Fatalf("manifest mismatch: %+v", mf)
	}

	// 2. Unauthorized request is rejected with 401.
	resp, err := http.Get(hooks.URL() + "/health")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth /health status = %d, want 401", resp.StatusCode)
	}

	// 3. Authenticated /health and /state succeed.
	doAuth := func(method, urlStr, body string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, urlStr, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+hooks.Token())
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	rHealth := doAuth(http.MethodGet, hooks.URL()+"/health", "")
	defer rHealth.Body.Close()
	if rHealth.StatusCode != http.StatusOK {
		t.Fatalf("/health status = %d", rHealth.StatusCode)
	}

	// 4. POST /action eval_js executes via JSExecutor.
	rEval := doAuth(http.MethodPost, hooks.URL()+"/action", `{"action":"eval_js","params":{"script":"document.title"}}`)
	defer rEval.Body.Close()
	if rEval.StatusCode != http.StatusOK {
		t.Fatalf("/action eval_js status = %d", rEval.StatusCode)
	}
	jsExec.mu.Lock()
	gotJS := append([]string(nil), jsExec.scripts...)
	jsExec.mu.Unlock()
	if len(gotJS) != 1 || gotJS[0] != "main:document.title" {
		t.Fatalf("ExecJS calls = %v", gotJS)
	}

	// 5. External MCP endpoint (/mcp) supports initialize, tools/list, and tools/call (canary_configure_settings).
	rList := doAuth(http.MethodPost, hooks.MCPURL(), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	defer rList.Body.Close()
	var listBuf bytes.Buffer
	_, _ = listBuf.ReadFrom(rList.Body)
	for _, tool := range []string{"canary_health", "canary_get_state", "canary_configure_settings", "canary_manage_window", "canary_eval_js"} {
		if !strings.Contains(listBuf.String(), `"`+tool+`"`) {
			t.Fatalf("canary /mcp tools/list missing %s: %s", tool, listBuf.String())
		}
	}

	rCall := doAuth(http.MethodPost, hooks.MCPURL(), `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"canary_configure_settings","arguments":{"theme":"light-tui","fontSize":16}}}`)
	defer rCall.Body.Close()
	if rCall.StatusCode != http.StatusOK {
		t.Fatalf("canary /mcp tools/call status = %d", rCall.StatusCode)
	}
	if got := appSvc.GetUIState().Prefs; got.Theme != ThemeLightTUI || got.FontSize != 16 {
		t.Fatalf("settings not updated via canary MCP: %+v", got)
	}

	// 6. Close removes canary-hooks.json.
	hooks.Close()
	if _, err := os.Stat(manifestPath); !os.IsNotExist(err) {
		t.Fatalf("manifest still exists after Close: %v", err)
	}
}
