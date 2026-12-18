package vault

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"hash"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// NormalizeTOTPSeed strips whitespace and hyphens, uppercases, pads unpadded Base32,
// and validates that the seed decodes cleanly.
func NormalizeTOTPSeed(seed string) (string, []byte, error) {
	cleaned := strings.ToUpper(strings.TrimSpace(seed))
	cleaned = strings.ReplaceAll(cleaned, " ", "")
	cleaned = strings.ReplaceAll(cleaned, "\t", "")
	cleaned = strings.ReplaceAll(cleaned, "\r", "")
	cleaned = strings.ReplaceAll(cleaned, "\n", "")
	cleaned = strings.ReplaceAll(cleaned, "-", "")
	if cleaned == "" {
		return "", nil, fmt.Errorf("%w: empty seed", ErrInvalidSeed)
	}

	// Pad to a multiple of 8 characters for standard Base32 decoding.
	trimmed := strings.TrimRight(cleaned, "=")
	if trimmed == "" {
		return "", nil, fmt.Errorf("%w: empty seed", ErrInvalidSeed)
	}
	padded := trimmed
	if rem := len(padded) % 8; rem != 0 {
		padded += strings.Repeat("=", 8-rem)
	}

	key, err := base32.StdEncoding.DecodeString(padded)
	if err != nil || len(key) == 0 {
		return "", nil, fmt.Errorf("%w: not valid Base32", ErrInvalidSeed)
	}
	return trimmed, key, nil
}

// NormalizeTOTPParams applies defaults and validates digits, period, and algorithm.
func NormalizeTOTPParams(digits, period int, algorithm string) (int, int, string, error) {
	if digits == 0 {
		digits = 6
	}
	if digits != 6 && digits != 8 {
		return 0, 0, "", fmt.Errorf("%w: digits must be 6 or 8, got %d", ErrInvalidInput, digits)
	}
	if period == 0 {
		period = 30
	}
	if period < 1 || period > 300 {
		return 0, 0, "", fmt.Errorf("%w: period must be between 1 and 300 seconds, got %d", ErrInvalidInput, period)
	}
	alg := strings.ToUpper(strings.TrimSpace(algorithm))
	if alg == "" {
		alg = "SHA1"
	}
	switch alg {
	case "SHA1", "SHA256", "SHA512":
	default:
		return 0, 0, "", fmt.Errorf("%w: unsupported TOTP algorithm %q", ErrInvalidInput, algorithm)
	}
	return digits, period, alg, nil
}

// GenerateTOTP computes an RFC 6238 TOTP code and the remaining validity seconds
// for the current period at timestamp now.
func GenerateTOTP(seed string, digits, period int, algorithm string, now time.Time) (code string, remainingSec int, err error) {
	_, key, err := NormalizeTOTPSeed(seed)
	if err != nil {
		return "", 0, err
	}
	digits, period, alg, err := NormalizeTOTPParams(digits, period, algorithm)
	if err != nil {
		return "", 0, err
	}

	unixSec := now.Unix()
	period64 := int64(period)
	// Euclidean floor division & modulo so timestamps behave consistently.
	counter := unixSec / period64
	mod := unixSec % period64
	if mod < 0 {
		counter--
		mod += period64
	}
	remainingSec = int(period64 - mod)

	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(counter))

	var hashFn func() hash.Hash
	switch alg {
	case "SHA1":
		hashFn = sha1.New
	case "SHA256":
		hashFn = sha256.New
	case "SHA512":
		hashFn = sha512.New
	}

	mac := hmac.New(hashFn, key)
	mac.Write(buf[:])
	sum := mac.Sum(nil)

	offset := sum[len(sum)-1] & 0x0f
	binaryCode := (uint32(sum[offset])&0x7f)<<24 |
		(uint32(sum[offset+1])&0xff)<<16 |
		(uint32(sum[offset+2])&0xff)<<8 |
		(uint32(sum[offset+3]) & 0xff)

	divisor := uint32(math.Pow10(digits))
	otp := binaryCode % divisor
	return fmt.Sprintf("%0*d", digits, otp), remainingSec, nil
}

// ParseOTPAuthURI parses an otpauth://totp/[Issuer:]Account?secret=...&issuer=...&digits=...&period=...&algorithm=... URI.
func ParseOTPAuthURI(raw string) (OTPAuthParams, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return OTPAuthParams{}, fmt.Errorf("%w: empty URI", ErrInvalidOTPAuth)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return OTPAuthParams{}, fmt.Errorf("%w: %v", ErrInvalidOTPAuth, err)
	}
	if !strings.EqualFold(u.Scheme, "otpauth") {
		return OTPAuthParams{}, fmt.Errorf("%w: scheme must be otpauth", ErrInvalidOTPAuth)
	}
	if !strings.EqualFold(u.Host, "totp") {
		return OTPAuthParams{}, fmt.Errorf("%w: only totp URIs are supported", ErrInvalidOTPAuth)
	}

	label := strings.TrimPrefix(u.Path, "/")
	if unescaped, err := url.PathUnescape(label); err == nil {
		label = unescaped
	}
	label = strings.TrimSpace(label)

	var labelIssuer, account string
	if idx := strings.Index(label, ":"); idx >= 0 {
		labelIssuer = strings.TrimSpace(label[:idx])
		account = strings.TrimSpace(label[idx+1:])
	} else {
		account = label
	}

	q := u.Query()
	rawSecret := q.Get("secret")
	normSeed, _, err := NormalizeTOTPSeed(rawSecret)
	if err != nil {
		return OTPAuthParams{}, fmt.Errorf("%w: %v", ErrInvalidOTPAuth, err)
	}

	issuer := strings.TrimSpace(q.Get("issuer"))
	if issuer == "" {
		issuer = labelIssuer
	}

	digits := 6
	if d := strings.TrimSpace(q.Get("digits")); d != "" {
		n, err := strconv.Atoi(d)
		if err != nil {
			return OTPAuthParams{}, fmt.Errorf("%w: invalid digits %q", ErrInvalidOTPAuth, d)
		}
		digits = n
	}

	period := 30
	if p := strings.TrimSpace(q.Get("period")); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			return OTPAuthParams{}, fmt.Errorf("%w: invalid period %q", ErrInvalidOTPAuth, p)
		}
		period = n
	}

	alg := strings.TrimSpace(q.Get("algorithm"))
	digits, period, alg, err = NormalizeTOTPParams(digits, period, alg)
	if err != nil {
		return OTPAuthParams{}, fmt.Errorf("%w: %v", ErrInvalidOTPAuth, err)
	}

	return OTPAuthParams{
		Issuer:    issuer,
		Account:   account,
		Seed:      normSeed,
		Digits:    digits,
		Period:    period,
		Algorithm: alg,
	}, nil
}
