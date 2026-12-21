package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"apex/internal/config"
)

func TestConfigUsageErrors(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"config"},
		{"config", "frob"},
		{"config", "show", "extra"},
		{"config", "check", "extra"},
		{"config", "init", "extra"},
		{"config", "init", "--workflow", "invalid"},
		{"config", "init", "--env", "docker"},
		{"config", "offload"},
		{"config", "offload", "--state-dir", "   "},
		{"config", "offload", "extra"},
	} {
		if code, _, errs := apex(t, dir, args...); code != 64 {
			t.Errorf("apex %q: exit %d, want 64 (%s)", args, code, strings.TrimSpace(errs))
		}
	}
}

func TestConfigInitShowCheckAndWhere(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	extState, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	extSkills, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// Without config, `where` must omit config/offloaded/environment keys.
	code, out, errs := apex(t, root, "where", "--json")
	if code != 0 {
		t.Fatalf("where fresh: exit %d: %s", code, errs)
	}
	var whereFresh map[string]any
	if err := json.Unmarshal([]byte(out), &whereFresh); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"config", "offloaded", "environment"} {
		if _, ok := whereFresh[k]; ok {
			t.Errorf("unexpected key %q in fresh where output: %v", k, whereFresh)
		}
	}

	// `config show` and `config check` succeed with no config.
	if code, out, errs := apex(t, root, "config", "show"); code != 0 || !strings.Contains(out, "config: (none)") {
		t.Fatalf("config show none: exit %d %s\n%s", code, errs, out)
	}
	if code, out, errs := apex(t, root, "config", "check"); code != 0 || !strings.Contains(out, "ok: no static config") {
		t.Fatalf("config check none: exit %d %s\n%s", code, errs, out)
	}

	// Reject filesystem root on init before writing.
	if code, _, _ := apex(t, root, "config", "init", "--state-dir", "/"); code != 64 {
		t.Fatalf("config init --state-dir /: exit %d, want 64", code)
	}

	// Init config with offloaded state & skills and environment target.
	code, out, errs = apex(t, root, "config", "init",
		"--name", "demo",
		"--workflow", "mono-harness",
		"--harness", "claude",
		"--model", "sonnet",
		"--effort", "high",
		"--env", "tart",
		"--state-dir", extState,
		"--skills-dir", extSkills,
		"--json",
	)
	if code != 0 {
		t.Fatalf("config init: exit %d: %s", code, errs)
	}
	var initView struct {
		Exists     bool
		ConfigPath string
		StateDir   string
		SkillsDir  string
		Offloaded  bool
	}
	if err := json.Unmarshal([]byte(out), &initView); err != nil {
		t.Fatal(err)
	}
	if !initView.Exists || !initView.Offloaded || initView.StateDir != extState || initView.SkillsDir != extSkills {
		t.Fatalf("initView = %+v", initView)
	}

	// Second init without --force exits 3 (illegal transition).
	if code, _, _ := apex(t, root, "config", "init", "--name", "other"); code != 3 {
		t.Fatalf("duplicate config init without --force: exit %d, want 3", code)
	}

	// `config check` passes.
	if code, out, errs := apex(t, root, "config", "check", "--json"); code != 0 || !strings.Contains(out, `"ok": true`) {
		t.Fatalf("config check: exit %d %s\n%s", code, errs, out)
	}

	// `where` reflects offloaded paths, config, offloaded, and environment.
	code, out, errs = apex(t, root, "where", "--json")
	if code != 0 {
		t.Fatalf("where configured: exit %d: %s", code, errs)
	}
	var whereCfg map[string]any
	if err := json.Unmarshal([]byte(out), &whereCfg); err != nil {
		t.Fatal(err)
	}
	if whereCfg["state"] != extState || whereCfg["skills"] != extSkills ||
		whereCfg["config"] != initView.ConfigPath || whereCfg["offloaded"] != true ||
		whereCfg["environment"] != "tart" {
		t.Fatalf("where configured = %+v", whereCfg)
	}

	// Offloaded ledger works end-to-end through `apex add` / `apex list`.
	skillDir := filepath.Join(extSkills, "dev")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: dev\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errs = apex(t, root, "add", "task", "offloaded item", "--agent", "dev")
	if code != 0 {
		t.Fatalf("add offloaded: exit %d: %s", code, errs)
	}
	if want := filepath.Join(extState, "ledger", "dev", "001.md"); strings.TrimSpace(out) != want {
		t.Fatalf("add printed %q, want %q", strings.TrimSpace(out), want)
	}

	// Re-init with --force --root-file replaces canonical .apex/config.json with apex.config.json.
	if code, out, errs := apex(t, root, "config", "init", "--name", "root-demo", "--root-file", "--force"); code != 0 {
		t.Fatalf("init --root-file --force: exit %d: %s", code, errs)
	} else if strings.TrimSpace(out) != filepath.Join(root, config.RootRelPath) {
		t.Fatalf("init --root-file printed %q", out)
	}
	if _, err := os.Stat(filepath.Join(root, ".apex", "config.json")); !os.IsNotExist(err) {
		t.Fatal("old .apex/config.json should be removed when switching to --root-file with --force")
	}
}

func TestConfigOffloadCLIAndCorruptExit4(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Create local state and skill.
	skillDir := filepath.Join(root, ".agents", "skills", "dev")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: dev\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := apex(t, root, "add", "task", "move me", "--agent", "dev"); code != 0 {
		t.Fatalf("add: exit %d: %s", code, errs)
	}

	destParent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	destState := filepath.Join(destParent, "offloaded-state")
	code, out, errs := apex(t, root, "config", "offload", "--state-dir", destState, "--json")
	if code != 0 {
		t.Fatalf("offload: exit %d: %s", code, errs)
	}
	var res config.OffloadResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if res.NewStateDir != destState || res.CopiedFiles < 1 {
		t.Fatalf("offload result = %+v", res)
	}
	if _, out, _ := apex(t, root, "list", "--agent", "dev"); !strings.Contains(out, "move me") {
		t.Fatalf("list after offload missing item:\n%s", out)
	}

	// Corrupt config must exit 4 across where, list, config show, config check.
	if err := os.WriteFile(filepath.Join(root, ".apex", "config.json"), []byte(`{"version":99}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"where"},
		{"list", "--agent", "dev"},
		{"config", "show"},
		{"config", "check"},
		{"config", "offload", "--state-dir", filepath.Join(destParent, "other")},
	} {
		if code, _, errs := apex(t, root, args...); code != 4 {
			t.Errorf("apex %v with corrupt config: exit %d, want 4 (%s)", args, code, strings.TrimSpace(errs))
		}
	}
}

func TestConfigInitExtendedEnvFlags(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dataDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fp := "SHA256:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU"

	// Invalid env flags exit 64.
	for _, args := range [][]string{
		{"config", "init", "--env-port", "70000"},
		{"config", "init", "--env-host-key-policy", "off"},
		{"config", "init", "--env-host-key-policy", "pinned"},
		{"config", "init", "--env-distro", "-oBad"},
		{"config", "init", "--env-workdir", "relative"},
		{"config", "init", "--env-mount", "/etc:/etc"},
	} {
		if code, _, errs := apex(t, root, args...); code != 64 {
			t.Errorf("apex %v: exit %d, want 64 (%s)", args, code, strings.TrimSpace(errs))
		}
	}

	code, out, errs := apex(t, root, "config", "init",
		"--env", "remote",
		"--env-distro", "Ubuntu",
		"--env-vm", "apex-vm",
		"--env-host", "dev.internal",
		"--env-user", "coder",
		"--env-port", "2222",
		"--env-workdir", "/workspace/app",
		"--env-credential", "cred_01",
		"--env-host-key-policy", "pinned",
		"--env-fingerprint", fp,
		"--env-mount", dataDir+":/data:rw",
		"--env-mount", ".:/workspace/app:ro",
		"--env-auto-start",
		"--env-forward-mcp=false",
		"--json",
	)
	if code != 0 {
		t.Fatalf("config init extended env: exit %d: %s", code, errs)
	}
	var view struct {
		Config *config.Config
	}
	if err := json.Unmarshal([]byte(out), &view); err != nil {
		t.Fatal(err)
	}
	e := view.Config.Environment
	if e.Target != "remote" || e.Distro != "Ubuntu" || e.VMName != "apex-vm" ||
		e.Host != "dev.internal" || e.User != "coder" || e.Port != 2222 ||
		e.WorkDir != "/workspace/app" || e.CredentialID != "cred_01" ||
		e.HostKeyPolicy != "pinned" || e.HostFingerprint != fp ||
		!e.AutoStart || e.ForwardMCP == nil || *e.ForwardMCP != false ||
		len(e.Mounts) != 2 {
		t.Fatalf("unexpected EnvironmentConfig: %+v", e)
	}
}
