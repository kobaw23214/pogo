package llm

import "encoding/json"

// The OpenAI chat-completions shapes we actually use, plus the two extensions
// both target providers rely on. Hand-written rather than pulled from an SDK:
// `reasoning_content` is not part of the official schema, and it is the field
// that carries all of the thinking output for GLM and Kimi.

type wireRequest = requestEnvelope[[]wireMessage]

type requestEnvelope[T any] struct {
	Model         string      `json:"model"`
	Messages      T           `json:"messages"`
	Tools         []wireTool  `json:"tools,omitempty"`
	MaxTokens     int64       `json:"max_tokens,omitempty"`
	Temperature   *float64    `json:"temperature,omitempty"`
	Stream        bool        `json:"stream"`
	StreamOptions *streamOpts `json:"stream_options,omitempty"`
}

type streamOpts struct {
	// Without this, neither provider reports token usage on a streamed call.
	IncludeUsage bool `json:"include_usage"`
}

type wireMessage struct {
	ReasoningContent *string `json:"reasoning_content,omitempty"`
	Role             string  `json:"role"` // system | user | assistant | tool
	Content          string  `json:"content,omitempty"`
	// Parts, when set, replaces Content on the wire with the content-parts
	// array — the multimodal form of a user message. A custom MarshalJSON picks
	// between the two, because two fields cannot both marshal as "content".
	Parts []wireContentPart `json:"-"`
	// Assistant turns that called tools.
	ToolCalls []wireToolCall `json:"tool_calls,omitempty"`
	// Tool result turns.
	ToolCallID string `json:"tool_call_id,omitempty"`
}

// MarshalJSON sends Parts as "content" when present, the plain string otherwise.
// Every message a provider sees is built by toWireMessages, so this is the one
// place the two shapes meet.
//
// A tool message always has a content field, even an empty one. For the other
// roles an empty content is left out, which is right for them: an assistant
// message that only calls tools has none, and that shape is what every
// provider in the catalogue accepts. A tool message is the one role whose
// content the schema requires outright, and leaving the field out got the
// whole request refused (convert.go's ToolResultContent keeps it from being
// empty in the first place; this is for a message built any other way).
func (m wireMessage) MarshalJSON() ([]byte, error) {
	return json.Marshal(m.wireValue())
}

// MarshalJSON results get scanned and copied again by the outer encoder.
// Supply the identical concrete values directly for private image requests
// so that only the final request encoder visits the inline data URLs.
func requestMessages(messages []wireMessage, private bool) any {
	if !private || messages == nil {
		return messages
	}
	values := make([]any, len(messages))
	for i, m := range messages {
		values[i] = m.wireValue()
	}
	return values
}

func (m wireMessage) wireValue() any {
	if m.Parts == nil && m.Role == "tool" {
		return struct {
			Role       string `json:"role"`
			Content    string `json:"content"`
			ToolCallID string `json:"tool_call_id,omitempty"`
		}{m.Role, m.Content, m.ToolCallID}
	}
	if m.Parts == nil {
		type plain wireMessage // shed the method; the plain struct marshals as declared
		return plain(m)
	}
	type partsMessage struct {
		ReasoningContent *string           `json:"reasoning_content,omitempty"`
		Role             string            `json:"role"`
		Content          []wireContentPart `json:"content"`

		ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
		ToolCallID string         `json:"tool_call_id,omitempty"`
	}
	return partsMessage{
		ReasoningContent: m.ReasoningContent,
		Role:             m.Role,
		Content:          m.Parts,
		ToolCalls:        m.ToolCalls,
		ToolCallID:       m.ToolCallID,
	}
}

// wireContentPart is one entry of a multimodal content array. ImageURL carries
// a base64 data: URI — the one form every OpenAI-compatible endpoint in this
// deployment's catalog accepts (ollama rejects remote URLs; a data URI needs no
// second fetch and no egress).
type wireContentPart struct {
	Type     string        `json:"type"` // "text" | "image_url"
	Text     string        `json:"text,omitempty"`
	ImageURL *wireImageURL `json:"image_url,omitempty"`
}

type wireImageURL struct {
	URL string `json:"url"`
}

type wireToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"` // always "function"
	Index    *int         `json:"index,omitempty"`
	Function wireFunction `json:"function"`
}

type wireFunction struct {
	Name string `json:"name,omitempty"`
	// Arguments is a JSON *string*, not an object. Streamed in fragments.
	Arguments string `json:"arguments,omitempty"`
}

type wireTool struct {
	Type     string         `json:"type"` // always "function"
	Function wireToolSchema `json:"function"`
}

type wireToolSchema struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters"`
}

// --- streaming response ---

type wireChunk struct {
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			Content string `json:"content"`
			// ReasoningContent is the GLM / Kimi thinking channel.
			ReasoningContent string         `json:"reasoning_content"`
			ToolCalls        []wireToolCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *wireUsage    `json:"usage"`
	Error *wireAPIError `json:"error"`
}

type wireUsage struct {
	PromptTokens        int64 `json:"prompt_tokens"`
	CompletionTokens    int64 `json:"completion_tokens"`
	PromptTokensDetails struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

type wireAPIError struct {
	Message string          `json:"message"`
	Type    string          `json:"type"`
	Code    json.RawMessage `json:"code"`
}

// wireCode is an error's code as text: providers send it as a string
// ("1308", "insufficient_quota") or a number.
func wireCode(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String()
	}
	return ""
}

func (e *wireAPIError) Error() string {
	if e.Type != "" {
		return e.Type + ": " + e.Message
	}
	return e.Message
}
