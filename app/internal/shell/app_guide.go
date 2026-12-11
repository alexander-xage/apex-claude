package shell

import (
	"bytes"
	_ "embed"
	"log"
	"os"
	"path/filepath"
	"strings"
)

//go:embed apexcode_guide.md
var apexCodeGuideMarkdown string

// AppGuideFilename is the standalone guide file installed in ApexCode's state directory.
const AppGuideFilename = "APEXCODE_GUIDE.md"

// AppGuideTopics lists the valid topic filters for read_apexcode_guide.
var AppGuideTopics = []string{
	"all",
	"overview",
	"architecture",
	"settings",
	"windows",
	"mcp",
	"comms",
	"shortcuts",
}

// ApexCodeGuide returns the full guide markdown or a single requested topic section.
func ApexCodeGuide(topic string) (resolvedTopic string, content string) {
	t := strings.ToLower(strings.TrimSpace(topic))
	if t == "" || t == "all" {
		return "all", apexCodeGuideMarkdown
	}
	headingByTopic := map[string]string{
		"overview":     "## Overview",
		"architecture": "## Architecture & State Files",
		"settings":     "## Settings & Preferences",
		"windows":      "## Windows & Workspaces",
		"mcp":          "## Global MCP Servers",
		"comms":        "## Cross-ACP Communication",
		"shortcuts":    "## Keyboard Shortcuts",
	}
	heading, ok := headingByTopic[t]
	if !ok {
		return "all", apexCodeGuideMarkdown
	}
	section := extractMarkdownSection(apexCodeGuideMarkdown, heading)
	if section == "" {
		return "all", apexCodeGuideMarkdown
	}
	return t, section
}

func extractMarkdownSection(doc, heading string) string {
	idx := strings.Index(doc, heading)
	if idx < 0 {
		return ""
	}
	rest := doc[idx:]
	next := strings.Index(rest[len(heading):], "\n## ")
	if next < 0 {
		return strings.TrimSpace(rest) + "\n"
	}
	return strings.TrimSpace(rest[:len(heading)+next]) + "\n"
}

// InstallAppGuide writes APEXCODE_GUIDE.md into stateDir so any agent can read it directly as a file.
func InstallAppGuide(stateDir string) string {
	stateDir = strings.TrimSpace(stateDir)
	if stateDir == "" {
		return ""
	}
	path := filepath.Join(stateDir, AppGuideFilename)
	want := []byte(apexCodeGuideMarkdown)
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, want) {
		return path
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		log.Printf("apexcode: create state dir for %s: %v", AppGuideFilename, err)
		return ""
	}
	if err := writeFileAtomic(path, want, 0o644); err != nil {
		log.Printf("apexcode: write %s: %v", path, err)
		return ""
	}
	return path
}
