package envexec

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"unicode/utf16"

	"apex/app/internal/acp"
	"apex/app/internal/vault"
	"apex/internal/config"
)

type recordedCall struct {
	name string
	args []string
	dir  string
	env  []string
}

type fakeRunner struct {
	mu      sync.Mutex
	bins    map[string]string
	calls   []recordedCall
	bgCalls []recordedCall
	handler func(name string, args []string, env []string) (ExecResult, error)
	bgProc  *fakeProc
}

func newFakeRunner() *fakeRunner {
	return &fakeRunner{
		bins: map[string]string{
			"ssh":         "/usr/bin/ssh",
			"ssh-keyscan": "/usr/bin/ssh-keyscan",
			"tart":        "/opt/homebrew/bin/tart",
			"wsl.exe":     `C:\Windows\System32\wsl.exe`,
			"git":         "/usr/bin/git",
		},
	}
}

func (f *fakeRunner) LookPath(file string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.bins[file]; ok {
		return p, nil
	}
	return "", errors.New("not found: " + file)
}

func (f *fakeRunner) Run(_ context.Context, name string, args []string, dir string, env []string, _ int) (ExecResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, recordedCall{
		name: name,
		args: append([]string(nil), args...),
		dir:  dir,
		env:  append([]string(nil), env...),
	})
	h := f.handler
	f.mu.Unlock()
	if h != nil {
		return h(name, args, env)
	}
	return ExecResult{}, nil
}

func (f *fakeRunner) StartBackground(name string, args []string, env []string) (ProcessHandle, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bgCalls = append(f.bgCalls, recordedCall{
		name: name,
		args: append([]string(nil), args...),
		env:  append([]string(nil), env...),
	})
	if f.bgProc == nil {
		f.bgProc = &fakeProc{done: make(chan struct{})}
	}
	return f.bgProc, nil
}

type fakeProc struct {
	mu      sync.Mutex
	stopped bool
	done    chan struct{}
}

func (p *fakeProc) Stop() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.stopped {
		p.stopped = true
		close(p.done)
	}
	return nil
}

func (p *fakeProc) Done() <-chan struct{} { return p.done }

type fakeCreds struct {
	cred vault.EnvCredentialMaterial
	err  error
}

func (c fakeCreds) ResolveEnvCredential(_, _, _, _ string) (vault.EnvCredentialMaterial, error) {
	return c.cred, c.err
}

type fakeEmitter struct {
	mu     sync.Mutex
	events []string
}

func (e *fakeEmitter) Emit(event string, _ any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.events = append(e.events, event)
}

func encodeUTF16LE(s string, withBOM bool) []byte {
	u16 := utf16.Encode([]rune(s))
	var out []byte
	if withBOM {
		out = append(out, 0xFF, 0xFE)
	}
	for _, v := range u16 {
		var b [2]byte
		binary.LittleEndian.PutUint16(b[:], v)
		out = append(out, b[:]...)
	}
	return out
}

func boolPtr(b bool) *bool { return &b }

func createTestSymlink(t *testing.T, target, link string) {
	t.Helper()
	err := os.Symlink(target, link)
	if err == nil {
		return
	}
	if runtime.GOOS == "windows" {
		var errno syscall.Errno
		if (errors.As(err, &errno) && errno == 1314) || strings.Contains(strings.ToLower(err.Error()), "privilege") {
			t.Skipf("skipping symlink test on Windows without symlink privilege: %v", err)
		}
	}
	t.Fatal(err)
}

func TestPosixQuoteAndGuestScript(t *testing.T) {
	got := PosixQuote("hello 'world' $(id)")
	want := `'hello '\''world'\'' $(id)'`
	if got != want {
		t.Fatalf("PosixQuote = %q, want %q", got, want)
	}
	body, err := BuildAgentGuestBody(acp.AgentConfig{ID: "agy", Command: "/Users/alice/.local/bin/agy"})
	if err != nil {
		t.Fatal(err)
	}
	if body != "exec agy acp --stdio" {
		t.Fatalf("agy guest body = %q", body)
	}
	claudeBody, err := BuildAgentGuestBody(acp.AgentConfig{ID: "claude", Command: "/Users/alice/.local/bin/claude-agent-acp"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(claudeBody, "claude-agent-acp") || !strings.Contains(claudeBody, "claude-code-acp") {
		t.Fatalf("claude guest body missing fallback: %q", claudeBody)
	}
	codexBody, err := BuildAgentGuestBody(acp.AgentConfig{ID: "codex", Command: `C:\Users\bob\codex-acp.exe`})
	if err != nil {
		t.Fatal(err)
	}
	if codexBody != "exec codex-acp" {
		t.Fatalf("codex guest body = %q", codexBody)
	}
	// Custom binary must strip host dir prefix and reject injection.
	customBody, err := BuildAgentGuestBody(acp.AgentConfig{ID: "custom", Command: "/opt/local/my-agent", Args: []string{"--stdio"}})
	if err != nil {
		t.Fatal(err)
	}
	if customBody != "exec 'my-agent' '--stdio'" {
		t.Fatalf("custom guest body = %q", customBody)
	}
	if _, err := BuildAgentGuestBody(acp.AgentConfig{ID: "custom", Command: "bad;id"}); err == nil {
		t.Fatal("expected injection command to fail")
	}
}

func TestValidateSpecRejectsInjectionAndUnsafeConfig(t *testing.T) {
	repo := t.TempDir()
	bad := []WorkspaceSpec{
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvRemote, Host: "-oProxyCommand=id"}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvWSL, Distro: "Ubuntu;rm -rf /"}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvTart, VMName: "--help"}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvRemote, Host: "box", WorkDir: "/repo/../etc"}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvRemote, Host: "box", HostKeyPolicy: config.HostKeyPinned}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvRemote, Host: "box", HostKeyPolicy: "insecure"}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvRemote, Host: "box", CredentialID: "-----BEGIN OPENSSH PRIVATE KEY-----"}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvRemote, Host: "box", EnvAllowlist: []string{"ANTHROPIC_API_KEY"}}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvRemote, Host: "box", EnvAllowlist: []string{"LD_PRELOAD"}}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvTart, VMName: "dev", Mounts: []string{"/:/guest:ro"}}},
	}
	for i, spec := range bad {
		if _, err := ValidateSpec(spec); err == nil {
			t.Fatalf("case %d: expected ValidateSpec error for %+v", i, spec.Config)
		}
	}
}

func TestMaterializeCredentialZeroWipeAndSweep(t *testing.T) {
	stateDir := t.TempDir()

	// Stale directory from a prior crash should be wiped by NewManagerWithRunner.
	stale := filepath.Join(stateDir, tmpEnvDirName, "stale-run")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "id_key"), []byte("stale-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = NewManagerWithRunner(stateDir, nil, nil, newFakeRunner(), "darwin")
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale tmp-env dir to be swept, stat err=%v", err)
	}

	// Materialize SSH key with passphrase and verify permissions + cleanup.
	mc, err := MaterializeCredential(stateDir, vault.EnvCredentialMaterial{
		Kind:       vault.KindSSHKey,
		PrivateKey: "-----BEGIN OPENSSH PRIVATE KEY-----\nSECRETKEYDATA\n-----END OPENSSH PRIVATE KEY-----",
		Passphrase: "my-super-passphrase",
	})
	if err != nil {
		t.Fatal(err)
	}
	dirInfo, err := os.Stat(mc.dir)
	if err != nil {
		t.Fatalf("stat temp dir: %v", err)
	}
	if !dirInfo.IsDir() {
		t.Fatalf("expected temp dir %q to be a directory", mc.dir)
	}
	if runtime.GOOS != "windows" && dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("temp dir mode = %v", dirInfo.Mode().Perm())
	}
	keyInfo, err := os.Stat(mc.keyPath)
	if err != nil {
		t.Fatalf("stat key file: %v", err)
	}
	if !keyInfo.Mode().IsRegular() || keyInfo.Size() == 0 {
		t.Fatalf("expected non-empty regular key file, mode=%v size=%d", keyInfo.Mode(), keyInfo.Size())
	}
	if runtime.GOOS != "windows" && keyInfo.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode = %v", keyInfo.Mode().Perm())
	}
	askInfo, err := os.Stat(mc.askPassPath)
	if err != nil {
		t.Fatalf("stat askpass file: %v", err)
	}
	if !askInfo.Mode().IsRegular() || askInfo.Size() == 0 {
		t.Fatalf("expected non-empty regular askpass file, mode=%v size=%d", askInfo.Mode(), askInfo.Size())
	}
	if runtime.GOOS != "windows" && askInfo.Mode().Perm() != 0o700 {
		t.Fatalf("askpass mode = %v", askInfo.Mode().Perm())
	}
	mc.Cleanup()
	if _, err := os.Stat(mc.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected dir removed after Cleanup, err=%v", err)
	}

	// Secret scrubbing checks.
	scrubbed := ScrubText("error leaking my-super-passphrase here", mc.Secrets())
	if strings.Contains(scrubbed, "my-super-passphrase") || !strings.Contains(scrubbed, "[REDACTED]") {
		t.Fatalf("ScrubText failed: %q", scrubbed)
	}
}

func TestPinnedHostKeyVerification(t *testing.T) {
	blobBytes := []byte("ssh-ed25519-fake-wire-key-bytes-for-test-12345")
	blobB64 := base64.StdEncoding.EncodeToString(blobBytes)
	sum := sha256.Sum256(blobBytes)
	goodFP := "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
	badFP := "SHA256:" + strings.Repeat("A", 43)

	scanOut := "example.com ssh-ed25519 " + blobB64 + "\n"
	matched, seen, err := MatchPinnedHostKeyLines(scanOut, goodFP)
	if err != nil || len(matched) != 1 || len(seen) != 1 {
		t.Fatalf("expected match, got matched=%v seen=%v err=%v", matched, seen, err)
	}

	fr := newFakeRunner()
	fr.handler = func(name string, args []string, _ []string) (ExecResult, error) {
		if strings.HasSuffix(name, "ssh-keyscan") {
			return ExecResult{Stdout: scanOut}, nil
		}
		return ExecResult{}, nil
	}

	stateDir := t.TempDir()
	mgr := NewManagerWithRunner(stateDir, nil, nil, fr, "darwin")

	// Mismatch MUST fail closed!
	badSpec := WorkspaceSpec{
		WorkspaceID: "ws-1",
		RepoRoot:    t.TempDir(),
		Config: config.EnvironmentConfig{
			Target:          config.EnvRemote,
			Host:            "example.com",
			User:            "dev",
			WorkDir:         "/workspace",
			HostKeyPolicy:   config.HostKeyPinned,
			HostFingerprint: badFP,
		},
	}
	if _, err := mgr.PrepareACPLaunch(context.Background(), badSpec, acp.AgentConfig{ID: "agy"}, badSpec.RepoRoot, nil, nil); err == nil {
		t.Fatal("expected pinned host key mismatch to fail closed")
	}

	// Match succeeds and passes StrictHostKeyChecking=yes + isolated pinned_known_hosts.
	goodSpec := badSpec
	goodSpec.Config.HostFingerprint = goodFP
	launch, err := mgr.PrepareACPLaunch(context.Background(), goodSpec, acp.AgentConfig{ID: "agy"}, goodSpec.RepoRoot, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer launch.AgentConfig.OnCleanup()

	argsJoined := strings.Join(launch.AgentConfig.Args, " ")
	if !strings.Contains(argsJoined, "StrictHostKeyChecking=yes") {
		t.Fatalf("expected StrictHostKeyChecking=yes, got %s", argsJoined)
	}
	if !strings.Contains(argsJoined, "pinned_known_hosts") {
		t.Fatalf("expected pinned_known_hosts, got %s", argsJoined)
	}
}

func TestSSHHardeningAndMCPForwarding(t *testing.T) {
	stateDir := t.TempDir()
	fr := newFakeRunner()
	creds := fakeCreds{cred: vault.EnvCredentialMaterial{
		Kind:     vault.KindPassword,
		Username: "deploy",
		Password: "super-secret-password-999",
	}}
	mgr := NewManagerWithRunner(stateDir, creds, nil, fr, "darwin")

	// 1. ForwardMCP = false -> ClearAllForwardings=yes, no -R, MCPForwarded=false, notice set.
	specNoMCP := WorkspaceSpec{
		WorkspaceID: "ws-ssh",
		RepoRoot:    t.TempDir(),
		Config: config.EnvironmentConfig{
			Target:       config.EnvRemote,
			Host:         "prod.internal",
			Port:         2222,
			WorkDir:      "/srv/app",
			CredentialID: "cred-1",
			ForwardMCP:   boolPtr(false),
		},
	}
	launch, err := mgr.PrepareACPLaunch(context.Background(), specNoMCP, acp.AgentConfig{ID: "agy"}, specNoMCP.RepoRoot, []int{43210}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if launch.MCPForwarded || launch.MCPNotice == "" {
		t.Fatalf("expected MCPForwarded=false and notice, got %+v", launch)
	}
	joined := strings.Join(launch.AgentConfig.Args, " ")
	for _, required := range []string{
		"-T",
		"-F /dev/null",
		"ForwardAgent=no",
		"ForwardX11=no",
		"IdentitiesOnly=yes",
		"ClearAllForwardings=yes",
		"ConnectTimeout=15",
		"ServerAliveInterval=15",
		"ServerAliveCountMax=3",
		"GlobalKnownHostsFile=/dev/null",
		"StrictHostKeyChecking=accept-new",
		"PubkeyAuthentication=no",
		"PreferredAuthentications=password,keyboard-interactive",
		"-p 2222",
		"-- deploy@prod.internal",
	} {
		if !strings.Contains(joined, required) {
			t.Fatalf("SSH args missing %q:\n%s", required, joined)
		}
	}
	if strings.Contains(joined, "BatchMode=yes") {
		t.Fatalf("password auth must NOT set BatchMode=yes:\n%s", joined)
	}
	if strings.Contains(joined, "super-secret-password-999") {
		t.Fatalf("password leaked into SSH args!")
	}
	if !slices.Contains(launch.AgentConfig.Env, "SSH_ASKPASS_REQUIRE=force") {
		t.Fatalf("expected SSH_ASKPASS_REQUIRE=force in AgentConfig.Env, got %v", launch.AgentConfig.Env)
	}
	launch.AgentConfig.OnCleanup()

	// 2. ForwardMCP = true -> -R 127.0.0.1:43210:127.0.0.1:43210 (never 0.0.0.0).
	specMCP := specNoMCP
	specMCP.Config.ForwardMCP = boolPtr(true)
	launchMCP, err := mgr.PrepareACPLaunch(context.Background(), specMCP, acp.AgentConfig{ID: "agy"}, specMCP.RepoRoot, []int{43210}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer launchMCP.AgentConfig.OnCleanup()
	if !launchMCP.MCPForwarded {
		t.Fatalf("expected MCPForwarded=true")
	}
	joinedMCP := strings.Join(launchMCP.AgentConfig.Args, " ")
	if !strings.Contains(joinedMCP, "-R 127.0.0.1:43210:127.0.0.1:43210") {
		t.Fatalf("missing loopback -R forward: %s", joinedMCP)
	}
	if strings.Contains(joinedMCP, "0.0.0.0") {
		t.Fatalf("must NEVER bind 0.0.0.0: %s", joinedMCP)
	}

	// Reject privileged port.
	if _, err := mgr.PrepareACPLaunch(context.Background(), specMCP, acp.AgentConfig{ID: "agy"}, specMCP.RepoRoot, []int{80}, nil); err == nil {
		t.Fatal("expected port 80 to be rejected")
	}

	// Attach command DisplayCmd must never contain secrets or temp paths.
	attach, err := mgr.PrepareAttachCommand(context.Background(), specNoMCP)
	if err != nil {
		t.Fatal(err)
	}
	defer attach.Cleanup()
	if strings.Contains(attach.DisplayCmd, "super-secret-password-999") || strings.Contains(attach.DisplayCmd, tmpEnvDirName) {
		t.Fatalf("AttachCommand DisplayCmd leaked sensitive data: %q", attach.DisplayCmd)
	}
	if !slices.Contains(attach.Args, "-t") {
		t.Fatalf("AttachCommand must use -t, got %v", attach.Args)
	}
}

func TestWSLDecodeDiscoverStopAndSanitizedEnv(t *testing.T) {
	raw := encodeUTF16LE("  NAME            STATE           VERSION\r\n* Ubuntu          Running         2\r\n  Debian          Stopped         2\r\n", true)
	decoded := DecodeUTF16LE(raw)
	distros := ParseWSLListVerbose(decoded)
	if len(distros) != 2 {
		t.Fatalf("got %d distros: %+v", len(distros), distros)
	}
	if !distros[0].Default || distros[0].Name != "Ubuntu" || distros[0].State != "Running" || distros[0].Version != "2" {
		t.Fatalf("unexpected distro[0]: %+v", distros[0])
	}
	if distros[1].Default || distros[1].Name != "Debian" || distros[1].State != "Stopped" {
		t.Fatalf("unexpected distro[1]: %+v", distros[1])
	}

	// Without BOM still decodes NUL-interleaved UTF-16LE.
	rawNoBOM := encodeUTF16LE("* NixOS Running 2\n", false)
	if got := ParseWSLListVerbose(DecodeUTF16LE(rawNoBOM)); len(got) != 1 || got[0].Name != "NixOS" {
		t.Fatalf("no-BOM decode failed: %+v", got)
	}

	t.Setenv("WSLENV", "SECRET/u")
	t.Setenv("ANTHROPIC_API_KEY", "sk-leak-me")
	san := SanitizedWSLEnv()
	for _, entry := range san {
		if strings.HasPrefix(entry, "WSLENV=") || strings.HasPrefix(entry, "ANTHROPIC_API_KEY=") {
			t.Fatalf("SanitizedWSLEnv leaked %q", entry)
		}
	}

	fr := newFakeRunner()
	fr.handler = func(name string, args []string, _ []string) (ExecResult, error) {
		if slices.Contains(args, "--list") {
			return ExecResult{Stdout: string(raw)}, nil
		}
		return ExecResult{}, nil
	}
	mgr := NewManagerWithRunner(t.TempDir(), nil, &fakeEmitter{}, fr, "windows")
	spec := WorkspaceSpec{
		WorkspaceID: "ws-wsl",
		RepoRoot:    `C:\work\repo`,
		Config:      config.EnvironmentConfig{Target: config.EnvWSL, Distro: "Ubuntu", WorkDir: "/home/dev/repo"},
	}
	if _, err := mgr.Stop(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	sawTerminate := false
	for _, c := range fr.calls {
		if slices.Contains(c.args, "--shutdown") {
			t.Fatalf("WSL Stop MUST NEVER run --shutdown: %+v", c.args)
		}
		if len(c.args) == 2 && c.args[0] == "--terminate" && c.args[1] == "Ubuntu" {
			sawTerminate = true
		}
	}
	if !sawTerminate {
		t.Fatalf("expected wsl.exe --terminate Ubuntu, calls=%+v", fr.calls)
	}

	// Default WSL ForwardMCP is true.
	launch, err := mgr.PrepareACPLaunch(context.Background(), spec, acp.AgentConfig{ID: "agy"}, spec.RepoRoot, []int{43210}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !launch.MCPForwarded {
		t.Fatal("expected WSL default MCPForwarded=true")
	}
}

func TestTartDiscoveryLifecycleAndMounts(t *testing.T) {
	jsonList := `[{"Name":"dev-vm","Source":"local","State":"stopped","Disk":50},{"Name":"run-vm","Source":"oci","State":"running","IP":"192.168.64.5","Disk":80}]`
	vms := ParseTartList(jsonList)
	if len(vms) != 2 || vms[0].Name != "dev-vm" || vms[1].IP != "192.168.64.5" {
		t.Fatalf("ParseTartList JSON failed: %+v", vms)
	}
	tabular := "Source  Name     Disk  Size  State\nlocal   tab-vm   40GB  12GB  stopped\n"
	tvms := ParseTartList(tabular)
	if len(tvms) != 1 || tvms[0].Name != "tab-vm" || tvms[0].DiskGB != 40 || tvms[0].State != "stopped" {
		t.Fatalf("ParseTartList tabular failed: %+v", tvms)
	}

	repo := t.TempDir()
	mountHost := repo
	if runtime.GOOS == "windows" {
		// Tart is macOS-only and forbids ':' in host mount paths (--dir delimiter), so
		// Windows drive-prefixed TempDir paths (C:\...) are rightly rejected.
		repo = ""
		mountHost = "share"
	}
	fr := newFakeRunner()
	fr.handler = func(_ string, args []string, _ []string) (ExecResult, error) {
		if len(args) >= 1 && args[0] == "list" {
			return ExecResult{Stdout: jsonList}, nil
		}
		if len(args) >= 2 && args[0] == "ip" {
			return ExecResult{Stdout: "192.168.64.9\n"}, nil
		}
		return ExecResult{}, nil
	}
	em := &fakeEmitter{}
	mgr := NewManagerWithRunner(t.TempDir(), nil, em, fr, "darwin")
	spec := WorkspaceSpec{
		WorkspaceID: "ws-tart",
		RepoRoot:    repo,
		Config: config.EnvironmentConfig{
			Target:  config.EnvTart,
			VMName:  "dev-vm",
			WorkDir: "/workspace",
			Mounts:  []string{mountHost + ":/workspace:ro"},
		},
	}
	if _, err := mgr.Start(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if len(fr.bgCalls) != 1 {
		t.Fatalf("expected 1 background tart run call, got %d", len(fr.bgCalls))
	}
	runArgs := strings.Join(fr.bgCalls[0].args, " ")
	if !strings.Contains(runArgs, "--no-graphics") || !strings.Contains(runArgs, "--dir=workspace:"+mountHost+":ro") {
		t.Fatalf("unexpected tart run args: %s", runArgs)
	}
	if _, err := mgr.Stop(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if fr.bgProc == nil || !fr.bgProc.stopped {
		t.Fatal("expected tracked tart background process to be stopped")
	}
	if !slices.Contains(em.events, EventEnvironmentChanged) {
		t.Fatalf("expected %s event emitted, got %v", EventEnvironmentChanged, em.events)
	}
}

func TestPathMapping(t *testing.T) {
	mgr := NewManagerWithRunner(t.TempDir(), nil, nil, newFakeRunner(), "windows")
	repo := `C:\Users\dev\repo`
	wslSpec := WorkspaceSpec{
		RepoRoot: repo,
		Config: config.EnvironmentConfig{
			Target:  config.EnvWSL,
			Distro:  "Ubuntu",
			WorkDir: "/home/dev/repo",
			Mounts:  []string{`C:\Users\dev\repo\shared:/mnt/shared:rw`},
		},
	}
	if got, ok := mgr.MapHostToGuest(wslSpec, `C:\Users\dev\repo\shared\a.go`); !ok || got != "/mnt/shared/a.go" {
		t.Fatalf("mount host->guest = %q (%v)", got, ok)
	}
	if got, ok := mgr.MapHostToGuest(wslSpec, `C:\Users\dev\repo\cmd\main.go`); !ok || got != "/home/dev/repo/cmd/main.go" {
		t.Fatalf("repo host->guest = %q (%v)", got, ok)
	}
	if got, ok := mgr.MapHostToGuest(wslSpec, `D:\data\file.txt`); !ok || got != "/mnt/d/data/file.txt" {
		t.Fatalf("drive host->guest = %q (%v)", got, ok)
	}
	if got, ok := mgr.MapHostToGuest(wslSpec, `\\wsl.localhost\Ubuntu\etc\hosts`); !ok || got != "/etc/hosts" {
		t.Fatalf("UNC host->guest = %q (%v)", got, ok)
	}
	if got, ok := mgr.MapGuestToHost(wslSpec, "/mnt/shared/a.go"); !ok || got != `C:\Users\dev\repo\shared\a.go` {
		t.Fatalf("mount guest->host = %q (%v)", got, ok)
	}
	if got, ok := mgr.MapGuestToHost(wslSpec, "/mnt/d/data/file.txt"); !ok || got != `D:\data\file.txt` {
		t.Fatalf("mnt guest->host = %q (%v)", got, ok)
	}
	if got, ok := mgr.MapGuestToHost(wslSpec, "/var/log/syslog"); !ok || got != `\\wsl.localhost\Ubuntu\var\log\syslog` {
		t.Fatalf("wsl UNC guest->host = %q (%v)", got, ok)
	}
}

func TestRemoteFSProbeAndGitStatus(t *testing.T) {
	fr := newFakeRunner()
	fr.handler = func(_ string, args []string, _ []string) (ExecResult, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "WD:ok"):
			return ExecResult{Stdout: "OS:Linux 6.8.0\nWD:ok\nBR:main\nAGENT:agy\nAGENT:claude\n"}, nil
		case strings.Contains(joined, "kind=d"):
			return ExecResult{Stdout: "d\t4096\t1700000000\tsrc\nf\t120\t1700000010\tREADME.md\n"}, nil
		case strings.Contains(joined, "head -c"):
			return ExecResult{Stdout: "11\t1700000010\nhello world"}, nil
		case strings.Contains(joined, "ls-files"):
			return ExecResult{Stdout: "README.md\nsrc/main.go\nsrc/app.ts\n"}, nil
		case strings.Contains(joined, "rev-parse --abbrev-ref"):
			return ExecResult{Stdout: "feature/env\n"}, nil
		case strings.Contains(joined, "status --porcelain"):
			return ExecResult{Stdout: " M src/main.go\n?? new.txt\n"}, nil
		case strings.Contains(joined, "diff --no-color"):
			return ExecResult{Stdout: "diff --git a/src/main.go b/src/main.go\n"}, nil
		}
		return ExecResult{}, nil
	}
	mgr := NewManagerWithRunner(t.TempDir(), nil, nil, fr, "darwin")
	spec := WorkspaceSpec{
		WorkspaceID: "ws-remote",
		RepoRoot:    t.TempDir(),
		Config:      config.EnvironmentConfig{Target: config.EnvRemote, Host: "dev.box", User: "alice", WorkDir: "/work"},
	}

	probe, err := mgr.Probe(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if !probe.Reachable || !probe.GuestWorkDirOK || probe.GitBranch != "main" || len(probe.AvailableAgents) != 2 {
		t.Fatalf("unexpected probe: %+v", probe)
	}

	entries, dir, err := mgr.ListDir(context.Background(), spec, "/work", false)
	if err != nil || dir != "/work" || len(entries) != 2 || !entries[0].IsDir || entries[0].Name != "src" {
		t.Fatalf("unexpected ListDir: dir=%q entries=%+v err=%v", dir, entries, err)
	}

	fileData, err := mgr.ReadFile(context.Background(), spec, "/work/README.md", 5)
	if err != nil || !fileData.Truncated || string(fileData.Data) != "hello" || fileData.Size != 11 {
		t.Fatalf("unexpected ReadFile: %+v err=%v", fileData, err)
	}

	// Query with shell metacharacters must never be interpolated into shell; simply filters in Go.
	files, err := mgr.ListFiles(context.Background(), spec, "/work", "main", 10)
	if err != nil || len(files) != 1 || files[0] != "src/main.go" {
		t.Fatalf("unexpected ListFiles: %v err=%v", files, err)
	}

	gs, err := mgr.GitStatus(context.Background(), spec, "/work")
	if err != nil || gs.Branch != "feature/env" || len(gs.Files) != 2 || !strings.Contains(gs.Diff, "diff --git") {
		t.Fatalf("unexpected GitStatus: %+v err=%v", gs, err)
	}
}

func TestSecurityAuditRegressions(t *testing.T) {
	t.Run("UserKnownHostsFile quoted with spaces in stateDir", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "Application Support", "ApexCode")
		if err := os.MkdirAll(stateDir, 0o700); err != nil {
			t.Fatal(err)
		}
		mgr := NewManagerWithRunner(stateDir, nil, nil, newFakeRunner(), "darwin")
		spec := WorkspaceSpec{
			WorkspaceID: "ws-space",
			RepoRoot:    t.TempDir(),
			Config: config.EnvironmentConfig{
				Target:  config.EnvRemote,
				Host:    "example.com",
				User:    "dev",
				WorkDir: "/workspace",
			},
		}
		launch, err := mgr.PrepareACPLaunch(context.Background(), spec, acp.AgentConfig{ID: "agy"}, spec.RepoRoot, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := `UserKnownHostsFile="` + filepath.Join(stateDir, "env_known_hosts") + `"`
		if !slices.Contains(launch.AgentConfig.Args, want) {
			t.Fatalf("expected quoted %s in args: %v", want, launch.AgentConfig.Args)
		}
	})

	t.Run("KnownHostsPath rejects sensitive dotfiles symlinks quotes and flags", func(t *testing.T) {
		repo := t.TempDir()
		home, err := os.UserHomeDir()
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{
			"~/.ssh/authorized_keys",
			"~/.ssh/config",
			"~/.zshrc",
			`-oProxyCommand=id`,
			`bad"quote`,
			`trailing\`,
			"../escape",
		} {
			if _, err := validateKnownHostsPath(repo, bad); err == nil {
				t.Fatalf("expected KnownHostsPath %q to be rejected", bad)
			}
		}
		// Exact non-symlinked ~/.ssh/known_hosts is allowed when it is not itself a symlink
		khPath := filepath.Join(home, ".ssh", "known_hosts")
		if info, err := os.Lstat(khPath); err != nil || info.Mode()&os.ModeSymlink == 0 {
			if _, err := validateKnownHostsPath(repo, "~/.ssh/known_hosts"); err != nil {
				t.Fatalf("expected ~/.ssh/known_hosts allowed, got %v", err)
			}
		}
		t.Run("symlinks", func(t *testing.T) {
			// Dangling symlink in repo
			dangling := filepath.Join(repo, "dangling_kh")
			createTestSymlink(t, filepath.Join(repo, "nonexistent_target"), dangling)
			// Symlink to ~/.ssh/known_hosts must also be rejected
			symKH := filepath.Join(repo, "sym_kh")
			createTestSymlink(t, filepath.Join(home, ".ssh", "known_hosts"), symKH)
			for _, bad := range []string{dangling, symKH} {
				if _, err := validateKnownHostsPath(repo, bad); err == nil {
					t.Fatalf("expected KnownHostsPath %q to be rejected", bad)
				}
			}
		})
	})

	t.Run("Bracketed IPv6 host stripped for ssh and ssh-keyscan with double dash", func(t *testing.T) {
		blobBytes := []byte("ssh-ed25519-ipv6-test-wire-key-bytes-12345")
		blobB64 := base64.StdEncoding.EncodeToString(blobBytes)
		sum := sha256.Sum256(blobBytes)
		fp := "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])

		fr := newFakeRunner()
		fr.handler = func(name string, args []string, _ []string) (ExecResult, error) {
			if strings.HasSuffix(name, "ssh-keyscan") {
				return ExecResult{Stdout: "2001:db8::1 ssh-ed25519 " + blobB64 + "\n"}, nil
			}
			return ExecResult{}, nil
		}
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, fr, "darwin")
		spec := WorkspaceSpec{
			WorkspaceID: "ws-v6",
			RepoRoot:    t.TempDir(),
			Config: config.EnvironmentConfig{
				Target:          config.EnvRemote,
				Host:            "[2001:db8::1]",
				User:            "dev",
				WorkDir:         "/workspace",
				HostKeyPolicy:   config.HostKeyPinned,
				HostFingerprint: fp,
			},
		}
		launch, err := mgr.PrepareACPLaunch(context.Background(), spec, acp.AgentConfig{ID: "agy"}, spec.RepoRoot, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer launch.AgentConfig.OnCleanup()
		joined := strings.Join(launch.AgentConfig.Args, " ")
		if !strings.Contains(joined, "-- dev@2001:db8::1") {
			t.Fatalf("expected unbracketed IPv6 destination, got %s", joined)
		}
		sawKeyscan := false
		for _, c := range fr.calls {
			if strings.HasSuffix(c.name, "ssh-keyscan") {
				sawKeyscan = true
				got := strings.Join(c.args, " ")
				if !strings.Contains(got, "-- 2001:db8::1") {
					t.Fatalf("expected ssh-keyscan -- 2001:db8::1, got %s", got)
				}
			}
		}
		if !sawKeyscan {
			t.Fatal("expected ssh-keyscan to be invoked")
		}
	})

	t.Run("Vault credential isolates SSH_AUTH_SOCK and AttachCommand carries Env", func(t *testing.T) {
		creds := fakeCreds{cred: vault.EnvCredentialMaterial{
			Kind:     vault.KindPassword,
			Username: "deploy",
			Password: "attach-secret-value",
		}}
		mgr := NewManagerWithRunner(t.TempDir(), creds, nil, newFakeRunner(), "darwin")
		spec := WorkspaceSpec{
			WorkspaceID: "ws-auth",
			RepoRoot:    t.TempDir(),
			Config: config.EnvironmentConfig{
				Target:       config.EnvRemote,
				Host:         "host.internal",
				WorkDir:      "/app",
				CredentialID: "cred-pw",
			},
		}
		attach, err := mgr.PrepareAttachCommand(context.Background(), spec)
		if err != nil {
			t.Fatal(err)
		}
		defer attach.Cleanup()
		for _, want := range []string{"SSH_AUTH_SOCK=", "SSH_AGENT_PID=", "SSH_ASKPASS_REQUIRE=force"} {
			if !slices.Contains(attach.Env, want) {
				t.Fatalf("AttachCommand.Env missing %q: %v", want, attach.Env)
			}
		}
		// SSH key without passphrase must also isolate SSH_AUTH_SOCK.
		mgrKey := NewManagerWithRunner(t.TempDir(), fakeCreds{cred: vault.EnvCredentialMaterial{
			Kind:       vault.KindSSHKey,
			Username:   "deploy",
			PrivateKey: "-----BEGIN OPENSSH PRIVATE KEY-----\nKEYDATA\n-----END OPENSSH PRIVATE KEY-----",
		}}, nil, newFakeRunner(), "darwin")
		launch, err := mgrKey.PrepareACPLaunch(context.Background(), spec, acp.AgentConfig{ID: "agy"}, spec.RepoRoot, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer launch.AgentConfig.OnCleanup()
		for _, want := range []string{"SSH_AUTH_SOCK=", "SSH_AGENT_PID="} {
			if !slices.Contains(launch.AgentConfig.Env, want) {
				t.Fatalf("key launch AgentConfig.Env missing %q: %v", want, launch.AgentConfig.Env)
			}
		}
	})

	t.Run("WSL passes -u user and isolates SSH agent env", func(t *testing.T) {
		raw := encodeUTF16LE("* Ubuntu Running 2\n", true)
		fr := newFakeRunner()
		fr.handler = func(_ string, args []string, _ []string) (ExecResult, error) {
			if slices.Contains(args, "--list") {
				return ExecResult{Stdout: string(raw)}, nil
			}
			return ExecResult{}, nil
		}
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, fr, "windows")
		spec := WorkspaceSpec{
			WorkspaceID: "ws-wsl-u",
			RepoRoot:    `C:\work\repo`,
			Config:      config.EnvironmentConfig{Target: config.EnvWSL, Distro: "Ubuntu", User: "devuser", WorkDir: "/home/devuser/repo"},
		}
		st := mgr.Status(context.Background(), spec)
		if st.User != "devuser" {
			t.Fatalf("Status.User = %q, want devuser", st.User)
		}
		launch, err := mgr.PrepareACPLaunch(context.Background(), spec, acp.AgentConfig{ID: "agy"}, spec.RepoRoot, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(launch.AgentConfig.Args, " "), "-u devuser") {
			t.Fatalf("WSL ACP launch missing -u devuser: %v", launch.AgentConfig.Args)
		}
		for _, want := range []string{"WSLENV=", "SSH_AUTH_SOCK=", "SSH_AGENT_PID="} {
			if !slices.Contains(launch.AgentConfig.Env, want) {
				t.Fatalf("WSL launch Env missing %q: %v", want, launch.AgentConfig.Env)
			}
		}
		attach, err := mgr.PrepareAttachCommand(context.Background(), spec)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(attach.Args, " "), "-u devuser") {
			t.Fatalf("WSL attach missing -u devuser: %v", attach.Args)
		}
		if _, err := mgr.wslExec(context.Background(), spec, ExecRequest{Command: "id"}); err != nil {
			t.Fatal(err)
		}
		sawUserExec := false
		for _, c := range fr.calls {
			if strings.Contains(strings.Join(c.args, " "), "-u devuser") {
				sawUserExec = true
			}
		}
		if !sawUserExec {
			t.Fatalf("wslExec did not pass -u devuser: %+v", fr.calls)
		}
	})

	t.Run("Tart rejects colon and comma delimiters in mount tag or hostPath", func(t *testing.T) {
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, newFakeRunner(), "darwin")
		spec := WorkspaceSpec{
			WorkspaceID: "ws-tart-delim",
			RepoRoot:    t.TempDir(),
			Config:      config.EnvironmentConfig{Target: config.EnvTart, VMName: "dev-vm"},
		}
		for _, badMount := range []config.MountSpec{
			{HostPath: "/tmp/safe:ro", GuestPath: "/work", Tag: "work"},
			{HostPath: "/tmp/safe,opt", GuestPath: "/work", Tag: "work"},
			{HostPath: "/tmp/safe", GuestPath: "/work", Tag: "bad:tag"},
			{HostPath: "/tmp/safe", GuestPath: "/work", Tag: "bad,tag"},
		} {
			if _, err := mgr.tartStart(context.Background(), spec, []config.MountSpec{badMount}); err == nil {
				t.Fatalf("expected tartStart to reject mount %+v", badMount)
			}
		}
	})

	t.Run("remoteListDir skips invalid entry names", func(t *testing.T) {
		fr := newFakeRunner()
		fr.handler = func(_ string, _ []string, _ []string) (ExecResult, error) {
			return ExecResult{Stdout: "f\t1\t1700000000\t.\nf\t1\t1700000000\t..\nf\t1\t1700000000\t../escape\nf\t1\t1700000000\tbad\x00name\nf\t1\t1700000000\t\nf\t5\t1700000000\tgood.txt\n"}, nil
		}
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, fr, "darwin")
		spec := WorkspaceSpec{
			WorkspaceID: "ws-list",
			RepoRoot:    t.TempDir(),
			Config:      config.EnvironmentConfig{Target: config.EnvRemote, Host: "dev.box", WorkDir: "/work"},
		}
		entries, _, err := mgr.ListDir(context.Background(), spec, "/work", true)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name != "good.txt" {
			t.Fatalf("expected only good.txt, got %+v", entries)
		}
	})
}
