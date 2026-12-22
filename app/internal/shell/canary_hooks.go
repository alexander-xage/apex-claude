package shell

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"apex/app/internal/mcpbroker"
)

// CanaryHooksManifestFile is written to <stateDir>/canary-hooks.json while Canary hooks are running.
const CanaryHooksManifestFile = "canary-hooks.json"

// CanaryHooksManifest describes how external automated test scripts and MCP clients connect to a live Canary instance.
type CanaryHooksManifest struct {
	PID       int    `json:"pid"`
	Channel   string `json:"channel"`
	URL       string `json:"url"`
	MCPURL    string `json:"mcpUrl"`
	Token     string `json:"token"`
	StateDir  string `json:"stateDir"`
	StartedAt string `json:"startedAt"`
}

// JSExecutor is optionally implemented by the native window host so Canary hooks can run scripted UI checks.
type JSExecutor interface {
	ExecJS(windowID, script string) error
}

// CanaryHooksConfig wires the live ApexCode subsystems into the Canary automation & external MCP server.
type CanaryHooksConfig struct {
	StateDir   string
	Port       int // 0 for ephemeral localhost port
	AppService *AppService
	Sessions   *SessionManager
	Workspaces *WorkspaceRegistry
	Harnesses  *HarnessManager
	Vault      *VaultManager
	Browser    *BrowserManager
	Voice      *VoiceService
	JSExec     JSExecutor
	Quit       func()
}

// CanaryHooks serves localhost-only HTTP automation endpoints (/health, /state, /action) and an external
// Streamable HTTP MCP server (/mcp) authenticated by a 256-bit bearer token.
type CanaryHooks struct {
	cfg          CanaryHooksConfig
	token        string
	startedAt    time.Time
	listener     net.Listener
	server       *http.Server
	manifestPath string
	closeOnce    sync.Once
	mu           sync.Mutex
	closed       bool
}

// CanaryHooksEnabled reports whether Canary automation/MCP hooks should start for this process.
func CanaryHooksEnabled() bool {
	if IsCanary() {
		return true
	}
	v := strings.TrimSpace(os.Getenv("APEXCODE_CANARY_HOOKS"))
	return v == "1" || strings.EqualFold(v, "true")
}

// CanaryHooksPort returns $APEXCODE_CANARY_PORT if valid, else 0 (ephemeral).
func CanaryHooksPort() int {
	if raw := strings.TrimSpace(os.Getenv("APEXCODE_CANARY_PORT")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 && n <= 65535 {
			return n
		}
	}
	return 0
}

// StartCanaryHooks starts the localhost Canary automation & external MCP server and writes canary-hooks.json.
func StartCanaryHooks(cfg CanaryHooksConfig) (*CanaryHooks, error) {
	var rawTok [32]byte
	if _, err := rand.Read(rawTok[:]); err != nil {
		return nil, fmt.Errorf("canary hooks: generate token: %w", err)
	}
	tok := hex.EncodeToString(rawTok[:])

	addr := fmt.Sprintf("127.0.0.1:%d", cfg.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("canary hooks: listen %s: %w", addr, err)
	}

	h := &CanaryHooks{
		cfg:       cfg,
		token:     tok,
		startedAt: time.Now().UTC(),
		listener:  ln,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/health", h.withAuth(h.handleHealth))
	mux.HandleFunc("/state", h.withAuth(h.handleState))
	mux.HandleFunc("/action", h.withAuth(h.handleAction))
	mux.HandleFunc("/mcp", h.withAuth(h.handleMCP))

	h.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	if dir := strings.TrimSpace(cfg.StateDir); dir != "" {
		h.manifestPath = filepath.Join(dir, CanaryHooksManifestFile)
		if err := h.writeManifest(); err != nil {
			log.Printf("apexcode: writing %s: %v", h.manifestPath, err)
		}
	}

	go func() {
		if err := h.server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("apexcode: canary hooks server error: %v", err)
		}
	}()
	return h, nil
}

// URL returns the base localhost URL (e.g. "http://127.0.0.1:54321").
func (h *CanaryHooks) URL() string {
	return "http://" + h.listener.Addr().String()
}

// MCPURL returns the external MCP endpoint URL (e.g. "http://127.0.0.1:54321/mcp").
func (h *CanaryHooks) MCPURL() string {
	return h.URL() + "/mcp"
}

// Token returns the bearer token authenticating requests to this Canary instance.
func (h *CanaryHooks) Token() string {
	return h.token
}

// Manifest returns the current discovery manifest struct.
func (h *CanaryHooks) Manifest() CanaryHooksManifest {
	return CanaryHooksManifest{
		PID:       os.Getpid(),
		Channel:   ChannelName(),
		URL:       h.URL(),
		MCPURL:    h.MCPURL(),
		Token:     h.token,
		StateDir:  h.cfg.StateDir,
		StartedAt: h.startedAt.Format(time.RFC3339),
	}
}

func (h *CanaryHooks) writeManifest() error {
	if h.manifestPath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(h.manifestPath), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(h.Manifest(), "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(h.manifestPath, append(data, '\n'), 0o600)
}

// Close shuts down the Canary hooks HTTP server and removes canary-hooks.json.
func (h *CanaryHooks) Close() {
	if h == nil {
		return
	}
	h.closeOnce.Do(func() {
		h.mu.Lock()
		h.closed = true
		h.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = h.server.Shutdown(ctx)
		if h.manifestPath != "" {
			_ = os.Remove(h.manifestPath)
		}
	})
}

func (h *CanaryHooks) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && !isLoopbackOrigin(origin) {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		const prefix = "Bearer "
		if !strings.HasPrefix(auth, prefix) {
			http.Error(w, "missing bearer token", http.StatusUnauthorized)
			return
		}
		got := auth[len(prefix):]
		if subtle.ConstantTimeCompare([]byte(got), []byte(h.token)) != 1 {
			http.Error(w, "invalid bearer token", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func isLoopbackOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func (h *CanaryHooks) healthPayload() map[string]any {
	winCount := 0
	if h.cfg.AppService != nil && h.cfg.AppService.windows != nil {
		winCount = len(h.cfg.AppService.windows.List())
	}
	threadCount := 0
	if h.cfg.Sessions != nil {
		threadCount = len(h.cfg.Sessions.Roster().Threads)
	}
	return map[string]any{
		"ok":          true,
		"pid":         os.Getpid(),
		"channel":     ChannelName(),
		"uptimeMs":    time.Since(h.startedAt).Milliseconds(),
		"windowCount": winCount,
		"threadCount": threadCount,
	}
}

func (h *CanaryHooks) statePayload() map[string]any {
	var (
		activeWS  string
		wsList    []WorkspaceEntry
		winList   []WindowInfo
		uiPrefs   UIPrefs = DefaultUIPrefs()
		mcpList   []GlobalMCPServer
		harnesses []ManagedHarnessStatus
		threads   []ThreadInfo
	)
	if h.cfg.Workspaces != nil {
		activeWS = h.cfg.Workspaces.ActiveID()
		wsList = h.cfg.Workspaces.List()
	}
	if h.cfg.AppService != nil {
		uiPrefs = h.cfg.AppService.GetUIState().Prefs
		if h.cfg.AppService.windows != nil {
			winList = h.cfg.AppService.windows.List()
		}
		if h.cfg.AppService.mcpStore != nil {
			mcpList = redactMCPServers(h.cfg.AppService.mcpStore.List())
		}
	}
	if h.cfg.Harnesses != nil {
		harnesses = h.cfg.Harnesses.ListHarnesses()
	}
	if h.cfg.Sessions != nil {
		threads = h.cfg.Sessions.Roster().Threads
	}
	payload := map[string]any{
		"channel":           ChannelName(),
		"stateDir":          h.cfg.StateDir,
		"activeWorkspaceId": activeWS,
		"uiPrefs":           uiPrefs,
		"workspaces":        wsList,
		"windows":           winList,
		"threads":           threads,
		"mcpServers":        mcpList,
		"harnesses":         harnesses,
	}
	if h.cfg.Voice != nil {
		payload["voiceStatus"] = h.cfg.Voice.Status()
	}
	if h.cfg.Vault != nil {
		payload["vaultStatus"] = h.cfg.Vault.GetVaultStatus()
		payload["pendingVaultRequests"] = h.cfg.Vault.ListPendingRequests()
	}
	if h.cfg.Browser != nil {
		payload["browserStatus"] = h.cfg.Browser.GetBrowserStatus()
		payload["browserTabs"] = h.cfg.Browser.ListTabs()
	}
	return payload
}

func (h *CanaryHooks) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeCanaryJSON(w, http.StatusOK, h.healthPayload())
}

func (h *CanaryHooks) handleState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeCanaryJSON(w, http.StatusOK, h.statePayload())
}

func (h *CanaryHooks) handleAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeCanaryJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	var req struct {
		Action string          `json:"action"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeCanaryJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid JSON: " + err.Error()})
		return
	}
	res, err := h.executeAction(r.Context(), req.Action, req.Params)
	if err != nil {
		writeCanaryJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeCanaryJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

func (h *CanaryHooks) executeAction(ctx context.Context, action string, raw json.RawMessage) (any, error) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "health":
		return h.healthPayload(), nil

	case "state", "get_state":
		return h.statePayload(), nil

	case "configure_settings":
		var args mcpbroker.ConfigureSettingsArgs
		if err := decodeCanaryArgs(raw, &args); err != nil {
			return nil, err
		}
		return h.applySettingsPatch(args)

	case "manage_window":
		var args mcpbroker.ManageAppWindowArgs
		if err := decodeCanaryArgs(raw, &args); err != nil {
			return nil, err
		}
		return h.applyWindowAction(args)

	case "manage_mcp_servers":
		var args mcpbroker.ManageMCPServersArgs
		if err := decodeCanaryArgs(raw, &args); err != nil {
			return nil, err
		}
		return h.applyMCPAction(args)

	case "list_threads":
		if h.cfg.Sessions == nil {
			return nil, errors.New("session manager unavailable")
		}
		return h.cfg.Sessions.Roster(), nil

	case "create_thread":
		if h.cfg.Sessions == nil {
			return nil, errors.New("session manager unavailable")
		}
		var req CreateThreadRequest
		if err := decodeCanaryArgs(raw, &req); err != nil {
			return nil, err
		}
		return h.cfg.Sessions.CreateThread(req)

	case "send_prompt":
		if h.cfg.Sessions == nil {
			return nil, errors.New("session manager unavailable")
		}
		var req struct {
			ThreadID string `json:"threadId"`
			Text     string `json:"text"`
		}
		if err := decodeCanaryArgs(raw, &req); err != nil {
			return nil, err
		}
		if err := h.cfg.Sessions.SendPrompt(req.ThreadID, req.Text); err != nil {
			return nil, err
		}
		return map[string]any{"sent": true, "threadId": req.ThreadID}, nil

	case "stop_thread":
		if h.cfg.Sessions == nil {
			return nil, errors.New("session manager unavailable")
		}
		var req struct {
			ThreadID string `json:"threadId"`
		}
		if err := decodeCanaryArgs(raw, &req); err != nil {
			return nil, err
		}
		if err := h.cfg.Sessions.StopThread(req.ThreadID); err != nil {
			return nil, err
		}
		return map[string]any{"stopped": true, "threadId": req.ThreadID}, nil

	case "close_thread":
		if h.cfg.Sessions == nil {
			return nil, errors.New("session manager unavailable")
		}
		var req struct {
			ThreadID string `json:"threadId"`
		}
		if err := decodeCanaryArgs(raw, &req); err != nil {
			return nil, err
		}
		if err := h.cfg.Sessions.CloseThread(req.ThreadID); err != nil {
			return nil, err
		}
		return map[string]any{"closed": true, "threadId": req.ThreadID}, nil

	case "open_file":
		if h.cfg.Sessions == nil {
			return nil, errors.New("session manager unavailable")
		}
		var args mcpbroker.OpenFileArgs
		if err := decodeCanaryArgs(raw, &args); err != nil {
			return nil, err
		}
		return h.cfg.Sessions.OpenFileInUI(args.Path, "", args.Mode, args.Title, "")

	case "thread_snapshot":
		if h.cfg.Sessions == nil {
			return nil, errors.New("session manager unavailable")
		}
		var req struct {
			ThreadID string `json:"threadId"`
		}
		if err := decodeCanaryArgs(raw, &req); err != nil {
			return nil, err
		}
		return h.cfg.Sessions.Snapshot(req.ThreadID)

	case "eval_js":
		if h.cfg.JSExec == nil {
			return nil, errors.New("JS execution hook unavailable")
		}
		var req struct {
			WindowID string `json:"windowId"`
			Script   string `json:"script"`
		}
		if err := decodeCanaryArgs(raw, &req); err != nil {
			return nil, err
		}
		if strings.TrimSpace(req.Script) == "" {
			return nil, errors.New("eval_js requires non-empty script")
		}
		winID := strings.TrimSpace(req.WindowID)
		if winID == "" {
			winID = MainID
		}
		if err := h.cfg.JSExec.ExecJS(winID, req.Script); err != nil {
			return nil, err
		}
		return map[string]any{"executed": true, "windowId": winID}, nil

	case "quit":
		if h.cfg.Quit != nil {
			go func() {
				time.Sleep(50 * time.Millisecond)
				h.cfg.Quit()
			}()
		}
		_ = ctx
		return map[string]any{"quitting": true}, nil

	default:
		return nil, fmt.Errorf("unknown canary action %q", action)
	}
}

func (h *CanaryHooks) applySettingsPatch(args mcpbroker.ConfigureSettingsArgs) (mcpbroker.ConfigureSettingsResult, error) {
	if h.cfg.AppService == nil || h.cfg.AppService.store == nil {
		return mcpbroker.ConfigureSettingsResult{}, errors.New("settings store unavailable")
	}
	cur := h.cfg.AppService.store.UIState("").Prefs
	next := normalizeUIPrefs(cur)
	if args.Theme != nil {
		next.Theme = strings.TrimSpace(*args.Theme)
	}
	if args.FontSize != nil {
		next.FontSize = *args.FontSize
	}
	if args.UIScale != nil {
		next.UIScale = *args.UIScale
	}
	if args.ShowSystemLogs != nil {
		next.ShowSystemLogs = *args.ShowSystemLogs
	}
	if args.DefaultHarness != nil {
		next.DefaultHarness = strings.TrimSpace(*args.DefaultHarness)
	}
	if args.LeftSidebarCollapsed != nil {
		next.LeftSidebarCollapsed = *args.LeftSidebarCollapsed
	}
	if args.RightSidebarCollapsed != nil {
		next.RightSidebarCollapsed = *args.RightSidebarCollapsed
	}
	if args.SidebarPlacement != nil {
		p := next.SidebarPlacement
		if args.SidebarPlacement.Workspaces != nil {
			p.Workspaces = strings.TrimSpace(*args.SidebarPlacement.Workspaces)
		}
		if args.SidebarPlacement.Threads != nil {
			p.Threads = strings.TrimSpace(*args.SidebarPlacement.Threads)
		}
		if args.SidebarPlacement.Apex != nil {
			p.Apex = strings.TrimSpace(*args.SidebarPlacement.Apex)
		}
		if args.SidebarPlacement.Windows != nil {
			p.Windows = strings.TrimSpace(*args.SidebarPlacement.Windows)
		}
		next.SidebarPlacement = normalizeSidebarPlacement(p)
	}
	if err := h.cfg.AppService.SaveUIPrefs(next); err != nil {
		return mcpbroker.ConfigureSettingsResult{}, err
	}
	return mcpbroker.ConfigureSettingsResult{UIPrefs: h.cfg.AppService.GetUIState().Prefs}, nil
}

func (h *CanaryHooks) applyWindowAction(args mcpbroker.ManageAppWindowArgs) (mcpbroker.ManageAppWindowResult, error) {
	action := strings.ToLower(strings.TrimSpace(args.Action))
	switch action {
	case "spawn_secondary":
		if h.cfg.AppService == nil {
			return mcpbroker.ManageAppWindowResult{}, errors.New("app service unavailable")
		}
		win, err := h.cfg.AppService.SpawnSecondaryWindow(strings.TrimSpace(args.Title))
		if err != nil {
			return mcpbroker.ManageAppWindowResult{}, err
		}
		return mcpbroker.ManageAppWindowResult{Action: action, OK: true, Window: win}, nil
	case "focus_window":
		if h.cfg.AppService == nil {
			return mcpbroker.ManageAppWindowResult{}, errors.New("app service unavailable")
		}
		if err := h.cfg.AppService.FocusWindow(strings.TrimSpace(args.WindowID)); err != nil {
			return mcpbroker.ManageAppWindowResult{}, err
		}
		return mcpbroker.ManageAppWindowResult{Action: action, OK: true}, nil
	case "close_window":
		if h.cfg.AppService == nil {
			return mcpbroker.ManageAppWindowResult{}, errors.New("app service unavailable")
		}
		if err := h.cfg.AppService.CloseWindow(strings.TrimSpace(args.WindowID)); err != nil {
			return mcpbroker.ManageAppWindowResult{}, err
		}
		return mcpbroker.ManageAppWindowResult{Action: action, OK: true}, nil
	case "detach_thread":
		if h.cfg.AppService == nil {
			return mcpbroker.ManageAppWindowResult{}, errors.New("app service unavailable")
		}
		win, err := h.cfg.AppService.DetachThread(strings.TrimSpace(args.ThreadID))
		if err != nil {
			return mcpbroker.ManageAppWindowResult{}, err
		}
		return mcpbroker.ManageAppWindowResult{Action: action, OK: true, Window: win}, nil
	case "redock_thread":
		if h.cfg.AppService == nil {
			return mcpbroker.ManageAppWindowResult{}, errors.New("app service unavailable")
		}
		if err := h.cfg.AppService.RedockThread(strings.TrimSpace(args.ThreadID)); err != nil {
			return mcpbroker.ManageAppWindowResult{}, err
		}
		return mcpbroker.ManageAppWindowResult{Action: action, OK: true}, nil
	case "set_active_workspace":
		if h.cfg.Workspaces == nil {
			return mcpbroker.ManageAppWindowResult{}, errors.New("workspace registry unavailable")
		}
		wsID := strings.TrimSpace(args.WorkspaceID)
		if err := h.cfg.Workspaces.SetActive(wsID); err != nil {
			return mcpbroker.ManageAppWindowResult{}, err
		}
		return mcpbroker.ManageAppWindowResult{Action: action, OK: true, ActiveWorkspaceID: wsID}, nil
	default:
		return mcpbroker.ManageAppWindowResult{}, fmt.Errorf("unknown window action %q", args.Action)
	}
}

func (h *CanaryHooks) applyMCPAction(args mcpbroker.ManageMCPServersArgs) (mcpbroker.ManageMCPServersResult, error) {
	if h.cfg.AppService == nil || h.cfg.AppService.mcpStore == nil {
		return mcpbroker.ManageMCPServersResult{}, errors.New("global MCP store unavailable")
	}
	action := strings.ToLower(strings.TrimSpace(args.Action))
	switch action {
	case "list":
		return mcpbroker.ManageMCPServersResult{Action: action, Servers: redactMCPServers(h.cfg.AppService.ListMCPServers())}, nil
	case "save":
		enabled := true
		if args.Enabled != nil {
			enabled = *args.Enabled
		}
		list, err := h.cfg.AppService.SaveMCPServer(GlobalMCPServer{
			ID:        strings.TrimSpace(args.ID),
			Name:      strings.TrimSpace(args.Name),
			Transport: strings.TrimSpace(args.Transport),
			Enabled:   enabled,
			Command:   strings.TrimSpace(args.Command),
			Args:      args.Args,
			Env:       args.Env,
			URL:       strings.TrimSpace(args.URL),
			Headers:   args.Headers,
		})
		if err != nil {
			return mcpbroker.ManageMCPServersResult{}, err
		}
		return mcpbroker.ManageMCPServersResult{Action: action, Servers: redactMCPServers(list)}, nil
	case "toggle":
		if args.Enabled == nil {
			return mcpbroker.ManageMCPServersResult{}, errors.New("toggle requires enabled")
		}
		list, err := h.cfg.AppService.ToggleMCPServer(strings.TrimSpace(args.ID), *args.Enabled)
		if err != nil {
			return mcpbroker.ManageMCPServersResult{}, err
		}
		return mcpbroker.ManageMCPServersResult{Action: action, Servers: redactMCPServers(list)}, nil
	case "delete":
		list, err := h.cfg.AppService.DeleteMCPServer(strings.TrimSpace(args.ID))
		if err != nil {
			return mcpbroker.ManageMCPServersResult{}, err
		}
		return mcpbroker.ManageMCPServersResult{Action: action, Servers: redactMCPServers(list)}, nil
	default:
		return mcpbroker.ManageMCPServersResult{}, fmt.Errorf("unknown mcp action %q", args.Action)
	}
}

// handleMCP serves an external Streamable HTTP JSON-RPC 2.0 MCP server so external coding agents can
// inspect, test, and control the live Canary instance.
func (h *CanaryHooks) handleMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeCanaryJSON(w, http.StatusBadRequest, canaryRPCErr(nil, -32700, err.Error()))
		return
	}
	var req struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(body, &req); err != nil || req.JSONRPC != "2.0" || req.Method == "" {
		writeCanaryJSON(w, http.StatusBadRequest, canaryRPCErr(req.ID, -32600, "invalid JSON-RPC 2.0 request"))
		return
	}
	if len(bytes.TrimSpace(req.ID)) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	switch req.Method {
	case "initialize":
		writeCanaryJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result": map[string]any{
				"protocolVersion": mcpbroker.DefaultProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "apexcode-canary-hooks", "version": "0.1.0"},
				"instructions":    "External MCP control & automated testing hooks for a live ApexCode Canary instance.",
			},
		})
	case "ping":
		writeCanaryJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
	case "tools/list":
		writeCanaryJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"tools": canaryMCPTools()}})
	case "tools/call":
		var call struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &call); err != nil || call.Name == "" {
			writeCanaryJSON(w, http.StatusOK, canaryRPCErr(req.ID, -32602, "invalid tools/call params"))
			return
		}
		action := strings.TrimPrefix(call.Name, "canary_")
		res, err := h.executeAction(r.Context(), action, call.Arguments)
		if err != nil {
			writeCanaryJSON(w, http.StatusOK, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"content": []map[string]string{{"type": "text", "text": err.Error()}},
					"isError": true,
				},
			})
			return
		}
		raw, _ := json.Marshal(res)
		writeCanaryJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result": map[string]any{
				"content":           []map[string]string{{"type": "text", "text": string(raw)}},
				"structuredContent": res,
			},
		})
	default:
		writeCanaryJSON(w, http.StatusOK, canaryRPCErr(req.ID, -32601, "method not found: "+req.Method))
	}
}

func canaryMCPTools() []map[string]any {
	obj := func(props map[string]any, req ...string) map[string]any {
		m := map[string]any{"type": "object", "properties": props}
		if len(req) > 0 {
			m["required"] = req
		}
		return m
	}
	return []map[string]any{
		{"name": "canary_health", "description": "Check live ApexCode Canary health, PID, uptime, window and thread counts.", "inputSchema": obj(map[string]any{})},
		{"name": "canary_get_state", "description": "Read full live ApexCode Canary state (prefs, workspaces, windows, threads, MCP servers, harnesses).", "inputSchema": obj(map[string]any{})},
		{"name": "canary_configure_settings", "description": "Patch ApexCode Canary UI preferences live.", "inputSchema": obj(map[string]any{"theme": map[string]any{"type": "string"}, "fontSize": map[string]any{"type": "integer"}, "uiScale": map[string]any{"type": "number"}, "leftSidebarCollapsed": map[string]any{"type": "boolean"}, "rightSidebarCollapsed": map[string]any{"type": "boolean"}})},
		{"name": "canary_manage_window", "description": "Control Canary windows or active workspace (spawn_secondary, focus_window, close_window, detach_thread, redock_thread, set_active_workspace).", "inputSchema": obj(map[string]any{"action": map[string]any{"type": "string"}, "windowId": map[string]any{"type": "string"}, "threadId": map[string]any{"type": "string"}, "workspaceId": map[string]any{"type": "string"}, "title": map[string]any{"type": "string"}}, "action")},
		{"name": "canary_manage_mcp_servers", "description": "List, save, toggle, or delete global MCP servers in Canary.", "inputSchema": obj(map[string]any{"action": map[string]any{"type": "string"}, "id": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"}, "transport": map[string]any{"type": "string"}, "enabled": map[string]any{"type": "boolean"}, "command": map[string]any{"type": "string"}, "url": map[string]any{"type": "string"}}, "action")},
		{"name": "canary_open_file", "description": "Open a local file or directory in an ApexCode Canary File Browser tab (mode: tab | split).", "inputSchema": obj(map[string]any{"path": map[string]any{"type": "string"}, "mode": map[string]any{"type": "string"}, "title": map[string]any{"type": "string"}}, "path")},
		{"name": "canary_list_threads", "description": "List all threads in Canary.", "inputSchema": obj(map[string]any{})},
		{"name": "canary_create_thread", "description": "Create and start an ACP thread in Canary for automated testing.", "inputSchema": obj(map[string]any{"workspaceId": map[string]any{"type": "string"}, "title": map[string]any{"type": "string"}, "harness": map[string]any{"type": "string"}, "cwd": map[string]any{"type": "string"}})},
		{"name": "canary_thread_snapshot", "description": "Read a thread's full event snapshot in Canary.", "inputSchema": obj(map[string]any{"threadId": map[string]any{"type": "string"}}, "threadId")},
		{"name": "canary_eval_js", "description": "Execute JavaScript inside a Canary WebView window (default main) for automated UI testing.", "inputSchema": obj(map[string]any{"windowId": map[string]any{"type": "string"}, "script": map[string]any{"type": "string"}}, "script")},
		{"name": "canary_quit", "description": "Shut down the live Canary instance cleanly.", "inputSchema": obj(map[string]any{})},
	}
}

func decodeCanaryArgs(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	return json.Unmarshal(trimmed, dst)
}

func canaryRPCErr(id json.RawMessage, code int, msg string) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": code, "message": msg},
	}
}

func writeCanaryJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}
