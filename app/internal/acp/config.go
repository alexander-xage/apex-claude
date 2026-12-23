package acp

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// AgentConfig is how to launch one ACP harness.
type AgentConfig struct {
	ID         string   // registry id, e.g. "agy"
	Name       string   // display name
	Badge      string   // three-letter sidebar badge, e.g. "AGY"
	Command    string   // binary name or path
	Args       []string // arguments that select ACP over stdio
	Env        []string // extra KEY=VALUE pairs on top of the app's environment
	Alternates []Launch // tried in order when Command does not resolve
	OnCleanup  func()   `json:"-"` // optional deterministic cleanup hook run on Start failure or when Client exits
}

// Launch is one candidate command line for a harness.
type Launch struct {
	Command string
	Args    []string
}

// DefaultAgent is the harness a thread uses when none is named.
const DefaultAgent = "agy"

// EnvCommandOverride replaces the default agent's command line (split on spaces) for development.
// EnvCommandOverride + "_" + upper-case id (e.g. APEXCODE_ACP_COMMAND_CLAUDE) does the same for any harness.
// Overrides come from the environment only; the frontend can never name a command.
const EnvCommandOverride = "APEXCODE_ACP_COMMAND"

// ErrUnknownAgent is returned for an id that is not in the registry.
var ErrUnknownAgent = errors.New("unknown agent")

// registry is the harness list. Each entry's commands are tried in order; the first that resolves wins.
var registry = []AgentConfig{
	{ID: "agy", Name: "Antigravity", Badge: "AGY", Command: "agy", Args: []string{"acp", "--stdio"}},
	{ID: "claude", Name: "Claude Code", Badge: "CLD", Command: "claude-agent-acp",
		Alternates: []Launch{{Command: "claude-code-acp"}}},
	{ID: "codex", Name: "Codex", Badge: "CDX", Command: "codex-acp"},
}

// Agents returns the registry, with the dev overrides applied.
func Agents() []AgentConfig {
	out := make([]AgentConfig, 0, len(registry))
	for _, a := range registry {
		out = append(out, withOverride(a))
	}
	return out
}

// Lookup returns the agent with id ("" is DefaultAgent), its command resolved to an executable path. When no
// candidate resolves it returns the config with an error naming every command it tried.
func Lookup(id string) (AgentConfig, error) {
	if id == "" {
		id = DefaultAgent
	}
	for _, a := range Agents() {
		if a.ID != id {
			continue
		}
		candidates := append([]Launch{{Command: a.Command, Args: a.Args}}, a.Alternates...)
		var tried []string
		for _, c := range candidates {
			path, err := Resolve(c.Command, FallbackDirs())
			if err != nil {
				tried = append(tried, c.Command)
				continue
			}
			a.Command, a.Args, a.Alternates = path, append([]string(nil), c.Args...), nil
			return a, nil
		}
		return a, fmt.Errorf("%s not found on PATH or in %s", strings.Join(tried, ", "),
			strings.Join(FallbackDirs(), ", "))
	}
	return AgentConfig{}, fmt.Errorf("%w: %q", ErrUnknownAgent, id)
}

// OverrideEnv is the environment variable that overrides harness id's command line.
func OverrideEnv(id string) string { return EnvCommandOverride + "_" + strings.ToUpper(id) }

func withOverride(a AgentConfig) AgentConfig {
	fields := strings.Fields(os.Getenv(OverrideEnv(a.ID)))
	if len(fields) == 0 && a.ID == DefaultAgent {
		fields = strings.Fields(os.Getenv(EnvCommandOverride))
	}
	if len(fields) > 0 {
		a.Command, a.Args, a.Alternates = fields[0], fields[1:], nil
	}
	return a
}

// FallbackDirs are searched after PATH. Apps launched from a GUI get a thin PATH that misses user installs.
func FallbackDirs() []string {
	var dirs []string
	home, homeErr := os.UserHomeDir()
	if homeErr == nil && home != "" {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"))
	}
	if runtime.GOOS == "windows" {
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			dirs = append(dirs, filepath.Join(appData, "npm"))
		}
		if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
			dirs = append(dirs,
				filepath.Join(localAppData, "agy", "bin"),
				filepath.Join(localAppData, "Programs", "Antigravity", "bin"),
				filepath.Join(localAppData, "Programs", "OpenAI", "Codex", "bin"),
				filepath.Join(localAppData, "Programs", "nodejs"),
				filepath.Join(localAppData, "Microsoft", "WinGet", "Links"),
			)
		}
		if progFiles := strings.TrimSpace(os.Getenv("ProgramFiles")); progFiles != "" {
			dirs = append(dirs, filepath.Join(progFiles, "nodejs"))
		} else {
			dirs = append(dirs, `C:\Program Files\nodejs`)
		}
		var optionalWin []string
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			optionalWin = append(optionalWin, filepath.Join(appData, "fnm", "aliases", "default"))
		}
		if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
			optionalWin = append(optionalWin, filepath.Join(localAppData, "Volta", "bin"))
		}
		if progFiles := strings.TrimSpace(os.Getenv("ProgramFiles")); progFiles != "" {
			optionalWin = append(optionalWin, filepath.Join(progFiles, "Volta"))
		}
		if nvmSymlink := strings.TrimSpace(os.Getenv("NVM_SYMLINK")); nvmSymlink != "" {
			optionalWin = append(optionalWin, nvmSymlink)
		}
		for _, d := range optionalWin {
			if st, err := os.Stat(d); err == nil && st.IsDir() {
				dirs = append(dirs, d)
			}
		}
		return dirs
	}
	dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	// Append existing version-manager / package-manager bin dirs so GUI apps find node/npm/CLIs
	// without polluting error messages with nonexistent directories.
	var optional []string
	optional = append(optional, "/opt/homebrew/sbin", "/opt/local/bin", "/home/linuxbrew/.linuxbrew/bin")
	if xdgData := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdgData != "" {
		optional = append(optional, filepath.Join(xdgData, "fnm", "aliases", "default", "bin"))
	}
	if nvmDir := strings.TrimSpace(os.Getenv("NVM_DIR")); nvmDir != "" {
		if nvmBin := latestNVMNodeBin(filepath.Join(nvmDir, "versions", "node")); nvmBin != "" {
			optional = append(optional, nvmBin)
		}
	}
	if xdgCfg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdgCfg != "" {
		if nvmBin := latestNVMNodeBin(filepath.Join(xdgCfg, "nvm", "versions", "node")); nvmBin != "" {
			optional = append(optional, nvmBin)
		}
	}
	if homeErr == nil && home != "" {
		optional = append(optional,
			filepath.Join(home, ".volta", "bin"),
			filepath.Join(home, "Library", "Application Support", "fnm", "aliases", "default", "bin"),
			filepath.Join(home, ".local", "share", "fnm", "aliases", "default", "bin"),
			filepath.Join(home, ".fnm", "aliases", "default", "bin"),
			filepath.Join(home, ".asdf", "shims"),
			filepath.Join(home, ".local", "share", "mise", "shims"),
			filepath.Join(home, ".nodenv", "shims"),
			filepath.Join(home, ".bun", "bin"),
			filepath.Join(home, ".npm-global", "bin"),
		)
		for _, nvmRoot := range []string{
			filepath.Join(home, ".nvm", "versions", "node"),
			filepath.Join(home, ".config", "nvm", "versions", "node"),
		} {
			if nvmBin := latestNVMNodeBin(nvmRoot); nvmBin != "" {
				optional = append(optional, nvmBin)
			}
		}
	}
	seen := make(map[string]bool, len(dirs))
	for _, d := range dirs {
		seen[filepath.Clean(d)] = true
	}
	for _, d := range optional {
		clean := filepath.Clean(d)
		if seen[clean] {
			continue
		}
		if st, err := os.Stat(clean); err == nil && st.IsDir() {
			seen[clean] = true
			dirs = append(dirs, clean)
		}
	}
	return dirs
}

func latestNVMNodeBin(versionsRoot string) string {
	entries, err := os.ReadDir(versionsRoot)
	if err != nil || len(entries) == 0 {
		return ""
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		binDir := filepath.Join(versionsRoot, e.Name(), "bin")
		if st, err := os.Stat(binDir); err == nil && st.IsDir() {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return ""
	}
	sort.Slice(names, func(i, j int) bool {
		return compareSemverLike(names[i], names[j]) > 0
	})
	return filepath.Join(versionsRoot, names[0], "bin")
}

func compareSemverLike(a, b string) int {
	pa := strings.Split(strings.TrimPrefix(strings.TrimSpace(a), "v"), ".")
	pb := strings.Split(strings.TrimPrefix(strings.TrimSpace(b), "v"), ".")
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var sa, sb string
		if i < len(pa) {
			sa = pa[i]
		}
		if i < len(pb) {
			sb = pb[i]
		}
		ia, ea := strconv.Atoi(sa)
		ib, eb := strconv.Atoi(sb)
		if ea == nil && eb == nil {
			if ia != ib {
				if ia > ib {
					return 1
				}
				return -1
			}
			continue
		}
		if sa != sb {
			if sa > sb {
				return 1
			}
			return -1
		}
	}
	return 0
}

// Resolve finds command on PATH, then in fallback. A command containing a path separator is used as is.
func Resolve(command string, fallback []string) (string, error) {
	if path, err := exec.LookPath(command); err == nil {
		return path, nil
	} else if strings.ContainsRune(command, filepath.Separator) {
		return "", err
	}
	for _, dir := range fallback {
		if path, err := exec.LookPath(filepath.Join(dir, command)); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("%s not found on PATH or in %s", command, strings.Join(fallback, ", "))
}
