package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"apex/internal/config"
	"apex/internal/exit"
	"apex/internal/repo"
)

type stringSliceFlag []string

func (f *stringSliceFlag) String() string {
	return strings.Join(*f, ",")
}

func (f *stringSliceFlag) Set(val string) error {
	*f = append(*f, val)
	return nil
}

type optionalBoolFlag struct {
	set bool
	val bool
}

func (f *optionalBoolFlag) String() string {
	if !f.set {
		return ""
	}
	return strconv.FormatBool(f.val)
}

func (f *optionalBoolFlag) Set(s string) error {
	v, err := strconv.ParseBool(s)
	if err != nil {
		return err
	}
	f.set = true
	f.val = v
	return nil
}

func (f *optionalBoolFlag) IsBoolFlag() bool { return true }

func (f *optionalBoolFlag) Ptr() *bool {
	if !f.set {
		return nil
	}
	v := f.val
	return &v
}

type configView struct {
	Root       string         `json:"root"`
	Exists     bool           `json:"exists"`
	OK         bool           `json:"ok,omitempty"`
	ConfigPath string         `json:"configPath,omitempty"`
	StateDir   string         `json:"stateDir"`
	WorkersDir string         `json:"workersDir"`
	SkillsDir  string         `json:"skillsDir"`
	Offloaded  bool           `json:"offloaded"`
	Config     *config.Config `json:"config,omitempty"`
}

func configCmd(dir string, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return usageErr("config needs a verb: show, init, check or offload")
	}
	sub, args := args[0], args[1:]
	if sub == "-h" || sub == "--help" {
		return flag.ErrHelp
	}
	fs := flag.NewFlagSet("config "+sub, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")

	var stateDir, workersDir, skillsDir, projectDir, name, workflow, harness, model, effort, envTarget *string
	var envDistro, envVM, envHost, envUser, envWorkDir, envCredential, envHostKeyPolicy, envFingerprint *string
	var envPort *int
	var envMounts stringSliceFlag
	var envAutoStart *bool
	var envForwardMCP optionalBoolFlag
	var rootFile, force, copyOnly *bool

	switch sub {
	case "show", "check":
	case "init":
		stateDir = fs.String("state-dir", "", "")
		workersDir = fs.String("workers-dir", "", "")
		skillsDir = fs.String("skills-dir", "", "")
		projectDir = fs.String("project-dir", "", "")
		name = fs.String("name", "", "")
		workflow = fs.String("workflow", "", "")
		harness = fs.String("harness", "", "")
		model = fs.String("model", "", "")
		effort = fs.String("effort", "", "")
		envTarget = fs.String("env", "", "")
		envDistro = fs.String("env-distro", "", "")
		envVM = fs.String("env-vm", "", "")
		envHost = fs.String("env-host", "", "")
		envUser = fs.String("env-user", "", "")
		envPort = fs.Int("env-port", 0, "")
		envWorkDir = fs.String("env-workdir", "", "")
		envCredential = fs.String("env-credential", "", "")
		envHostKeyPolicy = fs.String("env-host-key-policy", "", "")
		envFingerprint = fs.String("env-fingerprint", "", "")
		fs.Var(&envMounts, "env-mount", "")
		envAutoStart = fs.Bool("env-auto-start", false, "")
		fs.Var(&envForwardMCP, "env-forward-mcp", "")
		rootFile = fs.Bool("root-file", false, "")
		force = fs.Bool("force", false, "")
	case "offload":
		stateDir = fs.String("state-dir", "", "")
		workersDir = fs.String("workers-dir", "", "")
		copyOnly = fs.Bool("copy-only", false, "")
		rootFile = fs.Bool("root-file", false, "")
	default:
		return usageErr("unknown config verb %q", sub)
	}

	pos, err := parseInterleaved(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return err
	}
	if err != nil {
		return usageErr("%v", err)
	}
	if len(pos) != 0 {
		return usageErr("config %s takes no arguments, got %d", sub, len(pos))
	}

	// Validate CLI flags before touching git or the disk so usage errors always exit 64.
	switch sub {
	case "init":
		if !config.ValidWorkflow(*workflow) {
			return usageErr("invalid --workflow %q (mono-harness, multi-harness, multi-agent)", *workflow)
		}
		if !config.ValidEnvTarget(*envTarget) {
			return usageErr("invalid --env %q (local, wsl, tart, vm, remote)", *envTarget)
		}
		if !config.ValidHostKeyPolicy(*envHostKeyPolicy) {
			return usageErr("invalid --env-host-key-policy %q (accept-new, strict, pinned)", *envHostKeyPolicy)
		}
		if *envPort < 0 || *envPort > 65535 {
			return usageErr("invalid --env-port %d (want 0..65535)", *envPort)
		}
		for _, id := range []struct {
			flag string
			val  string
		}{
			{"--env-distro", *envDistro},
			{"--env-vm", *envVM},
			{"--env-host", *envHost},
			{"--env-user", *envUser},
		} {
			if err := config.ValidateEnvIdentifier(id.flag, id.val); err != nil {
				return usageErr("%v", err)
			}
		}
		if err := config.ValidateGuestWorkDir(*envWorkDir); err != nil {
			return usageErr("%v", err)
		}
		if _, err := config.ParseMounts("", envMounts); err != nil {
			return usageErr("%v", err)
		}
	case "offload":
		if strings.TrimSpace(*stateDir) == "" {
			return usageErr("--state-dir is required")
		}
	}

	root, err := repo.Main(dir)
	if err != nil {
		return err
	}

	switch sub {
	case "show", "check":
		cfg, cfgPath, err := config.Load(root)
		if err != nil {
			return err
		}
		sDir, err := config.ResolvedStateDir(root, cfg)
		if err != nil {
			return fmt.Errorf("%w: invalid stateDir in %s: %v", exit.Corrupt, cfgPath, err)
		}
		wDir, err := config.ResolvedWorkersDir(root, cfg)
		if err != nil {
			return fmt.Errorf("%w: invalid workersDir in %s: %v", exit.Corrupt, cfgPath, err)
		}
		skDir, err := config.ResolvedSkillsDir(root, cfg)
		if err != nil {
			return fmt.Errorf("%w: invalid skillsDir in %s: %v", exit.Corrupt, cfgPath, err)
		}
		v := configView{
			Root:       root,
			Exists:     cfg != nil,
			OK:         sub == "check",
			ConfigPath: cfgPath,
			StateDir:   sDir,
			WorkersDir: wDir,
			SkillsDir:  skDir,
			Offloaded:  config.IsOffloaded(root, cfg),
			Config:     cfg,
		}
		if *asJSON {
			return printJSON(stdout, v)
		}
		if sub == "check" {
			if cfgPath == "" {
				fmt.Fprintf(stdout, "ok: no static config (%s)\n", root)
			} else {
				fmt.Fprintf(stdout, "ok: %s\n", cfgPath)
			}
		} else {
			if cfgPath != "" {
				fmt.Fprintf(stdout, "config: %s\n", cfgPath)
			} else {
				fmt.Fprintf(stdout, "config: (none)\n")
			}
		}
		fmt.Fprintf(stdout, "root: %s\nstate: %s\nworkers: %s\nskills: %s\noffloaded: %v\n",
			v.Root, v.StateDir, v.WorkersDir, v.SkillsDir, v.Offloaded)
		if cfg != nil {
			if cfg.Project.Name != "" {
				fmt.Fprintf(stdout, "name: %s\n", cfg.Project.Name)
			}
			if cfg.Project.Workflow != "" {
				fmt.Fprintf(stdout, "workflow: %s\n", cfg.Project.Workflow)
			}
			if cfg.Environment.Target != "" {
				fmt.Fprintf(stdout, "environment: %s\n", cfg.Environment.Target)
			}
			if cfg.Defaults.Harness != "" {
				fmt.Fprintf(stdout, "harness: %s\n", cfg.Defaults.Harness)
			}
			if cfg.Defaults.Model != "" {
				fmt.Fprintf(stdout, "model: %s\n", cfg.Defaults.Model)
			}
			if cfg.Defaults.Effort != "" {
				fmt.Fprintf(stdout, "effort: %s\n", cfg.Defaults.Effort)
			}
		}
		return nil

	case "init":
		existing, hasExisting := config.Find(root)
		if hasExisting && !*force {
			return fmt.Errorf("%w: config already exists at %s (pass --force to overwrite)", exit.Transition, existing)
		}
		cfg := &config.Config{
			Version: config.CurrentVersion,
			Project: config.ProjectMeta{
				Name:     *name,
				Workflow: *workflow,
			},
			Directories: config.DirectoriesConfig{
				ProjectDir: *projectDir,
				StateDir:   *stateDir,
				WorkersDir: *workersDir,
				SkillsDir:  *skillsDir,
			},
			Defaults: config.DefaultsConfig{
				Harness: *harness,
				Model:   *model,
				Effort:  *effort,
			},
			Environment: config.EnvironmentConfig{
				Target:          *envTarget,
				Distro:          *envDistro,
				VMName:          *envVM,
				Host:            *envHost,
				User:            *envUser,
				Port:            *envPort,
				WorkDir:         *envWorkDir,
				Mounts:          []string(envMounts),
				CredentialID:    *envCredential,
				HostKeyPolicy:   *envHostKeyPolicy,
				HostFingerprint: *envFingerprint,
				ForwardMCP:      envForwardMCP.Ptr(),
				AutoStart:       *envAutoStart,
			},
		}
		for _, d := range []struct {
			flag string
			val  string
		}{
			{"--project-dir", cfg.Directories.ProjectDir},
			{"--state-dir", cfg.Directories.StateDir},
			{"--workers-dir", cfg.Directories.WorkersDir},
			{"--skills-dir", cfg.Directories.SkillsDir},
		} {
			if d.val == "" {
				continue
			}
			if _, err := config.ResolvePath(root, d.val); err != nil {
				return usageErr("invalid %s: %v", d.flag, err)
			}
		}
		if err := cfg.Validate(); err != nil {
			return usageErr("%v", err)
		}
		if _, err := config.ParseMounts(root, cfg.Environment.Mounts); err != nil {
			return usageErr("%v", err)
		}
		savedPath, err := config.Save(root, cfg, *rootFile)
		if err != nil {
			return err
		}
		if hasExisting && filepath.Clean(existing) != filepath.Clean(savedPath) {
			if err := os.Remove(existing); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		sDir, _ := config.ResolvedStateDir(root, cfg)
		wDir, _ := config.ResolvedWorkersDir(root, cfg)
		skDir, _ := config.ResolvedSkillsDir(root, cfg)
		v := configView{
			Root:       root,
			Exists:     true,
			ConfigPath: savedPath,
			StateDir:   sDir,
			WorkersDir: wDir,
			SkillsDir:  skDir,
			Offloaded:  config.IsOffloaded(root, cfg),
			Config:     cfg,
		}
		if *asJSON {
			return printJSON(stdout, v)
		}
		fmt.Fprintln(stdout, savedPath)
		return nil

	case "offload":
		res, err := config.OffloadState(root, config.OffloadOptions{
			StateDir:   *stateDir,
			WorkersDir: *workersDir,
			CopyOnly:   *copyOnly,
			RootFile:   *rootFile,
		})
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(stdout, res)
		}
		fmt.Fprintf(stdout, "config: %s\nold_state: %s\nnew_state: %s\n", res.ConfigPath, res.OldStateDir, res.NewStateDir)
		if res.NewWorkersDir != "" && res.NewWorkersDir != filepath.Join(res.NewStateDir, "workers") {
			fmt.Fprintf(stdout, "old_workers: %s\nnew_workers: %s\n", res.OldWorkersDir, res.NewWorkersDir)
		}
		fmt.Fprintf(stdout, "copied: %d\ncopy_only: %v\n", res.CopiedFiles, res.CopyOnly)
		return nil
	}
	return nil
}
