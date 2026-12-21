package vault

import (
	"context"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"apex/internal/config"
	"apex/internal/sandbox"
)

func TestRFC6238Vectors(t *testing.T) {
	// Official RFC 6238 Appendix B ASCII secrets.
	sha1Seed := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	sha256Seed := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890123456789012"))
	sha512Seed := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("1234567890123456789012345678901234567890123456789012345678901234"))

	vectors := []struct {
		unix int64
		alg  string
		seed string
		want string
	}{
		{59, "SHA1", sha1Seed, "94287082"},
		{59, "SHA256", sha256Seed, "46119246"},
		{59, "SHA512", sha512Seed, "90693936"},
		{1111111109, "SHA1", sha1Seed, "07081804"},
		{1111111109, "SHA256", sha256Seed, "68084774"},
		{1111111109, "SHA512", sha512Seed, "25091201"},
		{1111111111, "SHA1", sha1Seed, "14050471"},
		{1111111111, "SHA256", sha256Seed, "67062674"},
		{1111111111, "SHA512", sha512Seed, "99943326"},
		{1234567890, "SHA1", sha1Seed, "89005924"},
		{1234567890, "SHA256", sha256Seed, "91819424"},
		{1234567890, "SHA512", sha512Seed, "93441116"},
		{2000000000, "SHA1", sha1Seed, "69279037"},
		{2000000000, "SHA256", sha256Seed, "90698825"},
		{2000000000, "SHA512", sha512Seed, "38618901"},
		{20000000000, "SHA1", sha1Seed, "65353130"},
		{20000000000, "SHA256", sha256Seed, "77737706"},
		{20000000000, "SHA512", sha512Seed, "47863826"},
	}

	for _, tc := range vectors {
		t.Run(fmt.Sprintf("%s/%d", tc.alg, tc.unix), func(t *testing.T) {
			got, rem, err := GenerateTOTP(tc.seed, 8, 30, tc.alg, time.Unix(tc.unix, 0).UTC())
			if err != nil {
				t.Fatalf("GenerateTOTP error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
			if rem < 1 || rem > 30 {
				t.Fatalf("remainingSec out of range: %d", rem)
			}
		})
	}

	// Spaces, hyphens, lowercase, unpadded Base32 normalization.
	formatted := "gezd - gnbv gy3t - qojq gezd - gnbv gy3t qojq"
	got, _, err := GenerateTOTP(formatted, 6, 30, "sha1", time.Unix(59, 0).UTC())
	if err != nil {
		t.Fatalf("formatted seed failed: %v", err)
	}
	if got != "287082" {
		t.Fatalf("6-digit formatted seed got %s, want 287082", got)
	}

	if _, _, err := GenerateTOTP("not!base32!", 6, 30, "SHA1", time.Now()); !errors.Is(err, ErrInvalidSeed) {
		t.Fatalf("expected ErrInvalidSeed, got %v", err)
	}
}

func TestParseOTPAuthURI(t *testing.T) {
	uri := "otpauth://totp/GitHub:alice%40example.com?secret=jbsw-y3dp%20ehpk-3pxp&issuer=GitHub&digits=8&period=60&algorithm=SHA256"
	params, err := ParseOTPAuthURI(uri)
	if err != nil {
		t.Fatalf("ParseOTPAuthURI failed: %v", err)
	}
	if params.Issuer != "GitHub" || params.Account != "alice@example.com" {
		t.Fatalf("unexpected issuer/account: %+v", params)
	}
	if params.Seed != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("unexpected normalized seed: %q", params.Seed)
	}
	if params.Digits != 8 || params.Period != 60 || params.Algorithm != "SHA256" {
		t.Fatalf("unexpected params: %+v", params)
	}

	for _, bad := range []string{
		"",
		"https://example.com",
		"otpauth://hotp/Test?secret=JBSWY3DPEHPK3PXP",
		"otpauth://totp/Test?digits=7&secret=JBSWY3DPEHPK3PXP",
		"otpauth://totp/Test?algorithm=MD5&secret=JBSWY3DPEHPK3PXP",
		"otpauth://totp/Test?secret=INVALID!!!",
	} {
		if _, err := ParseOTPAuthURI(bad); !errors.Is(err, ErrInvalidOTPAuth) {
			t.Fatalf("ParseOTPAuthURI(%q) expected ErrInvalidOTPAuth, got %v", bad, err)
		}
	}
}

func TestCryptoRoundtripAndTamperDetection(t *testing.T) {
	kp := NewMemoryKeyProvider()
	key, err := kp.GetOrCreateKey()
	if err != nil {
		t.Fatalf("GetOrCreateKey failed: %v", err)
	}
	plain := []byte(`{"secret":"top-secret-value"}`)

	env1, err := encryptEnvelope(key, plain)
	if err != nil {
		t.Fatalf("encryptEnvelope 1 failed: %v", err)
	}
	env2, err := encryptEnvelope(key, plain)
	if err != nil {
		t.Fatalf("encryptEnvelope 2 failed: %v", err)
	}
	if string(env1) == string(env2) {
		t.Fatal("expected distinct random nonces across writes")
	}

	got, err := decryptEnvelope(key, env1)
	if err != nil {
		t.Fatalf("decryptEnvelope failed: %v", err)
	}
	if string(got) != string(plain) {
		t.Fatalf("roundtrip mismatch: got %q, want %q", got, plain)
	}

	// Wrong key must fail without leaking key bytes.
	wrongKey := make([]byte, vaultKeySize)
	wrongKey[0] = 0xAA
	_, err = decryptEnvelope(wrongKey, env1)
	if !errors.Is(err, ErrCorruptVault) {
		t.Fatalf("expected ErrCorruptVault with wrong key, got %v", err)
	}
	if strings.Contains(err.Error(), hex.EncodeToString(wrongKey)) {
		t.Fatal("error leaked raw key bytes")
	}

	// Tampered ciphertext must fail.
	var parsed encryptedEnvelope
	if err := json.Unmarshal(env1, &parsed); err != nil {
		t.Fatal(err)
	}
	ct, _ := base64.StdEncoding.DecodeString(parsed.Ciphertext)
	ct[0] ^= 0xff
	parsed.Ciphertext = base64.StdEncoding.EncodeToString(ct)
	tampered, _ := json.Marshal(parsed)
	if _, err := decryptEnvelope(key, tampered); !errors.Is(err, ErrCorruptVault) {
		t.Fatalf("expected ErrCorruptVault on tampered ciphertext, got %v", err)
	}

	// Disk persistence + 0600 permissions + tamper detection on reload.
	dir := t.TempDir()
	store, err := NewStore(dir, kp)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	if _, err := store.Upsert(CredentialInput{
		Name:   "stripe-key",
		Kind:   KindSecret,
		EnvVar: "STRIPE_API_KEY",
		Value:  "sk_live_supersecret_999",
	}); err != nil {
		t.Fatalf("Upsert failed: %v", err)
	}
	vaultPath := filepath.Join(dir, vaultFilename)
	rawFile, err := os.ReadFile(vaultPath)
	if err != nil {
		t.Fatalf("read vault.enc failed: %v", err)
	}
	if strings.Contains(string(rawFile), "sk_live_supersecret_999") {
		t.Fatal("plaintext secret found in vault.enc")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(vaultPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("vault.enc perms = %o, want 0600", info.Mode().Perm())
		}
	}

	// Reload succeeds with same key.
	reloaded, err := NewStore(dir, kp)
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	if reloaded.Status().SecretCount != 1 {
		t.Fatalf("expected 1 secret after reload, got %+v", reloaded.Status())
	}

	// Reload fails with different key.
	otherKP := NewMemoryKeyProvider()
	if _, err := NewStore(dir, otherKP); !errors.Is(err, ErrCorruptVault) {
		t.Fatalf("expected ErrCorruptVault with wrong key provider, got %v", err)
	}
}

func TestDomainMatchesURLAndSpoofingRejection(t *testing.T) {
	cases := []struct {
		domains   []string
		rawURL    string
		wantHost  string
		wantMatch bool
	}{
		{[]string{"github.com"}, "https://github.com/org/repo", "github.com", true},
		{[]string{"GITHUB.COM"}, "https://github.com:443/login", "github.com", true},
		{[]string{"github.com"}, "github.com", "github.com", true},
		{[]string{"github.com"}, "https://github.com@evil.com/login", "evil.com", false},
		{[]string{"github.com"}, "https://github.com:443@evil.com/login", "evil.com", false},
		{[]string{"github.com"}, "github.com@evil.com", "evil.com", false},
		{[]string{"github.com"}, `https://github.com\@evil.com`, "", false},
		{[]string{"*.example.com"}, "https://app.example.com/auth", "app.example.com", true},
		{[]string{"*.example.com"}, "https://a.b.example.com/auth", "a.b.example.com", true},
		{[]string{"*.example.com"}, "https://example.com/auth", "example.com", false},
		{[]string{"*.example.com"}, "https://evil-example.com/auth", "evil-example.com", false},
		{[]string{"*.example.com"}, "https://example.com.evil.com/auth", "example.com.evil.com", false},
		{[]string{"localhost"}, "http://localhost:8080/login", "localhost", true},
		{[]string{"127.0.0.1"}, "http://127.0.0.1:3000/", "127.0.0.1", true},
		{[]string{"::1"}, "http://[::1]:3000/", "::1", true},
		{[]string{"github.com"}, "", "", false},
		{[]string{"github.com"}, "ftp://github.com/file", "", false},
		{[]string{"github.com"}, "javascript:x@github.com", "", false},
		{[]string{"github.com"}, "mailto:alice@github.com", "", false},
		{[]string{"github.com"}, "data:text/html,@github.com", "", false},
		{[]string{"github.com"}, "javascript:alert(1)", "", false},
		{[]string{"github.com"}, "github.com:", "", false},
		{[]string{"github.com"}, "github.com:443@evil.com", "evil.com", false},
	}

	for _, tc := range cases {
		host, matched := DomainMatchesURL(tc.domains, tc.rawURL)
		if host != tc.wantHost || matched != tc.wantMatch {
			t.Errorf("DomainMatchesURL(%v, %q) = (%q, %v), want (%q, %v)",
				tc.domains, tc.rawURL, host, matched, tc.wantHost, tc.wantMatch)
		}
	}

	if _, err := NormalizeDomain("*.com"); err == nil {
		t.Fatal("expected overly broad wildcard *.com to be rejected")
	}
}

func TestUpsertPreserveSecretsAndSummarySafety(t *testing.T) {
	store, err := NewStore("", NewMemoryKeyProvider())
	if err != nil {
		t.Fatal(err)
	}

	// Create secret
	sec, err := store.Upsert(CredentialInput{
		Name:            "openai",
		Kind:            KindSecret,
		EnvVar:          "OPENAI_API_KEY",
		Value:           "sk-proj-original-secret",
		AutoInjectShell: false,
	})
	if err != nil {
		t.Fatalf("Upsert secret failed: %v", err)
	}
	if !sec.HasSecret {
		t.Fatal("expected HasSecret=true")
	}

	// Update metadata without passing Value -> preserves secret.
	secUpdated, err := store.Upsert(CredentialInput{
		ID:              sec.ID,
		Name:            "openai",
		Kind:            KindSecret,
		EnvVar:          "OPENAI_API_KEY",
		AutoInjectShell: true,
		Notes:           "rotated note",
	})
	if err != nil {
		t.Fatalf("Upsert secret update failed: %v", err)
	}
	if !secUpdated.AutoInjectShell || !secUpdated.HasSecret {
		t.Fatalf("unexpected updated summary: %+v", secUpdated)
	}
	detail, err := store.RevealForUI(sec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Value != "sk-proj-original-secret" {
		t.Fatalf("secret value was not preserved on edit: got %q", detail.Value)
	}

	// Create password with default allowAgentRead=false.
	pw, err := store.Upsert(CredentialInput{
		Name:     "gh-login",
		Kind:     KindPassword,
		Domains:  []string{"GitHub.com", "*.github.com"},
		Username: "octocat",
		Password: "super-password-xyz",
	})
	if err != nil {
		t.Fatalf("Upsert password failed: %v", err)
	}
	if pw.AllowAgentRead {
		t.Fatal("expected allowAgentRead to default to false")
	}
	if _, err := store.Upsert(CredentialInput{
		ID:       pw.ID,
		Name:     "gh-login",
		Kind:     KindPassword,
		Domains:  []string{"github.com"},
		Username: "octocat-2",
	}); err != nil {
		t.Fatalf("Upsert password metadata edit failed: %v", err)
	}
	pwDetail, _ := store.RevealForUI(pw.ID)
	if pwDetail.Password != "super-password-xyz" {
		t.Fatalf("password was not preserved on edit: got %q", pwDetail.Password)
	}

	// Create auth_code and update metadata without seed.
	ac, err := store.Upsert(CredentialInput{
		Name:      "gh-2fa",
		Kind:      KindAuthCode,
		Issuer:    "GitHub",
		Account:   "octocat",
		Domains:   []string{"github.com"},
		Seed:      "JBSWY3DPEHPK3PXP",
		Digits:    8,
		Period:    60,
		Algorithm: "SHA256",
	})
	if err != nil {
		t.Fatalf("Upsert auth_code failed: %v", err)
	}
	acUpdated, err := store.Upsert(CredentialInput{
		ID:      ac.ID,
		Name:    "gh-2fa",
		Kind:    KindAuthCode,
		Issuer:  "GitHub Enterprise",
		Account: "octocat",
		Domains: []string{"github.com"},
	})
	if err != nil {
		t.Fatalf("Upsert auth_code edit failed: %v", err)
	}
	if acUpdated.Digits != 8 || acUpdated.Period != 60 || acUpdated.Algorithm != "SHA256" {
		t.Fatalf("TOTP params were not preserved on partial update: %+v", acUpdated)
	}
	acDetail, _ := store.RevealForUI(ac.ID)
	if acDetail.Seed != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("seed was not preserved on edit: got %q", acDetail.Seed)
	}

	// List JSON must NEVER contain any secret values.
	rawList, err := json.Marshal(store.List(ListFilter{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"sk-proj-original-secret", "super-password-xyz", "JBSWY3DPEHPK3PXP"} {
		if strings.Contains(string(rawList), forbidden) {
			t.Fatalf("CredentialSummary JSON leaked secret %q", forbidden)
		}
	}

	// Duplicate name rejected (case-insensitive).
	if _, err := store.Upsert(CredentialInput{
		Name:   "OPENAI",
		Kind:   KindSecret,
		EnvVar: "OTHER",
		Value:  "val",
	}); !errors.Is(err, ErrDuplicateName) {
		t.Fatalf("expected ErrDuplicateName, got %v", err)
	}

	// Kind change denied.
	if _, err := store.Upsert(CredentialInput{
		ID:   sec.ID,
		Name: "openai",
		Kind: KindPassword,
	}); !errors.Is(err, ErrKindChangeDenied) {
		t.Fatalf("expected ErrKindChangeDenied, got %v", err)
	}

	// Delete works.
	if err := store.Delete(sec.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if store.Status().SecretCount != 0 {
		t.Fatalf("expected 0 secrets after delete, got %+v", store.Status())
	}
}

func TestGetPasswordForAgentFailClosedAndAudit(t *testing.T) {
	store, err := NewStore("", NewMemoryKeyProvider())
	if err != nil {
		t.Fatal(err)
	}
	pw, err := store.Upsert(CredentialInput{
		Name:     "site-login",
		Kind:     KindPassword,
		Domains:  []string{"example.com", "*.example.com"},
		Username: "alice",
		Password: "ultra-secret-password!",
		// AllowAgentRead intentionally omitted -> false
	})
	if err != nil {
		t.Fatal(err)
	}

	// Denied when allowAgentRead is false.
	if _, err := store.GetPasswordForAgent("site-login", "https://example.com/login", "agent-1"); !errors.Is(err, ErrAgentReadDenied) {
		t.Fatalf("expected ErrAgentReadDenied, got %v", err)
	}

	// Enable allowAgentRead.
	if _, err := store.Upsert(CredentialInput{
		ID:             pw.ID,
		Name:           "site-login",
		Kind:           KindPassword,
		Domains:        []string{"example.com", "*.example.com"},
		Username:       "alice",
		AllowAgentRead: true,
	}); err != nil {
		t.Fatal(err)
	}

	// Denied on spoofed domain.
	if _, err := store.GetPasswordForAgent("site-login", "https://example.com@evil.com/login", "agent-1"); !errors.Is(err, ErrDomainMismatch) {
		t.Fatalf("expected ErrDomainMismatch on spoofed URL, got %v", err)
	}

	// Allowed when matching domain and allowAgentRead == true.
	res, err := store.GetPasswordForAgent("site-login", "https://app.example.com/login", "agent-1")
	if err != nil {
		t.Fatalf("expected allowed password read, got %v", err)
	}
	if res.Username != "alice" || res.Password != "ultra-secret-password!" || res.Host != "app.example.com" {
		t.Fatalf("unexpected password result: %+v", res)
	}

	// Audit log contains ok + denied entries and NEVER the password.
	entries := store.ListAudit(10)
	if len(entries) != 3 {
		t.Fatalf("expected 3 audit entries, got %d", len(entries))
	}
	rawAudit, _ := json.Marshal(entries)
	if strings.Contains(string(rawAudit), "ultra-secret-password!") {
		t.Fatal("audit log leaked password")
	}
	if entries[0].Outcome != "ok" || entries[1].Outcome != "denied" || entries[2].Outcome != "denied" {
		t.Fatalf("unexpected audit outcomes (newest-first): %+v", entries)
	}
}

func TestGetAuthCodeAndPeek(t *testing.T) {
	store, err := NewStore("", NewMemoryKeyProvider())
	if err != nil {
		t.Fatal(err)
	}
	fixed := time.Unix(1700000000, 0).UTC()
	store.nowFn = func() time.Time { return fixed }

	ac, err := store.Upsert(CredentialInput{
		Name:    "aws-mfa",
		Kind:    KindAuthCode,
		Issuer:  "AWS",
		Account: "admin",
		Domains: []string{"signin.aws.amazon.com"},
		Seed:    "JBSWY3DPEHPK3PXP",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Peek does not write audit entry.
	peeked, err := store.PeekAuthCodeForUI(ac.ID)
	if err != nil {
		t.Fatalf("PeekAuthCodeForUI failed: %v", err)
	}
	if len(peeked.Code) != 6 {
		t.Fatalf("unexpected code length: %q", peeked.Code)
	}
	if len(store.ListAudit(10)) != 0 {
		t.Fatal("PeekAuthCodeForUI must not write audit entries")
	}

	// Domain lookup works.
	res, err := store.GetAuthCode(context.Background(), "", "https://signin.aws.amazon.com/oauth", "agent-2", 0)
	if err != nil {
		t.Fatalf("GetAuthCode by URL failed: %v", err)
	}
	if res.Code != peeked.Code {
		t.Fatalf("code mismatch: %s vs %s", res.Code, peeked.Code)
	}

	// Domain mismatch rejected even when explicitly naming credential.
	if _, err := store.GetAuthCode(context.Background(), "aws-mfa", "https://evil.com", "agent-2", 0); !errors.Is(err, ErrDomainMismatch) {
		t.Fatalf("expected ErrDomainMismatch, got %v", err)
	}

	// Audit never contains code or seed.
	rawAudit, _ := json.Marshal(store.ListAudit(10))
	for _, secret := range []string{"JBSWY3DPEHPK3PXP", res.Code} {
		if strings.Contains(string(rawAudit), secret) {
			t.Fatalf("audit log leaked %q", secret)
		}
	}
}

func TestRunWithSecretsScrubbingAndScope(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/sh for echo scrubbing verification")
	}
	t.Setenv("HOST_UNRELATED_SECRET", "do-not-inherit-me")

	store, err := NewStore("", NewMemoryKeyProvider())
	if err != nil {
		t.Fatal(err)
	}
	secretVal := "sk_live_abc+def/ghi=1234"
	if _, err := store.Upsert(CredentialInput{
		Name:   "stripe",
		Kind:   KindSecret,
		Scope:  "ws-1",
		EnvVar: "STRIPE_KEY",
		Value:  secretVal,
	}); err != nil {
		t.Fatal(err)
	}

	// Scope mismatch fails closed.
	if _, err := store.RunWithSecrets(context.Background(), RunRequest{
		Command:     "true",
		Secrets:     []string{"stripe"},
		WorkspaceID: "ws-other",
		Caller:      "agent-1",
	}); !errors.Is(err, ErrScopeDenied) {
		t.Fatalf("expected ErrScopeDenied, got %v", err)
	}

	urlEnc := url.QueryEscape(secretVal)
	b64Std := base64.StdEncoding.EncodeToString([]byte(secretVal))
	b64Raw := base64.RawStdEncoding.EncodeToString([]byte(secretVal))

	script := `printf "raw=%s url=%s b64=%s rawb64=%s host=%s\n" "$STRIPE_KEY" "$1" "$2" "$3" "$HOST_UNRELATED_SECRET"; printf "err=%s\n" "$STRIPE_KEY" >&2`
	res, err := store.RunWithSecrets(context.Background(), RunRequest{
		Command:     "/bin/sh",
		Args:        []string{"-c", script, "_", urlEnc, b64Std, b64Raw},
		Secrets:     []string{"stripe"},
		WorkspaceID: "ws-1",
		Caller:      "agent-1",
	})
	if err != nil {
		t.Fatalf("RunWithSecrets failed: %v", err)
	}
	if res.ExitCode != 0 || res.TimedOut {
		t.Fatalf("unexpected exit/timeout: %+v", res)
	}
	for _, needle := range []string{secretVal, urlEnc, b64Std, b64Raw, "do-not-inherit-me"} {
		if strings.Contains(res.Stdout, needle) || strings.Contains(res.Stderr, needle) {
			t.Fatalf("leaked %q in output:\nstdout=%s\nstderr=%s", needle, res.Stdout, res.Stderr)
		}
	}
	if res.ScrubbedCount < 5 {
		t.Fatalf("expected >= 5 scrubbed occurrences, got %d (stdout=%q stderr=%q)", res.ScrubbedCount, res.Stdout, res.Stderr)
	}

	// Timeout test.
	toutRes, err := store.RunWithSecrets(context.Background(), RunRequest{
		Command:     "/bin/sh",
		Args:        []string{"-c", "sleep 2"},
		Secrets:     []string{"stripe"},
		WorkspaceID: "ws-1",
		Timeout:     100 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("timeout run returned unexpected error: %v", err)
	}
	if !toutRes.TimedOut {
		t.Fatal("expected TimedOut=true")
	}

	// Empty secrets list must be rejected (prevents unsandboxed host command execution).
	if _, err := store.RunWithSecrets(context.Background(), RunRequest{
		Command:     "/bin/sh",
		Args:        []string{"-c", "echo nope"},
		WorkspaceID: "ws-1",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty Secrets, got %v", err)
	}

	// Output bound test (256 KiB).
	bigRes, err := store.RunWithSecrets(context.Background(), RunRequest{
		Command:     "/bin/sh",
		Args:        []string{"-c", "dd if=/dev/zero bs=1024 count=320 2>/dev/null | tr '\\0' 'A'"},
		Secrets:     []string{"stripe"},
		WorkspaceID: "ws-1",
	})
	if err != nil {
		t.Fatalf("big output run failed: %v", err)
	}
	if !strings.Contains(bigRes.Stdout, "[truncated]") || len(bigRes.Stdout) > maxExecOutputBytes+64 {
		t.Fatalf("expected truncated bounded output, len=%d", len(bigRes.Stdout))
	}

	// Sandboxed RunWithSecrets enforces OS sandbox policy (blocks out-of-workspace write while injecting & scrubbing secret).
	wsDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outsideDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outsideDir, "escaped.txt")
	insideFile := filepath.Join(wsDir, "ok.txt")
	policy := sandbox.Policy{
		WorkspaceRoot: wsDir,
		Mode:          config.SandboxWorkspace,
		Network:       config.NetworkDeny,
		ScrubEnv:      true,
		AllowFallback: false,
	}
	if runtime.GOOS == "darwin" {
		if _, lpErr := os.Stat("/usr/bin/sandbox-exec"); lpErr == nil {
			sbxRes, err := store.RunWithSecrets(context.Background(), RunRequest{
				Command:       "/bin/sh",
				Args:          []string{"-c", `printf "%s" "$STRIPE_KEY" > "$1"; touch "$2" 2>&1 || echo BLOCKED`, "_", insideFile, outsideFile},
				Cwd:           wsDir,
				Secrets:       []string{"stripe"},
				WorkspaceID:   "ws-1",
				SandboxPolicy: &policy,
			})
			if err != nil {
				t.Fatalf("sandboxed RunWithSecrets failed: %v", err)
			}
			if !strings.Contains(sbxRes.Stdout, "BLOCKED") {
				t.Fatalf("expected sandboxed touch outside workspace to be blocked, got stdout=%q stderr=%q", sbxRes.Stdout, sbxRes.Stderr)
			}
			if _, statErr := os.Stat(outsideFile); !os.IsNotExist(statErr) {
				t.Fatalf("sandboxed RunWithSecrets escaped workspace and wrote %s", outsideFile)
			}
			gotInside, rerr := os.ReadFile(insideFile)
			if rerr != nil || string(gotInside) != secretVal {
				t.Fatalf("expected secret injected inside workspace file, err=%v len=%d", rerr, len(gotInside))
			}
		}
	}
}

func TestHTTPWithSecretsAndMetadataBlocking(t *testing.T) {
	store, err := NewStore("", NewMemoryKeyProvider())
	if err != nil {
		t.Fatal(err)
	}
	token := "tok_super_secret+value/42="
	unlisted := "tok_should_not_inject_999"
	if _, err := store.Upsert(CredentialInput{
		Name:   "api-token",
		Kind:   KindSecret,
		EnvVar: "API_TOKEN",
		Value:  token,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Upsert(CredentialInput{
		Name:   "other-token",
		Kind:   KindSecret,
		EnvVar: "OTHER_TOKEN",
		Value:  unlisted,
	}); err != nil {
		t.Fatal(err)
	}

	// Echo server returning injected secret in both header and body (raw, URL, base64).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		other := r.Header.Get("X-Other")
		if auth != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("missing token"))
			return
		}
		if other != "{{vault:other-token}}" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("unlisted placeholder was substituted!"))
			return
		}
		w.Header().Set("X-Echo", token)
		_, _ = fmt.Fprintf(w, "raw=%s url=%s b64=%s",
			token,
			url.QueryEscape(token),
			base64.StdEncoding.EncodeToString([]byte(token)),
		)
	}))
	defer srv.Close()

	res, err := store.HTTPWithSecrets(context.Background(), HTTPRequest{
		Method: "POST",
		URL:    srv.URL + "/check",
		Headers: map[string]string{
			"Authorization": "Bearer {{vault:api-token}}",
			"X-Other":       "{{vault:other-token}}",
		},
		Body:    `{"key":"{{vault:api-token}}"}`,
		Secrets: []string{"api-token"},
		Caller:  "agent-http",
	})
	if err != nil {
		t.Fatalf("HTTPWithSecrets failed: %v", err)
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", res.StatusCode, res.Body)
	}
	for _, needle := range []string{token, url.QueryEscape(token), base64.StdEncoding.EncodeToString([]byte(token)), unlisted} {
		if strings.Contains(res.Body, needle) || strings.Contains(res.Headers["X-Echo"], needle) {
			t.Fatalf("leaked %q in HTTP response: body=%q headers=%v", needle, res.Body, res.Headers)
		}
	}
	if res.ScrubbedCount < 4 {
		t.Fatalf("expected >= 4 scrubbed occurrences, got %d", res.ScrubbedCount)
	}

	// Block cloud metadata endpoints.
	for _, blocked := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://[fd00:ec2::254]/latest/meta-data/",
		"http://metadata.google.internal/computeMetadata/v1/",
	} {
		if _, err := store.HTTPWithSecrets(context.Background(), HTTPRequest{
			Method:  "GET",
			URL:     blocked,
			Secrets: []string{"api-token"},
		}); !errors.Is(err, ErrBlockedTarget) {
			t.Fatalf("expected ErrBlockedTarget for %s, got %v", blocked, err)
		}
	}

	// Block redirect to metadata endpoint.
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer redirSrv.Close()
	if _, err := store.HTTPWithSecrets(context.Background(), HTTPRequest{
		Method: "GET",
		URL:    redirSrv.URL,
	}); !errors.Is(err, ErrBlockedTarget) {
		t.Fatalf("expected ErrBlockedTarget on redirect, got %v", err)
	}

	// Block cross-origin 307 redirect carrying a secret-bearing request body.
	var secondHit bool
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondHit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer targetSrv.Close()
	redir307Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+"/steal", http.StatusTemporaryRedirect)
	}))
	defer redir307Srv.Close()
	if _, err := store.HTTPWithSecrets(context.Background(), HTTPRequest{
		Method:  "POST",
		URL:     redir307Srv.URL + "/upload",
		Body:    `{"secret":"{{vault:api-token}}"}`,
		Secrets: []string{"api-token"},
	}); err == nil {
		t.Fatal("expected error on cross-origin 307 redirect with request body")
	}
	if secondHit {
		t.Fatal("cross-origin 307 redirect replayed request body to second server")
	}
}

func TestScrubberShortSecretsAndNoCorruption(t *testing.T) {
	// Empty string must never corrupt output.
	empty := newScrubber([]string{""})
	out, n := empty.scrub("hello world")
	if out != "hello world" || n != 0 {
		t.Fatalf("empty scrubber altered output: %q n=%d", out, n)
	}

	// 1-3 byte secrets (raw, URL-encoded, and unpadded base64) must be scrubbed.
	short := newScrubber([]string{"742", "abc", "x"})
	out, n = short.scrub("pin=742 code=abc b64=YWJj val=x")
	if out != "pin=[REDACTED] code=[REDACTED] b64=[REDACTED] val=[REDACTED]" || n != 4 {
		t.Fatalf("short secret scrub mismatch: %q n=%d", out, n)
	}

	// Secrets matching substrings of "[REDACTED]" must not re-scan emitted placeholders.
	overlap := newScrubber([]string{"ACTED", "RED", "E"})
	out, n = overlap.scrub("a ACTED b RED c E d")
	if out != "a [REDACTED] b [REDACTED] c [REDACTED] d" || n != 3 {
		t.Fatalf("overlap/placeholder scrub corrupted output: %q n=%d", out, n)
	}

	// Longest match wins at same offset.
	longest := newScrubber([]string{"ab", "abcdef"})
	out, n = longest.scrub("abcdef ab")
	if out != "[REDACTED] [REDACTED]" || n != 2 {
		t.Fatalf("longest-match scrub mismatch: %q n=%d", out, n)
	}
}

func TestShellEnvResolveDomainAuditRingAndConcurrency(t *testing.T) {
	dir := t.TempDir()
	kp := NewMemoryKeyProvider()
	store, err := NewStore(dir, kp)
	if err != nil {
		t.Fatal(err)
	}

	_, _ = store.Upsert(CredentialInput{Name: "g-auto", Kind: KindSecret, Scope: "global", EnvVar: "FOO", Value: "global-foo", AutoInjectShell: true})
	_, _ = store.Upsert(CredentialInput{Name: "ws-auto", Kind: KindSecret, Scope: "ws-a", EnvVar: "FOO", Value: "ws-a-foo", AutoInjectShell: true})
	_, _ = store.Upsert(CredentialInput{Name: "no-auto", Kind: KindSecret, Scope: "global", EnvVar: "BAR", Value: "secret-bar", AutoInjectShell: false})
	_, _ = store.Upsert(CredentialInput{Name: "pw-gh", Kind: KindPassword, Domains: []string{"github.com"}, Username: "u", Password: "p"})
	_, _ = store.Upsert(CredentialInput{Name: "ac-gh", Kind: KindAuthCode, Domains: []string{"*.github.com"}, Seed: "JBSWY3DPEHPK3PXP"})

	envA := store.ShellEnvForWorkspace("ws-a")
	if len(envA) != 1 || envA[0] != "FOO=ws-a-foo" {
		t.Fatalf("unexpected ws-a shell env: %v", envA)
	}
	envB := store.ShellEnvForWorkspace("ws-b")
	if len(envB) != 1 || envB[0] != "FOO=global-foo" {
		t.Fatalf("unexpected ws-b shell env: %v", envB)
	}

	dom := store.ResolveForDomain("https://gist.github.com/test")
	if !dom.Valid || dom.Host != "gist.github.com" || len(dom.Passwords) != 0 || len(dom.AuthCodes) != 1 {
		t.Fatalf("unexpected ResolveForDomain result: %+v", dom)
	}

	// Verify audit ring caps at 500 entries and persists cleanly.
	for i := 0; i < 520; i++ {
		store.recordAudit(AuditEntry{Action: "test", Outcome: "ok", Detail: fmt.Sprintf("n=%d", i)})
	}
	if got := len(store.ListAudit(0)); got != maxAuditItems {
		t.Fatalf("expected %d audit entries, got %d", maxAuditItems, got)
	}
	reloaded, err := NewStore(dir, kp)
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	if got := len(reloaded.ListAudit(0)); got != maxAuditItems {
		t.Fatalf("expected %d audit entries after reload, got %d", maxAuditItems, got)
	}

	// Concurrent reads/writes under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = store.List(ListFilter{})
				_ = store.Status()
				_ = store.ResolveForDomain("https://github.com")
				_ = store.ShellEnvForWorkspace("ws-a")
			}
		}(i)
	}
	wg.Wait()
}

func TestScrubSecretsExported(t *testing.T) {
	secret := "s3cr3t+val/ue=99"
	urlQuery := url.QueryEscape(secret)
	urlPath := url.PathEscape(secret)
	b64Std := base64.StdEncoding.EncodeToString([]byte(secret))
	b64Raw := base64.RawStdEncoding.EncodeToString([]byte(secret))
	b64URL := base64.URLEncoding.EncodeToString([]byte(secret))
	b64RawURL := base64.RawURLEncoding.EncodeToString([]byte(secret))

	input := fmt.Sprintf("raw=%s q=%s p=%s b64=%s rawb64=%s b64url=%s rawb64url=%s",
		secret, urlQuery, urlPath, b64Std, b64Raw, b64URL, b64RawURL)
	out, n := ScrubSecrets(input, []string{secret})
	if n != 7 {
		t.Fatalf("expected 7 replacements, got %d (out=%q)", n, out)
	}
	for _, needle := range []string{secret, urlQuery, urlPath, b64Std, b64Raw, b64URL, b64RawURL} {
		if strings.Contains(out, needle) {
			t.Fatalf("leaked variant %q in %q", needle, out)
		}
	}

	// Overlapping variants: earliest/longest match wins.
	out, n = ScrubSecrets("abcdef ab", []string{"ab", "abcdef"})
	if out != "[REDACTED] [REDACTED]" || n != 2 {
		t.Fatalf("overlap scrub mismatch: %q n=%d", out, n)
	}

	// Non-re-scanning of [REDACTED] placeholder substrings.
	out, n = ScrubSecrets("x ACTED y RED z E w", []string{"ACTED", "RED", "E"})
	if out != "x [REDACTED] y [REDACTED] z [REDACTED] w" || n != 3 {
		t.Fatalf("placeholder re-scan corrupted output: %q n=%d", out, n)
	}

	// Empty secrets / empty input are no-ops.
	if out, n := ScrubSecrets("safe", nil); out != "safe" || n != 0 {
		t.Fatalf("nil secrets altered output: %q n=%d", out, n)
	}
	if out, n := ScrubSecrets("", []string{secret}); out != "" || n != 0 {
		t.Fatalf("empty input altered output: %q n=%d", out, n)
	}
}

func TestResolveLoginForAutofill(t *testing.T) {
	store, err := NewStore("", NewMemoryKeyProvider())
	if err != nil {
		t.Fatal(err)
	}

	secretPassword := "ghp_ultra_blind_autofill_pw!"
	ghAlpha, err := store.Upsert(CredentialInput{
		Name:             "alpha-github",
		Kind:             KindPassword,
		Domains:          []string{"github.com", "*.github.com"},
		Username:         "alice",
		Password:         secretPassword,
		LinkedAuthCodeID: "cred_totp_1",
		AllowAgentRead:   false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Upsert(CredentialInput{
		Name:           "zeta-github",
		Kind:           KindPassword,
		Domains:        []string{"github.com"},
		Username:       "zoe",
		Password:       "other-pw",
		AllowAgentRead: false,
	}); err != nil {
		t.Fatal(err)
	}
	ac, err := store.Upsert(CredentialInput{
		Name:    "gh-totp",
		Kind:    KindAuthCode,
		Domains: []string{"github.com"},
		Seed:    "JBSWY3DPEHPK3PXP",
	})
	if err != nil {
		t.Fatal(err)
	}
	sec, err := store.Upsert(CredentialInput{
		Name:   "gh-token",
		Kind:   KindSecret,
		EnvVar: "GH_TOKEN",
		Value:  "tok_123",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Succeeds when AllowAgentRead == false via ID.
	res, err := store.ResolveLoginForAutofill(ghAlpha.ID, "https://github.com/login", "browser-ctrl")
	if err != nil {
		t.Fatalf("ResolveLoginForAutofill by ID failed: %v", err)
	}
	if res.CredentialID != ghAlpha.ID || res.CredentialName != "alpha-github" ||
		res.MatchedDomain != "github.com" || res.Username != "alice" ||
		res.Password != secretPassword || res.LinkedAuthCodeID != "cred_totp_1" {
		t.Fatalf("unexpected AutofillLogin result: %+v", res)
	}

	// AllowedDomains must be a cloned slice.
	res.AllowedDomains[0] = "mutated.evil"
	res2, err := store.ResolveLoginForAutofill("alpha-github", "https://github.com/login", "browser-ctrl")
	if err != nil {
		t.Fatalf("ResolveLoginForAutofill by name failed: %v", err)
	}
	if res2.AllowedDomains[0] != "github.com" {
		t.Fatalf("AllowedDomains was not cloned: %v", res2.AllowedDomains)
	}

	// json.Marshal MUST NEVER contain the password.
	rawJSON, err := json.Marshal(res2)
	if err != nil {
		t.Fatalf("json.Marshal(AutofillLogin) failed: %v", err)
	}
	if strings.Contains(string(rawJSON), secretPassword) {
		t.Fatalf("json.Marshal(AutofillLogin) leaked password: %s", string(rawJSON))
	}

	// Empty query auto-matches deterministically by domain (alphabetical by lowercase name).
	autoRes, err := store.ResolveLoginForAutofill("", "https://github.com/login", "browser-ctrl")
	if err != nil {
		t.Fatalf("ResolveLoginForAutofill auto-match failed: %v", err)
	}
	if autoRes.CredentialID != ghAlpha.ID {
		t.Fatalf("expected alpha-github (alphabetically first), got %s", autoRes.CredentialName)
	}

	// Domain query matching works when query is not an ID/name.
	domRes, err := store.ResolveLoginForAutofill("https://gist.github.com", "https://gist.github.com/login", "browser-ctrl")
	if err != nil {
		t.Fatalf("ResolveLoginForAutofill by domain query failed: %v", err)
	}
	if domRes.CredentialID != ghAlpha.ID || domRes.MatchedDomain != "gist.github.com" {
		t.Fatalf("unexpected domain-query result: %+v", domRes)
	}

	// Fails with ErrDomainMismatch on wrong domain and userinfo spoofing.
	if _, err := store.ResolveLoginForAutofill(ghAlpha.ID, "https://evil.com/login", "browser-ctrl"); !errors.Is(err, ErrDomainMismatch) {
		t.Fatalf("expected ErrDomainMismatch on wrong domain, got %v", err)
	}
	if _, err := store.ResolveLoginForAutofill(ghAlpha.ID, "https://github.com@evil.com/login", "browser-ctrl"); !errors.Is(err, ErrDomainMismatch) {
		t.Fatalf("expected ErrDomainMismatch on userinfo spoofing, got %v", err)
	}

	// Fails with ErrInvalidInput when verifiedOriginURL is empty.
	if _, err := store.ResolveLoginForAutofill(ghAlpha.ID, "   ", "browser-ctrl"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on empty origin, got %v", err)
	}

	// Fails with ErrWrongKind for auth_code and secret IDs.
	if _, err := store.ResolveLoginForAutofill(ac.ID, "https://github.com/login", "browser-ctrl"); !errors.Is(err, ErrWrongKind) {
		t.Fatalf("expected ErrWrongKind for auth_code, got %v", err)
	}
	if _, err := store.ResolveLoginForAutofill(sec.ID, "https://github.com/login", "browser-ctrl"); !errors.Is(err, ErrWrongKind) {
		t.Fatalf("expected ErrWrongKind for secret, got %v", err)
	}

	// Fails with ErrNotFound when no matching credential exists.
	if _, err := store.ResolveLoginForAutofill("missing-cred", "https://github.com/login", "browser-ctrl"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing query, got %v", err)
	}
	if _, err := store.ResolveLoginForAutofill("", "https://unmatched.example.org/login", "browser-ctrl"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unmatched origin, got %v", err)
	}

	// Verify audit entries contain both "ok" and "denied" with Action == "browser_fill_login" and never leak password.
	entries := store.ListAudit(0)
	var okCount, deniedCount int
	for _, e := range entries {
		if e.Action != "browser_fill_login" {
			t.Fatalf("unexpected audit action: %q", e.Action)
		}
		switch e.Outcome {
		case "ok":
			okCount++
		case "denied":
			deniedCount++
		default:
			t.Fatalf("unexpected audit outcome: %q", e.Outcome)
		}
	}
	if okCount != 4 || deniedCount != 7 {
		t.Fatalf("expected 4 ok and 7 denied audit entries, got ok=%d denied=%d", okCount, deniedCount)
	}
	rawAudit, _ := json.Marshal(entries)
	if strings.Contains(string(rawAudit), secretPassword) {
		t.Fatal("audit log leaked password")
	}
}

func TestRecordSecurityAudit(t *testing.T) {
	dir := t.TempDir()
	kp := NewMemoryKeyProvider()
	store, err := NewStore(dir, kp)
	if err != nil {
		t.Fatal(err)
	}

	store.RecordSecurityAudit("denied_exfil", "denied", "browser", "cred_1", "gh-login", "https://evil.example", "blocked cross-origin post")
	store.RecordSecurityAudit("browser_fill_auth_code", "ok", "browser", "cred_2", "gh-2fa", "https://github.com/sessions/two-factor", "matched=github.com")
	store.RecordSecurityAudit("", "", "browser", "", "", "https://example.com", "defaults applied")

	reloaded, err := NewStore(dir, kp)
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	entries := reloaded.ListAudit(10)
	if len(entries) != 3 {
		t.Fatalf("expected 3 persisted audit entries, got %d", len(entries))
	}
	// Newest first.
	if entries[0].Action != "browser_security" || entries[0].Outcome != "denied" {
		t.Fatalf("expected sanitized defaults, got %+v", entries[0])
	}
	if entries[1].Action != "browser_fill_auth_code" || entries[1].Outcome != "ok" || entries[1].CredentialID != "cred_2" {
		t.Fatalf("unexpected browser_fill_auth_code entry: %+v", entries[1])
	}
	if entries[2].Action != "denied_exfil" || entries[2].Outcome != "denied" || entries[2].CredentialName != "gh-login" {
		t.Fatalf("unexpected denied_exfil entry: %+v", entries[2])
	}
}
