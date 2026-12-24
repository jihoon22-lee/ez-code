package acp

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
)

// The parts of the protocol the client uses. What agents add of their own is
// kept as raw JSON or under Meta.

type Implementation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type InitializeParams struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientInfo         Implementation     `json:"clientInfo"`
	ClientCapabilities ClientCapabilities `json:"clientCapabilities"`
}

type ClientCapabilities struct {
	Elicitation Elicitation `json:"elicitation"`
}

type Elicitation struct {
	Form struct{} `json:"form"`
}

type InitializeResult struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentInfo         Implementation    `json:"agentInfo"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
}

type AgentCapabilities struct {
	LoadSession bool `json:"loadSession"`
	Prompt      struct {
		Image bool `json:"image"`
		Audio bool `json:"audio"`
	} `json:"promptCapabilities"`
	MCP struct {
		HTTP bool `json:"http"`
	} `json:"mcpCapabilities"`
	// The requests beyond the basic ones that the agent answers.
	Session struct {
		List   *struct{} `json:"list"`
		Close  *struct{} `json:"close"`
		Fork   *struct{} `json:"fork"`
		Delete *struct{} `json:"delete"`
	} `json:"sessionCapabilities"`
}

// SessionParams opens a new session, or an existing one by its ID.
type SessionParams struct {
	SessionID  string      `json:"sessionId,omitempty"`
	Cwd        string      `json:"cwd"`
	MCPServers []MCPServer `json:"mcpServers"`
}

type MCPServer struct {
	Type    string   `json:"type"`
	Name    string   `json:"name"`
	URL     string   `json:"url"`
	Headers []Header `json:"headers"`
}

type Header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// SessionID names the session of a request that says nothing else.
type SessionID struct {
	SessionID string `json:"sessionId"`
}

// Session is the answer to opening or forking a session. An agent offers its
// choices as ConfigOptions, as Models and Modes, or as both.
type Session struct {
	SessionID     string         `json:"sessionId,omitempty"`
	ConfigOptions []ConfigOption `json:"configOptions,omitempty"`
	Models        struct {
		Current   string `json:"currentModelId"`
		Available Values `json:"availableModels"`
	} `json:"models,omitzero"`
	Modes struct {
		Current   string `json:"currentModeId"`
		Available Values `json:"availableModes"`
	} `json:"modes,omitzero"`
}

// ConfigOption is a choice the user has in a session, with what is chosen.
// Category tells what it is about; its ID is the agent's own.
type ConfigOption struct {
	ID       string `json:"id"`
	Category string `json:"category,omitempty"`
	Current  string `json:"currentValue"`
	Options  Values `json:"options"`
}

// Values are the names of what can be chosen. Agents list them with a title and
// more, options plainly or in groups.
type Values []string

func (v *Values) UnmarshalJSON(raw []byte) error {
	type item struct {
		Value   string `json:"value"`
		ModelID string `json:"modelId"`
		ID      string `json:"id"`
		Options []item `json:"options"`
	}
	*v = nil
	var names []string
	if json.Unmarshal(raw, &names) == nil { // as kept by the client
		*v = names
		return nil
	}
	var items []item
	err := Decode(raw, &items)
	for i := 0; i < len(items); i++ {
		if group := items[i].Options; group != nil {
			items = slices.Insert(items, i+1, group...)
		} else {
			*v = append(*v, cmp.Or(items[i].Value, items[i].ModelID, items[i].ID))
		}
	}
	return err
}

type SetConfigParams struct {
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Value     string `json:"value"`
}

type SetModelParams struct {
	SessionID string `json:"sessionId"`
	ModelID   string `json:"modelId"`
}

type SetModeParams struct {
	SessionID string `json:"sessionId"`
	ModeID    string `json:"modeId"`
}

type ListParams struct {
	Cwd    string `json:"cwd"`
	Cursor string `json:"cursor,omitempty"`
}

type ListResult struct {
	Sessions []SessionInfo `json:"sessions"`
	Next     string        `json:"nextCursor"`
}

type SessionInfo struct {
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	Title     string `json:"title"`
	UpdatedAt any    `json:"updatedAt"`
}

type PromptParams struct {
	SessionID string  `json:"sessionId"`
	Prompt    []Block `json:"prompt"`
}

type PromptResult struct {
	StopReason string `json:"stopReason"`
}

const StopCancelled = "cancelled"

// Block is a piece of a prompt.
type Block struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Data     string `json:"data,omitempty"`
}

func Text(text string) Block { return Block{Type: "text", Text: text} }

type UpdateParams struct {
	SessionID string `json:"sessionId"`
	Update    Update `json:"update"`
}

// Update is any of the things a session reports. Kind tells which fields the
// agent set.
type Update struct {
	Kind          string         `json:"sessionUpdate"`
	MessageID     string         `json:"messageId"`
	Content       Content        `json:"content"`
	UpdatedAt     any            `json:"updatedAt"`
	Entries       []PlanEntry    `json:"entries"`
	ConfigOptions []ConfigOption `json:"configOptions"`
	ModeID        string         `json:"currentModeId"`
	Commands      []Command      `json:"availableCommands"`
	Used          float64        `json:"used"`
	Size          float64        `json:"size"`
	ToolCall
}

const (
	UserChunk     = "user_message_chunk"
	MessageChunk  = "agent_message_chunk"
	ThoughtChunk  = "agent_thought_chunk"
	ToolStart     = "tool_call"
	ToolUpdate    = "tool_call_update"
	PlanUpdate    = "plan"
	UsageUpdate   = "usage_update"
	OptionsUpdate = "config_option_update"
	ModeUpdate    = "current_mode_update"
	CommandUpdate = "available_commands_update"
	InfoUpdate    = "session_info_update"
)

type Command struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type ToolCall struct {
	ID        string         `json:"toolCallId"`
	Name      string         `json:"name"`
	Title     string         `json:"title"` // also that of a session
	ToolKind  string         `json:"kind"`
	Status    string         `json:"status"`
	Locations []Location     `json:"locations"`
	RawInput  any            `json:"rawInput"`
	RawOutput any            `json:"rawOutput"`
	Meta      map[string]any `json:"_meta"`
}

type Location struct {
	Path string  `json:"path"`
	Line float64 `json:"line"`
}

type PlanEntry struct {
	Content  string `json:"content"`
	Status   string `json:"status"`
	Priority string `json:"priority,omitempty"`
}

// Content is one block in a message and a list of them in a tool call.
type Content []ContentItem

type ContentItem struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
	Content  *Block `json:"content"` // of a tool call's text, one level down
	// A diff holds a file before and after the change.
	Path    string `json:"path"`
	OldText string `json:"oldText"`
	NewText string `json:"newText"`
}

// IsDiff tells whether the item is the change of a file. Only its own type says
// so, not that of a block in it.
func (i ContentItem) IsDiff() bool { return i.Type == "diff" }

func (c *Content) UnmarshalJSON(raw []byte) error {
	type list Content
	if strings.HasPrefix(string(raw), "{") {
		raw = []byte("[" + string(raw) + "]")
	}
	return Decode(raw, (*list)(c))
}

func (c Content) Text() string {
	var parts []string
	for _, item := range c {
		text := item.Text
		if item.Content != nil {
			text = item.Content.Text
		}
		if text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

type PermissionParams struct {
	SessionID string             `json:"sessionId"`
	ToolCall  Update             `json:"toolCall"` // may name only what is new about the call
	Options   []PermissionOption `json:"options"`
}

// PermissionOption is an answer the agent takes. Kind is what it grants, Name
// how the agent puts it.
type PermissionOption struct {
	ID   string `json:"optionId"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type PermissionResult struct {
	Outcome Outcome `json:"outcome"`
}

// Outcome is the option the user chose, or that there was no choice.
type Outcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

func Selected(option string) Outcome { return Outcome{Outcome: "selected", OptionID: option} }

var Cancelled = Outcome{Outcome: "cancelled"}

type ElicitationParams struct {
	SessionID string `json:"sessionId"`
	Message   string `json:"message"`
	Schema    struct {
		Properties map[string]map[string]any `json:"properties"`
		Required   []string                  `json:"required"`
	} `json:"requestedSchema"`
}

// ElicitationResult answers with the Action accept, decline or cancel.
type ElicitationResult struct {
	Action  string         `json:"action"`
	Content map[string]any `json:"content,omitzero"`
}
