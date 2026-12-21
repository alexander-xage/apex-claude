package sandbox

import (
	"fmt"
	"os"
	"path/filepath"

	"apex/internal/config"
)

func prepareProcessIsolation(
	goos string,
	baseEnv []string,
	p Policy,
	netPolicy string,
	sandboxDir string,
	cleanup func(),
	command string,
	args []string,
) (PreparedCommand, error) {
	if goos == "windows" && p.Mode == config.SandboxStrict && !p.AllowFallback {
		return PreparedCommand{}, fmt.Errorf("strict OS filesystem/network sandboxing requires macOS, Linux, WSL, or a VM (set allowFallback: true to permit Windows process isolation)")
	}

	tmpDir := filepath.Join(sandboxDir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return PreparedCommand{}, fmt.Errorf("create sandbox tmp dir: %w", err)
	}

	env := selectEnv(baseEnv, p, tmpDir)

	return PreparedCommand{
		Command:        command,
		Args:           cloneSlice(args),
		Dir:            p.WorkspaceRoot,
		Env:            env,
		Backend:        BackendProcessIsolation,
		NetworkPolicy:  netPolicy,
		ProfileSummary: fmt.Sprintf("process-isolation os=%s mode=%s net=%s (fs/net not kernel-enforced)", goos, p.Mode, netPolicy),
		Cleanup:        cleanup,
	}, nil
}

func selectEnv(baseEnv []string, p Policy, tmpDir string) []string {
	if p.ScrubEnv {
		return BuildScrubbedEnv(baseEnv, p.EnvAllowlist, p.ExtraEnv, tmpDir)
	}
	extra := make([]string, 0, len(p.ExtraEnv)+3)
	extra = append(extra, "TMPDIR="+tmpDir, "TEMP="+tmpDir, "TMP="+tmpDir)
	extra = append(extra, p.ExtraEnv...)
	return mergeUnscrubbedEnv(baseEnv, extra)
}
