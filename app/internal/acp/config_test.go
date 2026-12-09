package acp

import (
	"errors"
	"os"
	"path/filepath"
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
	t.Setenv(EnvCommandOverride, "")
	agents := Agents()
	if len(agents) != 1 || agents[0].ID != "agy" || agents[0].Command != "agy" ||
		len(agents[0].Args) != 2 || agents[0].Args[0] != "acp" || agents[0].Args[1] != "--stdio" {
		t.Fatalf("registry = %+v", agents)
	}
	t.Setenv(EnvCommandOverride, "/bin/sh -c true")
	a, err := Lookup("")
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != "agy" || a.Command != "/bin/sh" || len(a.Args) != 2 || a.Args[1] != "true" {
		t.Fatalf("override = %+v", a)
	}
	if _, err := Lookup("nope"); !errors.Is(err, ErrUnknownAgent) {
		t.Fatalf("unknown agent err = %v", err)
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
