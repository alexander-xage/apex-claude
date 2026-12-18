package acp

import (
	"encoding/json"
	"testing"
)

func TestConfigOptionUnmarshalFlatGroupedAndBool(t *testing.T) {
	raw := `{
		"sessionId": "s1",
		"configOptions": [
			{
				"id": "model",
				"name": "Model",
				"category": "model",
				"type": "select",
				"currentValue": "gemini-4-neon",
				"options": [
					{
						"group": "gemini",
						"name": "Gemini",
						"options": [
							{"value": "gemini-4-neon", "name": "Gemini 4 Neon"},
							{"value": "gemini-4-carbon", "name": "Gemini 4 Carbon"}
						]
					}
				]
			},
			{
				"id": "thought_level",
				"name": "Thinking",
				"category": "thought_level",
				"type": "select",
				"currentValue": "high",
				"options": [
					{"value": "low", "name": "Low"},
					{"value": "high", "name": "High"}
				]
			},
			{
				"id": "fast",
				"name": "Fast",
				"type": "boolean",
				"currentValue": true
			}
		]
	}`
	var resp NewSessionResponse
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.ConfigOptions) != 3 {
		t.Fatalf("configOptions len = %d, want 3", len(resp.ConfigOptions))
	}
	modelOpt := resp.ConfigOptions[0]
	if modelOpt.CurrentValue != "gemini-4-neon" || len(modelOpt.Options) != 2 || modelOpt.Options[0].Group != "Gemini" {
		t.Fatalf("modelOpt = %+v", modelOpt)
	}
	if resp.ConfigOptions[2].CurrentValue != "true" {
		t.Fatalf("bool currentValue = %q, want true", resp.ConfigOptions[2].CurrentValue)
	}
}

func TestSessionUpdateConfigOptionUsageCostAndCommandsHint(t *testing.T) {
	cfgRaw := `{"sessionUpdate":"config_option_update","configOptions":[{"id":"mode","category":"mode","type":"select","currentValue":"plan","options":[{"value":"default","name":"Default"},{"value":"plan","name":"Plan"}]}]}`
	var u SessionUpdate
	if err := json.Unmarshal([]byte(cfgRaw), &u); err != nil {
		t.Fatalf("config_option_update: %v", err)
	}
	if u.Kind != UpdateConfigOption || len(u.ConfigOptions) != 1 || u.ConfigOptions[0].CurrentValue != "plan" {
		t.Fatalf("u = %+v", u)
	}

	usageRaw := `{"sessionUpdate":"usage_update","used":12000,"size":200000,"cost":{"amount":0.042,"currency":"USD"}}`
	if err := json.Unmarshal([]byte(usageRaw), &u); err != nil {
		t.Fatalf("usage_update: %v", err)
	}
	if u.Usage == nil || u.Usage.Used != 12000 || u.Usage.Size != 200000 || u.Usage.Cost == nil || u.Usage.Cost.Amount != 0.042 || u.Usage.Cost.Currency != "USD" {
		t.Fatalf("usage = %+v", u.Usage)
	}

	cmdRaw := `{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"review","description":"Review changes","input":{"hint":"<pr>"}}]}`
	if err := json.Unmarshal([]byte(cmdRaw), &u); err != nil {
		t.Fatalf("available_commands_update: %v", err)
	}
	if len(u.AvailableCommands) != 1 || u.AvailableCommands[0].Input == nil || u.AvailableCommands[0].Input.Hint != "<pr>" {
		t.Fatalf("commands = %+v", u.AvailableCommands)
	}
}

func TestInitializeResponseCapabilityHelpers(t *testing.T) {
	resp := InitializeResponse{
		AgentCapabilities: json.RawMessage(`{
			"loadSession": true,
			"mcpCapabilities": {"http": true},
			"promptCapabilities": {"image": true},
			"sessionCapabilities": {"close": {}}
		}`),
	}
	if !resp.SupportsHTTPMCP() || !resp.SupportsLoadSession() || !resp.SupportsSessionClose() || !resp.SupportsImagePrompt() {
		t.Fatalf("expected all capabilities true")
	}
}
