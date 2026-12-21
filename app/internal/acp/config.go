package acp

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	if home, err := os.UserHomeDir(); err == nil {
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
		return dirs
	}
	return append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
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
