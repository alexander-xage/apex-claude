package vault

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// NormalizeDomain validates and canonicalizes a single domain pattern
// (exact hostname such as "github.com" or wildcard such as "*.example.com").
func NormalizeDomain(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("%w: empty domain", ErrInvalidInput)
	}
	if strings.ContainsAny(s, " \t\r\n\\") {
		return "", fmt.Errorf("%w: invalid characters in domain %q", ErrInvalidInput, raw)
	}

	// If a full URL was pasted into the domain field, extract the host safely.
	if strings.Contains(s, "://") {
		host, ok := extractHost(s)
		if !ok {
			return "", fmt.Errorf("%w: invalid domain URL %q", ErrInvalidInput, raw)
		}
		return host, nil
	}

	// Reject userinfo in bare domain patterns.
	if strings.Contains(s, "@") {
		return "", fmt.Errorf("%w: userinfo not allowed in domain pattern %q", ErrInvalidInput, raw)
	}

	// Strip path/query/fragment if accidentally included? Reject instead for clarity.
	if strings.ContainsAny(s, "/?#") {
		return "", fmt.Errorf("%w: path/query not allowed in domain pattern %q", ErrInvalidInput, raw)
	}

	s = strings.ToLower(strings.TrimSuffix(s, "."))
	if strings.HasPrefix(s, "*.") {
		base := strings.TrimPrefix(s, "*.")
		if !isValidHost(base) {
			return "", fmt.Errorf("%w: invalid wildcard domain %q", ErrInvalidInput, raw)
		}
		// Avoid overly broad single-label wildcards like "*.com" except "*.localhost".
		if !strings.Contains(base, ".") && base != "localhost" {
			return "", fmt.Errorf("%w: wildcard domain %q is too broad", ErrInvalidInput, raw)
		}
		return "*." + base, nil
	}

	if strings.Contains(s, "*") {
		return "", fmt.Errorf("%w: wildcard only allowed as leading '*.' in %q", ErrInvalidInput, raw)
	}

	hostOnly := s
	if h, _, err := net.SplitHostPort(s); err == nil {
		hostOnly = h
	}
	hostOnly = strings.TrimPrefix(strings.TrimSuffix(hostOnly, "]"), "[")
	if ip := net.ParseIP(hostOnly); ip != nil {
		return strings.ToLower(ip.String()), nil
	}
	if !isValidHost(hostOnly) {
		return "", fmt.Errorf("%w: invalid domain %q", ErrInvalidInput, raw)
	}
	return hostOnly, nil
}

// NormalizeDomains validates, normalizes, and deduplicates a slice of domain patterns.
func NormalizeDomains(raw []string) ([]string, error) {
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
			norm, err := NormalizeDomain(part)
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

// DomainMatchesURL parses rawURL (or a bare hostname) and checks whether its effective host
// matches any pattern in domains. Userinfo spoofing (e.g. "https://github.com@evil.com")
// always evaluates against the real target host ("evil.com").
func DomainMatchesURL(domains []string, rawURL string) (host string, matched bool) {
	host, ok := extractHost(rawURL)
	if !ok {
		return "", false
	}
	for _, pattern := range domains {
		norm, err := NormalizeDomain(pattern)
		if err != nil {
			continue
		}
		if matchHostPattern(norm, host) {
			return host, true
		}
	}
	return host, false
}

func matchHostPattern(pattern, host string) bool {
	if strings.HasPrefix(pattern, "*.") {
		suffix := pattern[2:]
		return len(host) > len(suffix)+1 && strings.HasSuffix(host, "."+suffix)
	}
	return host == pattern
}

func extractHost(rawURL string) (string, bool) {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return "", false
	}
	// Reject control characters, whitespace, and backslashes (WHATWG backslash confusion).
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c == 0x7f || c == '\\' {
			return "", false
		}
	}

	parseTarget := s
	if !strings.Contains(s, "://") {
		if ip := net.ParseIP(s); ip != nil {
			return strings.ToLower(ip.String()), true
		}
		if !strings.HasPrefix(s, "//") && !strings.HasPrefix(s, "[") {
			// Reject opaque non-HTTP schemes like javascript:, mailto:, data: by requiring
			// any ':' in the authority segment (before '/'/'?'/'#') to introduce a numeric port.
			authEnd := len(s)
			for i := 0; i < len(s); i++ {
				if s[i] == '/' || s[i] == '?' || s[i] == '#' {
					authEnd = i
					break
				}
			}
			authority := s[:authEnd]
			if colon := strings.IndexByte(authority, ':'); colon >= 0 {
				portEnd := len(authority)
				if at := strings.IndexByte(authority[colon+1:], '@'); at >= 0 {
					portEnd = colon + 1 + at
				}
				port := authority[colon+1 : portEnd]
				if port == "" {
					return "", false
				}
				for i := 0; i < len(port); i++ {
					if port[i] < '0' || port[i] > '9' {
						return "", false
					}
				}
			}
		}
		if strings.HasPrefix(s, "//") {
			parseTarget = "https:" + s
		} else {
			parseTarget = "https://" + s
		}
	}

	u, err := url.Parse(parseTarget)
	if err != nil {
		return "", false
	}
	// Only allow http/https when an explicit scheme is present.
	if strings.Contains(s, "://") {
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			return "", false
		}
	}

	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip := net.ParseIP(host); ip != nil {
		return strings.ToLower(ip.String()), true
	}
	if !isValidHost(host) {
		return "", false
	}
	return host, true
}

func isValidHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	// IP literal (IPv4 or IPv6)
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
			if !isAlpha && !isDigit && c != '-' {
				return false
			}
		}
	}
	return true
}
