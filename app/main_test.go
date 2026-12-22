package main

import (
	"path/filepath"
	"testing"
)

func TestWorkspaceDirExplicitOnly(t *testing.T) {
	t.Setenv("APEXCODE_WORKSPACE", "")
	if got := workspaceDir(); got != "" {
		t.Fatalf("workspaceDir() without APEXCODE_WORKSPACE = %q, want empty (must never auto-seed os.Getwd)", got)
	}

	tmp := t.TempDir()
	t.Setenv("APEXCODE_WORKSPACE", tmp)
	if got := workspaceDir(); got != filepath.Clean(tmp) {
		t.Fatalf("workspaceDir() with APEXCODE_WORKSPACE = %q, want %q", got, filepath.Clean(tmp))
	}
}
