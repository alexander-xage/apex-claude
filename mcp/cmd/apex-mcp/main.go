// Command apex-mcp runs the shared local Apex Multi-Agent Collaboration MCP daemon.
// It exposes peer discovery, mailbox threads, and persistent official Agent SDK
// sessions (google-antigravity, claude-agent-sdk, @openai/codex-sdk) over
// Streamable HTTP (/mcp) or stdio (--stdio).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"apex/mcp/hub"
	"apex/mcp/protocol"
)

const serverVersion = "0.1.0"

func main() {
	var (
		addr       = flag.String("addr", "127.0.0.1:7420", "listen address for Streamable HTTP MCP server (loopback recommended)")
		stateDir   = flag.String("state-dir", defaultStateDir(), "directory for persisted peer registry and message threads")
		driversDir = flag.String("drivers-dir", defaultDriversDir(), "directory containing agy_driver.py, claude_driver.py, and codex_driver.mjs")
		configPath = flag.String("config", "", "optional JSON config file pre-registering SDK-backed peer agents")
		stdio      = flag.Bool("stdio", false, "serve MCP over stdio instead of Streamable HTTP")
	)
	flag.Parse()

	driver := hub.NewProcessDriver(*driversDir)
	h, err := hub.New(*stateDir, driver)
	if err != nil {
		log.Fatalf("apex-mcp: init hub: %v", err)
	}
	defer func() {
		if err := h.Close(); err != nil {
			log.Printf("apex-mcp: close hub: %v", err)
		}
	}()

	if *configPath != "" {
		b, err := os.ReadFile(*configPath)
		if err != nil {
			log.Fatalf("apex-mcp: read config %s: %v", *configPath, err)
		}
		var cfg hub.Config
		if err := json.Unmarshal(b, &cfg); err != nil {
			log.Fatalf("apex-mcp: parse config %s: %v", *configPath, err)
		}
		if err := h.LoadConfig(cfg); err != nil {
			log.Fatalf("apex-mcp: load config %s: %v", *configPath, err)
		}
	}

	srv := protocol.NewServer("apex-mcp", serverVersion)
	h.RegisterTools(srv)
	h.RegisterAgyProtocolTools(srv)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if *stdio {
		if err := srv.ServeStdio(ctx, os.Stdin, os.Stdout); err != nil {
			log.Fatalf("apex-mcp: stdio error: %v", err)
		}
		return
	}

	mux := http.NewServeMux()
	mux.Handle("/mcp", srv)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"ok":true,"version":%q,"peers":%d}`, serverVersion, len(h.List()))
	})

	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("apex-mcp listening on http://%s/mcp (state: %s, drivers: %s)", *addr, *stateDir, *driversDir)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
	case err := <-errCh:
		if err != nil {
			log.Fatalf("apex-mcp: http server: %v", err)
		}
	}
}

func defaultStateDir() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "apex", "mcp")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ".apex-mcp"
	}
	return filepath.Join(home, ".config", "apex", "mcp")
}

func defaultDriversDir() string {
	if env := os.Getenv("APEX_MCP_DRIVERS_DIR"); env != "" {
		return env
	}
	candidates := []string{
		filepath.Join("mcp", "drivers"),
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, "drivers"),
			filepath.Join(exeDir, "..", "mcp", "drivers"),
		)
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			if abs, err := filepath.Abs(c); err == nil {
				return abs
			}
			return c
		}
	}
	return filepath.Join("mcp", "drivers")
}
