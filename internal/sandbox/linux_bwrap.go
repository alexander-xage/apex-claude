package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"apex/internal/config"
)

var bwrapSystemRoots = []string{
	"/usr",
	"/bin",
	"/sbin",
	"/lib",
	"/lib64",
	"/etc",
	"/opt",
}

var bwrapDNSRoots = []string{
	"/run/systemd/resolve",
	"/run/WSL",
}

func prepareBubblewrap(
	goos string,
	lookPath func(string) (string, error),
	baseEnv []string,
	p Policy,
	netPolicy string,
	sandboxDir string,
	cleanup func(),
	command string,
	args []string,
) (PreparedCommand, error) {
	bwrapPath, err := lookPath("bwrap")
	if err != nil || bwrapPath == "" {
		if p.AllowFallback {
			return prepareProcessIsolation(goos, baseEnv, p, netPolicy, sandboxDir, cleanup, command, args)
		}
		return PreparedCommand{}, fmt.Errorf("bubblewrap (bwrap) not found (fail-closed; set allowFallback to permit process isolation)")
	}

	if err := validateBwrapArgPath("workspaceRoot", p.WorkspaceRoot); err != nil {
		return PreparedCommand{}, err
	}
	for i, rp := range p.ReadOnlyPaths {
		if err := validateBwrapArgPath(fmt.Sprintf("readOnlyPaths[%d]", i), rp); err != nil {
			return PreparedCommand{}, err
		}
	}
	for i, wp := range p.WritablePaths {
		if err := validateBwrapArgPath(fmt.Sprintf("writablePaths[%d]", i), wp); err != nil {
			return PreparedCommand{}, err
		}
	}
	for i, dp := range p.DenyPaths {
		if err := validateBwrapArgPath(fmt.Sprintf("denyPaths[%d]", i), dp); err != nil {
			return PreparedCommand{}, err
		}
	}
	for i, srp := range p.SystemReadOnlyPaths {
		if err := validateBwrapArgPath(fmt.Sprintf("systemReadOnlyPaths[%d]", i), srp); err != nil {
			return PreparedCommand{}, err
		}
	}
	for i, swp := range p.SystemWritablePaths {
		if err := validateBwrapArgPath(fmt.Sprintf("systemWritablePaths[%d]", i), swp); err != nil {
			return PreparedCommand{}, err
		}
	}

	tmpDir := filepath.Join(sandboxDir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return PreparedCommand{}, fmt.Errorf("create sandbox tmp dir: %w", err)
	}

	env := selectEnv(baseEnv, p, tmpDir)
	checkLive := goos == runtime.GOOS

	bwrapArgs := []string{
		"--die-with-parent",
		"--new-session",
		"--unshare-pid",
		"--unshare-ipc",
		"--unshare-uts",
	}
	if netPolicy == config.NetworkDeny || netPolicy == config.NetworkLoopback {
		bwrapArgs = append(bwrapArgs, "--unshare-net")
	}
	bwrapArgs = append(bwrapArgs, "--clearenv")

	for _, root := range bwrapSystemRoots {
		if checkLive {
			if _, statErr := os.Stat(root); statErr != nil {
				continue
			}
		}
		bwrapArgs = append(bwrapArgs, "--ro-bind", root, root)
	}
	if checkLive {
		boundDNS := make(map[string]struct{}, len(bwrapDNSRoots)+1)
		for _, dnsRoot := range bwrapDNSRoots {
			if _, statErr := os.Stat(dnsRoot); statErr == nil {
				boundDNS[dnsRoot] = struct{}{}
				bwrapArgs = append(bwrapArgs, "--ro-bind", dnsRoot, dnsRoot)
			}
		}
		// If /etc/resolv.conf symlinks outside /etc (and outside already-bound DNS dirs), ro-bind its target too.
		if resolved, evalErr := filepath.EvalSymlinks("/etc/resolv.conf"); evalErr == nil && resolved != "" {
			if !isWithinPath("/etc", resolved) {
				already := false
				for root := range boundDNS {
					if isWithinPath(root, resolved) {
						already = true
						break
					}
				}
				if !already && !strings.ContainsRune(resolved, 0) && !strings.HasPrefix(resolved, "-") {
					if _, statErr := os.Stat(resolved); statErr == nil {
						bwrapArgs = append(bwrapArgs, "--ro-bind", resolved, resolved)
					}
				}
			}
		}
	}

	bwrapArgs = append(bwrapArgs,
		"--proc", "/proc",
		"--dev", "/dev",
		"--tmpfs", "/tmp",
		"--bind", p.WorkspaceRoot, p.WorkspaceRoot,
	)

	if err := validateBwrapArgPath("sandboxTmpDir", tmpDir); err != nil {
		return PreparedCommand{}, err
	}
	bwrapArgs = append(bwrapArgs, "--bind", tmpDir, tmpDir)

	for _, srp := range p.SystemReadOnlyPaths {
		if checkLive {
			if _, statErr := os.Stat(srp); statErr != nil {
				continue
			}
		}
		bwrapArgs = append(bwrapArgs, "--ro-bind", srp, srp)
	}
	for _, swp := range p.SystemWritablePaths {
		if checkLive {
			if _, statErr := os.Stat(swp); statErr != nil {
				continue
			}
		}
		bwrapArgs = append(bwrapArgs, "--bind", swp, swp)
	}
	for _, rp := range p.ReadOnlyPaths {
		bwrapArgs = append(bwrapArgs, "--ro-bind", rp, rp)
	}
	for _, wp := range p.WritablePaths {
		bwrapArgs = append(bwrapArgs, "--bind", wp, wp)
	}

	// Best-effort masking of existing sensitive user paths and DenyPaths inside the mount namespace.
	if checkLive {
		masked := make(map[string]struct{})
		maskPath := func(target string) {
			if target == "" || strings.ContainsRune(target, 0) || strings.HasPrefix(target, "-") {
				return
			}
			clean := filepath.Clean(target)
			if _, seen := masked[clean]; seen {
				return
			}
			info, statErr := os.Stat(clean)
			if statErr != nil {
				return
			}
			masked[clean] = struct{}{}
			if info.IsDir() {
				bwrapArgs = append(bwrapArgs, "--tmpfs", clean)
			} else if info.Mode().IsRegular() {
				bwrapArgs = append(bwrapArgs, "--ro-bind", "/dev/null", clean)
			}
		}
		for _, sp := range sensitiveUserPaths() {
			maskPath(sp)
		}
		for _, dp := range p.DenyPaths {
			maskPath(dp)
		}
	}

	bwrapArgs = append(bwrapArgs, "--chdir", p.WorkspaceRoot)

	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || k == "" || strings.HasPrefix(k, "-") || strings.ContainsRune(k, 0) || strings.ContainsRune(v, 0) {
			continue
		}
		bwrapArgs = append(bwrapArgs, "--setenv", k, v)
	}

	bwrapArgs = append(bwrapArgs, "--", command)
	bwrapArgs = append(bwrapArgs, args...)

	return PreparedCommand{
		Command:        bwrapPath,
		Args:           bwrapArgs,
		Dir:            p.WorkspaceRoot,
		Env:            env,
		Backend:        BackendBubblewrap,
		NetworkPolicy:  netPolicy,
		ProfileSummary: fmt.Sprintf("bwrap mode=%s net=%s ro=%d rw=%d deny=%d", p.Mode, netPolicy, len(p.ReadOnlyPaths), len(p.WritablePaths), len(p.DenyPaths)),
		Cleanup:        cleanup,
	}, nil
}

func validateBwrapArgPath(field, p string) error {
	if strings.ContainsRune(p, 0) {
		return fmt.Errorf("%s contains NUL byte", field)
	}
	if strings.HasPrefix(p, "-") {
		return fmt.Errorf("%s %q must not start with '-'", field, p)
	}
	return nil
}
