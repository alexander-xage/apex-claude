package main

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"apex/internal/config"
	"apex/internal/remoteproto"
	"apex/internal/sandbox"
)

const (
	minDaemonTokenLen = 32
	maxTokenFileBytes = 4096
	maxSymlinkHops    = 40
)

var blockedRequestEnvKeys = map[string]struct{}{
	"APEX_REMOTE_TOKEN":     {},
	"LD_PRELOAD":            {},
	"LD_LIBRARY_PATH":       {},
	"DYLD_INSERT_LIBRARIES": {},
	"DYLD_LIBRARY_PATH":     {},
	"DYLD_FRAMEWORK_PATH":   {},
	"WSLENV":                {},
	"BASH_ENV":              {},
	"ENV":                   {},
	"PROMPT_COMMAND":        {},
	"SSH_AUTH_SOCK":         {},
	"SSH_AGENT_PID":         {},
	"SSH_ASKPASS":           {},
	"SSH_ASKPASS_REQUIRE":   {},
	"GIT_ASKPASS":           {},
	"GIT_SSH_COMMAND":       {},
	"GIT_EXEC_PATH":         {},
	"GIT_TEMPLATE_DIR":      {},
}

func hasControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func isFSRootPath(p string) bool {
	clean := filepath.Clean(p)
	vol := filepath.VolumeName(clean)
	rest := strings.TrimPrefix(clean, vol)
	return rest == string(filepath.Separator) || rest == ""
}

func canonicalizeRoot(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("workspace root is required")
	}
	if hasControlChars(raw) {
		return "", errors.New("workspace root contains control characters")
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("resolve workspace root: %w", err)
	}
	canon, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("canonicalize workspace root: %w", err)
	}
	canon = filepath.Clean(canon)
	info, err := os.Stat(canon)
	if err != nil {
		return "", fmt.Errorf("stat workspace root: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("workspace root %q is not a directory", canon)
	}
	if isFSRootPath(canon) {
		return "", fmt.Errorf("workspace root cannot be filesystem root %q", canon)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if homeCanon, err := filepath.EvalSymlinks(home); err == nil {
			homeCanon = filepath.Clean(homeCanon)
			if sameOSPath(canon, homeCanon) {
				return "", fmt.Errorf("workspace root cannot be bare home directory %q", canon)
			}
		}
		if sameOSPath(canon, filepath.Clean(home)) {
			return "", fmt.Errorf("workspace root cannot be bare home directory %q", canon)
		}
	}
	if config.IsSensitiveHostPath(canon) {
		return "", fmt.Errorf("workspace root %q is a sensitive host path", canon)
	}
	return canon, nil
}

// confinePath resolves reqPath strictly inside canonical root, rejecting control characters,
// directory traversal, prefix confusion, and symlinks (including dangling symlinks) that
// escape root.
func confinePath(root, reqPath string) (string, error) {
	if reqPath == "" {
		return root, nil
	}
	if hasControlChars(reqPath) {
		return "", remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "path contains control characters")
	}

	var candidate string
	if filepath.IsAbs(reqPath) {
		candidate = filepath.Clean(reqPath)
	} else {
		if vol := filepath.VolumeName(reqPath); vol != "" {
			return "", remoteproto.NewRPCError(remoteproto.CodeForbidden, "path escapes workspace root")
		}
		candidate = filepath.Clean(filepath.Join(root, reqPath))
	}

	// Evaluate symlinks along existing components (and dangling final symlink targets).
	resolved, err := resolvePathCheckingSymlinks(candidate, 0)
	if err != nil {
		return "", remoteproto.NewRPCError(remoteproto.CodeForbidden, fmt.Sprintf("invalid path: %v", err))
	}
	if !isWithinOSPath(root, resolved) {
		return "", remoteproto.NewRPCError(remoteproto.CodeForbidden, "path escapes workspace root")
	}
	return resolved, nil
}

func resolvePathCheckingSymlinks(p string, depth int) (string, error) {
	if depth > maxSymlinkHops {
		return "", errors.New("too many symlink hops")
	}
	clean := filepath.Clean(p)
	// Fast path if the full path exists and has no dangling symlinks.
	if eval, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(eval), nil
	}

	// Walk up to find the deepest existing ancestor or symlink.
	var tail []string
	cur := clean
	for {
		info, err := os.Lstat(cur)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				target, rErr := os.Readlink(cur)
				if rErr != nil {
					return "", rErr
				}
				if !filepath.IsAbs(target) {
					target = filepath.Join(filepath.Dir(cur), target)
				}
				for i := len(tail) - 1; i >= 0; i-- {
					target = filepath.Join(target, tail[i])
				}
				return resolvePathCheckingSymlinks(target, depth+1)
			}
			canon, eErr := filepath.EvalSymlinks(cur)
			if eErr != nil {
				return "", eErr
			}
			res := filepath.Clean(canon)
			for i := len(tail) - 1; i >= 0; i-- {
				res = filepath.Join(res, tail[i])
			}
			return filepath.Clean(res), nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func sameOSPath(a, b string) bool {
	ac := filepath.Clean(a)
	bc := filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ac, bc)
	}
	return ac == bc
}

func isWithinOSPath(root, target string) bool {
	r := filepath.Clean(root)
	t := filepath.Clean(target)
	if sameOSPath(r, t) {
		return true
	}
	sep := string(filepath.Separator)
	prefix := r
	if !strings.HasSuffix(prefix, sep) {
		prefix += sep
	}
	if runtime.GOOS == "windows" {
		return strings.HasPrefix(strings.ToLower(t), strings.ToLower(prefix))
	}
	return strings.HasPrefix(t, prefix)
}

func sandboxModeRank(mode string) (int, bool) {
	switch mode {
	case "", config.SandboxOff:
		return 0, true
	case config.SandboxWorkspace:
		return 1, true
	case config.SandboxStrict:
		return 2, true
	default:
		return -1, false
	}
}

func sandboxNetworkRank(network string) (int, bool) {
	switch network {
	case config.NetworkAllow:
		return 0, true
	case config.NetworkLoopback:
		return 1, true
	case config.NetworkDeny:
		return 2, true
	default:
		return -1, false
	}
}

func effectiveServerNetwork(mode, network string) string {
	if network != "" {
		return network
	}
	if mode == config.SandboxStrict {
		return config.NetworkDeny
	}
	return config.NetworkAllow
}

// tightenSandboxPolicy merges a client SandboxConfig onto the server baseline policy.
// A client may tighten the policy (e.g. workspace -> strict, allow -> deny, add deny paths)
// but may NEVER weaken the server policy or add writable/readable paths outside root.
func tightenSandboxPolicy(root string, server sandbox.Policy, req *config.SandboxConfig) (sandbox.Policy, error) {
	out := server
	out.WorkspaceRoot = root
	out.ReadOnlyPaths = append([]string(nil), server.ReadOnlyPaths...)
	out.WritablePaths = append([]string(nil), server.WritablePaths...)
	out.DenyPaths = append([]string(nil), server.DenyPaths...)
	out.EnvAllowlist = append([]string(nil), server.EnvAllowlist...)

	sModeRank, ok := sandboxModeRank(server.Mode)
	if !ok {
		return sandbox.Policy{}, remoteproto.NewRPCError(remoteproto.CodeSandboxFailed, "invalid server sandbox mode")
	}
	sNet := effectiveServerNetwork(server.Mode, server.Network)
	sNetRank, ok := sandboxNetworkRank(sNet)
	if !ok {
		return sandbox.Policy{}, remoteproto.NewRPCError(remoteproto.CodeSandboxFailed, "invalid server sandbox network policy")
	}
	out.Network = sNet

	if req == nil {
		return out, nil
	}

	if req.Mode != "" {
		if !config.ValidSandboxMode(req.Mode) {
			return sandbox.Policy{}, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, fmt.Sprintf("invalid sandbox mode %q", req.Mode))
		}
		rModeRank, _ := sandboxModeRank(req.Mode)
		if rModeRank < sModeRank {
			return sandbox.Policy{}, remoteproto.NewRPCError(remoteproto.CodeForbidden, fmt.Sprintf("cannot weaken sandbox mode from %q to %q", server.Mode, req.Mode))
		}
		out.Mode = req.Mode
	}

	if req.Network != "" {
		if !config.ValidSandboxNetwork(req.Network) {
			return sandbox.Policy{}, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, fmt.Sprintf("invalid sandbox network %q", req.Network))
		}
		rNetRank, _ := sandboxNetworkRank(req.Network)
		if rNetRank < sNetRank {
			return sandbox.Policy{}, remoteproto.NewRPCError(remoteproto.CodeForbidden, fmt.Sprintf("cannot weaken sandbox network from %q to %q", sNet, req.Network))
		}
		out.Network = req.Network
	} else if out.Mode == config.SandboxStrict && server.Network == "" {
		out.Network = config.NetworkDeny
	}

	if req.ScrubEnv != nil {
		if server.ScrubEnv && !*req.ScrubEnv {
			return sandbox.Policy{}, remoteproto.NewRPCError(remoteproto.CodeForbidden, "cannot disable env scrubbing")
		}
		out.ScrubEnv = *req.ScrubEnv
	}

	if !server.AllowFallback && req.AllowFallback {
		return sandbox.Policy{}, remoteproto.NewRPCError(remoteproto.CodeForbidden, "cannot enable sandbox fallback")
	}

	for _, wp := range req.WritablePaths {
		if wp == "" || hasControlChars(wp) || strings.HasPrefix(wp, "-") {
			return sandbox.Policy{}, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "invalid writablePath")
		}
		confined, err := confinePath(root, wp)
		if err != nil {
			return sandbox.Policy{}, err
		}
		if config.IsSensitiveHostPath(confined) {
			return sandbox.Policy{}, remoteproto.NewRPCError(remoteproto.CodeForbidden, "writablePath targets a sensitive host path")
		}
		out.WritablePaths = append(out.WritablePaths, confined)
	}

	for _, rp := range req.ReadOnlyPaths {
		if rp == "" || hasControlChars(rp) || strings.HasPrefix(rp, "-") {
			return sandbox.Policy{}, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "invalid readOnlyPath")
		}
		confined, err := confinePath(root, rp)
		if err != nil {
			return sandbox.Policy{}, err
		}
		out.ReadOnlyPaths = append(out.ReadOnlyPaths, confined)
	}

	for _, dp := range req.DenyPaths {
		if dp == "" || hasControlChars(dp) || strings.HasPrefix(dp, "-") {
			return sandbox.Policy{}, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "invalid denyPath")
		}
		if strings.Trim(strings.ReplaceAll(dp, `\`, "/"), "/") == "" {
			return sandbox.Policy{}, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "denyPath cannot be filesystem root")
		}
		if !filepath.IsAbs(dp) {
			dp = filepath.Clean(filepath.Join(root, dp))
		} else {
			dp = filepath.Clean(dp)
		}
		if isFSRootPath(dp) {
			return sandbox.Policy{}, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "denyPath cannot be filesystem root")
		}
		out.DenyPaths = append(out.DenyPaths, dp)
	}

	return out, nil
}

func validateCommandName(cmd string) error {
	if strings.TrimSpace(cmd) == "" {
		return remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "command is required")
	}
	if hasControlChars(cmd) {
		return remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "command contains control characters")
	}
	if strings.HasPrefix(cmd, "-") {
		return remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "command must not start with '-'")
	}
	return nil
}

func validEnvKey(k string) bool {
	if k == "" {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		isLetter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func filterRequestEnv(entries []string) ([]string, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if strings.IndexByte(entry, 0) >= 0 {
			return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "env entry contains NUL byte")
		}
		idx := strings.IndexByte(entry, '=')
		if idx <= 0 {
			return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, "env entry must be KEY=VAL")
		}
		key := entry[:idx]
		if !validEnvKey(key) {
			return nil, remoteproto.NewRPCError(remoteproto.CodeInvalidParams, fmt.Sprintf("invalid env key %q", key))
		}
		if _, blocked := blockedRequestEnvKeys[strings.ToUpper(key)]; blocked {
			continue
		}
		out = append(out, entry)
	}
	return out, nil
}

func scrubTokenEnv(env []string) []string {
	out := make([]string, 0, len(env))
	tokenPrefix := strings.ToUpper(remoteproto.TokenEnvVar) + "="
	for _, entry := range env {
		idx := strings.IndexByte(entry, '=')
		if idx <= 0 {
			continue
		}
		upperKey := strings.ToUpper(entry[:idx])
		if strings.HasPrefix(strings.ToUpper(entry), tokenPrefix) {
			continue
		}
		if _, blocked := blockedRequestEnvKeys[upperKey]; blocked {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func overrideBwrapChdir(prep sandbox.PreparedCommand, cwd string) []string {
	if prep.Backend != sandbox.BackendBubblewrap || cwd == "" || sameOSPath(cwd, prep.Dir) {
		return prep.Args
	}
	args := append([]string(nil), prep.Args...)
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "--" {
			break
		}
		if args[i] == "--chdir" {
			args[i+1] = cwd
			break
		}
	}
	return args
}

func mergeEnv(base, overrides []string) []string {
	if len(overrides) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(overrides))
	indexByKey := make(map[string]int, len(base))
	keyNorm := func(k string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(k)
		}
		return k
	}
	for _, entry := range base {
		idx := strings.IndexByte(entry, '=')
		if idx <= 0 {
			continue
		}
		indexByKey[keyNorm(entry[:idx])] = len(out)
		out = append(out, entry)
	}
	for _, entry := range overrides {
		idx := strings.IndexByte(entry, '=')
		if idx <= 0 {
			continue
		}
		k := keyNorm(entry[:idx])
		if pos, ok := indexByKey[k]; ok {
			out[pos] = entry
		} else {
			indexByKey[k] = len(out)
			out = append(out, entry)
		}
	}
	return out
}

func isLoopbackHost(host string) bool {
	h := strings.TrimSpace(host)
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func readTokenFile(path string) (string, error) {
	if path == "" || hasControlChars(path) {
		return "", errors.New("invalid token file path")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open token file: %w", err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("stat token file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("token file must be a regular file")
	}
	if err := isTokenFileModeSafe(info); err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxTokenFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("read token file: %w", err)
	}
	if len(data) > maxTokenFileBytes {
		return "", errors.New("token file exceeds maximum allowed size")
	}
	token := strings.TrimSpace(string(data))
	if token == "" {
		return "", errors.New("token file is empty")
	}
	if hasControlChars(token) {
		return "", errors.New("token file contains control characters")
	}
	return token, nil
}

func loadTLSConfig(certFile, keyFile, clientCAFile string) (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("load TLS keypair: %w", err)
	}
	cfg := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
	}
	if clientCAFile != "" {
		caPEM, err := os.ReadFile(clientCAFile)
		if err != nil {
			return nil, fmt.Errorf("read TLS client CA: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, errors.New("no valid certificates found in --tls-client-ca")
		}
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
		cfg.ClientCAs = pool
	}
	return cfg, nil
}
