// Package model implements the replaceable model gateway described in
// docs/architecture/tdd.md section 4.4: a provider-agnostic chat contract, an
// OpenAI-compatible HTTP/SSE client and a policy-driven model router.
//
// The package performs no persistence. API keys are supplied by the caller,
// either on OpenAIConfig or per request through ChatRequest.APIKey, and are
// only placed in the Authorization header of outbound requests.
package model

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ErrVisionUnsupported indicates the configured model endpoint rejected image
// content parts (e.g. a text-only model). Callers can fall back to text-only
// UI Automation observations when errors.Is(err, ErrVisionUnsupported) is true.
var ErrVisionUnsupported = errors.New("model: vision/image input is not supported")

const maxErrorDetailBytes = 2048

// Provider is the contract every model backend implements. Consumers depend
// on this interface rather than on OpenAIClient so the gateway can be replaced
// without touching callers.
type Provider interface {
	// Chat performs a single, non-streaming chat completion.
	Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error)
	// Stream starts a streaming chat completion. The returned channel is
	// closed when the stream ends. Errors that happen before streaming starts
	// are returned synchronously; errors after that arrive as a final
	// ChatChunk with Error set, followed by the channel closing.
	Stream(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error)
}

// ModelProvider is an alias for Provider kept for the TDD 4.4 name.
type ModelProvider = Provider

// Role identifies the author of a chat message.
type Role string

const (
	RoleSystem    Role = "system"
	RoleDeveloper Role = "developer"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// ContentPartType identifies an element of a multimodal message payload.
type ContentPartType string

const (
	ContentPartText     ContentPartType = "text"
	ContentPartImageURL ContentPartType = "image_url"
)

// ImageURL mirrors the OpenAI-compatible image_url content part.
type ImageURL struct {
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"` // "low", "high", "auto"
}

// ContentPart is one element of a multimodal chat message.
type ContentPart struct {
	Type     ContentPartType `json:"type"`
	Text     string          `json:"text,omitempty"`
	ImageURL *ImageURL       `json:"image_url,omitempty"`
}

// Message is one entry of the chat history sent to an OpenAI-compatible
// endpoint. Tool call messages are optional: an assistant message may carry
// ToolCalls (with empty Content), and a following tool message carries the
// ToolCallID it answers.
//
// When Parts is empty, MarshalJSON emits "content" as a plain JSON string to
// preserve full compatibility with text-only model servers. When Parts is
// non-empty, MarshalJSON emits an OpenAI-compatible array of ContentPart items.
type Message struct {
	Role       Role          `json:"role"`
	Content    string        `json:"content"`
	Parts      []ContentPart `json:"-"`
	Name       string        `json:"name,omitempty"`
	ToolCallID string        `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall    `json:"tool_calls,omitempty"`
}

// MarshalJSON keeps text-only messages serialized as a string while allowing
// multimodal messages carrying Parts to emit an array of content parts.
func (m Message) MarshalJSON() ([]byte, error) {
	type wireMessage struct {
		Role       Role       `json:"role"`
		Content    any        `json:"content"`
		Name       string     `json:"name,omitempty"`
		ToolCallID string     `json:"tool_call_id,omitempty"`
		ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	}
	content := any(m.Content)
	if len(m.Parts) > 0 {
		content = m.Parts
	}
	return json.Marshal(wireMessage{
		Role:       m.Role,
		Content:    content,
		Name:       m.Name,
		ToolCallID: m.ToolCallID,
		ToolCalls:  m.ToolCalls,
	})
}

// UnmarshalJSON decodes either a plain string or an array of ContentPart items.
func (m *Message) UnmarshalJSON(data []byte) error {
	type wireMessage struct {
		Role       Role            `json:"role"`
		Content    json.RawMessage `json:"content"`
		Name       string          `json:"name,omitempty"`
		ToolCallID string          `json:"tool_call_id,omitempty"`
		ToolCalls  []ToolCall      `json:"tool_calls,omitempty"`
	}
	var wire wireMessage
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	m.Role = wire.Role
	m.Name = wire.Name
	m.ToolCallID = wire.ToolCallID
	m.ToolCalls = wire.ToolCalls
	m.Content = ""
	m.Parts = nil

	trimmed := strings.TrimSpace(string(wire.Content))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var parts []ContentPart
		if err := json.Unmarshal(wire.Content, &parts); err != nil {
			return err
		}
		m.Parts = parts
		return nil
	}
	return json.Unmarshal(wire.Content, &m.Content)
}

// ToolCall is a function call requested by the model in a chat response or
// referenced by an assistant message in the request history.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

// FunctionCall carries a tool name and its JSON-encoded arguments.
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolCallDelta is one incremental tool-call fragment from a streaming
// response. Fragments are correlated by Index; ID, Type and Function.Name are
// normally present only on the first fragment of each call, while
// Function.Arguments carries successive pieces of the JSON arguments text.
type ToolCallDelta struct {
	Index    int          `json:"index"`
	ID       string       `json:"id,omitempty"`
	Type     string       `json:"type,omitempty"`
	Function FunctionCall `json:"function"`
}

// Tool is a function tool offered to the model.
type Tool struct {
	Type     string             `json:"type"`
	Function FunctionDefinition `json:"function"`
}

// FunctionDefinition describes a function tool using JSON Schema.
type FunctionDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

// ResponseFormat constrains the shape of the model output (e.g. "json_object").
type ResponseFormat struct {
	Type string `json:"type"`
}

// JSONObjectResponseFormat requests a valid JSON object from OpenAI-compatible endpoints.
func JSONObjectResponseFormat() *ResponseFormat {
	return &ResponseFormat{Type: "json_object"}
}

// ThinkingConfig toggles explicit thinking/reasoning mode on providers that
// accept a "thinking" object (e.g. DeepSeek/Zhipu/compatible gateways).
type ThinkingConfig struct {
	Type string `json:"type"`
}

// ChatRequest is the provider-agnostic completion request. Timeout and APIKey
// are transport options and are never sent to the model server.
type ChatRequest struct {
	Model           string          `json:"model,omitempty"`
	Messages        []Message       `json:"messages"`
	Temperature     *float64        `json:"temperature,omitempty"`
	MaxTokens       int             `json:"max_tokens,omitempty"`
	ResponseFormat  *ResponseFormat `json:"response_format,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
	Thinking        *ThinkingConfig `json:"thinking,omitempty"`
	Tools           []Tool          `json:"tools,omitempty"`
	// ToolChoice is passed through unchanged: "auto", "none", "required" or a
	// provider-specific object.
	ToolChoice any `json:"tool_choice,omitempty"`

	// Timeout overrides OpenAIConfig.Timeout for this call. Zero uses the
	// provider default; a negative value disables the timeout.
	Timeout time.Duration `json:"-"`
	// APIKey overrides OpenAIConfig.APIKey when non-empty.
	APIKey string `json:"-"`
}

// Usage reports token counts for one completion.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// ChatResponse is the first choice of a non-streaming chat completion.
type ChatResponse struct {
	ID           string     `json:"id,omitempty"`
	Model        string     `json:"model,omitempty"`
	Content      string     `json:"content"`
	FinishReason string     `json:"finish_reason"`
	ToolCalls    []ToolCall `json:"tool_calls,omitempty"`
	Usage        *Usage     `json:"usage,omitempty"`
}

// ChatChunk is one increment of a streaming chat completion.
//
// Delta is the incremental content text, ToolCalls holds incremental tool-call
// fragments, FinishReason is set on the final choice chunk, and Usage is set
// when the server reports token usage (normally a trailing chunk with no
// choices). Error is non-nil on the final chunk when the stream failed after
// it had started; the chunk channel is closed afterwards.
//
// Callers must keep reading the channel until it is closed (or cancel ctx) so
// that the producer goroutine can finish.
type ChatChunk struct {
	ID           string          `json:"id,omitempty"`
	Model        string          `json:"model,omitempty"`
	Delta        string          `json:"delta,omitempty"`
	ToolCalls    []ToolCallDelta `json:"tool_calls,omitempty"`
	FinishReason string          `json:"finish_reason,omitempty"`
	Usage        *Usage          `json:"usage,omitempty"`
	Error        error           `json:"-"`
}

// APIError describes an error reported by an OpenAI-compatible server. It is
// returned for non-2xx HTTP responses and for error envelopes delivered inside
// an otherwise successful (HTTP 200) response; in the latter case StatusCode
// is zero. Message is the provider's human-readable message when the body
// could be parsed, and Body holds the (bounded) raw response body.
type APIError struct {
	Operation  string
	StatusCode int
	Status     string
	Message    string
	Body       string
}

func (e *APIError) Error() string {
	var b strings.Builder
	b.WriteString("model: openai-compatible")
	if e.Operation != "" {
		b.WriteString(" ")
		b.WriteString(e.Operation)
	}
	if e.StatusCode > 0 {
		b.WriteString(": HTTP ")
		if e.Status != "" {
			b.WriteString(e.Status)
		} else {
			b.WriteString(strconv.Itoa(e.StatusCode))
		}
	}
	detail := strings.TrimSpace(e.Message)
	if detail == "" {
		detail = strings.TrimSpace(e.Body)
	}
	if detail != "" {
		b.WriteString(": ")
		b.WriteString(truncateText(detail, maxErrorDetailBytes))
	}
	return b.String()
}

// truncateText limits s to max bytes without splitting a UTF-8 rune.
func truncateText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := s[:max]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut + "..."
}
