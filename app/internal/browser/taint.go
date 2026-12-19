package browser

import (
	"encoding/base64"
	"net/url"
	"strings"
	"sync"

	"apex/app/internal/vault"
)

type taintedSecret struct {
	credID         string
	credName       string
	value          string
	allowedDomains []string
	variants       []string
}

// TabTaintSet tracks all Vault secrets injected into a single browser tab,
// providing multi-encoding scrubbing and cross-origin exfiltration detection.
type TabTaintSet struct {
	mu      sync.RWMutex
	secrets []taintedSecret
	values  []string
}

// NewTabTaintSet returns an empty TabTaintSet.
func NewTabTaintSet() *TabTaintSet {
	return &TabTaintSet{}
}

// Add registers a secret value and the domains permitted to receive it.
func (t *TabTaintSet) Add(credID, credName, secret string, allowedDomains []string) {
	if secret == "" {
		return
	}
	variants := encodeVariants(secret)
	domainsCopy := append([]string(nil), allowedDomains...)

	t.mu.Lock()
	defer t.mu.Unlock()

	for i := range t.secrets {
		if t.secrets[i].credID == credID && t.secrets[i].value == secret {
			// Merge allowed domains.
			seen := make(map[string]bool, len(t.secrets[i].allowedDomains))
			for _, d := range t.secrets[i].allowedDomains {
				seen[strings.ToLower(d)] = true
			}
			for _, d := range domainsCopy {
				if !seen[strings.ToLower(d)] {
					t.secrets[i].allowedDomains = append(t.secrets[i].allowedDomains, d)
					seen[strings.ToLower(d)] = true
				}
			}
			return
		}
	}

	t.secrets = append(t.secrets, taintedSecret{
		credID:         credID,
		credName:       credName,
		value:          secret,
		allowedDomains: domainsCopy,
		variants:       variants,
	})
	t.values = append(t.values, secret)
}

// HasSecrets reports whether any secret has been injected into the tab.
func (t *TabTaintSet) HasSecrets() bool {
	if t == nil {
		return false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	return len(t.values) > 0
}

// Scrub redacts all tainted secret variants from input using vault.ScrubSecrets.
func (t *TabTaintSet) Scrub(input string) (string, int) {
	if t == nil || input == "" {
		return input, 0
	}
	t.mu.RLock()
	vals := append([]string(nil), t.values...)
	t.mu.RUnlock()
	if len(vals) == 0 {
		return input, 0
	}
	return vault.ScrubSecrets(input, vals)
}

// ScrubMap scrubs all values in a string map (e.g., HTTP headers).
func (t *TabTaintSet) ScrubMap(in map[string]string) (map[string]string, int) {
	if len(in) == 0 {
		return nil, 0
	}
	out := make(map[string]string, len(in))
	total := 0
	for k, v := range in {
		lower := strings.ToLower(k)
		if lower == "authorization" || lower == "cookie" || lower == "set-cookie" || lower == "proxy-authorization" {
			out[k] = "[REDACTED:header]"
			continue
		}
		sv, n := t.Scrub(v)
		out[k] = sv
		total += n
	}
	return out, total
}

// CheckOutboundRequest inspects an outbound HTTP request (URL, body, headers)
// for any tainted secret variant sent to a host that does not match that credential's
// allowedDomains via vault.DomainMatchesURL.
func (t *TabTaintSet) CheckOutboundRequest(rawURL, body string, headers map[string]string) (blocked bool, credID, credName, reason string) {
	if t == nil {
		return false, "", "", ""
	}
	t.mu.RLock()
	snapshot := make([]taintedSecret, len(t.secrets))
	copy(snapshot, t.secrets)
	t.mu.RUnlock()

	if len(snapshot) == 0 {
		return false, "", "", ""
	}

	var headerBlob strings.Builder
	for k, v := range headers {
		headerBlob.WriteString(k)
		headerBlob.WriteByte(':')
		headerBlob.WriteString(v)
		headerBlob.WriteByte('\n')
	}
	hStr := headerBlob.String()

	for _, sec := range snapshot {
		// Check if destination host is allowed for this credential.
		if len(sec.allowedDomains) > 0 {
			if _, matched := vault.DomainMatchesURL(sec.allowedDomains, rawURL); matched {
				continue
			}
		}
		// Destination is NOT an allowed domain for this secret: check for exfiltration!
		// Skip ultra-short (<= 2 char) variants in URL/body heuristics to avoid false positives
		// while still catching realistic passwords & 6/8-digit TOTP codes.
		for _, v := range sec.variants {
			if len(v) < 4 {
				continue
			}
			if strings.Contains(rawURL, v) || strings.Contains(body, v) || strings.Contains(hStr, v) {
				return true, sec.credID, sec.credName, "secret_exfiltration_blocked"
			}
		}
	}
	return false, "", "", ""
}

func encodeVariants(raw string) []string {
	seen := make(map[string]struct{}, 8)
	add := func(s string) {
		if s == "" {
			return
		}
		seen[s] = struct{}{}
	}
	candidates := []string{raw}
	if tr := strings.TrimSpace(raw); tr != "" && tr != raw {
		candidates = append(candidates, tr)
	}
	for _, val := range candidates {
		add(val)
		add(url.QueryEscape(val))
		add(url.PathEscape(val))
		add(base64.StdEncoding.EncodeToString([]byte(val)))
		add(base64.RawStdEncoding.EncodeToString([]byte(val)))
		add(base64.URLEncoding.EncodeToString([]byte(val)))
		add(base64.RawURLEncoding.EncodeToString([]byte(val)))
	}
	out := make([]string, 0, len(seen))
	for v := range seen {
		out = append(out, v)
	}
	return out
}
