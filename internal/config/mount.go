package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"apex/internal/exit"
)

// MountSpec represents a validated host-to-guest mount entry (<hostPath>:<guestPath>[:ro|:rw]).
type MountSpec struct {
	Raw       string `json:"raw"`
	HostPath  string `json:"hostPath"`
	GuestPath string `json:"guestPath"`
	ReadOnly  bool   `json:"readOnly"`
	Tag       string `json:"tag,omitempty"` // sanitized VirtioFS/share tag derived from guest basename
}

// ParseMounts parses all raw mount specifications, rejects duplicate guest paths, and ensures unique tags.
func ParseMounts(root string, raw []string) ([]MountSpec, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	specs := make([]MountSpec, 0, len(raw))
	seenGuest := make(map[string]string, len(raw))
	usedTags := make(map[string]int, len(raw))
	for i, entry := range raw {
		spec, err := ParseMountSpec(root, entry)
		if err != nil {
			return nil, fmt.Errorf("environment.mounts[%d]: %w", i, err)
		}
		if prev, dup := seenGuest[spec.GuestPath]; dup {
			return nil, fmt.Errorf("%w: environment.mounts[%d]: duplicate guest path %q (already mounted from %q)",
				exit.Corrupt, i, spec.GuestPath, prev)
		}
		seenGuest[spec.GuestPath] = spec.Raw
		baseTag := spec.Tag
		if n := usedTags[baseTag]; n > 0 {
			candidate := fmt.Sprintf("%s-%d", baseTag, n+1)
			for usedTags[candidate] > 0 {
				n++
				candidate = fmt.Sprintf("%s-%d", baseTag, n+1)
			}
			spec.Tag = candidate
			usedTags[baseTag] = n + 1
			usedTags[candidate] = 1
		} else {
			usedTags[baseTag] = 1
		}
		specs = append(specs, spec)
	}
	return specs, nil
}

// ParseMountSpec parses and validates a single mount entry (<hostPath>:<guestPath>[:ro|:rw]).
// Mounts default to ReadOnly=true (fail-closed) unless :rw is explicitly specified.
func ParseMountSpec(root, raw string) (MountSpec, error) {
	if err := checkSingleLine("mount", raw); err != nil {
		return MountSpec{}, err
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return MountSpec{}, fmt.Errorf("%w: mount specification must not be empty", exit.Corrupt)
	}

	readOnly := true
	specPart := s
	if strings.HasSuffix(s, ":ro") {
		specPart = strings.TrimSuffix(s, ":ro")
		readOnly = true
	} else if strings.HasSuffix(s, ":rw") {
		specPart = strings.TrimSuffix(s, ":rw")
		readOnly = false
	}

	searchStart := 0
	if isWindowsDrivePrefix(specPart) {
		searchStart = 2
	}
	idx := strings.Index(specPart[searchStart:], ":/")
	if idx < 0 {
		return MountSpec{}, fmt.Errorf("%w: invalid mount %q (expected <hostPath>:<guestPath>[:ro|:rw])", exit.Corrupt, raw)
	}
	splitAt := searchStart + idx
	hostPart := strings.TrimSpace(specPart[:splitAt])
	guestPart := specPart[splitAt+1:]

	if hostPart == "" {
		return MountSpec{}, fmt.Errorf("%w: invalid mount %q: host path must not be empty", exit.Corrupt, raw)
	}
	// Reject ':' (other than a Windows drive prefix) and ',' in hostPart to prevent delimiter smuggling
	// into mount specs or downstream `tart run --dir=<tag>:<hostPath>[:ro]`.
	checkPart := hostPart
	if isWindowsDrivePrefix(hostPart) {
		checkPart = hostPart[2:]
	}
	if strings.ContainsAny(checkPart, ":,") {
		return MountSpec{}, fmt.Errorf("%w: invalid mount %q: host path must not contain ':' or ','", exit.Corrupt, raw)
	}
	if strings.Contains(guestPart, ":") {
		return MountSpec{}, fmt.Errorf("%w: invalid mount %q: invalid mode suffix or colon in guest path", exit.Corrupt, raw)
	}
	if err := ValidateGuestWorkDir(guestPart); err != nil {
		return MountSpec{}, fmt.Errorf("%w: invalid mount %q: %v", exit.Corrupt, raw, err)
	}
	guestClean := path.Clean(guestPart)

	resolvedHost, err := resolveMountHostPath(root, hostPart)
	if err != nil {
		return MountSpec{}, fmt.Errorf("%w: invalid mount %q: %v", exit.Corrupt, raw, err)
	}
	if !isForeignWindowsPath(resolvedHost) && !isForeignPOSIXPath(resolvedHost) && filepath.IsAbs(resolvedHost) {
		if err := checkNoDanglingSymlinks(resolvedHost); err != nil {
			return MountSpec{}, fmt.Errorf("%w: mount %q: %v", exit.Corrupt, raw, err)
		}
	}
	if IsSensitiveHostPath(resolvedHost) {
		return MountSpec{}, fmt.Errorf("%w: mount %q exposes sensitive host path %q", exit.Corrupt, raw, resolvedHost)
	}
	if !isForeignWindowsPath(resolvedHost) && !isForeignPOSIXPath(resolvedHost) && filepath.IsAbs(resolvedHost) {
		canon := canonicalPath(resolvedHost)
		if IsSensitiveHostPath(canon) {
			return MountSpec{}, fmt.Errorf("%w: mount %q resolves via symlink to sensitive host path %q", exit.Corrupt, raw, canon)
		}
	}

	return MountSpec{
		Raw:       raw,
		HostPath:  resolvedHost,
		GuestPath: guestClean,
		ReadOnly:  readOnly,
		Tag:       deriveMountTag(guestClean),
	}, nil
}

// ValidateKnownHostsPath validates an SSH UserKnownHostsFile path (empty allowed).
// It rejects control characters, leading '-', '"', trailing '\', root/bare home, escaping relative paths,
// dangling symlinks, sensitive dotfiles/directories, and symlinks pointing to sensitive paths.
// A narrow exception allows the canonical non-symlinked ~/.ssh/known_hosts or ~/.ssh/known_hosts2.
func ValidateKnownHostsPath(root, raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if err := checkSingleLine("environment.knownHostsPath", raw); err != nil {
		return "", err
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("%w: environment.knownHostsPath must not be blank", exit.Corrupt)
	}
	if strings.HasPrefix(s, "-") {
		return "", fmt.Errorf("%w: environment.knownHostsPath must not start with '-'", exit.Corrupt)
	}
	if strings.Contains(s, `"`) {
		return "", fmt.Errorf("%w: environment.knownHostsPath must not contain double quotes", exit.Corrupt)
	}
	if strings.HasSuffix(s, `\`) {
		return "", fmt.Errorf("%w: environment.knownHostsPath must not end with backslash", exit.Corrupt)
	}
	if s == "~" || s == "~/" || s == `~\` {
		return "", fmt.Errorf("%w: environment.knownHostsPath must not be bare home directory", exit.Corrupt)
	}
	if isForeignWindowsPath(s) {
		if isWindowsFSRoot(s) {
			return "", fmt.Errorf("%w: environment.knownHostsPath must not be filesystem root", exit.Corrupt)
		}
		if isSensitiveWindowsPath(s) && !isAllowedWindowsKnownHosts(s) {
			return "", fmt.Errorf("%w: environment.knownHostsPath %q points to a sensitive path", exit.Corrupt, raw)
		}
		if isSensitiveDotfile(strings.ReplaceAll(s[2:], `\`, "/")) {
			return "", fmt.Errorf("%w: environment.knownHostsPath %q points to a sensitive dotfile", exit.Corrupt, raw)
		}
		return s, nil
	}
	if isForeignPOSIXPath(s) {
		clean := path.Clean(s)
		if clean == "/" {
			return "", fmt.Errorf("%w: environment.knownHostsPath must not be filesystem root", exit.Corrupt)
		}
		if isSensitivePOSIXPath(clean) {
			return "", fmt.Errorf("%w: environment.knownHostsPath %q points to a sensitive path", exit.Corrupt, raw)
		}
		if isSensitiveDotfile(clean) {
			return "", fmt.Errorf("%w: environment.knownHostsPath %q points to a sensitive dotfile", exit.Corrupt, raw)
		}
		return clean, nil
	}

	resolved, err := resolveMountHostPath(root, s)
	if err != nil {
		return "", fmt.Errorf("%w: invalid environment.knownHostsPath: %v", exit.Corrupt, err)
	}
	if isSensitiveDotfile(resolved) {
		return "", fmt.Errorf("%w: environment.knownHostsPath %q points to a sensitive dotfile", exit.Corrupt, raw)
	}
	if !filepath.IsAbs(resolved) {
		// root == "" with safe relative path; full resolution & symlink check runs when root is provided.
		return resolved, nil
	}
	if err := checkNoDanglingSymlinks(resolved); err != nil {
		return "", fmt.Errorf("%w: invalid environment.knownHostsPath: %v", exit.Corrupt, err)
	}
	canon := canonicalPath(resolved)
	if isSensitiveDotfile(canon) {
		return "", fmt.Errorf("%w: environment.knownHostsPath %q resolves to sensitive dotfile %q", exit.Corrupt, raw, canon)
	}
	if isAllowedDefaultKnownHosts(resolved) {
		return resolved, nil
	}
	if IsSensitiveHostPath(resolved) || IsSensitiveHostPath(canon) {
		return "", fmt.Errorf("%w: environment.knownHostsPath %q points to a sensitive path", exit.Corrupt, raw)
	}
	return resolved, nil
}

func isAllowedDefaultKnownHosts(resolved string) bool {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	homeClean := filepath.Clean(home)
	sshDir := filepath.Join(homeClean, ".ssh")
	if info, err := os.Lstat(sshDir); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	if info, err := os.Lstat(resolved); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return false
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	canon := canonicalPath(resolved)
	sshCanon := canonicalPath(sshDir)
	for _, name := range []string{"known_hosts", "known_hosts2"} {
		wantClean := filepath.Join(sshDir, name)
		wantCanon := filepath.Join(sshCanon, name)
		if samePath(resolved, wantClean) && samePath(canon, wantCanon) {
			return true
		}
	}
	return false
}

func isAllowedWindowsKnownHosts(p string) bool {
	norm := strings.ToLower(path.Clean(strings.ReplaceAll(p[2:], `\`, "/")))
	parts := strings.Split(strings.TrimPrefix(norm, "/"), "/")
	if len(parts) == 4 && parts[0] == "users" && parts[1] != "" && parts[2] == ".ssh" {
		return parts[3] == "known_hosts" || parts[3] == "known_hosts2"
	}
	return false
}

func isSensitiveDotfile(p string) bool {
	base := strings.ToLower(path.Base(filepath.ToSlash(p)))
	switch base {
	case ".zshrc", ".bashrc", ".bash_profile", ".profile", ".zprofile", ".gitconfig":
		return true
	}
	return false
}

func checkNoDanglingSymlinks(target string) error {
	clean := filepath.Clean(target)
	vol := filepath.VolumeName(clean)
	rest := strings.TrimPrefix(clean, vol)
	cur := vol + string(filepath.Separator)
	for _, comp := range splitPathComponents(rest) {
		cur = filepath.Join(cur, comp)
		info, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("cannot inspect path component %q: %v", cur, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if _, evalErr := filepath.EvalSymlinks(cur); evalErr != nil {
				return fmt.Errorf("path traverses dangling or unresolved symlink %q: %v", cur, evalErr)
			}
		}
	}
	return nil
}

func resolveMountHostPath(root, hostPart string) (string, error) {
	if strings.ContainsFunc(hostPart, unicode.IsControl) {
		return "", fmt.Errorf("host path contains control characters")
	}
	if hostPart == "~" || hostPart == "~/" || hostPart == `~\` {
		return "", fmt.Errorf("host path must not be bare home directory")
	}
	if isForeignWindowsPath(hostPart) {
		if isWindowsFSRoot(hostPart) {
			return "", fmt.Errorf("host path %q must not be filesystem root", hostPart)
		}
		return hostPart, nil
	}
	if isPOSIXFSRoot(hostPart) || isWindowsFSRoot(hostPart) {
		return "", fmt.Errorf("host path %q must not be filesystem root", hostPart)
	}
	if isForeignPOSIXPath(hostPart) {
		clean := path.Clean(hostPart)
		if clean == "/" {
			return "", fmt.Errorf("host path %q must not be filesystem root", hostPart)
		}
		return clean, nil
	}
	if isDriveRelativeBackslashPath(hostPart) {
		return "", fmt.Errorf("host path %q must not be a drive-relative path", hostPart)
	}
	if runtime.GOOS == "windows" && filepath.VolumeName(hostPart) != "" && !filepath.IsAbs(hostPart) {
		return "", fmt.Errorf("host path %q must not be a drive-relative path", hostPart)
	}
	if strings.TrimSpace(root) != "" {
		return ResolvePath(root, hostPart)
	}
	// root == "": used during rootless Config.Validate().
	if strings.HasPrefix(hostPart, "~/") || strings.HasPrefix(hostPart, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", fmt.Errorf("cannot expand home directory")
		}
		joined := filepath.Clean(filepath.Join(home, hostPart[2:]))
		if isFSRoot(joined) || isWindowsFSRoot(joined) {
			return "", fmt.Errorf("host path %q must not be filesystem root", hostPart)
		}
		if samePath(canonicalPath(joined), canonicalPath(home)) {
			return "", fmt.Errorf("host path %q must not be bare home directory", hostPart)
		}
		return joined, nil
	}
	if filepath.IsAbs(hostPart) {
		clean := filepath.Clean(hostPart)
		if isFSRoot(clean) || isWindowsFSRoot(clean) {
			return "", fmt.Errorf("host path %q must not be filesystem root", hostPart)
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" && samePath(canonicalPath(clean), canonicalPath(home)) {
			return "", fmt.Errorf("host path %q must not be bare home directory", hostPart)
		}
		return clean, nil
	}
	clean := filepath.Clean(hostPart)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("relative host path %q escapes repository root", hostPart)
	}
	return clean, nil
}

// IsSensitiveHostPath reports whether resolvedHostPath is a filesystem root, bare $HOME, an ancestor of $HOME,
// or equal to, inside, or an ancestor of a sensitive credential or system path.
func IsSensitiveHostPath(resolvedHostPath string) bool {
	s := strings.TrimSpace(resolvedHostPath)
	if s == "" {
		return true
	}
	if strings.ContainsFunc(s, unicode.IsControl) {
		return true
	}
	if s == "~" || s == "~/" || s == `~\` {
		return true
	}
	if isWindowsFSRoot(s) || isPOSIXFSRoot(s) {
		return true
	}
	if strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return true
		}
		s = filepath.Join(home, s[2:])
	}
	if isForeignWindowsPath(s) {
		return isSensitiveWindowsPath(s)
	}
	if isForeignPOSIXPath(s) {
		return isSensitivePOSIXPath(s)
	}
	if isDriveRelativeBackslashPath(s) {
		posix := path.Clean(strings.ReplaceAll(s, `\`, "/"))
		if posix == "/" || isSensitivePOSIXPath(posix) || isSensitiveWindowsPath("C:"+s) {
			return true
		}
		abs, err := filepath.Abs(s)
		if err != nil {
			return true
		}
		s = abs
	}
	// If relative path is passed directly, treat as non-sensitive only if not escaping; callers normally pass resolved paths.
	if !filepath.IsAbs(s) {
		return false
	}

	clean := filepath.Clean(s)
	if isFSRoot(clean) || isWindowsFSRoot(clean) {
		return true
	}
	canon := canonicalPath(clean)
	if isFSRoot(canon) || isWindowsFSRoot(canon) {
		return true
	}

	for _, cand := range []string{clean, canon} {
		stripped := stripWindowsExtendedPrefix(cand)
		if isWindowsDrivePrefix(stripped) && isSensitiveWindowsPath(stripped) {
			return true
		}
	}

	if home, err := os.UserHomeDir(); err == nil && home != "" {
		homeClean := filepath.Clean(home)
		homeCanon := canonicalPath(homeClean)
		// Reject bare $HOME and any ancestor that would expose $HOME.
		if isWithin(clean, homeClean) || isWithin(canon, homeCanon) {
			return true
		}
		for _, rel := range []string{
			".ssh",
			".aws",
			".gnupg",
			".kube",
			filepath.Join(".config", "gcloud"),
			filepath.Join(".config", "gh"),
			filepath.Join("Library", "Keychains"),
			".azure",
			".docker",
			".npmrc",
			".netrc",
			".git-credentials",
			filepath.Join("Library", "Application Support", "ApexCode"),
			filepath.Join("Library", "Application Support", "ApexCode Canary"),
			filepath.Join(".config", "ApexCode"),
			filepath.Join(".config", "ApexCode Canary"),
			filepath.Join("AppData", "Roaming", "ApexCode"),
			filepath.Join("AppData", "Roaming", "ApexCode Canary"),
			filepath.Join(".claude", ".credentials.json"),
			filepath.Join(".codex", "auth.json"),
			filepath.Join(".gemini", "oauth_creds.json"),
			filepath.Join(".gemini", "google_accounts.json"),
			filepath.Join(".gemini", "antigravity-cli"),
		} {
			sensClean := filepath.Join(homeClean, rel)
			sensCanon := canonicalPath(sensClean)
			if pathsOverlap(sensClean, clean) || pathsOverlap(sensCanon, canon) {
				return true
			}
		}
	}

	if stateDir := strings.TrimSpace(os.Getenv("APEXCODE_STATE_DIR")); stateDir != "" && filepath.IsAbs(stateDir) {
		sensClean := filepath.Clean(stateDir)
		sensCanon := canonicalPath(sensClean)
		if pathsOverlap(sensClean, clean) || pathsOverlap(sensCanon, canon) {
			return true
		}
	}

	if runtime.GOOS != "windows" {
		for _, sysPath := range []string{
			"/etc",
			"/root",
			"/var/run/docker.sock",
			"/private/etc",
			"/private/var/run/docker.sock",
		} {
			sensClean := filepath.Clean(sysPath)
			sensCanon := canonicalPath(sensClean)
			if pathsOverlap(sensClean, clean) || pathsOverlap(sensCanon, canon) {
				return true
			}
		}
	}

	return false
}

func isSensitivePOSIXPath(p string) bool {
	clean := path.Clean(p)
	if clean == "/" || clean == "." || !strings.HasPrefix(clean, "/") {
		return true
	}
	for _, sysPath := range []string{
		"/etc",
		"/root",
		"/var/run/docker.sock",
		"/private/etc",
		"/private/var/run/docker.sock",
	} {
		if posixPathsOverlap(sysPath, clean) {
			return true
		}
	}
	return false
}

func posixPathsOverlap(a, b string) bool {
	return a == b || strings.HasPrefix(b, a+"/") || strings.HasPrefix(a, b+"/")
}

func isSensitiveWindowsPath(p string) bool {
	if isWindowsFSRoot(p) {
		return true
	}
	norm := strings.ToLower(path.Clean(strings.ReplaceAll(p[2:], `\`, "/")))
	parts := strings.Split(strings.TrimPrefix(norm, "/"), "/")
	if len(parts) == 0 || (len(parts) == 1 && parts[0] == "") {
		return true
	}
	if parts[0] == "windows" {
		return true
	}
	// Bare Windows user home C:\Users\<user> or C:\Users.
	if parts[0] == "users" {
		if len(parts) <= 2 {
			return true
		}
		joined := strings.Join(parts[2:], "/")
		for _, rel := range []string{
			".ssh",
			".aws",
			".gnupg",
			".kube",
			".config/gcloud",
			".config/gh",
			"library/keychains",
			".azure",
			".docker",
			".npmrc",
			".netrc",
			".git-credentials",
			"library/application support/apexcode",
			"library/application support/apexcode canary",
			".config/apexcode",
			".config/apexcode canary",
			"appdata/roaming/apexcode",
			"appdata/roaming/apexcode canary",
			".claude/.credentials.json",
			".codex/auth.json",
			".gemini/oauth_creds.json",
			".gemini/google_accounts.json",
			".gemini/antigravity-cli",
		} {
			if joined == rel || strings.HasPrefix(joined, rel+"/") || strings.HasPrefix(rel, joined+"/") {
				return true
			}
		}
	}
	return false
}

func isWindowsDrivePrefix(s string) bool {
	return len(s) >= 2 && isASCIILetter(s[0]) && s[1] == ':' &&
		(len(s) == 2 || s[2] == '\\' || s[2] == '/')
}

func isForeignWindowsPath(s string) bool {
	return runtime.GOOS != "windows" && isWindowsDrivePrefix(s)
}

// isForeignPOSIXPath reports whether s is a POSIX-rooted path (e.g. "/", "/etc", "/opt/tools")
// evaluated on Windows, where filepath.IsAbs returns false for leading '/' without a drive letter.
func isForeignPOSIXPath(s string) bool {
	return runtime.GOOS == "windows" && strings.HasPrefix(s, "/") && !filepath.IsAbs(s)
}

// isDriveRelativeBackslashPath reports whether s is a Windows drive-relative rooted path
// starting with '\' (e.g. "\", "\Windows", "\etc") that is not a UNC path.
func isDriveRelativeBackslashPath(s string) bool {
	return runtime.GOOS == "windows" && strings.HasPrefix(s, `\`) && !filepath.IsAbs(s)
}

func isPOSIXFSRoot(s string) bool {
	if s == "" {
		return false
	}
	if strings.Trim(s, "/") == "" {
		return true
	}
	if runtime.GOOS == "windows" && strings.Trim(s, `/\`) == "" {
		return true
	}
	if strings.HasPrefix(s, "/") && (runtime.GOOS != "windows" || !filepath.IsAbs(s)) {
		return path.Clean(s) == "/"
	}
	if isDriveRelativeBackslashPath(s) {
		return path.Clean(strings.ReplaceAll(s, `\`, "/")) == "/"
	}
	return false
}

func stripWindowsExtendedPrefix(s string) string {
	if strings.HasPrefix(s, `\\?\`) || strings.HasPrefix(s, `\\.\`) {
		if rest := s[4:]; isWindowsDrivePrefix(rest) {
			return rest
		}
	}
	return s
}

func isWindowsFSRoot(s string) bool {
	if !isWindowsDrivePrefix(s) {
		return false
	}
	rest := strings.ReplaceAll(s[2:], `\`, "/")
	rest = strings.Trim(rest, "/")
	return rest == ""
}

func isASCIILetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func deriveMountTag(guestClean string) string {
	base := strings.ToLower(path.Base(guestClean))
	var b strings.Builder
	prevDash := false
	for i := 0; i < len(base); i++ {
		c := base[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' {
			b.WriteByte(c)
			prevDash = false
		} else if c == '-' || !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	tag := strings.Trim(b.String(), "-_")
	if tag == "" {
		return "mount"
	}
	if len(tag) > 32 {
		tag = strings.Trim(tag[:32], "-_")
		if tag == "" {
			return "mount"
		}
	}
	return tag
}
