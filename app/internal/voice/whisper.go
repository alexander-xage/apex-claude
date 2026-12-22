package voice

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// WhisperReleaseTag is the pinned MIT-licensed ggml-org/whisper.cpp release tag.
	WhisperReleaseTag = "b5907"
	// DefaultEngineBaseURL is the official GitHub Releases download prefix for whisper.cpp.
	DefaultEngineBaseURL = "https://github.com/ggml-org/whisper.cpp/releases/download/" + WhisperReleaseTag + "/"

	// EngineKind constants reported in Status.EngineKind.
	EngineKindServer    = "whisper-server"
	EngineKindCLI       = "whisper-cli"
	EngineKindCustomURL = "custom-url"

	maxExtractedFileBytes  = 256 << 20 // 256 MiB per archive member
	maxExtractedTotalBytes = 512 << 20 // 512 MiB total per archive
	maxResponseBodyBytes   = 4 << 20   // 4 MiB JSON/text transcription response
	defaultIdleTimeout     = 10 * time.Minute
	serverStartupTimeout   = 30 * time.Second
)

// ValidateLocalServerURL verifies that raw is an http(s) loopback-only URL
// (127.0.0.1, localhost, or [::1]). Cloud or remote LAN URLs are strictly rejected.
func ValidateLocalServerURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("voice: empty server URL")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("voice: invalid server URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("voice: customServerUrl scheme %q is not allowed (expected http or https on loopback)", u.Scheme)
	}
	if u.User != nil {
		return nil, errors.New("voice: customServerUrl must not contain userinfo")
	}
	if u.Host == "" {
		return nil, errors.New("voice: customServerUrl missing host")
	}
	if portStr := u.Port(); portStr != "" {
		p, pErr := strconv.Atoi(portStr)
		if pErr != nil || p < 1 || p > 65535 {
			return nil, fmt.Errorf("voice: customServerUrl has invalid port %q", portStr)
		}
	}
	host := u.Hostname()
	if host == "" || strings.Contains(host, "%") {
		return nil, fmt.Errorf("voice: customServerUrl host %q is not a valid loopback address", host)
	}
	if strings.EqualFold(host, "localhost") {
		return u, nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("voice: customServerUrl host %q is forbidden; only local loopback (127.0.0.1, localhost, or [::1]) is permitted", host)
	}
	return u, nil
}

// newLoopbackHTTPClient returns an HTTP client whose dialer only permits loopback IPs
// and refuses all HTTP redirects so audio can never leave the local machine.
func newLoopbackHTTPClient() *http.Client {
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		Proxy: nil, // Never route loopback audio through an HTTP proxy.
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("voice: invalid target address %q: %w", addr, err)
			}
			if ip := net.ParseIP(host); ip != nil {
				if !ip.IsLoopback() {
					return nil, fmt.Errorf("voice: refusing non-loopback connection to %s", host)
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			}
			if !strings.EqualFold(host, "localhost") {
				return nil, fmt.Errorf("voice: refusing non-loopback hostname %q", host)
			}
			addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			for _, a := range addrs {
				if a.IP != nil && a.IP.IsLoopback() {
					return dialer.DialContext(ctx, network, net.JoinHostPort(a.IP.String(), port))
				}
			}
			return nil, fmt.Errorf("voice: localhost did not resolve to a loopback IP")
		},
		MaxIdleConns:    4,
		IdleConnTimeout: 60 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("voice: redirects are disabled for local transcription servers")
		},
	}
}

type engineAsset struct {
	Filename string
	Format   string // "zip" | "tar.gz"
}

func engineAssetFor(goos, goarch string) (engineAsset, error) {
	switch goos {
	case "windows":
		switch goarch {
		case "amd64":
			return engineAsset{Filename: "whisper-bin-x64.zip", Format: "zip"}, nil
		case "arm64":
			return engineAsset{Filename: "whisper-bin-win-cpu-arm64.zip", Format: "zip"}, nil
		}
	case "linux":
		switch goarch {
		case "amd64":
			return engineAsset{Filename: "whisper-bin-ubuntu-x64.tar.gz", Format: "tar.gz"}, nil
		case "arm64":
			return engineAsset{Filename: "whisper-bin-ubuntu-arm64.tar.gz", Format: "tar.gz"}, nil
		}
	case "darwin":
		return engineAsset{}, errors.New("voice: prebuilt whisper.cpp archives are not published for macOS; install with 'brew install whisper-cpp' or configure Custom Binary Path in Voice settings")
	}
	return engineAsset{}, fmt.Errorf("voice: no prebuilt whisper.cpp binary asset for %s/%s; install whisper-cpp locally or set Custom Binary Path", goos, goarch)
}

func platformHintFor(goos string, installed bool) string {
	if installed {
		return ""
	}
	if goos == "darwin" {
		return "Install whisper.cpp locally with Homebrew: brew install whisper-cpp (or set Custom Binary Path)."
	}
	return ""
}

// discoveredEngine holds the resolved local transcription backend.
type discoveredEngine struct {
	Installed bool
	Binary    string
	Kind      string
}

func discoverEngine(cfg Config, binDir, goos string, lookPath func(string) (string, error)) discoveredEngine {
	if strings.TrimSpace(cfg.CustomServerURL) != "" {
		if _, err := ValidateLocalServerURL(cfg.CustomServerURL); err == nil {
			return discoveredEngine{
				Installed: true,
				Binary:    strings.TrimSpace(cfg.CustomServerURL),
				Kind:      EngineKindCustomURL,
			}
		}
	}

	if custom := strings.TrimSpace(cfg.CustomBinaryPath); custom != "" {
		if isRegularFile(custom) {
			return discoveredEngine{
				Installed: true,
				Binary:    custom,
				Kind:      inferBinaryKind(custom),
			}
		}
		return discoveredEngine{}
	}

	serverNames := []string{"whisper-server"}
	cliNames := []string{"whisper-cli"}
	if goos == "windows" {
		serverNames = []string{"whisper-server.exe", "whisper-server"}
		cliNames = []string{"whisper-cli.exe", "whisper-cli"}
	}

	// 1. Managed bin directory (<stateDir>/voice/bin/), preferring whisper-server over whisper-cli.
	if binDir != "" {
		if p := findBinaryInTree(binDir, serverNames); p != "" {
			return discoveredEngine{Installed: true, Binary: p, Kind: EngineKindServer}
		}
		if p := findBinaryInTree(binDir, cliNames); p != "" {
			return discoveredEngine{Installed: true, Binary: p, Kind: EngineKindCLI}
		}
	}

	// 2. macOS Homebrew standard locations + PATH.
	extraDirs := []string{}
	if goos == "darwin" {
		extraDirs = append(extraDirs, "/opt/homebrew/bin", "/usr/local/bin")
	}

	if lookPath == nil {
		lookPath = exec.LookPath
	}
	for _, name := range serverNames {
		if p, err := lookPath(name); err == nil && isRegularFile(p) {
			return discoveredEngine{Installed: true, Binary: p, Kind: EngineKindServer}
		}
		for _, d := range extraDirs {
			cand := filepath.Join(d, name)
			if isRegularFile(cand) {
				return discoveredEngine{Installed: true, Binary: cand, Kind: EngineKindServer}
			}
		}
	}
	for _, name := range cliNames {
		if p, err := lookPath(name); err == nil && isRegularFile(p) {
			return discoveredEngine{Installed: true, Binary: p, Kind: EngineKindCLI}
		}
		for _, d := range extraDirs {
			cand := filepath.Join(d, name)
			if isRegularFile(cand) {
				return discoveredEngine{Installed: true, Binary: cand, Kind: EngineKindCLI}
			}
		}
	}

	return discoveredEngine{}
}

func inferBinaryKind(path string) string {
	base := strings.ToLower(filepath.Base(path))
	if strings.Contains(base, "server") {
		return EngineKindServer
	}
	return EngineKindCLI
}

func isRegularFile(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

func findBinaryInTree(root string, names []string) string {
	if !dirExists(root) {
		return ""
	}
	// Check root first, then shallow subdirectories (e.g. Release/, bin/).
	for _, name := range names {
		cand := filepath.Join(root, name)
		if isRegularFile(cand) {
			return cand
		}
	}
	var found string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || found != "" {
			return nil
		}
		if d.IsDir() {
			if p != root && strings.HasPrefix(d.Name(), ".staging-") {
				return filepath.SkipDir
			}
			rel, rErr := filepath.Rel(root, p)
			if rErr == nil && rel != "." && strings.Count(rel, string(filepath.Separator)) >= 3 {
				return filepath.SkipDir
			}
			return nil
		}
		base := d.Name()
		for _, name := range names {
			if strings.EqualFold(base, name) && isRegularFile(p) {
				found = p
				return filepath.SkipAll
			}
		}
		return nil
	})
	return found
}

func dirExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// validateArchiveEntryPath prevents Zip-Slip and Tar-Slip traversal attacks.
func validateArchiveEntryPath(destDir, rawName string) (string, error) {
	if rawName == "" || strings.ContainsRune(rawName, '\x00') {
		return "", fmt.Errorf("voice: invalid archive entry path %q", rawName)
	}
	// Normalize Windows backslashes so Windows-style traversal cannot slip past on Unix.
	normalized := strings.ReplaceAll(rawName, "\\", "/")
	if strings.HasPrefix(normalized, "/") {
		return "", fmt.Errorf("voice: archive entry %q has absolute path", rawName)
	}
	if len(normalized) >= 2 && normalized[1] == ':' {
		return "", fmt.Errorf("voice: archive entry %q has drive prefix", rawName)
	}
	parts := strings.Split(normalized, "/")
	for _, seg := range parts {
		if seg == ".." {
			return "", fmt.Errorf("voice: archive entry %q escapes destination directory", rawName)
		}
	}
	cleanRel := filepath.Clean(filepath.FromSlash(normalized))
	if cleanRel == "." || cleanRel == "" {
		return "", nil
	}
	if filepath.IsAbs(cleanRel) || filepath.VolumeName(cleanRel) != "" || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("voice: archive entry %q escapes destination directory", rawName)
	}
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return "", err
	}
	target := filepath.Join(absDest, cleanRel)
	rel, err := filepath.Rel(absDest, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("voice: archive entry %q resolves outside destination", rawName)
	}
	return target, nil
}

// ExtractZipSafe extracts a zip archive into destDir with strict Zip-Slip, symlink, and size checks.
func ExtractZipSafe(archivePath, destDir string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("voice: open zip archive: %w", err)
	}
	defer zr.Close()

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}

	var totalWritten int64
	for _, f := range zr.File {
		mode := f.Mode()
		if mode&os.ModeSymlink != 0 {
			return fmt.Errorf("voice: archive contains disallowed symlink %q", f.Name)
		}
		target, err := validateArchiveEntryPath(destDir, f.Name)
		if err != nil {
			return err
		}
		if target == "" {
			continue
		}
		if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		perm := os.FileMode(0o644)
		if mode.Perm()&0o111 != 0 || isExecutableName(target) {
			perm = 0o755
		}
		n, copyErr := writeBoundedFile(target, rc, perm, maxExtractedFileBytes, maxExtractedTotalBytes-totalWritten)
		_ = rc.Close()
		if copyErr != nil {
			return fmt.Errorf("voice: extract %q: %w", f.Name, copyErr)
		}
		totalWritten += n
	}
	return nil
}

// ExtractTarGzSafe extracts a .tar.gz archive into destDir with strict Tar-Slip, link, and size checks.
func ExtractTarGzSafe(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("voice: open tar.gz archive: %w", err)
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("voice: read gzip stream: %w", err)
	}
	defer gzr.Close()

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}

	tr := tar.NewReader(gzr)
	var totalWritten int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("voice: read tar entry: %w", err)
		}
		switch hdr.Typeflag {
		case tar.TypeSymlink, tar.TypeLink:
			return fmt.Errorf("voice: archive contains disallowed link %q", hdr.Name)
		case tar.TypeDir:
			target, vErr := validateArchiveEntryPath(destDir, hdr.Name)
			if vErr != nil {
				return vErr
			}
			if target != "" {
				if err := os.MkdirAll(target, 0o755); err != nil {
					return err
				}
			}
		case tar.TypeReg, tar.TypeRegA:
			target, vErr := validateArchiveEntryPath(destDir, hdr.Name)
			if vErr != nil {
				return vErr
			}
			if target == "" {
				continue
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			perm := os.FileMode(0o644)
			if hdr.Mode&0o111 != 0 || isExecutableName(target) {
				perm = 0o755
			}
			n, copyErr := writeBoundedFile(target, tr, perm, maxExtractedFileBytes, maxExtractedTotalBytes-totalWritten)
			if copyErr != nil {
				return fmt.Errorf("voice: extract %q: %w", hdr.Name, copyErr)
			}
			totalWritten += n
		case tar.TypeXHeader, tar.TypeXGlobalHeader, tar.TypeGNULongName, tar.TypeGNULongLink:
			// Metadata headers handled by archive/tar.
		default:
			return fmt.Errorf("voice: archive contains unsupported entry type %q for %q", hdr.Typeflag, hdr.Name)
		}
	}
	return nil
}

func isExecutableName(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	return strings.HasPrefix(base, "whisper-server") ||
		strings.HasPrefix(base, "whisper-cli") ||
		strings.HasSuffix(base, ".exe") ||
		strings.HasSuffix(base, ".dll") ||
		strings.HasSuffix(base, ".so") ||
		strings.HasSuffix(base, ".dylib")
}

func writeBoundedFile(target string, r io.Reader, perm os.FileMode, maxFile, remainingTotal int64) (int64, error) {
	limit := maxFile
	if remainingTotal < limit {
		limit = remainingTotal
	}
	if limit <= 0 {
		return 0, errors.New("archive exceeds maximum extracted size")
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return 0, err
	}
	n, copyErr := io.Copy(out, io.LimitReader(r, limit+1))
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(target)
		return 0, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(target)
		return 0, closeErr
	}
	if n > limit {
		_ = os.Remove(target)
		return 0, errors.New("archive entry exceeds size limit")
	}
	return n, nil
}

// ringBuffer stores the last cap bytes written to it (thread-safe).
type ringBuffer struct {
	mu  sync.Mutex
	buf []byte
	cap int
}

func newRingBuffer(capacity int) *ringBuffer {
	return &ringBuffer{cap: capacity}
}

func (r *ringBuffer) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(p) >= r.cap {
		r.buf = append(r.buf[:0], p[len(p)-r.cap:]...)
		return len(p), nil
	}
	if len(r.buf)+len(p) > r.cap {
		drop := len(r.buf) + len(p) - r.cap
		r.buf = append(r.buf[drop:], p...)
	} else {
		r.buf = append(r.buf, p...)
	}
	return len(p), nil
}

func (r *ringBuffer) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.TrimSpace(string(r.buf))
}

// whisperServer manages the lifecycle of a warm local whisper-server daemon.
type whisperServer struct {
	mu          sync.Mutex
	cmd         *exec.Cmd
	doneCh      chan struct{}
	exitErr     error
	port        int
	binaryPath  string
	modelPath   string
	stderrBuf   *ringBuffer
	idleTimer   *time.Timer
	idleTimeout time.Duration
	onStateChg  func()
	httpClient  *http.Client
}

func newWhisperServer(httpClient *http.Client, idleTimeout time.Duration, onStateChg func()) *whisperServer {
	if idleTimeout <= 0 {
		idleTimeout = defaultIdleTimeout
	}
	return &whisperServer{
		idleTimeout: idleTimeout,
		onStateChg:  onStateChg,
		httpClient:  httpClient,
	}
}

func (s *whisperServer) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.isRunningLocked()
}

func (s *whisperServer) isRunningLocked() bool {
	if s.cmd == nil || s.doneCh == nil {
		return false
	}
	select {
	case <-s.doneCh:
		return false
	default:
		return true
	}
}

func (s *whisperServer) BaseURL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isRunningLocked() || s.port <= 0 {
		return ""
	}
	return fmt.Sprintf("http://127.0.0.1:%d", s.port)
}

func (s *whisperServer) resetIdleTimerLocked() {
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
	if s.idleTimeout <= 0 || !s.isRunningLocked() {
		return
	}
	s.idleTimer = time.AfterFunc(s.idleTimeout, func() {
		s.Stop()
	})
}

func (s *whisperServer) Touch() {
	s.mu.Lock()
	s.resetIdleTimerLocked()
	s.mu.Unlock()
}

// EnsureStarted guarantees a warm whisper-server is running with binaryPath and modelPath.
// Returns the loopback base URL (e.g. "http://127.0.0.1:54321").
func (s *whisperServer) EnsureStarted(ctx context.Context, binaryPath, modelPath string) (string, error) {
	s.mu.Lock()
	if s.isRunningLocked() && s.binaryPath == binaryPath && s.modelPath == modelPath {
		baseURL := fmt.Sprintf("http://127.0.0.1:%d", s.port)
		s.resetIdleTimerLocked()
		s.mu.Unlock()
		return baseURL, nil
	}
	// Stop any mismatched or dead instance before starting fresh.
	oldCmd, oldDone := s.detachLocked()
	s.mu.Unlock()

	stopDetached(oldCmd, oldDone)

	port, err := pickLoopbackPort()
	if err != nil {
		return "", fmt.Errorf("voice: pick local port for whisper-server: %w", err)
	}

	args := []string{
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(port),
		"-m", modelPath,
		"--no-timestamps",
	}
	cmd := exec.Command(binaryPath, args...)
	configureProc(cmd)
	binDir := filepath.Dir(binaryPath)
	cmd.Dir = binDir
	cmd.Env = buildLibraryEnv(binDir)
	stderrBuf := newRingBuffer(4096)
	cmd.Stderr = stderrBuf
	cmd.Stdout = io.Discard

	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("voice: start whisper-server: %w", err)
	}

	doneCh := make(chan struct{})
	s.mu.Lock()
	s.cmd = cmd
	s.doneCh = doneCh
	s.exitErr = nil
	s.port = port
	s.binaryPath = binaryPath
	s.modelPath = modelPath
	s.stderrBuf = stderrBuf
	s.mu.Unlock()

	go func() {
		err := cmd.Wait()
		s.mu.Lock()
		if s.cmd == cmd {
			s.exitErr = err
			if s.idleTimer != nil {
				s.idleTimer.Stop()
				s.idleTimer = nil
			}
		}
		s.mu.Unlock()
		close(doneCh)
		if s.onStateChg != nil {
			s.onStateChg()
		}
	}()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	if err := s.waitForReady(ctx, baseURL, doneCh, stderrBuf); err != nil {
		s.Stop()
		return "", err
	}

	s.mu.Lock()
	if s.cmd != cmd || !s.isRunningLocked() {
		s.mu.Unlock()
		return "", errors.New("voice: whisper-server stopped while starting")
	}
	s.resetIdleTimerLocked()
	s.mu.Unlock()

	if s.onStateChg != nil {
		s.onStateChg()
	}
	return baseURL, nil
}

func (s *whisperServer) waitForReady(ctx context.Context, baseURL string, doneCh <-chan struct{}, stderrBuf *ringBuffer) error {
	waitCtx, cancel := context.WithTimeout(ctx, serverStartupTimeout)
	defer cancel()

	ticker := time.NewTicker(75 * time.Millisecond)
	defer ticker.Stop()

	checkOnce := func() bool {
		reqCtx, reqCancel := context.WithTimeout(waitCtx, 1500*time.Millisecond)
		defer reqCancel()

		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, baseURL+"/health", nil)
		if err != nil {
			return false
		}
		resp, err := s.httpClient.Do(req)
		if err != nil {
			return false
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return true
		}
		// Some whisper-server builds don't expose /health and return 404/405 when already listening.
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
			return true
		}
		return false
	}

	if checkOnce() {
		return nil
	}

	for {
		select {
		case <-doneCh:
			detail := stderrBuf.String()
			if detail != "" {
				return fmt.Errorf("voice: whisper-server exited before becoming ready: %s", detail)
			}
			return errors.New("voice: whisper-server exited before becoming ready")
		case <-waitCtx.Done():
			detail := stderrBuf.String()
			if detail != "" {
				return fmt.Errorf("voice: whisper-server startup timed out: %s", detail)
			}
			return fmt.Errorf("voice: whisper-server startup timed out: %w", waitCtx.Err())
		case <-ticker.C:
			if checkOnce() {
				return nil
			}
		}
	}
}

func (s *whisperServer) detachLocked() (*exec.Cmd, chan struct{}) {
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
	cmd := s.cmd
	done := s.doneCh
	s.cmd = nil
	s.doneCh = nil
	s.port = 0
	s.binaryPath = ""
	s.modelPath = ""
	return cmd, done
}

func stopDetached(cmd *exec.Cmd, doneCh chan struct{}) {
	if cmd == nil {
		return
	}
	terminateProcess(cmd)
	if doneCh != nil {
		select {
		case <-doneCh:
		case <-time.After(3 * time.Second):
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			select {
			case <-doneCh:
			case <-time.After(1 * time.Second):
			}
		}
	}
}

// Stop terminates the running whisper-server process if any and waits for exit.
func (s *whisperServer) Stop() {
	s.mu.Lock()
	wasRunning := s.isRunningLocked()
	cmd, done := s.detachLocked()
	s.mu.Unlock()

	stopDetached(cmd, done)
	if wasRunning && s.onStateChg != nil {
		s.onStateChg()
	}
}

func pickLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	addr, ok := ln.Addr().(*net.TCPAddr)
	_ = ln.Close()
	if !ok || addr.Port <= 0 {
		return 0, errors.New("failed to allocate TCP port")
	}
	return addr.Port, nil
}

func buildLibraryEnv(binDir string) []string {
	env := os.Environ()
	if binDir == "" {
		return env
	}
	switch runtime.GOOS {
	case "linux":
		return prependPathEnv(env, "LD_LIBRARY_PATH", binDir)
	case "darwin":
		return prependPathEnv(env, "DYLD_LIBRARY_PATH", binDir)
	default:
		return env
	}
}

func prependPathEnv(env []string, key, dir string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	found := false
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			val := strings.TrimPrefix(kv, prefix)
			if val == "" {
				out = append(out, prefix+dir)
			} else {
				out = append(out, prefix+dir+string(os.PathListSeparator)+val)
			}
			found = true
			continue
		}
		out = append(out, kv)
	}
	if !found {
		out = append(out, prefix+dir)
	}
	return out
}

// transcribeHTTP sends a multipart/form-data WAV transcription request to a local
// whisper.cpp server (/inference) or OpenAI-compatible local server (/v1/audio/transcriptions).
func transcribeHTTP(
	ctx context.Context,
	client *http.Client,
	baseURL string,
	wavBytes []byte,
	modelID string,
	opts TranscribeOptions,
	allowOpenAIFallback bool,
) (string, error) {
	u, err := ValidateLocalServerURL(baseURL)
	if err != nil {
		return "", err
	}

	endpoints := resolveTranscriptionEndpoints(u, allowOpenAIFallback)
	var lastErr error
	for idx, ep := range endpoints {
		raw, statusCode, err := postMultipartTranscription(ctx, client, ep.url, wavBytes, modelID, opts, ep.isOpenAI)
		if err == nil {
			return raw, nil
		}
		lastErr = err
		// Only fall back to /v1/audio/transcriptions if /inference returned 404/405.
		if idx+1 < len(endpoints) && (statusCode == http.StatusNotFound || statusCode == http.StatusMethodNotAllowed) {
			continue
		}
		return "", err
	}
	return "", lastErr
}

type transcriptionEndpoint struct {
	url      string
	isOpenAI bool
}

func resolveTranscriptionEndpoints(u *url.URL, allowOpenAIFallback bool) []transcriptionEndpoint {
	cleanPath := strings.TrimRight(u.Path, "/")
	if strings.HasSuffix(cleanPath, "/v1/audio/transcriptions") {
		return []transcriptionEndpoint{{url: u.String(), isOpenAI: true}}
	}
	if strings.HasSuffix(cleanPath, "/inference") {
		return []transcriptionEndpoint{{url: u.String(), isOpenAI: false}}
	}
	base := strings.TrimRight(u.String(), "/")
	eps := []transcriptionEndpoint{{url: base + "/inference", isOpenAI: false}}
	if allowOpenAIFallback {
		eps = append(eps, transcriptionEndpoint{url: base + "/v1/audio/transcriptions", isOpenAI: true})
	}
	return eps
}

func postMultipartTranscription(
	ctx context.Context,
	client *http.Client,
	endpointURL string,
	wavBytes []byte,
	modelID string,
	opts TranscribeOptions,
	isOpenAI bool,
) (string, int, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	fw, err := mw.CreateFormFile("file", "audio.wav")
	if err != nil {
		return "", 0, err
	}
	if _, err := fw.Write(wavBytes); err != nil {
		return "", 0, err
	}
	if err := mw.WriteField("response_format", "json"); err != nil {
		return "", 0, err
	}
	if err := mw.WriteField("temperature", "0.0"); err != nil {
		return "", 0, err
	}
	if isOpenAI {
		m := strings.TrimSpace(modelID)
		if m == "" {
			m = DefaultModelID
		}
		if err := mw.WriteField("model", m); err != nil {
			return "", 0, err
		}
	}
	lang := strings.ToLower(strings.TrimSpace(opts.Language))
	if lang != "" && lang != "auto" {
		if err := mw.WriteField("language", lang); err != nil {
			return "", 0, err
		}
	}
	if prompt := strings.TrimSpace(opts.Prompt); prompt != "" {
		if err := mw.WriteField("prompt", prompt); err != nil {
			return "", 0, err
		}
	}
	if err := mw.Close(); err != nil {
		return "", 0, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, &body)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := client.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("voice: local transcription request failed: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	if err != nil {
		return "", resp.StatusCode, fmt.Errorf("voice: read transcription response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(respBytes))
		if len(snippet) > 256 {
			snippet = snippet[:256]
		}
		return "", resp.StatusCode, fmt.Errorf("voice: transcription server returned HTTP %d: %s", resp.StatusCode, snippet)
	}

	// Parse JSON {"text": "..."} or fallback to plain text body.
	trimmed := bytes.TrimSpace(respBytes)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var parsed struct {
			Text  string `json:"text"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal(trimmed, &parsed); err == nil {
			if parsed.Error != "" && parsed.Text == "" {
				return "", resp.StatusCode, fmt.Errorf("voice: transcription server error: %s", parsed.Error)
			}
			return parsed.Text, resp.StatusCode, nil
		}
	}
	return string(respBytes), resp.StatusCode, nil
}

// transcribeCLI runs whisper-cli against a temporary WAV file when whisper-server is unavailable.
func transcribeCLI(
	ctx context.Context,
	binaryPath string,
	modelPath string,
	wavBytes []byte,
	opts TranscribeOptions,
) (string, error) {
	tmpFile, err := os.CreateTemp("", "apex-voice-*.wav")
	if err != nil {
		return "", fmt.Errorf("voice: create temp wav: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	if err := tmpFile.Chmod(0o600); err != nil && runtime.GOOS != "windows" {
		_ = tmpFile.Close()
		return "", err
	}
	if _, err := tmpFile.Write(wavBytes); err != nil {
		_ = tmpFile.Close()
		return "", fmt.Errorf("voice: write temp wav: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return "", fmt.Errorf("voice: close temp wav: %w", err)
	}

	args := []string{
		"-m", modelPath,
		"-f", tmpPath,
		"--no-timestamps",
		"-nt",
	}
	lang := strings.ToLower(strings.TrimSpace(opts.Language))
	if lang != "" && lang != "auto" {
		args = append(args, "-l", lang)
	}
	if prompt := strings.TrimSpace(opts.Prompt); prompt != "" {
		args = append(args, "--prompt", prompt)
	}

	cmd := exec.CommandContext(ctx, binaryPath, args...)
	configureProc(cmd)
	binDir := filepath.Dir(binaryPath)
	cmd.Dir = binDir
	cmd.Env = buildLibraryEnv(binDir)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			if len(detail) > 512 {
				detail = detail[len(detail)-512:]
			}
			return "", fmt.Errorf("voice: whisper-cli failed: %w: %s", err, detail)
		}
		return "", fmt.Errorf("voice: whisper-cli failed: %w", err)
	}
	return stdout.String(), nil
}
