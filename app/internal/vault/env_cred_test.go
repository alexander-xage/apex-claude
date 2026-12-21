package vault

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const testSSHPrivateKey = `-----BEGIN OPENSSH PRIVATE KEY-----
b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAABAAAAMwAAAAtzc2gtZW
QyNTUxOQAAACBTESTFAKEKEYMATERIALFORUNITTESTS123456
-----END OPENSSH PRIVATE KEY-----`

const testSSHPrivateKey2 = `-----BEGIN RSA PRIVATE KEY-----
MIIEowIBAAKCAQEATESTSECONDFAKEKEYMATERIALFORUNITTESTS7890
-----END RSA PRIVATE KEY-----`

const testSSHPublicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITESTFAKEPUBKEY alice@example"

func TestSSHKeyUpsertPreserveSummaryAndStatus(t *testing.T) {
	store, err := NewStore("", NewMemoryKeyProvider())
	if err != nil {
		t.Fatal(err)
	}

	// Reject non-PEM private key garbage.
	if _, err := store.Upsert(CredentialInput{
		Name:          "bad-key",
		Kind:          KindSSHKey,
		SSHPrivateKey: "not-a-pem-key",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for non-PEM key, got %v", err)
	}

	// Reject missing private key on create.
	if _, err := store.Upsert(CredentialInput{
		Name: "missing-key",
		Kind: KindSSHKey,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for missing private key on create, got %v", err)
	}

	// Reject invalid AllowedHosts entries.
	for _, badHost := range []string{"*", "user@host", "host/path", "foo*.internal", "bad host", "host\x00name", "foo\\bar"} {
		if _, err := store.Upsert(CredentialInput{
			Name:          "bad-host-key",
			Kind:          KindSSHKey,
			SSHPrivateKey: testSSHPrivateKey,
			AllowedHosts:  []string{badHost},
		}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for AllowedHosts=%q, got %v", badHost, err)
		}
	}

	// Reject control chars, whitespace, and leading '-' in KindSSHKey usernames.
	for _, badUser := range []string{"-oProxyCommand=id", "bad user", "user\nname", "user\x00name", "user\tname"} {
		if _, err := store.Upsert(CredentialInput{
			Name:          "bad-user-key",
			Kind:          KindSSHKey,
			Username:      badUser,
			SSHPrivateKey: testSSHPrivateKey,
		}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for SSH username=%q, got %v", badUser, err)
		}
	}

	// Reject control chars in KindPassword usernames.
	for _, badUser := range []string{"alice\n", "alice\x00bob", "alice\tbob"} {
		if _, err := store.Upsert(CredentialInput{
			Name:     "bad-pw-user",
			Kind:     KindPassword,
			Domains:  []string{"example.com"},
			Username: badUser,
			Password: "pw",
		}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for password username=%q, got %v", badUser, err)
		}
	}

	// Create valid SSH key with passphrase and mixed-case/duplicate allowed hosts.
	sum, err := store.Upsert(CredentialInput{
		Name:          "prod-bastion",
		Kind:          KindSSHKey,
		Scope:         "ws-1",
		Username:      "deploy",
		SSHPrivateKey: testSSHPrivateKey + "\r\n",
		SSHPassphrase: "ultra-secret-passphrase!",
		SSHPublicKey:  testSSHPublicKey,
		AllowedHosts:  []string{"Bastion.Internal", "*.DEV.internal, bastion.internal", "10.0.0.5", "vm_01"},
	})
	if err != nil {
		t.Fatalf("Upsert KindSSHKey failed: %v", err)
	}
	if !sum.HasSecret || !sum.HasPassphrase {
		t.Fatalf("expected HasSecret=true and HasPassphrase=true, got %+v", sum)
	}
	if sum.Username != "deploy" || sum.SSHPublicKey != testSSHPublicKey {
		t.Fatalf("unexpected SSH key metadata: %+v", sum)
	}
	if wantHosts := []string{"bastion.internal", "*.dev.internal", "10.0.0.5", "vm_01"}; strings.Join(sum.AllowedHosts, ",") != strings.Join(wantHosts, ",") {
		t.Fatalf("AllowedHosts = %v, want %v", sum.AllowedHosts, wantHosts)
	}

	// Deterministic SHA256 fingerprint from public key when provided.
	pubHash := sha256.Sum256([]byte(testSSHPublicKey))
	wantFP := "SHA256:" + base64.RawStdEncoding.EncodeToString(pubHash[:])
	if sum.SSHKeyFingerprint != wantFP {
		t.Fatalf("SSHKeyFingerprint = %q, want %q", sum.SSHKeyFingerprint, wantFP)
	}

	// Fingerprint falls back to normalized PEM when public key is omitted.
	pemSum, err := store.Upsert(CredentialInput{
		Name:          "pem-only-key",
		Kind:          KindSSHKey,
		SSHPrivateKey: strings.ReplaceAll(testSSHPrivateKey, "\n", "\r\n"),
	})
	if err != nil {
		t.Fatalf("Upsert pem-only failed: %v", err)
	}
	pemHash := sha256.Sum256([]byte(testSSHPrivateKey))
	wantPEMFP := "SHA256:" + base64.RawStdEncoding.EncodeToString(pemHash[:])
	if pemSum.SSHKeyFingerprint != wantPEMFP {
		t.Fatalf("PEM fingerprint = %q, want %q", pemSum.SSHKeyFingerprint, wantPEMFP)
	}

	// Status counts SSH keys properly.
	if st := store.Status(); st.SSHKeyCount != 2 || st.CredentialCount != 2 {
		t.Fatalf("unexpected VaultStatus: %+v", st)
	}

	// Update metadata without SSHPrivateKey or SSHPassphrase -> preserves both.
	updated, err := store.Upsert(CredentialInput{
		ID:           sum.ID,
		Name:         "prod-bastion",
		Kind:         KindSSHKey,
		Scope:        "ws-1",
		Username:     "ubuntu",
		SSHPublicKey: testSSHPublicKey,
		AllowedHosts: []string{"bastion.internal"},
		Notes:        "updated note",
	})
	if err != nil {
		t.Fatalf("Upsert metadata update failed: %v", err)
	}
	if !updated.HasSecret || !updated.HasPassphrase {
		t.Fatalf("expected preserved key and passphrase, got %+v", updated)
	}
	det, err := store.RevealForUI(sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	if det.SSHPrivateKey != testSSHPrivateKey || det.SSHPassphrase != "ultra-secret-passphrase!" {
		t.Fatalf("RevealForUI did not preserve private key / passphrase")
	}

	// Update passphrase only (omitting SSHPrivateKey).
	if _, err := store.Upsert(CredentialInput{
		ID:            sum.ID,
		Name:          "prod-bastion",
		Kind:          KindSSHKey,
		Scope:         "ws-1",
		Username:      "ubuntu",
		SSHPassphrase: "rotated-passphrase-2",
		SSHPublicKey:  testSSHPublicKey,
		AllowedHosts:  []string{"bastion.internal"},
	}); err != nil {
		t.Fatalf("Upsert passphrase update failed: %v", err)
	}
	det, _ = store.RevealForUI(sum.ID)
	if det.SSHPrivateKey != testSSHPrivateKey || det.SSHPassphrase != "rotated-passphrase-2" {
		t.Fatalf("passphrase-only update failed: got passphrase %q", det.SSHPassphrase)
	}

	// Replacing SSHPrivateKey with empty SSHPassphrase clears passphrase.
	cleared, err := store.Upsert(CredentialInput{
		ID:            sum.ID,
		Name:          "prod-bastion",
		Kind:          KindSSHKey,
		Scope:         "ws-1",
		Username:      "ubuntu",
		SSHPrivateKey: testSSHPrivateKey2,
		SSHPassphrase: "",
		AllowedHosts:  []string{"bastion.internal"},
	})
	if err != nil {
		t.Fatalf("Upsert replace key failed: %v", err)
	}
	if cleared.HasPassphrase {
		t.Fatal("expected HasPassphrase=false after replacing key with empty passphrase")
	}
	det, _ = store.RevealForUI(sum.ID)
	if det.SSHPrivateKey != testSSHPrivateKey2 || det.SSHPassphrase != "" {
		t.Fatalf("key replacement did not update key / clear passphrase")
	}

	// CredentialSummary JSON and List must NEVER leak private key or passphrase.
	rawList, err := json.Marshal(store.List(ListFilter{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{testSSHPrivateKey, testSSHPrivateKey2, "ultra-secret-passphrase!", "rotated-passphrase-2", "BEGIN OPENSSH", "BEGIN RSA"} {
		if strings.Contains(string(rawList), secret) {
			t.Fatalf("List JSON leaked SSH secret %q", secret)
		}
	}

	// Search query matches AllowedHosts and SSHKeyFingerprint.
	if got := store.List(ListFilter{Kind: KindSSHKey, Query: "bastion.internal"}); len(got) != 1 || got[0].ID != sum.ID {
		t.Fatalf("List query by allowedHost failed: %+v", got)
	}
	if got := store.List(ListFilter{Kind: KindSSHKey, Query: wantPEMFP}); len(got) != 1 || got[0].ID != pemSum.ID {
		t.Fatalf("List query by fingerprint failed: %+v", got)
	}

	// ShellEnvForWorkspace NEVER includes KindSSHKey.
	if env := store.ShellEnvForWorkspace("ws-1"); len(env) != 0 {
		t.Fatalf("ShellEnvForWorkspace must never include KindSSHKey, got %v", env)
	}

	// ResolveForDomain NEVER includes KindSSHKey.
	if dom := store.ResolveForDomain("https://bastion.internal"); len(dom.Passwords) != 0 || len(dom.AuthCodes) != 0 {
		t.Fatalf("ResolveForDomain unexpectedly returned entries: %+v", dom)
	}
}

func TestMatchHostPattern(t *testing.T) {
	cases := []struct {
		allowed []string
		target  string
		want    bool
	}{
		{[]string{"dev-vm"}, "dev-vm", true},
		{[]string{"dev-vm"}, "DEV-VM", true},
		{[]string{"dev-vm"}, "dev-vm:22", true},
		{[]string{"dev-vm"}, "dev-vm.internal", false},
		{[]string{"*.internal"}, "app.internal", true},
		{[]string{"*.internal"}, "a.b.internal", true},
		{[]string{"*.internal"}, "a.b.internal:2222", true},
		{[]string{"*.internal"}, "internal", false},
		{[]string{"*.internal"}, "evil-internal", false},
		{[]string{"*.internal"}, "internal.evil.com", false},
		{[]string{"10.0.0.5"}, "10.0.0.5", true},
		{[]string{"10.0.0.5"}, "10.0.0.5:22", true},
		{[]string{"::1"}, "[::1]:22", true},
		{[]string{"2001:db8::1"}, "[2001:db8::0:1]", true},
		{[]string{"2001:db8::1"}, "[2001:db8::0:1]:22", true},
		{[]string{"[2001:db8::0:1]:2222"}, "2001:db8::1", true},
		{[]string{"dev-vm"}, "", false},
		{nil, "dev-vm", false},
		{[]string{"*"}, "dev-vm", false},
		{[]string{"dev-vm"}, "dev-vm@evil.com", false},
		{[]string{"dev-vm"}, `dev-vm\@evil.com`, false},
	}
	for _, tc := range cases {
		if got := MatchHostPattern(tc.allowed, tc.target); got != tc.want {
			t.Errorf("MatchHostPattern(%v, %q) = %v, want %v", tc.allowed, tc.target, got, tc.want)
		}
	}
}

func TestResolveEnvCredentialPolicyAndAudit(t *testing.T) {
	store, err := NewStore("", NewMemoryKeyProvider())
	if err != nil {
		t.Fatal(err)
	}

	sshKey, err := store.Upsert(CredentialInput{
		Name:          "ws-ssh",
		Kind:          KindSSHKey,
		Scope:         "ws-alpha",
		Username:      "deployer",
		SSHPrivateKey: testSSHPrivateKey,
		SSHPassphrase: "ssh-pass-secret-999",
		AllowedHosts:  []string{"*.alpha.internal", "10.20.30.40"},
	})
	if err != nil {
		t.Fatal(err)
	}
	unrestrictedSSH, err := store.Upsert(CredentialInput{
		Name:          "global-ssh",
		Kind:          KindSSHKey,
		Scope:         "global",
		Username:      "root",
		SSHPrivateKey: testSSHPrivateKey2,
	})
	if err != nil {
		t.Fatal(err)
	}
	pwCred, err := store.Upsert(CredentialInput{
		Name:           "vm-pw",
		Kind:           KindPassword,
		Scope:          "ws-alpha",
		Domains:        []string{"*.alpha.internal"},
		Username:       "alice",
		Password:       "vm-password-secret-888",
		AllowAgentRead: false, // Intentionally false: trusted internal transport is still allowed.
	})
	if err != nil {
		t.Fatal(err)
	}
	secCred, err := store.Upsert(CredentialInput{
		Name:   "api-sec",
		Kind:   KindSecret,
		Scope:  "global",
		EnvVar: "API_SEC",
		Value:  "sk_secret_777",
	})
	if err != nil {
		t.Fatal(err)
	}
	acCred, err := store.Upsert(CredentialInput{
		Name:  "totp-ac",
		Kind:  KindAuthCode,
		Scope: "global",
		Seed:  "JBSWY3DPEHPK3PXP",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. SSH key allowed for matching workspace & host (by ID and case-insensitive name).
	mat, err := store.ResolveEnvCredential(sshKey.ID, "ws-alpha", "box1.alpha.internal:22", "envexec")
	if err != nil {
		t.Fatalf("ResolveEnvCredential ssh allowed failed: %v", err)
	}
	if mat.Kind != KindSSHKey || mat.Username != "deployer" || mat.PrivateKey != testSSHPrivateKey || mat.Passphrase != "ssh-pass-secret-999" {
		t.Fatalf("unexpected SSH EnvCredentialMaterial: %+v", mat)
	}
	// JSON marshaling MUST omit PrivateKey, Passphrase, Password.
	rawMat, err := json.Marshal(mat)
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{testSSHPrivateKey, "ssh-pass-secret-999", "BEGIN OPENSSH"} {
		if strings.Contains(string(rawMat), needle) {
			t.Fatalf("EnvCredentialMaterial JSON leaked %q: %s", needle, string(rawMat))
		}
	}

	// Case-insensitive name + IP match.
	if _, err := store.ResolveEnvCredential("WS-SSH", "ws-alpha", "10.20.30.40", "envexec"); err != nil {
		t.Fatalf("expected IP match allowed, got %v", err)
	}

	// Unrestricted global SSH key allows any workspace and empty targetHost.
	if got, err := store.ResolveEnvCredential(unrestrictedSSH.Name, "ws-other", "", "envexec"); err != nil || got.PrivateKey != testSSHPrivateKey2 {
		t.Fatalf("expected unrestricted global ssh key allowed, got err=%v", err)
	}

	// Scope mismatch fails closed.
	if _, err := store.ResolveEnvCredential(sshKey.ID, "ws-beta", "box1.alpha.internal", "envexec"); !errors.Is(err, ErrScopeDenied) {
		t.Fatalf("expected ErrScopeDenied, got %v", err)
	}
	if _, err := store.ResolveEnvCredential(sshKey.ID, "", "box1.alpha.internal", "envexec"); !errors.Is(err, ErrScopeDenied) {
		t.Fatalf("expected ErrScopeDenied for empty workspaceID, got %v", err)
	}

	// Host mismatch and empty host fail closed when AllowedHosts is set.
	if _, err := store.ResolveEnvCredential(sshKey.ID, "ws-alpha", "evil.internal", "envexec"); !errors.Is(err, ErrDomainMismatch) {
		t.Fatalf("expected ErrDomainMismatch for wrong host, got %v", err)
	}
	if _, err := store.ResolveEnvCredential(sshKey.ID, "ws-alpha", "", "envexec"); !errors.Is(err, ErrDomainMismatch) {
		t.Fatalf("expected ErrDomainMismatch for empty targetHost, got %v", err)
	}

	// Password allowed even with AllowAgentRead == false, and JSON omits Password.
	pwMat, err := store.ResolveEnvCredential(pwCred.Name, "ws-alpha", "web.alpha.internal", "envexec")
	if err != nil {
		t.Fatalf("expected password allowed for internal env auth, got %v", err)
	}
	if pwMat.Kind != KindPassword || pwMat.Username != "alice" || pwMat.Password != "vm-password-secret-888" {
		t.Fatalf("unexpected password material: %+v", pwMat)
	}
	rawPWMat, _ := json.Marshal(pwMat)
	if strings.Contains(string(rawPWMat), "vm-password-secret-888") {
		t.Fatalf("EnvCredentialMaterial JSON leaked password: %s", string(rawPWMat))
	}

	// Password host mismatch / empty host / non-host URL forms fail closed when Domains is set.
	for _, badTarget := range []string{
		"evil.com",
		"",
		"https://web.alpha.internal",
		"http://web.alpha.internal/login",
		"alice@web.alpha.internal",
		"web.alpha.internal:22/foo",
	} {
		if _, err := store.ResolveEnvCredential(pwCred.Name, "ws-alpha", badTarget, "envexec"); !errors.Is(err, ErrDomainMismatch) {
			t.Fatalf("expected ErrDomainMismatch for password targetHost=%q, got %v", badTarget, err)
		}
	}

	// Non-compressed bracketed IPv6 literals canonicalize across NormalizeDomain and ResolveEnvCredential.
	v6PW, err := store.Upsert(CredentialInput{
		Name:     "v6-pw",
		Kind:     KindPassword,
		Scope:    "ws-alpha",
		Domains:  []string{"[2001:db8::0:1]:443"},
		Username: "alice",
		Password: "v6-password-secret",
	})
	if err != nil {
		t.Fatalf("Upsert v6-pw failed: %v", err)
	}
	if _, err := store.ResolveEnvCredential(v6PW.ID, "ws-alpha", "[2001:db8::0:1]:22", "envexec"); err != nil {
		t.Fatalf("expected canonicalized IPv6 password match, got %v", err)
	}
	if norm, err := NormalizeDomain("[2001:db8::0:1]:443"); err != nil || norm != "2001:db8::1" {
		t.Fatalf("NormalizeDomain IPv6 = (%q, %v), want (\"2001:db8::1\", nil)", norm, err)
	}
	if host, ok := DomainMatchesURL([]string{"2001:db8::1"}, "https://[2001:db8::0:1]/login"); !ok || host != "2001:db8::1" {
		t.Fatalf("DomainMatchesURL IPv6 = (%q, %v), want (\"2001:db8::1\", true)", host, ok)
	}

	// Reject KindSecret, KindAuthCode, and missing credential.
	if _, err := store.ResolveEnvCredential(secCred.ID, "ws-alpha", "box1.alpha.internal", "envexec"); !errors.Is(err, ErrWrongKind) {
		t.Fatalf("expected ErrWrongKind for KindSecret, got %v", err)
	}
	if _, err := store.ResolveEnvCredential(acCred.ID, "ws-alpha", "box1.alpha.internal", "envexec"); !errors.Is(err, ErrWrongKind) {
		t.Fatalf("expected ErrWrongKind for KindAuthCode, got %v", err)
	}
	if _, err := store.ResolveEnvCredential("no-such-cred", "ws-alpha", "box1.alpha.internal", "envexec"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// Agent-facing vault APIs MUST reject KindSSHKey.
	if _, err := store.RunWithSecrets(context.Background(), RunRequest{Command: "true", Secrets: []string{sshKey.ID}, WorkspaceID: "ws-alpha"}); !errors.Is(err, ErrWrongKind) {
		t.Fatalf("RunWithSecrets must reject KindSSHKey, got %v", err)
	}
	if _, err := store.HTTPWithSecrets(context.Background(), HTTPRequest{Method: "GET", URL: "https://example.com", Secrets: []string{sshKey.ID}, WorkspaceID: "ws-alpha"}); !errors.Is(err, ErrWrongKind) {
		t.Fatalf("HTTPWithSecrets must reject KindSSHKey, got %v", err)
	}
	if _, err := store.GetPasswordForAgent(sshKey.ID, "https://box1.alpha.internal", "agent"); !errors.Is(err, ErrWrongKind) {
		t.Fatalf("GetPasswordForAgent must reject KindSSHKey, got %v", err)
	}
	if _, err := store.GetAuthCode(context.Background(), sshKey.ID, "", "agent", 0); !errors.Is(err, ErrWrongKind) {
		t.Fatalf("GetAuthCode must reject KindSSHKey, got %v", err)
	}
	if _, err := store.ResolveLoginForAutofill(sshKey.ID, "https://box1.alpha.internal", "browser"); !errors.Is(err, ErrWrongKind) {
		t.Fatalf("ResolveLoginForAutofill must reject KindSSHKey, got %v", err)
	}

	// Audit log contains env_credential_access ok/denied entries and ZERO secret material.
	entries := store.ListAudit(0)
	var okCount, deniedCount int
	for _, e := range entries {
		if e.Action == "env_credential_access" {
			switch e.Outcome {
			case "ok":
				okCount++
			case "denied":
				deniedCount++
			}
		}
	}
	if okCount != 5 || deniedCount != 13 {
		t.Fatalf("unexpected env_credential_access audit counts: ok=%d denied=%d", okCount, deniedCount)
	}
	rawAudit, _ := json.Marshal(entries)
	for _, secret := range []string{testSSHPrivateKey, testSSHPrivateKey2, "ssh-pass-secret-999", "vm-password-secret-888", "sk_secret_777", "JBSWY3DPEHPK3PXP"} {
		if strings.Contains(string(rawAudit), secret) {
			t.Fatalf("audit log leaked secret %q", secret)
		}
	}
}

func TestResolveEnvCredentialDaemonSecretToken(t *testing.T) {
	store, err := NewStore("", NewMemoryKeyProvider())
	if err != nil {
		t.Fatal(err)
	}
	daemonTok, err := store.Upsert(CredentialInput{
		Name:            "daemon-auth",
		Kind:            KindSecret,
		Scope:           "ws-remote",
		EnvVar:          "DAEMON_TOKEN",
		Value:           "super-secret-daemon-token-1234567890",
		AutoInjectShell: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	autoInjectTok, err := store.Upsert(CredentialInput{
		Name:            "shell-auto-tok",
		Kind:            KindSecret,
		Scope:           "ws-remote",
		EnvVar:          "SHELL_TOK",
		Value:           "auto-inject-token-999",
		AutoInjectShell: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Authorized caller "envexec:daemon" with matching scope and !AutoInjectShell succeeds.
	mat, err := store.ResolveEnvCredential(daemonTok.ID, "ws-remote", "daemon.internal", "envexec:daemon")
	if err != nil {
		t.Fatalf("ResolveEnvCredential(envexec:daemon) failed: %v", err)
	}
	if mat.Kind != KindSecret || mat.SecretToken != "super-secret-daemon-token-1234567890" {
		t.Fatalf("unexpected daemon material: %+v", mat)
	}
	raw, _ := json.Marshal(mat)
	if strings.Contains(string(raw), "super-secret-daemon-token") {
		t.Fatalf("EnvCredentialMaterial JSON leaked SecretToken: %s", string(raw))
	}

	// Other callers rejected with ErrWrongKind.
	if _, err := store.ResolveEnvCredential(daemonTok.ID, "ws-remote", "daemon.internal", "envexec"); !errors.Is(err, ErrWrongKind) {
		t.Fatalf("expected ErrWrongKind for non-daemon caller, got %v", err)
	}
	// AutoInjectShell secret rejected even for envexec:daemon.
	if _, err := store.ResolveEnvCredential(autoInjectTok.ID, "ws-remote", "daemon.internal", "envexec:daemon"); !errors.Is(err, ErrWrongKind) {
		t.Fatalf("expected ErrWrongKind for AutoInjectShell secret, got %v", err)
	}
	// Scope mismatch rejected with ErrScopeDenied.
	if _, err := store.ResolveEnvCredential(daemonTok.ID, "ws-other", "daemon.internal", "envexec:daemon"); !errors.Is(err, ErrScopeDenied) {
		t.Fatalf("expected ErrScopeDenied for wrong workspace, got %v", err)
	}
}
