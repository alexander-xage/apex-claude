package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"apex/internal/config"
	"apex/internal/exit"
	"apex/internal/repo"
	"apex/internal/sandbox"
)

type envSandboxView struct {
	Mode          string `json:"mode,omitempty"`
	Network       string `json:"network,omitempty"`
	AllowFallback bool   `json:"allowFallback,omitempty"`
}

type envBinaryStatus struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Path      string `json:"path,omitempty"`
}

type envStatusView struct {
	Root                string               `json:"root"`
	ConfigPath          string               `json:"configPath,omitempty"`
	Target              string               `json:"target"`
	Distro              string               `json:"distro,omitempty"`
	VMName              string               `json:"vmName,omitempty"`
	Host                string               `json:"host,omitempty"`
	User                string               `json:"user,omitempty"`
	Port                int                  `json:"port,omitempty"`
	WorkDir             string               `json:"workDir,omitempty"`
	CredentialID        string               `json:"credentialId,omitempty"`
	HostKeyPolicy       string               `json:"hostKeyPolicy,omitempty"`
	HostFingerprint     string               `json:"hostFingerprint,omitempty"`
	AutoStart           bool                 `json:"autoStart,omitempty"`
	ForwardMCP          *bool                `json:"forwardMcp,omitempty"`
	Sandbox             *envSandboxView      `json:"sandbox,omitempty"`
	SandboxCapabilities sandbox.Capabilities `json:"sandboxCapabilities"`
	HelperMode          string               `json:"helperMode,omitempty"`
	HelperPath          string               `json:"helperPath,omitempty"`
	RemoteDaemonAddr    string               `json:"remoteDaemonAddr,omitempty"`
	Mounts              []config.MountSpec   `json:"mounts,omitempty"`
	Binaries            []envBinaryStatus    `json:"binaries"`
}

type envCheckView struct {
	OK                  bool                 `json:"ok"`
	Root                string               `json:"root"`
	ConfigPath          string               `json:"configPath,omitempty"`
	Target              string               `json:"target"`
	Sandbox             *envSandboxView      `json:"sandbox,omitempty"`
	SandboxCapabilities sandbox.Capabilities `json:"sandboxCapabilities"`
	HelperMode          string               `json:"helperMode,omitempty"`
	HelperPath          string               `json:"helperPath,omitempty"`
	RemoteDaemonAddr    string               `json:"remoteDaemonAddr,omitempty"`
	Mounts              []config.MountSpec   `json:"mounts,omitempty"`
}

type envMapView struct {
	Input     string `json:"input"`
	Output    string `json:"output"`
	Direction string `json:"direction"`
	Rule      string `json:"rule"`
	ReadOnly  bool   `json:"readOnly,omitempty"`
	Mount     string `json:"mount,omitempty"`
}

func envCmd(dir string, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return usageErr("env needs a verb: status, check or map")
	}
	sub, args := args[0], args[1:]
	if sub == "-h" || sub == "--help" {
		return flag.ErrHelp
	}
	fs := flag.NewFlagSet("env "+sub, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")
	var toGuest, toHost *bool

	switch sub {
	case "status", "check":
	case "map":
		toGuest = fs.Bool("to-guest", false, "")
		toHost = fs.Bool("to-host", false, "")
	default:
		return usageErr("unknown env verb %q", sub)
	}

	pos, err := parseInterleaved(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return err
	}
	if err != nil {
		return usageErr("%v", err)
	}

	switch sub {
	case "status", "check":
		if len(pos) != 0 {
			return usageErr("env %s takes no arguments, got %d", sub, len(pos))
		}
	case "map":
		if len(pos) != 1 {
			return usageErr("env map takes 1 path argument, got %d", len(pos))
		}
		if *toGuest && *toHost {
			return usageErr("--to-guest and --to-host are mutually exclusive")
		}
		if strings.TrimSpace(pos[0]) == "" {
			return usageErr("path argument must not be empty")
		}
	}

	root, err := repo.Main(dir)
	if err != nil {
		return err
	}
	cfg, cfgPath, err := config.Load(root)
	if err != nil {
		return err
	}

	var envCfg config.EnvironmentConfig
	if cfg != nil {
		envCfg = cfg.Environment
	}
	target := envCfg.Target
	if target == "" {
		target = config.EnvLocal
	}

	var mounts []config.MountSpec
	if len(envCfg.Mounts) > 0 {
		mounts, err = config.ParseMounts(root, envCfg.Mounts)
		if err != nil {
			return err
		}
	}

	var sbView *envSandboxView
	if envCfg.Sandbox != nil {
		sbView = &envSandboxView{
			Mode:          envCfg.Sandbox.Mode,
			Network:       envCfg.Sandbox.Network,
			AllowFallback: envCfg.Sandbox.AllowFallback,
		}
	}
	sbCaps := sandbox.DetectCapabilities()

	switch sub {
	case "status":
		v := envStatusView{
			Root:                root,
			ConfigPath:          cfgPath,
			Target:              target,
			Distro:              envCfg.Distro,
			VMName:              envCfg.VMName,
			Host:                envCfg.Host,
			User:                envCfg.User,
			Port:                envCfg.Port,
			WorkDir:             envCfg.WorkDir,
			CredentialID:        envCfg.CredentialID,
			HostKeyPolicy:       envCfg.HostKeyPolicy,
			HostFingerprint:     envCfg.HostFingerprint,
			AutoStart:           envCfg.AutoStart,
			ForwardMCP:          envCfg.ForwardMCP,
			Sandbox:             sbView,
			SandboxCapabilities: sbCaps,
			HelperMode:          envCfg.HelperMode,
			HelperPath:          envCfg.HelperPath,
			RemoteDaemonAddr:    envCfg.RemoteDaemonAddr,
			Mounts:              mounts,
			Binaries:            probeEnvBinaries(),
		}
		if *asJSON {
			return printJSON(stdout, v)
		}
		fmt.Fprintf(stdout, "target: %s\n", v.Target)
		if v.ConfigPath != "" {
			fmt.Fprintf(stdout, "config: %s\n", v.ConfigPath)
		}
		if v.Distro != "" {
			fmt.Fprintf(stdout, "distro: %s\n", v.Distro)
		}
		if v.VMName != "" {
			fmt.Fprintf(stdout, "vm: %s\n", v.VMName)
		}
		if v.Host != "" {
			fmt.Fprintf(stdout, "host: %s\n", v.Host)
		}
		if v.User != "" {
			fmt.Fprintf(stdout, "user: %s\n", v.User)
		}
		if v.Port != 0 {
			fmt.Fprintf(stdout, "port: %d\n", v.Port)
		}
		if v.WorkDir != "" {
			fmt.Fprintf(stdout, "workDir: %s\n", v.WorkDir)
		}
		if v.CredentialID != "" {
			fmt.Fprintf(stdout, "credentialId: %s\n", v.CredentialID)
		}
		if v.HostKeyPolicy != "" {
			fmt.Fprintf(stdout, "hostKeyPolicy: %s\n", v.HostKeyPolicy)
		}
		if v.HostFingerprint != "" {
			fmt.Fprintf(stdout, "hostFingerprint: %s\n", v.HostFingerprint)
		}
		if v.AutoStart {
			fmt.Fprintf(stdout, "autoStart: true\n")
		}
		if v.ForwardMCP != nil {
			fmt.Fprintf(stdout, "forwardMcp: %v\n", *v.ForwardMCP)
		}
		if v.Sandbox != nil {
			mode := v.Sandbox.Mode
			if mode == "" {
				mode = "off"
			}
			netPol := v.Sandbox.Network
			if netPol == "" {
				netPol = "default"
			}
			fmt.Fprintf(stdout, "sandbox: mode=%s network=%s allowFallback=%v\n", mode, netPol, v.Sandbox.AllowFallback)
		}
		fmt.Fprintf(stdout, "sandboxBackend: %s (available=%v, fsReadOnly=%v, networkIsolation=%v)\n",
			v.SandboxCapabilities.Backend, v.SandboxCapabilities.Available, v.SandboxCapabilities.FSReadOnlyEnforced, v.SandboxCapabilities.NetworkIsolation)
		if v.HelperMode != "" {
			fmt.Fprintf(stdout, "helperMode: %s\n", v.HelperMode)
		}
		if v.HelperPath != "" {
			fmt.Fprintf(stdout, "helperPath: %s\n", v.HelperPath)
		}
		if v.RemoteDaemonAddr != "" {
			fmt.Fprintf(stdout, "remoteDaemonAddr: %s\n", v.RemoteDaemonAddr)
		}
		for _, m := range v.Mounts {
			mode := "ro"
			if !m.ReadOnly {
				mode = "rw"
			}
			fmt.Fprintf(stdout, "mount: %s -> %s (%s)\n", m.HostPath, m.GuestPath, mode)
		}
		for _, b := range v.Binaries {
			if b.Available {
				fmt.Fprintf(stdout, "bin %s: available (%s)\n", b.Name, b.Path)
			} else {
				fmt.Fprintf(stdout, "bin %s: missing\n", b.Name)
			}
		}
		return nil

	case "check":
		if envCfg.KnownHostsPath != "" {
			if _, err := config.ValidateKnownHostsPath(root, envCfg.KnownHostsPath); err != nil {
				return err
			}
		}
		if err := config.ValidateHelperPath(envCfg.HelperPath); err != nil {
			return err
		}
		if err := config.ValidateRemoteDaemonAddr(envCfg.RemoteDaemonAddr); err != nil {
			return err
		}
		if envCfg.RemoteTLSCACert != "" {
			if _, err := config.ValidateTLSFilePath(root, "environment.remoteTlsCaCert", envCfg.RemoteTLSCACert); err != nil {
				return err
			}
		}
		if cfg != nil {
			if err := cfg.Validate(); err != nil {
				return err
			}
		}
		v := envCheckView{
			OK:                  true,
			Root:                root,
			ConfigPath:          cfgPath,
			Target:              target,
			Sandbox:             sbView,
			SandboxCapabilities: sbCaps,
			HelperMode:          envCfg.HelperMode,
			HelperPath:          envCfg.HelperPath,
			RemoteDaemonAddr:    envCfg.RemoteDaemonAddr,
			Mounts:              mounts,
		}
		if *asJSON {
			return printJSON(stdout, v)
		}
		if cfgPath == "" {
			fmt.Fprintf(stdout, "ok: no static config (%s, target=%s, sandboxBackend=%s)\n", root, target, sbCaps.Backend)
		} else {
			fmt.Fprintf(stdout, "ok: %s (target=%s, mounts=%d, sandboxBackend=%s)\n", cfgPath, target, len(mounts), sbCaps.Backend)
		}
		return nil

	case "map":
		inPath := pos[0]
		direction := inferMapDirection(target, envCfg.WorkDir, mounts, inPath, *toGuest, *toHost)
		v, err := mapEnvPath(root, target, envCfg.WorkDir, mounts, inPath, direction)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(stdout, v)
		}
		fmt.Fprintln(stdout, v.Output)
		return nil
	}
	return nil
}

func probeEnvBinaries() []envBinaryStatus {
	names := []string{"wsl", "tart", "ssh"}
	out := make([]envBinaryStatus, 0, len(names))
	for _, name := range names {
		p, err := exec.LookPath(name)
		if err != nil {
			out = append(out, envBinaryStatus{Name: name, Available: false})
		} else {
			out = append(out, envBinaryStatus{Name: name, Available: true, Path: p})
		}
	}
	return out
}

func inferMapDirection(target, workDir string, mounts []config.MountSpec, inPath string, toGuest, toHost bool) string {
	if toGuest {
		return "to-guest"
	}
	if toHost {
		return "to-host"
	}
	if target == config.EnvWSL && isWSLDrvMountPath(inPath) {
		return "to-host"
	}
	if strings.HasPrefix(inPath, "/") {
		clean := path.Clean(inPath)
		for _, m := range mounts {
			if posixHasPrefix(clean, m.GuestPath) {
				return "to-host"
			}
		}
		if workDir != "" && posixHasPrefix(clean, path.Clean(workDir)) {
			return "to-host"
		}
	}
	return "to-guest"
}

func mapEnvPath(root, target, workDir string, mounts []config.MountSpec, inPath, direction string) (envMapView, error) {
	if direction == "to-host" {
		return mapToHost(root, target, workDir, mounts, inPath)
	}
	return mapToGuest(root, target, workDir, mounts, inPath)
}

func mapToGuest(root, target, workDir string, mounts []config.MountSpec, inPath string) (envMapView, error) {
	isWinInput := isWinDriveAbs(inPath)
	normInput := inPath
	if !isWinInput {
		if !filepath.IsAbs(inPath) {
			normInput = filepath.Join(root, inPath)
		} else {
			normInput = filepath.Clean(inPath)
		}
	}

	// 1. Longest matching mount hostPath.
	var best *config.MountSpec
	var bestRel string
	var bestLen int
	for i := range mounts {
		m := &mounts[i]
		rel, ok := matchHostPrefix(normInput, m.HostPath)
		if !ok {
			continue
		}
		if len(m.HostPath) > bestLen {
			best = m
			bestRel = rel
			bestLen = len(m.HostPath)
		}
	}
	if best != nil {
		out := best.GuestPath
		if bestRel != "" && bestRel != "." {
			out = path.Join(best.GuestPath, bestRel)
		}
		return envMapView{
			Input:     inPath,
			Output:    out,
			Direction: "to-guest",
			Rule:      "mount",
			ReadOnly:  best.ReadOnly,
			Mount:     best.GuestPath,
		}, nil
	}

	// 2. Repo root -> workDir.
	if workDir != "" && !isWinInput {
		if rel, ok := matchHostPrefix(normInput, root); ok {
			cleanWork := path.Clean(workDir)
			out := cleanWork
			if rel != "" && rel != "." {
				out = path.Join(cleanWork, rel)
			}
			return envMapView{
				Input:     inPath,
				Output:    out,
				Direction: "to-guest",
				Rule:      "workdir",
			}, nil
		}
	}

	// 3. WSL drive path conversion.
	if target == config.EnvWSL && isWinDriveAbs(inPath) {
		return envMapView{
			Input:     inPath,
			Output:    winPathToWSL(inPath),
			Direction: "to-guest",
			Rule:      "wsl",
		}, nil
	}

	return envMapView{}, fmt.Errorf("%w: no guest mapping for %q", exit.NotFound, inPath)
}

func mapToHost(root, target, workDir string, mounts []config.MountSpec, inPath string) (envMapView, error) {
	if !strings.HasPrefix(inPath, "/") {
		return envMapView{}, fmt.Errorf("%w: guest path %q must start with '/'", exit.Usage, inPath)
	}
	clean := path.Clean(inPath)

	// 1. Longest matching mount guestPath.
	var best *config.MountSpec
	var bestRel string
	var bestLen int
	for i := range mounts {
		m := &mounts[i]
		rel, ok := matchPOSIXPrefix(clean, m.GuestPath)
		if !ok {
			continue
		}
		if len(m.GuestPath) > bestLen {
			best = m
			bestRel = rel
			bestLen = len(m.GuestPath)
		}
	}
	if best != nil {
		out := joinHostPath(best.HostPath, bestRel)
		return envMapView{
			Input:     inPath,
			Output:    out,
			Direction: "to-host",
			Rule:      "mount",
			ReadOnly:  best.ReadOnly,
			Mount:     best.GuestPath,
		}, nil
	}

	// 2. workDir -> repo root.
	if workDir != "" {
		if rel, ok := matchPOSIXPrefix(clean, path.Clean(workDir)); ok {
			out := root
			if rel != "" && rel != "." {
				out = filepath.Join(root, filepath.FromSlash(rel))
			}
			return envMapView{
				Input:     inPath,
				Output:    out,
				Direction: "to-host",
				Rule:      "workdir",
			}, nil
		}
	}

	// 3. WSL /mnt/<drive>/... conversion.
	if target == config.EnvWSL && isWSLDrvMountPath(clean) {
		return envMapView{
			Input:     inPath,
			Output:    wslPathToWin(clean),
			Direction: "to-host",
			Rule:      "wsl",
		}, nil
	}

	return envMapView{}, fmt.Errorf("%w: no host mapping for %q", exit.NotFound, inPath)
}

func posixHasPrefix(p, prefix string) bool {
	_, ok := matchPOSIXPrefix(p, prefix)
	return ok
}

func matchPOSIXPrefix(p, prefix string) (string, bool) {
	if p == prefix {
		return "", true
	}
	if strings.HasPrefix(p, prefix+"/") {
		return strings.TrimPrefix(p, prefix+"/"), true
	}
	return "", false
}

func matchHostPrefix(p, prefix string) (string, bool) {
	if isWinDriveAbs(p) && isWinDriveAbs(prefix) {
		pn := normalizeWinSlash(p)
		prn := normalizeWinSlash(prefix)
		pl := strings.ToLower(pn)
		prl := strings.ToLower(prn)
		if pl == prl {
			return "", true
		}
		if strings.HasPrefix(pl, prl+"/") {
			return pn[len(prn)+1:], true
		}
		return "", false
	}
	if isWinDriveAbs(p) != isWinDriveAbs(prefix) {
		return "", false
	}
	rel, err := filepath.Rel(prefix, p)
	if err != nil {
		return "", false
	}
	if rel == "." {
		return "", true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func joinHostPath(base, relPOSIX string) string {
	if relPOSIX == "" || relPOSIX == "." {
		return base
	}
	if runtime.GOOS != "windows" && isWinDriveAbs(base) {
		cleanBase := strings.TrimRight(base, `\/`)
		return cleanBase + `\` + strings.ReplaceAll(relPOSIX, "/", `\`)
	}
	return filepath.Join(base, filepath.FromSlash(relPOSIX))
}

func isWinDriveAbs(p string) bool {
	return len(p) >= 2 &&
		((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) &&
		p[1] == ':' &&
		(len(p) == 2 || p[2] == '\\' || p[2] == '/')
}

func normalizeWinSlash(p string) string {
	drive := p[:2]
	rest := strings.ReplaceAll(p[2:], `\`, "/")
	clean := path.Clean("/" + rest)
	if clean == "/" {
		return drive
	}
	return drive + clean
}

func winPathToWSL(p string) string {
	drive := strings.ToLower(p[:1])
	rest := strings.ReplaceAll(p[2:], `\`, "/")
	clean := path.Clean("/" + rest)
	if clean == "/" {
		return "/mnt/" + drive
	}
	return "/mnt/" + drive + clean
}

func isWSLDrvMountPath(p string) bool {
	if !strings.HasPrefix(p, "/mnt/") || len(p) < 6 {
		return false
	}
	drv := p[5]
	isLetter := (drv >= 'a' && drv <= 'z') || (drv >= 'A' && drv <= 'Z')
	if !isLetter {
		return false
	}
	return len(p) == 6 || p[6] == '/'
}

func wslPathToWin(p string) string {
	drv := strings.ToUpper(p[5:6])
	if len(p) == 6 {
		return drv + `:\`
	}
	rest := strings.TrimPrefix(p[6:], "/")
	if rest == "" {
		return drv + `:\`
	}
	return drv + `:\` + strings.ReplaceAll(rest, "/", `\`)
}
