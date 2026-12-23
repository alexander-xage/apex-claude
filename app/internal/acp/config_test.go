package acp

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeFakeBin(t *testing.T, dir, name string) string {
	t.Helper()
	bin := filepath.Join(dir, name)
	content := "#!/bin/sh\n"
	if runtime.GOOS == "windows" {
		bin += ".cmd"
		content = "@echo off\r\n"
	}
	if err := os.WriteFile(bin, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestResolveSearchesFallbackDirsAfterPath(t *testing.T) {
	dir := t.TempDir()
	bin := writeFakeBin(t, dir, "fake-harness-xyz")
	t.Setenv("PATH", t.TempDir())
	got, err := Resolve("fake-harness-xyz", []string{filepath.Join(dir, "missing"), dir})
	if err != nil || got != bin {
		t.Fatalf("Resolve = %q, %v; want %q", got, err, bin)
	}
	if _, err := Resolve("fake-harness-xyz", nil); err == nil {
		t.Fatal("want not found without fallback")
	}
	if got, err := Resolve(bin, nil); err != nil || got != bin {
		t.Fatalf("absolute path: %q, %v", got, err)
	}
}

func TestRegistryAndOverride(t *testing.T) {
	for _, id := range []string{"agy", "claude", "codex"} {
		t.Setenv(OverrideEnv(id), "")
	}
	t.Setenv(EnvCommandOverride, "")
	agents := Agents()
	var ids, badges []string
	for _, a := range agents {
		ids, badges = append(ids, a.ID), append(badges, a.Badge)
	}
	if got := strings.Join(ids, ","); got != "agy,claude,codex" {
		t.Fatalf("registry ids = %s", got)
	}
	if got := strings.Join(badges, ","); got != "AGY,CLD,CDX" {
		t.Fatalf("badges = %s", got)
	}
	if agents[0].Command != "agy" || len(agents[0].Args) != 2 || agents[0].Args[0] != "acp" || agents[0].Args[1] != "--stdio" {
		t.Fatalf("agy = %+v", agents[0])
	}
	fakeSh := writeFakeBin(t, t.TempDir(), "fake-sh")
	t.Setenv(EnvCommandOverride, fakeSh+" -c true")
	a, err := Lookup("")
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != "agy" || a.Command != fakeSh || len(a.Args) != 2 || a.Args[1] != "true" {
		t.Fatalf("override = %+v", a)
	}
	// The generic override is agy's only; each harness has its own.
	t.Setenv(OverrideEnv("codex"), fakeSh+" -c codex")
	if a, err := Lookup("codex"); err != nil || a.Command != fakeSh || a.Args[1] != "codex" {
		t.Fatalf("codex override = %+v, %v", a, err)
	}
	if _, err := Lookup("nope"); !errors.Is(err, ErrUnknownAgent) {
		t.Fatalf("unknown agent err = %v", err)
	}
}

func TestLookupTriesAlternatesInOrder(t *testing.T) {
	t.Setenv(OverrideEnv("claude"), "")
	emptyHome := t.TempDir()
	t.Setenv("HOME", emptyHome) // keep ~/.local/bin out of the fallback search
	t.Setenv("USERPROFILE", emptyHome)
	t.Setenv("APPDATA", emptyHome)
	t.Setenv("LOCALAPPDATA", emptyHome)
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if _, err := Lookup("claude"); err == nil || !strings.Contains(err.Error(), "claude-agent-acp, claude-code-acp not found") {
		t.Fatalf("missing claude err = %v", err)
	}
	alt := writeFakeBin(t, dir, "claude-code-acp")
	a, err := Lookup("claude")
	if err != nil || a.Command != alt || len(a.Args) != 0 || a.Alternates != nil {
		t.Fatalf("alternate = %+v, %v", a, err)
	}
	primary := writeFakeBin(t, dir, "claude-agent-acp")
	if a, err := Lookup("claude"); err != nil || a.Command != primary {
		t.Fatalf("primary = %+v, %v", a, err)
	}
}

func TestContentBlockDisplay(t *testing.T) {
	for _, tc := range []struct {
		b    ContentBlock
		want string
	}{
		{TextBlock("hi"), "hi"},
		{ContentBlock{Type: "image", Data: "AA"}, "[image]"},
		{ContentBlock{Type: "audio"}, "[audio]"},
		{ContentBlock{Type: "resource_link", URI: "file:///a"}, "[resource: file:///a]"},
		{ContentBlock{Type: "resource", Resource: &EmbeddedResource{URI: "file:///b", Text: "body"}}, "body"},
		{ContentBlock{Type: "resource", Resource: &EmbeddedResource{URI: "file:///b"}}, "[resource: file:///b]"},
	} {
		if got := tc.b.Display(); got != tc.want {
			t.Errorf("%+v: got %q want %q", tc.b, got, tc.want)
		}
	}
}

func TestLatestNVMNodeBinPicksHighestSemver(t *testing.T) {
	root := t.TempDir()
	for _, v := range []string{"v18.20.4", "v22.9.0", "v22.10.0", "v20.19.1"} {
		if err := os.MkdirAll(filepath.Join(root, v, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Version directory without bin/ must be ignored even if numerically higher.
	if err := os.MkdirAll(filepath.Join(root, "v99.0.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "v22.10.0", "bin")
	if got := latestNVMNodeBin(root); got != want {
		t.Fatalf("latestNVMNodeBin = %q, want %q", got, want)
	}
}
