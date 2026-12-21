package vault

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"apex/internal/sandbox"
)

const (
	maxExecOutputBytes   = 256 << 10 // 256 KiB per stream
	maxHTTPBodyBytes     = 1 << 20   // 1 MiB response body
	defaultExecTimeout   = 30 * time.Second
	maxExecTimeout       = 5 * time.Minute
	defaultHTTPTimeout   = 30 * time.Second
	maxHTTPRedirectCount = 10
)

type limitedBuffer struct {
	limit     int
	buf       bytes.Buffer
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	remaining := l.limit - l.buf.Len()
	if remaining <= 0 {
		l.truncated = true
		return origLen, nil
	}
	if len(p) > remaining {
		_, _ = l.buf.Write(p[:remaining])
		l.truncated = true
		return origLen, nil
	}
	_, _ = l.buf.Write(p)
	return origLen, nil
}

func (l *limitedBuffer) String() string {
	return l.buf.String()
}

// allowedBaseEnvKeys are safe baseline environment variables inherited by RunWithSecrets.
var allowedBaseEnvKeys = map[string]struct{}{
	"PATH":          {},
	"HOME":          {},
	"USER":          {},
	"LOGNAME":       {},
	"SHELL":         {},
	"TMPDIR":        {},
	"TEMP":          {},
	"TMP":           {},
	"LANG":          {},
	"TERM":          {},
	"TZ":            {},
	"SSL_CERT_FILE": {},
	"SSL_CERT_DIR":  {},
	"GOPATH":        {},
	"GOROOT":        {},
	"GOMODCACHE":    {},
	"GOCACHE":       {},
	"SYSTEMROOT":    {},
	"COMSPEC":       {},
	"PATHEXT":       {},
	"WINDIR":        {},
	"APPDATA":       {},
	"LOCALAPPDATA":  {},
	"PROGRAMDATA":   {},
	"USERPROFILE":   {},
}

func sanitizedEnv(injected map[string]string) []string {
	caseInsensitive := runtime.GOOS == "windows"
	normKey := func(k string) string {
		if caseInsensitive {
			return strings.ToUpper(k)
		}
		return k
	}

	skip := make(map[string]struct{}, len(injected))
	for k := range injected {
		skip[normKey(k)] = struct{}{}
	}

	out := make([]string, 0, len(os.Environ())+len(injected))
	for _, entry := range os.Environ() {
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(k)
		if _, isInjected := skip[normKey(k)]; isInjected {
			continue
		}
		if _, allowed := allowedBaseEnvKeys[upper]; allowed ||
			strings.HasPrefix(upper, "LC_") ||
			strings.HasPrefix(upper, "XDG_") {
			out = append(out, entry)
		}
	}
	for k, v := range injected {
		out = append(out, k+"="+v)
	}
	return out
}

// RunWithSecrets executes a local command with resolved secret environment variables injected,
// bounds stdout/stderr capture to 256 KiB each, scrubs all injected secret values (raw, URL-escaped,
// and base64-encoded variants), and records an audit entry.
func (s *Store) RunWithSecrets(ctx context.Context, req RunRequest) (RunResult, error) {
	command := strings.TrimSpace(req.Command)
	if command == "" {
		return RunResult{}, fmt.Errorf("%w: command is required", ErrInvalidInput)
	}
	if len(req.Secrets) == 0 {
		err := fmt.Errorf("%w: at least one secret is required", ErrInvalidInput)
		s.recordAudit(AuditEntry{
			Action:      "run",
			Outcome:     "denied",
			Caller:      req.Caller,
			Target:      command,
			WorkspaceID: req.WorkspaceID,
			Detail:      err.Error(),
		})
		return RunResult{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	resolved, err := s.resolveSecretsForWorkspace(req.Secrets, req.WorkspaceID)
	if err != nil {
		s.recordAudit(AuditEntry{
			Action:      "run",
			Outcome:     "denied",
			Caller:      req.Caller,
			Target:      command,
			WorkspaceID: req.WorkspaceID,
			Detail:      err.Error(),
		})
		return RunResult{}, err
	}

	envMap := make(map[string]string, len(resolved))
	secretValues := make([]string, 0, len(resolved))
	credIDs := make([]string, 0, len(resolved))
	for _, rec := range resolved {
		envMap[rec.EnvVar] = rec.Value
		secretValues = append(secretValues, rec.Value)
		credIDs = append(credIDs, rec.ID)
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultExecTimeout
	}
	if timeout > maxExecTimeout {
		timeout = maxExecTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var cmd *exec.Cmd
	if req.SandboxPolicy != nil {
		policy := *req.SandboxPolicy
		extra := make([]string, 0, len(policy.ExtraEnv)+len(envMap))
		extra = append(extra, policy.ExtraEnv...)
		for k, v := range envMap {
			extra = append(extra, k+"="+v)
		}
		policy.ExtraEnv = extra
		prep, prepErr := sandbox.PrepareFor(runtime.GOOS, exec.LookPath, sanitizedEnv(nil), policy, command, req.Args)
		if prepErr != nil {
			s.recordAudit(AuditEntry{
				Action:        "run",
				Outcome:       "denied",
				Caller:        req.Caller,
				CredentialIDs: credIDs,
				Target:        command,
				WorkspaceID:   req.WorkspaceID,
				Detail:        "sandbox prepare failed: " + prepErr.Error(),
			})
			return RunResult{}, fmt.Errorf("vault: prepare sandbox for %q: %w", command, prepErr)
		}
		if prep.Cleanup != nil {
			defer prep.Cleanup()
		}
		cmd = exec.CommandContext(runCtx, prep.Command, prep.Args...)
		if strings.TrimSpace(req.Cwd) != "" {
			cmd.Dir = req.Cwd
		} else if prep.Dir != "" {
			cmd.Dir = prep.Dir
		}
		cmd.Env = prep.Env
	} else {
		cmd = exec.CommandContext(runCtx, command, req.Args...)
		if strings.TrimSpace(req.Cwd) != "" {
			cmd.Dir = req.Cwd
		}
		cmd.Env = sanitizedEnv(envMap)
	}

	stdoutBuf := &limitedBuffer{limit: maxExecOutputBytes}
	stderrBuf := &limitedBuffer{limit: maxExecOutputBytes}
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	runErr := cmd.Run()
	timedOut := errors.Is(runCtx.Err(), context.DeadlineExceeded)

	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else if !timedOut {
			// Failed to launch binary (e.g., ENOENT).
			s.recordAudit(AuditEntry{
				Action:        "run",
				Outcome:       "error",
				Caller:        req.Caller,
				CredentialIDs: credIDs,
				Target:        command,
				WorkspaceID:   req.WorkspaceID,
				Detail:        "failed to start command",
			})
			return RunResult{}, fmt.Errorf("vault: failed to execute %q: %w", command, runErr)
		} else {
			exitCode = -1
		}
	}

	sc := newScrubber(secretValues)
	stdout, nOut := sc.scrub(stdoutBuf.String())
	stderr, nErr := sc.scrub(stderrBuf.String())
	if stdoutBuf.truncated {
		stdout += "\n... [truncated]"
	}
	if stderrBuf.truncated {
		stderr += "\n... [truncated]"
	}
	totalScrubbed := nOut + nErr

	outcome := "ok"
	detail := fmt.Sprintf("exit=%d", exitCode)
	if timedOut {
		outcome = "timeout"
		detail = "command timed out"
	}
	s.recordAudit(AuditEntry{
		Action:        "run",
		Outcome:       outcome,
		Caller:        req.Caller,
		CredentialIDs: credIDs,
		Target:        command,
		WorkspaceID:   req.WorkspaceID,
		ScrubbedCount: totalScrubbed,
		Detail:        detail,
	})

	return RunResult{
		ExitCode:      exitCode,
		Stdout:        stdout,
		Stderr:        stderr,
		TimedOut:      timedOut,
		ScrubbedCount: totalScrubbed,
	}, nil
}

// Blocked cloud metadata hostnames & IP ranges.
var (
	blockedMetadataHosts = map[string]struct{}{
		"metadata.google.internal": {},
		"metadata.goog":            {},
		"metadata":                 {},
		"instance-data":            {},
	}
	blockedMetadataPrefixes = []netip.Prefix{
		netip.MustParsePrefix("169.254.0.0/16"),   // Link-local & AWS/GCP/Azure IMDS (incl. 169.254.169.254)
		netip.MustParsePrefix("fd00:ec2::/64"),    // AWS IPv6 IMDS (fd00:ec2::254)
		netip.MustParsePrefix("100.100.100.200/32"), // Alibaba Cloud IMDS
	}
)

func isBlockedMetadataHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	h = strings.TrimPrefix(strings.TrimSuffix(h, "]"), "[")
	if _, blocked := blockedMetadataHosts[h]; blocked {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		return isBlockedMetadataAddr(addr)
	}
	return false
}

func isBlockedMetadataAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
		return true
	}
	for _, prefix := range blockedMetadataPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func validateTargetURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid URL", ErrInvalidInput)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: URL scheme must be http or https", ErrInvalidInput)
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("%w: URL host is required", ErrInvalidInput)
	}
	if isBlockedMetadataHost(host) {
		return nil, fmt.Errorf("%w: metadata host %q is blocked", ErrBlockedTarget, host)
	}
	return u, nil
}

func newSafeHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		Proxy: nil, // Prevent bypassing metadata checks via HTTP_PROXY.
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if isBlockedMetadataHost(host) {
				return nil, fmt.Errorf("%w: metadata host %q is blocked", ErrBlockedTarget, host)
			}
			var ips []netip.Addr
			if literal, parseErr := netip.ParseAddr(strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")); parseErr == nil {
				ips = []netip.Addr{literal}
			} else {
				ips, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host)
				if err != nil {
					return nil, err
				}
			}
			for _, ip := range ips {
				if isBlockedMetadataAddr(ip) {
					return nil, fmt.Errorf("%w: metadata IP %s is blocked", ErrBlockedTarget, ip.String())
				}
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("vault: host %q resolved to no addresses", host)
			}
			// Dial the validated IP directly to avoid DNS rebinding TOCTOU.
			var lastErr error
			for _, ip := range ips {
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				lastErr = dialErr
			}
			return nil, lastErr
		},
	}

	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxHTTPRedirectCount {
				return errors.New("vault: too many redirects")
			}
			if _, err := validateTargetURL(req.URL.String()); err != nil {
				return err
			}
			// Do not forward sensitive headers or secret-bearing bodies across origin/scheme boundaries.
			if len(via) > 0 {
				prev := via[0].URL
				if !strings.EqualFold(prev.Scheme, req.URL.Scheme) || !strings.EqualFold(prev.Host, req.URL.Host) {
					hasBody := (req.Body != nil && req.Body != http.NoBody) || req.GetBody != nil || req.ContentLength > 0
					req.Body = http.NoBody
					req.GetBody = nil
					req.ContentLength = 0
					for k := range req.Header {
						if !strings.EqualFold(k, "Accept") && !strings.EqualFold(k, "User-Agent") {
							req.Header.Del(k)
						}
					}
					if hasBody {
						return errors.New("vault: cross-origin or scheme-changing redirect with request body blocked")
					}
				}
			}
			return nil
		},
	}
}

// HTTPWithSecrets performs an HTTP request substituting {{vault:<name>}} placeholders in
// headers and body ONLY for secrets explicitly listed in req.Secrets, blocks cloud metadata
// targets, scrubs all injected secret values from response headers and body, and writes an audit entry.
func (s *Store) HTTPWithSecrets(ctx context.Context, req HTTPRequest) (HTTPResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}

	parsedURL, err := validateTargetURL(req.URL)
	if err != nil {
		s.recordAudit(AuditEntry{
			Action:      "http",
			Outcome:     "denied",
			Caller:      req.Caller,
			Target:      req.URL,
			WorkspaceID: req.WorkspaceID,
			Detail:      err.Error(),
		})
		return HTTPResult{}, err
	}

	resolved, err := s.resolveSecretsForWorkspace(req.Secrets, req.WorkspaceID)
	if err != nil {
		s.recordAudit(AuditEntry{
			Action:      "http",
			Outcome:     "denied",
			Caller:      req.Caller,
			Target:      parsedURL.Hostname(),
			WorkspaceID: req.WorkspaceID,
			Detail:      err.Error(),
		})
		return HTTPResult{}, err
	}

	secretValues := make([]string, 0, len(resolved))
	credIDs := make([]string, 0, len(resolved))
	placeholders := make(map[string]string, len(resolved)*2)
	for _, rec := range resolved {
		secretValues = append(secretValues, rec.Value)
		credIDs = append(credIDs, rec.ID)
		placeholders["{{vault:"+rec.Name+"}}"] = rec.Value
		placeholders["{{vault:"+rec.ID+"}}"] = rec.Value
	}

	substitute := func(in string) string {
		out := in
		for ph, val := range placeholders {
			if strings.Contains(out, ph) {
				out = strings.ReplaceAll(out, ph, val)
			}
		}
		return out
	}

	bodyStr := substitute(req.Body)
	var bodyReader io.Reader
	if bodyStr != "" {
		bodyReader = strings.NewReader(bodyStr)
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultHTTPTimeout
	}
	if timeout > maxExecTimeout {
		timeout = maxExecTimeout
	}
	httpCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(httpCtx, method, parsedURL.String(), bodyReader)
	if err != nil {
		return HTTPResult{}, fmt.Errorf("%w: failed to build HTTP request", ErrInvalidInput)
	}

	for k, v := range req.Headers {
		subVal := substitute(v)
		if strings.ContainsAny(k, "\r\n") || strings.ContainsAny(subVal, "\r\n") {
			s.recordAudit(AuditEntry{
				Action:        "http",
				Outcome:       "denied",
				Caller:        req.Caller,
				CredentialIDs: credIDs,
				Target:        parsedURL.Hostname(),
				WorkspaceID:   req.WorkspaceID,
				Detail:        "rejected CRLF in header",
			})
			return HTTPResult{}, fmt.Errorf("%w: header contains invalid newline characters", ErrInvalidInput)
		}
		httpReq.Header.Set(k, subVal)
	}

	sc := newScrubber(secretValues)
	client := newSafeHTTPClient(timeout)
	resp, err := client.Do(httpReq)
	if err != nil {
		outcome := "error"
		if errors.Is(err, ErrBlockedTarget) {
			outcome = "denied"
		}
		s.recordAudit(AuditEntry{
			Action:        "http",
			Outcome:       outcome,
			Caller:        req.Caller,
			CredentialIDs: credIDs,
			Target:        parsedURL.Hostname(),
			WorkspaceID:   req.WorkspaceID,
			Detail:        "request failed",
		})
		cleanHost, _ := sc.scrub(parsedURL.Hostname())
		cleanMsg, _ := sc.scrub(sanitizeURLError(err).Error())
		if errors.Is(err, ErrBlockedTarget) {
			return HTTPResult{}, fmt.Errorf("%w: %s", ErrBlockedTarget, cleanMsg)
		}
		// Never include injected secret values in errors.
		return HTTPResult{}, fmt.Errorf("vault: HTTP request to %s failed: %s", cleanHost, cleanMsg)
	}
	defer resp.Body.Close()

	limited := io.LimitReader(resp.Body, maxHTTPBodyBytes+1)
	rawBody, err := io.ReadAll(limited)
	if err != nil {
		return HTTPResult{}, fmt.Errorf("vault: failed to read HTTP response body: %w", err)
	}
	truncated := len(rawBody) > maxHTTPBodyBytes
	if truncated {
		rawBody = rawBody[:maxHTTPBodyBytes]
	}

	cleanBody, scrubbed := sc.scrub(string(rawBody))
	if truncated {
		cleanBody += "\n... [truncated]"
	}

	cleanHeaders := make(map[string]string, len(resp.Header))
	for k, vals := range resp.Header {
		ck, nk := sc.scrub(k)
		cv, nv := sc.scrub(strings.Join(vals, ", "))
		scrubbed += nk + nv
		cleanHeaders[ck] = cv
	}

	s.recordAudit(AuditEntry{
		Action:        "http",
		Outcome:       "ok",
		Caller:        req.Caller,
		CredentialIDs: credIDs,
		Target:        parsedURL.Hostname(),
		WorkspaceID:   req.WorkspaceID,
		ScrubbedCount: scrubbed,
		Detail:        fmt.Sprintf("%s status=%d", method, resp.StatusCode),
	})

	return HTTPResult{
		StatusCode:    resp.StatusCode,
		Headers:       cleanHeaders,
		Body:          cleanBody,
		ScrubbedCount: scrubbed,
	}, nil
}

func sanitizeURLError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}
