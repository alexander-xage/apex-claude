package sandbox

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"apex/internal/config"
)

var seatbeltReadSystemRoots = []string{
	"/System",
	"/usr",
	"/bin",
	"/sbin",
	"/Library",
	"/opt/homebrew",
	"/private/etc",
	"/private/var/db",
	"/private/var/select",
	"/dev",
	"/Applications",
}

var seatbeltWriteDevNodes = []string{
	"/dev/null",
	"/dev/tty",
	"/dev/zero",
	"/dev/ptmx",
	"/dev/dtracehelper",
}

func prepareSeatbelt(
	lookPath func(string) (string, error),
	baseEnv []string,
	p Policy,
	netPolicy string,
	sandboxDir string,
	cleanup func(),
	command string,
	args []string,
) (PreparedCommand, error) {
	sandboxExec, err := lookPath("/usr/bin/sandbox-exec")
	if err != nil || sandboxExec == "" {
		sandboxExec, err = lookPath("sandbox-exec")
	}
	if err != nil || sandboxExec == "" {
		if p.AllowFallback {
			return prepareProcessIsolation("darwin", baseEnv, p, netPolicy, sandboxDir, cleanup, command, args)
		}
		return PreparedCommand{}, fmt.Errorf("macOS sandbox-exec not found (fail-closed; set allowFallback to permit process isolation)")
	}

	tmpDir := filepath.Join(sandboxDir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return PreparedCommand{}, fmt.Errorf("create sandbox tmp dir: %w", err)
	}

	profile, err := buildSeatbeltProfile(p, netPolicy, tmpDir)
	if err != nil {
		return PreparedCommand{}, err
	}

	profilePath := filepath.Join(sandboxDir, "profile.sb")
	if err := os.WriteFile(profilePath, []byte(profile), 0o600); err != nil {
		return PreparedCommand{}, fmt.Errorf("write seatbelt profile: %w", err)
	}

	env := selectEnv(baseEnv, p, tmpDir)
	wrappedArgs := make([]string, 0, len(args)+4)
	wrappedArgs = append(wrappedArgs, "-f", profilePath, "--", command)
	wrappedArgs = append(wrappedArgs, args...)

	return PreparedCommand{
		Command:        sandboxExec,
		Args:           wrappedArgs,
		Dir:            p.WorkspaceRoot,
		Env:            env,
		Backend:        BackendSeatbelt,
		NetworkPolicy:  netPolicy,
		ProfileSummary: fmt.Sprintf("seatbelt mode=%s net=%s ro=%d rw=%d deny=%d", p.Mode, netPolicy, len(p.ReadOnlyPaths), len(p.WritablePaths), len(p.DenyPaths)),
		ProfileContent: profile,
		Cleanup:        cleanup,
	}, nil
}

func buildSeatbeltProfile(p Policy, netPolicy, sandboxTmpDir string) (string, error) {
	var b strings.Builder
	b.WriteString("(version 1)\n")
	b.WriteString("(deny default)\n")
	b.WriteString("(allow process-exec)\n")
	b.WriteString("(allow process-fork)\n")
	b.WriteString("(allow process-info* (target same-sandbox))\n")
	b.WriteString("(allow signal (target same-sandbox))\n")
	b.WriteString("(allow sysctl-read)\n")
	b.WriteString("(allow mach-lookup)\n")
	b.WriteString("(allow ipc-posix-shm*)\n")
	b.WriteString("(allow pseudo-tty)\n")

	wsPaths := expandWithCanonical([]string{p.WorkspaceRoot})
	tmpPaths := expandWithCanonical([]string{sandboxTmpDir})
	roPaths := expandWithCanonical(p.ReadOnlyPaths)
	rwPaths := expandWithCanonical(p.WritablePaths)
	sysROPaths := expandWithCanonical(p.SystemReadOnlyPaths)
	sysRWPaths := expandWithCanonical(p.SystemWritablePaths)

	// Allow metadata traversal along ancestors and top-level symlink aliases (/var, /etc, /tmp).
	metaSet := make(map[string]struct{})
	addMeta := func(lit string) error {
		clean := cleanSBPLPath(lit)
		if _, ok := metaSet[clean]; ok {
			return nil
		}
		esc, err := escapeSBPLString(clean)
		if err != nil {
			return err
		}
		metaSet[clean] = struct{}{}
		fmt.Fprintf(&b, "(allow file-read-metadata (literal %s))\n", esc)
		return nil
	}
	for _, alias := range []string{"/", "/etc", "/var", "/tmp", "/private", "/private/var", "/Users"} {
		if err := addMeta(alias); err != nil {
			return "", err
		}
	}
	for _, group := range [][]string{wsPaths, tmpPaths, sysROPaths, sysRWPaths, roPaths, rwPaths} {
		for _, target := range group {
			cur := target
			for {
				var parent string
				if isForeignPOSIXPath(cur) {
					parent = path.Dir(cur)
				} else {
					parent = filepath.Dir(cur)
				}
				if err := addMeta(parent); err != nil {
					return "", err
				}
				if parent == cur {
					break
				}
				cur = parent
			}
		}
	}

	// Read-only root inode data (required by macOS libSystem/dyld; does NOT grant subpath access).
	b.WriteString("(allow file-read-data (literal \"/\"))\n")
	// Read-only system roots.
	for _, root := range seatbeltReadSystemRoots {
		esc, err := escapeSBPLString(root)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "(allow file-read* (subpath %s))\n", esc)
	}

	// Read access to workspace, sandbox temp, trusted system paths, explicit RO and RW paths.
	for _, group := range [][]string{wsPaths, tmpPaths, sysROPaths, sysRWPaths, roPaths, rwPaths} {
		for _, rp := range group {
			esc, err := escapeSBPLString(rp)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&b, "(allow file-read* (subpath %s))\n", esc)
		}
	}

	// Write access ONLY to workspace, sandbox temp, safe /dev nodes, trusted system writable paths, and explicit WritablePaths.
	for _, group := range [][]string{wsPaths, tmpPaths, sysRWPaths, rwPaths} {
		for _, wp := range group {
			esc, err := escapeSBPLString(wp)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&b, "(allow file-write* (subpath %s))\n", esc)
		}
	}
	for _, dev := range seatbeltWriteDevNodes {
		esc, err := escapeSBPLString(dev)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "(allow file-write* (literal %s))\n", esc)
	}
	b.WriteString("(allow file-write* (regex #\"^/dev/ttys[0-9]+$\"))\n")
	b.WriteString("(allow file-ioctl (literal \"/dev/tty\") (literal \"/dev/ptmx\") (literal \"/dev/dtracehelper\") (regex #\"^/dev/ttys[0-9]+$\"))\n")

	// Network policy.
	switch netPolicy {
	case config.NetworkAllow:
		b.WriteString("(allow network*)\n")
	case config.NetworkLoopback:
		// Note: macOS Seatbelt SBPL only accepts "localhost:*" (numeric IP literals like "127.0.0.1:*"
		// or "0.0.0.0:*" are syntax errors). XNU classifies all external destinations as non-localhost
		// (denied), while allowing loopback IPC as well as wildcard binds (0.0.0.0/::) and local
		// interface IPs routed via lo0. Use NetworkDeny to block all sockets completely.
		b.WriteString("(allow system-socket)\n")
		b.WriteString("(allow network-bind (local ip \"localhost:*\"))\n")
		b.WriteString("(allow network-inbound (local ip \"localhost:*\"))\n")
		b.WriteString("(allow network-outbound (remote ip \"localhost:*\"))\n")
		for _, tp := range tmpPaths {
			esc, err := escapeSBPLString(tp)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&b, "(allow network-bind (local unix-socket (subpath %s)))\n", esc)
			fmt.Fprintf(&b, "(allow network-outbound (remote unix-socket (subpath %s)))\n", esc)
		}
	case config.NetworkDeny:
		// Intentionally no network allow rules (denied by default).
	default:
		return "", fmt.Errorf("unsupported network policy %q", netPolicy)
	}

	// SBPL precedence: later rules override earlier rules, so explicit denies come LAST.
	denySeen := make(map[string]struct{})
	emitDeny := func(dp string) error {
		clean := cleanSBPLPath(dp)
		if _, ok := denySeen[clean]; ok {
			return nil
		}
		esc, err := escapeSBPLString(clean)
		if err != nil {
			return err
		}
		denySeen[clean] = struct{}{}
		fmt.Fprintf(&b, "(deny file-read* file-write* (subpath %s))\n", esc)
		return nil
	}
	for _, sp := range sensitiveUserPaths() {
		if err := emitDeny(sp); err != nil {
			return "", err
		}
	}
	for _, dp := range expandWithCanonical(p.DenyPaths) {
		if err := emitDeny(dp); err != nil {
			return "", err
		}
	}
	denyWriteSeen := make(map[string]struct{})
	for _, pp := range persistenceAndDotfilePaths() {
		clean := cleanSBPLPath(pp)
		if _, ok := denyWriteSeen[clean]; ok {
			continue
		}
		esc, err := escapeSBPLString(clean)
		if err != nil {
			return "", err
		}
		denyWriteSeen[clean] = struct{}{}
		fmt.Fprintf(&b, "(deny file-write* (subpath %s))\n", esc)
	}

	return b.String(), nil
}

func cleanSBPLPath(p string) string {
	if isForeignPOSIXPath(p) {
		return path.Clean(p)
	}
	return filepath.Clean(p)
}

// escapeSBPLString quotes s as an SBPL string literal, rejecting NUL and control characters.
func escapeSBPLString(s string) (string, error) {
	if strings.ContainsFunc(s, unicode.IsControl) {
		return "", fmt.Errorf("seatbelt path %q contains control character", s)
	}
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' || c == '"' {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	b.WriteByte('"')
	return b.String(), nil
}
