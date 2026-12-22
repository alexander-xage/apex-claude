//go:build windows && cef

package cefhost

import (
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"unsafe"
)

func TestWindowsStructABILayout(t *testing.T) {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skip("64-bit Windows ABI layout check")
	}

	var disp cCefhostDisplay
	if got := unsafe.Sizeof(disp); got != 32 {
		t.Fatalf("sizeof(cCefhostDisplay) = %d, want 32", got)
	}
	if got := unsafe.Offsetof(disp.id); got != 0 {
		t.Fatalf("offsetof(cCefhostDisplay.id) = %d, want 0", got)
	}
	if got := unsafe.Offsetof(disp.x); got != 8 {
		t.Fatalf("offsetof(cCefhostDisplay.x) = %d, want 8", got)
	}
	if got := unsafe.Offsetof(disp.y); got != 12 {
		t.Fatalf("offsetof(cCefhostDisplay.y) = %d, want 12", got)
	}
	if got := unsafe.Offsetof(disp.width); got != 16 {
		t.Fatalf("offsetof(cCefhostDisplay.width) = %d, want 16", got)
	}
	if got := unsafe.Offsetof(disp.height); got != 20 {
		t.Fatalf("offsetof(cCefhostDisplay.height) = %d, want 20", got)
	}
	if got := unsafe.Offsetof(disp.isPrimary); got != 24 {
		t.Fatalf("offsetof(cCefhostDisplay.isPrimary) = %d, want 24", got)
	}

	var cfg cCefhostConfig
	if got := unsafe.Sizeof(cfg); got != 120 {
		t.Fatalf("sizeof(cCefhostConfig) = %d, want 120", got)
	}
	if got := unsafe.Offsetof(cfg.mainX); got != 64 {
		t.Fatalf("offsetof(cCefhostConfig.mainX) = %d, want 64", got)
	}
	if got := unsafe.Offsetof(cfg.backgroundColor); got != 96 {
		t.Fatalf("offsetof(cCefhostConfig.backgroundColor) = %d, want 96", got)
	}
	if got := unsafe.Offsetof(cfg.frameless); got != 100 {
		t.Fatalf("offsetof(cCefhostConfig.frameless) = %d, want 100", got)
	}
	if got := unsafe.Offsetof(cfg.argc); got != 104 {
		t.Fatalf("offsetof(cCefhostConfig.argc) = %d, want 104", got)
	}
	if got := unsafe.Offsetof(cfg.argv); got != 112 {
		t.Fatalf("offsetof(cCefhostConfig.argv) = %d, want 112", got)
	}

	var cbs cCefhostCallbacks
	if got := unsafe.Sizeof(cbs); got != 64 {
		t.Fatalf("sizeof(cCefhostCallbacks) = %d, want 64", got)
	}
}

func TestWindowsBridgeDLLLoadAndURLGuard(t *testing.T) {
	if os.Getenv("APEXCODE_CEF_DLL") == "" {
		t.Skip("APEXCODE_CEF_DLL not set; skipping native DLL load test")
	}

	if !IsAvailable() {
		t.Fatal("expected IsAvailable() == true under -tags cef")
	}
	if err := ensureBridge(); err != nil {
		t.Fatalf("ensureBridge() failed: %v", err)
	}

	// Verify C-level shell RPC port guard over DLL FFI, including IPv4, IPv6, and non-matching ports.
	const port = 41234
	cases := []struct {
		url  string
		want bool
	}{
		{"http://127.0.0.1:41234/rpc", true},
		{"http://localhost:41234/rpc", true},
		{"ws://sub.localhost:41234/ws", true},
		{"http://[::1]:41234/rpc", true},
		{"http://[0000::1]:41234/rpc", true},
		{"http://[::ffff:127.0.0.1]:41234/rpc", true},
		{"http://0.0.0.0:41234/rpc", true},
		{"http://2130706433:41234/rpc", true},
		{"http://127.0.0.1:8080/rpc", false},
		{"https://example.com:41234/", false},
		{"file:///C:/Windows/System32", false},
		{"", false},
	}
	for _, tc := range cases {
		got, err := isBlockedShellURL(tc.url, port)
		if err != nil {
			t.Fatalf("isBlockedShellURL(%q) error: %v", tc.url, err)
		}
		if got != tc.want {
			t.Errorf("isBlockedShellURL(%q, %d) = %v, want %v", tc.url, port, got, tc.want)
		}
	}

	// Verify safe pre-init behavior of host methods (must not crash before Run).
	h := New(Callbacks{})
	if displays := h.GetDisplays(); len(displays) != 0 {
		t.Fatalf("expected no displays before Run, got %v", displays)
	}
	h.SetAllZoom(1.2)
	h.Quit()
}

func TestWindowsBridgeRunLogCallbackRoundTrip(t *testing.T) {
	if os.Getenv("APEXCODE_CEF_DLL") == "" {
		t.Skip("APEXCODE_CEF_DLL not set; skipping native DLL callback round-trip test")
	}

	// Ensure libcef.dll is not found so cefhost_run exercises Go -> C config struct,
	// C -> Go OnLog callback via syscall.NewCallback, and clean -1 return handling.
	t.Setenv("APEXCODE_CEF_DIR", "")

	var mu sync.Mutex
	var logs []string
	h := New(Callbacks{
		OnLog: func(msg string) {
			mu.Lock()
			logs = append(logs, msg)
			mu.Unlock()
		},
	})

	err := h.Run(Config{
		AppName:          "ApexCodeTest",
		CEFFrameworkPath: `C:\nonexistent-apexcode-test-path\libcef.dll`,
		RootCachePath:    t.TempDir(),
		MainURL:          "about:blank",
		MainTitle:        "ApexCodeTest",
		Frameless:        true,
	})
	if err == nil {
		t.Fatal("expected Run with missing libcef.dll to return an error")
	}
	if !strings.Contains(err.Error(), "code -1") {
		t.Fatalf("expected signed exit code -1 in error, got: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(logs) == 0 {
		t.Fatal("expected at least one OnLog callback invocation from apexcode-cef.dll")
	}
	found := false
	for _, line := range logs {
		if strings.Contains(line, "failed to load CEF library") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected OnLog to contain CEF load failure message, got %v", logs)
	}
}
