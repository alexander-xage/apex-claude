package sandbox

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"apex/internal/config"
)

func evalTempDir(t *testing.T) string {
	t.Helper()
	p, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func envToMap(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, entry := range env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			m[k] = v
		}
	}
	return m
}

func TestDetectCapabilitiesFor(t *testing.T) {
	found := func(name string) (string, error) { return "/usr/bin/" + name, nil }
	missing := func(string) (string, error) { return "", errors.New("not found") }

	c := DetectCapabilitiesFor("darwin", "arm64", found)
	if c.Backend != BackendSeatbelt || !c.Available || !c.NetworkIsolation || !c.FSReadOnlyEnforced {
		t.Fatalf("darwin found caps = %+v", c)
	}
	c = DetectCapabilitiesFor("darwin", "arm64", missing)
	if c.Backend != BackendNone || c.Available {
		t.Fatalf("darwin missing caps = %+v", c)
	}
	c = DetectCapabilitiesFor("linux", "amd64", found)
	if c.Backend != BackendBubblewrap || !c.Available || !c.NetworkIsolation || !c.FSReadOnlyEnforced {
		t.Fatalf("linux found caps = %+v", c)
	}
	c = DetectCapabilitiesFor("linux", "amd64", missing)
	if c.Backend != BackendProcessIsolation || c.Available || c.NetworkIsolation || c.FSReadOnlyEnforced {
		t.Fatalf("linux missing caps = %+v", c)
	}
	c = DetectCapabilitiesFor("windows", "amd64", missing)
	if c.Backend != BackendProcessIsolation || !c.Available || c.NetworkIsolation || c.FSReadOnlyEnforced {
		t.Fatalf("windows caps = %+v", c)
	}
	c = DetectCapabilitiesFor("freebsd", "amd64", missing)
	if c.Backend != BackendNone || c.Available {
		t.Fatalf("freebsd caps = %+v", c)
	}
}

func TestPolicyFromConfig(t *testing.T) {
	p := PolicyFromConfig("/work", config.EnvironmentConfig{
		EnvAllowlist: []string{"FOO"},
		Sandbox: &config.SandboxConfig{
			Mode:          config.SandboxStrict,
			Network:       config.NetworkDeny,
			ReadOnlyPaths: []string{"/ro"},
			WritablePaths: []string{"/rw"},
			DenyPaths:     []string{"/deny"},
			AllowFallback: true,
		},
	}, []string{"BAR=1"})
	if !p.ScrubEnv {
		t.Fatal("ScrubEnv should default to true when sandbox active")
	}
	if p.Mode != config.SandboxStrict || p.Network != config.NetworkDeny || !p.AllowFallback {
		t.Fatalf("unexpected policy: %+v", p)
	}

	falseVal := false
	p2 := PolicyFromConfig("/work", config.EnvironmentConfig{
		Sandbox: &config.SandboxConfig{
			Mode:     config.SandboxWorkspace,
			ScrubEnv: &falseVal,
		},
	}, nil)
	if p2.ScrubEnv {
		t.Fatal("explicit ScrubEnv=false should be respected")
	}
}

func TestValidatePolicy(t *testing.T) {
	ws := evalTempDir(t)
	if err := ValidatePolicy(Policy{WorkspaceRoot: ws, Mode: config.SandboxStrict, Network: config.NetworkDeny}); err != nil {
		t.Fatalf("valid policy rejected: %v", err)
	}
	if err := ValidatePolicy(Policy{Mode: config.SandboxOff}); err != nil {
		t.Fatalf("off policy rejected: %v", err)
	}

	bad := []Policy{
		{WorkspaceRoot: ws, Mode: "chaos"},
		{WorkspaceRoot: ws, Mode: config.SandboxStrict, Network: "open"},
		{WorkspaceRoot: "", Mode: config.SandboxWorkspace},
		{WorkspaceRoot: "relative/ws", Mode: config.SandboxWorkspace},
		{WorkspaceRoot: "/", Mode: config.SandboxWorkspace},
		{WorkspaceRoot: "/etc", Mode: config.SandboxWorkspace},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{"/etc"}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{"-evil"}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{"/Library/LaunchAgents"}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{"/Library/LaunchDaemons"}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{"/System/Library/LaunchAgents"}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{`C:\Windows`}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{`C:\Users\alice\.ssh`}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{`C:\Users\alice\.zshrc`}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, ReadOnlyPaths: []string{"/a\nb"}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, ReadOnlyPaths: []string{"-evil"}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, ReadOnlyPaths: []string{"/etc"}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, ReadOnlyPaths: []string{"/private/etc"}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, ReadOnlyPaths: []string{`C:\Windows`}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, ReadOnlyPaths: []string{`C:\Users\alice\.ssh`}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, ReadOnlyPaths: []string{"~"}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, DenyPaths: []string{"/a/../b"}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, DenyPaths: []string{"-evil"}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, EnvAllowlist: []string{"CLAUDE_CODE_OAUTH_TOKEN"}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, EnvAllowlist: []string{"AWS_REGION"}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, ExtraEnv: []string{"LD_PRELOAD=/evil.so"}},
		{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, ExtraEnv: []string{"APEX_REMOTE_TOKEN=secret"}},
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		bad = append(bad,
			Policy{WorkspaceRoot: home, Mode: config.SandboxWorkspace},
			Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{filepath.Join(home, ".ssh")}},
			Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{filepath.Join(home, ".zshrc")}},
			Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{filepath.Join(home, ".zshenv")}},
			Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{filepath.Join(home, ".zprofile")}},
			Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{filepath.Join(home, ".zlogin")}},
			Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{filepath.Join(home, ".bashrc")}},
			Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{filepath.Join(home, ".bash_profile")}},
			Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{filepath.Join(home, ".bash_login")}},
			Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{filepath.Join(home, ".profile")}},
			Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{filepath.Join(home, ".gitconfig")}},
			Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{filepath.Join(home, "Library", "LaunchAgents")}},
			Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{filepath.Join(home, ".config", "systemd")}},
			Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{filepath.Join(home, ".local", "share", "systemd")}},
			Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{filepath.Join(home, ".config", "autostart")}},
			Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, ReadOnlyPaths: []string{filepath.Join(home, ".ssh")}},
			Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, ReadOnlyPaths: []string{home}},
		)
		// DenyPaths must remain permissive so users can explicitly deny sensitive paths.
		if err := ValidatePolicy(Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, DenyPaths: []string{filepath.Join(home, ".ssh"), "/etc/secret"}}); err != nil {
			t.Fatalf("DenyPaths should allow sensitive paths: %v", err)
		}
	}
	for i, p := range bad {
		if err := ValidatePolicy(p); err == nil {
			t.Errorf("bad[%d] %+v: expected error", i, p)
		}
	}
	if runtime.GOOS != "windows" {
		dangling := filepath.Join(ws, "dangling")
		if err := os.Symlink(filepath.Join(ws, "missing"), dangling); err != nil {
			t.Fatal(err)
		}
		if err := ValidatePolicy(Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, WritablePaths: []string{dangling}}); err == nil {
			t.Fatal("dangling symlink writable path should fail validation")
		}
		if err := ValidatePolicy(Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, ReadOnlyPaths: []string{dangling}}); err == nil {
			t.Fatal("dangling symlink readOnly path should fail validation")
		}
	}
}

func TestBuildScrubbedEnv(t *testing.T) {
	base := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/Users/dev",
		"USER=dev",
		"TERM=xterm-256color",
		"LANG=en_US.UTF-8",
		"TMPDIR=/var/tmp/ambient",
		"TEMP=/var/tmp/ambient",
		"TMP=/var/tmp/ambient",
		"SAFE_CUSTOM=keep-me",
		"UNLISTED_SECRET=drop-me",
		"ANTHROPIC_API_KEY=sk-ant-1",
		"ANTHROPIC_AUTH_TOKEN=tok-1",
		"OPENAI_API_KEY=sk-1",
		"CODEX_API_KEY=cx-1",
		"GEMINI_API_KEY=gm-1",
		"GOOGLE_API_KEY=gg-1",
		"GOOGLE_GENAI_API_KEY=ggn-1",
		"CLAUDE_API_KEY=cl-1",
		"ANTIGRAVITY_API_KEY=ag-1",
		"XAI_API_KEY=xai-1",
		"OPENROUTER_API_KEY=or-1",
		"AWS_ACCESS_KEY_ID=akia",
		"AWS_SECRET_ACCESS_KEY=sec",
		"AWS_SESSION_TOKEN=ses",
		"AWS_PROFILE=prod",
		"GITHUB_TOKEN=ghp-1",
		"GH_TOKEN=gho-1",
		"NPM_TOKEN=npm-1",
		"SSH_AUTH_SOCK=/tmp/ssh.sock",
		"SSH_AGENT_PID=123",
		"SSH_ASKPASS=/bin/ask",
		"SSH_ASKPASS_REQUIRE=force",
		"GIT_ASKPASS=/bin/gask",
		"GIT_SSH_COMMAND=evil",
		"LD_PRELOAD=/evil.so",
		"LD_LIBRARY_PATH=/evil",
		"DYLD_INSERT_LIBRARIES=/evil.dylib",
		"DYLD_LIBRARY_PATH=/evil",
		"DYLD_FRAMEWORK_PATH=/evil",
		"WSLENV=FOO",
		"BASH_ENV=/evil.sh",
		"ENV=/evil.sh",
		"PROMPT_COMMAND=evil",
		"CLAUDECODE=1",
		"CLAUDE_CODE_ENTRYPOINT=cli",
		"APEX_REMOTE_TOKEN=rpc-secret",
	}

	out := BuildScrubbedEnv(
		base,
		[]string{"SAFE_CUSTOM", "ANTHROPIC_API_KEY", "AWS_PROFILE", "CLAUDE_CODE_ENTRYPOINT", "APEX_REMOTE_TOKEN"},
		[]string{"EXPLICIT_VAR=yes", "LD_PRELOAD=/blocked", "APEX_REMOTE_TOKEN=blocked"},
		"/sandbox/tmp",
	)
	m := envToMap(out)

	for _, want := range map[string]string{
		"PATH":         "/usr/bin:/bin",
		"HOME":         "/Users/dev",
		"USER":         "dev",
		"TERM":         "xterm-256color",
		"LANG":         "en_US.UTF-8",
		"TMPDIR":       "/sandbox/tmp",
		"TEMP":         "/sandbox/tmp",
		"TMP":          "/sandbox/tmp",
		"SAFE_CUSTOM":  "keep-me",
		"EXPLICIT_VAR": "yes",
	} {
		_ = want
	}
	if m["PATH"] != "/usr/bin:/bin" || m["TMPDIR"] != "/sandbox/tmp" || m["TEMP"] != "/sandbox/tmp" || m["TMP"] != "/sandbox/tmp" {
		t.Fatalf("baseline/tmp mismatch: %v", m)
	}
	if m["SAFE_CUSTOM"] != "keep-me" || m["EXPLICIT_VAR"] != "yes" {
		t.Fatalf("allowlist/extra mismatch: %v", m)
	}
	for _, drop := range []string{
		"UNLISTED_SECRET", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY",
		"CODEX_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_GENAI_API_KEY",
		"CLAUDE_API_KEY", "ANTIGRAVITY_API_KEY", "XAI_API_KEY", "OPENROUTER_API_KEY",
		"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_PROFILE",
		"GITHUB_TOKEN", "GH_TOKEN", "NPM_TOKEN", "SSH_AUTH_SOCK", "SSH_AGENT_PID",
		"SSH_ASKPASS", "SSH_ASKPASS_REQUIRE", "GIT_ASKPASS", "GIT_SSH_COMMAND",
		"LD_PRELOAD", "LD_LIBRARY_PATH", "DYLD_INSERT_LIBRARIES", "DYLD_LIBRARY_PATH",
		"DYLD_FRAMEWORK_PATH", "WSLENV", "BASH_ENV", "ENV", "PROMPT_COMMAND",
		"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "APEX_REMOTE_TOKEN",
	} {
		if _, exists := m[drop]; exists {
			t.Errorf("blocked/unlisted var %q leaked into scrubbed env", drop)
		}
	}
}

func TestPrepareForBackends(t *testing.T) {
	ws := evalTempDir(t)
	tmpParent := evalTempDir(t)
	found := func(name string) (string, error) {
		if strings.HasPrefix(name, "/") {
			return name, nil
		}
		return "/usr/bin/" + name, nil
	}
	missing := func(string) (string, error) { return "", errors.New("missing") }
	baseEnv := []string{"PATH=/usr/bin:/bin", "ANTHROPIC_API_KEY=secret", "FOO=bar"}

	// Off / passthrough.
	prep, err := PrepareFor("linux", missing, baseEnv, Policy{WorkspaceRoot: ws, Mode: config.SandboxOff, ScrubEnv: true}, "echo", []string{"hi"})
	if err != nil {
		t.Fatalf("off prep: %v", err)
	}
	defer prep.Cleanup()
	if prep.Backend != BackendNone || prep.Command != "echo" {
		t.Fatalf("off prep mismatch: %+v", prep)
	}
	if _, leaked := envToMap(prep.Env)["ANTHROPIC_API_KEY"]; leaked {
		t.Fatal("off prep with ScrubEnv=true leaked API key")
	}

	// Darwin Seatbelt profile checks.
	prep, err = PrepareFor("darwin", found, baseEnv, Policy{
		WorkspaceRoot: ws,
		Mode:          config.SandboxStrict,
		DenyPaths:     []string{filepath.Join(ws, "secret")},
		ScrubEnv:      true,
		TempDir:       tmpParent,
	}, "/bin/sh", []string{"-c", "echo ok"})
	if err != nil {
		t.Fatalf("darwin seatbelt prep: %v", err)
	}
	if prep.Backend != BackendSeatbelt || prep.NetworkPolicy != config.NetworkDeny {
		t.Fatalf("darwin prep mismatch: %+v", prep)
	}
	if !strings.Contains(prep.ProfileContent, "(deny default)") {
		t.Fatal("seatbelt profile missing (deny default)")
	}
	if strings.Contains(prep.ProfileContent, "(allow network") {
		t.Fatalf("seatbelt deny profile must not allow network:\n%s", prep.ProfileContent)
	}
	allowIdx := strings.LastIndex(prep.ProfileContent, "(allow file-read*")
	denyIdx := strings.Index(prep.ProfileContent, "(deny file-read* file-write*")
	if denyIdx <= allowIdx {
		t.Fatalf("seatbelt deny rules must appear after allow rules (allowIdx=%d, denyIdx=%d)", allowIdx, denyIdx)
	}
	allowWriteIdx := strings.LastIndex(prep.ProfileContent, "(allow file-write*")
	denyWriteIdx := strings.Index(prep.ProfileContent, "(deny file-write* (subpath \"/Library/LaunchAgents\")")
	if denyWriteIdx <= allowWriteIdx {
		t.Fatalf("seatbelt persistence deny file-write* rules must appear after allow file-write* rules (allowWriteIdx=%d, denyWriteIdx=%d)", allowWriteIdx, denyWriteIdx)
	}
	if !strings.Contains(prep.ProfileContent, "(deny file-write* (subpath \"/Library/LaunchDaemons\"))") {
		t.Fatalf("seatbelt profile missing POSIX /Library/LaunchDaemons deny rule:\n%s", prep.ProfileContent)
	}
	if !strings.Contains(prep.ProfileContent, "(allow file-read-metadata (literal \"/\"))") {
		t.Fatalf("seatbelt profile missing POSIX root metadata rule:\n%s", prep.ProfileContent)
	}
	profilePath := prep.Args[1]
	if _, err := os.Stat(profilePath); err != nil {
		t.Fatalf("expected profile file at %s: %v", profilePath, err)
	}
	prep.Cleanup()
	prep.Cleanup() // idempotent
	if _, err := os.Stat(profilePath); !os.IsNotExist(err) {
		t.Fatalf("cleanup did not remove profile dir: %v", err)
	}

	// Darwin missing fails closed unless AllowFallback.
	if _, err := PrepareFor("darwin", missing, baseEnv, Policy{WorkspaceRoot: ws, Mode: config.SandboxStrict, TempDir: tmpParent}, "echo", nil); err == nil {
		t.Fatal("darwin missing sandbox-exec should fail closed")
	}
	prep, err = PrepareFor("darwin", missing, baseEnv, Policy{WorkspaceRoot: ws, Mode: config.SandboxStrict, AllowFallback: true, TempDir: tmpParent}, "echo", nil)
	if err != nil || prep.Backend != BackendProcessIsolation {
		t.Fatalf("darwin fallback = (%+v, %v)", prep, err)
	}
	prep.Cleanup()

	// SBPL escaping rejects control characters and escapes quotes/backslashes.
	if esc, err := escapeSBPLString(`/tmp/a"b\c`); err != nil || esc != `"/tmp/a\"b\\c"` {
		t.Fatalf("escapeSBPLString = (%q, %v)", esc, err)
	}
	if _, err := escapeSBPLString("/tmp/bad\npath"); err == nil {
		t.Fatal("escapeSBPLString should reject newline")
	}

	// Linux bwrap args.
	prep, err = PrepareFor("linux", found, baseEnv, Policy{
		WorkspaceRoot:       ws,
		Mode:                config.SandboxStrict,
		ReadOnlyPaths:       []string{"/opt/ro"},
		SystemReadOnlyPaths: []string{"/opt/sys-ro"},
		SystemWritablePaths: []string{"/opt/sys-rw"},
		ScrubEnv:            true,
		TempDir:             tmpParent,
	}, "/bin/echo", []string{"ok"})
	if err != nil {
		t.Fatalf("linux bwrap prep: %v", err)
	}
	defer prep.Cleanup()
	if prep.Backend != BackendBubblewrap {
		t.Fatalf("linux backend = %s", prep.Backend)
	}
	joined := strings.Join(prep.Args, " ")
	for _, flag := range []string{"--die-with-parent", "--new-session", "--unshare-pid", "--unshare-ipc", "--unshare-uts", "--unshare-net", "--clearenv", "--ro-bind /opt /opt", "--ro-bind /opt/sys-ro /opt/sys-ro", "--bind /opt/sys-rw /opt/sys-rw", "--ro-bind /opt/ro /opt/ro", "--chdir " + ws, "-- /bin/echo ok"} {
		if !strings.Contains(joined, flag) {
			t.Errorf("bwrap args missing %q:\n%s", flag, joined)
		}
	}
	if strings.Contains(joined, "ANTHROPIC_API_KEY") {
		t.Fatalf("bwrap leaked blocked env var: %s", joined)
	}

	// Linux missing bwrap fails closed vs AllowFallback.
	if _, err := PrepareFor("linux", missing, baseEnv, Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, TempDir: tmpParent}, "echo", nil); err == nil {
		t.Fatal("linux missing bwrap should fail closed")
	}
	prep, err = PrepareFor("linux", missing, baseEnv, Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, AllowFallback: true, TempDir: tmpParent}, "echo", nil)
	if err != nil || prep.Backend != BackendProcessIsolation {
		t.Fatalf("linux fallback = (%+v, %v)", prep, err)
	}
	prep.Cleanup()

	// Linux rejects leading '-' path in bwrap bind args.
	if _, err := PrepareFor("linux", found, baseEnv, Policy{WorkspaceRoot: ws, Mode: config.SandboxWorkspace, ReadOnlyPaths: []string{"-evil"}, TempDir: tmpParent}, "echo", nil); err == nil {
		t.Fatal("linux bwrap should reject leading '-' path")
	}

	// Linux bwrap network: "loopback" also passes --unshare-net so external interfaces stay isolated.
	prep, err = PrepareFor("linux", found, baseEnv, Policy{
		WorkspaceRoot: ws,
		Mode:          config.SandboxStrict,
		Network:       config.NetworkLoopback,
		ScrubEnv:      true,
		TempDir:       tmpParent,
	}, "/bin/echo", []string{"ok"})
	if err != nil {
		t.Fatalf("linux bwrap loopback prep: %v", err)
	}
	defer prep.Cleanup()
	if !strings.Contains(strings.Join(prep.Args, " "), "--unshare-net") {
		t.Fatalf("linux bwrap network=loopback must pass --unshare-net: %v", prep.Args)
	}

	// Windows strict fails closed unless AllowFallback.
	if _, err := PrepareFor("windows", missing, baseEnv, Policy{WorkspaceRoot: ws, Mode: config.SandboxStrict, TempDir: tmpParent}, "cmd", nil); err == nil {
		t.Fatal("windows strict without AllowFallback should fail closed")
	}
	prep, err = PrepareFor("windows", missing, baseEnv, Policy{WorkspaceRoot: ws, Mode: config.SandboxStrict, AllowFallback: true, ScrubEnv: true, TempDir: tmpParent}, "cmd", nil)
	if err != nil || prep.Backend != BackendProcessIsolation {
		t.Fatalf("windows strict fallback = (%+v, %v)", prep, err)
	}
	prep.Cleanup()
}

// TestSeatbeltNetworkHelper runs inside Seatbelt as a pure-Go network probe when invoked via APEX_SB_PROBE.
func TestSeatbeltNetworkHelper(t *testing.T) {
	mode := os.Getenv("APEX_SB_PROBE")
	if mode == "" {
		return
	}
	addr := os.Getenv("APEX_SB_ADDR")
	switch mode {
	case "dial":
		conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err != nil {
			t.Fatalf("dial %s failed: %v", addr, err)
		}
		_ = conn.Close()
	case "listen":
		ln, err := net.Listen("tcp", "0.0.0.0:0")
		if err != nil {
			t.Fatalf("listen failed: %v", err)
		}
		_ = ln.Close()
	case "listen-loopback":
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("loopback listen failed: %v", err)
		}
		_ = ln.Close()
	case "udp":
		conn, err := net.Dial("udp", addr)
		if err != nil {
			t.Fatalf("udp dial %s failed: %v", addr, err)
		}
		defer conn.Close()
		if _, err := conn.Write([]byte("x")); err != nil {
			t.Fatalf("udp write %s failed: %v", addr, err)
		}
	default:
		t.Fatalf("unknown probe mode %q", mode)
	}
}

func TestLiveMacOSSeatbeltEnforcement(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("live Seatbelt test runs only on macOS")
	}
	if _, err := exec.LookPath("/usr/bin/sandbox-exec"); err != nil {
		t.Skip("sandbox-exec unavailable")
	}

	base := evalTempDir(t)
	ws := filepath.Join(base, "ws")
	outside := filepath.Join(base, "outside")
	secretDir := filepath.Join(base, "secret")
	if err := os.MkdirAll(ws, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(secretDir, 0o700); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(secretDir, "token.txt")
	if err := os.WriteFile(secretFile, []byte("TOP-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	wsSecret := filepath.Join(ws, "denied-in-ws.txt")
	if err := os.WriteFile(wsSecret, []byte("WS-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}

	policy := Policy{
		WorkspaceRoot: ws,
		Mode:          config.SandboxStrict,
		Network:       config.NetworkDeny,
		DenyPaths:     []string{secretDir, wsSecret},
		ScrubEnv:      true,
	}

	// 1. Can read and write inside WorkspaceRoot.
	prep, err := Prepare(policy, "/bin/sh", []string{"-c", "echo hello > inside.txt && cat inside.txt"})
	if err != nil {
		t.Fatalf("Prepare write-inside: %v", err)
	}
	cmd := exec.Command(prep.Command, prep.Args...)
	cmd.Dir = prep.Dir
	cmd.Env = prep.Env
	out, err := cmd.CombinedOutput()
	prep.Cleanup()
	if err != nil || strings.TrimSpace(string(out)) != "hello" {
		t.Fatalf("expected read/write inside workspace to succeed: err=%v out=%q", err, out)
	}

	// 2. CANNOT write outside WorkspaceRoot.
	outsideTarget := filepath.Join(outside, "escaped.txt")
	prep, err = Prepare(policy, "/bin/sh", []string{"-c", "echo nope > " + outsideTarget})
	if err != nil {
		t.Fatalf("Prepare write-outside: %v", err)
	}
	cmd = exec.Command(prep.Command, prep.Args...)
	cmd.Dir = prep.Dir
	cmd.Env = prep.Env
	_, err = cmd.CombinedOutput()
	prep.Cleanup()
	if err == nil {
		t.Fatalf("expected write outside workspace to fail, but it succeeded")
	}
	if _, statErr := os.Stat(outsideTarget); !os.IsNotExist(statErr) {
		t.Fatalf("file was created outside workspace: %v", statErr)
	}

	// 3. CANNOT read simulated sensitive DenyPaths (both outside and inside workspace) or ~/.ssh.
	for _, target := range []string{secretFile, wsSecret} {
		prep, err = Prepare(policy, "/bin/cat", []string{target})
		if err != nil {
			t.Fatalf("Prepare read-denied(%s): %v", target, err)
		}
		cmd = exec.Command(prep.Command, prep.Args...)
		cmd.Dir = prep.Dir
		cmd.Env = prep.Env
		out, err = cmd.CombinedOutput()
		prep.Cleanup()
		if err == nil || strings.Contains(string(out), "SECRET") || !strings.Contains(strings.ToLower(string(out)), "operation not permitted") {
			t.Fatalf("expected read of denied path %s to be blocked with EPERM: err=%v out=%q", target, err, out)
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		sshDir := filepath.Join(home, ".ssh")
		if _, statErr := os.Stat(sshDir); statErr == nil {
			prep, err = Prepare(policy, "/bin/ls", []string{sshDir})
			if err != nil {
				t.Fatalf("Prepare read ~/.ssh: %v", err)
			}
			cmd = exec.Command(prep.Command, prep.Args...)
			cmd.Dir = prep.Dir
			cmd.Env = prep.Env
			out, err = cmd.CombinedOutput()
			prep.Cleanup()
			if err == nil || !strings.Contains(strings.ToLower(string(out)), "operation not permitted") {
				t.Fatalf("expected ls ~/.ssh to be blocked with EPERM by Seatbelt, got err=%v out=%q", err, out)
			}
		}
	}

	// 4. network: "deny" blocks both outbound TCP dial and socket bind (with EPERM, not launch crash).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	netPolicyDeny := Policy{
		WorkspaceRoot: ws,
		Mode:          config.SandboxStrict,
		Network:       config.NetworkDeny,
		ReadOnlyPaths: []string{exe},
		ScrubEnv:      true,
		ExtraEnv:      []string{"APEX_SB_PROBE=dial", "APEX_SB_ADDR=" + ln.Addr().String()},
	}
	prep, err = Prepare(netPolicyDeny, exe, []string{"-test.run=^TestSeatbeltNetworkHelper$"})
	if err != nil {
		t.Fatalf("Prepare net-deny dial: %v", err)
	}
	cmd = exec.Command(prep.Command, prep.Args...)
	cmd.Dir = prep.Dir
	cmd.Env = prep.Env
	out, err = cmd.CombinedOutput()
	prep.Cleanup()
	if err == nil || !strings.Contains(strings.ToLower(string(out)), "operation not permitted") {
		t.Fatalf("expected outbound dial under network=deny to fail with EPERM, got err=%v out=%q", err, out)
	}

	netPolicyListenDeny := Policy{
		WorkspaceRoot: ws,
		Mode:          config.SandboxStrict,
		Network:       config.NetworkDeny,
		ReadOnlyPaths: []string{exe},
		ScrubEnv:      true,
		ExtraEnv:      []string{"APEX_SB_PROBE=listen"},
	}
	prep, err = Prepare(netPolicyListenDeny, exe, []string{"-test.run=^TestSeatbeltNetworkHelper$"})
	if err != nil {
		t.Fatalf("Prepare net-deny listen: %v", err)
	}
	cmd = exec.Command(prep.Command, prep.Args...)
	cmd.Dir = prep.Dir
	cmd.Env = prep.Env
	out, err = cmd.CombinedOutput()
	prep.Cleanup()
	if err == nil || !strings.Contains(strings.ToLower(string(out)), "operation not permitted") {
		t.Fatalf("expected socket bind under network=deny to fail with EPERM, got err=%v out=%q", err, out)
	}

	// 5. network: "loopback" allows 127.0.0.1 dial & listen, but blocks non-localhost dial and 0.0.0.0 bind.
	netPolicyLoopback := Policy{
		WorkspaceRoot: ws,
		Mode:          config.SandboxStrict,
		Network:       config.NetworkLoopback,
		ReadOnlyPaths: []string{exe},
		ScrubEnv:      true,
		ExtraEnv:      []string{"APEX_SB_PROBE=dial", "APEX_SB_ADDR=" + ln.Addr().String()},
	}
	prep, err = Prepare(netPolicyLoopback, exe, []string{"-test.run=^TestSeatbeltNetworkHelper$"})
	if err != nil {
		t.Fatalf("Prepare net-loopback dial: %v", err)
	}
	cmd = exec.Command(prep.Command, prep.Args...)
	cmd.Dir = prep.Dir
	cmd.Env = prep.Env
	out, err = cmd.CombinedOutput()
	prep.Cleanup()
	if err != nil {
		t.Fatalf("expected outbound dial under network=loopback to succeed, got err=%v out=%q", err, out)
	}

	netPolicyLoopbackListen := Policy{
		WorkspaceRoot: ws,
		Mode:          config.SandboxStrict,
		Network:       config.NetworkLoopback,
		ReadOnlyPaths: []string{exe},
		ScrubEnv:      true,
		ExtraEnv:      []string{"APEX_SB_PROBE=listen-loopback"},
	}
	prep, err = Prepare(netPolicyLoopbackListen, exe, []string{"-test.run=^TestSeatbeltNetworkHelper$"})
	if err != nil {
		t.Fatalf("Prepare net-loopback listen-loopback: %v", err)
	}
	cmd = exec.Command(prep.Command, prep.Args...)
	cmd.Dir = prep.Dir
	cmd.Env = prep.Env
	out, err = cmd.CombinedOutput()
	prep.Cleanup()
	if err != nil {
		t.Fatalf("expected 127.0.0.1:0 listen under network=loopback to succeed, got err=%v out=%q", err, out)
	}

	netPolicyLoopbackExtDial := Policy{
		WorkspaceRoot: ws,
		Mode:          config.SandboxStrict,
		Network:       config.NetworkLoopback,
		ReadOnlyPaths: []string{exe},
		ScrubEnv:      true,
		ExtraEnv:      []string{"APEX_SB_PROBE=dial", "APEX_SB_ADDR=192.0.2.1:80"},
	}
	prep, err = Prepare(netPolicyLoopbackExtDial, exe, []string{"-test.run=^TestSeatbeltNetworkHelper$"})
	if err != nil {
		t.Fatalf("Prepare net-loopback ext dial: %v", err)
	}
	cmd = exec.Command(prep.Command, prep.Args...)
	cmd.Dir = prep.Dir
	cmd.Env = prep.Env
	out, err = cmd.CombinedOutput()
	prep.Cleanup()
	if err == nil || !strings.Contains(strings.ToLower(string(out)), "operation not permitted") {
		t.Fatalf("expected non-localhost dial (192.0.2.1:80) under network=loopback to fail with EPERM, got err=%v out=%q", err, out)
	}

	// Note: macOS Seatbelt SBPL rejects numeric IP literals ("127.0.0.1:*"/"0.0.0.0:*") and treats
	// INADDR_ANY (0.0.0.0) binds as matching "localhost:*". Verify external UDP is also blocked.
	netPolicyLoopbackExtUDP := Policy{
		WorkspaceRoot: ws,
		Mode:          config.SandboxStrict,
		Network:       config.NetworkLoopback,
		ReadOnlyPaths: []string{exe},
		ScrubEnv:      true,
		ExtraEnv:      []string{"APEX_SB_PROBE=udp", "APEX_SB_ADDR=192.0.2.1:53"},
	}
	prep, err = Prepare(netPolicyLoopbackExtUDP, exe, []string{"-test.run=^TestSeatbeltNetworkHelper$"})
	if err != nil {
		t.Fatalf("Prepare net-loopback ext udp: %v", err)
	}
	cmd = exec.Command(prep.Command, prep.Args...)
	cmd.Dir = prep.Dir
	cmd.Env = prep.Env
	out, err = cmd.CombinedOutput()
	prep.Cleanup()
	if err == nil || !strings.Contains(strings.ToLower(string(out)), "operation not permitted") {
		t.Fatalf("expected non-localhost udp (192.0.2.1:53) under network=loopback to fail with EPERM, got err=%v out=%q", err, out)
	}

	// 6. Trusted SystemReadOnlyPaths/SystemWritablePaths allow sibling harness/state dirs while
	//    trailing sensitiveUserPaths() still DENIES ApexCode vault/secret artifacts inside $APEXCODE_STATE_DIR.
	fakeState := filepath.Join(base, "apex-state")
	harnessBin := filepath.Join(fakeState, "harnesses", "bin")
	accountDir := filepath.Join(fakeState, "harnesses", "accounts", "agy", "acc1")
	vaultEnc := filepath.Join(fakeState, "vault.enc")
	if err := os.MkdirAll(harnessBin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(accountDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vaultEnc, []byte("VAULT-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APEXCODE_STATE_DIR", fakeState)

	sysPolicy := Policy{
		WorkspaceRoot:       ws,
		Mode:                config.SandboxStrict,
		Network:             config.NetworkDeny,
		SystemReadOnlyPaths: []string{harnessBin},
		SystemWritablePaths: []string{accountDir},
		ScrubEnv:            true,
	}
	// Can write to trusted accountDir.
	prep, err = Prepare(sysPolicy, "/bin/sh", []string{"-c", "echo ok > " + filepath.Join(accountDir, "state.txt") + " && cat " + filepath.Join(accountDir, "state.txt")})
	if err != nil {
		t.Fatalf("Prepare sysWritable: %v", err)
	}
	cmd = exec.Command(prep.Command, prep.Args...)
	cmd.Dir = prep.Dir
	cmd.Env = prep.Env
	out, err = cmd.CombinedOutput()
	prep.Cleanup()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("expected SystemWritablePaths write to succeed: err=%v out=%q", err, out)
	}
	// CANNOT read vault.enc even if the parent APEXCODE_STATE_DIR were passed as SystemReadOnlyPaths.
	sysParentPolicy := sysPolicy
	sysParentPolicy.SystemReadOnlyPaths = []string{harnessBin, fakeState}
	prep, err = Prepare(sysParentPolicy, "/bin/cat", []string{vaultEnc})
	if err != nil {
		t.Fatalf("Prepare vault.enc deny: %v", err)
	}
	cmd = exec.Command(prep.Command, prep.Args...)
	cmd.Dir = prep.Dir
	cmd.Env = prep.Env
	out, err = cmd.CombinedOutput()
	prep.Cleanup()
	if err == nil || strings.Contains(string(out), "VAULT-SECRET") || !strings.Contains(strings.ToLower(string(out)), "operation not permitted") {
		t.Fatalf("expected vault.enc read to be blocked with EPERM: err=%v out=%q", err, out)
	}
}
