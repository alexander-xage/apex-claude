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

func TestFileMatchesFromRemotePaths(t *testing.T) {
	raw := []string{
		"./src/main.go",
		"src/main.go", // duplicate
		"../etc/passwd",
		"README.md",
		"pkg/util/main_helper.go",
	}
	got := fileMatchesFromRemotePaths(raw, "main", 10)
	if len(got) != 2 {
		t.Fatalf("got %d matches (%+v), want 2", len(got), got)
	}
	if got[0].Path != "src/main.go" || got[0].Name != "main.go" || got[0].Dir != "src" {
		t.Fatalf("first match = %+v", got[0])
	}
	if got[1].Path != "pkg/util/main_helper.go" {
		t.Fatalf("second match = %+v", got[1])
	}
	all := fileMatchesFromRemotePaths(raw, "", 2)
	if len(all) != 2 {
		t.Fatalf("limit not enforced: got %+v", all)
	}
	for _, m := range all {
		if strings.Contains(m.Path, "..") {
			t.Fatalf("traversal path leaked: %+v", m)
		}
	}
}

func TestBuildPromptBlocksWithRemoteFallback(t *testing.T) {
	hostDir := t.TempDir()
	reader := func(cleanRel string) (string, []byte, bool, error) {
		switch cleanRel {
		case "src/guest.go":
			return "/remote/proj/src/guest.go", []byte("package guest\n"), false, nil
		case "assets/blob.bin":
			return "/remote/proj/assets/blob.bin", []byte{0, 1, 2, 3}, false, nil
		case "logs/huge.txt":
			return "/remote/proj/logs/huge.txt", []byte("partial"), true, nil
		default:
			return "", nil, false, os.ErrNotExist
		}
	}

	// Embedded context supported: text -> resource block (file://<guestAbs>), binary/truncated -> resource_link.
	blocks, err := buildPromptBlocksWithRemote(hostDir, "check these", []string{"src/guest.go", "assets/blob.bin", "logs/huge.txt"}, true, reader)
	if err != nil {
		t.Fatalf("buildPromptBlocksWithRemote: %v", err)
	}
	if len(blocks) != 4 {
		t.Fatalf("len(blocks) = %d, want 4 (%+v)", len(blocks), blocks)
	}
	if blocks[1].Type != "resource" || blocks[1].Resource == nil || blocks[1].Resource.URI != "file:///remote/proj/src/guest.go" || blocks[1].Resource.Text != "package guest\n" {
		t.Fatalf("unexpected guest resource block: %+v", blocks[1])
	}
	if blocks[2].Type != "resource_link" || blocks[2].URI != "file:///remote/proj/assets/blob.bin" {
		t.Fatalf("unexpected guest binary link block: %+v", blocks[2])
	}
	if blocks[3].Type != "resource_link" || blocks[3].URI != "file:///remote/proj/logs/huge.txt" {
		t.Fatalf("unexpected guest truncated link block: %+v", blocks[3])
	}

	// Inline text fallback when supportsEmbeddedContext == false.
	inline, err := buildPromptBlocksWithRemote(hostDir, "check", []string{"src/guest.go", "assets/blob.bin"}, false, reader)
	if err != nil {
		t.Fatalf("inline remote fallback: %v", err)
	}
	if len(inline) != 1 || !strings.Contains(inline[0].Text, "--- src/guest.go ---\npackage guest") || !strings.Contains(inline[0].Text, "[file: assets/blob.bin]") {
		t.Fatalf("unexpected inline fallback: %+v", inline)
	}

	// Rejects leading slash, traversal, and control characters.
	for _, bad := range []string{"/etc/passwd", "../secret.txt", "a/../b/../../c", "bad\nname.txt", "bad\x00name.txt"} {
		if _, err := buildPromptBlocksWithRemote(hostDir, "hi", []string{bad}, true, reader); err == nil {
			t.Errorf("expected rejection for unsafe guest path %q", bad)
		}
	}
}
