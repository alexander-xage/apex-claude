package browser

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

var (
	cidrLinkLocalV4 = mustCIDR("169.254.0.0/16")
	cidrLinkLocalV6 = mustCIDR("fe80::/10")
	cidrEC2MetaV6   = mustCIDR("fd00:ec2::/64")
	alibabaMetaIP   = net.ParseIP("100.100.100.200")
	awsMetaV6IP     = net.ParseIP("fd00:ec2::254")
)

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

// ValidateNavigationURL verifies that rawURL is a safe http/https navigation target.
// Blocks non-http(s) schemes (file://, javascript:, data:, about:, chrome:), userinfo URLs,
// and cloud metadata / link-local SSRF addresses while allowing loopback http://127.0.0.1,
// http://localhost, and http://[::1].
func ValidateNavigationURL(rawURL string) error {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return fmt.Errorf("%w: empty URL", ErrBlockedURL)
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x1f || s[i] == 0x7f || s[i] == '\\' {
			return fmt.Errorf("%w: invalid control or backslash character in URL", ErrBlockedURL)
		}
	}

	u, err := url.Parse(s)
	if err != nil {
		return fmt.Errorf("%w: invalid URL syntax", ErrBlockedURL)
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: scheme %q is not allowed (only http/https)", ErrBlockedURL, scheme)
	}

	if u.User != nil {
		return fmt.Errorf("%w: userinfo in navigation URL is not allowed", ErrBlockedURL)
	}

	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return fmt.Errorf("%w: missing host", ErrBlockedURL)
	}

	if isBlockedMetadataHost(host) {
		return fmt.Errorf("%w: host %q is blocked by SSRF policy", ErrBlockedURL, host)
	}

	if ip := net.ParseIP(host); ip != nil && isBlockedMetadataIP(ip) {
		return fmt.Errorf("%w: IP %q is blocked by SSRF policy", ErrBlockedURL, ip.String())
	}

	return nil
}

// ValidateOutboundRequestURL verifies an outbound subresource, fetch, or redirect URL
// intercepted from the browser engine. Benign inline schemes (data:, blob:, about:blank)
// are allowed; all other URLs must pass ValidateNavigationURL (http/https only, no userinfo,
// no cloud metadata / link-local SSRF targets).
func ValidateOutboundRequestURL(rawURL string) error {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return nil
	}
	lower := strings.ToLower(s)
	if lower == "about:blank" || strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "blob:") {
		return nil
	}
	return ValidateNavigationURL(s)
}

// isBlockedMetadataHost blocks known cloud metadata hostnames.
func isBlockedMetadataHost(host string) bool {
	switch host {
	case "metadata.google.internal", "metadata.goog", "metadata", "instance-data":
		return true
	}
	if strings.HasSuffix(host, ".metadata.google.internal") || strings.HasSuffix(host, ".metadata.goog") {
		return true
	}
	return false
}

func isBlockedMetadataIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		if cidrLinkLocalV4.Contains(v4) {
			return true
		}
		if alibabaMetaIP != nil && v4.Equal(alibabaMetaIP) {
			return true
		}
		return false
	}
	if cidrLinkLocalV6.Contains(ip) || cidrEC2MetaV6.Contains(ip) {
		return true
	}
	if awsMetaV6IP != nil && ip.Equal(awsMetaV6IP) {
		return true
	}
	return false
}

// IsLoopbackHost reports whether host is a canonical loopback host (127.0.0.1, localhost, ::1).
func IsLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	h = strings.TrimPrefix(strings.TrimSuffix(h, "]"), "[")
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// ExtractOrigin derives the canonical scheme://host[:port] origin from a URL.
// Returns ("", true) for opaque/invalid origins.
func ExtractOrigin(rawURL string) (origin string, opaque bool) {
	s := strings.TrimSpace(rawURL)
	if s == "" || strings.EqualFold(s, "null") {
		return "", true
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", true
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", true
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return "", true
	}
	// Canonicalize IPv6 brackets.
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		return scheme + "://" + host + ":" + port, false
	}
	return scheme + "://" + host, false
}

// ValidateAutofillOrigin enforces the strict Vault autofill origin invariants:
//   - Non-opaque origin
//   - TopOrigin == TargetFrameOrigin (when TargetFrameOrigin is set; blocks cross-origin iframe traps)
//   - Scheme is https:// OR loopback http:// (127.0.0.1 / localhost / [::1])
//   - No userinfo spoofing or blocked metadata hosts
func ValidateAutofillOrigin(state FrameOriginState) (string, error) {
	if state.Opaque {
		return "", fmt.Errorf("%w: opaque origin cannot receive credentials", ErrInsecureOrigin)
	}
	topRaw := strings.TrimSpace(state.TopOrigin)
	if topRaw == "" {
		topRaw = strings.TrimSpace(state.TopURL)
	}
	topOrigin, opaque := ExtractOrigin(topRaw)
	if opaque || topOrigin == "" {
		return "", fmt.Errorf("%w: invalid or opaque top-level origin %q", ErrInsecureOrigin, topRaw)
	}

	if targetRaw := strings.TrimSpace(state.TargetFrameOrigin); targetRaw != "" {
		targetOrigin, tOpaque := ExtractOrigin(targetRaw)
		if tOpaque || targetOrigin == "" {
			return "", fmt.Errorf("%w: opaque target frame origin", ErrOriginMismatch)
		}
		if !strings.EqualFold(topOrigin, targetOrigin) {
			return "", fmt.Errorf("%w: top origin %q != frame origin %q", ErrOriginMismatch, topOrigin, targetOrigin)
		}
	}

	u, err := url.Parse(topOrigin)
	if err != nil {
		return "", fmt.Errorf("%w: malformed origin %q", ErrInsecureOrigin, topOrigin)
	}
	if u.User != nil {
		return "", fmt.Errorf("%w: userinfo in origin not allowed", ErrInsecureOrigin)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if isBlockedMetadataHost(host) {
		return "", fmt.Errorf("%w: metadata host blocked", ErrBlockedURL)
	}
	if ip := net.ParseIP(host); ip != nil && isBlockedMetadataIP(ip) {
		return "", fmt.Errorf("%w: metadata IP blocked", ErrBlockedURL)
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme == "https" {
		return topOrigin, nil
	}
	if scheme == "http" && IsLoopbackHost(host) {
		return topOrigin, nil
	}
	return "", fmt.Errorf("%w: origin %q must use HTTPS (or loopback HTTP)", ErrInsecureOrigin, topOrigin)
}

// DetectHumanChallenge checks snapshot metadata and text hints for anti-bot CAPTCHAs,
// proof-of-work challenges, or hardware WebAuthn/Passkey prompts.
// ApexCode agents NEVER solve or bypass these; they stop and hand off to the human operator.
func DetectHumanChallenge(snap RawDOMSnapshot) (bool, string) {
	if snap.HasTurnstile {
		return true, "cloudflare_turnstile"
	}
	if snap.HasRecaptcha {
		return true, "recaptcha"
	}
	if snap.HasHcaptcha {
		return true, "hcaptcha"
	}
	if snap.HasArkose {
		return true, "arkose_funcaptcha"
	}
	if snap.HasAWSWAF {
		return true, "aws_waf_captcha"
	}
	if snap.HasWebAuthn {
		return true, "webauthn_passkey_prompt"
	}
	if hint := strings.TrimSpace(snap.ChallengeHint); hint != "" {
		return true, hint
	}

	return DetectHumanChallengeText(snap.URL, snap.Title, snap.TextContent)
}

// DetectHumanChallengeText scans URL, title, and page text/HTML snippets for known
// challenge gates and WebAuthn prompts.
func DetectHumanChallengeText(rawURL, title, body string) (bool, string) {
	lowerURL := strings.ToLower(rawURL)
	lowerTitle := strings.ToLower(title)
	lowerBody := strings.ToLower(body)
	combined := lowerURL + "\n" + lowerTitle + "\n" + lowerBody

	switch {
	case strings.Contains(combined, "challenges.cloudflare.com/turnstile"),
		strings.Contains(combined, "cf-turnstile"),
		strings.Contains(combined, "cf_chl_opt"),
		strings.Contains(lowerTitle, "just a moment...") && strings.Contains(combined, "cloudflare"),
		strings.Contains(combined, "checking your browser before accessing"):
		return true, "cloudflare_turnstile"

	case strings.Contains(combined, "google.com/recaptcha"),
		strings.Contains(combined, "gstatic.com/recaptcha"),
		strings.Contains(combined, "g-recaptcha"):
		return true, "recaptcha"

	case strings.Contains(combined, "hcaptcha.com"),
		strings.Contains(combined, "h-captcha"):
		return true, "hcaptcha"

	case strings.Contains(combined, "arkoselabs.com"),
		strings.Contains(combined, "funcaptcha"),
		strings.Contains(combined, "client-api.arkoselabs"):
		return true, "arkose_funcaptcha"

	case strings.Contains(combined, "awswaf.com/captcha"),
		strings.Contains(combined, "aws-waf-captcha"),
		strings.Contains(combined, "awswafcaptcha"):
		return true, "aws_waf_captcha"

	case strings.Contains(combined, "touch your security key"),
		strings.Contains(combined, "use your passkey"),
		strings.Contains(combined, "insert your security key"),
		strings.Contains(combined, "verify with passkey"),
		strings.Contains(combined, "webauthn_prompt"):
		return true, "webauthn_passkey_prompt"
	}

	return false, ""
}
