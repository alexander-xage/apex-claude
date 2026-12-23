package shell

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"apex/app/internal/acp"
)

//go:embed claude_sdk_acp.mjs
var claudeSDKBridgeScript []byte

const claudeSDKPackageJSON = "{\"name\":\"apexcode-claude-sdk\",\"private\":true,\"type\":\"module\"}\n"

func ensureNPMDirPackageJSON(dir, pkgName string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	pkgPath := filepath.Join(dir, "package.json")
	if _, err := os.Stat(pkgPath); err != nil {
		payload := fmt.Sprintf("{\"name\":%q,\"private\":true}\n", pkgName)
		if wErr := writeFileAtomic(pkgPath, []byte(payload), 0o644); wErr != nil {
			return fmt.Errorf("write package.json: %w", wErr)
		}
	}
	return nil
}

func codexACPIndexPath(dir string) string {
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "node_modules", "@agentclientprotocol", "codex-acp", "dist", "index.js")
}

func resolveManagedClaudeCLI(installDir string) string {
	if installDir == "" {
		return ""
	}
	binName := "claude"
	var pkgNames []string
	switch runtime.GOOS {
	case "darwin":
		if runtime.GOARCH == "arm64" {
			pkgNames = []string{"claude-agent-sdk-darwin-arm64"}
		} else {
			pkgNames = []string{"claude-agent-sdk-darwin-x64"}
		}
	case "linux":
		if runtime.GOARCH == "arm64" {
			pkgNames = []string{"claude-agent-sdk-linux-arm64", "claude-agent-sdk-linux-arm64-musl"}
		} else {
			pkgNames = []string{"claude-agent-sdk-linux-x64", "claude-agent-sdk-linux-x64-musl"}
		}
	case "windows":
		binName = "claude.exe"
		if runtime.GOARCH == "arm64" {
			pkgNames = []string{"claude-agent-sdk-win32-arm64"}
		} else {
			pkgNames = []string{"claude-agent-sdk-win32-x64"}
		}
	}
	for _, pkg := range pkgNames {
		p := filepath.Join(installDir, "node_modules", "@anthropic-ai", pkg, binName)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func resolveClaudeCLI(installDir string) string {
	// Prefer the version-matched native binary bundled inside @anthropic-ai/claude-agent-sdk
	// so sign-in, auth status, and logout stay consistent with the managed SDK runtime.
	if managed := resolveManagedClaudeCLI(installDir); managed != "" {
		return managed
	}
	if p, err := acp.Resolve("claude", acp.FallbackDirs()); err == nil {
		return p
	}
	return ""
}

func resolveCodexCLI(installDir string) (string, []string) {
	if installDir != "" {
		codexJS := filepath.Join(installDir, "node_modules", "@openai", "codex", "bin", "codex.js")
		if st, err := os.Stat(codexJS); err == nil && !st.IsDir() {
			if nodePath, nErr := acp.Resolve("node", acp.FallbackDirs()); nErr == nil {
				return nodePath, []string{codexJS}
			}
		}
		if managedBin := resolveManagedBin(installDir, filepath.Join("node_modules", ".bin", "codex")); managedBin != "" {
			return managedBin, nil
		}
	}
	if p, err := acp.Resolve("codex", acp.FallbackDirs()); err == nil {
		return p, nil
	}
	return "", nil
}

func claudeSDKEntryPath(dir string) string {
	return filepath.Join(dir, "node_modules", "@anthropic-ai", "claude-agent-sdk", "sdk.mjs")
}

func isClaudeSDKInstalled(dir string) bool {
	if dir == "" {
		return false
	}
	if st, err := os.Stat(claudeSDKEntryPath(dir)); err != nil || st.IsDir() {
		return false
	}
	if st, err := os.Stat(filepath.Join(dir, "claude-sdk-acp.mjs")); err != nil || st.IsDir() {
		return false
	}
	return true
}

func ensureClaudeSDKBridge(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	pkgPath := filepath.Join(dir, "package.json")
	if _, err := os.Stat(pkgPath); err != nil {
		if wErr := writeFileAtomic(pkgPath, []byte(claudeSDKPackageJSON), 0o644); wErr != nil {
			return "", fmt.Errorf("write package.json: %w", wErr)
		}
	}
	bridgePath := filepath.Join(dir, "claude-sdk-acp.mjs")
	if existing, err := os.ReadFile(bridgePath); err != nil || !bytes.Equal(existing, claudeSDKBridgeScript) {
		if wErr := writeFileAtomic(bridgePath, claudeSDKBridgeScript, 0o755); wErr != nil {
			return "", fmt.Errorf("write claude-sdk-acp.mjs: %w", wErr)
		}
	}
	return bridgePath, nil
}

// EventHarnessesChanged broadcasts updated managed harness & multi-account state across windows.
const EventHarnessesChanged = "harnesses:changed"

// Managed harness errors.
var (
	ErrUnknownHarness      = errors.New("unknown harness")
	ErrHarnessNotInstalled = errors.New("harness not installed")
	ErrUnknownAccount      = errors.New("unknown account")
	ErrEmptyAccountLabel   = errors.New("account label cannot be empty")
)

// HarnessAccount is one isolated account profile under a managed harness.
type HarnessAccount struct {
	ID         string `json:"id"`
	Harness    string `json:"harness"`
	Label      string `json:"label"`
	ConfigDir  string `json:"configDir"`
	AuthStatus string `json:"authStatus"` // "ready" | "auth-needed"
	AuthDetail string `json:"authDetail,omitempty"`
	HasAPIKey  bool   `json:"hasApiKey"`
	Active     bool   `json:"active"`
	CreatedAt  string `json:"createdAt"`
}

// ManagedHarnessStatus describes one harness's managed installation, install spec, and accounts.
type ManagedHarnessStatus struct {
	ID              string           `json:"id"`
	Name            string           `json:"name"`
	Badge           string           `json:"badge"`
	InstallKind     string           `json:"installKind"` // "npm" | "binary"
	InstallPackage  string           `json:"installPackage,omitempty"`
	InstallSummary  string           `json:"installSummary"`
	InstallDir      string           `json:"installDir"`
	Installed       bool             `json:"installed"`
	BinPath         string           `json:"binPath,omitempty"`
	Version         string           `json:"version,omitempty"`
	DetectedSource  string           `json:"detectedSource,omitempty"` // for binary-adopt harnesses like agy
	AuthEnvKey      string           `json:"authEnvKey"`
	ActiveAccountID string           `json:"activeAccountId,omitempty"`
	Accounts        []HarnessAccount `json:"accounts"`
}

// SignInResult reports how an interactive account sign-in was launched.
type SignInResult struct {
	Launched bool   `json:"launched"`
	Command  string `json:"command"`
	Detail   string `json:"detail"`
}

type harnessSpec struct {
	id             string
	name           string
	badge          string
	installKind    string // "npm" or "binary"
	npmPackage     string
	binRelPath     string
	defaultArgs    []string
	authEnvKey     string
	signInCmd      string
	sourceBinNames []string
}

var managedHarnessSpecs = []harnessSpec{
	{
		id:             "agy",
		name:           "Antigravity",
		badge:          "AGY",
		installKind:    "binary",
		binRelPath:     "agy",
		defaultArgs:    []string{"acp", "--stdio"},
		authEnvKey:     "ANTIGRAVITY_API_KEY",
		signInCmd:      "agy login",
		sourceBinNames: []string{"agy"},
	},
	{
		id:          "claude",
		name:        "Claude Code",
		badge:       "CLD",
		installKind: "claude-sdk",
		npmPackage:  "@anthropic-ai/claude-agent-sdk",
		binRelPath:  "claude-sdk-acp.mjs",
		authEnvKey:  "ANTHROPIC_API_KEY",
		signInCmd:   "claude auth login",
	},
	{
		id:          "codex",
		name:        "Codex",
		badge:       "CDX",
		installKind: "npm",
		npmPackage:  "@agentclientprotocol/codex-acp",
		binRelPath:  filepath.Join("node_modules", ".bin", "codex-acp"),
		authEnvKey:  "OPENAI_API_KEY",
		signInCmd:   "codex login",
	},
}

func specByID(id string) (harnessSpec, bool) {
	if id == "" {
		id = acp.DefaultAgent
	}
	for _, s := range managedHarnessSpecs {
		if s.id == id {
			return s, true
		}
	}
	return harnessSpec{}, false
}

type persistedAccount struct {
	ID        string `json:"id"`
	Harness   string `json:"harness"`
	Label     string `json:"label"`
	CreatedAt string `json:"createdAt"`
}

type persistedHarnessInstall struct {
	Installed   bool   `json:"installed"`
	BinPath     string `json:"binPath,omitempty"`
	Version     string `json:"version,omitempty"`
	InstalledAt string `json:"installedAt,omitempty"`
}

type harnessRegistryFile struct {
	Version        int                                `json:"version"`
	NextAccountID  int                                `json:"nextAccountId"`
	Installs       map[string]persistedHarnessInstall `json:"installs"`
	ActiveAccounts map[string]string                  `json:"activeAccounts"`
	Accounts       []persistedAccount                 `json:"accounts"`
}

// HarnessManager owns ApexCode-managed harness installations and isolated per-harness account profiles.
type HarnessManager struct {
	stateDir    string
	root        string
	emitter     Emitter
	now         func() time.Time
	runCmd      func(ctx context.Context, name string, args ...string) ([]byte, error)
	openGUI     func(cmd string) error
	probeAuth   func(harnessID, accDir string) (bool, string)
	probeModels func(ctx context.Context, cfg acp.AgentConfig) (*acp.SessionModelState, error)

	mu              sync.Mutex
	nextAccountID   int
	installs        map[string]persistedHarnessInstall
	activeAccounts  map[string]string
	accounts        []persistedAccount
	discoveryCancel context.CancelFunc
	discoveryDone   chan struct{}
}

// NewHarnessManager creates a HarnessManager rooted at <stateDir>/harnesses (or memory-only if stateDir is empty).
func NewHarnessManager(stateDir string, emitter Emitter) *HarnessManager {
	cleanStateDir := strings.TrimSpace(stateDir)
	root := ""
	if cleanStateDir != "" {
		root = filepath.Join(cleanStateDir, "harnesses")
	}
	m := &HarnessManager{
		stateDir:       cleanStateDir,
		root:           root,
		emitter:        emitter,
		now:            time.Now,
		runCmd:         defaultRunCmd,
		openGUI:        defaultLaunchTerminal,
		installs:       map[string]persistedHarnessInstall{},
		activeAccounts: map[string]string{},
	}
	m.probeAuth = m.defaultProbeAccountAuth
	m.load()
	return m
}

func defaultRunCmd(ctx context.Context, name string, args ...string) ([]byte, error) {
	path, err := acp.Resolve(name, acp.FallbackDirs())
	if err != nil {
		if name == "npm" || name == "node" {
			return nil, fmt.Errorf("%s not found (install Node.js from https://nodejs.org or via Homebrew): %w", name, err)
		}
		return nil, err
	}
	var extraDirs []string
	if d := filepath.Dir(path); d != "" && d != "." {
		extraDirs = append(extraDirs, d)
	}
	if nodePath, nErr := acp.Resolve("node", acp.FallbackDirs()); nErr == nil {
		if nd := filepath.Dir(nodePath); nd != "" && nd != "." {
			extraDirs = append(extraDirs, nd)
		}
	}
	cmd := exec.CommandContext(ctx, path, args...)
	hideWindow(cmd)
	cmd.Env = append(acp.EnrichedEnviron(extraDirs...), "CI=1", "NO_COLOR=1")
	return cmd.CombinedOutput()
}

func defaultLaunchTerminal(shellCmd string) error {
	switch runtime.GOOS {
	case "darwin":
		escaped := strings.ReplaceAll(shellCmd, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, `"`, `\"`)
		script := fmt.Sprintf(`tell application "Terminal"
activate
do script "%s"
end tell`, escaped)
		return exec.Command("osascript", "-e", script).Start()
	case "windows":
		shellExe := "powershell.exe"
		if p, err := exec.LookPath("pwsh"); err == nil {
			shellExe = p
		}
		encoded := encodePowerShellCommand(shellCmd)
		launcher := fmt.Sprintf("Start-Process -FilePath %s -ArgumentList @('-NoExit','-EncodedCommand','%s')", psQuote(shellExe), encoded)
		cmd := exec.Command(shellExe, "-NoProfile", "-WindowStyle", "Hidden", "-Command", launcher)
		hideWindow(cmd)
		return cmd.Start()
	default:
		return fmt.Errorf("automatic terminal launch is supported on macOS and Windows; run the command in your terminal")
	}
}

func encodePowerShellCommand(script string) string {
	u16 := utf16.Encode([]rune(script))
	buf := make([]byte, len(u16)*2)
	for i, v := range u16 {
		buf[i*2] = byte(v)
		buf[i*2+1] = byte(v >> 8)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

func resolveManagedBin(dir, relPath string) string {
	if dir == "" || relPath == "" {
		return ""
	}
	base := filepath.Join(dir, relPath)
	candidates := []string{base}
	if runtime.GOOS == "windows" && filepath.Ext(base) == "" {
		// Prefer executable extensions on Windows (.cmd for npm shims, .exe for native binaries).
		candidates = []string{base + ".exe", base + ".cmd", base + ".bat", base}
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func (m *HarnessManager) downloadManagedBinary(ctx context.Context, spec harnessSpec, dir string) error {
	if spec.id != "agy" {
		return fmt.Errorf("%s binary not found; provide a local path to install", spec.id)
	}
	if runtime.GOOS == "windows" {
		// Remove any existing agy.exe in the managed folder so the official installer performs a fresh install.
		_ = os.Remove(filepath.Join(dir, "agy.exe"))
		shellExe := "powershell.exe"
		if p, err := exec.LookPath("pwsh"); err == nil {
			shellExe = p
		}
		psScript := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$tmp = Join-Path $env:TEMP ('agy-install-' + [guid]::NewGuid().ToString('N') + '.ps1')
try {
  Invoke-WebRequest -UseBasicParsing -Uri 'https://antigravity.google/cli/install.ps1' -OutFile $tmp
  & $tmp -d %s
} finally {
  Remove-Item -LiteralPath $tmp -Force -ErrorAction SilentlyContinue
}`, psQuote(dir))
		out, err := m.runCmd(ctx, shellExe, "-NoProfile", "-ExecutionPolicy", "Bypass", "-EncodedCommand", encodePowerShellCommand(psScript))
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if msg != "" {
				return fmt.Errorf("Antigravity CLI install failed: %w (%s)", err, msg)
			}
			return fmt.Errorf("Antigravity CLI install failed: %w", err)
		}
		return nil
	}
	cmdStr := fmt.Sprintf("curl -fsSL https://antigravity.google/cli/install.sh | bash -s -- --dir %s", shellQuote(dir))
	out, err := m.runCmd(ctx, "sh", "-c", cmdStr)
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("Antigravity CLI install failed: %w (%s)", err, msg)
		}
		return fmt.Errorf("Antigravity CLI install failed: %w", err)
	}
	return nil
}

func (m *HarnessManager) registryPath() string {
	if m.root == "" {
		return ""
	}
	return filepath.Join(m.root, "registry.json")
}

func (m *HarnessManager) installDir(harnessID string) string {
	if m.root == "" {
		return ""
	}
	return filepath.Join(m.root, "bin", harnessID)
}

func (m *HarnessManager) accountDir(harnessID, accountID string) string {
	if m.root == "" {
		return ""
	}
	return filepath.Join(m.root, "accounts", harnessID, accountID)
}

func (m *HarnessManager) resolveAccountDir(harnessID, accountID string) string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if accountID == "" {
		accountID = m.activeAccounts[harnessID]
	}
	if accountID == "" {
		return ""
	}
	for _, a := range m.accounts {
		if a.Harness == harnessID && a.ID == accountID {
			return m.accountDir(harnessID, a.ID)
		}
	}
	return ""
}

func (m *HarnessManager) load() {
	p := m.registryPath()
	if p == "" {
		return
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var f harnessRegistryFile
	if err := json.Unmarshal(data, &f); err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextAccountID = f.NextAccountID
	if f.Installs != nil {
		m.installs = f.Installs
	}
	if f.ActiveAccounts != nil {
		m.activeAccounts = f.ActiveAccounts
	}
	m.accounts = f.Accounts
}

func (m *HarnessManager) saveLocked() error {
	p := m.registryPath()
	if p == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f := harnessRegistryFile{
		Version:        1,
		NextAccountID:  m.nextAccountID,
		Installs:       m.installs,
		ActiveAccounts: m.activeAccounts,
		Accounts:       m.accounts,
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func (m *HarnessManager) emitChanged() {
	if m.emitter != nil {
		m.emitter.Emit(EventHarnessesChanged, m.ListHarnesses())
	}
}

func (m *HarnessManager) emitChangedWith(list []ManagedHarnessStatus) {
	if m.emitter != nil {
		m.emitter.Emit(EventHarnessesChanged, list)
	}
}

// ListHarnesses returns the managed install state and account profiles for every supported harness.
// Snapshots registry state under m.mu and runs filesystem/CLI probes outside the lock so concurrent
// ResolveLaunch / ListModels / swarm-watcher callers are never blocked by subprocess probes.
func (m *HarnessManager) ListHarnesses() []ManagedHarnessStatus {
	m.mu.Lock()
	installs := make(map[string]persistedHarnessInstall, len(m.installs))
	for k, v := range m.installs {
		installs[k] = v
	}
	activeAccounts := make(map[string]string, len(m.activeAccounts))
	for k, v := range m.activeAccounts {
		activeAccounts[k] = v
	}
	allAccounts := append([]persistedAccount(nil), m.accounts...)
	probeAuth := m.probeAuth
	m.mu.Unlock()

	out := make([]ManagedHarnessStatus, 0, len(managedHarnessSpecs))
	for _, spec := range managedHarnessSpecs {
		dir := m.installDir(spec.id)
		rec := installs[spec.id]
		binPath := rec.BinPath
		if binPath != "" {
			if st, err := os.Stat(binPath); err != nil || st.IsDir() {
				binPath = ""
			}
		}
		if binPath == "" && dir != "" {
			binPath = resolveManagedBin(dir, spec.binRelPath)
		}
		installed := false
		if spec.installKind == "claude-sdk" {
			installed = isClaudeSDKInstalled(dir)
			if installed {
				binPath = filepath.Join(dir, spec.binRelPath)
			}
		} else if binPath != "" {
			if st, err := os.Stat(binPath); err == nil && !st.IsDir() {
				installed = true
			}
		}

		detectedSrc := ""
		if spec.installKind == "binary" {
			for _, name := range spec.sourceBinNames {
				if p, err := acp.Resolve(name, acp.FallbackDirs()); err == nil {
					detectedSrc = p
					break
				}
			}
		}

		installSummary := fmt.Sprintf("npm install --prefix %q %s", dir, spec.npmPackage)
		if spec.installKind == "claude-sdk" {
			installSummary = fmt.Sprintf("npm install --prefix %q %s + Claude Agent SDK ACP bridge", dir, spec.npmPackage)
		} else if spec.installKind == "binary" {
			targetBin := filepath.Join(dir, spec.binRelPath)
			if runtime.GOOS == "windows" && filepath.Ext(targetBin) == "" {
				targetBin += ".exe"
			}
			if detectedSrc != "" {
				installSummary = fmt.Sprintf("Copy %s into %s", detectedSrc, targetBin)
			} else if runtime.GOOS == "windows" {
				installSummary = fmt.Sprintf("Download & install Antigravity CLI (agy.exe) into %s via https://antigravity.google/cli/install.ps1", dir)
			} else {
				installSummary = fmt.Sprintf("Download & install Antigravity CLI (agy) into %s via https://antigravity.google/cli/install.sh", dir)
			}
		}

		activeID := activeAccounts[spec.id]
		var specAccounts []persistedAccount
		for _, a := range allAccounts {
			if a.Harness == spec.id {
				specAccounts = append(specAccounts, a)
			}
		}
		accounts := make([]HarnessAccount, 0, len(specAccounts))
		for _, a := range specAccounts {
			accDir := m.accountDir(spec.id, a.ID)
			hasKey := accountHasAPIKey(accDir)
			status := "auth-needed"
			authDetail := ""
			if hasKey {
				status = "ready"
				authDetail = "api key"
			} else if probeAuth != nil {
				if ok, detail := probeAuth(spec.id, accDir); ok {
					status = "ready"
					authDetail = detail
				}
			}
			accounts = append(accounts, HarnessAccount{
				ID:         a.ID,
				Harness:    a.Harness,
				Label:      a.Label,
				ConfigDir:  accDir,
				AuthStatus: status,
				AuthDetail: authDetail,
				HasAPIKey:  hasKey,
				Active:     a.ID == activeID,
				CreatedAt:  a.CreatedAt,
			})
		}

		out = append(out, ManagedHarnessStatus{
			ID:              spec.id,
			Name:            spec.name,
			Badge:           spec.badge,
			InstallKind:     spec.installKind,
			InstallPackage:  spec.npmPackage,
			InstallSummary:  installSummary,
			InstallDir:      dir,
			Installed:       installed,
			BinPath:         binPath,
			Version:         rec.Version,
			DetectedSource:  detectedSrc,
			AuthEnvKey:      spec.authEnvKey,
			ActiveAccountID: activeID,
			Accounts:        accounts,
		})
	}
	return out
}

// AgentInfos maps managed harness status to the AgentInfo roster used by SessionManager and the frontend.
func (m *HarnessManager) AgentInfos() []AgentInfo {
	statuses := m.ListHarnesses()
	out := make([]AgentInfo, 0, len(statuses))
	for _, s := range statuses {
		// Honor dev override env var if set.
		if strings.TrimSpace(os.Getenv(acp.OverrideEnv(s.ID))) != "" ||
			(s.ID == acp.DefaultAgent && strings.TrimSpace(os.Getenv(acp.EnvCommandOverride)) != "") {
			cfg, err := acp.Lookup(s.ID)
			info := AgentInfo{ID: s.ID, Name: s.Name, Badge: s.Badge, Available: err == nil, Detail: cfg.Command}
			if err != nil {
				info.Detail = err.Error()
			}
			out = append(out, info)
			continue
		}
		detail := s.BinPath
		if !s.Installed {
			detail = "not installed — install in Settings → Harnesses"
		}
		out = append(out, AgentInfo{
			ID:        s.ID,
			Name:      s.Name,
			Badge:     s.Badge,
			Available: s.Installed,
			Detail:    detail,
		})
	}
	return out
}

// InstallHarness installs (or updates) one managed harness after explicit user permission.
func (m *HarnessManager) InstallHarness(ctx context.Context, id, sourcePath string) (ManagedHarnessStatus, error) {
	spec, ok := specByID(id)
	if !ok {
		return ManagedHarnessStatus{}, fmt.Errorf("%w: %q", ErrUnknownHarness, id)
	}
	dir := m.installDir(spec.id)
	if dir == "" {
		return ManagedHarnessStatus{}, errors.New("harness manager has no state directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ManagedHarnessStatus{}, fmt.Errorf("create harness dir: %w", err)
	}

	var binPath string
	switch spec.installKind {
	case "claude-sdk":
		if _, err := ensureClaudeSDKBridge(dir); err != nil {
			return ManagedHarnessStatus{}, fmt.Errorf("prepare claude-sdk bridge: %w", err)
		}
		out, err := m.runCmd(ctx, "npm", "install", "--prefix", dir, "--no-audit", "--no-fund", spec.npmPackage)
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if msg != "" {
				return ManagedHarnessStatus{}, fmt.Errorf("npm install %s failed: %w (%s)", spec.npmPackage, err, msg)
			}
			return ManagedHarnessStatus{}, fmt.Errorf("npm install %s failed: %w", spec.npmPackage, err)
		}
		if st, err := os.Stat(claudeSDKEntryPath(dir)); err != nil || st.IsDir() {
			return ManagedHarnessStatus{}, fmt.Errorf("installed package missing SDK entry %s", claudeSDKEntryPath(dir))
		}
		bridgePath, err := ensureClaudeSDKBridge(dir)
		if err != nil {
			return ManagedHarnessStatus{}, fmt.Errorf("install claude-sdk bridge: %w", err)
		}
		binPath = bridgePath
	case "npm":
		if err := ensureNPMDirPackageJSON(dir, "apexcode-"+spec.id); err != nil {
			return ManagedHarnessStatus{}, fmt.Errorf("prepare %s package.json: %w", spec.id, err)
		}
		out, err := m.runCmd(ctx, "npm", "install", "--prefix", dir, "--no-audit", "--no-fund", spec.npmPackage)
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if msg != "" {
				return ManagedHarnessStatus{}, fmt.Errorf("npm install %s failed: %w (%s)", spec.npmPackage, err, msg)
			}
			return ManagedHarnessStatus{}, fmt.Errorf("npm install %s failed: %w", spec.npmPackage, err)
		}
		binPath = resolveManagedBin(dir, spec.binRelPath)
		if binPath == "" {
			return ManagedHarnessStatus{}, fmt.Errorf("installed package missing binary under %s", filepath.Join(dir, spec.binRelPath))
		}
	case "binary":
		src := strings.TrimSpace(sourcePath)
		if src == "" {
			for _, name := range spec.sourceBinNames {
				if p, err := acp.Resolve(name, acp.FallbackDirs()); err == nil {
					src = p
					break
				}
			}
		}
		if src != "" {
			dest := filepath.Join(dir, spec.binRelPath)
			if runtime.GOOS == "windows" && filepath.Ext(dest) == "" {
				if ext := filepath.Ext(src); ext != "" {
					dest += ext
				}
			}
			if err := copyExecutableAtomic(src, dest); err != nil {
				return ManagedHarnessStatus{}, fmt.Errorf("copy %s binary: %w", spec.id, err)
			}
			binPath = dest
		} else {
			if err := m.downloadManagedBinary(ctx, spec, dir); err != nil {
				return ManagedHarnessStatus{}, err
			}
			binPath = resolveManagedBin(dir, spec.binRelPath)
			if binPath == "" {
				return ManagedHarnessStatus{}, fmt.Errorf("%s installer completed but binary was not found in %s", spec.id, dir)
			}
		}
	default:
		return ManagedHarnessStatus{}, fmt.Errorf("unsupported install kind %q", spec.installKind)
	}

	ver := probeBinaryVersion(ctx, binPath)

	m.mu.Lock()
	m.installs[spec.id] = persistedHarnessInstall{
		Installed:   true,
		BinPath:     binPath,
		Version:     ver,
		InstalledAt: m.now().UTC().Format(time.RFC3339),
	}
	// Ensure at least one default account exists so the user can sign in right away.
	hasAcc := false
	for _, a := range m.accounts {
		if a.Harness == spec.id {
			hasAcc = true
			break
		}
	}
	if !hasAcc {
		m.nextAccountID++
		accID := fmt.Sprintf("acc-%d", m.nextAccountID)
		_ = os.MkdirAll(m.accountDir(spec.id, accID), 0o700)
		m.accounts = append(m.accounts, persistedAccount{
			ID:        accID,
			Harness:   spec.id,
			Label:     "Default",
			CreatedAt: m.now().UTC().Format(time.RFC3339),
		})
		m.activeAccounts[spec.id] = accID
	}
	_ = m.saveLocked()
	m.mu.Unlock()

	list := m.ListHarnesses()
	m.emitChangedWith(list)
	for _, s := range list {
		if s.ID == spec.id {
			return s, nil
		}
	}
	return ManagedHarnessStatus{}, fmt.Errorf("%w: %q", ErrUnknownHarness, id)
}

// UninstallHarness removes the managed binary directory for one harness (accounts are preserved).
func (m *HarnessManager) UninstallHarness(id string) error {
	spec, ok := specByID(id)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownHarness, id)
	}
	dir := m.installDir(spec.id)
	if dir != "" {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("remove harness dir: %w", err)
		}
	}
	m.mu.Lock()
	delete(m.installs, spec.id)
	_ = m.saveLocked()
	m.mu.Unlock()
	m.emitChanged()
	return nil
}

// AddAccount creates a new isolated account profile under harnessID and makes it active if none is active.
func (m *HarnessManager) AddAccount(harnessID, label string) (HarnessAccount, error) {
	spec, ok := specByID(harnessID)
	if !ok {
		return HarnessAccount{}, fmt.Errorf("%w: %q", ErrUnknownHarness, harnessID)
	}
	label = strings.TrimSpace(label)
	if label == "" {
		return HarnessAccount{}, ErrEmptyAccountLabel
	}

	m.mu.Lock()
	m.nextAccountID++
	accID := fmt.Sprintf("acc-%d", m.nextAccountID)
	accDir := m.accountDir(spec.id, accID)
	if accDir != "" {
		if err := os.MkdirAll(accDir, 0o700); err != nil {
			m.mu.Unlock()
			return HarnessAccount{}, fmt.Errorf("create account dir: %w", err)
		}
	}
	rec := persistedAccount{
		ID:        accID,
		Harness:   spec.id,
		Label:     label,
		CreatedAt: m.now().UTC().Format(time.RFC3339),
	}
	m.accounts = append(m.accounts, rec)
	if m.activeAccounts[spec.id] == "" {
		m.activeAccounts[spec.id] = accID
	}
	active := m.activeAccounts[spec.id] == accID
	_ = m.saveLocked()
	m.mu.Unlock()

	m.emitChanged()
	return HarnessAccount{
		ID:         rec.ID,
		Harness:    rec.Harness,
		Label:      rec.Label,
		ConfigDir:  accDir,
		AuthStatus: "auth-needed",
		Active:     active,
		CreatedAt:  rec.CreatedAt,
	}, nil
}

// SetActiveAccount sets the default account profile used when launching threads for harnessID.
func (m *HarnessManager) SetActiveAccount(harnessID, accountID string) error {
	spec, ok := specByID(harnessID)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownHarness, harnessID)
	}
	m.mu.Lock()
	found := false
	for _, a := range m.accounts {
		if a.Harness == spec.id && a.ID == accountID {
			found = true
			break
		}
	}
	if !found {
		m.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrUnknownAccount, accountID)
	}
	m.activeAccounts[spec.id] = accountID
	_ = m.saveLocked()
	m.mu.Unlock()
	m.emitChanged()
	m.emitModels()
	return nil
}

// RemoveAccount deletes an account profile and its isolated config directory.
func (m *HarnessManager) RemoveAccount(harnessID, accountID string) error {
	spec, ok := specByID(harnessID)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownHarness, harnessID)
	}
	m.mu.Lock()
	idx := -1
	for i, a := range m.accounts {
		if a.Harness == spec.id && a.ID == accountID {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrUnknownAccount, accountID)
	}
	m.accounts = append(m.accounts[:idx], m.accounts[idx+1:]...)
	if m.activeAccounts[spec.id] == accountID {
		next := ""
		for _, a := range m.accounts {
			if a.Harness == spec.id {
				next = a.ID
				break
			}
		}
		if next == "" {
			delete(m.activeAccounts, spec.id)
		} else {
			m.activeAccounts[spec.id] = next
		}
	}
	accDir := m.accountDir(spec.id, accountID)
	_ = m.saveLocked()
	m.mu.Unlock()

	if accDir != "" {
		if spec.id == "claude" {
			logoutClaudeAccount(m.installDir("claude"), accDir)
		}
		_ = os.RemoveAll(accDir)
	}
	m.emitChanged()
	return nil
}

// SetAccountAPIKey saves (or clears when value is empty) an account-scoped API key in <accountDir>/env.json (0600).
func (m *HarnessManager) SetAccountAPIKey(harnessID, accountID, value string) error {
	spec, ok := specByID(harnessID)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownHarness, harnessID)
	}
	m.mu.Lock()
	found := false
	for _, a := range m.accounts {
		if a.Harness == spec.id && a.ID == accountID {
			found = true
			break
		}
	}
	accDir := m.accountDir(spec.id, accountID)
	m.mu.Unlock()
	if !found {
		return fmt.Errorf("%w: %q", ErrUnknownAccount, accountID)
	}
	if accDir == "" {
		return errors.New("account directory unavailable")
	}
	if err := os.MkdirAll(accDir, 0o700); err != nil {
		return err
	}
	envPath := filepath.Join(accDir, "env.json")
	value = strings.TrimSpace(value)
	if value == "" {
		_ = os.Remove(envPath)
	} else {
		envMap := map[string]string{spec.authEnvKey: value}
		if spec.id == "agy" {
			envMap["GEMINI_API_KEY"] = value
		}
		payload, err := json.Marshal(envMap)
		if err != nil {
			return err
		}
		if err := os.WriteFile(envPath, payload, 0o600); err != nil {
			return err
		}
	}
	m.emitChanged()
	return nil
}

// LaunchAccountSignIn builds the isolated sign-in command for an account and opens a terminal on macOS.
func (m *HarnessManager) LaunchAccountSignIn(harnessID, accountID string) (SignInResult, error) {
	spec, ok := specByID(harnessID)
	if !ok {
		return SignInResult{}, fmt.Errorf("%w: %q", ErrUnknownHarness, harnessID)
	}
	m.mu.Lock()
	found := false
	for _, a := range m.accounts {
		if a.Harness == spec.id && a.ID == accountID {
			found = true
			break
		}
	}
	accDir := m.accountDir(spec.id, accountID)
	binPath := m.installs[spec.id].BinPath
	m.mu.Unlock()
	if !found {
		return SignInResult{}, fmt.Errorf("%w: %q", ErrUnknownAccount, accountID)
	}
	if binPath != "" {
		if st, err := os.Stat(binPath); err != nil || st.IsDir() {
			binPath = ""
		}
	}
	if accDir != "" {
		_ = os.MkdirAll(accDir, 0o700)
	}
	fullCmd := buildSignInCommand(spec, m.installDir(spec.id), binPath, accDir)

	if err := m.openGUI(fullCmd); err != nil {
		return SignInResult{
			Launched: false,
			Command:  fullCmd,
			Detail:   err.Error(),
		}, nil
	}
	detail := "Opened Terminal for interactive sign-in"
	if runtime.GOOS == "windows" {
		detail = "Opened PowerShell for interactive sign-in"
	}
	return SignInResult{
		Launched: true,
		Command:  fullCmd,
		Detail:   detail,
	}, nil
}

// ResolveLaunch resolves the managed binary and account-isolated environment for spawning an ACP session.
func (m *HarnessManager) ResolveLaunch(harnessID, accountID string) (acp.AgentConfig, error) {
	spec, ok := specByID(harnessID)
	if !ok {
		return acp.AgentConfig{}, fmt.Errorf("%w: %q", acp.ErrUnknownAgent, harnessID)
	}
	// Honor dev/test override env vars first.
	if strings.TrimSpace(os.Getenv(acp.OverrideEnv(spec.id))) != "" ||
		(spec.id == acp.DefaultAgent && strings.TrimSpace(os.Getenv(acp.EnvCommandOverride)) != "") {
		return acp.Lookup(spec.id)
	}

	m.mu.Lock()
	rec := m.installs[spec.id]
	binPath := rec.BinPath
	if binPath == "" && m.root != "" {
		binPath = resolveManagedBin(m.installDir(spec.id), spec.binRelPath)
	}
	if accountID == "" {
		accountID = m.activeAccounts[spec.id]
	}
	var accDir string
	if accountID != "" {
		for _, a := range m.accounts {
			if a.Harness == spec.id && a.ID == accountID {
				accDir = m.accountDir(spec.id, a.ID)
				break
			}
		}
	}
	m.mu.Unlock()

	if spec.installKind == "claude-sdk" {
		dir := m.installDir(spec.id)
		if !isClaudeSDKInstalled(dir) {
			return acp.AgentConfig{}, fmt.Errorf("%w: %s (install @anthropic-ai/claude-agent-sdk in Settings → Models)", ErrHarnessNotInstalled, spec.name)
		}
		bridgePath, err := ensureClaudeSDKBridge(dir)
		if err != nil {
			return acp.AgentConfig{}, fmt.Errorf("refresh claude-sdk bridge: %w", err)
		}
		nodePath, err := acp.Resolve("node", acp.FallbackDirs())
		if err != nil {
			return acp.AgentConfig{}, fmt.Errorf("node runtime not found for Claude Agent SDK: %w", err)
		}
		env := accountEnvPairs(spec.id, accDir)
		accEnv := readAccountEnvFile(accDir)
		if len(accEnv) > 0 {
			env = append(env, "APEXCODE_EXPLICIT_API_KEY=1")
			for k, v := range accEnv {
				env = append(env, k+"="+v)
			}
		}
		args := append([]string{bridgePath}, spec.defaultArgs...)
		args = append(args, accountArgs(spec.id, accDir)...)
		return acp.AgentConfig{
			ID:      spec.id,
			Name:    spec.name,
			Badge:   spec.badge,
			Command: nodePath,
			Args:    args,
			Env:     env,
		}, nil
	}

	if binPath == "" {
		return acp.AgentConfig{}, fmt.Errorf("%w: %s (install it in Settings → Harnesses)", ErrHarnessNotInstalled, spec.name)
	}
	if _, err := os.Stat(binPath); err != nil {
		return acp.AgentConfig{}, fmt.Errorf("%w: %s (%v)", ErrHarnessNotInstalled, spec.name, err)
	}

	env := accountEnvPairs(spec.id, accDir)
	accEnv := readAccountEnvFile(accDir)
	if len(accEnv) > 0 {
		env = append(env, "APEXCODE_EXPLICIT_API_KEY=1")
		for k, v := range accEnv {
			env = append(env, k+"="+v)
		}
	}
	if spec.id == "agy" {
		if v := strings.TrimSpace(accEnv["ANTIGRAVITY_API_KEY"]); v != "" && strings.TrimSpace(accEnv["GEMINI_API_KEY"]) == "" {
			env = append(env, "GEMINI_API_KEY="+v)
		}
	}
	if spec.id == "codex" {
		if indexJS := codexACPIndexPath(m.installDir(spec.id)); indexJS != "" {
			if st, err := os.Stat(indexJS); err == nil && !st.IsDir() {
				if nodePath, nErr := acp.Resolve("node", acp.FallbackDirs()); nErr == nil {
					args := append([]string{indexJS}, spec.defaultArgs...)
					args = append(args, accountArgs(spec.id, accDir)...)
					return acp.AgentConfig{
						ID:      spec.id,
						Name:    spec.name,
						Badge:   spec.badge,
						Command: nodePath,
						Args:    args,
						Env:     env,
					}, nil
				}
			}
		}
	}
	args := append([]string(nil), spec.defaultArgs...)
	args = append(args, accountArgs(spec.id, accDir)...)
	return acp.AgentConfig{
		ID:      spec.id,
		Name:    spec.name,
		Badge:   spec.badge,
		Command: binPath,
		Args:    args,
		Env:     env,
	}, nil
}

func accountEnvPairs(harnessID, accDir string) []string {
	if harnessID == "claude" {
		env := []string{
			"CLAUDE_CODE_ENTRYPOINT=apexcode",
			"CLAUDE_CODE_EXPERIMENTAL_AGENT_TEAMS=1",
		}
		if accDir != "" {
			env = append(env, "CLAUDE_CONFIG_DIR="+accDir)
		}
		return env
	}
	if accDir == "" {
		return nil
	}
	switch harnessID {
	case "codex":
		return []string{"CODEX_HOME=" + accDir}
	case "agy":
		return nil
	default:
		return []string{"XDG_CONFIG_HOME=" + accDir}
	}
}

// logoutClaudeAccount runs a bounded best-effort `claude auth logout` for accDir so macOS Keychain
// entries keyed by CLAUDE_CONFIG_DIR are cleaned up when an account is removed.
func logoutClaudeAccount(installDir, accDir string) {
	claudePath := resolveClaudeCLI(installDir)
	if claudePath == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, claudePath, "auth", "logout")
	hideWindow(cmd)
	cmd.Env = append(acp.EnrichedEnviron(filepath.Dir(claudePath)), "CLAUDE_CONFIG_DIR="+accDir, "NO_COLOR=1")
	_ = cmd.Run()
}

func accountArgs(harnessID, accDir string) []string {
	if accDir == "" {
		return nil
	}
	if harnessID == "agy" {
		return []string{
			"--gemini-dir", accDir,
			"--app-data-dir", "antigravity-cli",
		}
	}
	return nil
}

func agySupportsTopLevelLogin(binPath string) bool {
	binPath = strings.TrimSpace(binPath)
	if binPath == "" {
		return true
	}
	resolved, err := acp.Resolve(binPath, acp.FallbackDirs())
	if err != nil {
		// Binary isn't resolvable locally yet; default to modern `agy login`.
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, resolved, "login", "--help")
	hideWindow(cmd)
	cmd.Env = append(acp.EnrichedEnviron(filepath.Dir(resolved)), "CI=1", "NO_COLOR=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return false
	}
	low := strings.ToLower(string(out))
	return strings.Contains(low, "--status") || strings.Contains(low, "sign in")
}

func buildSignInCommand(spec harnessSpec, installDir, binPath, accDir string) string {
	if runtime.GOOS == "windows" {
		return buildWindowsSignInCommand(spec, installDir, binPath, accDir)
	}
	switch spec.id {
	case "agy":
		bin := binPath
		if bin == "" && installDir != "" {
			bin = resolveManagedBin(installDir, spec.binRelPath)
		}
		if bin == "" {
			if p, err := acp.Resolve("agy", acp.FallbackDirs()); err == nil {
				bin = p
			} else {
				bin = "agy"
			}
		}
		// Modern Antigravity CLI (>= 1.5.28) uses top-level `agy login` for unified Google OAuth;
		// `agy acp --login` refuses whenever an existing unified Google session is active.
		if agySupportsTopLevelLogin(bin) {
			if bin == "agy" {
				return "agy login"
			}
			return shellQuote(bin) + " login"
		}
		// Legacy fallback for pre-1.5.28 agy binaries without `agy login`.
		args := []string{shellQuote(bin), "acp"}
		if accDir != "" {
			args = append(args,
				"--gemini-dir", shellQuote(accDir),
				"--app-data-dir", "antigravity-cli",
			)
		}
		args = append(args, "--login")
		return strings.Join(args, " ")

	case "claude":
		// Official Claude Code auth: CLAUDE_CONFIG_DIR=<dir> claude auth login
		cmd := "npx -y @anthropic-ai/claude-code auth login"
		if cli := resolveClaudeCLI(installDir); cli != "" {
			cmd = shellQuote(cli) + " auth login"
		} else if npxPath, err := acp.Resolve("npx", acp.FallbackDirs()); err == nil {
			cmd = shellQuote(npxPath) + " -y @anthropic-ai/claude-code auth login"
		}
		if accDir != "" {
			return fmt.Sprintf("CLAUDE_CONFIG_DIR=%s %s", shellQuote(accDir), cmd)
		}
		return cmd

	case "codex":
		// Official Codex CLI auth: CODEX_HOME=<dir> codex login (preferring the bundled @openai/codex inside managed codex-acp).
		cmd := "npx -y @openai/codex login"
		if cliBin, cliArgs := resolveCodexCLI(installDir); cliBin != "" {
			parts := make([]string, 0, len(cliArgs)+2)
			parts = append(parts, shellQuote(cliBin))
			for _, a := range cliArgs {
				parts = append(parts, shellQuote(a))
			}
			parts = append(parts, "login")
			cmd = strings.Join(parts, " ")
		} else if npxPath, err := acp.Resolve("npx", acp.FallbackDirs()); err == nil {
			cmd = shellQuote(npxPath) + " -y @openai/codex login"
		}
		if accDir != "" {
			return fmt.Sprintf("CODEX_HOME=%s %s", shellQuote(accDir), cmd)
		}
		return cmd

	default:
		return spec.signInCmd
	}
}

func buildWindowsSignInCommand(spec harnessSpec, installDir, binPath, accDir string) string {
	switch spec.id {
	case "agy":
		bin := binPath
		if bin == "" && installDir != "" {
			bin = resolveManagedBin(installDir, spec.binRelPath)
		}
		if bin == "" {
			if p, err := acp.Resolve("agy", acp.FallbackDirs()); err == nil {
				bin = p
			} else {
				bin = "agy"
			}
		}
		if agySupportsTopLevelLogin(bin) {
			if bin == "agy" {
				return "agy login"
			}
			return "& " + psQuote(bin) + " login"
		}
		args := []string{"&", psQuote(bin), "acp"}
		if accDir != "" {
			args = append(args,
				"--gemini-dir", psQuote(accDir),
				"--app-data-dir", "antigravity-cli",
			)
		}
		args = append(args, "--login")
		return strings.Join(args, " ")

	case "claude":
		cmd := "npx -y @anthropic-ai/claude-code auth login"
		if cli := resolveClaudeCLI(installDir); cli != "" {
			cmd = "& " + psQuote(cli) + " auth login"
		} else if npxPath, err := acp.Resolve("npx", acp.FallbackDirs()); err == nil {
			cmd = "& " + psQuote(npxPath) + " -y @anthropic-ai/claude-code auth login"
		}
		if accDir != "" {
			return fmt.Sprintf("$env:CLAUDE_CONFIG_DIR=%s; %s", psQuote(accDir), cmd)
		}
		return cmd

	case "codex":
		cmd := "npx -y @openai/codex login"
		if cliBin, cliArgs := resolveCodexCLI(installDir); cliBin != "" {
			parts := make([]string, 0, len(cliArgs)+3)
			parts = append(parts, "&", psQuote(cliBin))
			for _, a := range cliArgs {
				parts = append(parts, psQuote(a))
			}
			parts = append(parts, "login")
			cmd = strings.Join(parts, " ")
		} else if npxPath, err := acp.Resolve("npx", acp.FallbackDirs()); err == nil {
			cmd = "& " + psQuote(npxPath) + " -y @openai/codex login"
		}
		if accDir != "" {
			return fmt.Sprintf("$env:CODEX_HOME=%s; %s", psQuote(accDir), cmd)
		}
		return cmd

	default:
		return spec.signInCmd
	}
}

func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func readAccountEnvFile(accDir string) map[string]string {
	if accDir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(accDir, "env.json"))
	if err != nil {
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal(data, &m); err != nil {
		return nil
	}
	return m
}

func accountHasAPIKey(accDir string) bool {
	for _, v := range readAccountEnvFile(accDir) {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

func (m *HarnessManager) defaultProbeAccountAuth(harnessID, accDir string) (bool, string) {
	if accDir == "" {
		return false, ""
	}
	installDir := m.installDir(harnessID)
	switch harnessID {
	case "agy":
		m.mu.Lock()
		recBin := m.installs["agy"].BinPath
		agyAccCount := 0
		for _, a := range m.accounts {
			if a.Harness == "agy" {
				agyAccCount++
			}
		}
		m.mu.Unlock()
		if recBin != "" {
			if st, err := os.Stat(recBin); err != nil || st.IsDir() {
				recBin = ""
			}
		}
		if recBin == "" {
			recBin = resolveManagedBin(installDir, "agy")
		}
		ok, detail, unified := probeAgyAuthDetailed(recBin, accDir)
		if ok && unified && agyAccCount > 1 {
			return true, detail + " (shared Google login)"
		}
		return ok, detail
	case "claude":
		return probeClaudeAuthWithDir(installDir, accDir)
	case "codex":
		return probeCodexAuthWithDir(installDir, accDir)
	default:
		return false, ""
	}
}

func probeAgyAuth(accDir string) (bool, string) {
	return probeAgyAuthWithBin("", accDir)
}

func probeAgyAuthWithBin(binPath, accDir string) (bool, string) {
	ok, detail, _ := probeAgyAuthDetailed(binPath, accDir)
	return ok, detail
}

func probeAgyAuthDetailed(binPath, accDir string) (ok bool, detail string, unified bool) {
	// Per-account Antigravity ACP auth state written by legacy `agy acp --login`.
	statePath := filepath.Join(accDir, "antigravity-cli", "cache", "acp-auth-state.json")
	if data, err := os.ReadFile(statePath); err == nil {
		var st struct {
			MethodID string `json:"methodId"`
		}
		if json.Unmarshal(data, &st) == nil && strings.TrimSpace(st.MethodID) != "" {
			return true, strings.TrimSpace(st.MethodID), false
		}
	}
	// Fallback files written by Google OAuth / Antigravity CLI inside --gemini-dir / --app-data-dir.
	for _, p := range []string{
		filepath.Join(accDir, "oauth_creds.json"),
		filepath.Join(accDir, "google_accounts.json"),
		filepath.Join(accDir, "antigravity-cli", "jetski_state.pbtxt"),
	} {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Size() > 2 {
			return true, "oauth", false
		}
	}
	// Modern Antigravity CLI (>= 1.5.28) stores a unified Google OAuth session in OS keyring;
	// `agy login --status` is the official non-interactive status probe.
	agyPath := strings.TrimSpace(binPath)
	if agyPath == "" {
		if p, err := acp.Resolve("agy", acp.FallbackDirs()); err == nil {
			agyPath = p
		}
	}
	if agyPath != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, agyPath, "login", "--status")
		hideWindow(cmd)
		cmd.Env = append(acp.EnrichedEnviron(filepath.Dir(agyPath)), "CI=1", "NO_COLOR=1")
		if out, err := cmd.CombinedOutput(); err == nil {
			if ok, detail := parseAgyLoginStatus(string(out)); ok {
				return true, detail, true
			}
		}
	}
	return false, "", false
}

func parseAgyLoginStatus(output string) (bool, string) {
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		low := strings.ToLower(line)
		if strings.Contains(low, "not signed in") || strings.Contains(low, "not logged in") {
			return false, ""
		}
		if strings.Contains(low, "signed in") {
			const marker = "signed in as "
			if idx := strings.Index(low, marker); idx >= 0 {
				rest := strings.TrimSpace(line[idx+len(marker):])
				rest = strings.TrimSuffix(rest, ".")
				if paren := strings.Index(rest, " ("); paren > 0 {
					rest = strings.TrimSpace(rest[:paren])
				}
				if rest != "" {
					return true, rest
				}
			}
			return true, "google oauth"
		}
	}
	return false, ""
}

func probeClaudeAuth(accDir string) (bool, string) {
	return probeClaudeAuthWithDir("", accDir)
}

func probeClaudeAuthWithDir(installDir, accDir string) (bool, string) {
	// On macOS, Claude Code stores OAuth tokens in the macOS Keychain keyed by CLAUDE_CONFIG_DIR,
	// so `claude auth status` is the official source of truth.
	if claudePath := resolveClaudeCLI(installDir); claudePath != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, claudePath, "auth", "status")
		hideWindow(cmd)
		cmd.Env = append(acp.EnrichedEnviron(filepath.Dir(claudePath)), "CLAUDE_CONFIG_DIR="+accDir, "NO_COLOR=1")
		if out, err := cmd.Output(); err == nil {
			var st struct {
				LoggedIn   bool   `json:"loggedIn"`
				Email      string `json:"email"`
				AuthMethod string `json:"authMethod"`
			}
			if json.Unmarshal(out, &st) == nil && st.LoggedIn {
				if st.Email != "" {
					return true, st.Email
				}
				if st.AuthMethod != "" {
					return true, st.AuthMethod
				}
				return true, "oauth"
			}
		}
	}
	// Linux/Windows & fallback file-based credentials.
	credPath := filepath.Join(accDir, ".credentials.json")
	if fi, err := os.Stat(credPath); err == nil && !fi.IsDir() && fi.Size() > 2 {
		return true, "credentials"
	}
	return false, ""
}

func probeCodexAuth(accDir string) (bool, string) {
	return probeCodexAuthWithDir("", accDir)
}

func probeCodexAuthWithDir(installDir, accDir string) (bool, string) {
	// Official Codex credentials file at $CODEX_HOME/auth.json.
	authPath := filepath.Join(accDir, "auth.json")
	if data, err := os.ReadFile(authPath); err == nil && len(data) > 2 {
		var st struct {
			OpenAIAPIKey string         `json:"OPENAI_API_KEY"`
			AuthMode     string         `json:"auth_mode"`
			Tokens       map[string]any `json:"tokens"`
		}
		if json.Unmarshal(data, &st) == nil {
			if strings.TrimSpace(st.OpenAIAPIKey) != "" {
				return true, "api key"
			}
			if len(st.Tokens) > 0 {
				if st.AuthMode != "" {
					return true, st.AuthMode
				}
				return true, "chatgpt"
			}
		}
	}
	// Fallback when Codex uses OS keyring storage (`codex login status`), preferring the managed bundled CLI.
	if codexBin, codexPrefix := resolveCodexCLI(installDir); codexBin != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		args := append(append([]string(nil), codexPrefix...), "login", "status")
		cmd := exec.CommandContext(ctx, codexBin, args...)
		hideWindow(cmd)
		extraDirs := []string{filepath.Dir(codexBin)}
		if nodePath, nErr := acp.Resolve("node", acp.FallbackDirs()); nErr == nil {
			extraDirs = append(extraDirs, filepath.Dir(nodePath))
		}
		cmd.Env = append(acp.EnrichedEnviron(extraDirs...), "CODEX_HOME="+accDir, "NO_COLOR=1")
		if out, err := cmd.CombinedOutput(); err == nil {
			line := strings.TrimSpace(string(out))
			if line != "" && !strings.Contains(strings.ToLower(line), "not logged in") {
				return true, "chatgpt"
			}
		}
	}
	return false, ""
}

func copyExecutableAtomic(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

func isNodeScriptPath(binPath string) bool {
	check := func(p string) bool {
		switch strings.ToLower(filepath.Ext(p)) {
		case ".js", ".mjs", ".cjs":
			return true
		}
		return false
	}
	if check(binPath) {
		return true
	}
	if target, err := filepath.EvalSymlinks(binPath); err == nil && target != "" {
		return check(target)
	}
	return false
}

func probeBinaryVersion(ctx context.Context, binPath string) string {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var (
		cmd       *exec.Cmd
		extraDirs []string
	)
	if d := filepath.Dir(binPath); d != "" && d != "." {
		extraDirs = append(extraDirs, d)
	}
	nodePath, nodeErr := acp.Resolve("node", acp.FallbackDirs())
	if nodeErr == nil {
		if nd := filepath.Dir(nodePath); nd != "" && nd != "." {
			extraDirs = append(extraDirs, nd)
		}
	}
	if isNodeScriptPath(binPath) && nodeErr == nil {
		cmd = exec.CommandContext(c, nodePath, binPath, "--version")
	} else {
		cmd = exec.CommandContext(c, binPath, "--version")
	}
	hideWindow(cmd)
	cmd.Env = append(acp.EnrichedEnviron(extraDirs...), "CI=1", "NO_COLOR=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			if len(line) > 80 {
				return line[:80]
			}
			return line
		}
	}
	return ""
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// HarnessService is the Wails v3 service exposing managed harness installs and multi-account profiles to the frontend.
type HarnessService struct {
	manager *HarnessManager
}

func NewHarnessService(manager *HarnessManager) *HarnessService {
	return &HarnessService{manager: manager}
}

func (s *HarnessService) ListHarnesses() []ManagedHarnessStatus {
	return s.manager.ListHarnesses()
}

func (s *HarnessService) InstallHarness(id, sourcePath string) (ManagedHarnessStatus, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	return s.manager.InstallHarness(ctx, id, sourcePath)
}

func (s *HarnessService) UninstallHarness(id string) error {
	return s.manager.UninstallHarness(id)
}

func (s *HarnessService) AddAccount(harnessID, label string) (HarnessAccount, error) {
	return s.manager.AddAccount(harnessID, label)
}

func (s *HarnessService) SetActiveAccount(harnessID, accountID string) error {
	return s.manager.SetActiveAccount(harnessID, accountID)
}

func (s *HarnessService) RemoveAccount(harnessID, accountID string) error {
	return s.manager.RemoveAccount(harnessID, accountID)
}

func (s *HarnessService) SetAccountAPIKey(harnessID, accountID, value string) error {
	return s.manager.SetAccountAPIKey(harnessID, accountID, value)
}

func (s *HarnessService) LaunchAccountSignIn(harnessID, accountID string) (SignInResult, error) {
	return s.manager.LaunchAccountSignIn(harnessID, accountID)
}

func (s *HarnessService) ListModels() ModelRepositorySnapshot {
	return s.manager.ListModels()
}

func (s *HarnessService) DiscoverModels(harnessID, accountID string) (ModelRepositorySnapshot, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	return s.manager.DiscoverModels(ctx, harnessID, accountID)
}

func (s *HarnessService) SetModelEnabled(harnessID, accountID, modelID string, enabled bool) (ModelRepositorySnapshot, error) {
	return s.manager.SetModelEnabled(harnessID, accountID, modelID, enabled)
}

func (s *HarnessService) AddCustomModel(harnessID, accountID, modelID, name string) (ModelRepositorySnapshot, error) {
	return s.manager.AddCustomModel(harnessID, accountID, modelID, name)
}

func (s *HarnessService) RemoveCustomModel(harnessID, accountID, modelID string) (ModelRepositorySnapshot, error) {
	return s.manager.RemoveCustomModel(harnessID, accountID, modelID)
}

// ServiceShutdown stops the background model discovery timer when the app quits.
func (s *HarnessService) ServiceShutdown() error {
	s.manager.StopModelDiscovery()
	return nil
}
