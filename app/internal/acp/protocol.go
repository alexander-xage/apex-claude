package acp

import (
	"encoding/json"
	"fmt"
)

// ProtocolVersion is the ACP major version this client speaks.
const ProtocolVersion = 1

// ACP method names.
const (
	MethodInitialize             = "initialize"
	MethodAuthenticate           = "authenticate"
	MethodSessionNew             = "session/new"
	MethodSessionLoad            = "session/load"
	MethodSessionClose           = "session/close"
	MethodSessionPrompt          = "session/prompt"
	MethodSessionSteer           = "session/steer"
	MethodSessionSteering        = "_session/steering"
	MethodSessionCancel          = "session/cancel"
	MethodSessionSetMode         = "session/set_mode"
	MethodSessionSetModel        = "session/set_model"
	MethodSessionSetConfigOption = "session/set_config_option"
	MethodSessionUpdate          = "session/update"
	MethodRequestPermission      = "session/request_permission"
)

// CodeAuthRequired is the JSON-RPC error code an ACP agent returns when it needs the user to authenticate first.
const CodeAuthRequired = -32000

// Implementation names a client or agent in the initialize handshake.
type Implementation struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version,omitempty"`
}

type FSCapabilities struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

type ClientCapabilities struct {
	FS       FSCapabilities `json:"fs"`
	Terminal bool           `json:"terminal"`
}

type InitializeRequest struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities ClientCapabilities `json:"clientCapabilities"`
	ClientInfo         *Implementation    `json:"clientInfo,omitempty"`
}

type AuthMethod struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type InitializeResponse struct {
	ProtocolVersion   int             `json:"protocolVersion"`
	AgentCapabilities json.RawMessage `json:"agentCapabilities,omitempty"`
	AgentInfo         *Implementation `json:"agentInfo,omitempty"`
	AuthMethods       []AuthMethod    `json:"authMethods,omitempty"`
}

// SupportsHTTPMCP reports whether AgentCapabilities advertises HTTP MCP support (mcpCapabilities.http == true, with
// mcp_capabilities.http accepted as a snake_case fallback).
func (r InitializeResponse) SupportsHTTPMCP() bool {
	if len(r.AgentCapabilities) == 0 {
		return false
	}
	var caps struct {
		MCP *struct {
			HTTP bool `json:"http"`
		} `json:"mcpCapabilities"`
		MCPSnake *struct {
			HTTP bool `json:"http"`
		} `json:"mcp_capabilities"`
	}
	if err := json.Unmarshal(r.AgentCapabilities, &caps); err != nil {
		return false
	}
	return (caps.MCP != nil && caps.MCP.HTTP) || (caps.MCPSnake != nil && caps.MCPSnake.HTTP)
}

// SupportsSSEMCP reports whether AgentCapabilities advertises SSE MCP support (mcpCapabilities.sse == true, with
// mcp_capabilities.sse accepted as a snake_case fallback).
func (r InitializeResponse) SupportsSSEMCP() bool {
	if len(r.AgentCapabilities) == 0 {
		return false
	}
	var caps struct {
		MCP *struct {
			SSE bool `json:"sse"`
		} `json:"mcpCapabilities"`
		MCPSnake *struct {
			SSE bool `json:"sse"`
		} `json:"mcp_capabilities"`
	}
	if err := json.Unmarshal(r.AgentCapabilities, &caps); err != nil {
		return false
	}
	return (caps.MCP != nil && caps.MCP.SSE) || (caps.MCPSnake != nil && caps.MCPSnake.SSE)
}

// SupportsLoadSession reports whether AgentCapabilities advertises session/load support (loadSession == true, with
// load_session accepted as a snake_case fallback).
func (r InitializeResponse) SupportsLoadSession() bool {
	if len(r.AgentCapabilities) == 0 {
		return false
	}
	var caps struct {
		LoadSession      bool `json:"loadSession"`
		LoadSessionSnake bool `json:"load_session"`
	}
	if err := json.Unmarshal(r.AgentCapabilities, &caps); err != nil {
		return false
	}
	return caps.LoadSession || caps.LoadSessionSnake
}

// SteerMethod returns the mid-turn steering RPC method advertised by the agent:
//   - "_session/steering" when agentCapabilities._meta.steering.supported == true (Codex-ACP / pre-standard ACP)
//   - "session/steer" when agentCapabilities._meta.steer == true or agentCapabilities.steer == true
//   - "" when native mid-turn steering is not advertised.
func (r InitializeResponse) SteerMethod() string {
	if len(r.AgentCapabilities) == 0 {
		return ""
	}
	var caps struct {
		Steer bool `json:"steer"`
		Meta  *struct {
			Steer    bool `json:"steer"`
			Steering *struct {
				Supported bool `json:"supported"`
			} `json:"steering"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(r.AgentCapabilities, &caps); err != nil {
		return ""
	}
	if caps.Meta != nil && caps.Meta.Steering != nil && caps.Meta.Steering.Supported {
		return MethodSessionSteering
	}
	if caps.Steer || (caps.Meta != nil && caps.Meta.Steer) {
		return MethodSessionSteer
	}
	return ""
}

// SupportsSteer reports whether AgentCapabilities advertises native mid-turn steering.
func (r InitializeResponse) SupportsSteer() bool {
	return r.SteerMethod() != ""
}

// SupportsSessionClose reports whether AgentCapabilities advertises session/close support.
func (r InitializeResponse) SupportsSessionClose() bool {
	if len(r.AgentCapabilities) == 0 {
		return false
	}
	var caps struct {
		Session *struct {
			Close json.RawMessage `json:"close"`
		} `json:"sessionCapabilities"`
		SessionSnake *struct {
			Close json.RawMessage `json:"close"`
		} `json:"session_capabilities"`
	}
	if err := json.Unmarshal(r.AgentCapabilities, &caps); err != nil {
		return false
	}
	hasClose := func(raw json.RawMessage) bool {
		return len(raw) > 0 && string(raw) != "null" && string(raw) != "false"
	}
	return (caps.Session != nil && hasClose(caps.Session.Close)) ||
		(caps.SessionSnake != nil && hasClose(caps.SessionSnake.Close))
}

// SupportsImagePrompt reports whether AgentCapabilities advertises promptCapabilities.image.
func (r InitializeResponse) SupportsImagePrompt() bool {
	if len(r.AgentCapabilities) == 0 {
		return false
	}
	var caps struct {
		Prompt *struct {
			Image bool `json:"image"`
		} `json:"promptCapabilities"`
		PromptSnake *struct {
			Image bool `json:"image"`
		} `json:"prompt_capabilities"`
	}
	if err := json.Unmarshal(r.AgentCapabilities, &caps); err != nil {
		return false
	}
	return (caps.Prompt != nil && caps.Prompt.Image) || (caps.PromptSnake != nil && caps.PromptSnake.Image)
}

// SupportsEmbeddedContext reports whether AgentCapabilities advertises promptCapabilities.embeddedContext.
func (r InitializeResponse) SupportsEmbeddedContext() bool {
	if len(r.AgentCapabilities) == 0 {
		return false
	}
	var caps struct {
		Prompt *struct {
			EmbeddedContext bool `json:"embeddedContext"`
		} `json:"promptCapabilities"`
		PromptSnake *struct {
			EmbeddedContext bool `json:"embedded_context"`
		} `json:"prompt_capabilities"`
	}
	if err := json.Unmarshal(r.AgentCapabilities, &caps); err != nil {
		return false
	}
	return (caps.Prompt != nil && caps.Prompt.EmbeddedContext) ||
		(caps.PromptSnake != nil && caps.PromptSnake.EmbeddedContext)
}

type AuthenticateRequest struct {
	MethodID string `json:"methodId"`
}

// HTTPHeader is one HTTP header attached to an HTTP or SSE MCP server in session/new.
type HTTPHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// EnvVariable is one environment variable attached to a stdio MCP server in session/new.
type EnvVariable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// McpServer is an ACP v1 MCP server descriptor (stdio, http, or sse) passed in NewSessionRequest.McpServers.
// MarshalJSON emits only the fields valid for the server's transport and ensures wire arrays are always JSON arrays.
type McpServer struct {
	Type    string        `json:"type,omitempty"`
	Name    string        `json:"name"`
	URL     string        `json:"url,omitempty"`
	Headers []HTTPHeader  `json:"headers,omitempty"`
	Command string        `json:"command,omitempty"`
	Args    []string      `json:"args,omitempty"`
	Env     []EnvVariable `json:"env,omitempty"`
}

func (s McpServer) MarshalJSON() ([]byte, error) {
	if s.Type == "http" || s.Type == "sse" {
		headers := s.Headers
		if headers == nil {
			headers = []HTTPHeader{}
		}
		return json.Marshal(struct {
			Type    string       `json:"type"`
			Name    string       `json:"name"`
			URL     string       `json:"url"`
			Headers []HTTPHeader `json:"headers"`
		}{
			Type:    s.Type,
			Name:    s.Name,
			URL:     s.URL,
			Headers: headers,
		})
	}
	args := s.Args
	if args == nil {
		args = []string{}
	}
	env := s.Env
	if env == nil {
		env = []EnvVariable{}
	}
	return json.Marshal(struct {
		Name    string        `json:"name"`
		Command string        `json:"command"`
		Args    []string      `json:"args"`
		Env     []EnvVariable `json:"env"`
	}{
		Name:    s.Name,
		Command: s.Command,
		Args:    args,
		Env:     env,
	})
}

type NewSessionRequest struct {
	Cwd        string      `json:"cwd"`
	McpServers []McpServer `json:"mcpServers"`
}

type SessionMode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type SessionModeState struct {
	CurrentModeID  string        `json:"currentModeId"`
	AvailableModes []SessionMode `json:"availableModes,omitempty"`
}

type ModelInfo struct {
	ModelID string `json:"modelId"`
	Name    string `json:"name"`
}

type SessionModelState struct {
	CurrentModelID  string      `json:"currentModelId"`
	AvailableModels []ModelInfo `json:"availableModels,omitempty"`
}

// ConfigOptionValue is one selectable value for an ACP SessionConfigOption.
type ConfigOptionValue struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Group       string `json:"group,omitempty"`
}

// ConfigOption is one ACP session configuration option (e.g. model, thought_level, mode).
type ConfigOption struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	Description  string              `json:"description,omitempty"`
	Category     string              `json:"category,omitempty"`
	Type         string              `json:"type"`
	CurrentValue string              `json:"currentValue"`
	Options      []ConfigOptionValue `json:"options,omitempty"`
}

// UnmarshalJSON decodes an ACP config option, normalizing both flat and grouped select options and string/bool currentValue.
func (o *ConfigOption) UnmarshalJSON(b []byte) error {
	var raw struct {
		ID           string            `json:"id"`
		Name         string            `json:"name"`
		Description  string            `json:"description,omitempty"`
		Category     string            `json:"category,omitempty"`
		Type         string            `json:"type"`
		CurrentValue json.RawMessage   `json:"currentValue"`
		Options      []json.RawMessage `json:"options,omitempty"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	o.ID = raw.ID
	o.Name = raw.Name
	o.Description = raw.Description
	o.Category = raw.Category
	o.Type = raw.Type
	o.CurrentValue = ""
	if len(raw.CurrentValue) > 0 && string(raw.CurrentValue) != "null" {
		var s string
		if err := json.Unmarshal(raw.CurrentValue, &s); err == nil {
			o.CurrentValue = s
		} else {
			var bv bool
			if err := json.Unmarshal(raw.CurrentValue, &bv); err == nil {
				if bv {
					o.CurrentValue = "true"
				} else {
					o.CurrentValue = "false"
				}
			}
		}
	}
	o.Options = nil
	for _, item := range raw.Options {
		var grouped struct {
			Group   string              `json:"group"`
			Name    string              `json:"name"`
			Options []ConfigOptionValue `json:"options"`
		}
		if err := json.Unmarshal(item, &grouped); err == nil && len(grouped.Options) > 0 {
			groupLabel := grouped.Name
			if groupLabel == "" {
				groupLabel = grouped.Group
			}
			for _, v := range grouped.Options {
				if v.Group == "" {
					v.Group = groupLabel
				}
				o.Options = append(o.Options, v)
			}
			continue
		}
		var flat ConfigOptionValue
		if err := json.Unmarshal(item, &flat); err == nil && (flat.Value != "" || flat.Name != "") {
			o.Options = append(o.Options, flat)
		}
	}
	return nil
}

type NewSessionResponse struct {
	SessionID     string             `json:"sessionId"`
	Modes         *SessionModeState  `json:"modes,omitempty"`
	Models        *SessionModelState `json:"models,omitempty"`
	ConfigOptions []ConfigOption     `json:"configOptions,omitempty"`
}

type LoadSessionRequest struct {
	SessionID  string      `json:"sessionId"`
	Cwd        string      `json:"cwd"`
	McpServers []McpServer `json:"mcpServers"`
}

type LoadSessionResponse struct {
	SessionID     string             `json:"sessionId,omitempty"`
	Modes         *SessionModeState  `json:"modes,omitempty"`
	Models        *SessionModelState `json:"models,omitempty"`
	ConfigOptions []ConfigOption     `json:"configOptions,omitempty"`
}

type SetModeRequest struct {
	SessionID string `json:"sessionId"`
	ModeID    string `json:"modeId"`
}

type SetModelRequest struct {
	SessionID string `json:"sessionId"`
	ModelID   string `json:"modelId"`
}

type SetConfigOptionRequest struct {
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Value     string `json:"value"`
}

type SetConfigOptionResponse struct {
	ConfigOptions []ConfigOption `json:"configOptions,omitempty"`
}

type CloseSessionRequest struct {
	SessionID string `json:"sessionId"`
}

// EmbeddedResource is the resource of a "resource" content block.
type EmbeddedResource struct {
	URI      string `json:"uri"`
	Text     string `json:"text,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

// ContentBlock is an ACP content block: text, image, audio, resource_link or resource.
type ContentBlock struct {
	Type     string            `json:"type"`
	Text     string            `json:"text,omitempty"`
	Data     string            `json:"data,omitempty"`
	MimeType string            `json:"mimeType,omitempty"`
	URI      string            `json:"uri,omitempty"`
	Name     string            `json:"name,omitempty"`
	Resource *EmbeddedResource `json:"resource,omitempty"`
}

// TextBlock is a text content block.
func TextBlock(text string) ContentBlock { return ContentBlock{Type: "text", Text: text} }

// ResourceBlock is an embedded text resource content block (type: "resource").
func ResourceBlock(uri, mimeType, text string) ContentBlock {
	return ContentBlock{
		Type: "resource",
		Resource: &EmbeddedResource{
			URI:      uri,
			Text:     text,
			MimeType: mimeType,
		},
	}
}

// ResourceLinkBlock is a lightweight resource reference block (type: "resource_link").
func ResourceLinkBlock(uri, name, mimeType string) ContentBlock {
	return ContentBlock{
		Type:     "resource_link",
		URI:      uri,
		Name:     name,
		MimeType: mimeType,
	}
}

// Display renders a block as text; non-text blocks become a bracketed placeholder.
func (b ContentBlock) Display() string {
	switch b.Type {
	case "text":
		return b.Text
	case "resource_link":
		return fmt.Sprintf("[resource: %s]", b.URI)
	case "resource":
		if b.Resource != nil {
			if b.Resource.Text != "" {
				return b.Resource.Text
			}
			return fmt.Sprintf("[resource: %s]", b.Resource.URI)
		}
		return "[resource]"
	case "":
		return ""
	default:
		return "[" + b.Type + "]"
	}
}

type PromptRequest struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
}

// SteerMeta configures pre-standard ACP `_session/steering` metadata (Codex-ACP).
type SteerMeta struct {
	Steering *SteerOptions `json:"steering,omitempty"`
}

type SteerOptions struct {
	IdleBehavior string `json:"idleBehavior,omitempty"` // "promptRequired"
}

type SteerRequest struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
	Meta      *SteerMeta     `json:"_meta,omitempty"`
}

type SteerResponse struct {
	MessageID string `json:"messageId,omitempty"`
	Outcome   string `json:"outcome,omitempty"` // "injected" | "startedNewTurn" | "promptRequired"
	Reason    string `json:"reason,omitempty"`
	Accepted  bool   `json:"accepted,omitempty"`
}

// StopReason is why a prompt turn ended.
type StopReason string

const (
	StopEndTurn         StopReason = "end_turn"
	StopMaxTokens       StopReason = "max_tokens"
	StopMaxTurnRequests StopReason = "max_turn_requests"
	StopRefusal         StopReason = "refusal"
	StopCancelled       StopReason = "cancelled"
)

type PromptResponse struct {
	StopReason StopReason `json:"stopReason"`
}

type CancelNotification struct {
	SessionID string `json:"sessionId"`
}

type ToolCallLocation struct {
	Path string `json:"path"`
	Line *int   `json:"line,omitempty"`
}

// ToolCallContent is one item of a tool call's content: "content" (a block), "diff" or "terminal".
type ToolCallContent struct {
	Type       string        `json:"type"`
	Content    *ContentBlock `json:"content,omitempty"`
	Path       string        `json:"path,omitempty"`
	OldText    *string       `json:"oldText,omitempty"`
	NewText    string        `json:"newText,omitempty"`
	TerminalID string        `json:"terminalId,omitempty"`
}

// ToolCallUpdate carries a tool call or a patch to one. Nil fields were absent on the wire; present fields replace.
type ToolCallUpdate struct {
	ToolCallID string              `json:"toolCallId"`
	Title      *string             `json:"title,omitempty"`
	Kind       *string             `json:"kind,omitempty"`
	Status     *string             `json:"status,omitempty"`
	Content    *[]ToolCallContent  `json:"content,omitempty"`
	Locations  *[]ToolCallLocation `json:"locations,omitempty"`
	RawInput   json.RawMessage     `json:"rawInput,omitempty"`
	RawOutput  json.RawMessage     `json:"rawOutput,omitempty"`
}

type PlanEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority,omitempty"`
	Status   string `json:"status"`
}

// AvailableCommandInput describes optional argument hint for an ACP slash command.
type AvailableCommandInput struct {
	Hint string `json:"hint,omitempty"`
}

// AvailableCommand is one slash command advertised by an ACP agent via available_commands_update.
type AvailableCommand struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description,omitempty"`
	Input       *AvailableCommandInput `json:"input,omitempty"`
}

// Session update kinds.
const (
	UpdateUserMessageChunk  = "user_message_chunk"
	UpdateAgentMessageChunk = "agent_message_chunk"
	UpdateAgentThoughtChunk = "agent_thought_chunk"
	UpdateToolCall          = "tool_call"
	UpdateToolCallUpdate    = "tool_call_update"
	UpdatePlan              = "plan"
	UpdateCurrentMode       = "current_mode_update"
	UpdateSessionInfo       = "session_info_update"
	UpdateAvailableCommands = "available_commands_update"
	UpdateConfigOption      = "config_option_update"
	UpdateUsage             = "usage_update"
)

// UsageCost reports optional cumulative session cost from an ACP usage_update notification.
type UsageCost struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}

// UsageUpdate reports current context window usage from an ACP usage_update notification.
type UsageUpdate struct {
	Used int64      `json:"used"`
	Size int64      `json:"size"`
	Cost *UsageCost `json:"cost,omitempty"`
}

// SessionUpdate is the decoded "update" of a session/update notification. Kind is the wire's sessionUpdate; exactly
// the fields for that kind are set. Unknown kinds keep only Kind and Raw.
type SessionUpdate struct {
	Kind              string
	Chunk             *ContentBlock      // *_message_chunk, agent_thought_chunk
	ToolCall          *ToolCallUpdate    // tool_call, tool_call_update
	Plan              []PlanEntry        // plan
	CurrentModeID     string             // current_mode_update
	SessionTitle      string             // session_info_update
	AvailableCommands []AvailableCommand // available_commands_update
	ConfigOptions     []ConfigOption     // config_option_update
	Usage             *UsageUpdate       // usage_update
	Raw               json.RawMessage
}

func (u *SessionUpdate) UnmarshalJSON(b []byte) error {
	var head struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	if err := json.Unmarshal(b, &head); err != nil {
		return err
	}
	*u = SessionUpdate{Kind: head.SessionUpdate, Raw: append(json.RawMessage(nil), b...)}
	switch u.Kind {
	case UpdateUserMessageChunk, UpdateAgentMessageChunk, UpdateAgentThoughtChunk:
		var v struct {
			Content ContentBlock `json:"content"`
		}
		if err := json.Unmarshal(b, &v); err != nil {
			return fmt.Errorf("%s: %w", u.Kind, err)
		}
		u.Chunk = &v.Content
	case UpdateToolCall, UpdateToolCallUpdate:
		var v ToolCallUpdate
		if err := json.Unmarshal(b, &v); err != nil {
			return fmt.Errorf("%s: %w", u.Kind, err)
		}
		u.ToolCall = &v
	case UpdatePlan:
		var v struct {
			Entries []PlanEntry `json:"entries"`
		}
		if err := json.Unmarshal(b, &v); err != nil {
			return fmt.Errorf("%s: %w", u.Kind, err)
		}
		u.Plan = v.Entries
		if u.Plan == nil {
			u.Plan = []PlanEntry{}
		}
	case UpdateCurrentMode:
		var v struct {
			CurrentModeID string `json:"currentModeId"`
		}
		if err := json.Unmarshal(b, &v); err != nil {
			return fmt.Errorf("%s: %w", u.Kind, err)
		}
		u.CurrentModeID = v.CurrentModeID
	case UpdateSessionInfo:
		var v struct {
			Title string `json:"title"`
		}
		if err := json.Unmarshal(b, &v); err != nil {
			return fmt.Errorf("%s: %w", u.Kind, err)
		}
		u.SessionTitle = v.Title
	case UpdateAvailableCommands:
		var v struct {
			AvailableCommands []AvailableCommand `json:"availableCommands"`
		}
		if err := json.Unmarshal(b, &v); err != nil {
			return fmt.Errorf("%s: %w", u.Kind, err)
		}
		u.AvailableCommands = v.AvailableCommands
	case UpdateConfigOption:
		var v struct {
			ConfigOptions []ConfigOption `json:"configOptions"`
		}
		if err := json.Unmarshal(b, &v); err != nil {
			return fmt.Errorf("%s: %w", u.Kind, err)
		}
		u.ConfigOptions = v.ConfigOptions
	case UpdateUsage:
		var v struct {
			Used          int64      `json:"used"`
			Size          int64      `json:"size"`
			ContextUsed   int64      `json:"contextUsed"`
			ContextSize   int64      `json:"contextSize"`
			InputTokens   int64      `json:"inputTokens"`
			ContextWindow int64      `json:"contextWindow"`
			Cost          *UsageCost `json:"cost,omitempty"`
		}
		if err := json.Unmarshal(b, &v); err != nil {
			return fmt.Errorf("%s: %w", u.Kind, err)
		}
		used := v.Used
		if used == 0 {
			if v.ContextUsed > 0 {
				used = v.ContextUsed
			} else if v.InputTokens > 0 {
				used = v.InputTokens
			}
		}
		size := v.Size
		if size == 0 {
			if v.ContextSize > 0 {
				size = v.ContextSize
			} else if v.ContextWindow > 0 {
				size = v.ContextWindow
			}
		}
		u.Usage = &UsageUpdate{Used: used, Size: size, Cost: v.Cost}
	}
	return nil
}

type SessionNotification struct {
	SessionID string        `json:"sessionId"`
	Update    SessionUpdate `json:"update"`
}

// Permission option kinds.
const (
	OptionAllowOnce    = "allow_once"
	OptionAllowAlways  = "allow_always"
	OptionRejectOnce   = "reject_once"
	OptionRejectAlways = "reject_always"
)

type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

type RequestPermissionRequest struct {
	SessionID string             `json:"sessionId"`
	ToolCall  ToolCallUpdate     `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
}

// Permission outcomes.
const (
	OutcomeSelected  = "selected"
	OutcomeCancelled = "cancelled"
)

type PermissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

type RequestPermissionResponse struct {
	Outcome PermissionOutcome `json:"outcome"`
}

// Selected is the response choosing optionID.
func Selected(optionID string) RequestPermissionResponse {
	return RequestPermissionResponse{Outcome: PermissionOutcome{Outcome: OutcomeSelected, OptionID: optionID}}
}

// Cancelled is the response for a permission request whose turn was cancelled.
func Cancelled() RequestPermissionResponse {
	return RequestPermissionResponse{Outcome: PermissionOutcome{Outcome: OutcomeCancelled}}
}
