package acp_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"apex/app/internal/acp"
)

func writeExecutableScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture requires unix")
	}
	p := filepath.Join(dir, name)
	content := "#!/bin/sh\n" + body + "\n"
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCheckHealthStatusesAndStatEnvHints(t *testing.T) {
	binDir := t.TempDir()
	homeDir := t.TempDir()
	cfgDir := t.TempDir()

	// agy reads stdin first (proving /dev/null EOF never blocks) and prints ANSI-colored version.
	agyBin := writeExecutableScript(t, binDir, "agy", `
if [ "$1" != "--version" ]; then
  echo "unexpected arg: $1" >&2
  exit 2
fi
read maybe_line || true
printf '\033[32magy 1.4.2\033[0m\nextra line\n'
`)
	claudeBin := writeExecutableScript(t, binDir, "claude-agent-acp", `echo "claude-agent-acp 0.9.0"`)
	brokenBin := writeExecutableScript(t, binDir, "gemini", `echo "fatal: broken install" >&2; exit 1`)

	registry := []acp.AgentConfig{
		{ID: "agy", Name: "Antigravity", Badge: "AGY", Command: agyBin},
		{ID: "claude", Name: "Claude Code", Badge: "CLD", Command: claudeBin},
		{ID: "codex", Name: "Codex", Badge: "CDX", Command: "codex-acp"},
		{ID: "gemini", Name: "Gemini CLI", Badge: "GEM", Command: brokenBin},
	}

	envMap := map[string]string{}
	lookup := func(id string) (acp.AgentConfig, error) {
		for _, a := range registry {
			if a.ID != id {
				continue
			}
			if id == "codex" {
				return a, errors.New("codex-acp not found on PATH")
			}
			return a, nil
		}
		return acp.AgentConfig{}, acp.ErrUnknownAgent
	}

	opts := acp.HealthOptions{
		Timeout:   2 * time.Second,
		Agents:    func() []acp.AgentConfig { return registry },
		Lookup:    lookup,
		Getenv:    func(k string) string { return envMap[k] },
		HomeDir:   homeDir,
		ConfigDir: cfgDir,
		HasHome:   true,
	}

	// Pass 1: neither env vars nor credential files exist -> agy and claude report auth-needed, codex missing, gemini error.
	res := acp.CheckHealth(context.Background(), opts)
	if len(res) != 4 {
		t.Fatalf("got %d results, want 4", len(res))
	}
	if res[0].ID != "agy" || res[0].Status != acp.HealthAuthNeeded || res[0].Version != "agy 1.4.2" || res[0].Path != agyBin {
		t.Fatalf("agy = %+v", res[0])
	}
	if res[1].ID != "claude" || res[1].Status != acp.HealthAuthNeeded || res[1].Version != "claude-agent-acp 0.9.0" {
		t.Fatalf("claude = %+v", res[1])
	}
	if res[2].ID != "codex" || res[2].Status != acp.HealthMissing || res[2].Path != "" || !strings.Contains(res[2].Detail, "not found") {
		t.Fatalf("codex = %+v", res[2])
	}
	if res[3].ID != "gemini" || res[3].Status != acp.HealthError || !strings.Contains(res[3].Detail, "broken install") {
		t.Fatalf("gemini = %+v", res[3])
	}

	// Verify homeDir and cfgDir remain completely untouched by CheckHealth.
	if entries, _ := os.ReadDir(homeDir); len(entries) != 0 {
		t.Fatalf("CheckHealth mutated homeDir: %+v", entries)
	}
	if entries, _ := os.ReadDir(cfgDir); len(entries) != 0 {
		t.Fatalf("CheckHealth mutated cfgDir: %+v", entries)
	}

	// Pass 2: ambient ANTHROPIC_API_KEY must NOT authenticate claude; credential files authenticate both.
	envMap["ANTHROPIC_API_KEY"] = "sk-ant-ambient-ignored"
	res = acp.CheckHealth(context.Background(), opts)
	if res[1].Status != acp.HealthAuthNeeded {
		t.Fatalf("claude must ignore ambient ANTHROPIC_API_KEY, got %+v", res[1])
	}

	if err := os.MkdirAll(filepath.Join(homeDir, ".gemini", "antigravity-cli"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(homeDir, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(homeDir, ".claude", ".credentials.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}

	res = acp.CheckHealth(context.Background(), opts)
	if res[0].Status != acp.HealthReady || res[0].Detail != "ready" {
		t.Fatalf("agy after stat file = %+v", res[0])
	}
	if res[1].Status != acp.HealthReady || res[1].Detail != "ready" {
		t.Fatalf("claude after credentials file = %+v", res[1])
	}
}

func TestCheckHealthKillsHangingProcessGroupWithinTimeout(t *testing.T) {
	binDir := t.TempDir()
	// Spawns a background sleep child inheriting stdout so naive Wait() without process-group kill + WaitDelay would hang.
	hangBin := writeExecutableScript(t, binDir, "hang-acp", `
sleep 30 &
sleep 30
`)
	registry := []acp.AgentConfig{
		{ID: "h1", Name: "Hang 1", Badge: "HG1", Command: hangBin},
		{ID: "h2", Name: "Hang 2", Badge: "HG2", Command: hangBin},
	}

	start := time.Now()
	res := acp.CheckHealth(context.Background(), acp.HealthOptions{
		Timeout: 250 * time.Millisecond,
		Agents:  func() []acp.AgentConfig { return registry },
		Lookup: func(id string) (acp.AgentConfig, error) {
			return acp.AgentConfig{ID: id, Command: hangBin}, nil
		},
		HasHome: true,
	})
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("concurrent hanging probes took %v, expected bounded ~250ms", elapsed)
	}
	for _, r := range res {
		if r.Status != acp.HealthError || !strings.Contains(r.Detail, "timed out") {
			t.Fatalf("unexpected result for hanging binary: %+v", r)
		}
	}
}

func TestCheckHealthRefusesPackageRunnerWrappers(t *testing.T) {
	binDir := t.TempDir()
	marker := filepath.Join(binDir, "executed")
	npxBin := writeExecutableScript(t, binDir, "npx", `touch "`+marker+`"; echo "9.0.0"`)

	res := acp.CheckHealth(context.Background(), acp.HealthOptions{
		Timeout: time.Second,
		Agents: func() []acp.AgentConfig {
			return []acp.AgentConfig{{ID: "codex", Name: "Codex", Badge: "CDX", Command: npxBin}}
		},
		Lookup: func(string) (acp.AgentConfig, error) {
			return acp.AgentConfig{ID: "codex", Command: npxBin}, nil
		},
		HasHome: true,
	})
	if len(res) != 1 || res[0].Status != acp.HealthError || !strings.Contains(res[0].Detail, "package runner") {
		t.Fatalf("expected npx wrapper rejection, got %+v", res)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("npx wrapper was executed despite refusal policy")
	}
}
