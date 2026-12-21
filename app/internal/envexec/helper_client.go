package envexec

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"apex/app/internal/acp"
	"apex/internal/config"
	"apex/internal/remoteproto"
)

// HelperClient is an authenticated RPC client talking to an apex-remote helper over stdio or TLS daemon socket.
type HelperClient struct {
	conn        *remoteproto.Conn
	hello       remoteproto.HelloResponse
	cmd         *exec.Cmd
	cleanupOnce sync.Once
	cleanup     func()
}

type writeCloserWithHook struct {
	io.WriteCloser
	onClose func()
	once    sync.Once
}

func (w *writeCloserWithHook) Close() error {
	err := w.WriteCloser.Close()
	w.once.Do(func() {
		if w.onClose != nil {
			w.onClose()
		}
	})
	return err
}

func generateAuthToken() (string, error) {
	var b [32]byte // 256-bit random token
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("envexec: generate auth token: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

func buildStdioHelperFlags(cfg config.EnvironmentConfig, guestWorkDir string) []string {
	var flags []string
	if guestWorkDir != "" {
		flags = append(flags, "--root", guestWorkDir)
	}
	if cfg.Sandbox != nil {
		if cfg.Sandbox.Mode != "" {
			flags = append(flags, "--sandbox", cfg.Sandbox.Mode)
			flags = append(flags, "--network", effectiveSandboxNetwork(cfg))
		}
		if cfg.Sandbox.AllowFallback {
			flags = append(flags, "--allow-fallback")
		}
		if cfg.Sandbox.ScrubEnv != nil && !*cfg.Sandbox.ScrubEnv {
			flags = append(flags, "--no-scrub-env")
		}
		for _, p := range cfg.Sandbox.ReadOnlyPaths {
			flags = append(flags, "--ro-path", p)
		}
		for _, p := range cfg.Sandbox.WritablePaths {
			flags = append(flags, "--rw-path", p)
		}
		for _, p := range cfg.Sandbox.DenyPaths {
			flags = append(flags, "--deny-path", p)
		}
	}
	for _, name := range cfg.EnvAllowlist {
		if envVarNameRe.MatchString(name) {
			flags = append(flags, "--env-allow", name)
		}
	}
	flags = append(flags, "--require-auth")
	return flags
}

// DialHelperStdio starts `<helperPath> stdio --require-auth` (locally or over hardened SSH/WSL),
// passes a fresh 256-bit ephemeral token out of CLI argv, performs the remote/hello handshake,
// and verifies ProtocolVersion == remoteproto.ProtocolVersion.
func (m *Manager) DialHelperStdio(ctx context.Context, spec WorkspaceSpec, helperPath string) (*HelperClient, error) {
	if _, err := ValidateSpec(spec); err != nil {
		return nil, err
	}
	if helperPath != "" {
		if err := config.ValidateHelperPath(helperPath); err != nil {
			if normalizedTarget(spec.Config.Target) != config.EnvLocal {
				return nil, fmt.Errorf("envexec: %w", err)
			}
		}
	}

	token, err := generateAuthToken()
	if err != nil {
		return nil, err
	}
	target := normalizedTarget(spec.Config.Target)

	var cmd *exec.Cmd
	var extraCleanup func()
	var writeTokenToStdin bool

	switch target {
	case config.EnvLocal:
		binPath := helperPath
		if binPath == "" {
			bin, _, err := m.findVerifiedBundledHelper(m.hostOS, runtime.GOARCH)
			if err != nil {
				return nil, err
			}
			binPath = bin.Path
		} else {
			for _, r := range binPath {
				if r < 0x20 || r == 0x7f {
					return nil, errors.New("envexec: local helperPath contains control characters")
				}
			}
			if !filepath.IsAbs(binPath) {
				return nil, fmt.Errorf("envexec: local helperPath %q must be absolute", binPath)
			}
			info, lerr := os.Lstat(binPath)
			if lerr != nil {
				return nil, fmt.Errorf("envexec: stat local helperPath %q: %w", binPath, lerr)
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				return nil, fmt.Errorf("envexec: local helperPath %q must be a regular non-symlink file", binPath)
			}
		}
		args := append([]string{"stdio"}, buildStdioHelperFlags(spec.Config, spec.RepoRoot)...)
		cmd = exec.Command(binPath, args...)
		cmd.Env = append(StripEnvKeys(acp.SanitizedEnviron(), remoteproto.TokenEnvVar), remoteproto.TokenEnvVar+"="+token)
	case config.EnvWSL:
		if m.hostOS != "windows" {
			return nil, errors.New("envexec: WSL requires a Windows host")
		}
		wslBin, err := m.runner.LookPath("wsl.exe")
		if err != nil {
			return nil, fmt.Errorf("envexec: wsl.exe not found: %w", err)
		}
		remoteBody := buildStdioBootstrapShell(helperPath, spec.Config, spec.Config.WorkDir)
		script := BuildGuestShellScript(spec.Config.WorkDir, nil, remoteBody)
		args := []string{}
		if spec.Config.Distro != "" {
			args = append(args, "-d", spec.Config.Distro)
		}
		if spec.Config.User != "" {
			args = append(args, "-u", spec.Config.User)
		}
		args = append(args, "--", "sh", "-c", script)
		cmd = exec.Command(wslBin, args...)
		cmd.Env = SanitizedWSLEnv()
		writeTokenToStdin = true
	case config.EnvTart, config.EnvVM, config.EnvRemote:
		tc, err := m.sshTargetFromSpec(ctx, spec, nil, false)
		if err != nil {
			return nil, err
		}
		ps, err := m.prepareSSH(ctx, spec, tc, "envexec.helper")
		if err != nil {
			return nil, err
		}
		extraCleanup = ps.cleanup
		remoteBody := buildStdioBootstrapShell(helperPath, spec.Config, spec.Config.WorkDir)
		script := BuildGuestShellScript(spec.Config.WorkDir, nil, remoteBody)
		args := append(append([]string(nil), ps.args...), "sh -c "+PosixQuote(script))
		cmd = exec.Command(ps.sshBin, args...)
		cmd.Env = ps.env
		writeTokenToStdin = true
	default:
		if extraCleanup != nil {
			extraCleanup()
		}
		return nil, fmt.Errorf("envexec: unsupported helper target %q", target)
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		if extraCleanup != nil {
			extraCleanup()
		}
		return nil, fmt.Errorf("envexec: helper stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		if extraCleanup != nil {
			extraCleanup()
		}
		return nil, fmt.Errorf("envexec: helper stdout pipe: %w", err)
	}
	var stderrBuf boundedBuffer
	stderrBuf.limit = 8192
	cmd.Stderr = &stderrBuf

	setHelperSysProcAttr(cmd)
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		if extraCleanup != nil {
			extraCleanup()
		}
		return nil, fmt.Errorf("envexec: start helper stdio: %w", err)
	}

	stopProc := func() {
		killHelperProcess(cmd)
		_ = cmd.Wait()
		if extraCleanup != nil {
			extraCleanup()
		}
	}

	if writeTokenToStdin {
		// Deliver token via stdin line consumed by POSIX `read` BEFORE `exec apex-remote stdio`.
		// Keeps the secret completely out of host and guest process argument lists (ps).
		if _, err := io.WriteString(stdin, token+"\n"); err != nil {
			_ = stdin.Close()
			stopProc()
			return nil, fmt.Errorf("envexec: deliver helper auth token: %w", ScrubError(err, []string{token}))
		}
	}

	c := &HelperClient{
		cmd:     cmd,
		cleanup: stopProc,
	}
	wc := &writeCloserWithHook{
		WriteCloser: stdin,
	}
	c.conn = remoteproto.NewConn(stdout, wc, nil)

	hello, err := c.handshake(ctx, token)
	if err != nil {
		_ = c.Close()
		stderrMsg := strings.TrimSpace(ScrubText(stderrBuf.String(), []string{token}))
		if stderrMsg != "" {
			return nil, fmt.Errorf("%w (stderr: %s)", err, stderrMsg)
		}
		return nil, err
	}
	c.hello = hello
	return c, nil
}

func buildStdioBootstrapShell(helperPath string, cfg config.EnvironmentConfig, guestWorkDir string) string {
	rawFlags := buildStdioHelperFlags(cfg, guestWorkDir)
	quoted := make([]string, 0, len(rawFlags))
	for _, f := range rawFlags {
		quoted = append(quoted, PosixQuote(f))
	}
	if guestWorkDir == "" {
		quoted = append([]string{"--root", `"$PWD"`}, quoted...)
	}
	return fmt.Sprintf(
		`IFS= read -r %s || exit 1; export %s; %s; exec "$hp" stdio %s`,
		remoteproto.TokenEnvVar,
		remoteproto.TokenEnvVar,
		helperShellAssign(helperPath),
		strings.Join(quoted, " "),
	)
}

func isLoopbackHost(host string) bool {
	h := strings.TrimSpace(host)
	if strings.EqualFold(h, "localhost") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// DialHelperDaemon connects to an apex-remote daemon over TLS 1.3 (validating server cert against tlsCACert
// when provided). Plaintext connections are strictly refused for non-loopback addresses.
func DialHelperDaemon(ctx context.Context, addr, tlsCACert, authToken string) (*HelperClient, error) {
	if err := config.ValidateRemoteDaemonAddr(addr); err != nil {
		return nil, fmt.Errorf("envexec: %w", err)
	}
	if addr == "" {
		return nil, errors.New("envexec: remote daemon address is required")
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("envexec: invalid daemon address %q: %w", addr, err)
	}

	dialer := &net.Dialer{Timeout: 15 * time.Second}
	var netConn net.Conn
	if isLoopbackHost(host) && strings.TrimSpace(tlsCACert) == "" {
		netConn, err = dialer.DialContext(ctx, "tcp", addr)
	} else {
		tlsCfg := &tls.Config{
			MinVersion: tls.VersionTLS13,
			ServerName: host,
		}
		if strings.TrimSpace(tlsCACert) != "" {
			rawCA := strings.TrimSpace(tlsCACert)
			if !strings.HasPrefix(rawCA, "~/") && !filepath.IsAbs(rawCA) {
				absCA, aerr := filepath.Abs(rawCA)
				if aerr != nil {
					return nil, fmt.Errorf("envexec: resolve TLS CA cert path: %w", aerr)
				}
				rawCA = absCA
			}
			caPath, verr := config.ValidateTLSFilePath("", "environment.remoteTlsCaCert", rawCA)
			if verr != nil {
				return nil, fmt.Errorf("envexec: %w", verr)
			}
			pemData, rerr := os.ReadFile(caPath)
			if rerr != nil {
				return nil, fmt.Errorf("envexec: read TLS CA cert: %w", rerr)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pemData) {
				return nil, errors.New("envexec: TLS CA cert file contains no valid PEM certificates")
			}
			tlsCfg.RootCAs = pool
		}
		td := &tls.Dialer{NetDialer: dialer, Config: tlsCfg}
		netConn, err = td.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return nil, fmt.Errorf("envexec: dial helper daemon %s: %w", addr, ScrubError(err, []string{authToken}))
	}

	c := &HelperClient{
		conn:    remoteproto.NewConn(netConn, netConn, nil),
		cleanup: func() { _ = netConn.Close() },
	}
	hello, err := c.handshake(ctx, authToken)
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	c.hello = hello
	return c, nil
}

func (c *HelperClient) handshake(ctx context.Context, token string) (remoteproto.HelloResponse, error) {
	hctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var resp remoteproto.HelloResponse
	err := c.conn.Call(hctx, remoteproto.MethodHello, remoteproto.HelloRequest{
		ProtocolVersion: remoteproto.ProtocolVersion,
		AuthToken:       token,
	}, &resp)
	if err != nil {
		return remoteproto.HelloResponse{}, fmt.Errorf("envexec: helper handshake failed: %w", ScrubError(err, []string{token}))
	}
	if resp.ProtocolVersion != remoteproto.ProtocolVersion {
		return remoteproto.HelloResponse{}, fmt.Errorf("envexec: helper protocol version mismatch (got %d, want %d)", resp.ProtocolVersion, remoteproto.ProtocolVersion)
	}
	return resp, nil
}

// Hello returns the verified handshake metadata from the remote helper.
func (c *HelperClient) Hello() remoteproto.HelloResponse {
	return c.hello
}

// Ping verifies helper liveness.
func (c *HelperClient) Ping(ctx context.Context) (remoteproto.PingResponse, error) {
	var resp remoteproto.PingResponse
	if err := c.conn.Call(ctx, remoteproto.MethodPing, struct{}{}, &resp); err != nil {
		return remoteproto.PingResponse{}, err
	}
	return resp, nil
}

func (c *HelperClient) relDirFor(guestDir string) string {
	if guestDir == "" {
		return ""
	}
	root := c.hello.WorkspaceRoot
	if root == "" {
		return guestDir
	}
	cleanRoot := filepath.Clean(root)
	cleanDir := filepath.Clean(guestDir)
	if cleanDir == cleanRoot {
		return ""
	}
	if rel, err := filepath.Rel(cleanRoot, cleanDir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(rel)
	}
	// POSIX fallback when host OS separator differs from guest POSIX root.
	pRoot := path.Clean(strings.ReplaceAll(root, `\`, `/`))
	pDir := path.Clean(strings.ReplaceAll(guestDir, `\`, `/`))
	if pDir == pRoot {
		return ""
	}
	if strings.HasPrefix(pDir, pRoot+"/") {
		return strings.TrimPrefix(pDir, pRoot+"/")
	}
	return guestDir
}

// Exec runs a command via the authenticated remote helper.
func (c *HelperClient) Exec(ctx context.Context, req ExecRequest) (ExecResult, error) {
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultExecTimeout
	}
	maxOut := req.MaxOutput
	if maxOut <= 0 {
		maxOut = defaultExecMaxOutput
	}
	ectx, cancel := context.WithTimeout(ctx, timeout+5*time.Second)
	defer cancel()
	var res remoteproto.ExecResult
	err := c.conn.Call(ectx, remoteproto.MethodExec, remoteproto.ExecParams{
		Command:        req.Command,
		Args:           req.Args,
		RelDir:         c.relDirFor(req.GuestDir),
		Env:            req.Env,
		TimeoutMs:      int(timeout / time.Millisecond),
		MaxOutputBytes: maxOut,
	}, &res)
	if err != nil {
		return ExecResult{ExitCode: -1}, err
	}
	return ExecResult{
		ExitCode: res.ExitCode,
		Stdout:   res.Stdout,
		Stderr:   res.Stderr,
		TimedOut: res.TimedOut,
	}, nil
}

// ListDir lists entries in a directory confined to the helper's workspace root.
func (c *HelperClient) ListDir(ctx context.Context, guestPath string, showHidden bool) ([]RemoteDirEntry, string, error) {
	var res remoteproto.FSListResult
	if err := c.conn.Call(ctx, remoteproto.MethodFSList, remoteproto.FSListParams{
		Path:       guestPath,
		ShowHidden: showHidden,
	}, &res); err != nil {
		return nil, "", err
	}
	entries := make([]RemoteDirEntry, 0, len(res.Entries))
	for _, e := range res.Entries {
		entries = append(entries, RemoteDirEntry{
			Name:    e.Name,
			Path:    e.Path,
			IsDir:   e.IsDir,
			Size:    e.Size,
			ModTime: e.ModTime,
		})
	}
	return entries, res.Path, nil
}

// ReadFile reads a bounded preview of a file confined to the helper's workspace root.
func (c *HelperClient) ReadFile(ctx context.Context, guestPath string, maxBytes int64) (RemoteFileData, error) {
	if maxBytes <= 0 {
		maxBytes = defaultReadMaxBytes
	}
	var res remoteproto.FSReadResult
	if err := c.conn.Call(ctx, remoteproto.MethodFSRead, remoteproto.FSReadParams{
		Path:     guestPath,
		MaxBytes: maxBytes,
	}, &res); err != nil {
		return RemoteFileData{}, err
	}
	data, err := base64.StdEncoding.DecodeString(res.DataBase64)
	if err != nil {
		return RemoteFileData{}, fmt.Errorf("envexec: decode helper file data: %w", err)
	}
	return RemoteFileData{
		Path:      res.Path,
		Name:      res.Name,
		Size:      res.Size,
		ModTime:   res.ModTime,
		Data:      data,
		Truncated: res.Truncated,
	}, nil
}

// ListFiles searches file paths confined to the helper's workspace root.
func (c *HelperClient) ListFiles(ctx context.Context, guestDir, query string, limit int) ([]string, error) {
	if limit <= 0 {
		limit = defaultListFilesLimit
	}
	if limit > maxListFilesLimit {
		limit = maxListFilesLimit
	}
	var res remoteproto.FSFindResult
	if err := c.conn.Call(ctx, remoteproto.MethodFSFind, remoteproto.FSFindParams{
		RelDir: c.relDirFor(guestDir),
		Query:  query,
		Limit:  limit,
	}, &res); err != nil {
		return nil, err
	}
	if res.Paths == nil {
		return []string{}, nil
	}
	return res.Paths, nil
}

// GitStatus returns git status and bounded diff via the remote helper.
func (c *HelperClient) GitStatus(ctx context.Context, guestDir string) (GitStatusResult, error) {
	var res remoteproto.GitStatusResult
	if err := c.conn.Call(ctx, remoteproto.MethodGitStat, remoteproto.GitStatusParams{
		RelDir:       c.relDirFor(guestDir),
		MaxDiffBytes: defaultGitDiffMaxByte,
	}, &res); err != nil {
		return GitStatusResult{}, err
	}
	files := make([]GitStatusEntry, 0, len(res.Files))
	for _, f := range res.Files {
		files = append(files, GitStatusEntry{Path: f.Path, Status: f.Status})
	}
	return GitStatusResult{
		Branch:    res.Branch,
		GuestDir:  res.Dir,
		Files:     files,
		Diff:      res.Diff,
		Truncated: res.Truncated,
	}, nil
}

// GitBranch returns the active git branch via the remote helper.
func (c *HelperClient) GitBranch(ctx context.Context, guestDir string) (string, error) {
	var res remoteproto.GitBranchResult
	if err := c.conn.Call(ctx, remoteproto.MethodGitBr, remoteproto.GitBranchParams{
		RelDir: c.relDirFor(guestDir),
	}, &res); err != nil {
		return "", err
	}
	return res.Branch, nil
}

// Close shuts down the helper session, closes the transport, terminates any spawned process,
// and deterministically wipes ephemeral credential material.
func (c *HelperClient) Close() error {
	var err error
	c.cleanupOnce.Do(func() {
		if c.conn != nil {
			sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = c.conn.Call(sctx, remoteproto.MethodShutdown, struct{}{}, nil)
			cancel()
			err = c.conn.Close()
		}
		if c.cleanup != nil {
			c.cleanup()
		}
	})
	return err
}

// resolveDaemonAuthToken resolves the auth token for a remoteDaemonAddr connection from the
// Vault credential resolver (accepting SecretToken or Password), falling back to APEX_REMOTE_TOKEN
// only when no CredentialID is configured.
func (m *Manager) resolveDaemonAuthToken(spec WorkspaceSpec) (string, error) {
	host, _, err := net.SplitHostPort(spec.Config.RemoteDaemonAddr)
	if err != nil {
		return "", fmt.Errorf("envexec: invalid remoteDaemonAddr %q: %w", spec.Config.RemoteDaemonAddr, err)
	}
	if spec.Config.CredentialID == "" {
		if tok := strings.TrimSpace(os.Getenv(remoteproto.TokenEnvVar)); tok != "" {
			return tok, nil
		}
		if !isLoopbackHost(host) {
			return "", errors.New("envexec: non-loopback remoteDaemonAddr requires credentialId (daemon auth token)")
		}
		return "", nil
	}
	if m.creds == nil {
		return "", errors.New("envexec: credentialId configured for remoteDaemonAddr but credential resolver is unavailable")
	}
	cred, err := m.creds.ResolveEnvCredential(spec.Config.CredentialID, spec.WorkspaceID, host, "envexec:daemon")
	if err != nil {
		return "", fmt.Errorf("envexec: resolve daemon credential: %w", err)
	}
	if cred.SecretToken != "" {
		return cred.SecretToken, nil
	}
	if cred.Password != "" {
		return cred.Password, nil
	}
	return "", errors.New("envexec: daemon credential has empty secret/password token")
}

// openHelperClient opens a HelperClient when configured via RemoteDaemonAddr, required via
// HelperMode=="required", or cached as installed under HelperMode=="auto".
// Returns (client, true, nil) when a helper is used, (nil, true, err) on fail-closed error,
// or (nil, false, nil) when the caller should fall back to raw SSH/WSL transport.
func (m *Manager) openHelperClient(ctx context.Context, spec WorkspaceSpec) (*HelperClient, bool, error) {
	if spec.Config.RemoteDaemonAddr != "" {
		caPath := spec.Config.RemoteTLSCACert
		if caPath != "" && !strings.HasPrefix(caPath, "~/") && !filepath.IsAbs(caPath) && spec.RepoRoot != "" {
			caPath = filepath.Join(spec.RepoRoot, filepath.Clean(caPath))
		}
		token, err := m.resolveDaemonAuthToken(spec)
		if err != nil {
			return nil, true, err
		}
		client, err := DialHelperDaemon(ctx, spec.Config.RemoteDaemonAddr, caPath, token)
		if err != nil {
			return nil, true, err
		}
		return client, true, nil
	}

	target := normalizedTarget(spec.Config.Target)
	if target == config.EnvLocal {
		return nil, false, nil
	}

	mode := effectiveHelperMode(spec.Config)
	if mode == config.HelperModeOff {
		return nil, false, nil
	}
	// NEVER honor an untrusted repo's helperPath on local targets (handled above).
	if mode == config.HelperModeRequired {
		client, err := m.DialHelperStdio(ctx, spec, spec.Config.HelperPath)
		if err != nil {
			return nil, true, err
		}
		return client, true, nil
	}
	// HelperModeAuto: route through helper when already known installed on this workspace.
	if info, ok := m.getCachedHelper(workspaceKey(spec)); ok && info.Installed {
		hp := spec.Config.HelperPath
		if hp == "" && info.Path != "" {
			hp = info.Path
		}
		client, err := m.DialHelperStdio(ctx, spec, hp)
		if err == nil {
			return client, true, nil
		}
	}
	return nil, false, nil
}

// HelperExec executes a single command through the remote helper daemon (when RemoteDaemonAddr is set)
// or through an authenticated ephemeral helper stdio session (when installed).
func (m *Manager) HelperExec(ctx context.Context, spec WorkspaceSpec, req ExecRequest) (ExecResult, error) {
	if _, err := ValidateSpec(spec); err != nil {
		return ExecResult{ExitCode: -1}, err
	}
	var client *HelperClient
	var used bool
	var err error
	client, used, err = m.openHelperClient(ctx, spec)
	if !used {
		// NEVER honor an untrusted repo's helperPath on local workspaces; always use the
		// SHA-256-verified bundled helper.
		helperPath := spec.Config.HelperPath
		if normalizedTarget(spec.Config.Target) == config.EnvLocal {
			helperPath = ""
		}
		client, err = m.DialHelperStdio(ctx, spec, helperPath)
	}
	if err != nil {
		return ExecResult{ExitCode: -1}, err
	}
	defer client.Close()
	return client.Exec(ctx, req)
}
