package vault

import (
	"encoding/base64"
	"net/url"
	"sort"
	"strings"
)

const (
	redactedPlaceholder = "[REDACTED]"
	minScrubSecretLen   = 1
)

// ScrubSecrets redacts every occurrence of any secret in secrets (including raw,
// trimmed, URL/path-escaped, and Base64 std/raw/URL variants) using a single
// left-to-right non-overlapping pass, returning the redacted string and replacement count.
func ScrubSecrets(input string, secrets []string) (string, int) {
	return newScrubber(secrets).scrub(input)
}

type scrubber struct {
	variants []string
}

func newScrubber(secrets []string) *scrubber {
	seen := make(map[string]struct{}, len(secrets)*6)
	add := func(v string) {
		if len(v) < minScrubSecretLen {
			return
		}
		if _, ok := seen[v]; !ok {
			seen[v] = struct{}{}
		}
	}

	for _, raw := range secrets {
		if raw == "" {
			continue
		}
		candidates := []string{raw}
		if trimmed := strings.TrimSpace(raw); trimmed != "" && trimmed != raw {
			candidates = append(candidates, trimmed)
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
	}

	variants := make([]string, 0, len(seen))
	for v := range seen {
		variants = append(variants, v)
	}
	// Sort longest-first so ties at the same offset prefer the longest variant.
	sort.Slice(variants, func(i, j int) bool {
		if len(variants[i]) != len(variants[j]) {
			return len(variants[i]) > len(variants[j])
		}
		return variants[i] < variants[j]
	})

	return &scrubber{variants: variants}
}

// scrub performs a single left-to-right non-overlapping pass over input, preferring
// the earliest match and longest variant on ties, without ever re-scanning emitted
// [REDACTED] placeholders.
func (s *scrubber) scrub(input string) (string, int) {
	if s == nil || len(s.variants) == 0 || input == "" {
		return input, 0
	}

	var (
		b     strings.Builder
		pos   int
		total int
	)

	for pos < len(input) {
		bestIdx := -1
		bestLen := 0
		rem := input[pos:]
		for _, variant := range s.variants {
			idx := strings.Index(rem, variant)
			if idx < 0 {
				continue
			}
			// Because variants are sorted longest-first, strict '<' keeps the longest match on ties.
			if bestIdx < 0 || idx < bestIdx {
				bestIdx = idx
				bestLen = len(variant)
				if bestIdx == 0 {
					break
				}
			}
		}
		if bestIdx < 0 {
			if total == 0 {
				return input, 0
			}
			b.WriteString(rem)
			break
		}
		if total == 0 {
			b.Grow(len(input))
		}
		b.WriteString(rem[:bestIdx])
		b.WriteString(redactedPlaceholder)
		pos += bestIdx + bestLen
		total++
	}

	if total == 0 {
		return input, 0
	}
	return b.String(), total
}
