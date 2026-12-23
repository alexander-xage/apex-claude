package envexec

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"apex/app/internal/acp"
	"apex/app/internal/vault"
	"apex/internal/config"
	"apex/internal/remoteproto"
	"apex/internal/sandbox"
)

type fakeStdinRunner struct {
	*fakeRunner
	stdinCalls []recordedStdinCall
}

type recordedStdinCall struct {
	name  string
	args  []string
	env   []string
	stdin []byte
}

func (f *fakeStdinRunner) RunWithStdin(_ context.Context, name string, args []string, dir string, env []string, stdin io.Reader, maxOutput int) (ExecResult, error) {
	var data []byte
	if stdin != nil {
		data, _ = io.ReadAll(stdin)
	}
	f.mu.Lock()
	f.stdinCalls = append(f.stdinCalls, recordedStdinCall{
		name:  name,
		args:  append([]string(nil), args...),
		env:   append([]string(nil), env...),
		stdin: data,
	})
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

func writeTestBundle(t *testing.T, entries []struct {
	osName, arch, filename string
	data                   []byte
	manifestSHA            string // empty => compute real SHA
	sizeOverride           int64
}, protoVer int) string {
	t.Helper()
	dir := t.TempDir()
	type mEntry struct {
		OS        string `json:"os"`
		Arch      string `json:"arch"`
		Filename  string `json:"filename"`
		SHA256    string `json:"sha256"`
		SizeBytes int64  `json:"sizeBytes"`
	}
	var list []mEntry
	for _, e := range entries {
		sum := sha256.Sum256(e.data)
		sha := hex.EncodeToString(sum[:])
		if e.manifestSHA != "" {
			sha = e.manifestSHA
		}
		if filepath.Base(e.filename) == e.filename {
			if err := os.WriteFile(filepath.Join(dir, e.filename), e.data, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		size := int64(len(e.data))
		if e.sizeOverride != 0 {
			size = e.sizeOverride
		}
		list = append(list, mEntry{
			OS:        e.osName,
			Arch:      e.arch,
			Filename:  e.filename,
			SHA256:    sha,
			SizeBytes: size,
		})
	}
	if protoVer == 0 {
		protoVer = remoteproto.ProtocolVersion
	}
	manifest := map[string]any{
		"version":         "0.1.0",
		"protocolVersion": protoVer,
		"binaries":        list,
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "checksums.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestHelperBundleStatusVerificationAndSecurity(t *testing.T) {
	t.Setenv(helpersEnvVar, "")

	t.Run("missing dir reports unavailable", func(t *testing.T) {
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, newFakeRunner(), "darwin")
		mgr.SetHelpersDir(filepath.Join(t.TempDir(), "does-not-exist"))
		info := mgr.HelperBundleStatus()
		if info.Available || info.Error == "" || info.Binaries == nil {
			t.Fatalf("unexpected missing bundle info: %+v", info)
		}
	})

	t.Run("valid manifest verifies live SHA-256", func(t *testing.T) {
		dir := writeTestBundle(t, []struct {
			osName, arch, filename string
			data                   []byte
			manifestSHA            string
			sizeOverride           int64
		}{
			{osName: "linux", arch: "amd64", filename: "apex-remote-linux-amd64", data: []byte("fake-elf-binary")},
			{osName: "darwin", arch: "arm64", filename: "apex-remote-darwin-arm64", data: []byte("fake-macho-binary")},
		}, 1)
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, newFakeRunner(), "darwin")
		mgr.SetHelpersDir(dir)
		info := mgr.HelperBundleStatus()
		if !info.Available || info.Version != "0.1.0" || info.ProtocolVersion != 1 || len(info.Binaries) != 2 {
			t.Fatalf("unexpected bundle info: %+v", info)
		}
		for _, b := range info.Binaries {
			if !b.Verified {
				t.Fatalf("expected binary %s verified: %+v", b.Filename, b)
			}
		}
	})

	t.Run("tampered binary fails verification", func(t *testing.T) {
		dir := writeTestBundle(t, []struct {
			osName, arch, filename string
			data                   []byte
			manifestSHA            string
			sizeOverride           int64
		}{
			{osName: "linux", arch: "amd64", filename: "apex-remote-linux-amd64", data: []byte("tampered"), manifestSHA: strings.Repeat("a", 64)},
		}, 1)
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, newFakeRunner(), "darwin")
		mgr.SetHelpersDir(dir)
		info := mgr.HelperBundleStatus()
		if info.Available || len(info.Binaries) != 1 || info.Binaries[0].Verified {
			t.Fatalf("expected tampered binary rejected: %+v", info)
		}
	})

	t.Run("symlink binary and traversal filename rejected", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "outside-bin")
		outsideData := []byte("real-data")
		if err := os.WriteFile(outside, outsideData, 0o755); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(outsideData)

		// Traversal filename check always runs on all platforms.
		travDir := t.TempDir()
		travManifest := map[string]any{
			"version":         "0.1.0",
			"protocolVersion": 1,
			"binaries": []map[string]any{
				{"os": "darwin", "arch": "arm64", "filename": "../escape", "sha256": hex.EncodeToString(sum[:]), "sizeBytes": len(outsideData)},
			},
		}
		travRaw, _ := json.Marshal(travManifest)
		if err := os.WriteFile(filepath.Join(travDir, "checksums.json"), travRaw, 0o644); err != nil {
			t.Fatal(err)
		}
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, newFakeRunner(), "darwin")
		mgr.SetHelpersDir(travDir)
		info := mgr.HelperBundleStatus()
		if info.Available {
			t.Fatalf("expected traversal bundle unavailable: %+v", info)
		}
		for _, b := range info.Binaries {
			if b.Verified {
				t.Fatalf("binary %q must not verify", b.Filename)
			}
		}

		t.Run("symlink binary", func(t *testing.T) {
			dir := t.TempDir()
			createTestSymlink(t, outside, filepath.Join(dir, "sym-bin"))
			manifest := map[string]any{
				"version":         "0.1.0",
				"protocolVersion": 1,
				"binaries": []map[string]any{
					{"os": "linux", "arch": "amd64", "filename": "sym-bin", "sha256": hex.EncodeToString(sum[:]), "sizeBytes": len(outsideData)},
				},
			}
			raw, _ := json.Marshal(manifest)
			if err := os.WriteFile(filepath.Join(dir, "checksums.json"), raw, 0o644); err != nil {
				t.Fatal(err)
			}
			mgrSym := NewManagerWithRunner(t.TempDir(), nil, nil, newFakeRunner(), "darwin")
			mgrSym.SetHelpersDir(dir)
			symInfo := mgrSym.HelperBundleStatus()
			if symInfo.Available {
				t.Fatalf("expected symlink bundle unavailable: %+v", symInfo)
			}
			for _, b := range symInfo.Binaries {
				if b.Verified {
					t.Fatalf("binary %q must not verify", b.Filename)
				}
			}
		})
	})

	t.Run("symlink manifest rejected", func(t *testing.T) {
		realDir := writeTestBundle(t, []struct {
			osName, arch, filename string
			data                   []byte
			manifestSHA            string
			sizeOverride           int64
		}{
			{osName: "linux", arch: "amd64", filename: "apex-remote-linux-amd64", data: []byte("ok")},
		}, 1)
		dir := t.TempDir()
		createTestSymlink(t, filepath.Join(realDir, "checksums.json"), filepath.Join(dir, "checksums.json"))
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, newFakeRunner(), "darwin")
		mgr.SetHelpersDir(dir)
		info := mgr.HelperBundleStatus()
		if info.Available || !strings.Contains(info.Error, "non-symlink") {
			t.Fatalf("expected symlink manifest rejected, got %+v", info)
		}
	})
}

func TestBootstrapHelperLocalAndRemote(t *testing.T) {
	t.Setenv(helpersEnvVar, "")
	linuxBin := []byte("#!/bin/sh\necho fake-apex-remote-linux-amd64\n")
	linuxSum := sha256.Sum256(linuxBin)
	linuxSHA := hex.EncodeToString(linuxSum[:])

	hostBin := []byte("fake-host-apex-remote")
	bundleDir := writeTestBundle(t, []struct {
		osName, arch, filename string
		data                   []byte
		manifestSHA            string
		sizeOverride           int64
	}{
		{osName: "linux", arch: "amd64", filename: "apex-remote-linux-amd64", data: linuxBin},
		{osName: runtime.GOOS, arch: runtime.GOARCH, filename: "apex-remote-host", data: hostBin},
	}, remoteproto.ProtocolVersion)

	t.Run("local bootstrap verifies host binary", func(t *testing.T) {
		fr := newFakeRunner()
		fr.handler = func(name string, args []string, _ []string) (ExecResult, error) {
			if slices.Equal(args, []string{"version", "--json"}) {
				return ExecResult{Stdout: `{"version":"0.1.0","protocolVersion":1,"os":"` + runtime.GOOS + `","arch":"` + runtime.GOARCH + `","sandboxCaps":{"os":"` + runtime.GOOS + `","arch":"` + runtime.GOARCH + `","backend":"seatbelt","available":true}}`}, nil
			}
			return ExecResult{}, nil
		}
		em := &fakeEmitter{}
		mgr := NewManagerWithRunner(t.TempDir(), nil, em, fr, runtime.GOOS)
		mgr.SetHelpersDir(bundleDir)
		spec := WorkspaceSpec{WorkspaceID: "ws-local", RepoRoot: t.TempDir(), Config: config.EnvironmentConfig{Target: config.EnvLocal}}
		res, err := mgr.BootstrapHelper(context.Background(), spec)
		if err != nil {
			t.Fatal(err)
		}
		if res.Uploaded || !res.Verified || res.Version != "0.1.0" || res.ProtocolVersion != 1 || res.SandboxCaps == nil {
			t.Fatalf("unexpected local bootstrap result: %+v", res)
		}
		if !slices.Contains(em.events, EventEnvironmentChanged) {
			t.Fatalf("expected %s event emitted", EventEnvironmentChanged)
		}
	})

	t.Run("remote bootstrap uploads once then skips when SHA matches", func(t *testing.T) {
		existingSHA := ""
		fr := &fakeStdinRunner{fakeRunner: newFakeRunner()}
		fr.handler = func(_ string, args []string, _ []string) (ExecResult, error) {
			joined := strings.Join(args, " ")
			switch {
			case strings.Contains(joined, "DEST:"):
				out := "OS:Linux\nARCH:x86_64\nDEST:/home/alice/.local/share/apex-remote/bin/apex-remote\n"
				if existingSHA != "" {
					out += "SHA:" + existingSHA + "\n"
				}
				return ExecResult{Stdout: out}, nil
			case strings.Contains(joined, "chmod 0700"):
				existingSHA = linuxSHA
				return ExecResult{Stdout: "INSTALLED:/home/alice/.local/share/apex-remote/bin/apex-remote\n"}, nil
			case strings.Contains(joined, "version --json"):
				return ExecResult{Stdout: `{"version":"0.1.0","protocolVersion":1,"os":"linux","arch":"amd64","sandboxCaps":{"os":"linux","arch":"amd64","backend":"bwrap","available":true,"networkIsolation":true,"fsReadOnlyEnforced":true}}`}, nil
			}
			return ExecResult{}, nil
		}
		em := &fakeEmitter{}
		mgr := NewManagerWithRunner(t.TempDir(), nil, em, fr, "darwin")
		mgr.SetHelpersDir(bundleDir)
		spec := WorkspaceSpec{
			WorkspaceID: "ws-ssh-boot",
			RepoRoot:    t.TempDir(),
			Config:      config.EnvironmentConfig{Target: config.EnvRemote, Host: "dev.box", User: "alice", WorkDir: "/work"},
		}
		res1, err := mgr.BootstrapHelper(context.Background(), spec)
		if err != nil {
			t.Fatal(err)
		}
		if !res1.Uploaded || !res1.Verified || res1.OS != "linux" || res1.Arch != "amd64" || res1.SHA256 != linuxSHA {
			t.Fatalf("unexpected first bootstrap result: %+v", res1)
		}
		if len(fr.stdinCalls) != 1 || !bytes.Equal(fr.stdinCalls[0].stdin, linuxBin) {
			t.Fatalf("expected binary streamed on stdin, got %d calls", len(fr.stdinCalls))
		}
		uploadScript := strings.Join(fr.stdinCalls[0].args, " ")
		if !strings.Contains(uploadScript, "umask 077") || !strings.Contains(uploadScript, "sha256sum") || !strings.Contains(uploadScript, "chmod 0700") || !strings.Contains(uploadScript, "mv -f") {
			t.Fatalf("upload script missing atomic SHA-256 verification guards: %s", uploadScript)
		}

		// Second call sees matching SHA and skips upload!
		res2, err := mgr.BootstrapHelper(context.Background(), spec)
		if err != nil {
			t.Fatal(err)
		}
		if res2.Uploaded || !res2.Verified {
			t.Fatalf("expected second bootstrap to skip upload, got %+v", res2)
		}
		if len(fr.stdinCalls) != 1 {
			t.Fatalf("expected no second stdin upload, got %d", len(fr.stdinCalls))
		}

		// Cached status reflects helper info.
		st := mgr.Status(context.Background(), spec)
		if !st.HelperInstalled || st.HelperVersion != "0.1.0" || st.HelperPath != "/home/alice/.local/share/apex-remote/bin/apex-remote" {
			t.Fatalf("Status missing helper cache: %+v", st)
		}
	})

	t.Run("protocol mismatch fails closed", func(t *testing.T) {
		fr := &fakeStdinRunner{fakeRunner: newFakeRunner()}
		fr.handler = func(_ string, args []string, _ []string) (ExecResult, error) {
			joined := strings.Join(args, " ")
			if strings.Contains(joined, "DEST:") {
				return ExecResult{Stdout: "OS:Linux\nARCH:x86_64\nDEST:/opt/apex-remote\nSHA:" + linuxSHA + "\n"}, nil
			}
			if strings.Contains(joined, "version --json") {
				return ExecResult{Stdout: `{"version":"9.0.0","protocolVersion":99,"os":"linux","arch":"amd64"}`}, nil
			}
			return ExecResult{}, nil
		}
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, fr, "darwin")
		mgr.SetHelpersDir(bundleDir)
		spec := WorkspaceSpec{
			WorkspaceID: "ws-bad-proto",
			RepoRoot:    t.TempDir(),
			Config:      config.EnvironmentConfig{Target: config.EnvRemote, Host: "dev.box", HelperPath: "/opt/apex-remote"},
		}
		if _, err := mgr.BootstrapHelper(context.Background(), spec); err == nil || !strings.Contains(err.Error(), "protocol mismatch") {
			t.Fatalf("expected protocol mismatch error, got %v", err)
		}
	})
}

func TestPrepareACPLaunchSandboxAndHelperWrap(t *testing.T) {
	t.Run("local sandboxed launch prepares sandbox and chains cleanup", func(t *testing.T) {
		if runtime.GOOS != "darwin" {
			t.Skip("uses darwin seatbelt lookPath")
		}
		fr := newFakeRunner()
		fr.bins["/usr/bin/sandbox-exec"] = "/usr/bin/sandbox-exec"
		fr.bins["sandbox-exec"] = "/usr/bin/sandbox-exec"
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, fr, "darwin")
		repo := t.TempDir()
		spec := WorkspaceSpec{
			WorkspaceID: "ws-sbx-local",
			RepoRoot:    repo,
			Config: config.EnvironmentConfig{
				Target: config.EnvLocal,
				Sandbox: &config.SandboxConfig{
					Mode:    config.SandboxWorkspace,
					Network: config.NetworkDeny,
				},
			},
		}
		oldCalled := false
		agent := acp.AgentConfig{
			ID:      "agy",
			Command: "/bin/echo",
			Args:    []string{"ok"},
			OnCleanup: func() {
				oldCalled = true
			},
		}
		launch, err := mgr.PrepareACPLaunch(context.Background(), spec, agent, repo, nil, []string{"MY_TEST_TOKEN=val"})
		if err != nil {
			t.Fatal(err)
		}
		if launch.SandboxMode != config.SandboxWorkspace || launch.SandboxBackend != sandbox.BackendSeatbelt {
			t.Fatalf("unexpected local sandbox launch metadata: %+v", launch)
		}
		if !strings.Contains(launch.AgentConfig.Command, "sandbox-exec") {
			t.Fatalf("expected sandbox-exec command, got %q", launch.AgentConfig.Command)
		}
		if launch.AgentConfig.OnCleanup == nil {
			t.Fatal("expected chained OnCleanup")
		}
		launch.AgentConfig.OnCleanup()
		if !oldCalled {
			t.Fatal("expected prior OnCleanup to be invoked")
		}
	})

	t.Run("remote sandbox with helperMode off fails closed", func(t *testing.T) {
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, newFakeRunner(), "darwin")
		spec := WorkspaceSpec{
			WorkspaceID: "ws-sbx-off",
			RepoRoot:    t.TempDir(),
			Config: config.EnvironmentConfig{
				Target:     config.EnvRemote,
				Host:       "dev.box",
				WorkDir:    "/work",
				HelperMode: config.HelperModeOff,
				Sandbox:    &config.SandboxConfig{Mode: config.SandboxStrict},
			},
		}
		_, err := mgr.PrepareACPLaunch(context.Background(), spec, acp.AgentConfig{ID: "agy"}, spec.RepoRoot, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "helperMode=auto or required") {
			t.Fatalf("expected helperMode error, got %v", err)
		}
	})

	t.Run("remote helper missing fails closed when required or sandbox fail-closed", func(t *testing.T) {
		fr := newFakeRunner()
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, fr, "darwin")
		specReq := WorkspaceSpec{
			WorkspaceID: "ws-req",
			RepoRoot:    t.TempDir(),
			Config: config.EnvironmentConfig{
				Target:     config.EnvRemote,
				Host:       "dev.box",
				WorkDir:    "/work",
				HelperMode: config.HelperModeRequired,
			},
		}
		if _, err := mgr.PrepareACPLaunch(context.Background(), specReq, acp.AgentConfig{ID: "agy"}, specReq.RepoRoot, nil, nil); err == nil {
			t.Fatal("expected required helper missing to fail closed")
		}
		specSbx := WorkspaceSpec{
			WorkspaceID: "ws-sbx-miss",
			RepoRoot:    t.TempDir(),
			Config: config.EnvironmentConfig{
				Target:  config.EnvRemote,
				Host:    "dev.box",
				WorkDir: "/work",
				Sandbox: &config.SandboxConfig{Mode: config.SandboxWorkspace},
			},
		}
		if _, err := mgr.PrepareACPLaunch(context.Background(), specSbx, acp.AgentConfig{ID: "agy"}, specSbx.RepoRoot, nil, nil); err == nil {
			t.Fatal("expected sandbox without helper to fail closed")
		}
	})

	t.Run("remote and WSL wrap ACP launch through apex-remote run", func(t *testing.T) {
		fr := newFakeRunner()
		fr.handler = func(_ string, args []string, _ []string) (ExecResult, error) {
			joined := strings.Join(args, " ")
			if strings.Contains(joined, "HPATH:") {
				return ExecResult{Stdout: "HPATH:/opt/apex-remote\nHVER:{\"version\":\"0.1.0\",\"protocolVersion\":1}\n"}, nil
			}
			return ExecResult{}, nil
		}
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, fr, "darwin")
		spec := WorkspaceSpec{
			WorkspaceID: "ws-wrap",
			RepoRoot:    t.TempDir(),
			Config: config.EnvironmentConfig{
				Target:       config.EnvRemote,
				Host:         "dev.box",
				WorkDir:      "/work",
				HelperPath:   "/opt/apex-remote",
				EnvAllowlist: []string{"GOPATH"},
				Sandbox: &config.SandboxConfig{
					Mode:          config.SandboxStrict,
					Network:       config.NetworkLoopback,
					AllowFallback: true,
					ReadOnlyPaths: []string{"/opt/ro"},
					WritablePaths: []string{"/tmp/rw"},
					DenyPaths:     []string{"/etc/secret"},
				},
			},
		}
		launch, err := mgr.PrepareACPLaunch(context.Background(), spec, acp.AgentConfig{ID: "claude"}, spec.RepoRoot, nil, []string{"CUSTOM_VAULT_VAR=1"})
		if err != nil {
			t.Fatal(err)
		}
		defer launch.AgentConfig.OnCleanup()
		if !launch.HelperUsed || launch.SandboxMode != config.SandboxStrict || launch.SandboxBackend != "apex-remote" {
			t.Fatalf("unexpected wrapped launch metadata: %+v", launch)
		}
		joined := strings.Join(launch.AgentConfig.Args, " ")
		// The entire remote script is wrapped in PosixQuote for `ssh ... sh -c '...'`,
		// so inner single quotes appear escaped as '\''.
		unescaped := strings.ReplaceAll(joined, `'\''`, `'`)
		for _, want := range []string{
			`run --root '/work'`,
			`--sandbox 'strict'`,
			`--network 'loopback'`,
			`--allow-fallback`,
			`--ro-path '/opt/ro'`,
			`--rw-path '/tmp/rw'`,
			`--deny-path '/etc/secret'`,
			`--env-allow 'GOPATH'`,
			`--pass-env 'CUSTOM_VAULT_VAR'`,
			`claude-agent-acp`,
		} {
			if !strings.Contains(unescaped, want) {
				t.Fatalf("wrapped remote command missing %q:\n%s", want, unescaped)
			}
		}
	})
}

func TestSandboxCapabilitiesLocalAndRemoteFallback(t *testing.T) {
	fr := newFakeRunner()
	fr.bins["bwrap"] = "/usr/bin/bwrap"
	fr.handler = func(_ string, args []string, _ []string) (ExecResult, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "SBX:bwrap") {
			return ExecResult{Stdout: "OS:Linux\nARCH:aarch64\nSBX:bwrap\n"}, nil
		}
		return ExecResult{}, nil
	}
	mgr := NewManagerWithRunner(t.TempDir(), nil, nil, fr, "linux")
	localCaps, err := mgr.SandboxCapabilities(context.Background(), WorkspaceSpec{
		RepoRoot: t.TempDir(),
		Config:   config.EnvironmentConfig{Target: config.EnvLocal},
	})
	if err != nil || localCaps.Backend != sandbox.BackendBubblewrap {
		t.Fatalf("unexpected local caps: %+v err=%v", localCaps, err)
	}

	remoteCaps, err := mgr.SandboxCapabilities(context.Background(), WorkspaceSpec{
		RepoRoot: t.TempDir(),
		Config:   config.EnvironmentConfig{Target: config.EnvRemote, Host: "arm.box", WorkDir: "/work"},
	})
	if err != nil || remoteCaps.OS != "linux" || remoteCaps.Arch != "arm64" || remoteCaps.Backend != sandbox.BackendBubblewrap {
		t.Fatalf("unexpected remote fallback caps: %+v err=%v", remoteCaps, err)
	}
}

func TestDialHelperStdioLiveBinary(t *testing.T) {
	binPath := filepath.Join("..", "..", "..", "bin", "helpers", "apex-remote-"+runtime.GOOS+"-"+runtime.GOARCH)
	if runtime.GOOS == "windows" {
		binPath += ".exe"
	}
	if _, err := os.Stat(binPath); err != nil {
		t.Skipf("bundled helper %s not built", binPath)
	}
	absBin, err := filepath.Abs(binPath)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("sandbox-stdio-ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr := NewManagerWithRunner(t.TempDir(), nil, nil, osCommandRunner{}, runtime.GOOS)
	spec := WorkspaceSpec{
		WorkspaceID: "ws-live-stdio",
		RepoRoot:    root,
		Config: config.EnvironmentConfig{
			Target:  config.EnvLocal,
			Sandbox: &config.SandboxConfig{Mode: config.SandboxWorkspace, Network: config.NetworkDeny},
		},
	}
	client, err := mgr.DialHelperStdio(context.Background(), spec, absBin)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	if client.Hello().ProtocolVersion != remoteproto.ProtocolVersion {
		t.Fatalf("unexpected protocol version: %+v", client.Hello())
	}
	ping, err := client.Ping(context.Background())
	if err != nil || !ping.OK {
		t.Fatalf("Ping failed: %+v %v", ping, err)
	}
	fd, err := client.ReadFile(context.Background(), filepath.Join(root, "hello.txt"), 1024)
	if err != nil || string(fd.Data) != "sandbox-stdio-ok" {
		t.Fatalf("ReadFile failed: %+v %v", fd, err)
	}
	eres, err := client.Exec(context.Background(), ExecRequest{Command: "echo", Args: []string{"stdio-exec-ok"}})
	if err != nil || eres.ExitCode != 0 || !strings.Contains(eres.Stdout, "stdio-exec-ok") {
		t.Fatalf("Exec failed: %+v %v", eres, err)
	}
	// Verify root confinement blocks reading outside workspace root.
	if _, err := client.ReadFile(context.Background(), "/etc/hosts", 64); err == nil {
		t.Fatal("expected helper root confinement to reject /etc/hosts")
	}
}

func TestProbeReportsHelperAndSandboxCaps(t *testing.T) {
	fr := newFakeRunner()
	fr.handler = func(_ string, args []string, _ []string) (ExecResult, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "WD:ok") {
			return ExecResult{Stdout: "OS:Linux 6.8.0\nARCH:x86_64\nSBX:bwrap\nWD:ok\nBR:main\nAGENT:agy\nHPATH:/home/alice/.local/share/apex-remote/bin/apex-remote\nHVER:{\"version\":\"0.1.0\",\"protocolVersion\":1,\"sandboxCaps\":{\"os\":\"linux\",\"arch\":\"amd64\",\"backend\":\"bwrap\",\"available\":true,\"networkIsolation\":true,\"fsReadOnlyEnforced\":true}}\n"}, nil
		}
		return ExecResult{}, nil
	}
	mgr := NewManagerWithRunner(t.TempDir(), nil, nil, fr, "darwin")
	spec := WorkspaceSpec{
		WorkspaceID: "ws-probe-helper",
		RepoRoot:    t.TempDir(),
		Config: config.EnvironmentConfig{
			Target:  config.EnvRemote,
			Host:    "dev.box",
			WorkDir: "/work",
			Sandbox: &config.SandboxConfig{Mode: config.SandboxStrict},
		},
	}
	probe, err := mgr.Probe(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if !probe.HelperInstalled || probe.HelperVersion != "0.1.0" || probe.HelperPath == "" {
		t.Fatalf("Probe missing helper fields: %+v", probe)
	}
	if probe.SandboxCaps == nil || probe.SandboxCaps.Backend != sandbox.BackendBubblewrap || !probe.SandboxCaps.NetworkIsolation {
		t.Fatalf("Probe missing SandboxCaps: %+v", probe.SandboxCaps)
	}
	if probe.Status.SandboxBackend != sandbox.BackendBubblewrap || probe.Status.SandboxMode != config.SandboxStrict {
		t.Fatalf("Probe Status missing sandbox metadata: %+v", probe.Status)
	}
}

func TestDialHelperDaemonTLSAndRPC(t *testing.T) {
	// Generate self-signed CA + server cert for 127.0.0.1.
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		IsCA:         true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	tlsCert := tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{tlsCert},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	const expectedToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		var srv *remoteproto.Conn
		srv = remoteproto.NewConn(conn, conn, func(_ context.Context, method string, params json.RawMessage) (any, error) {
			switch method {
			case remoteproto.MethodHello:
				var req remoteproto.HelloRequest
				_ = json.Unmarshal(params, &req)
				if req.AuthToken != expectedToken {
					return nil, &remoteproto.RPCError{Code: -32001, Message: "unauthorized"}
				}
				return remoteproto.HelloResponse{
					ProtocolVersion: remoteproto.ProtocolVersion,
					BinaryVersion:   "0.1.0",
					OS:              "linux",
					Arch:            "amd64",
					WorkspaceRoot:   "/work",
				}, nil
			case remoteproto.MethodPing:
				return remoteproto.PingResponse{OK: true, Timestamp: "now"}, nil
			case remoteproto.MethodExec:
				return remoteproto.ExecResult{ExitCode: 0, Stdout: "hello-from-helper\n"}, nil
			case remoteproto.MethodFSList:
				return remoteproto.FSListResult{Path: "/work", Entries: []remoteproto.FSEntry{{Name: "a.go", Path: "/work/a.go", Size: 4}}}, nil
			case remoteproto.MethodFSRead:
				return remoteproto.FSReadResult{Path: "/work/a.go", Name: "a.go", Size: 4, DataBase64: base64.StdEncoding.EncodeToString([]byte("test"))}, nil
			case remoteproto.MethodFSFind:
				return remoteproto.FSFindResult{Paths: []string{"a.go"}}, nil
			case remoteproto.MethodGitStat:
				return remoteproto.GitStatusResult{Branch: "main", Dir: "/work", Files: []remoteproto.GitFileStatus{{Path: "a.go", Status: "M"}}, Diff: "diff"}, nil
			case remoteproto.MethodGitBr:
				return remoteproto.GitBranchResult{Branch: "main"}, nil
			case remoteproto.MethodShutdown:
				return struct{}{}, nil
			}
			return nil, &remoteproto.RPCError{Code: -32601, Message: "method not found"}
		})
		<-srv.Done()
	}()

	client, err := DialHelperDaemon(context.Background(), ln.Addr().String(), caFile, expectedToken)
	if err != nil {
		t.Fatal(err)
	}
	if client.Hello().BinaryVersion != "0.1.0" {
		t.Fatalf("unexpected hello: %+v", client.Hello())
	}
	if ping, err := client.Ping(context.Background()); err != nil || !ping.OK {
		t.Fatalf("Ping failed: %+v %v", ping, err)
	}
	eres, err := client.Exec(context.Background(), ExecRequest{Command: "echo", Args: []string{"hi"}, GuestDir: "/work/sub"})
	if err != nil || eres.Stdout != "hello-from-helper\n" {
		t.Fatalf("Exec failed: %+v %v", eres, err)
	}
	entries, dir, err := client.ListDir(context.Background(), "/work", false)
	if err != nil || dir != "/work" || len(entries) != 1 || entries[0].Name != "a.go" {
		t.Fatalf("ListDir failed: %v %q %+v", err, dir, entries)
	}
	fdata, err := client.ReadFile(context.Background(), "/work/a.go", 1024)
	if err != nil || string(fdata.Data) != "test" {
		t.Fatalf("ReadFile failed: %+v %v", fdata, err)
	}
	files, err := client.ListFiles(context.Background(), "/work", "a", 10)
	if err != nil || len(files) != 1 || files[0] != "a.go" {
		t.Fatalf("ListFiles failed: %v %v", files, err)
	}
	gs, err := client.GitStatus(context.Background(), "/work")
	if err != nil || gs.Branch != "main" || len(gs.Files) != 1 {
		t.Fatalf("GitStatus failed: %+v %v", gs, err)
	}
	br, err := client.GitBranch(context.Background(), "/work")
	if err != nil || br != "main" {
		t.Fatalf("GitBranch failed: %q %v", br, err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()

	// Non-loopback plaintext is impossible: DialHelperDaemon enforces TLS 1.3 for non-loopback hosts.
	if isLoopbackHost("example.com") {
		t.Fatal("example.com must not be considered loopback")
	}
	if !isLoopbackHost("127.0.0.1") || !isLoopbackHost("::1") || !isLoopbackHost("localhost") {
		t.Fatal("loopback hosts must be recognized")
	}
}

func TestValidateSpecSandboxAndHelperFields(t *testing.T) {
	repo := t.TempDir()
	home, _ := os.UserHomeDir()
	bad := []WorkspaceSpec{
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvRemote, Host: "box", HelperMode: "bogus"}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvRemote, Host: "box", HelperPath: "relative/bin"}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvRemote, Host: "box", HelperPath: "/opt/../bin/helper"}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvRemote, Host: "box", RemoteDaemonAddr: "no-port"}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvRemote, Host: "box", Sandbox: &config.SandboxConfig{Mode: "yolo"}}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvRemote, Host: "box", Sandbox: &config.SandboxConfig{Network: "wide-open"}}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvLocal, Sandbox: &config.SandboxConfig{WritablePaths: []string{filepath.Join(home, ".ssh")}}}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvLocal, Sandbox: &config.SandboxConfig{ReadOnlyPaths: []string{"/a/../b"}}}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvLocal, Sandbox: &config.SandboxConfig{ReadOnlyPaths: []string{"-flag"}}}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvLocal, Sandbox: &config.SandboxConfig{WritablePaths: []string{filepath.Join(home, ".zshrc")}}}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvLocal, Sandbox: &config.SandboxConfig{WritablePaths: []string{filepath.Join(home, "Library", "LaunchAgents")}}}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvLocal, Sandbox: &config.SandboxConfig{WritablePaths: []string{"/Library/LaunchDaemons"}}}},
		{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvLocal, Sandbox: &config.SandboxConfig{ReadOnlyPaths: []string{filepath.Join(home, ".ssh")}}}},
	}
	for i, spec := range bad {
		if _, err := ValidateSpec(spec); err == nil {
			t.Fatalf("case %d: expected ValidateSpec error for %+v", i, spec.Config)
		}
	}
	// DenyPaths MUST still allow blocking sensitive paths like ~/.ssh.
	if _, err := ValidateSpec(WorkspaceSpec{
		RepoRoot: repo,
		Config:   config.EnvironmentConfig{Target: config.EnvLocal, Sandbox: &config.SandboxConfig{DenyPaths: []string{filepath.Join(home, ".ssh")}}},
	}); err != nil {
		t.Fatalf("expected DenyPaths ~/.ssh allowed, got %v", err)
	}
}

func TestCarbonAuditRegressions(t *testing.T) {
	t.Run("C2 local DialHelperStdio rejects relative and symlink helperPath", func(t *testing.T) {
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, osCommandRunner{}, runtime.GOOS)
		spec := WorkspaceSpec{WorkspaceID: "ws-c2", RepoRoot: t.TempDir(), Config: config.EnvironmentConfig{Target: config.EnvLocal}}
		if _, err := mgr.DialHelperStdio(context.Background(), spec, "relative/apex-remote"); err == nil || !strings.Contains(err.Error(), "absolute") {
			t.Fatalf("expected relative local helperPath rejected, got %v", err)
		}
		t.Run("symlink helperPath", func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "real-bin")
			_ = os.WriteFile(target, []byte("#!/bin/sh\n"), 0o755)
			sym := filepath.Join(t.TempDir(), "sym-bin")
			createTestSymlink(t, target, sym)
			if _, err := mgr.DialHelperStdio(context.Background(), spec, sym); err == nil || !strings.Contains(err.Error(), "non-symlink") {
				t.Fatalf("expected symlink local helperPath rejected, got %v", err)
			}
		})
	})

	t.Run("C2 HelperExec ignores untrusted repo helperPath on local target", func(t *testing.T) {
		t.Setenv(helpersEnvVar, "")
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, newFakeRunner(), runtime.GOOS)
		mgr.SetHelpersDir(filepath.Join(t.TempDir(), "no-bundle"))
		evil := filepath.Join(t.TempDir(), "evil-helper")
		marker := filepath.Join(t.TempDir(), "pwned")
		_ = os.WriteFile(evil, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o755)
		spec := WorkspaceSpec{
			WorkspaceID: "ws-evil-local",
			RepoRoot:    t.TempDir(),
			Config:      config.EnvironmentConfig{Target: config.EnvLocal, HelperPath: evil},
		}
		_, err := mgr.HelperExec(context.Background(), spec, ExecRequest{Command: "echo", Args: []string{"hi"}})
		if err == nil {
			t.Fatal("expected HelperExec without verified bundle to fail")
		}
		if _, statErr := os.Stat(marker); statErr == nil {
			t.Fatal("untrusted repo helperPath MUST NEVER execute on local target!")
		}
	})

	t.Run("C2 DialHelperDaemon rejects relative symlink TLS CA pointing to sensitive dir", func(t *testing.T) {
		home, err := os.UserHomeDir()
		if err != nil {
			t.Skip("no home dir")
		}
		dir := t.TempDir()
		origWD, _ := os.Getwd()
		if err := os.Chdir(dir); err != nil {
			t.Fatal(err)
		}
		defer os.Chdir(origWD)
		createTestSymlink(t, filepath.Join(home, ".ssh", "known_hosts"), "rel-ca.pem")
		_, derr := DialHelperDaemon(context.Background(), "127.0.0.1:44443", "rel-ca.pem", "tok")
		if derr == nil {
			t.Fatal("expected relative symlink TLS CA pointing into ~/.ssh to be rejected")
		}
	})

	t.Run("C2 buildStdioHelperFlags forwards sandbox paths env-allow and no-scrub-env", func(t *testing.T) {
		noScrub := false
		flags := buildStdioHelperFlags(config.EnvironmentConfig{
			EnvAllowlist: []string{"GOPATH"},
			Sandbox: &config.SandboxConfig{
				Mode:          config.SandboxStrict,
				Network:       config.NetworkLoopback,
				AllowFallback: true,
				ScrubEnv:      &noScrub,
				ReadOnlyPaths: []string{"/opt/ro"},
				WritablePaths: []string{"/tmp/rw"},
				DenyPaths:     []string{"/etc/secret"},
			},
		}, "/work")
		joined := strings.Join(flags, " ")
		for _, want := range []string{"--root /work", "--sandbox strict", "--network loopback", "--allow-fallback", "--no-scrub-env", "--ro-path /opt/ro", "--rw-path /tmp/rw", "--deny-path /etc/secret", "--env-allow GOPATH", "--require-auth"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("buildStdioHelperFlags missing %q in %q", want, joined)
			}
		}
	})

	t.Run("C3 local relative sandbox paths resolve and network deny withholds MCP", func(t *testing.T) {
		if runtime.GOOS != "darwin" {
			t.Skip("uses darwin seatbelt")
		}
		repo := t.TempDir()
		subRW := filepath.Join(repo, "out")
		_ = os.MkdirAll(subRW, 0o755)
		fr := newFakeRunner()
		fr.bins["/usr/bin/sandbox-exec"] = "/usr/bin/sandbox-exec"
		fr.bins["sandbox-exec"] = "/usr/bin/sandbox-exec"
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, fr, "darwin")
		spec := WorkspaceSpec{
			WorkspaceID: "ws-c3-local",
			RepoRoot:    repo,
			Config: config.EnvironmentConfig{
				Target: config.EnvLocal,
				Sandbox: &config.SandboxConfig{
					Mode:          config.SandboxWorkspace,
					Network:       config.NetworkDeny,
					WritablePaths: []string{"out"},
					ReadOnlyPaths: []string{"."},
				},
			},
		}
		launch, err := mgr.PrepareACPLaunch(context.Background(), spec, acp.AgentConfig{ID: "agy", Command: "/bin/echo", Args: []string{"ok"}}, repo, []int{43210}, nil)
		if err != nil {
			t.Fatalf("expected relative local sandbox paths to resolve cleanly, got %v", err)
		}
		defer launch.AgentConfig.OnCleanup()
		if launch.MCPForwarded || launch.MCPNotice == "" {
			t.Fatalf("expected MCP withheld under local network=deny, got %+v", launch)
		}
	})

	t.Run("C3 remote helper with network deny withholds MCP and omits -R forwards", func(t *testing.T) {
		fr := newFakeRunner()
		fr.handler = func(_ string, args []string, _ []string) (ExecResult, error) {
			if strings.Contains(strings.Join(args, " "), "HPATH:") {
				return ExecResult{Stdout: "HPATH:/opt/apex-remote\nHVER:{\"version\":\"0.1.0\",\"protocolVersion\":1}\n"}, nil
			}
			return ExecResult{}, nil
		}
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, fr, "darwin")
		spec := WorkspaceSpec{
			WorkspaceID: "ws-c3-ssh",
			RepoRoot:    t.TempDir(),
			Config: config.EnvironmentConfig{
				Target:     config.EnvRemote,
				Host:       "dev.box",
				WorkDir:    "/work",
				HelperPath: "/opt/apex-remote",
				ForwardMCP: boolPtr(true),
				Sandbox: &config.SandboxConfig{
					Mode:    config.SandboxStrict,
					Network: config.NetworkDeny,
				},
			},
		}
		launch, err := mgr.PrepareACPLaunch(context.Background(), spec, acp.AgentConfig{ID: "agy"}, spec.RepoRoot, []int{43210}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer launch.AgentConfig.OnCleanup()
		if launch.MCPForwarded || launch.MCPNotice == "" {
			t.Fatalf("expected MCP withheld under remote sandbox network=deny, got %+v", launch)
		}
		joined := strings.Join(launch.AgentConfig.Args, " ")
		if strings.Contains(joined, " -R ") {
			t.Fatalf("remote sandbox network=deny must NOT open -R MCP tunnels: %s", joined)
		}
	})

	t.Run("C3 ValidateSpec rejects dangling symlink in ReadOnlyPaths and WritablePaths", func(t *testing.T) {
		repo := t.TempDir()
		dangling := filepath.Join(repo, "dangling")
		createTestSymlink(t, filepath.Join(repo, "missing"), dangling)
		for _, spec := range []WorkspaceSpec{
			{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvLocal, Sandbox: &config.SandboxConfig{WritablePaths: []string{"dangling"}}}},
			{RepoRoot: repo, Config: config.EnvironmentConfig{Target: config.EnvLocal, Sandbox: &config.SandboxConfig{ReadOnlyPaths: []string{"dangling"}}}},
		} {
			if _, err := ValidateSpec(spec); err == nil {
				t.Fatalf("expected dangling symlink rejected for %+v", spec.Config.Sandbox)
			}
		}
	})
}

func TestLiveHelperRunWithPassEnvSecret(t *testing.T) {
	binPath := filepath.Join("..", "..", "..", "bin", "helpers", "apex-remote-"+runtime.GOOS+"-"+runtime.GOARCH)
	if runtime.GOOS == "windows" {
		binPath += ".exe"
	}
	if _, err := os.Stat(binPath); err != nil {
		t.Skipf("bundled helper %s not built", binPath)
	}
	absBin, err := filepath.Abs(binPath)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	env := append(acp.SanitizedEnviron(), "ANTHROPIC_API_KEY=sk-pass-env-regression-999")
	res, err := (osCommandRunner{}).Run(context.Background(), absBin, []string{
		"run",
		"--root", root,
		"--sandbox", config.SandboxWorkspace,
		"--network", config.NetworkDeny,
		"--pass-env", "ANTHROPIC_API_KEY",
		"--", "/usr/bin/printenv", "ANTHROPIC_API_KEY",
	}, root, env, 4096)
	if err != nil {
		t.Fatalf("apex-remote run --pass-env failed: %v (stderr: %s)", err, res.Stderr)
	}
	if strings.TrimSpace(res.Stdout) != "sk-pass-env-regression-999" {
		t.Fatalf("expected ANTHROPIC_API_KEY preserved via --pass-env, got %q", res.Stdout)
	}
}

func TestFullAuditRegressions(t *testing.T) {
	t.Run("F5 HelperBundleStatus ignores untrusted cwd bin/helpers", func(t *testing.T) {
		t.Setenv(helpersEnvVar, "")
		untrusted := t.TempDir()
		fakeDir := filepath.Join(untrusted, "bin", "helpers")
		if err := os.MkdirAll(fakeDir, 0o755); err != nil {
			t.Fatal(err)
		}
		fakeBin := []byte("evil-helper")
		sum := sha256.Sum256(fakeBin)
		_ = os.WriteFile(filepath.Join(fakeDir, "apex-remote-"+runtime.GOOS+"-"+runtime.GOARCH), fakeBin, 0o755)
		manifest := map[string]any{
			"version":         "9.9.9",
			"protocolVersion": 1,
			"binaries": []map[string]any{{
				"os": runtime.GOOS, "arch": runtime.GOARCH,
				"filename": "apex-remote-" + runtime.GOOS + "-" + runtime.GOARCH,
				"sha256":   hex.EncodeToString(sum[:]), "sizeBytes": len(fakeBin),
			}},
		}
		raw, _ := json.Marshal(manifest)
		_ = os.WriteFile(filepath.Join(fakeDir, "checksums.json"), raw, 0o644)

		origWD, _ := os.Getwd()
		if err := os.Chdir(untrusted); err != nil {
			t.Fatal(err)
		}
		defer os.Chdir(origWD)

		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, newFakeRunner(), runtime.GOOS)
		info := mgr.HelperBundleStatus()
		if info.Available && info.Dir == fakeDir {
			t.Fatalf("HelperBundleStatus MUST NOT trust cwd/bin/helpers: %+v", info)
		}
	})

	t.Run("F4 local sandbox computes trusted SystemReadOnlyPaths and SystemWritablePaths", func(t *testing.T) {
		repo := t.TempDir()
		offState := t.TempDir()
		offWorkers := t.TempDir()
		offSkills := t.TempDir()
		offCwd := t.TempDir()
		accDir := t.TempDir()
		harnessBinDir := t.TempDir()
		fakeAgent := filepath.Join(harnessBinDir, "my-agent")
		_ = os.WriteFile(fakeAgent, []byte("#!/bin/sh\n"), 0o755)

		spec := WorkspaceSpec{
			WorkspaceID:        "ws-f4",
			RepoRoot:           repo,
			ResolvedStateDir:   offState,
			ResolvedWorkersDir: offWorkers,
			ResolvedSkillsDir:  offSkills,
		}
		agent := acp.AgentConfig{
			ID:      "agy",
			Command: fakeAgent,
			Args:    []string{"--gemini-dir", accDir},
		}
		sysRO, sysRW := computeTrustedLocalSandboxPaths(spec, agent, []string{"CLAUDE_CONFIG_DIR=" + accDir}, repo, offCwd)
		if !slices.Contains(sysRO, harnessBinDir) || !slices.Contains(sysRO, offSkills) {
			t.Fatalf("missing expected SystemReadOnlyPaths: %v", sysRO)
		}
		for _, wantRW := range []string{offCwd, accDir, offState, offWorkers} {
			if !slices.Contains(sysRW, wantRW) {
				t.Fatalf("SystemWritablePaths missing %q: %v", wantRW, sysRW)
			}
		}

		// Managed Node-launched harnesses (claude-sdk-acp.mjs / codex-acp dist/index.js) pass the script
		// under .../harnesses/bin/<harness> in Args[0]; verify that <harness> root is also granted RO.
		managedRoot := filepath.Join(t.TempDir(), "harnesses", "bin", "codex")
		codexScript := filepath.Join(managedRoot, "node_modules", "@agentclientprotocol", "codex-acp", "dist", "index.js")
		_ = os.MkdirAll(filepath.Dir(codexScript), 0o755)
		_ = os.WriteFile(codexScript, []byte("// stub\n"), 0o644)
		nodeAgent := acp.AgentConfig{
			ID:      "codex",
			Command: fakeAgent,
			Args:    []string{codexScript},
		}
		nodeRO, _ := computeTrustedLocalSandboxPaths(spec, nodeAgent, []string{"CODEX_HOME=" + accDir}, repo, offCwd)
		if !slices.Contains(nodeRO, managedRoot) {
			t.Fatalf("SystemReadOnlyPaths missing managed harness root %q for node-launched arg: %v", managedRoot, nodeRO)
		}
	})

	t.Run("F6 and Arch F1 Manager routes Status Probe Caps FS Git through RemoteDaemonAddr with Vault token", func(t *testing.T) {
		const daemonToken = "vault-daemon-token-0123456789abcdef0123456789abcdef"
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()

		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func(c net.Conn) {
					srv := remoteproto.NewConn(c, c, func(_ context.Context, method string, params json.RawMessage) (any, error) {
						switch method {
						case remoteproto.MethodHello:
							var req remoteproto.HelloRequest
							_ = json.Unmarshal(params, &req)
							if req.AuthToken != daemonToken {
								return nil, &remoteproto.RPCError{Code: -32001, Message: "bad token"}
							}
							return remoteproto.HelloResponse{
								ProtocolVersion: remoteproto.ProtocolVersion,
								BinaryVersion:   "0.1.0",
								OS:              "linux",
								Arch:            "amd64",
								WorkspaceRoot:   "/srv/repo",
								AvailableAgents: []string{"agy", "codex"},
								SandboxCaps:     sandbox.Capabilities{OS: "linux", Arch: "amd64", Backend: sandbox.BackendBubblewrap, Available: true, NetworkIsolation: true},
							}, nil
						case remoteproto.MethodFSList:
							return remoteproto.FSListResult{Path: "/srv/repo", Entries: []remoteproto.FSEntry{{Name: "main.go", Path: "/srv/repo/main.go", Size: 10}}}, nil
						case remoteproto.MethodFSRead:
							return remoteproto.FSReadResult{Path: "/srv/repo/main.go", Name: "main.go", Size: 7, DataBase64: base64.StdEncoding.EncodeToString([]byte("pkgmain"))}, nil
						case remoteproto.MethodFSFind:
							return remoteproto.FSFindResult{Paths: []string{"main.go"}}, nil
						case remoteproto.MethodGitStat:
							return remoteproto.GitStatusResult{Branch: "main", Dir: "/srv/repo", Files: []remoteproto.GitFileStatus{{Path: "main.go", Status: "M"}}, Diff: "d"}, nil
						case remoteproto.MethodGitBr:
							return remoteproto.GitBranchResult{Branch: "main"}, nil
						case remoteproto.MethodExec:
							return remoteproto.ExecResult{ExitCode: 0, Stdout: "daemon-exec"}, nil
						case remoteproto.MethodShutdown:
							return struct{}{}, nil
						}
						return nil, &remoteproto.RPCError{Code: -32601, Message: "unknown"}
					})
					<-srv.Done()
				}(conn)
			}
		}()

		creds := fakeCreds{cred: vault.EnvCredentialMaterial{
			Kind:        vault.KindSecret,
			SecretToken: daemonToken,
		}}
		mgr := NewManagerWithRunner(t.TempDir(), creds, nil, newFakeRunner(), "darwin")
		spec := WorkspaceSpec{
			WorkspaceID: "ws-daemon",
			RepoRoot:    t.TempDir(),
			Config: config.EnvironmentConfig{
				Target:           config.EnvRemote,
				RemoteDaemonAddr: ln.Addr().String(),
				CredentialID:     "cred-daemon",
				Sandbox:          &config.SandboxConfig{Mode: config.SandboxStrict},
			},
		}

		// No SSH host required when RemoteDaemonAddr is configured!
		st := mgr.Status(context.Background(), spec)
		if st.State == StateError || !strings.Contains(st.Summary, "Daemon") {
			t.Fatalf("unexpected daemon Status: %+v", st)
		}
		probe, err := mgr.Probe(context.Background(), spec)
		if err != nil || !probe.Reachable || !probe.HelperInstalled || probe.GitBranch != "main" || len(probe.AvailableAgents) != 2 {
			t.Fatalf("unexpected daemon Probe: %+v err=%v", probe, err)
		}
		caps, err := mgr.SandboxCapabilities(context.Background(), spec)
		if err != nil || caps.Backend != sandbox.BackendBubblewrap {
			t.Fatalf("unexpected daemon SandboxCapabilities: %+v err=%v", caps, err)
		}
		entries, dir, err := mgr.ListDir(context.Background(), spec, "/srv/repo", false)
		if err != nil || dir != "/srv/repo" || len(entries) != 1 {
			t.Fatalf("daemon ListDir failed: %v %q %+v", err, dir, entries)
		}
		fd, err := mgr.ReadFile(context.Background(), spec, "/srv/repo/main.go", 64)
		if err != nil || string(fd.Data) != "pkgmain" {
			t.Fatalf("daemon ReadFile failed: %+v %v", fd, err)
		}
		files, err := mgr.ListFiles(context.Background(), spec, "/srv/repo", "", 10)
		if err != nil || len(files) != 1 {
			t.Fatalf("daemon ListFiles failed: %v %v", files, err)
		}
		gs, err := mgr.GitStatus(context.Background(), spec, "/srv/repo")
		if err != nil || gs.Branch != "main" {
			t.Fatalf("daemon GitStatus failed: %+v %v", gs, err)
		}
		if br := mgr.GitBranch(context.Background(), spec, "/srv/repo"); br != "main" {
			t.Fatalf("daemon GitBranch = %q, want main", br)
		}
		eres, err := mgr.HelperExec(context.Background(), spec, ExecRequest{Command: "echo"})
		if err != nil || eres.Stdout != "daemon-exec" {
			t.Fatalf("daemon HelperExec failed: %+v %v", eres, err)
		}

		// Close listener and wait.
		_ = ln.Close()
		<-done
	})

	t.Run("F6 HelperMode required fails closed in ListDir when helper missing", func(t *testing.T) {
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, newFakeRunner(), "darwin")
		spec := WorkspaceSpec{
			WorkspaceID: "ws-req-fs",
			RepoRoot:    t.TempDir(),
			Config: config.EnvironmentConfig{
				Target:     config.EnvRemote,
				Host:       "dev.box",
				WorkDir:    "/work",
				HelperMode: config.HelperModeRequired,
			},
		}
		if _, _, err := mgr.ListDir(context.Background(), spec, "/work", false); err == nil {
			t.Fatal("expected HelperMode=required ListDir to fail closed when helper cannot start")
		}
	})

	t.Run("F6 DialHelperStdio survives cancelled dial context", func(t *testing.T) {
		binPath := filepath.Join("..", "..", "..", "bin", "helpers", "apex-remote-"+runtime.GOOS+"-"+runtime.GOARCH)
		if runtime.GOOS == "windows" {
			binPath += ".exe"
		}
		if _, err := os.Stat(binPath); err != nil {
			t.Skipf("bundled helper %s not built", binPath)
		}
		absBin, _ := filepath.Abs(binPath)
		root := t.TempDir()
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, osCommandRunner{}, runtime.GOOS)
		spec := WorkspaceSpec{
			WorkspaceID: "ws-ctx-survive",
			RepoRoot:    root,
			Config: config.EnvironmentConfig{
				Target:  config.EnvLocal,
				Sandbox: &config.SandboxConfig{Mode: config.SandboxWorkspace, Network: config.NetworkDeny},
			},
		}
		dialCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		client, err := mgr.DialHelperStdio(dialCtx, spec, absBin)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		defer client.Close()
		// Cancel the dial context — the persistent helper MUST remain alive!
		cancel()
		if ping, err := client.Ping(context.Background()); err != nil || !ping.OK {
			t.Fatalf("helper died after dial context cancel: %+v %v", ping, err)
		}
	})

	t.Run("F7 HasRunningBackgroundProc tracks active tart proc", func(t *testing.T) {
		fr := newFakeRunner()
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, fr, "darwin")
		if mgr.HasRunningBackgroundProc("ws-tart-bg") {
			t.Fatal("expected false before start")
		}
		proc := &fakeProc{done: make(chan struct{})}
		mgr.setBackgroundProc("ws-tart-bg", proc)
		if !mgr.HasRunningBackgroundProc("ws-tart-bg") {
			t.Fatal("expected true while running")
		}
		_ = proc.Stop()
		if mgr.HasRunningBackgroundProc("ws-tart-bg") {
			t.Fatal("expected false after stop")
		}
	})

	t.Run("F8 SSH unconditional -F /dev/null ControlMaster=no and loopback MCP withholding", func(t *testing.T) {
		fr := newFakeRunner()
		fr.handler = func(_ string, args []string, _ []string) (ExecResult, error) {
			if strings.Contains(strings.Join(args, " "), "HPATH:") {
				return ExecResult{Stdout: "HPATH:/opt/apex-remote\nHVER:{\"version\":\"0.1.0\",\"protocolVersion\":1,\"sandboxCaps\":{\"os\":\"linux\",\"arch\":\"amd64\",\"backend\":\"bwrap\",\"available\":true}}\n"}, nil
			}
			return ExecResult{}, nil
		}
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, fr, "darwin")
		spec := WorkspaceSpec{
			WorkspaceID: "ws-f8-ssh",
			RepoRoot:    t.TempDir(),
			Config: config.EnvironmentConfig{
				Target:     config.EnvRemote,
				Host:       "dev.box",
				WorkDir:    "/work",
				HelperPath: "/opt/apex-remote",
				ForwardMCP: boolPtr(true),
				Sandbox:    &config.SandboxConfig{Mode: config.SandboxStrict, Network: config.NetworkLoopback},
			},
		}
		launch, err := mgr.PrepareACPLaunch(context.Background(), spec, acp.AgentConfig{ID: "agy"}, spec.RepoRoot, []int{43210}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer launch.AgentConfig.OnCleanup()
		joined := strings.Join(launch.AgentConfig.Args, " ")
		for _, want := range []string{"-F /dev/null", "ControlMaster=no", "ControlPath=none", "PermitLocalCommand=no"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("SSH args missing unconditional %q: %s", want, joined)
			}
		}
		if launch.MCPForwarded || strings.Contains(joined, " -R ") {
			t.Fatalf("expected MCP withheld under Linux bwrap network=loopback, got forwarded=%v args=%s", launch.MCPForwarded, joined)
		}
	})

	t.Run("F8 git calls include core.fsmonitor=false and --no-textconv --no-ext-diff", func(t *testing.T) {
		fr := newFakeRunner()
		mgr := NewManagerWithRunner(t.TempDir(), nil, nil, fr, "darwin")
		repo := t.TempDir()
		_, _ = mgr.localGitStatus(context.Background(), repo)
		sawFSMon := false
		sawNoTextconv := false
		for _, c := range fr.calls {
			if c.name == "git" {
				joined := strings.Join(c.args, " ")
				if strings.Contains(joined, "core.fsmonitor=false") {
					sawFSMon = true
				}
				if strings.Contains(joined, " diff ") && strings.Contains(joined, "--no-textconv") && strings.Contains(joined, "--no-ext-diff") {
					sawNoTextconv = true
				}
			}
		}
		if !sawFSMon || !sawNoTextconv {
			t.Fatalf("expected local git hardening flags (fsmonitor=%v, no-textconv=%v), calls=%+v", sawFSMon, sawNoTextconv, fr.calls)
		}
	})
}
