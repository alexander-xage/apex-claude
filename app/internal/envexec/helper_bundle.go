package envexec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	helpersEnvVar          = "APEXCODE_HELPERS_DIR"
	helperManifestFile     = "checksums.json"
	maxHelperManifestBytes = 1 << 20   // 1 MiB
	maxHelperBinaryBytes   = 128 << 20 // 128 MiB
)

type helperManifest struct {
	Version         string                `json:"version"`
	ProtocolVersion int                   `json:"protocolVersion"`
	Binaries        []helperManifestEntry `json:"binaries"`
}

type helperManifestEntry struct {
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	Filename  string `json:"filename"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"sizeBytes"`
}

// SetHelpersDir overrides the search directory for bundled apex-remote helper binaries.
func (m *Manager) SetHelpersDir(dir string) {
	m.mu.Lock()
	m.helpersDir = strings.TrimSpace(dir)
	m.mu.Unlock()
}

func (m *Manager) candidateHelpersDirs() []string {
	m.mu.RLock()
	configured := m.helpersDir
	m.mu.RUnlock()

	var dirs []string
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" {
			return
		}
		clean := filepath.Clean(d)
		for _, existing := range dirs {
			if existing == clean {
				return
			}
		}
		dirs = append(dirs, clean)
	}

	add(os.Getenv(helpersEnvVar))
	add(configured)
	if exe, err := os.Executable(); err == nil && exe != "" {
		if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil && resolved != "" {
			exe = resolved
		}
		exeDir := filepath.Dir(exe)
		add(filepath.Join(exeDir, "..", "Resources", "helpers"))
		add(filepath.Join(exeDir, "helpers"))
		if filepath.Base(exeDir) == "bin" {
			add(filepath.Join(exeDir, "..", "bin", "helpers"))
		}
	}
	return dirs
}

// HelperBundleStatus locates the bundled apex-remote helper directory, parses checksums.json,
// rejects symlinks and traversal names, and verifies the live SHA-256 of every binary file.
func (m *Manager) HelperBundleStatus() HelperBundleInfo {
	candidates := m.candidateHelpersDirs()
	var lastErr string
	for _, dir := range candidates {
		manifestPath := filepath.Join(dir, helperManifestFile)
		info, err := os.Lstat(manifestPath)
		if err != nil {
			continue
		}
		bundle := inspectHelperBundleDir(dir, info)
		if bundle.Available || bundle.Error != "" {
			return bundle
		}
		lastErr = bundle.Error
	}
	if lastErr == "" {
		lastErr = "no bundled apex-remote helpers found (checksums.json missing)"
	}
	return HelperBundleInfo{
		Available: false,
		Binaries:  []BundledHelperBinary{},
		Error:     lastErr,
	}
}

func inspectHelperBundleDir(dir string, manifestInfo os.FileInfo) HelperBundleInfo {
	res := HelperBundleInfo{
		Available: false,
		Dir:       dir,
		Binaries:  []BundledHelperBinary{},
	}
	if manifestInfo.Mode()&os.ModeSymlink != 0 || !manifestInfo.Mode().IsRegular() {
		res.Error = fmt.Sprintf("helper manifest %q must be a regular non-symlink file", helperManifestFile)
		return res
	}
	if manifestInfo.Size() <= 0 || manifestInfo.Size() > maxHelperManifestBytes {
		res.Error = fmt.Sprintf("helper manifest %q has invalid size %d", helperManifestFile, manifestInfo.Size())
		return res
	}
	manifestPath := filepath.Join(dir, helperManifestFile)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		res.Error = fmt.Sprintf("read helper manifest: %v", err)
		return res
	}
	var manifest helperManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		res.Error = fmt.Sprintf("parse helper manifest: %v", err)
		return res
	}
	res.Version = manifest.Version
	res.ProtocolVersion = manifest.ProtocolVersion

	verifiedCount := 0
	for _, entry := range manifest.Binaries {
		b := BundledHelperBinary{
			OS:        strings.ToLower(strings.TrimSpace(entry.OS)),
			Arch:      strings.ToLower(strings.TrimSpace(entry.Arch)),
			Filename:  entry.Filename,
			SHA256:    strings.ToLower(strings.TrimSpace(entry.SHA256)),
			SizeBytes: entry.SizeBytes,
		}
		if !isSafeHelperFilename(entry.Filename) {
			b.Verified = false
			res.Binaries = append(res.Binaries, b)
			continue
		}
		binPath := filepath.Join(dir, entry.Filename)
		b.Path = binPath
		actualSHA, actualSize, err := hashRegularNonSymlinkFile(binPath, maxHelperBinaryBytes)
		if err != nil {
			b.Verified = false
			res.Binaries = append(res.Binaries, b)
			continue
		}
		b.SizeBytes = actualSize
		shaOK := isValidSHA256Hex(b.SHA256) && actualSHA == b.SHA256
		sizeOK := entry.SizeBytes <= 0 || actualSize == entry.SizeBytes
		if shaOK && sizeOK {
			b.Verified = true
			verifiedCount++
		}
		res.Binaries = append(res.Binaries, b)
	}
	if verifiedCount > 0 {
		res.Available = true
	} else {
		res.Error = "no verified bundled helper binaries found in " + dir
	}
	return res
}

func isSafeHelperFilename(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, '\x00') {
		return false
	}
	return filepath.Base(name) == name
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

func hashRegularNonSymlinkFile(path string, maxBytes int64) (string, int64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", 0, fmt.Errorf("refusing symlink helper binary %q", path)
	}
	if !info.Mode().IsRegular() {
		return "", 0, fmt.Errorf("helper binary %q is not a regular file", path)
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return "", 0, fmt.Errorf("helper binary %q exceeds max size (%d bytes)", path, info.Size())
	}
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()

	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxBytes+1))
	if err != nil {
		return "", 0, err
	}
	if maxBytes > 0 && n > maxBytes {
		return "", 0, fmt.Errorf("helper binary %q grew beyond max size", path)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func readVerifiedBundledHelper(bin BundledHelperBinary) ([]byte, error) {
	if !bin.Verified || bin.Path == "" {
		return nil, errors.New("envexec: bundled helper binary is not verified")
	}
	info, err := os.Lstat(bin.Path)
	if err != nil {
		return nil, fmt.Errorf("envexec: stat bundled helper: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("envexec: bundled helper %q must be a regular non-symlink file", bin.Path)
	}
	if info.Size() > maxHelperBinaryBytes {
		return nil, fmt.Errorf("envexec: bundled helper %q exceeds max size", bin.Path)
	}
	data, err := os.ReadFile(bin.Path)
	if err != nil {
		return nil, fmt.Errorf("envexec: read bundled helper: %w", err)
	}
	sum := sha256.Sum256(data)
	actual := hex.EncodeToString(sum[:])
	if !isValidSHA256Hex(bin.SHA256) || actual != bin.SHA256 {
		return nil, fmt.Errorf("envexec: bundled helper SHA-256 mismatch (got %s, want %s)", actual, bin.SHA256)
	}
	return data, nil
}

func (m *Manager) findVerifiedBundledHelper(goos, goarch string) (BundledHelperBinary, int, error) {
	bundle := m.HelperBundleStatus()
	if !bundle.Available {
		return BundledHelperBinary{}, 0, fmt.Errorf("envexec: helper bundle unavailable: %s", bundle.Error)
	}
	wantOS := strings.ToLower(strings.TrimSpace(goos))
	wantArch := strings.ToLower(strings.TrimSpace(goarch))
	for _, b := range bundle.Binaries {
		if b.OS == wantOS && b.Arch == wantArch {
			if !b.Verified {
				return BundledHelperBinary{}, 0, fmt.Errorf("envexec: bundled helper %s/%s (%s) failed SHA-256 verification", wantOS, wantArch, b.Filename)
			}
			return b, bundle.ProtocolVersion, nil
		}
	}
	return BundledHelperBinary{}, 0, fmt.Errorf("envexec: no bundled apex-remote helper for %s/%s in %s", wantOS, wantArch, bundle.Dir)
}
