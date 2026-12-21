package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"apex/internal/config"
	"apex/internal/remoteproto"
	"apex/internal/sandbox"
)

// Version is the helper binary version, overridable via -ldflags "-X main.Version=...".
var Version = "0.1.0"

// VersionInfo is emitted by `apex-remote version --json`.
type VersionInfo struct {
	Version         string               `json:"version"`
	ProtocolVersion int                  `json:"protocolVersion"`
	OS              string               `json:"os"`
	Arch            string               `json:"arch"`
	SHA256          string               `json:"sha256"`
	SandboxCaps     sandbox.Capabilities `json:"sandboxCaps"`
}

type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func main() {
	if len(os.Args) < 2 {
		printUsage(os.Stderr)
		os.Exit(2)
	}

	cmd := os.Args[1]
	args := os.Args[2:]
	var err error
	code := 1

	switch cmd {
	case "version":
		err = cmdVersion(args, os.Stdout)
	case "run":
		code, err = cmdRun(args)
	case "stdio":
		err = cmdStdio(args, os.Stdin, os.Stdout)
	case "daemon":
		err = cmdDaemon(args)
	case "-h", "--help", "help":
		printUsage(os.Stdout)
		return
	default:
		fmt.Fprintf(os.Stderr, "apex-remote: unknown subcommand %q\n", cmd)
		printUsage(os.Stderr)
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "apex-remote: %v\n", err)
		os.Exit(code)
	}
	if code != 0 && cmd == "run" {
		os.Exit(code)
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  apex-remote version [--json]")
	fmt.Fprintln(w, "  apex-remote run --root <dir> [sandbox flags] -- <cmd> [args...]")
	fmt.Fprintln(w, "  apex-remote stdio --root <dir> [sandbox flags] [--require-auth]")
	fmt.Fprintln(w, "  apex-remote daemon --listen <host:port> --root <dir> [tls/token/sandbox flags]")
}

func cmdVersion(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	digest, err := executableSHA256()
	if err != nil {
		return err
	}
	info := VersionInfo{
		Version:         Version,
		ProtocolVersion: remoteproto.ProtocolVersion,
		OS:              runtime.GOOS,
		Arch:            runtime.GOARCH,
		SHA256:          digest,
		SandboxCaps:     sandbox.DetectCapabilities(),
	}
	if *jsonOut {
		enc := json.NewEncoder(out)
		return enc.Encode(info)
	}
	fmt.Fprintf(out, "apex-remote %s (proto %d, %s/%s, sandbox=%s)\n",
		info.Version, info.ProtocolVersion, info.OS, info.Arch, info.SandboxCaps.Backend)
	return nil
}

func executableSHA256() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve executable path: %w", err)
	}
	f, err := os.Open(exe)
	if err != nil {
		return "", fmt.Errorf("open executable: %w", err)
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash executable: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func buildPolicyFlags(fs *flag.FlagSet) (*string, *string, *string, *bool, *stringSliceFlag, *stringSliceFlag, *stringSliceFlag, *stringSliceFlag, *bool) {
	root := fs.String("root", "", "canonical workspace root directory")
	mode := fs.String("sandbox", config.SandboxWorkspace, "sandbox mode: off|workspace|strict")
	network := fs.String("network", "", "network policy: allow|loopback|deny")
	allowFallback := fs.Bool("allow-fallback", false, "allow fallback when OS sandbox tool is unavailable")
	var roPaths, rwPaths, denyPaths, envAllow stringSliceFlag
	fs.Var(&roPaths, "ro-path", "extra read-only path (repeatable)")
	fs.Var(&rwPaths, "rw-path", "extra writable path (repeatable)")
	fs.Var(&denyPaths, "deny-path", "extra denied path (repeatable)")
	fs.Var(&envAllow, "env-allow", "allowlisted environment variable name (repeatable)")
	noScrubEnv := fs.Bool("no-scrub-env", false, "disable environment variable scrubbing")
	return root, mode, network, allowFallback, &roPaths, &rwPaths, &denyPaths, &envAllow, noScrubEnv
}

func finalizePolicy(rootRaw, mode, network string, allowFallback bool, roPaths, rwPaths, denyPaths, envAllow []string, noScrubEnv bool) (string, sandbox.Policy, error) {
	root, err := canonicalizeRoot(rootRaw)
	if err != nil {
		return "", sandbox.Policy{}, err
	}
	if !config.ValidSandboxMode(mode) {
		return "", sandbox.Policy{}, fmt.Errorf("invalid --sandbox mode %q", mode)
	}
	if !config.ValidSandboxNetwork(network) {
		return "", sandbox.Policy{}, fmt.Errorf("invalid --network policy %q", network)
	}
	p := sandbox.Policy{
		WorkspaceRoot: root,
		Mode:          mode,
		Network:       network,
		ReadOnlyPaths: roPaths,
		WritablePaths: rwPaths,
		DenyPaths:     denyPaths,
		EnvAllowlist:  envAllow,
		ScrubEnv:      !noScrubEnv,
		AllowFallback: allowFallback,
	}
	if err := sandbox.ValidatePolicy(p); err != nil {
		return "", sandbox.Policy{}, err
	}
	return root, p, nil
}

func cmdRun(args []string) (int, error) {
	// Capture and immediately clear RPC token from own environment so children never inherit it.
	_ = os.Unsetenv(remoteproto.TokenEnvVar)

	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	root, mode, network, allowFallback, roPaths, rwPaths, denyPaths, envAllow, noScrubEnv := buildPolicyFlags(fs)
	var passEnv stringSliceFlag
	fs.Var(&passEnv, "pass-env", "pass named env var value from helper env into sandboxed child (repeatable; secret-safe)")
	if err := fs.Parse(args); err != nil {
		return 2, err
	}
	cmdArgs := fs.Args()
	if len(cmdArgs) == 0 {
		return 2, errors.New("missing command after --")
	}
	if err := validateCommandName(cmdArgs[0]); err != nil {
		return 2, err
	}

	canonRoot, policy, err := finalizePolicy(*root, *mode, *network, *allowFallback, *roPaths, *rwPaths, *denyPaths, *envAllow, *noScrubEnv)
	if err != nil {
		return 2, err
	}
	extraEnv, err := collectPassEnv(passEnv)
	if err != nil {
		return 2, err
	}
	policy.ExtraEnv = extraEnv
	if policy.Mode == config.SandboxWorkspace || policy.Mode == config.SandboxStrict {
		policy.SystemReadOnlyPaths = append(policy.SystemReadOnlyPaths, userLocalBinPaths()...)
	}

	prep, err := sandbox.PrepareFor(runtime.GOOS, exec.LookPath, scrubTokenEnv(os.Environ()), policy, cmdArgs[0], cmdArgs[1:])
	if err != nil {
		return 1, err
	}
	if prep.Cleanup != nil {
		defer prep.Cleanup()
	}

	child := exec.Command(prep.Command, prep.Args...)
	child.Dir = canonRoot
	if policy.Mode == "" || policy.Mode == config.SandboxOff {
		child.Env = mergeEnv(scrubTokenEnv(prep.Env), extraEnv)
	} else {
		child.Env = prep.Env
	}
	child.Stdin = os.Stdin
	child.Stdout = os.Stdout
	child.Stderr = os.Stderr
	setProcessGroup(child)

	if err := child.Start(); err != nil {
		return 1, err
	}
	jobCleanup, _ := attachJobObject(child.Process.Pid)
	if jobCleanup != nil {
		defer jobCleanup()
	}

	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- child.Wait()
	}()

	var waitErr error
loop:
	for {
		select {
		case sig := <-sigCh:
			_ = signalProcessGroup(child, sig)
		case waitErr = <-waitDone:
			break loop
		}
	}

	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			return exitErr.ExitCode(), nil
		}
		return 1, waitErr
	}
	return 0, nil
}

func userLocalBinPaths() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || hasControlChars(home) {
		return nil
	}
	localBin := filepath.Join(home, ".local", "bin")
	info, err := os.Stat(localBin)
	if err != nil || !info.IsDir() {
		return nil
	}
	canon, err := filepath.EvalSymlinks(localBin)
	if err != nil || hasControlChars(canon) {
		return nil
	}
	canon = filepath.Clean(canon)
	if isFSRootPath(canon) || config.IsSensitiveHostPath(canon) {
		return nil
	}
	out := []string{canon}
	if !sameOSPath(canon, localBin) {
		out = append(out, filepath.Clean(localBin))
	}
	return out
}

func collectPassEnv(keys []string) ([]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	var raw []string
	for _, key := range keys {
		if !validEnvKey(key) {
			return nil, fmt.Errorf("invalid --pass-env key %q", key)
		}
		if _, blocked := blockedRequestEnvKeys[strings.ToUpper(key)]; blocked {
			return nil, fmt.Errorf("--pass-env key %q is blocked", key)
		}
		if val, ok := os.LookupEnv(key); ok {
			raw = append(raw, key+"="+val)
		}
	}
	return filterRequestEnv(raw)
}

func cmdStdio(args []string, in io.Reader, out io.WriteCloser) error {
	expectedToken := os.Getenv(remoteproto.TokenEnvVar)
	_ = os.Unsetenv(remoteproto.TokenEnvVar)

	fs := flag.NewFlagSet("stdio", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	root, mode, network, allowFallback, roPaths, rwPaths, denyPaths, envAllow, noScrubEnv := buildPolicyFlags(fs)
	requireAuth := fs.Bool("require-auth", false, "require remote/hello authentication before any other RPC")
	if err := fs.Parse(args); err != nil {
		return err
	}

	canonRoot, policy, err := finalizePolicy(*root, *mode, *network, *allowFallback, *roPaths, *rwPaths, *denyPaths, *envAllow, *noScrubEnv)
	if err != nil {
		return err
	}

	srv := newServer(ServerConfig{
		Root:          canonRoot,
		Policy:        policy,
		ExpectedToken: expectedToken,
		RequireAuth:   *requireAuth,
	})
	defer srv.cleanup()

	conn := srv.attach(in, out)

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	select {
	case <-conn.Done():
	case <-sigCh:
		_ = conn.Close()
	}
	return nil
}

func cmdDaemon(args []string) error {
	envToken := os.Getenv(remoteproto.TokenEnvVar)
	_ = os.Unsetenv(remoteproto.TokenEnvVar)

	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	listen := fs.String("listen", "", "listen host:port")
	tlsCert := fs.String("tls-cert", "", "path to TLS server certificate (PEM)")
	tlsKey := fs.String("tls-key", "", "path to TLS server private key (PEM)")
	tlsClientCA := fs.String("tls-client-ca", "", "optional client CA bundle to require mTLS (PEM)")
	tokenFile := fs.String("token-file", "", "path to file containing auth token (mode 0600)")
	root, mode, network, allowFallback, roPaths, rwPaths, denyPaths, envAllow, noScrubEnv := buildPolicyFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *listen == "" {
		return errors.New("--listen is required")
	}

	token := envToken
	if *tokenFile != "" {
		if envToken != "" {
			return fmt.Errorf("specify either --token-file or %s, not both", remoteproto.TokenEnvVar)
		}
		fileToken, err := readTokenFile(*tokenFile)
		if err != nil {
			return err
		}
		token = fileToken
	}

	canonRoot, policy, err := finalizePolicy(*root, *mode, *network, *allowFallback, *roPaths, *rwPaths, *denyPaths, *envAllow, *noScrubEnv)
	if err != nil {
		return err
	}

	ln, err := listenDaemon(*listen, *tlsCert, *tlsKey, *tlsClientCA, token)
	if err != nil {
		return err
	}
	defer ln.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fmt.Fprintf(os.Stderr, "apex-remote daemon listening on %s (root=%s, sandbox=%s)\n",
		ln.Addr().String(), canonRoot, policy.Mode)

	return serveDaemonListener(ctx, ln, ServerConfig{
		Root:          canonRoot,
		Policy:        policy,
		ExpectedToken: token,
		RequireAuth:   token != "",
	})
}
