package vault

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net"
	"strings"
)

func normalizeSSHPrivateKey(raw string) (string, error) {
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	norm = strings.TrimSpace(norm)
	if norm == "" {
		return "", fmt.Errorf("%w: SSH private key is required", ErrInvalidInput)
	}
	if !strings.Contains(norm, "-----BEGIN ") || !strings.Contains(norm, "PRIVATE KEY-----") {
		return "", fmt.Errorf("%w: SSH private key must be a valid PEM private key", ErrInvalidInput)
	}
	return norm, nil
}

func computeSSHKeyFingerprint(normPEM, publicKey string) string {
	material := strings.TrimSpace(publicKey)
	if material == "" {
		material = normPEM
	}
	sum := sha256.Sum256([]byte(material))
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

func normalizeAllowedHostPattern(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("%w: empty allowed host", ErrInvalidInput)
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c == 0x7f || c == '\\' {
			return "", fmt.Errorf("%w: invalid characters in allowed host %q", ErrInvalidInput, raw)
		}
	}
	if strings.ContainsAny(s, "@/ ?#") {
		return "", fmt.Errorf("%w: invalid characters in allowed host %q", ErrInvalidInput, raw)
	}

	s = strings.ToLower(strings.TrimSuffix(s, "."))
	if strings.HasPrefix(s, "*.") {
		base := strings.TrimPrefix(s, "*.")
		if !isValidAllowedHost(base) {
			return "", fmt.Errorf("%w: invalid wildcard host %q", ErrInvalidInput, raw)
		}
		return "*." + base, nil
	}
	if strings.Contains(s, "*") {
		return "", fmt.Errorf("%w: wildcard only allowed as leading '*.' in %q", ErrInvalidInput, raw)
	}

	hostOnly := s
	if ip := net.ParseIP(s); ip != nil {
		return strings.ToLower(ip.String()), nil
	}
	if h, port, err := net.SplitHostPort(s); err == nil && isNumericPort(port) {
		hostOnly = h
	}
	hostOnly = strings.TrimPrefix(strings.TrimSuffix(hostOnly, "]"), "[")
	if ip := net.ParseIP(hostOnly); ip != nil {
		return strings.ToLower(ip.String()), nil
	}
	if !isValidAllowedHost(hostOnly) {
		return "", fmt.Errorf("%w: invalid allowed host %q", ErrInvalidInput, raw)
	}
	return hostOnly, nil
}

func normalizeAllowedHosts(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		for _, part := range strings.Split(item, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			norm, err := normalizeAllowedHostPattern(part)
			if err != nil {
				return nil, err
			}
			if _, ok := seen[norm]; !ok {
				seen[norm] = struct{}{}
				out = append(out, norm)
			}
		}
	}
	return out, nil
}

func extractTargetHost(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c == 0x7f || c == '\\' {
			return "", false
		}
	}
	if strings.ContainsAny(s, "@/ ?#") {
		return "", false
	}
	s = strings.ToLower(strings.TrimSuffix(s, "."))
	if ip := net.ParseIP(s); ip != nil {
		return strings.ToLower(ip.String()), true
	}
	hostOnly := s
	if h, port, err := net.SplitHostPort(s); err == nil && isNumericPort(port) {
		hostOnly = h
	}
	hostOnly = strings.TrimPrefix(strings.TrimSuffix(hostOnly, "]"), "[")
	if ip := net.ParseIP(hostOnly); ip != nil {
		return strings.ToLower(ip.String()), true
	}
	if !isValidAllowedHost(hostOnly) {
		return "", false
	}
	return hostOnly, true
}

func isNumericPort(port string) bool {
	if port == "" {
		return false
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return false
		}
	}
	return true
}

func isValidAllowedHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return true
	}
	if strings.ContainsAny(host, "*@/:?#\\[]% ") {
		return false
	}
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.Contains(host, "..") {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			isAlpha := c >= 'a' && c <= 'z'
			isDigit := c >= '0' && c <= '9'
			if !isAlpha && !isDigit && c != '-' && c != '_' {
				return false
			}
		}
	}
	return true
}

// MatchHostPattern reports whether targetHost matches any pattern in allowed.
// Patterns may be exact hostnames, IPs, VM names, or leading wildcard patterns
// such as "*.internal". Empty targetHost or empty allowed always returns false.
func MatchHostPattern(allowed []string, targetHost string) bool {
	host, ok := extractTargetHost(targetHost)
	if !ok {
		return false
	}
	for _, pattern := range allowed {
		norm, err := normalizeAllowedHostPattern(pattern)
		if err != nil {
			continue
		}
		if matchHostPattern(norm, host) {
			return true
		}
	}
	return false
}

// ResolveEnvCredential resolves a KindSSHKey or KindPassword credential strictly
// for ApexCode's trusted internal environment transport (never over MCP, never to
// agents). It enforces workspace scope and host allowlists, fails closed on any
// mismatch, and always writes a metadata-only audit entry.
func (s *Store) ResolveEnvCredential(idOrName, workspaceID, targetHost, caller string) (EnvCredentialMaterial, error) {
	ref := strings.TrimSpace(idOrName)
	ws := strings.TrimSpace(workspaceID)
	host := strings.TrimSpace(targetHost)
	caller = strings.TrimSpace(caller)

	s.mu.RLock()
	rec, ok := s.findLocked(ref)
	s.mu.RUnlock()
	if !ok {
		s.recordAudit(AuditEntry{
			Action:      "env_credential_access",
			Outcome:     "denied",
			Caller:      caller,
			Target:      nonEmpty(host, ref),
			WorkspaceID: ws,
			Detail:      ErrNotFound.Error(),
		})
		return EnvCredentialMaterial{}, ErrNotFound
	}

	deny := func(err error) (EnvCredentialMaterial, error) {
		s.recordAudit(AuditEntry{
			Action:         "env_credential_access",
			Outcome:        "denied",
			Caller:         caller,
			CredentialID:   rec.ID,
			CredentialName: rec.Name,
			CredentialKind: rec.Kind,
			Target:         host,
			WorkspaceID:    ws,
			Detail:         err.Error(),
		})
		return EnvCredentialMaterial{}, err
	}

	// Enforce workspace scope.
	if rec.Scope != "global" && (ws == "" || rec.Scope != ws) {
		return deny(fmt.Errorf("%w: %q is scoped to %q", ErrScopeDenied, rec.Name, rec.Scope))
	}

	switch rec.Kind {
	case KindSSHKey:
		if len(rec.AllowedHosts) > 0 {
			if host == "" || !MatchHostPattern(rec.AllowedHosts, host) {
				return deny(fmt.Errorf("%w: %q does not match allowed hosts for %q", ErrDomainMismatch, host, rec.Name))
			}
		}
		if rec.SSHPrivateKey == "" {
			return deny(fmt.Errorf("%w: SSH key credential %q has no private key", ErrInvalidInput, rec.Name))
		}
		s.recordAudit(AuditEntry{
			Action:         "env_credential_access",
			Outcome:        "ok",
			Caller:         caller,
			CredentialID:   rec.ID,
			CredentialName: rec.Name,
			CredentialKind: rec.Kind,
			Target:         host,
			WorkspaceID:    ws,
			Detail:         "kind=ssh_key",
		})
		return EnvCredentialMaterial{
			CredentialID:   rec.ID,
			CredentialName: rec.Name,
			Kind:           KindSSHKey,
			Username:       rec.Username,
			PrivateKey:     rec.SSHPrivateKey,
			Passphrase:     rec.SSHPassphrase,
		}, nil

	case KindPassword:
		if len(rec.Domains) > 0 {
			if host == "" {
				return deny(fmt.Errorf("%w: target host is required for %q", ErrDomainMismatch, rec.Name))
			}
			cleanHost, ok := extractTargetHost(host)
			if !ok {
				return deny(fmt.Errorf("%w: %q is not a valid target host for %q", ErrDomainMismatch, host, rec.Name))
			}
			if _, matched := DomainMatchesURL(rec.Domains, cleanHost); !matched {
				return deny(fmt.Errorf("%w: %q does not match allowed domains for %q", ErrDomainMismatch, host, rec.Name))
			}
		}
		if rec.Password == "" {
			return deny(fmt.Errorf("%w: password credential %q has no password", ErrInvalidInput, rec.Name))
		}
		s.recordAudit(AuditEntry{
			Action:         "env_credential_access",
			Outcome:        "ok",
			Caller:         caller,
			CredentialID:   rec.ID,
			CredentialName: rec.Name,
			CredentialKind: rec.Kind,
			Target:         host,
			WorkspaceID:    ws,
			Detail:         "kind=password",
		})
		return EnvCredentialMaterial{
			CredentialID:   rec.ID,
			CredentialName: rec.Name,
			Kind:           KindPassword,
			Username:       rec.Username,
			Password:       rec.Password,
		}, nil

	case KindSecret:
		if caller != "envexec:daemon" {
			return deny(fmt.Errorf("%w: %q is secret, expected ssh_key or password for caller %q", ErrWrongKind, rec.Name, caller))
		}
		if rec.AutoInjectShell {
			return deny(fmt.Errorf("%w: secret %q has autoInjectShell enabled and cannot be used as a daemon auth token", ErrWrongKind, rec.Name))
		}
		if rec.Value == "" {
			return deny(fmt.Errorf("%w: secret credential %q has no value", ErrInvalidInput, rec.Name))
		}
		s.recordAudit(AuditEntry{
			Action:         "env_credential_access",
			Outcome:        "ok",
			Caller:         caller,
			CredentialID:   rec.ID,
			CredentialName: rec.Name,
			CredentialKind: rec.Kind,
			Target:         host,
			WorkspaceID:    ws,
			Detail:         "kind=secret",
		})
		return EnvCredentialMaterial{
			CredentialID:   rec.ID,
			CredentialName: rec.Name,
			Kind:           KindSecret,
			SecretToken:    rec.Value,
		}, nil

	default:
		return deny(fmt.Errorf("%w: %q is %s, expected ssh_key or password", ErrWrongKind, rec.Name, rec.Kind))
	}
}
