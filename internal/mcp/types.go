package mcp

import (
	"encoding/json"
	"fmt"
)

// Tool is an MCP tool definition as returned by tools/list.
// Known fields are typed for routing and hashing; every other field (title,
// annotations, outputSchema, _meta, future revisions) is preserved in Extra
// so it reaches the client and participates in schema pins unchanged.
type Tool struct {
	Name        string                     `json:"name"`
	Description string                     `json:"description,omitempty"`
	InputSchema json.RawMessage            `json:"inputSchema,omitempty"`
	Extra       map[string]json.RawMessage `json:"-"`
}

var reservedToolFields = map[string]bool{
	"name":        true,
	"description": true,
	"inputSchema": true,
}

// UnmarshalJSON captures the known fields and keeps every other field raw.
func (t *Tool) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	var out Tool
	if raw, ok := fields["name"]; ok {
		if err := json.Unmarshal(raw, &out.Name); err != nil {
			return fmt.Errorf("tool name: %w", err)
		}
		delete(fields, "name")
	}
	if raw, ok := fields["description"]; ok {
		if err := json.Unmarshal(raw, &out.Description); err != nil {
			return fmt.Errorf("tool %q description: %w", out.Name, err)
		}
		delete(fields, "description")
	}
	if raw, ok := fields["inputSchema"]; ok {
		out.InputSchema = raw
		delete(fields, "inputSchema")
	}
	if len(fields) > 0 {
		out.Extra = fields
	}
	*t = out
	return nil
}

// MarshalJSON emits the known and extra fields together. Map marshalling sorts
// keys, so the output is deterministic.
func (t Tool) MarshalJSON() ([]byte, error) {
	fields := make(map[string]json.RawMessage, len(t.Extra)+3)
	for key, raw := range t.Extra {
		if reservedToolFields[key] || len(raw) == 0 {
			continue
		}
		fields[key] = raw
	}
	name, err := json.Marshal(t.Name)
	if err != nil {
		return nil, err
	}
	fields["name"] = name
	if t.Description != "" {
		desc, err := json.Marshal(t.Description)
		if err != nil {
			return nil, err
		}
		fields["description"] = desc
	}
	if len(t.InputSchema) > 0 {
		fields["inputSchema"] = t.InputSchema
	}
	return json.Marshal(fields)
}

// ServerInfo identifies an MCP implementation.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Capabilities is the subset of MCP capabilities mcpslim understands.
type Capabilities struct {
	Tools     *ListChanged `json:"tools,omitempty"`
	Resources *ListChanged `json:"resources,omitempty"`
	Prompts   *ListChanged `json:"prompts,omitempty"`
}

// ListChanged advertises list_changed notification support.
type ListChanged struct {
	ListChanged bool `json:"listChanged"`
}

// InitializeParams is the client side of initialize.
type InitializeParams struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities"`
	ClientInfo      ServerInfo     `json:"clientInfo"`
}

// InitializeResult is the server side of initialize.
type InitializeResult struct {
	ProtocolVersion string       `json:"protocolVersion"`
	Capabilities    Capabilities `json:"capabilities"`
	ServerInfo      ServerInfo   `json:"serverInfo"`
	Instructions    string       `json:"instructions,omitempty"`
}

// ListToolsResult is the tools/list result.
type ListToolsResult struct {
	Tools      []Tool `json:"tools"`
	NextCursor string `json:"nextCursor,omitempty"`
}

// CallToolParams is the tools/call request.
type CallToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// Content is one content block in a tool result.
type Content struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

// CallToolResult is the tools/call result.
type CallToolResult struct {
	Content []Content `json:"content"`
	IsError bool      `json:"isError,omitempty"`
}

// TextResult builds a single text content result.
func TextResult(text string) CallToolResult {
	return CallToolResult{Content: []Content{{Type: "text", Text: text}}}
}
