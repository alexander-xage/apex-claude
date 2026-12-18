package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListWorkspaceFilesAndIgnoreDirs(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("README.md", "# hi")
	mustWrite("src/main.go", "package main")
	mustWrite("src/util/format.go", "package util")
	mustWrite("node_modules/pkg/index.js", "ignored")
	mustWrite(".git/HEAD", "ignored")

	matches, err := listWorkspaceFiles(dir, "main", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 || matches[0].Path != "src/main.go" {
		t.Fatalf("matches for 'main' = %+v, want [src/main.go]", matches)
	}

	all, err := listWorkspaceFiles(dir, "", 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range all {
		if strings.HasPrefix(m.Path, "node_modules/") || strings.HasPrefix(m.Path, ".git/") {
			t.Fatalf("ignored dir leaked into results: %+v", m)
		}
	}
	if len(all) != 3 {
		t.Fatalf("all matches = %d (%+v), want 3", len(all), all)
	}
}

func TestBuildPromptBlocksEmbeddedAndFallback(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "app.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin.dat"), []byte{0, 1, 2, 3}, 0o644); err != nil {
		t.Fatal(err)
	}

	// Embedded context supported: text file -> resource block, binary -> resource_link, inline @src/app.go deduplicated.
	blocks, err := buildPromptBlocks(dir, "check @src/app.go please", []string{"src/app.go", "bin.dat"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 3 {
		t.Fatalf("len(blocks) = %d, want 3 (%+v)", len(blocks), blocks)
	}
	if blocks[0].Type != "text" || blocks[1].Type != "resource" || blocks[1].Resource == nil || blocks[1].Resource.Text != "package app\n" {
		t.Fatalf("unexpected text/resource blocks: %+v", blocks[:2])
	}
	if blocks[2].Type != "resource_link" || blocks[2].Name != "bin.dat" {
		t.Fatalf("unexpected binary block: %+v", blocks[2])
	}

	// Fallback when embeddedContext is false: single text block with inline file contents.
	fallback, err := buildPromptBlocks(dir, "check @src/app.go", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(fallback) != 1 || fallback[0].Type != "text" || !strings.Contains(fallback[0].Text, "package app") {
		t.Fatalf("unexpected fallback blocks: %+v", fallback)
	}

	// Reject path traversal outside workspace.
	if _, err := buildPromptBlocks(dir, "hi", []string{"../outside.txt"}, true); err == nil {
		t.Fatal("expected error for path outside workspace")
	}
}
