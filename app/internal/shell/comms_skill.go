package shell

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// CommsSkillName is the skill directory name auto-installed by ApexCode into harness skill roots.
const CommsSkillName = "apexcode-comms"

const commsManagedMarker = ".apexcode-managed"

// CommsSkillMarkdown is the SKILL.md auto-installed by ApexCode for cross-ACP communication.
const CommsSkillMarkdown = `---
name: apexcode-comms
description: Cross-ACP communication and agent spawning inside ApexCode via the built-in apexcode MCP server. Covers launching top-level peer threads, spawning cross-ACP subagents on any harness, spawning same-harness internal subagents, and peer messaging.
metadata:
  kind: protocol
---

# ApexCode Cross-ACP Communication

Every ACP session running inside ApexCode is connected to the in-process ` + "`apexcode`" + ` MCP server with an authenticated per-thread identity. Use these tools to spawn and coordinate agents across ACP harnesses (` + "`agy`" + `, ` + "`claude`" + `, ` + "`codex`" + `).

## Choosing the right primitive

| Primitive | MCP Tool | When to use | Reporting |
|---|---|---|---|
| **Top-Level Thread** | ` + "`launch_thread`" + ` | Start an independent peer thread (different task, workspace, or long-lived peer agent) on any harness/model/effort, with optional pre-launch skills and initial prompt. | Peer-to-peer via ` + "`send_message`" + ` (no auto-report). |
| **Cross-ACP Subagent** | ` + "`spawn_subagent`" + ` | Delegate a focused subtask to a child agent on **any** ACP harness (can differ from your own harness/model/effort) in the same workspace without needing a git worktree. | Nested under your thread; auto-reports completion back to you. |
| **Internal Subagent** | ` + "`spawn_internal_subagent`" + ` | Delegate a subtask to a fresh child session locked to **your own** ACP harness (e.g. faster/lighter model or clean context on the same provider). Use your harness's native subagent tool when in-process isolation is sufficient, or ` + "`spawn_internal_subagent`" + ` when you want an ApexCode-tracked child thread. | Nested under your thread; auto-reports completion back to you. |
| **Worktree Worker** | ` + "`delegate_worker`" + ` | Delegate an isolated git-worktree coding slice when ` + "`.apex/workers/`" + ` is enabled in the repo. | Nested under your thread; auto-reports with branch/ahead/dirty status. |

## Peer discovery & messaging

- ` + "`list_sessions`" + `: list active threads across workspaces (` + "`callerThreadId`" + `, ` + "`threadId`" + `, ` + "`title`" + `, ` + "`harness`" + `, ` + "`role`" + `, ` + "`parentThreadId`" + `).
- ` + "`send_message`" + `: send a direct message to any thread by ` + "`threadId`" + ` or unique title (wakes idle sessions immediately or queues FIFO if busy).
- ` + "`worker_status`" + `: inspect live status and latest output of your delegated workers.
`

// CommsSessionPreamble returns the compact instruction block injected into the first turn of every ACP session
// started by ApexCode.
func CommsSessionPreamble() string {
	return `<apexcode_comms>
You are running inside ApexCode with the built-in "apexcode" MCP server attached.
Cross-ACP communication primitives available to you:
1. Top-Level Thread: call MCP tool "launch_thread" (optional: title, prompt, harness [agy|claude|codex], model, effort, workspaceId, cwd, skills) to start an independent peer thread. Communicate via "list_sessions" and "send_message" (no auto-report).
2. Cross-ACP Subagent: call MCP tool "spawn_subagent" (brief, optional: title, role, harness [agy|claude|codex], model, effort, cwd, skills) to spawn a child subagent on ANY ACP harness. It auto-reports its final result back to you.
3. Internal Subagent: call MCP tool "spawn_internal_subagent" (brief, optional: title, role, model, effort, cwd, skills) to spawn a same-harness child subagent locked to your current ACP harness. It auto-reports its final result back to you.
4. Peer messaging & workers: use "list_sessions" and "send_message" to coordinate across threads (self-prompting is blocked), and "delegate_worker" / "worker_status" for git-worktree-isolated Apex workers.
5. App control & guide: use "get_app_state", "configure_settings", "manage_app_window", and "manage_mcp_servers" to inspect or configure ApexCode; call the passive "read_apexcode_guide" tool whenever you need to understand how ApexCode works.
</apexcode_comms>`
}

// DefaultCommsSkillRoots returns the user-level skill roots read by ACP harnesses (Agents, Claude, Codex, Gemini).
func DefaultCommsSkillRoots() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	under := func(env string, rel ...string) string {
		if env != "" {
			if v := strings.TrimSpace(os.Getenv(env)); v != "" {
				return filepath.Join(v, "skills")
			}
		}
		return filepath.Join(append([]string{home}, rel...)...)
	}
	candidates := []string{
		under("", ".agents", "skills"),
		under("CLAUDE_CONFIG_DIR", ".claude", "skills"),
		under("CODEX_HOME", ".codex", "skills"),
		under("GEMINI_CONFIG_DIR", ".gemini", "config", "skills"),
	}
	seen := make(map[string]bool, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, dir := range candidates {
		clean := filepath.Clean(dir)
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out
}

// InstallCommsSkill auto-installs apexcode-comms/SKILL.md into the default harness skill roots.
// Existing directories without the .apexcode-managed marker are left untouched.
func InstallCommsSkill() []string {
	return InstallCommsSkillTo(DefaultCommsSkillRoots())
}

// InstallCommsSkillTo installs apexcode-comms/SKILL.md into each specified skills root directory,
// returning the paths of SKILL.md files written or verified up-to-date.
func InstallCommsSkillTo(roots []string) []string {
	want := []byte(CommsSkillMarkdown)
	var installed []string
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		skillDir := filepath.Join(root, CommsSkillName)
		skillPath := filepath.Join(skillDir, "SKILL.md")
		markerPath := filepath.Join(skillDir, commsManagedMarker)

		if _, err := os.Stat(skillPath); err == nil {
			// Respect user-owned overrides that lack our managed marker.
			if _, mErr := os.Stat(markerPath); mErr != nil {
				continue
			}
			if existing, rErr := os.ReadFile(skillPath); rErr == nil && bytes.Equal(existing, want) {
				installed = append(installed, skillPath)
				continue
			}
		}

		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			log.Printf("apexcode: auto-install %s in %s: %v", CommsSkillName, skillDir, err)
			continue
		}
		if err := writeFileAtomic(skillPath, want, 0o644); err != nil {
			log.Printf("apexcode: write %s: %v", skillPath, err)
			continue
		}
		if err := writeFileAtomic(markerPath, []byte("managed by ApexCode\n"), 0o644); err != nil {
			log.Printf("apexcode: mark %s: %v", markerPath, err)
			continue
		}
		installed = append(installed, skillPath)
	}
	return installed
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".apexcode-skill-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}
