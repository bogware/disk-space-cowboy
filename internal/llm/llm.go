// Package llm is a small provider-neutral chat layer with tool calling and
// streaming, with adapters for Anthropic (direct and Amazon Bedrock), OpenAI
// and Ollama.
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// Role of a message author.
type Role string

// Roles.
const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

// Part types.
const (
	PartText       = "text"
	PartToolCall   = "tool_call"
	PartToolResult = "tool_result"
)

// Part is one piece of message content.
type Part struct {
	Type       string          `json:"type"`
	Text       string          `json:"text,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	ToolName   string          `json:"tool_name,omitempty"`
	Args       json.RawMessage `json:"args,omitempty"`
	IsError    bool            `json:"is_error,omitempty"`
}

// Message is a conversation turn.
type Message struct {
	Role  Role   `json:"role"`
	Parts []Part `json:"parts"`
	// Provider and Native hold the provider's own serialization of an
	// assistant turn (thinking blocks, reasoning items) for lossless replay
	// to the same provider. Other providers use Parts.
	Provider string          `json:"provider,omitempty"`
	Native   json.RawMessage `json:"native,omitempty"`
}

// Text concatenates the text parts.
func (m Message) Text() string {
	s := ""
	for _, p := range m.Parts {
		if p.Type == PartText {
			s += p.Text
		}
	}
	return s
}

// ToolCalls returns the tool-call parts.
func (m Message) ToolCalls() []Part {
	var out []Part
	for _, p := range m.Parts {
		if p.Type == PartToolCall {
			out = append(out, p)
		}
	}
	return out
}

// UserText builds a user message.
func UserText(s string) Message {
	return Message{Role: RoleUser, Parts: []Part{{Type: PartText, Text: s}}}
}

// ToolSpec declares a tool. Schema is a JSON Schema object.
type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Schema      map[string]any `json:"schema"`
}

// Request is one model call.
type Request struct {
	System    string
	Messages  []Message
	Tools     []ToolSpec
	MaxTokens int
}

// Stop reasons, normalized across providers.
const (
	StopEnd       = "end"
	StopToolUse   = "tool_use"
	StopMaxTokens = "max_tokens"
	StopRefusal   = "refusal"
	StopOther     = "other"
)

// Usage counts tokens.
type Usage struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
}

// Response is a completed model turn.
type Response struct {
	Message    Message
	StopReason string
	Usage      Usage
}

// Provider is a chat model backend.
type Provider interface {
	Name() string
	Model() string
	// Chat sends req and streams text deltas to onText (which may be nil).
	Chat(ctx context.Context, req Request, onText func(string)) (*Response, error)
}

// ErrNoCredentials is returned when a provider has no usable credentials.
var ErrNoCredentials = errors.New("no credentials configured")

// schemaParts splits a JSON schema into properties and required fields.
func schemaParts(s map[string]any) (props any, required []string) {
	props = s["properties"]
	if props == nil {
		props = map[string]any{}
	}
	switch r := s["required"].(type) {
	case []string:
		required = r
	case []any:
		for _, v := range r {
			if str, ok := v.(string); ok {
				required = append(required, str)
			}
		}
	}
	return props, required
}

// argsOrEmpty returns raw JSON args, defaulting to {}.
func argsOrEmpty(a json.RawMessage) json.RawMessage {
	if len(a) == 0 || !json.Valid(a) {
		return json.RawMessage(`{}`)
	}
	return a
}

func wrapErr(provider string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", provider, err)
}
