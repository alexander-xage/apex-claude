package vault

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

const keychainServicePrefix = "dev.apex.apexcode.vault"

// KeyProvider supplies the 32-byte AES-256 master key used to encrypt vault.enc.
// Implementations must never expose raw key bytes in errors or logs.
type KeyProvider interface {
	GetOrCreateKey() ([]byte, error)
}

type backendDescriber interface {
	backendName() string
}

// MemoryKeyProvider is a deterministic in-memory KeyProvider intended for tests.
type MemoryKeyProvider struct {
	mu  sync.Mutex
	key []byte
}

// NewMemoryKeyProvider returns an in-memory KeyProvider that generates a fresh random
// 32-byte key on first use and caches it for the lifetime of the provider.
func NewMemoryKeyProvider() KeyProvider {
	return &MemoryKeyProvider{}
}

// NewMemoryKeyProviderWithKey returns an in-memory KeyProvider initialized with a copy of key.
func NewMemoryKeyProviderWithKey(key []byte) (KeyProvider, error) {
	if len(key) != vaultKeySize {
		return nil, fmt.Errorf("%w: key must be %d bytes", ErrKeyUnavailable, vaultKeySize)
	}
	cp := make([]byte, len(key))
	copy(cp, key)
	return &MemoryKeyProvider{key: cp}, nil
}

func (m *MemoryKeyProvider) GetOrCreateKey() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.key) == vaultKeySize {
		cp := make([]byte, vaultKeySize)
		copy(cp, m.key)
		return cp, nil
	}
	k, err := randomBytes(vaultKeySize)
	if err != nil {
		return nil, fmt.Errorf("%w: random key generation failed", ErrKeyUnavailable)
	}
	m.key = k
	cp := make([]byte, vaultKeySize)
	copy(cp, m.key)
	return cp, nil
}

func (m *MemoryKeyProvider) backendName() string {
	return "memory"
}

// DefaultKeyProvider returns the OS-backed KeyProvider isolated by build channel
// (via APEXCODE_CHANNEL env var: "canary" vs "active").
func DefaultKeyProvider(stateDir string) KeyProvider {
	channel := "active"
	if strings.EqualFold(strings.TrimSpace(os.Getenv("APEXCODE_CHANNEL")), "canary") {
		channel = "canary"
	}
	return DefaultKeyProviderForChannel(stateDir, channel)
}

// DefaultKeyProviderForChannel returns the OS-backed KeyProvider scoped to the specified channel.
func DefaultKeyProviderForChannel(stateDir, channel string) KeyProvider {
	ch := strings.ToLower(strings.TrimSpace(channel))
	if ch != "canary" {
		ch = "active"
	}
	return &osKeyProvider{
		stateDir: stateDir,
		service:  keychainServicePrefix + "." + ch,
		account:  "master-key",
		goos:     runtime.GOOS,
	}
}

type osKeyProvider struct {
	mu       sync.Mutex
	stateDir string
	service  string
	account  string
	goos     string
	backend  string
}

func (p *osKeyProvider) backendName() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.backend != "" {
		return p.backend
	}
	switch p.goos {
	case "darwin":
		return "macos-keychain"
	case "windows":
		return "windows-dpapi"
	case "linux":
		return "linux-secret-service"
	default:
		return "keyfile"
	}
}

func (p *osKeyProvider) GetOrCreateKey() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	switch p.goos {
	case "darwin":
		key, err := p.darwinGetOrCreate()
		if err != nil {
			return nil, err
		}
		p.backend = "macos-keychain"
		return key, nil
	case "windows":
		key, err := p.windowsGetOrCreate()
		if err != nil {
			return nil, err
		}
		p.backend = "windows-dpapi"
		return key, nil
	case "linux":
		key, backend, err := p.linuxGetOrCreate()
		if err != nil {
			return nil, err
		}
		p.backend = backend
		return key, nil
	default:
		key, err := p.keyfileGetOrCreate()
		if err != nil {
			return nil, err
		}
		p.backend = "keyfile"
		return key, nil
	}
}

func (p *osKeyProvider) darwinGetOrCreate() ([]byte, error) {
	if key, ok, err := p.darwinReadKey(); err == nil && ok {
		return key, nil
	} else if err != nil && !errors.Is(err, errKeyNotFound) {
		return nil, err
	}

	key, err := randomBytes(vaultKeySize)
	if err != nil {
		return nil, fmt.Errorf("%w: random key generation failed", ErrKeyUnavailable)
	}
	encoded := hex.EncodeToString(key)

	// Use `security -i` so the key is piped over stdin instead of appearing in process argv.
	cmd := exec.Command("security", "-i")
	line := fmt.Sprintf("add-generic-password -U -s %s -a %s -w %s\n", p.service, p.account, encoded)
	cmd.Stdin = strings.NewReader(line)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%w: macOS Keychain write failed", ErrKeyUnavailable)
	}
	return key, nil
}

var errKeyNotFound = errors.New("key not found")

func (p *osKeyProvider) darwinReadKey() ([]byte, bool, error) {
	cmd := exec.Command("security", "find-generic-password", "-w", "-s", p.service, "-a", p.account)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		// Exit code 44 is errSecItemNotFound on macOS security CLI.
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 44 {
			return nil, false, errKeyNotFound
		}
		if strings.Contains(strings.ToLower(stderr.String()), "could not be found") {
			return nil, false, errKeyNotFound
		}
		return nil, false, fmt.Errorf("%w: macOS Keychain read failed", ErrKeyUnavailable)
	}
	raw := strings.TrimSpace(stdout.String())
	key, err := hex.DecodeString(raw)
	if err != nil || len(key) != vaultKeySize {
		return nil, false, fmt.Errorf("%w: macOS Keychain entry has invalid length", ErrKeyUnavailable)
	}
	return key, true, nil
}

func (p *osKeyProvider) windowsGetOrCreate() ([]byte, error) {
	if strings.TrimSpace(p.stateDir) == "" {
		return nil, fmt.Errorf("%w: state directory required for DPAPI key storage", ErrKeyUnavailable)
	}
	dpapiPath := filepath.Join(p.stateDir, "vault.key.dpapi")
	if data, err := os.ReadFile(dpapiPath); err == nil {
		b64 := strings.TrimSpace(string(data))
		ps := `Add-Type -AssemblyName System.Security; ` +
			`$enc = [Convert]::FromBase64String([Console]::In.ReadToEnd().Trim()); ` +
			`$dec = [System.Security.Cryptography.ProtectedData]::Unprotect($enc, $null, [System.Security.Cryptography.DataProtectionScope]::CurrentUser); ` +
			`[Console]::Out.Write([Convert]::ToBase64String($dec))`
		cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", ps)
		cmd.Stdin = strings.NewReader(b64)
		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("%w: Windows DPAPI unprotect failed", ErrKeyUnavailable)
		}
		key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(stdout.String()))
		if err != nil || len(key) != vaultKeySize {
			return nil, fmt.Errorf("%w: Windows DPAPI key has invalid length", ErrKeyUnavailable)
		}
		return key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: failed to read DPAPI key file", ErrKeyUnavailable)
	}

	key, err := randomBytes(vaultKeySize)
	if err != nil {
		return nil, fmt.Errorf("%w: random key generation failed", ErrKeyUnavailable)
	}
	ps := `Add-Type -AssemblyName System.Security; ` +
		`$raw = [Convert]::FromBase64String([Console]::In.ReadToEnd().Trim()); ` +
		`$enc = [System.Security.Cryptography.ProtectedData]::Protect($raw, $null, [System.Security.Cryptography.DataProtectionScope]::CurrentUser); ` +
		`[Console]::Out.Write([Convert]::ToBase64String($enc))`
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", ps)
	cmd.Stdin = strings.NewReader(base64.StdEncoding.EncodeToString(key))
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%w: Windows DPAPI protect failed", ErrKeyUnavailable)
	}
	if err := writeFileAtomic(dpapiPath, []byte(strings.TrimSpace(stdout.String())), 0o600); err != nil {
		return nil, fmt.Errorf("%w: failed to persist DPAPI key file", ErrKeyUnavailable)
	}
	return key, nil
}

func (p *osKeyProvider) linuxGetOrCreate() ([]byte, string, error) {
	if _, err := exec.LookPath("secret-tool"); err == nil {
		if key, ok, err := p.secretToolRead(); err == nil && ok {
			return key, "linux-secret-service", nil
		}
		// Only try storing in secret-tool if we don't already have a fallback keyfile.
		if p.stateDir != "" {
			if _, err := os.Stat(filepath.Join(p.stateDir, "vault.key")); err == nil {
				key, err := p.keyfileGetOrCreate()
				return key, "keyfile", err
			}
		}
		key, err := randomBytes(vaultKeySize)
		if err != nil {
			return nil, "", fmt.Errorf("%w: random key generation failed", ErrKeyUnavailable)
		}
		if err := p.secretToolWrite(key); err == nil {
			return key, "linux-secret-service", nil
		}
		// Fall back to 0600 keyfile if Secret Service daemon is unavailable.
		if p.stateDir != "" {
			if err := writeFileAtomic(filepath.Join(p.stateDir, "vault.key"), []byte(hex.EncodeToString(key)), 0o600); err != nil {
				return nil, "", fmt.Errorf("%w: fallback keyfile write failed", ErrKeyUnavailable)
			}
			return key, "keyfile", nil
		}
		return nil, "", fmt.Errorf("%w: secret-tool unavailable and no stateDir configured", ErrKeyUnavailable)
	}

	key, err := p.keyfileGetOrCreate()
	if err != nil {
		return nil, "", err
	}
	return key, "keyfile", nil
}

func (p *osKeyProvider) secretToolRead() ([]byte, bool, error) {
	cmd := exec.Command("secret-tool", "lookup", "service", p.service, "account", p.account)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil, false, errKeyNotFound
	}
	raw := strings.TrimSpace(stdout.String())
	if raw == "" {
		return nil, false, errKeyNotFound
	}
	key, err := hex.DecodeString(raw)
	if err != nil || len(key) != vaultKeySize {
		return nil, false, fmt.Errorf("%w: secret-tool key has invalid length", ErrKeyUnavailable)
	}
	return key, true, nil
}

func (p *osKeyProvider) secretToolWrite(key []byte) error {
	cmd := exec.Command("secret-tool", "store", "--label=ApexCode Vault Master Key", "service", p.service, "account", p.account)
	cmd.Stdin = strings.NewReader(hex.EncodeToString(key))
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w: secret-tool write failed", ErrKeyUnavailable)
	}
	return nil
}

func (p *osKeyProvider) keyfileGetOrCreate() ([]byte, error) {
	if strings.TrimSpace(p.stateDir) == "" {
		return nil, fmt.Errorf("%w: state directory required for keyfile storage", ErrKeyUnavailable)
	}
	keyPath := filepath.Join(p.stateDir, "vault.key")
	if data, err := os.ReadFile(keyPath); err == nil {
		raw := strings.TrimSpace(string(data))
		key, err := hex.DecodeString(raw)
		if err != nil || len(key) != vaultKeySize {
			return nil, fmt.Errorf("%w: keyfile has invalid length", ErrKeyUnavailable)
		}
		return key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: failed to read keyfile", ErrKeyUnavailable)
	}

	key, err := randomBytes(vaultKeySize)
	if err != nil {
		return nil, fmt.Errorf("%w: random key generation failed", ErrKeyUnavailable)
	}
	if err := writeFileAtomic(keyPath, []byte(hex.EncodeToString(key)), 0o600); err != nil {
		return nil, fmt.Errorf("%w: failed to write keyfile", ErrKeyUnavailable)
	}
	return key, nil
}

func providerBackendName(p KeyProvider) string {
	if d, ok := p.(backendDescriber); ok {
		return d.backendName()
	}
	return "custom"
}
