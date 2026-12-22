package vault

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseAndPreviewDotEnvZeroSecrets(t *testing.T) {
	raw := "\xef\xbb\xbf# App config\n" +
		"PORT=3000 # inline comment\n" +
		"NODE_ENV=development\n" +
		"export OPENAI_API_KEY=\"sk-live-secret-999\"\n" +
		"STRIPE_WEBHOOK_SECRET='whsec_abc#notcomment'\n" +
		"MULTILINE_CERT=\"line1\\nline2\"\n" +
		"DATABASE_URL=postgres://user:superpass@localhost:5432/app\n" +
		"EMPTY_KEY=\n" +
		"INVALID LINE\n" +
		"123BAD=foo\n"

	prev, err := PreviewDotEnvText(nil, raw, ".env.production")
	if err != nil {
		t.Fatalf("PreviewDotEnvText: %v", err)
	}
	if prev.InferredEnvTag != EnvTagProd {
		t.Fatalf("InferredEnvTag = %q, want %q", prev.InferredEnvTag, EnvTagProd)
	}
	if prev.ValidKeys != 6 {
		t.Fatalf("ValidKeys = %d, want 6 (%+v)", prev.ValidKeys, prev.Entries)
	}
	if prev.SecretKeys != 4 {
		t.Fatalf("SecretKeys = %d, want 4 (%+v)", prev.SecretKeys, prev.Entries)
	}
	if prev.SkippedCount != 2 {
		t.Fatalf("SkippedCount = %d, want 2", prev.SkippedCount)
	}

	// Zero-secret invariant: raw secret values must NEVER appear anywhere in preview JSON.
	rawJSON, _ := json.Marshal(prev)
	for _, secret := range []string{"sk-live-secret-999", "whsec_abc#notcomment", "superpass", "line1"} {
		if strings.Contains(string(rawJSON), secret) {
			t.Fatalf("preview JSON leaked raw secret %q: %s", secret, string(rawJSON))
		}
	}
}

func TestScanAndImportDotEnvFile(t *testing.T) {
	store, err := NewStore(t.TempDir(), NewMemoryKeyProvider())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	wsDir := t.TempDir()
	envPath := filepath.Join(wsDir, ".env.local")
	envContent := "PORT=8080\nOPENAI_API_KEY=sk-initial-123\nDATABASE_URL=postgres://admin:pw1@db:5432/dev\n"
	if err := os.WriteFile(envPath, []byte(envContent), 0o600); err != nil {
		t.Fatal(err)
	}
	// Example template and node_modules should be skipped.
	if err := os.WriteFile(filepath.Join(wsDir, ".env.example"), []byte("OPENAI_API_KEY=changeme\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	nmDir := filepath.Join(wsDir, "node_modules", "pkg")
	if err := os.MkdirAll(nmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nmDir, ".env"), []byte("SECRET_KEY=ignored\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	discovered := ScanDotEnvFiles(store.List(ListFilter{}), []DotEnvScanRoot{
		{WorkspaceID: "w1", WorkspaceName: "demo", RootPath: wsDir},
	})
	if len(discovered) != 1 {
		t.Fatalf("ScanDotEnvFiles len = %d, want 1: %+v", len(discovered), discovered)
	}
	if discovered[0].Filename != ".env.local" || discovered[0].InferredEnvTag != EnvTagDev || discovered[0].SecretKeys != 2 || discovered[0].TotalKeys != 3 {
		t.Fatalf("unexpected discovered file: %+v", discovered[0])
	}

	// 1. Import secrets only into workspace scope with AutoInjectShell=true.
	res, err := ImportDotEnv(store, DotEnvImportRequest{
		FilePath:        envPath,
		Scope:           "w1",
		SecretsOnly:     true,
		AutoInjectShell: true,
		DuplicateMode:   "skip",
	})
	if err != nil {
		t.Fatalf("ImportDotEnv: %v", err)
	}
	if res.Imported != 2 || res.Updated != 0 || res.Skipped != 1 {
		t.Fatalf("ImportDotEnv result = %+v, want imported=2 updated=0 skipped=1", res)
	}

	creds := store.List(ListFilter{Kind: KindSecret})
	if len(creds) != 2 {
		t.Fatalf("stored secrets len = %d, want 2", len(creds))
	}
	shellEnv := store.ShellEnvForWorkspace("w1")
	if len(shellEnv) != 2 {
		t.Fatalf("ShellEnvForWorkspace len = %d, want 2 (%v)", len(shellEnv), shellEnv)
	}

	// 2. Re-import with updated value and DuplicateMode="update" + SelectedKeys.
	if err := os.WriteFile(envPath, []byte("OPENAI_API_KEY=sk-rotated-456\nPORT=9090\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res2, err := ImportDotEnv(store, DotEnvImportRequest{
		FilePath:      envPath,
		Scope:         "w1",
		SelectedKeys:  []string{"OPENAI_API_KEY", "PORT"},
		DuplicateMode: "update",
	})
	if err != nil {
		t.Fatalf("ImportDotEnv update: %v", err)
	}
	if res2.Updated != 1 || res2.Imported != 1 {
		t.Fatalf("ImportDotEnv update result = %+v, want updated=1 imported=1", res2)
	}

	// Verify rotated secret persisted.
	for _, c := range store.List(ListFilter{Kind: KindSecret}) {
		if c.EnvVar == "OPENAI_API_KEY" {
			detail, err := store.RevealForUI(c.ID)
			if err != nil {
				t.Fatalf("RevealForUI: %v", err)
			}
			if detail.Value != "sk-rotated-456" {
				t.Fatalf("OPENAI_API_KEY value = %q, want sk-rotated-456", detail.Value)
			}
		}
	}
}
