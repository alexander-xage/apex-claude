package shell

import (
	"strings"

	"apex/app/internal/acp"
)

// ValidEffortLevels lists canonical normalized reasoning/thinking effort levels.
var ValidEffortLevels = []string{"low", "medium", "high", "xhigh", "max", "ultracode"}

// NormalizeEffort returns a canonical lowercase effort level ("low", "medium", "high", "xhigh", "max", "ultracode"),
// or "" for default/unrecognized values.
func NormalizeEffort(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "low":
		return "low"
	case "med", "medium":
		return "medium"
	case "high":
		return "high"
	case "xhigh", "extra-high", "extra_high":
		return "xhigh"
	case "max":
		return "max"
	case "ultracode", "ultra-code", "ultra_code":
		return "ultracode"
	default:
		return ""
	}
}

// SplitModelAndEffort separates a potentially combined model string (such as "claude-sonnet-4-6:high",
// "o3 (medium)", or "claude-opus-4-6-max") into distinct (model, effort) values.
// An explicit rawEffort always takes precedence over an embedded effort suffix.
func SplitModelAndEffort(rawModel, rawEffort string) (model string, effort string) {
	model = strings.TrimSpace(rawModel)
	effort = NormalizeEffort(rawEffort)
	if model == "" {
		return "", effort
	}

	// 1. Parenthesized suffix: "Model Name (Medium)"
	if open := strings.LastIndex(model, "("); open > 0 && strings.HasSuffix(model, ")") {
		inner := strings.TrimSpace(model[open+1 : len(model)-1])
		if parsed := NormalizeEffort(inner); parsed != "" {
			model = strings.TrimSpace(model[:open])
			if effort == "" {
				effort = parsed
			}
			return model, effort
		}
	}

	// 2. Colon or @ separator: "claude-sonnet-4-6:high" or "codex@xhigh"
	for _, sep := range []string{":", "@"} {
		if idx := strings.LastIndex(model, sep); idx > 0 {
			tail := strings.TrimSpace(model[idx+1:])
			if parsed := NormalizeEffort(tail); parsed != "" {
				model = strings.TrimSpace(model[:idx])
				if effort == "" {
					effort = parsed
				}
				return model, effort
			}
		}
	}

	// 3. Trailing dash/space effort token: "o3-high", "claude-opus-4-6 high"
	for _, sep := range []string{"-", " "} {
		if idx := strings.LastIndex(model, sep); idx > 0 {
			tail := strings.TrimSpace(model[idx+1:])
			if parsed := NormalizeEffort(tail); parsed != "" {
				prefix := strings.TrimSpace(model[:idx])
				if prefix != "" {
					model = prefix
					if effort == "" {
						effort = parsed
					}
					return model, effort
				}
			}
		}
	}

	return model, effort
}

// ApplyModelAndEffort attaches separate model and effort configuration to an ACP AgentConfig's environment
// without mutating CLI flags that an ACP server might reject.
func ApplyModelAndEffort(cfg acp.AgentConfig, rawModel, rawEffort string) (acp.AgentConfig, string, string) {
	model, effort := SplitModelAndEffort(rawModel, rawEffort)
	out := cfg
	out.Env = append([]string(nil), cfg.Env...)

	if model != "" {
		out.Env = append(out.Env, "APEXCODE_MODEL="+model)
		switch cfg.ID {
		case "claude":
			out.Env = append(out.Env, "ANTHROPIC_MODEL="+model)
		case "codex":
			out.Env = append(out.Env, "CODEX_MODEL="+model)
		case "agy":
			out.Env = append(out.Env, "ANTIGRAVITY_MODEL="+model)
		}
	}
	if effort != "" {
		out.Env = append(out.Env, "APEXCODE_EFFORT="+effort)
		switch cfg.ID {
		case "claude":
			out.Env = append(out.Env, "CLAUDE_CODE_EFFORT_LEVEL="+effort)
		case "codex":
			out.Env = append(out.Env, "CODEX_REASONING_EFFORT="+effort)
		case "agy":
			out.Env = append(out.Env, "ANTIGRAVITY_EFFORT="+effort)
		}
	}
	return out, model, effort
}
