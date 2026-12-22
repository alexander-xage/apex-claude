package shell

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"apex/app/internal/envexec"
	"apex/app/internal/vault"
	"apex/internal/config"
	"apex/internal/sandbox"
)

type stubEnvRunner struct {
	mu          sync.Mutex
	bins        map[string]string
	runFn       func(ctx context.Context, name string, args []string, dir string, env []string, maxOutput int) (envexec.ExecResult, error)
	bgFn        func(name string, args []string, env []string) (envexec.ProcessHandle, error)
	calls       []string
	bgStopped   atomic.Int32
}

func (r *stubEnvRunner) LookPath(file string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.bins[file]; ok {
		return p, nil
	}
	return "", errors.New("not found: " + file)
}

func (r *stubEnvRunner) Run(ctx context.Context, name string, args []string, dir string, env []string, maxOutput int) (envexec.ExecResult, error) {
	r.mu.Lock()
	r.calls = append(r.calls, name+" "+strings.Join(args, " "))
	fn := r.runFn
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, name, args, dir, env, maxOutput)
	}
	return envexec.ExecResult{}, nil
}

func (r *stubEnvRunner) StartBackground(name string, args []string, env []string) (envexec.ProcessHandle, error) {
	r.mu.Lock()
	r.calls = append(r.calls, "bg:"+name+" "+strings.Join(args, " "))
	fn := r.bgFn
	r.mu.Unlock()
	if fn != nil {
		return fn(name, args, env)
	}
	done := make(chan struct{})
	return &stubProcHandle{
		done: done,
		stop: func() error {
			r.bgStopped.Add(1)
			select {
			case <-done:
			default:
				close(done)
			}
			return nil
		},
	}, nil
}

type stubProcHandle struct {
	done chan struct{}
	stop func() error
}

func (h *stubProcHandle) Done() <-chan struct{} { return h.done }
func (h *stubProcHandle) Stop() error           { return h.stop() }

type stubEnvCreds struct {
	mat vault.EnvCredentialMaterial
	err error
}

func (c *stubEnvCreds) ResolveEnvCredential(idOrName, workspaceID, targetHost, caller string) (vault.EnvCredentialMaterial, error) {
	if c.err != nil {
		return vault.EnvCredentialMaterial{}, c.err
	}
	return c.mat, nil
}

func TestEnvServiceLifecycleStopGuardAttachAndMapping(t *testing.T) {
	rec := &recorder{}
	reg := NewWorkspaceRegistry(rec)
	reg.branch = func(string) string { return "" }

	wsDir := realTemp(t)
	var tartMounts []string
	if runtime.GOOS != "windows" {
		// Tart is macOS-only and forbids ':' (Windows drive letters) in mount host paths;
		// on Windows, WorkDir <-> RepoRoot still exercises MapEnvironmentPath cleanly.
		tartMounts = []string{wsDir + ":/workspace:rw"}
	}
	if _, err := config.Save(wsDir, &config.Config{
		Version: config.CurrentVersion,
		Environment: config.EnvironmentConfig{
			Target:       config.EnvTart,
			VMName:       "dev-vm",
			User:         "admin",
			WorkDir:      "/workspace",
			CredentialID: "cred-ssh-1",
			Mounts:       tartMounts,
		},
	}, false); err != nil {
		t.Fatal(err)
	}
	ws, err := reg.Add(AddWorkspaceRequest{Name: "tart-proj", Roots: []string{wsDir}})
	if err != nil {
		t.Fatal(err)
	}

	var vmRunning atomic.Bool
	vmRunning.Store(true)
	var stopCalled atomic.Int32

	runner := &stubEnvRunner{
		bins: map[string]string{
			"tart": "/opt/homebrew/bin/tart",
			"ssh":  "/usr/bin/ssh",
		},
		runFn: func(ctx context.Context, name string, args []string, dir string, env []string, maxOutput int) (envexec.ExecResult, error) {
			joined := strings.Join(args, " ")
			switch {
			case strings.HasSuffix(name, "tart") && strings.Contains(joined, "list"):
				state := "stopped"
				if vmRunning.Load() {
					state = "running"
				}
				return envexec.ExecResult{Stdout: `[{"Name":"dev-vm","Source":"oci","State":"` + state + `","Disk":20}]`}, nil
			case strings.HasSuffix(name, "tart") && strings.HasPrefix(joined, "ip "):
				return envexec.ExecResult{Stdout: "192.168.64.5\n"}, nil
			case strings.HasSuffix(name, "tart") && strings.HasPrefix(joined, "stop "):
				stopCalled.Add(1)
				vmRunning.Store(false)
				return envexec.ExecResult{}, nil
			case strings.HasSuffix(name, "ssh") && strings.Contains(joined, "rev-parse --abbrev-ref HEAD") && !strings.Contains(joined, "uname -sr"):
				return envexec.ExecResult{Stdout: "feature/env\n"}, nil
			case strings.HasSuffix(name, "ssh") && strings.Contains(joined, "status --porcelain"):
				return envexec.ExecResult{Stdout: " M main.go\n"}, nil
			case strings.HasSuffix(name, "ssh") && strings.Contains(joined, "diff --no-color"):
				return envexec.ExecResult{Stdout: "diff --git a/main.go b/main.go\n"}, nil
			case strings.HasSuffix(name, "ssh") && strings.Contains(joined, "uname -sr"):
				return envexec.ExecResult{Stdout: "OS:Linux 6.6\nWD:ok\nBR:feature/env\nAGENT:agy\nAGENT:claude\n"}, nil
			default:
				return envexec.ExecResult{}, nil
			}
		},
	}

	fakeKeyPEM := "-----BEGIN OPENSSH PRIVATE KEY-----\nSECRET_KEY_MATERIAL_DO_NOT_LEAK\n-----END OPENSSH PRIVATE KEY-----\n"
	creds := &stubEnvCreds{
		mat: vault.EnvCredentialMaterial{
			CredentialID:   "cred-ssh-1",
			CredentialName: "tart-key",
			Kind:           vault.KindSSHKey,
			Username:       "admin",
			PrivateKey:     fakeKeyPEM,
		},
	}

	stateDir := t.TempDir()
	envMgr := envexec.NewManagerWithRunner(stateDir, creds, rec, runner, "darwin")
	sessions := NewSessionManager(rec, reg)
	sessions.lookup = fakeLookup
	sessions.branch = func(string) string { return "main" }
	t.Cleanup(sessions.Shutdown)

	svc := NewEnvService(envMgr, reg, sessions)
	t.Cleanup(func() { _ = svc.ServiceShutdown() })

	// 1. DiscoverEnvironments
	disc := svc.DiscoverEnvironments()
	if !disc.TartAvailable || len(disc.TartVMs) != 1 || disc.TartVMs[0].Name != "dev-vm" {
		t.Fatalf("DiscoverEnvironments = %+v", disc)
	}

	// 2. GetEnvironmentStatus & ListEnvironmentStatuses
	st, err := svc.GetEnvironmentStatus(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Target != config.EnvTart || st.State != envexec.StateRunning || st.GuestIP != "192.168.64.5" {
		t.Fatalf("GetEnvironmentStatus = %+v", st)
	}
	allSt := svc.ListEnvironmentStatuses()
	if len(allSt) != 1 || allSt[0].WorkspaceID != ws.ID {
		t.Fatalf("ListEnvironmentStatuses = %+v", allSt)
	}

	// 3. MapEnvironmentPath (to-guest, to-host, invalid direction)
	hostFile := filepath.Join(wsDir, "src", "app.go")
	mappedGuest, err := svc.MapEnvironmentPath(ws.ID, hostFile, "to-guest")
	if err != nil || !mappedGuest.Matched || mappedGuest.MappedPath != "/workspace/src/app.go" || mappedGuest.EnvTarget != config.EnvTart {
		t.Fatalf("MapEnvironmentPath(to-guest) = %+v, err=%v", mappedGuest, err)
	}
	mappedHost, err := svc.MapEnvironmentPath(ws.ID, "/workspace/src/app.go", "to-host")
	if err != nil || !mappedHost.Matched || mappedHost.MappedPath != hostFile {
		t.Fatalf("MapEnvironmentPath(to-host) = %+v, err=%v", mappedHost, err)
	}
	if _, err := svc.MapEnvironmentPath(ws.ID, hostFile, "sideways"); err == nil {
		t.Fatal("expected error for invalid direction")
	}

	// 4. ProbeEnvironment & GetEnvironmentGitStatus
	probe, err := svc.ProbeEnvironment(ws.ID)
	if err != nil || !probe.Reachable || !probe.GuestWorkDirOK || !strings.HasPrefix(probe.GuestOS, "Linux") || len(probe.AvailableAgents) != 2 {
		t.Fatalf("ProbeEnvironment = %+v, err=%v", probe, err)
	}
	gitSt, err := svc.GetEnvironmentGitStatus(ws.ID)
	if err != nil || gitSt.Branch != "feature/env" || len(gitSt.Files) != 1 || gitSt.Files[0].Path != "main.go" {
		t.Fatalf("GetEnvironmentGitStatus = %+v, err=%v", gitSt, err)
	}

	// 5. AttachEnvironmentShell: verify redacted DisplayCmd, no raw secret leak, and cleanup on failure & shutdown.
	var launchedCmd string
	svc.openGUI = func(cmd string) error {
		launchedCmd = cmd
		return nil
	}
	attachRes, err := svc.AttachEnvironmentShell(ws.ID)
	if err != nil || !attachRes.Launched {
		t.Fatalf("AttachEnvironmentShell = %+v, err=%v", attachRes, err)
	}
	if strings.Contains(attachRes.Command, "SECRET_KEY_MATERIAL") || strings.Contains(launchedCmd, "SECRET_KEY_MATERIAL") {
		t.Fatalf("secret leaked in attach command! display=%q launched=%q", attachRes.Command, launchedCmd)
	}
	if attachRes.Command == "" {
		t.Fatalf("expected non-empty DisplayCmd in attachRes: %+v", attachRes)
	}
	// Verify temporary key file exists while terminal is connecting, then wiped by ServiceShutdown.
	tmpEnvDir := filepath.Join(stateDir, "tmp-env")
	entriesBefore, _ := os.ReadDir(tmpEnvDir)
	if len(entriesBefore) == 0 {
		t.Fatalf("expected materialized attach key under %s before shutdown", tmpEnvDir)
	}

	// Launch failure must wipe its own temp key immediately and return Launched=false with redacted DisplayCmd.
	svc.openGUI = func(cmd string) error {
		return errors.New("terminal unavailable")
	}
	failAttach, err := svc.AttachEnvironmentShell(ws.ID)
	if err != nil || failAttach.Launched || failAttach.Detail != "terminal unavailable" {
		t.Fatalf("failed attach = %+v, err=%v", failAttach, err)
	}
	if strings.Contains(failAttach.Command, "SECRET_KEY_MATERIAL") {
		t.Fatalf("secret leaked in failed attach display: %q", failAttach.Command)
	}
	entriesAfterFail, _ := os.ReadDir(tmpEnvDir)
	if len(entriesAfterFail) != len(entriesBefore) {
		t.Fatalf("failed attach leaked temp dir: before=%d after=%d", len(entriesBefore), len(entriesAfterFail))
	}

	// 6. StopEnvironment(wsID, false) refuses while an active thread exists; force=true stops thread then stops VM!
	th := createThread(t, sessions, CreateThreadRequest{WorkspaceID: ws.ID, Harness: "fake"})
	waitThreadState(t, sessions, th.ThreadID, StateIdle)

	if _, err := svc.StopEnvironment(ws.ID, false); err == nil || !strings.Contains(err.Error(), "active threads are running") {
		t.Fatalf("StopEnvironment(force=false) err = %v, want active threads guard", err)
	}
	if stopCalled.Load() != 0 {
		t.Fatalf("env stop should not have been called when force=false")
	}

	stoppedSt, err := svc.StopEnvironment(ws.ID, true)
	if err != nil {
		t.Fatalf("StopEnvironment(force=true): %v", err)
	}
	if stoppedSt.State != envexec.StateStopped || stopCalled.Load() != 1 {
		t.Fatalf("stoppedSt = %+v, stopCalled = %d", stoppedSt, stopCalled.Load())
	}
	if snap, err := sessions.Snapshot(th.ThreadID); err != nil || snap.State != StateStopped {
		t.Fatalf("active thread should be stopped after force StopEnvironment, got %+v err=%v", snap, err)
	}

	// 7. StartEnvironment starts the stopped VM.
	startedSt, err := svc.StartEnvironment(ws.ID)
	if err != nil {
		t.Fatalf("StartEnvironment: %v", err)
	}
	if startedSt.Target != config.EnvTart {
		t.Fatalf("StartEnvironment status = %+v", startedSt)
	}

	// 8. ServiceShutdown wipes tracked attach credentials.
	if err := svc.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	entriesAfterShutdown, _ := os.ReadDir(tmpEnvDir)
	if len(entriesAfterShutdown) != 0 {
		t.Fatalf("expected all tmp-env attach dirs wiped on shutdown, remaining: %v", entriesAfterShutdown)
	}
}

func TestEnvServiceAttachCleanupTTL(t *testing.T) {
	origTTL := attachCleanupTTL
	attachCleanupTTL = 30 * time.Millisecond
	t.Cleanup(func() { attachCleanupTTL = origTTL })

	svc := NewEnvService(nil, nil, nil)
	var cleaned atomic.Int32
	svc.trackAttachCleanup(func() { cleaned.Add(1) })
	waitUntil(t, "attach TTL cleanup", func() bool { return cleaned.Load() == 1 })
	if err := svc.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	if cleaned.Load() != 1 {
		t.Fatalf("cleanup count = %d, want 1", cleaned.Load())
	}
}

func TestFormatAttachLaunchCommandEnvAndSecurity(t *testing.T) {
	// POSIX: unsets empty vars with `env -u` and quotes non-empty vars, prefixed with leading space.
	posix, err := formatAttachLaunchCommandForOS("darwin", "/usr/bin/ssh", []string{"-t", "--", "dev@10.0.0.5"}, []string{
		"SSH_AUTH_SOCK=",
		"SSH_AGENT_PID=",
		"SSH_ASKPASS=/tmp/apex dir/askpass",
		"SSH_ASKPASS_REQUIRE=force",
		"DISPLAY=apex:0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(posix, " env -u SSH_AUTH_SOCK -u SSH_AGENT_PID ") {
		t.Fatalf("unexpected POSIX env prefix: %q", posix)
	}
	if !strings.Contains(posix, "SSH_ASKPASS='/tmp/apex dir/askpass'") || !strings.Contains(posix, "'/usr/bin/ssh'") {
		t.Fatalf("missing quoted askpass/ssh in POSIX command: %q", posix)
	}

	// Windows: uses Remove-Item Env:... and $env:...='...' before &.
	win, err := formatAttachLaunchCommandForOS("windows", `C:\Windows\System32\wsl.exe`, []string{"-d", "Ubuntu"}, []string{
		"WSLENV=",
		"SSH_AUTH_SOCK=",
		"DISPLAY=apex:0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(win, "Remove-Item Env:WSLENV") || !strings.Contains(win, "$env:DISPLAY='apex:0'") || !strings.Contains(win, "& 'C:\\Windows\\System32\\wsl.exe'") {
		t.Fatalf("unexpected Windows attach command: %q", win)
	}

	// Rejects injection / malformed inputs.
	if _, err := formatAttachLaunchCommandForOS("darwin", "-oProxyCommand=id", nil, nil); err == nil {
		t.Fatal("expected rejection for leading '-' command")
	}
	if _, err := formatAttachLaunchCommandForOS("darwin", "/usr/bin/ssh", []string{"a\x00b"}, nil); err == nil {
		t.Fatal("expected rejection for NUL byte in arg")
	}
	if _, err := formatAttachLaunchCommandForOS("darwin", "/usr/bin/ssh", nil, []string{"BAD;id=1"}); err == nil {
		t.Fatal("expected rejection for unsafe env var name")
	}
	if _, err := formatAttachLaunchCommandForOS("darwin", "/usr/bin/ssh", nil, []string{"FOO=bar\nbaz"}); err == nil {
		t.Fatal("expected rejection for newline in env value")
	}
}

func TestEnvServiceListStatusesHandlesInvalidConfig(t *testing.T) {
	rec := &recorder{}
	reg := NewWorkspaceRegistry(rec)
	reg.branch = func(string) string { return "" }

	badDir := realTemp(t)
	if err := os.MkdirAll(filepath.Join(badDir, ".apex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, ".apex", "config.json"), []byte(`{bad json`), 0o644); err != nil {
		t.Fatal(err)
	}
	ws, err := reg.Add(AddWorkspaceRequest{Name: "broken", Roots: []string{badDir}})
	if err != nil {
		t.Fatal(err)
	}

	envMgr := envexec.NewManagerWithRunner(t.TempDir(), nil, rec, &stubEnvRunner{}, "darwin")
	svc := NewEnvService(envMgr, reg, nil)
	statuses := svc.ListEnvironmentStatuses()
	if len(statuses) != 1 || statuses[0].WorkspaceID != ws.ID || statuses[0].State != envexec.StateError || statuses[0].Error == "" {
		t.Fatalf("expected StateError for invalid config workspace, got %+v", statuses)
	}
	if _, err := svc.GetEnvironmentStatus(ws.ID); err == nil {
		t.Fatal("expected GetEnvironmentStatus to fail closed on corrupt config")
	}
}

func TestWorkspaceServiceGuestBrowseAndPreview(t *testing.T) {
	rec := &recorder{}
	reg := NewWorkspaceRegistry(rec)
	reg.branch = func(string) string { return "" }

	wsDir := realTemp(t)
	if err := os.WriteFile(filepath.Join(wsDir, "host.txt"), []byte("from host"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Save(wsDir, &config.Config{
		Version: config.CurrentVersion,
		Environment: config.EnvironmentConfig{
			Target:  config.EnvVM,
			Host:    "10.0.0.5",
			User:    "dev",
			WorkDir: "/srv/app",
		},
	}, false); err != nil {
		t.Fatal(err)
	}
	ws, err := reg.Add(AddWorkspaceRequest{Name: "vm-ws", Roots: []string{wsDir}})
	if err != nil {
		t.Fatal(err)
	}

	pngBytes, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	pngB64 := base64.StdEncoding.EncodeToString(pngBytes)
	txtBytes := []byte("package guest\n")
	pdfBytes := []byte("%PDF-1.4\n%guest\n")
	pdfB64 := base64.StdEncoding.EncodeToString(pdfBytes)
	binBytes := []byte{0x00, 0x01, 0x02, 0xff}

	runner := &stubEnvRunner{
		bins: map[string]string{"ssh": "/usr/bin/ssh"},
		runFn: func(ctx context.Context, name string, args []string, dir string, env []string, maxOutput int) (envexec.ExecResult, error) {
			joined := strings.Join(args, " ")
			switch {
			case strings.Contains(joined, `for p in "$d"/*`):
				return envexec.ExecResult{Stdout: "d\t0\t1700000000\tsrc\nf\t14\t1700000000\tmain.go\nf\t5\t1700000000\t.env\n"}, nil
			case strings.Contains(joined, "/srv/app/main.go"):
				return envexec.ExecResult{Stdout: "14\t1700000000\n" + string(txtBytes)}, nil
			case strings.Contains(joined, "/srv/app/logo.png"):
				return envexec.ExecResult{Stdout: "68\t1700000000\n" + string(pngBytes)}, nil
			case strings.Contains(joined, "/srv/app/spec.pdf"):
				return envexec.ExecResult{Stdout: "16\t1700000000\n" + string(pdfBytes)}, nil
			case strings.Contains(joined, "/srv/app/raw.bin"):
				return envexec.ExecResult{Stdout: "4\t1700000000\n" + string(binBytes)}, nil
			default:
				return envexec.ExecResult{}, nil
			}
		},
	}

	envMgr := envexec.NewManagerWithRunner(t.TempDir(), nil, rec, runner, "darwin")
	wsSvc := NewWorkspaceService(reg, nil)
	wsSvc.SetEnvManager(envMgr)

	// Guest listing (hidden excluded by default, dirs sorted first).
	guestDir, err := wsSvc.ListWorkspaceDirectory(ws.ID, "", false, "guest")
	if err != nil {
		t.Fatal(err)
	}
	if guestDir.EnvScope != "guest" || guestDir.EnvTarget != config.EnvVM || guestDir.Path != "/srv/app" || guestDir.Parent != "/srv" {
		t.Fatalf("guestDir = %+v", guestDir)
	}
	if len(guestDir.Entries) != 2 || !guestDir.Entries[0].IsDir || guestDir.Entries[0].Name != "src" || guestDir.Entries[1].Name != "main.go" {
		t.Fatalf("guestDir.Entries = %+v", guestDir.Entries)
	}

	// Host listing explicitly selected.
	hostDir, err := wsSvc.ListWorkspaceDirectory(ws.ID, "", false, "host")
	if err != nil {
		t.Fatal(err)
	}
	if hostDir.EnvScope != "host" || hostDir.Path != wsDir || len(hostDir.Entries) != 1 || hostDir.Entries[0].Name != "host.txt" {
		t.Fatalf("hostDir = %+v", hostDir)
	}

	// Auto scope defaults to guest when dirPath is empty on non-local workspace, and host when dirPath is inside host root.
	autoGuest, err := wsSvc.ListWorkspaceDirectory(ws.ID, "", true, "auto")
	if err != nil || autoGuest.EnvScope != "guest" || len(autoGuest.Entries) != 3 {
		t.Fatalf("autoGuest = %+v, err=%v", autoGuest, err)
	}
	autoHost, err := wsSvc.ListWorkspaceDirectory(ws.ID, wsDir, false, "auto")
	if err != nil || autoHost.EnvScope != "host" {
		t.Fatalf("autoHost = %+v, err=%v", autoHost, err)
	}

	// Guest previews: text, image, pdf, binary.
	txt, err := wsSvc.ReadWorkspaceFilePreview(ws.ID, "/srv/app/main.go", "guest")
	if err != nil || txt.Kind != "text" || txt.Lang != "go" || txt.Text != "package guest\n" || txt.EnvScope != "guest" || txt.EnvTarget != config.EnvVM {
		t.Fatalf("guest text preview = %+v, err=%v", txt, err)
	}
	img, err := wsSvc.ReadWorkspaceFilePreview(ws.ID, "/srv/app/logo.png", "guest")
	if err != nil || img.Kind != "image" || img.Mime != "image/png" || img.DataBase64 != pngB64 || img.EnvScope != "guest" {
		t.Fatalf("guest image preview = %+v, err=%v", img, err)
	}
	pdf, err := wsSvc.ReadWorkspaceFilePreview(ws.ID, "/srv/app/spec.pdf", "guest")
	if err != nil || pdf.Kind != "pdf" || pdf.Mime != "application/pdf" || pdf.DataBase64 != pdfB64 {
		t.Fatalf("guest pdf preview = %+v, err=%v", pdf, err)
	}
	bin, err := wsSvc.ReadWorkspaceFilePreview(ws.ID, "/srv/app/raw.bin", "guest")
	if err != nil || bin.Kind != "binary" || bin.DataBase64 != "" {
		t.Fatalf("guest binary preview = %+v, err=%v", bin, err)
	}

	// Invalid scope rejected.
	if _, err := wsSvc.ListWorkspaceDirectory(ws.ID, "", false, "bogus"); err == nil {
		t.Fatal("expected error for invalid scope")
	}
	if _, err := wsSvc.ReadWorkspaceFilePreview(ws.ID, "/srv/app/main.go", "bogus"); err == nil {
		t.Fatal("expected error for invalid preview scope")
	}

	// Local workspace rejects scope="guest".
	localDir := realTemp(t)
	localWS, err := reg.Add(AddWorkspaceRequest{Name: "local-ws", Roots: []string{localDir}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wsSvc.ListWorkspaceDirectory(localWS.ID, "", false, "guest"); err == nil {
		t.Fatal("expected local workspace to reject scope=guest")
	}
}

func TestEnvServiceHelperBundleBootstrapAndSandboxCapabilities(t *testing.T) {
	// 1. Nil manager fails safely with non-nil empty Binaries slice.
	nilSvc := NewEnvService(nil, nil, nil)
	nilBundle := nilSvc.GetHelperBundleStatus()
	if nilBundle.Available || nilBundle.Binaries == nil || len(nilBundle.Binaries) != 0 || nilBundle.Error == "" {
		t.Fatalf("nil manager GetHelperBundleStatus = %+v", nilBundle)
	}
	// Empty workspaceID returns host local sandbox capabilities even without workspace lookup.
	hostCaps, err := nilSvc.GetSandboxCapabilities("")
	if err != nil {
		t.Fatalf("GetSandboxCapabilities(\"\") err = %v", err)
	}
	wantHost := sandbox.DetectCapabilities()
	if hostCaps.OS != wantHost.OS || hostCaps.Arch != wantHost.Arch || hostCaps.Backend != wantHost.Backend {
		t.Fatalf("GetSandboxCapabilities(\"\") = %+v, want %+v", hostCaps, wantHost)
	}

	// 2. Build a valid helpers directory with checksums.json for the current host OS/arch.
	helpersDir := t.TempDir()
	binName := "apex-remote-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binBytes := []byte("#!/bin/sh\necho ok\n")
	sum := sha256.Sum256(binBytes)
	sumHex := hex.EncodeToString(sum[:])
	if err := os.WriteFile(filepath.Join(helpersDir, binName), binBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := map[string]any{
		"version":         "0.1.0",
		"protocolVersion": 1,
		"binaries": []map[string]any{
			{
				"os":        runtime.GOOS,
				"arch":      runtime.GOARCH,
				"filename":  binName,
				"sha256":    sumHex,
				"sizeBytes": len(binBytes),
			},
		},
	}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(helpersDir, "checksums.json"), manifestBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	rec := &recorder{}
	reg := NewWorkspaceRegistry(rec)
	reg.branch = func(string) string { return "" }

	localDir := realTemp(t)
	if _, err := config.Save(localDir, &config.Config{
		Version: config.CurrentVersion,
		Environment: config.EnvironmentConfig{
			Target: config.EnvLocal,
			Sandbox: &config.SandboxConfig{
				Mode: config.SandboxWorkspace,
			},
		},
	}, false); err != nil {
		t.Fatal(err)
	}
	localWS, err := reg.Add(AddWorkspaceRequest{Name: "local-sbx", Roots: []string{localDir}})
	if err != nil {
		t.Fatal(err)
	}

	versionJSON, err := json.Marshal(map[string]any{
		"version":         "0.1.0",
		"protocolVersion": 1,
		"os":              runtime.GOOS,
		"arch":            runtime.GOARCH,
		"sha256":          sumHex,
		"sandboxCaps": sandbox.Capabilities{
			OS:                 runtime.GOOS,
			Arch:               runtime.GOARCH,
			Backend:            sandbox.BackendSeatbelt,
			Available:          true,
			NetworkIsolation:   true,
			FSReadOnlyEnforced: true,
			Detail:             "seatbelt ready",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	runner := &stubEnvRunner{
		bins: map[string]string{
			"sandbox-exec": "/usr/bin/sandbox-exec",
			"bwrap":        "/usr/bin/bwrap",
		},
		runFn: func(ctx context.Context, name string, args []string, dir string, env []string, maxOutput int) (envexec.ExecResult, error) {
			if strings.Contains(strings.Join(args, " "), "version") {
				return envexec.ExecResult{Stdout: string(versionJSON) + "\n"}, nil
			}
			return envexec.ExecResult{}, nil
		},
	}

	envMgr := envexec.NewManagerWithRunner(t.TempDir(), nil, rec, runner, runtime.GOOS)
	envMgr.SetHelpersDir(helpersDir)
	t.Cleanup(envMgr.Shutdown)

	svc := NewEnvService(envMgr, reg, nil)
	t.Cleanup(func() { _ = svc.ServiceShutdown() })

	// GetHelperBundleStatus verifies live SHA-256 against checksums.json.
	bundle := svc.GetHelperBundleStatus()
	if !bundle.Available || bundle.Version != "0.1.0" || bundle.ProtocolVersion != 1 || len(bundle.Binaries) != 1 {
		t.Fatalf("GetHelperBundleStatus = %+v", bundle)
	}
	if !bundle.Binaries[0].Verified || bundle.Binaries[0].SHA256 != sumHex {
		t.Fatalf("bundled binary = %+v, want verified sha %s", bundle.Binaries[0], sumHex)
	}

	// BootstrapEnvironmentHelper on local workspace verifies bundled helper without uploading.
	bootRes, err := svc.BootstrapEnvironmentHelper(localWS.ID)
	if err != nil {
		t.Fatalf("BootstrapEnvironmentHelper(local) err = %v", err)
	}
	if !bootRes.Verified || bootRes.Uploaded || bootRes.SHA256 != sumHex || bootRes.ProtocolVersion != 1 {
		t.Fatalf("BootstrapEnvironmentHelper(local) = %+v", bootRes)
	}
	if _, err := svc.BootstrapEnvironmentHelper("w-missing"); !errors.Is(err, ErrUnknownWorkspace) {
		t.Fatalf("BootstrapEnvironmentHelper(unknown) err = %v, want ErrUnknownWorkspace", err)
	}

	// GetSandboxCapabilities on workspace delegates to envMgr.SandboxCapabilities; unknown workspace fails closed.
	wsCaps, err := svc.GetSandboxCapabilities(localWS.ID)
	if err != nil {
		t.Fatalf("GetSandboxCapabilities(localWS) err = %v", err)
	}
	if wsCaps.OS != runtime.GOOS || wsCaps.Backend == "" {
		t.Fatalf("GetSandboxCapabilities(localWS) = %+v", wsCaps)
	}
	if _, err := svc.GetSandboxCapabilities("w-missing"); !errors.Is(err, ErrUnknownWorkspace) {
		t.Fatalf("GetSandboxCapabilities(unknown) err = %v, want ErrUnknownWorkspace", err)
	}
}
