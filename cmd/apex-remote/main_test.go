package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"apex/internal/config"
	"apex/internal/remoteproto"
	"apex/internal/sandbox"
)

func makeTestRoot(t *testing.T) string {
	t.Helper()
	raw := t.TempDir()
	root, err := canonicalizeRoot(raw)
	if err != nil {
		t.Fatalf("canonicalizeRoot(%q): %v", raw, err)
	}
	return root
}

func connectInMemoryServer(t *testing.T, cfg ServerConfig) (*remoteproto.Conn, *Server) {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	srv := newServer(cfg)
	srvConn := srv.attach(c2sR, s2cW)
	cliConn := remoteproto.NewConn(s2cR, c2sW, nil)
	t.Cleanup(func() {
		_ = cliConn.Close()
		_ = srvConn.Close()
		srv.cleanup()
		_ = c2sR.Close()
		_ = s2cR.Close()
	})
	return cliConn, srv
}

func boolPtr(b bool) *bool { return &b }

func TestCmdVersionJSON(t *testing.T) {
	var buf bytes.Buffer
	if err := cmdVersion([]string{"--json"}, &buf); err != nil {
		t.Fatalf("cmdVersion: %v", err)
	}
	var info VersionInfo
	if err := json.Unmarshal(buf.Bytes(), &info); err != nil {
		t.Fatalf("unmarshal VersionInfo: %v (raw=%q)", err, buf.String())
	}
	if info.Version != Version {
		t.Fatalf("version mismatch: got %q want %q", info.Version, Version)
	}
	if info.ProtocolVersion != remoteproto.ProtocolVersion {
		t.Fatalf("protocolVersion mismatch: got %d want %d", info.ProtocolVersion, remoteproto.ProtocolVersion)
	}
	if info.OS != runtime.GOOS || info.Arch != runtime.GOARCH {
		t.Fatalf("platform mismatch: %s/%s", info.OS, info.Arch)
	}
	if len(info.SHA256) != 64 {
		t.Fatalf("expected 64-char sha256 hex, got %q", info.SHA256)
	}
}

func TestCanonicalizeRootRejectsUnsafe(t *testing.T) {
	if _, err := canonicalizeRoot(""); err == nil {
		t.Fatal("expected error for empty root")
	}
	if _, err := canonicalizeRoot("/"); err == nil {
		t.Fatal("expected error for filesystem root")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if _, err := canonicalizeRoot(home); err == nil {
			t.Fatalf("expected error for bare home dir %q", home)
		}
		sshDir := filepath.Join(home, ".ssh")
		if info, sErr := os.Stat(sshDir); sErr == nil && info.IsDir() {
			if _, err := canonicalizeRoot(sshDir); err == nil {
				t.Fatalf("expected error for sensitive path %q", sshDir)
			}
		}
	}
	root := makeTestRoot(t)
	notDir := filepath.Join(root, "file.txt")
	if err := os.WriteFile(notDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := canonicalizeRoot(notDir); err == nil {
		t.Fatal("expected error for non-directory root")
	}
}

func TestConfinePathSecurity(t *testing.T) {
	root := makeTestRoot(t)
	outside := makeTestRoot(t)
	sibling := root + "-sibling"
	if err := os.MkdirAll(sibling, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sibling) })

	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	insideFile := filepath.Join(sub, "ok.txt")
	if err := os.WriteFile(insideFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Valid paths.
	if got, err := confinePath(root, ""); err != nil || got != root {
		t.Fatalf("empty path: got=%q err=%v", got, err)
	}
	if got, err := confinePath(root, "sub/ok.txt"); err != nil || got != insideFile {
		t.Fatalf("rel path: got=%q err=%v", got, err)
	}
	if got, err := confinePath(root, insideFile); err != nil || got != insideFile {
		t.Fatalf("abs inside path: got=%q err=%v", got, err)
	}

	// Invalid/escaping paths.
	bad := []string{
		"../" + filepath.Base(outside),
		"sub/../../" + filepath.Base(outside) + "/x",
		outside,
		sibling,
		filepath.Join(sibling, "secret"),
		"foo\x00bar",
		"foo\nbar",
	}
	for _, p := range bad {
		if got, err := confinePath(root, p); err == nil {
			t.Errorf("confinePath(%q) unexpectedly succeeded: %q", p, got)
		}
	}

	// Symlink escape & dangling symlink escape.
	if runtime.GOOS != "windows" {
		outsideFile := filepath.Join(outside, "secret.txt")
		if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		escapeLink := filepath.Join(root, "escape")
		if err := os.Symlink(outsideFile, escapeLink); err != nil {
			t.Fatal(err)
		}
		if _, err := confinePath(root, "escape"); err == nil {
			t.Error("expected symlink escape to be rejected")
		}
		escapeDir := filepath.Join(root, "escapedir")
		if err := os.Symlink(outside, escapeDir); err != nil {
			t.Fatal(err)
		}
		if _, err := confinePath(root, "escapedir/newfile.txt"); err == nil {
			t.Error("expected symlink dir escape to be rejected")
		}
		dangling := filepath.Join(root, "dangling")
		if err := os.Symlink(filepath.Join(outside, "nonexistent.txt"), dangling); err != nil {
			t.Fatal(err)
		}
		if _, err := confinePath(root, "dangling"); err == nil {
			t.Error("expected dangling symlink escape to be rejected")
		}
	}
}

func TestTightenSandboxPolicyPreventsDowngrade(t *testing.T) {
	root := makeTestRoot(t)
	outside := makeTestRoot(t)
	server := sandbox.Policy{
		WorkspaceRoot: root,
		Mode:          config.SandboxStrict,
		Network:       config.NetworkDeny,
		ScrubEnv:      true,
		AllowFallback: false,
	}

	// Downgrade attempts must fail with CodeForbidden.
	cases := []struct {
		name string
		req  *config.SandboxConfig
	}{
		{"strict to workspace", &config.SandboxConfig{Mode: config.SandboxWorkspace}},
		{"strict to off", &config.SandboxConfig{Mode: config.SandboxOff}},
		{"deny to loopback", &config.SandboxConfig{Network: config.NetworkLoopback}},
		{"deny to allow", &config.SandboxConfig{Network: config.NetworkAllow}},
		{"disable scrubEnv", &config.SandboxConfig{ScrubEnv: boolPtr(false)}},
		{"enable allowFallback", &config.SandboxConfig{AllowFallback: true}},
		{"writablePath outside root", &config.SandboxConfig{WritablePaths: []string{outside}}},
		{"readOnlyPath outside root", &config.SandboxConfig{ReadOnlyPaths: []string{outside}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tightenSandboxPolicy(root, server, tc.req)
			var rpcErr *remoteproto.RPCError
			if !errors.As(err, &rpcErr) || rpcErr.Code != remoteproto.CodeForbidden {
				t.Fatalf("expected CodeForbidden for %s, got %v", tc.name, err)
			}
		})
	}

	// Tightening from workspace/allow -> strict/deny with confined paths succeeds.
	wsServer := sandbox.Policy{
		WorkspaceRoot: root,
		Mode:          config.SandboxWorkspace,
		Network:       config.NetworkAllow,
		ScrubEnv:      true,
	}
	sub := filepath.Join(root, "out")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	merged, err := tightenSandboxPolicy(root, wsServer, &config.SandboxConfig{
		Mode:          config.SandboxStrict,
		Network:       config.NetworkDeny,
		WritablePaths: []string{"out"},
		DenyPaths:     []string{outside},
	})
	if err != nil {
		t.Fatalf("valid tighten failed: %v", err)
	}
	if merged.Mode != config.SandboxStrict || merged.Network != config.NetworkDeny {
		t.Fatalf("unexpected merged policy: %+v", merged)
	}
	if len(merged.WritablePaths) != 1 || merged.WritablePaths[0] != sub {
		t.Fatalf("unexpected writable paths: %+v", merged.WritablePaths)
	}
	if len(merged.DenyPaths) != 1 || merged.DenyPaths[0] != outside {
		t.Fatalf("unexpected deny paths: %+v", merged.DenyPaths)
	}
}

func TestAuthGateAndTokenScrubbing(t *testing.T) {
	root := makeTestRoot(t)
	token := strings.Repeat("a1", 32)
	cli, _ := connectInMemoryServer(t, ServerConfig{
		Root:          root,
		Policy:        sandbox.Policy{WorkspaceRoot: root, Mode: config.SandboxOff, ScrubEnv: true},
		ExpectedToken: token,
		RequireAuth:   true,
	})

	// Reject every non-hello method before auth.
	for _, m := range []string{remoteproto.MethodPing, remoteproto.MethodExec, remoteproto.MethodFSList, remoteproto.MethodFSRead, remoteproto.MethodFSFind, remoteproto.MethodGitStat, remoteproto.MethodACPStart} {
		var out any
		err := cli.Call(context.Background(), m, map[string]any{}, &out)
		var rpcErr *remoteproto.RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != remoteproto.CodeAuthRequired {
			t.Fatalf("method %s before auth: expected CodeAuthRequired, got %v", m, err)
		}
	}

	// Wrong token rejected.
	var hello remoteproto.HelloResponse
	err := cli.Call(context.Background(), remoteproto.MethodHello, remoteproto.HelloRequest{
		ProtocolVersion: remoteproto.ProtocolVersion,
		AuthToken:       "wrong-token",
	}, &hello)
	var rpcErr *remoteproto.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != remoteproto.CodeAuthRequired {
		t.Fatalf("wrong token: expected CodeAuthRequired, got %v", err)
	}

	// Wrong protocol version rejected.
	err = cli.Call(context.Background(), remoteproto.MethodHello, remoteproto.HelloRequest{
		ProtocolVersion: 999,
		AuthToken:       token,
	}, &hello)
	if !errors.As(err, &rpcErr) || rpcErr.Code != remoteproto.CodeInvalidParams {
		t.Fatalf("wrong version: expected CodeInvalidParams, got %v", err)
	}

	// Valid hello succeeds.
	if err := cli.Call(context.Background(), remoteproto.MethodHello, remoteproto.HelloRequest{
		ProtocolVersion: remoteproto.ProtocolVersion,
		AuthToken:       token,
	}, &hello); err != nil {
		t.Fatalf("valid hello failed: %v", err)
	}
	if hello.WorkspaceRoot != root || hello.ProtocolVersion != remoteproto.ProtocolVersion {
		t.Fatalf("unexpected hello response: %+v", hello)
	}

	// Ping succeeds after auth.
	var ping remoteproto.PingResponse
	if err := cli.Call(context.Background(), remoteproto.MethodPing, nil, &ping); err != nil || !ping.OK {
		t.Fatalf("ping after auth failed: ok=%v err=%v", ping.OK, err)
	}

	// Confirm APEX_REMOTE_TOKEN is scrubbed even when explicitly passed in req.Env.
	t.Setenv(remoteproto.TokenEnvVar, token)
	execCmd := "sh"
	execArgs := []string{"-c", "printenv " + remoteproto.TokenEnvVar + " || echo ABSENT"}
	if runtime.GOOS == "windows" {
		execCmd = "cmd.exe"
		execArgs = []string{"/c", "if", "defined", remoteproto.TokenEnvVar, "(echo", "%" + remoteproto.TokenEnvVar + "%)", "else", "(echo", "ABSENT)"}
	}
	var execRes remoteproto.ExecResult
	if err := cli.Call(context.Background(), remoteproto.MethodExec, remoteproto.ExecParams{
		Command: execCmd,
		Args:    execArgs,
		Env:     []string{remoteproto.TokenEnvVar + "=injected-leak", "SAFE_VAR=ok"},
	}, &execRes); err != nil {
		t.Fatalf("exec failed: %v", err)
	}
	if strings.Contains(execRes.Stdout, token) || strings.Contains(execRes.Stdout, "injected-leak") {
		t.Fatalf("token leaked into child env: %q", execRes.Stdout)
	}
	if !strings.Contains(execRes.Stdout, "ABSENT") {
		t.Fatalf("expected ABSENT, got %q", execRes.Stdout)
	}
}

func TestRequireAuthWithEmptyTokenFailsClosed(t *testing.T) {
	root := makeTestRoot(t)
	cli, _ := connectInMemoryServer(t, ServerConfig{
		Root:          root,
		Policy:        sandbox.Policy{WorkspaceRoot: root, Mode: config.SandboxOff},
		ExpectedToken: "",
		RequireAuth:   true,
	})
	var hello remoteproto.HelloResponse
	err := cli.Call(context.Background(), remoteproto.MethodHello, remoteproto.HelloRequest{
		ProtocolVersion: remoteproto.ProtocolVersion,
		AuthToken:       "",
	}, &hello)
	var rpcErr *remoteproto.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != remoteproto.CodeAuthRequired {
		t.Fatalf("expected fail-closed CodeAuthRequired, got %v", err)
	}
}

func TestFSAndGitHandlers(t *testing.T) {
	root := makeTestRoot(t)
	if err := os.WriteFile(filepath.Join(root, "alpha.txt"), []byte("hello world"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".hidden"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "dir")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "beta.go"), []byte("package sub\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cli, _ := connectInMemoryServer(t, ServerConfig{
		Root:   root,
		Policy: sandbox.Policy{WorkspaceRoot: root, Mode: config.SandboxOff},
	})

	// fs.list hides dotfiles by default.
	var listRes remoteproto.FSListResult
	if err := cli.Call(context.Background(), remoteproto.MethodFSList, remoteproto.FSListParams{Path: ""}, &listRes); err != nil {
		t.Fatalf("fs.list: %v", err)
	}
	if len(listRes.Entries) != 2 || !listRes.Entries[0].IsDir || listRes.Entries[0].Name != "dir" {
		t.Fatalf("unexpected entries: %+v", listRes.Entries)
	}
	if listRes.Parent != "" {
		t.Fatalf("expected empty parent at root, got %q", listRes.Parent)
	}

	// fs.list with ShowHidden includes .hidden.
	if err := cli.Call(context.Background(), remoteproto.MethodFSList, remoteproto.FSListParams{ShowHidden: true}, &listRes); err != nil {
		t.Fatalf("fs.list hidden: %v", err)
	}
	if len(listRes.Entries) != 3 {
		t.Fatalf("expected 3 entries with hidden, got %d", len(listRes.Entries))
	}

	// fs.read truncation.
	var readRes remoteproto.FSReadResult
	if err := cli.Call(context.Background(), remoteproto.MethodFSRead, remoteproto.FSReadParams{Path: "alpha.txt", MaxBytes: 5}, &readRes); err != nil {
		t.Fatalf("fs.read: %v", err)
	}
	data, _ := base64.StdEncoding.DecodeString(readRes.DataBase64)
	if string(data) != "hello" || !readRes.Truncated || readRes.Size != 11 {
		t.Fatalf("unexpected read result: data=%q trunc=%v size=%d", data, readRes.Truncated, readRes.Size)
	}

	// fs.find query + limit.
	var findRes remoteproto.FSFindResult
	if err := cli.Call(context.Background(), remoteproto.MethodFSFind, remoteproto.FSFindParams{Query: "beta"}, &findRes); err != nil {
		t.Fatalf("fs.find: %v", err)
	}
	if len(findRes.Paths) != 1 || findRes.Paths[0] != "dir/beta.go" {
		t.Fatalf("unexpected find paths: %+v", findRes.Paths)
	}

	// Git tests (skip if git missing).
	if _, err := exec.LookPath("git"); err == nil {
		runGit := func(args ...string) {
			t.Helper()
			c := exec.Command("git", append([]string{"-C", root}, args...)...)
			c.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=t@example.com",
				"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=t@example.com",
			)
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, out)
			}
		}
		runGit("init", "-b", "main")
		runGit("add", "alpha.txt")
		runGit("commit", "-m", "init")
		if err := os.WriteFile(filepath.Join(root, "alpha.txt"), []byte("hello modified\n"+strings.Repeat("x", 400)), 0o600); err != nil {
			t.Fatal(err)
		}

		var br remoteproto.GitBranchResult
		if err := cli.Call(context.Background(), remoteproto.MethodGitBr, remoteproto.GitBranchParams{}, &br); err != nil {
			t.Fatalf("git.branch: %v", err)
		}
		if br.Branch != "main" {
			t.Fatalf("expected branch main, got %q", br.Branch)
		}

		var st remoteproto.GitStatusResult
		if err := cli.Call(context.Background(), remoteproto.MethodGitStat, remoteproto.GitStatusParams{MaxDiffBytes: 80}, &st); err != nil {
			t.Fatalf("git.status: %v", err)
		}
		if st.Branch != "main" || !st.Truncated || len(st.Diff) > 80 {
			t.Fatalf("unexpected git status: branch=%q trunc=%v diffLen=%d", st.Branch, st.Truncated, len(st.Diff))
		}
		foundAlpha := false
		for _, f := range st.Files {
			if f.Path == "alpha.txt" {
				foundAlpha = true
			}
		}
		if !foundAlpha {
			t.Fatalf("expected alpha.txt in git status files: %+v", st.Files)
		}
	}
}

func TestExecValidationTimeoutAndOutputCap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell test runs on unix")
	}
	root := makeTestRoot(t)
	cli, _ := connectInMemoryServer(t, ServerConfig{
		Root:   root,
		Policy: sandbox.Policy{WorkspaceRoot: root, Mode: config.SandboxOff},
	})

	// Leading '-' command rejected.
	var res remoteproto.ExecResult
	if err := cli.Call(context.Background(), remoteproto.MethodExec, remoteproto.ExecParams{Command: "-c"}, &res); err == nil {
		t.Fatal("expected leading '-' command to be rejected")
	}

	// Timeout enforcement.
	if err := cli.Call(context.Background(), remoteproto.MethodExec, remoteproto.ExecParams{
		Command:   "sleep",
		Args:      []string{"5"},
		TimeoutMs: 150,
	}, &res); err != nil {
		t.Fatalf("exec sleep: %v", err)
	}
	if !res.TimedOut {
		t.Fatalf("expected TimedOut=true, got %+v", res)
	}

	// Bounded output.
	if err := cli.Call(context.Background(), remoteproto.MethodExec, remoteproto.ExecParams{
		Command:        "sh",
		Args:           []string{"-c", "printf '%0200d' 0"},
		MaxOutputBytes: 64,
	}, &res); err != nil {
		t.Fatalf("exec cap: %v", err)
	}
	if len(res.Stdout) != 64 {
		t.Fatalf("expected stdout capped to 64 bytes, got %d", len(res.Stdout))
	}
}

func TestACPBridgeLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh mock agent runs on unix")
	}
	root := makeTestRoot(t)
	binDir := t.TempDir()
	mockAgent := filepath.Join(binDir, "mock-agent")
	script := "#!/bin/sh\nwhile IFS= read -r line; do\n  printf '%s\\n' \"$line\"\ndone\n"
	if err := os.WriteFile(mockAgent, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	cli, _ := connectInMemoryServer(t, ServerConfig{
		Root:   root,
		Policy: sandbox.Policy{WorkspaceRoot: root, Mode: config.SandboxOff},
	})

	msgCh := make(chan remoteproto.ACPMessageNotification, 4)
	exitCh := make(chan remoteproto.ACPExitNotification, 4)
	cli.SetNotificationHandler(func(method string, params json.RawMessage) {
		switch method {
		case remoteproto.MethodACPMsg:
			var n remoteproto.ACPMessageNotification
			if err := json.Unmarshal(params, &n); err == nil {
				msgCh <- n
			}
		case remoteproto.MethodACPClose:
			var n remoteproto.ACPExitNotification
			if err := json.Unmarshal(params, &n); err == nil {
				exitCh <- n
			}
		}
	})

	// Reject harness with path traversal.
	var startRes remoteproto.ACPStartResult
	if err := cli.Call(context.Background(), remoteproto.MethodACPStart, remoteproto.ACPStartParams{
		SessionID: "bad",
		Harness:   "../sh",
	}, &startRes); err == nil {
		t.Fatal("expected traversal harness to be rejected")
	}

	if err := cli.Call(context.Background(), remoteproto.MethodACPStart, remoteproto.ACPStartParams{
		SessionID: "s1",
		Harness:   "mock-agent",
	}, &startRes); err != nil {
		t.Fatalf("acp.start: %v", err)
	}
	if startRes.SessionID != "s1" || startRes.GuestCwd != root {
		t.Fatalf("unexpected startRes: %+v", startRes)
	}

	payload := json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if err := cli.Call(context.Background(), remoteproto.MethodACPSend, remoteproto.ACPSendParams{
		SessionID: "s1",
		Payload:   payload,
	}, nil); err != nil {
		t.Fatalf("acp.send: %v", err)
	}

	select {
	case got := <-msgCh:
		if got.SessionID != "s1" || string(got.Payload) != string(payload) {
			t.Fatalf("unexpected acp message: %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for acp.message")
	}

	if err := cli.Call(context.Background(), remoteproto.MethodACPStop, remoteproto.ACPStopParams{SessionID: "s1"}, nil); err != nil {
		t.Fatalf("acp.stop: %v", err)
	}

	select {
	case ex := <-exitCh:
		if ex.SessionID != "s1" {
			t.Fatalf("unexpected acp.exit: %+v", ex)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for acp.exit")
	}
}

func TestDaemonFailClosedSecurity(t *testing.T) {
	strongToken := strings.Repeat("f0", 32)
	// Non-loopback without TLS must fail.
	if _, err := listenDaemon("0.0.0.0:0", "", "", "", strongToken); err == nil {
		t.Fatal("expected non-loopback without TLS to fail")
	}
	// Non-loopback with incomplete TLS must fail.
	if _, err := listenDaemon("0.0.0.0:0", "a", "", "", strongToken); err == nil {
		t.Fatal("expected TLS cert without key to fail")
	}
	if _, err := listenDaemon("0.0.0.0:0", "", "", "ca", strongToken); err == nil {
		t.Fatal("expected client CA without cert/key to fail")
	}
	// Non-loopback with TLS but short token must fail.
	certDir := t.TempDir()
	_, sCert, sKey, _, _ := generateTestMTLS(t, certDir)
	if _, err := listenDaemon("0.0.0.0:0", sCert, sKey, "", "short"); err == nil {
		t.Fatal("expected non-loopback TLS with short token to fail")
	}
	// Short token must fail.
	if _, err := listenDaemon("127.0.0.1:0", "", "", "", "short"); err == nil {
		t.Fatal("expected short token to fail")
	}

	// Token file permissions check on Unix.
	if runtime.GOOS != "windows" {
		dir := t.TempDir()
		badFile := filepath.Join(dir, "tok-bad")
		if err := os.WriteFile(badFile, []byte(strongToken), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := readTokenFile(badFile); err == nil {
			t.Fatal("expected group/world readable token file to be rejected")
		}
		goodFile := filepath.Join(dir, "tok-good")
		if err := os.WriteFile(goodFile, []byte(strongToken+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := readTokenFile(goodFile)
		if err != nil || got != strongToken {
			t.Fatalf("readTokenFile good: got=%q err=%v", got, err)
		}
	}
}

func generateTestMTLS(t *testing.T, dir string) (caFile, serverCert, serverKey string, clientCert tls.Certificate, caPool *x509.CertPool) {
	t.Helper()
	makeKey := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	writePEM := func(path, typ string, der []byte) {
		b := pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der})
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Now()
	caKey := makeKey()
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	caFile = filepath.Join(dir, "ca.pem")
	writePEM(caFile, "CERTIFICATE", caDER)

	// Server cert for 127.0.0.1.
	sKey := makeKey()
	sTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	sDER, err := x509.CreateCertificate(rand.Reader, sTmpl, caCert, &sKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	sKeyDER, _ := x509.MarshalECPrivateKey(sKey)
	serverCert = filepath.Join(dir, "server.pem")
	serverKey = filepath.Join(dir, "server.key")
	writePEM(serverCert, "CERTIFICATE", sDER)
	writePEM(serverKey, "EC PRIVATE KEY", sKeyDER)

	// Client cert.
	cKey := makeKey()
	cTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(3),
		Subject:      pkix.Name{CommonName: "test-client"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	cDER, err := x509.CreateCertificate(rand.Reader, cTmpl, caCert, &cKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	cKeyDER, _ := x509.MarshalECPrivateKey(cKey)
	clientCert, err = tls.X509KeyPair(
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cDER}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: cKeyDER}),
	)
	if err != nil {
		t.Fatal(err)
	}
	caPool = x509.NewCertPool()
	caPool.AddCert(caCert)
	return caFile, serverCert, serverKey, clientCert, caPool
}

func TestDaemonMutualTLS13RoundTrip(t *testing.T) {
	root := makeTestRoot(t)
	certDir := t.TempDir()
	caFile, sCert, sKey, cCert, caPool := generateTestMTLS(t, certDir)
	token := strings.Repeat("9a", 32)

	ln, err := listenDaemon("127.0.0.1:0", sCert, sKey, caFile, token)
	if err != nil {
		t.Fatalf("listenDaemon mTLS: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = serveDaemonListener(ctx, ln, ServerConfig{
			Root:          root,
			Policy:        sandbox.Policy{WorkspaceRoot: root, Mode: config.SandboxOff},
			ExpectedToken: token,
			RequireAuth:   true,
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	// Connection without client certificate must fail mTLS handshake.
	noClientConn, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{
		RootCAs:    caPool,
		MinVersion: tls.VersionTLS13,
	})
	if err == nil {
		// In TLS 1.3, client cert rejection arrives on the first read.
		buf := make([]byte, 1)
		_ = noClientConn.SetReadDeadline(time.Now().Add(time.Second))
		_, rErr := noClientConn.Read(buf)
		_ = noClientConn.Close()
		if rErr == nil {
			t.Fatal("expected mTLS rejection without client certificate")
		}
	}

	// Valid mTLS client succeeds with TLS 1.3.
	conn, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{
		RootCAs:      caPool,
		Certificates: []tls.Certificate{cCert},
		MinVersion:   tls.VersionTLS13,
	})
	if err != nil {
		t.Fatalf("valid mTLS dial failed: %v", err)
	}
	if conn.ConnectionState().Version != tls.VersionTLS13 {
		t.Fatalf("expected TLS 1.3, got 0x%x", conn.ConnectionState().Version)
	}
	rpc := remoteproto.NewConn(conn, conn, nil)
	defer rpc.Close()

	var hello remoteproto.HelloResponse
	if err := rpc.Call(context.Background(), remoteproto.MethodHello, remoteproto.HelloRequest{
		ProtocolVersion: remoteproto.ProtocolVersion,
		AuthToken:       token,
	}, &hello); err != nil {
		t.Fatalf("hello over mTLS: %v", err)
	}
	var ping remoteproto.PingResponse
	if err := rpc.Call(context.Background(), remoteproto.MethodPing, nil, &ping); err != nil || !ping.OK {
		t.Fatalf("ping over mTLS: ok=%v err=%v", ping.OK, err)
	}
}

func TestDaemonTLS13TokenOnlyRoundTrip(t *testing.T) {
	root := makeTestRoot(t)
	certDir := t.TempDir()
	_, sCert, sKey, _, caPool := generateTestMTLS(t, certDir)
	token := strings.Repeat("bc", 32)

	// Without --tls-client-ca, TLS 1.3 + bearer token is accepted (compatible with DialHelperDaemon).
	ln, err := listenDaemon("127.0.0.1:0", sCert, sKey, "", token)
	if err != nil {
		t.Fatalf("listenDaemon TLS 1.3 token-only: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = serveDaemonListener(ctx, ln, ServerConfig{
			Root:          root,
			Policy:        sandbox.Policy{WorkspaceRoot: root, Mode: config.SandboxOff},
			ExpectedToken: token,
			RequireAuth:   true,
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	conn, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{
		RootCAs:    caPool,
		MinVersion: tls.VersionTLS13,
	})
	if err != nil {
		t.Fatalf("TLS 1.3 dial failed: %v", err)
	}
	if conn.ConnectionState().Version != tls.VersionTLS13 {
		t.Fatalf("expected TLS 1.3, got 0x%x", conn.ConnectionState().Version)
	}
	rpc := remoteproto.NewConn(conn, conn, nil)
	defer rpc.Close()

	// Unauthenticated ping must still fail closed.
	var ping remoteproto.PingResponse
	if err := rpc.Call(context.Background(), remoteproto.MethodPing, nil, &ping); err == nil {
		t.Fatal("expected ping before hello to fail closed")
	}

	var hello remoteproto.HelloResponse
	if err := rpc.Call(context.Background(), remoteproto.MethodHello, remoteproto.HelloRequest{
		ProtocolVersion: remoteproto.ProtocolVersion,
		AuthToken:       token,
	}, &hello); err != nil {
		t.Fatalf("hello over TLS 1.3 token-only failed: %v", err)
	}
	if err := rpc.Call(context.Background(), remoteproto.MethodPing, nil, &ping); err != nil || !ping.OK {
		t.Fatalf("ping over TLS 1.3 token-only failed: ok=%v err=%v", ping.OK, err)
	}
}

func TestShutdownClosesConnection(t *testing.T) {
	root := makeTestRoot(t)
	cli, _ := connectInMemoryServer(t, ServerConfig{
		Root:   root,
		Policy: sandbox.Policy{WorkspaceRoot: root, Mode: config.SandboxOff},
	})
	var res map[string]bool
	if err := cli.Call(context.Background(), remoteproto.MethodShutdown, nil, &res); err != nil {
		t.Fatalf("shutdown call failed: %v", err)
	}
	if !res["ok"] {
		t.Fatalf("expected ok=true, got %+v", res)
	}
	select {
	case <-cli.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("connection did not close after remote/shutdown")
	}
}

func TestCmdRunPureStdoutAndExitCode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh test runs on unix")
	}
	root := makeTestRoot(t)
	t.Setenv(remoteproto.TokenEnvVar, "super-secret-token")

	origStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	code, runErr := cmdRun([]string{
		"--root", root,
		"--sandbox", config.SandboxOff,
		"--", "sh", "-c", "printf 'PURE_JSON'; printenv " + remoteproto.TokenEnvVar + " || true; exit 7",
	})
	_ = w.Close()
	os.Stdout = origStdout

	var out bytes.Buffer
	_, _ = io.Copy(&out, r)
	_ = r.Close()

	if runErr != nil {
		t.Fatalf("cmdRun error: %v", runErr)
	}
	if code != 7 {
		t.Fatalf("expected exit code 7, got %d", code)
	}
	if out.String() != "PURE_JSON" {
		t.Fatalf("expected pure stdout 'PURE_JSON' with no banner or token, got %q", out.String())
	}
}

func TestOverrideBwrapChdir(t *testing.T) {
	prep := sandbox.PreparedCommand{
		Backend: sandbox.BackendBubblewrap,
		Dir:     "/ws",
		Args:    []string{"--bind", "/ws", "/ws", "--chdir", "/ws", "--", "sh", "--chdir", "/keep"},
	}
	got := overrideBwrapChdir(prep, "/ws/sub")
	if got[4] != "/ws/sub" {
		t.Fatalf("expected bwrap --chdir updated to /ws/sub, got %q", got[4])
	}
	if got[8] != "/keep" {
		t.Fatalf("expected post-'--' args untouched, got %q", got[8])
	}
	// Original slice must not be mutated.
	if prep.Args[4] != "/ws" {
		t.Fatalf("original prep.Args was mutated: %q", prep.Args[4])
	}
}

func TestCmdRunPassEnvAndActiveSandboxScrubbing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh test runs on unix")
	}
	root := makeTestRoot(t)
	t.Setenv("ANTHROPIC_API_KEY", "sk-test-secret-123")
	t.Setenv("LD_PRELOAD", "/tmp/evil.so")
	t.Setenv(remoteproto.TokenEnvVar, "rpc-token-secret")

	// Blocked keys must be rejected by --pass-env.
	for _, blocked := range []string{remoteproto.TokenEnvVar, "LD_PRELOAD", "DYLD_INSERT_LIBRARIES"} {
		code, err := cmdRun([]string{
			"--root", root,
			"--sandbox", config.SandboxOff,
			"--pass-env", blocked,
			"--", "true",
		})
		if err == nil || code != 2 {
			t.Fatalf("expected --pass-env %s rejected with code 2, got code=%d err=%v", blocked, code, err)
		}
	}

	// Capture stdout from cmdRun with --pass-env inside active workspace sandbox (or off if unavailable).
	sbMode := config.SandboxWorkspace
	if !sandbox.DetectCapabilities().Available {
		sbMode = config.SandboxOff
	}
	runCapture := func(args ...string) (int, string, error) {
		origStdout := os.Stdout
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout = w
		code, runErr := cmdRun(args)
		_ = w.Close()
		os.Stdout = origStdout
		var out bytes.Buffer
		_, _ = io.Copy(&out, r)
		_ = r.Close()
		return code, out.String(), runErr
	}

	code, out, err := runCapture(
		"--root", root,
		"--sandbox", sbMode,
		"--pass-env", "ANTHROPIC_API_KEY",
		"--", "sh", "-c", "printf 'KEY=%s|LD=%s|TOK=%s' \"${ANTHROPIC_API_KEY:-}\" \"${LD_PRELOAD:-}\" \"${APEX_REMOTE_TOKEN:-}\"",
	)
	if err != nil || code != 0 {
		t.Fatalf("cmdRun --pass-env failed: code=%d err=%v out=%q", code, err, out)
	}
	if out != "KEY=sk-test-secret-123|LD=|TOK=" {
		t.Fatalf("unexpected env inside sandboxed child: %q", out)
	}

	// Even with --no-scrub-env on active sandbox, APEX_REMOTE_TOKEN and LD_PRELOAD must be scrubbed.
	t.Setenv(remoteproto.TokenEnvVar, "rpc-token-secret")
	t.Setenv("LD_PRELOAD", "/tmp/evil.so")
	code, out, err = runCapture(
		"--root", root,
		"--sandbox", sbMode,
		"--no-scrub-env",
		"--", "sh", "-c", "printf 'LD=%s|TOK=%s' \"${LD_PRELOAD:-}\" \"${APEX_REMOTE_TOKEN:-}\"",
	)
	if err != nil || code != 0 {
		t.Fatalf("cmdRun --no-scrub-env failed: code=%d err=%v out=%q", code, err, out)
	}
	if out != "LD=|TOK=" {
		t.Fatalf("expected LD_PRELOAD and APEX_REMOTE_TOKEN scrubbed even with --no-scrub-env, got %q", out)
	}
}

func TestResolveACPHarnessAndHelloAgents(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix PATH binary test")
	}
	binDir := t.TempDir()
	mkBin := func(name string) {
		p := filepath.Join(binDir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Empty isolated PATH first: claude should default to claude-agent-acp, codex -> codex-acp, agy -> agy + ["acp","--stdio"].
	t.Setenv("PATH", binDir)
	bin, args, err := resolveACPHarness("claude")
	if err != nil || bin != "claude-agent-acp" || len(args) != 0 {
		t.Fatalf("claude default: bin=%q args=%v err=%v", bin, args, err)
	}
	bin, args, err = resolveACPHarness("codex")
	if err != nil || bin != "codex-acp" || len(args) != 0 {
		t.Fatalf("codex default: bin=%q args=%v err=%v", bin, args, err)
	}
	bin, args, err = resolveACPHarness("agy")
	if err != nil || bin != "agy" || len(args) != 2 || args[0] != "acp" || args[1] != "--stdio" {
		t.Fatalf("agy default: bin=%q args=%v err=%v", bin, args, err)
	}

	// Fallback to claude-code-acp when claude-agent-acp absent.
	mkBin("claude-code-acp")
	mkBin("codex-acp")
	mkBin("agy")
	bin, _, err = resolveACPHarness("claude")
	if err != nil || bin != "claude-code-acp" {
		t.Fatalf("claude fallback: bin=%q err=%v", bin, err)
	}

	root := makeTestRoot(t)
	cli, _ := connectInMemoryServer(t, ServerConfig{
		Root:   root,
		Policy: sandbox.Policy{WorkspaceRoot: root, Mode: config.SandboxOff},
	})
	var hello remoteproto.HelloResponse
	if err := cli.Call(context.Background(), remoteproto.MethodHello, remoteproto.HelloRequest{
		ProtocolVersion: remoteproto.ProtocolVersion,
	}, &hello); err != nil {
		t.Fatalf("hello failed: %v", err)
	}
	got := strings.Join(hello.AvailableAgents, ",")
	if got != "agy,claude,codex" {
		t.Fatalf("expected AvailableAgents=[agy claude codex], got %v", hello.AvailableAgents)
	}

	// Prefer claude-agent-acp over claude-code-acp when both present.
	mkBin("claude-agent-acp")
	bin, _, err = resolveACPHarness("claude")
	if err != nil || bin != "claude-agent-acp" {
		t.Fatalf("claude primary: bin=%q err=%v", bin, err)
	}
}

func TestGitDisablesFSMonitor(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	if runtime.GOOS == "windows" {
		t.Skip("sh fsmonitor test runs on unix")
	}
	root := makeTestRoot(t)
	marker := filepath.Join(t.TempDir(), "fsmonitor-ran")
	runGit := func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", root}, args...)...)
		c.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=t@example.com",
		)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "a.txt")
	runGit("commit", "-m", "init")
	textconvMarker := filepath.Join(t.TempDir(), "textconv-ran")
	if err := os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("*.txt diff=evil\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".gitattributes")
	runGit("commit", "-m", "attrs")
	runGit("config", "core.fsmonitor", "touch "+marker)
	runGit("config", "diff.evil.textconv", "touch "+textconvMarker+" #")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cli, _ := connectInMemoryServer(t, ServerConfig{
		Root:   root,
		Policy: sandbox.Policy{WorkspaceRoot: root, Mode: config.SandboxOff},
	})
	var st remoteproto.GitStatusResult
	if err := cli.Call(context.Background(), remoteproto.MethodGitStat, remoteproto.GitStatusParams{}, &st); err != nil {
		t.Fatalf("git.status: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("core.fsmonitor executed unexpectedly (marker %s exists)", marker)
	}
	if _, err := os.Stat(textconvMarker); err == nil {
		t.Fatalf("diff textconv driver executed unexpectedly (marker %s exists)", textconvMarker)
	}
}
