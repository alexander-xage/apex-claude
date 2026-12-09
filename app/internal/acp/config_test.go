package acp

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveSearchesFallbackDirsAfterPath(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake-harness-xyz")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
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
	for _, id := range []string{"agy", "claude", "codex", "gemini"} {
		t.Setenv(OverrideEnv(id), "")
	}
	t.Setenv(EnvCommandOverride, "")
	agents := Agents()
	var ids, badges []string
	for _, a := range agents {
		ids, badges = append(ids, a.ID), append(badges, a.Badge)
	}
	if got := strings.Join(ids, ","); got != "agy,claude,codex,gemini" {
		t.Fatalf("registry ids = %s", got)
	}
	if got := strings.Join(badges, ","); got != "AGY,CLD,CDX,GEM" {
		t.Fatalf("badges = %s", got)
	}
	if agents[0].Command != "agy" || len(agents[0].Args) != 2 || agents[0].Args[0] != "acp" || agents[0].Args[1] != "--stdio" {
		t.Fatalf("agy = %+v", agents[0])
	}
	if agents[3].Command != "gemini" || len(agents[3].Args) != 1 || agents[3].Args[0] != "--experimental-acp" {
		t.Fatalf("gemini = %+v", agents[3])
	}
	t.Setenv(EnvCommandOverride, "/bin/sh -c true")
	a, err := Lookup("")
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != "agy" || a.Command != "/bin/sh" || len(a.Args) != 2 || a.Args[1] != "true" {
		t.Fatalf("override = %+v", a)
	}
	// The generic override is agy's only; each harness has its own.
	t.Setenv(OverrideEnv("codex"), "/bin/sh -c codex")
	if a, err := Lookup("codex"); err != nil || a.Command != "/bin/sh" || a.Args[1] != "codex" {
		t.Fatalf("codex override = %+v, %v", a, err)
	}
	if _, err := Lookup("nope"); !errors.Is(err, ErrUnknownAgent) {
		t.Fatalf("unknown agent err = %v", err)
	}
}

func TestLookupTriesAlternatesInOrder(t *testing.T) {
	t.Setenv(OverrideEnv("claude"), "")
	t.Setenv("HOME", t.TempDir()) // keep ~/.local/bin out of the fallback search
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if _, err := Lookup("claude"); err == nil || !strings.Contains(err.Error(), "claude-agent-acp, claude-code-acp not found") {
		t.Fatalf("missing claude err = %v", err)
	}
	alt := filepath.Join(dir, "claude-code-acp")
	if err := os.WriteFile(alt, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	a, err := Lookup("claude")
	if err != nil || a.Command != alt || len(a.Args) != 0 || a.Alternates != nil {
		t.Fatalf("alternate = %+v, %v", a, err)
	}
	primary := filepath.Join(dir, "claude-agent-acp")
	if err := os.WriteFile(primary, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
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
