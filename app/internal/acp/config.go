package acp

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// AgentConfig is how to launch one ACP harness.
type AgentConfig struct {
	ID      string   // registry id, e.g. "agy"
	Name    string   // display name
	Command string   // binary name or path
	Args    []string // arguments that select ACP over stdio
	Env     []string // extra KEY=VALUE pairs on top of the app's environment
}

// DefaultAgent is the harness StartSession uses when none is named.
const DefaultAgent = "agy"

// EnvCommandOverride replaces the default agent's command line (split on spaces) for development.
const EnvCommandOverride = "APEXCODE_ACP_COMMAND"

// ErrUnknownAgent is returned for an id that is not in the registry.
var ErrUnknownAgent = errors.New("unknown agent")

// registry is the CP1 harness list: Antigravity only. Claude, Codex and Gemini ACP join in CP2/CP6.
var registry = []AgentConfig{
	{ID: "agy", Name: "Antigravity", Command: "agy", Args: []string{"acp", "--stdio"}},
}

// Agents returns the registry, with the dev override applied.
func Agents() []AgentConfig {
	out := make([]AgentConfig, 0, len(registry))
	for _, a := range registry {
		out = append(out, withOverride(a))
	}
	return out
}

// Lookup returns the agent with id ("" is DefaultAgent), its command resolved to an executable path.
func Lookup(id string) (AgentConfig, error) {
	if id == "" {
		id = DefaultAgent
	}
	for _, a := range Agents() {
		if a.ID != id {
			continue
		}
		path, err := Resolve(a.Command, FallbackDirs())
		if err != nil {
			return a, err
		}
		a.Command = path
		return a, nil
	}
	return AgentConfig{}, fmt.Errorf("%w: %q", ErrUnknownAgent, id)
}

func withOverride(a AgentConfig) AgentConfig {
	if a.ID != DefaultAgent {
		return a
	}
	if fields := strings.Fields(os.Getenv(EnvCommandOverride)); len(fields) > 0 {
		a.Command, a.Args = fields[0], fields[1:]
	}
	return a
}

// FallbackDirs are searched after PATH. Apps launched from a GUI get a thin PATH that misses user installs.
func FallbackDirs() []string {
	var dirs []string
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"))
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
