package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"apex/mcp/protocol"
)

// DefaultAgyEffort is the effort level used whenever a caller omits effort.
const DefaultAgyEffort = "medium"

// AgyModelSpec describes one allowed Antigravity subagent model.
type AgyModelSpec struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Tier        string `json:"tier"`
	Meaning     string `json:"meaning"`
}

// AgyProtocolSpec is the workflow protocol returned by the agy_protocol MCP tool.
type AgyProtocolSpec struct {
	Purpose        string         `json:"purpose"`
	Method         string         `json:"method"`
	DefaultEffort  string         `json:"default_effort"`
	AllowedEfforts []string       `json:"allowed_efforts"`
	Orchestrators  string         `json:"orchestrators"`
	Models         []AgyModelSpec `json:"models"`
	Notes          []string       `json:"notes"`
}

// AgyModels lists the only models permitted for Antigravity subagents: Carbon, Neon, and Argon.
var AgyModels = []AgyModelSpec{
	{
		ID:          "carbon",
		DisplayName: "Gemini 4 Carbon",
		Tier:        "fast",
		Meaning:     "Fast, lightweight subagent for search, lookups, mechanical edits, and quick checks.",
	},
	{
		ID:          "neon",
		DisplayName: "Gemini 4 Neon",
		Tier:        "standard",
		Meaning:     "Balanced implementation subagent; default choice for coding, refactoring, and writing tests.",
	},
	{
		ID:          "argon",
		DisplayName: "Gemini 4 Argon",
		Tier:        "deep",
		Meaning:     "Deep reasoning subagent for hard debugging, architecture, and complex analysis.",
	},
}

var validAgyEfforts = map[string]bool{
	"low":    true,
	"medium": true,
	"high":   true,
}

// LookupAgyModel resolves a case-insensitive model alias (carbon, neon, argon)
// or display name ("Gemini 4 Carbon", etc.) to its canonical AgyModelSpec.
func LookupAgyModel(raw string) (AgyModelSpec, error) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	for _, m := range AgyModels {
		if norm == m.ID || norm == strings.ToLower(m.DisplayName) {
			return m, nil
		}
	}
	return AgyModelSpec{}, fmt.Errorf("unsupported agy model %q (allowed: carbon, neon, argon; no orchestrators)", raw)
}

// NormalizeAgyEffort validates effort and defaults empty values to "medium".
func NormalizeAgyEffort(raw string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" {
		return DefaultAgyEffort, nil
	}
	if !validAgyEfforts[norm] {
		return "", fmt.Errorf("unsupported effort %q (allowed: low, medium, high; default: medium)", raw)
	}
	return norm, nil
}

// FormatAgyModelString returns the display model string including effort, e.g. "Gemini 4 Neon (Medium)".
func FormatAgyModelString(m AgyModelSpec, effort string) string {
	titled := strings.ToUpper(effort[:1]) + effort[1:]
	return fmt.Sprintf("%s (%s)", m.DisplayName, titled)
}

// GetAgyProtocol returns the canonical Antigravity subagent workflow protocol.
func GetAgyProtocol() AgyProtocolSpec {
	return AgyProtocolSpec{
		Purpose:        "Launch stateless Antigravity (agy) subagents from Claude Code or other harnesses via apex-peers.",
		Method:         "agy_subagent",
		DefaultEffort:  DefaultAgyEffort,
		AllowedEfforts: []string{"low", "medium", "high"},
		Orchestrators:  "forbidden — only Carbon, Neon, and Argon subagent workers are allowed; never spawn an orchestrator.",
		Models:         AgyModels,
		Notes: []string{
			"Always pass model as one of: carbon, neon, argon.",
			"Effort defaults to medium unless explicitly overridden (low, medium, high).",
			"Subagents are stateless workers: they never write .apex/ ledger or handoff state.",
			"Prefer neon for implementation, carbon for fast search/mechanical edits, argon for deep reasoning/debugging.",
		},
	}
}

// AgySubagentResult is returned by RunAgySubagent.
type AgySubagentResult struct {
	Model   string `json:"model"`
	Effort  string `json:"effort"`
	Display string `json:"display"`
	Repo    string `json:"repo,omitempty"`
	Reply   string `json:"reply"`
}

// RunAgySubagent launches a single stateless Antigravity subagent using the official
// google-antigravity SDK driver, enforcing Carbon/Neon/Argon-only and medium default effort.
func (h *Hub) RunAgySubagent(ctx context.Context, modelRaw, effortRaw, repo, prompt, extraInstructions string) (*AgySubagentResult, error) {
	m, err := LookupAgyModel(modelRaw)
	if err != nil {
		return nil, err
	}
	effort, err := NormalizeAgyEffort(effortRaw)
	if err != nil {
		return nil, err
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return nil, errors.New("prompt is required")
	}
	if repo != "" {
		if abs, err := filepath.Abs(repo); err == nil {
			repo = abs
		}
	}
	if h.driver == nil {
		return nil, errors.New("no SDK driver configured on this hub")
	}

	sys := "You are a stateless Antigravity subagent worker (never an orchestrator; never modify .apex/ ledger or handoff state)."
	if strings.TrimSpace(extraInstructions) != "" {
		sys += "\n\n" + strings.TrimSpace(extraInstructions)
	}

	display := FormatAgyModelString(m, effort)
	sess, err := h.driver.Start(ctx, SessionSpec{
		Agent:              "agy-subagent-" + m.ID,
		Repo:               repo,
		Harness:            HarnessAgy,
		Model:              display,
		Effort:             effort,
		SystemInstructions: sys,
	})
	if err != nil {
		return nil, err
	}
	defer sess.Close()

	reply, err := sess.Send(ctx, prompt)
	if err != nil {
		return nil, fmt.Errorf("agy subagent (%s): %w", display, err)
	}
	return &AgySubagentResult{
		Model:   m.ID,
		Effort:  effort,
		Display: display,
		Repo:    repo,
		Reply:   reply,
	}, nil
}

// RegisterAgyProtocolTools binds agy_protocol and agy_subagent onto srv.
func (h *Hub) RegisterAgyProtocolTools(srv *protocol.Server) {
	srv.RegisterTool(protocol.Tool{
		Name:        "agy_protocol",
		Description: "Return the Antigravity (agy) subagent workflow protocol: allowed models (Carbon, Neon, Argon only — no orchestrators), what each means, default effort (medium), and how to invoke agy_subagent.",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
	}, func(_ context.Context, _ json.RawMessage) (string, error) {
		return mustJSON(GetAgyProtocol()), nil
	})

	srv.RegisterTool(protocol.Tool{
		Name:        "agy_subagent",
		Description: "Launch a stateless Antigravity (agy) subagent (Carbon, Neon, or Argon only — no orchestrators) via the official google-antigravity SDK. Always defaults to medium effort unless explicitly specified.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"model": map[string]any{
					"type":        "string",
					"enum":        []string{"carbon", "neon", "argon"},
					"description": "Subagent model: carbon (fast/search), neon (implementation), argon (deep reasoning). No orchestrators.",
				},
				"effort": map[string]any{
					"type":        "string",
					"enum":        []string{"low", "medium", "high"},
					"default":     "medium",
					"description": "Reasoning effort level (default: medium unless explicitly stated).",
				},
				"prompt": map[string]any{
					"type":        "string",
					"description": "Scoped task brief for the Antigravity subagent.",
				},
				"repo": map[string]any{
					"type":        "string",
					"description": "Absolute path to the repository working directory.",
				},
				"system_instructions": map[string]any{
					"type":        "string",
					"description": "Optional extra system instructions for this subagent run.",
				},
			},
			"required": []string{"model", "prompt"},
		},
	}, func(ctx context.Context, raw json.RawMessage) (string, error) {
		var args struct {
			Model              string `json:"model"`
			Effort             string `json:"effort"`
			Prompt             string `json:"prompt"`
			Repo               string `json:"repo"`
			SystemInstructions string `json:"system_instructions"`
		}
		if err := json.Unmarshal(raw, &args); err != nil {
			return "", err
		}
		res, err := h.RunAgySubagent(ctx, args.Model, args.Effort, args.Repo, args.Prompt, args.SystemInstructions)
		if err != nil {
			return "", err
		}
		return mustJSON(res), nil
	})
}
