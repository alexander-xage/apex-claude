package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"apex/internal/config"
)

func TestEnvUsageErrors(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"env"},
		{"env", "frob"},
		{"env", "status", "extra"},
		{"env", "check", "extra"},
		{"env", "map"},
		{"env", "map", "a", "b"},
		{"env", "map", "--to-guest", "--to-host", "/a"},
		{"env", "map", "   "},
	} {
		if code, _, errs := apex(t, dir, args...); code != 64 {
			t.Errorf("apex %v: exit %d, want 64 (%s)", args, code, strings.TrimSpace(errs))
		}
	}
}

func TestEnvStatusCheckAndMap(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sharedDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// No config yet: status defaults to local, check succeeds.
	code, out, errs := apex(t, root, "env", "status", "--json")
	if code != 0 {
		t.Fatalf("env status fresh: exit %d: %s", code, errs)
	}
	var fresh envStatusView
	if err := json.Unmarshal([]byte(out), &fresh); err != nil {
		t.Fatal(err)
	}
	if fresh.Target != "local" || len(fresh.Binaries) != 3 {
		t.Fatalf("fresh status = %+v", fresh)
	}
	if code, out, errs := apex(t, root, "env", "check"); code != 0 || !strings.Contains(out, "ok:") {
		t.Fatalf("env check fresh: exit %d %s\n%s", code, errs, out)
	}

	// Configure remote env with mounts and workDir.
	cfg := &config.Config{
		Version: config.CurrentVersion,
		Environment: config.EnvironmentConfig{
			Target:        config.EnvTart,
			VMName:        "dev-vm",
			User:          "admin",
			Port:          22,
			WorkDir:       "/workspace/repo",
			CredentialID:  "cred-1",
			HostKeyPolicy: config.HostKeyStrict,
			Mounts:        []string{sharedDir + ":/mnt/shared:rw"},
		},
	}
	if _, err := config.Save(root, cfg, false); err != nil {
		t.Fatal(err)
	}

	// Text status.
	code, out, errs = apex(t, root, "env", "status")
	if code != 0 {
		t.Fatalf("env status text: exit %d: %s", code, errs)
	}
	for _, want := range []string{"target: tart", "vm: dev-vm", "credentialId: cred-1", "hostKeyPolicy: strict", "(rw)", "bin ssh:"} {
		if !strings.Contains(out, want) {
			t.Errorf("env status text missing %q:\n%s", want, out)
		}
	}

	// Check passes.
	if code, out, errs := apex(t, root, "env", "check", "--json"); code != 0 || !strings.Contains(out, `"ok": true`) {
		t.Fatalf("env check configured: exit %d %s\n%s", code, errs, out)
	}

	// Map via mount (to-guest and to-host).
	hostFile := filepath.Join(sharedDir, "sub", "file.txt")
	code, out, errs = apex(t, root, "env", "map", hostFile, "--to-guest", "--json")
	if code != 0 {
		t.Fatalf("env map mount to-guest: exit %d: %s", code, errs)
	}
	var mv envMapView
	if err := json.Unmarshal([]byte(out), &mv); err != nil {
		t.Fatal(err)
	}
	if mv.Output != "/mnt/shared/sub/file.txt" || mv.Rule != "mount" || mv.ReadOnly {
		t.Fatalf("mount to-guest = %+v", mv)
	}
	code, out, errs = apex(t, root, "env", "map", "/mnt/shared/sub/file.txt")
	if code != 0 || strings.TrimSpace(out) != hostFile {
		t.Fatalf("mount auto to-host: exit %d out=%q err=%s (want %q)", code, out, errs, hostFile)
	}

	// Map via workDir (to-guest and to-host).
	repoFile := filepath.Join(root, "cmd", "apex", "main.go")
	code, out, errs = apex(t, root, "env", "map", repoFile, "--to-guest")
	if code != 0 || strings.TrimSpace(out) != "/workspace/repo/cmd/apex/main.go" {
		t.Fatalf("workdir to-guest: exit %d out=%q err=%s", code, out, errs)
	}
	code, out, errs = apex(t, root, "env", "map", "/workspace/repo/cmd/apex/main.go", "--to-host")
	if code != 0 || strings.TrimSpace(out) != repoFile {
		t.Fatalf("workdir to-host: exit %d out=%q err=%s", code, out, errs)
	}
}

func TestEnvMapWSLAndCheckCorrupt(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := config.Save(root, &config.Config{
		Version: config.CurrentVersion,
		Environment: config.EnvironmentConfig{
			Target: config.EnvWSL,
			Distro: "Ubuntu",
		},
	}, false); err != nil {
		t.Fatal(err)
	}

	code, out, errs := apex(t, root, "env", "map", `C:\Users\dev\repo\a.go`, "--to-guest")
	if code != 0 || strings.TrimSpace(out) != "/mnt/c/Users/dev/repo/a.go" {
		t.Fatalf("wsl to-guest: exit %d out=%q err=%s", code, out, errs)
	}
	code, out, errs = apex(t, root, "env", "map", "/mnt/d/work/file.txt")
	if code != 0 || strings.TrimSpace(out) != `D:\work\file.txt` {
		t.Fatalf("wsl to-host: exit %d out=%q err=%s", code, out, errs)
	}

	// Unsafe mount in config.json must fail `apex env check` with exit 4.
	if err := os.WriteFile(filepath.Join(root, ".apex", "config.json"),
		[]byte(`{"version":1,"environment":{"mounts":["/etc:/etc-copy"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := apex(t, root, "env", "check"); code != 4 {
		t.Fatalf("env check unsafe mount: exit %d, want 4 (%s)", code, errs)
	}

	// Symlink to sensitive path created after config write must also fail `apex env check` with exit 4.
	if runtime.GOOS != "windows" {
		link := filepath.Join(root, "escape")
		if err := os.Symlink("/etc", link); err != nil {
			t.Fatal(err)
		}
		raw := `{"version":1,"environment":{"mounts":["./escape:/work"]}}`
		if err := os.WriteFile(filepath.Join(root, ".apex", "config.json"), []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
		if code, _, errs := apex(t, root, "env", "check"); code != 4 {
			t.Fatalf("env check symlink mount: exit %d, want 4 (%s)", code, errs)
		}
	}
}

func TestEnvStatusAndCheckSandboxAndHelper(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	caDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(caDir, "ca.pem")
	if err := os.WriteFile(caPath, []byte("cert-placeholder\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		Version: config.CurrentVersion,
		Environment: config.EnvironmentConfig{
			Target:           config.EnvRemote,
			Host:             "dev.example.com",
			HelperMode:       config.HelperModeRequired,
			HelperPath:       "/usr/local/bin/apex-remote",
			RemoteDaemonAddr: "127.0.0.1:8443",
			RemoteTLSCACert:  caPath,
			Sandbox: &config.SandboxConfig{
				Mode:          config.SandboxStrict,
				Network:       config.NetworkDeny,
				AllowFallback: false,
			},
		},
	}
	if _, err := config.Save(root, cfg, false); err != nil {
		t.Fatal(err)
	}

	code, out, errs := apex(t, root, "env", "status", "--json")
	if code != 0 {
		t.Fatalf("env status sandbox json: exit %d: %s", code, errs)
	}
	var st envStatusView
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatal(err)
	}
	if st.Sandbox == nil || st.Sandbox.Mode != config.SandboxStrict || st.Sandbox.Network != config.NetworkDeny {
		t.Fatalf("unexpected sandbox view: %+v", st.Sandbox)
	}
	if st.HelperMode != config.HelperModeRequired || st.HelperPath != "/usr/local/bin/apex-remote" || st.RemoteDaemonAddr != "127.0.0.1:8443" {
		t.Fatalf("unexpected helper fields: %+v", st)
	}
	if st.SandboxCapabilities.OS == "" || st.SandboxCapabilities.Backend == "" {
		t.Fatalf("missing sandbox capabilities: %+v", st.SandboxCapabilities)
	}

	code, out, errs = apex(t, root, "env", "status")
	if code != 0 {
		t.Fatalf("env status sandbox text: exit %d: %s", code, errs)
	}
	for _, want := range []string{
		"sandbox: mode=strict network=deny allowFallback=false",
		"sandboxBackend:",
		"helperMode: required",
		"helperPath: /usr/local/bin/apex-remote",
		"remoteDaemonAddr: 127.0.0.1:8443",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("env status text missing %q:\n%s", want, out)
		}
	}

	if code, out, errs := apex(t, root, "env", "check", "--json"); code != 0 || !strings.Contains(out, `"ok": true`) {
		t.Fatalf("env check sandbox valid: exit %d %s\n%s", code, errs, out)
	}

	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"bad sandbox mode", `{"version":1,"environment":{"sandbox":{"mode":"yolo"}}}`},
		{"bad sandbox network", `{"version":1,"environment":{"sandbox":{"network":"open"}}}`},
		{"sensitive writablePath", `{"version":1,"environment":{"sandbox":{"writablePaths":["~/.ssh"]}}}`},
		{"bad helperPath", `{"version":1,"environment":{"helperPath":"apex-remote;id"}}`},
		{"bad daemon addr", `{"version":1,"environment":{"remoteDaemonAddr":"host:99999"}}`},
		{"sensitive tls cert", `{"version":1,"environment":{"remoteTlsCaCert":"~/.ssh/ca.pem"}}`},
		{"non-local active sandbox helperMode off", `{"version":1,"environment":{"target":"remote","helperMode":"off","sandbox":{"mode":"workspace"}}}`},
		{"apexcode state dir readOnlyPath", `{"version":1,"environment":{"sandbox":{"readOnlyPaths":["~/Library/Application Support/ApexCode"]}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(root, ".apex", "config.json"), []byte(tc.raw), 0o644); err != nil {
				t.Fatal(err)
			}
			if code, _, errs := apex(t, root, "env", "check"); code != 4 {
				t.Fatalf("env check(%s): exit %d, want 4 (%s)", tc.name, code, errs)
			}
		})
	}
}
