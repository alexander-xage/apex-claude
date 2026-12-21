package envexec

import (
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"apex/internal/config"
)

// MapHostToGuest maps a host filesystem path to a guest POSIX path using (in order):
//  1. Explicit configured mounts (longest host prefix wins),
//  2. RepoRoot -> Config.WorkDir,
//  3. WSL drive (/mnt/<drive>/...) and UNC (\\wsl$\<distro>\... or \\wsl.localhost\<distro>\...) conversions.
func MapHostToGuest(spec WorkspaceSpec, mounts []config.MountSpec, hostPath string) (string, bool) {
	target := normalizedTarget(spec.Config.Target)
	if hostPath == "" {
		return "", false
	}
	if target == config.EnvLocal {
		return filepath.Clean(hostPath), true
	}

	// 1. Check explicit mounts (longest HostPath match wins).
	var bestMount *config.MountSpec
	var bestRel string
	var bestLen int
	for i := range mounts {
		m := &mounts[i]
		if rel, ok := matchHostPrefix(hostPath, m.HostPath); ok {
			if len(m.HostPath) > bestLen {
				bestMount = m
				bestRel = rel
				bestLen = len(m.HostPath)
			}
		}
	}
	if bestMount != nil {
		return joinGuestRel(bestMount.GuestPath, bestRel), true
	}

	// 2. RepoRoot -> WorkDir.
	if spec.RepoRoot != "" && spec.Config.WorkDir != "" {
		if rel, ok := matchHostPrefix(hostPath, spec.RepoRoot); ok {
			return joinGuestRel(spec.Config.WorkDir, rel), true
		}
	}

	// 3. WSL-specific Windows <-> POSIX conversions.
	if target == config.EnvWSL {
		if p, ok := windowsUNCToWSL(hostPath, spec.Config.Distro); ok {
			return p, true
		}
		if p, ok := windowsDriveToWSL(hostPath); ok {
			return p, true
		}
	}

	return "", false
}

// MapGuestToHost maps a guest POSIX path back to a host path using (in order):
//  1. Explicit configured mounts (longest guest prefix wins),
//  2. Config.WorkDir -> RepoRoot,
//  3. WSL /mnt/<drive>/... -> <DRIVE>:\... and POSIX -> \\wsl.localhost\<distro>\... conversions.
func MapGuestToHost(spec WorkspaceSpec, mounts []config.MountSpec, guestPath string) (string, bool) {
	target := normalizedTarget(spec.Config.Target)
	if guestPath == "" {
		return "", false
	}
	if target == config.EnvLocal {
		return filepath.Clean(guestPath), true
	}
	cleanGuest := path.Clean(strings.ReplaceAll(guestPath, `\`, `/`))
	if !strings.HasPrefix(cleanGuest, "/") {
		return "", false
	}

	// 1. Check explicit mounts (longest GuestPath match wins).
	var bestMount *config.MountSpec
	var bestRel string
	var bestLen int
	for i := range mounts {
		m := &mounts[i]
		g := path.Clean(m.GuestPath)
		if rel, ok := matchPosixPrefix(cleanGuest, g); ok {
			if len(g) > bestLen {
				bestMount = m
				bestRel = rel
				bestLen = len(g)
			}
		}
	}
	if bestMount != nil {
		return joinHostRel(bestMount.HostPath, bestRel), true
	}

	// 2. WorkDir -> RepoRoot.
	if spec.RepoRoot != "" && spec.Config.WorkDir != "" {
		wd := path.Clean(spec.Config.WorkDir)
		if rel, ok := matchPosixPrefix(cleanGuest, wd); ok {
			return joinHostRel(spec.RepoRoot, rel), true
		}
	}

	// 3. WSL-specific POSIX -> Windows conversions.
	if target == config.EnvWSL {
		if win, ok := wslMntToWindowsDrive(cleanGuest); ok {
			return win, true
		}
		if spec.Config.Distro != "" {
			winRel := strings.ReplaceAll(strings.TrimPrefix(cleanGuest, "/"), "/", `\`)
			if winRel == "" {
				return `\\wsl.localhost\` + spec.Config.Distro, true
			}
			return `\\wsl.localhost\` + spec.Config.Distro + `\` + winRel, true
		}
	}

	return "", false
}

func isWindowsDrivePath(p string) bool {
	return len(p) >= 2 && unicode.IsLetter(rune(p[0])) && p[1] == ':' &&
		(len(p) == 2 || p[2] == '\\' || p[2] == '/')
}

func normalizeSlashes(p string) string {
	return strings.ReplaceAll(p, `\`, `/`)
}

func matchHostPrefix(target, prefix string) (string, bool) {
	if prefix == "" || target == "" {
		return "", false
	}
	if isWindowsDrivePath(prefix) || isWindowsDrivePath(target) {
		tNorm := strings.TrimSuffix(path.Clean(normalizeSlashes(target)), "/")
		pNorm := strings.TrimSuffix(path.Clean(normalizeSlashes(prefix)), "/")
		if len(tNorm) < len(pNorm) {
			return "", false
		}
		if !strings.EqualFold(tNorm[:len(pNorm)], pNorm) {
			return "", false
		}
		if len(tNorm) == len(pNorm) {
			return "", true
		}
		if tNorm[len(pNorm)] != '/' {
			return "", false
		}
		return tNorm[len(pNorm)+1:], true
	}
	tClean := filepath.Clean(target)
	pClean := filepath.Clean(prefix)
	if tClean == pClean {
		return "", true
	}
	if pClean == "/" {
		return strings.TrimPrefix(tClean, "/"), true
	}
	if strings.HasPrefix(tClean, pClean+"/") {
		return normalizeSlashes(strings.TrimPrefix(tClean, pClean+"/")), true
	}
	return "", false
}

func matchPosixPrefix(target, prefix string) (string, bool) {
	if target == prefix {
		return "", true
	}
	if prefix == "/" {
		return strings.TrimPrefix(target, "/"), true
	}
	if strings.HasPrefix(target, prefix+"/") {
		return strings.TrimPrefix(target, prefix+"/"), true
	}
	return "", false
}

func joinGuestRel(guestRoot, rel string) string {
	base := path.Clean(guestRoot)
	if rel == "" {
		return base
	}
	return path.Clean(base + "/" + normalizeSlashes(rel))
}

func joinHostRel(hostRoot, rel string) string {
	if rel == "" {
		return hostRoot
	}
	if isWindowsDrivePath(hostRoot) || strings.HasPrefix(hostRoot, `\\`) {
		base := strings.TrimRight(hostRoot, `\/`)
		return base + `\` + strings.ReplaceAll(rel, "/", `\`)
	}
	return filepath.Join(hostRoot, filepath.FromSlash(rel))
}

func windowsDriveToWSL(p string) (string, bool) {
	if !isWindowsDrivePath(p) {
		return "", false
	}
	drive := strings.ToLower(p[:1])
	rest := ""
	if len(p) > 2 {
		rest = normalizeSlashes(p[2:])
	}
	if rest == "" || rest == "/" {
		return "/mnt/" + drive, true
	}
	return path.Clean("/mnt/" + drive + "/" + strings.TrimPrefix(rest, "/")), true
}

func wslMntToWindowsDrive(guestPath string) (string, bool) {
	// Match /mnt/<single-letter> or /mnt/<single-letter>/...
	if !strings.HasPrefix(guestPath, "/mnt/") || len(guestPath) < 6 {
		return "", false
	}
	drive := rune(guestPath[5])
	if !unicode.IsLetter(drive) {
		return "", false
	}
	if len(guestPath) == 6 {
		return strings.ToUpper(string(drive)) + `:\`, true
	}
	if guestPath[6] != '/' {
		return "", false
	}
	rest := strings.ReplaceAll(guestPath[7:], "/", `\`)
	return strings.ToUpper(string(drive)) + `:\` + rest, true
}

func windowsUNCToWSL(p, expectedDistro string) (string, bool) {
	var rest string
	switch {
	case strings.HasPrefix(strings.ToLower(p), `\\wsl.localhost\`):
		rest = p[len(`\\wsl.localhost\`):]
	case strings.HasPrefix(strings.ToLower(p), `\\wsl$\`):
		rest = p[len(`\\wsl$\`):]
	default:
		return "", false
	}
	distro, tail, _ := strings.Cut(rest, `\`)
	if distro == "" {
		return "", false
	}
	if expectedDistro != "" && !strings.EqualFold(distro, expectedDistro) {
		return "", false
	}
	if tail == "" {
		return "/", true
	}
	return path.Clean("/" + normalizeSlashes(tail)), true
}
