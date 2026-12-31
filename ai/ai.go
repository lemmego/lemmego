// Package ai provides provider-neutral text generation and tool execution.
//
// Provider adapters translate these values to a vendor's HTTP API. The core
// deliberately has no application, database, or HTTP-client dependency.
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"lemmego.org/ai/parts"
)

// Role identifies who produced a message.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

var (
	ErrNoProvider   = errors.New("ai: no provider is configured")
	ErrUnknownTool  = errors.New("ai: provider requested an unknown tool")
	ErrMaxSteps     = errors.New("ai: maximum tool steps reached")
	ErrInvalidInput = errors.New("ai: invalid request")
)

// Message is one turn in a text conversation. Tool calls are assistant
// messages; their results follow as RoleTool messages with the same call ID.
type Message struct {
	Role         Role          `json:"role"`
	Content      string        `json:"content,omitempty"`
	ContentParts []ContentPart `json:"content_parts,omitempty"`
	ToolCalls    []ToolCall    `json:"tool_calls,omitempty"`
	ToolCallID   string        `json:"tool_call_id,omitempty"`
}

// ContentType identifies one typed multimodal input part.
type ContentType string

const (
	ContentText  ContentType = "text"
	ContentImage ContentType = "image"
	ContentAudio ContentType = "audio"
	ContentVideo ContentType = "video"
)

// Media holds one remote or inline media source. Set exactly one of URL or
// Data; inline bytes are encoded by provider adapters as required by their API.
type Media struct {
	MIMEType string `json:"mime_type"`
	URL      string `json:"url,omitempty"`
	Data     []byte `json:"data,omitempty"`
}

// ContentPart is a text or media input inside a message. Provider adapters may
// support different media types and should report those differences through
// provider capabilities.
type ContentPart struct {
	Type  ContentType `json:"type"`
	Text  string      `json:"text,omitempty"`
	Media Media       `json:"media,omitempty"`
}

// Validate checks the part's local shape before a provider request is made.
func (p ContentPart) Validate() error {
	switch p.Type {
	case ContentText:
		if p.Text == "" || (p.Media.MIMEType != "" || p.Media.URL != "" || len(p.Media.Data) != 0) {
			return fmt.Errorf("%w: text parts require text and no media", ErrInvalidInput)
		}
	case ContentImage, ContentAudio, ContentVideo:
		if p.Text != "" || strings.TrimSpace(p.Media.MIMEType) == "" || (p.Media.URL == "") == (len(p.Media.Data) == 0) {
			return fmt.Errorf("%w: media parts require a MIME type and exactly one URL or data value", ErrInvalidInput)
		}
	default:
		return fmt.Errorf("%w: unsupported content part type %q", ErrInvalidInput, p.Type)
	}
	return nil
}

// ToolCall is a provider's request to invoke one declared tool.
type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// Tool is an application-owned function a model may request. Its fields stay
// private so a tool always has a validated schema and typed argument decoder.
type Tool struct {
	name        string
	description string
	parameters  json.RawMessage
	approval    bool
	execute     func(context.Context, json.RawMessage) (string, error)
}

// ToolOption configures a validated tool definition.
type ToolOption func(*Tool) error

// WithApprovalRequired pauses an agent run before executing this tool. A
// caller must explicitly approve or decline the pending tool call with Client.Resume.
func WithApprovalRequired() ToolOption {
	return func(tool *Tool) error {
		if tool == nil {
			return fmt.Errorf("%w: tool is required", ErrInvalidInput)
		}
		tool.approval = true
		return nil
	}
}

// NewTool builds a tool that strictly decodes its JSON arguments to T, rejects
// unknown fields, and runs validate before execute. The schema is sent to the
// model; validate remains the authority for application rules.
func NewTool[T any](name, description string, parameters json.RawMessage, validate func(T) error, execute func(context.Context, T) (string, error), options ...ToolOption) (Tool, error) {
	if !validToolName(name) || execute == nil || validate == nil || !json.Valid(parameters) {
		return Tool{}, fmt.Errorf("%w: tool name, schema, validator, and executor are required", ErrInvalidInput)
	}
	var schema map[string]json.RawMessage
	if err := json.Unmarshal(parameters, &schema); err != nil {
		return Tool{}, fmt.Errorf("%w: tool %q schema must be a JSON object", ErrInvalidInput, name)
	}
	var schemaType string
	if err := json.Unmarshal(schema["type"], &schemaType); err != nil || schemaType != "object" {
		return Tool{}, fmt.Errorf("%w: tool %q schema type must be object", ErrInvalidInput, name)
	}
	tool := Tool{
		name: name, description: description, parameters: append(json.RawMessage(nil), parameters...),
		execute: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var input T
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&input); err != nil {
				return "", fmt.Errorf("ai: decode arguments for %s: %w", name, err)
			}
			var extra any
			if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
				if err == nil {
					err = errors.New("trailing JSON value")
				}
				return "", fmt.Errorf("ai: decode arguments for %s: %w", name, err)
			}
			if err := validate(input); err != nil {
				return "", fmt.Errorf("ai: validate arguments for %s: %w", name, err)
			}
			return execute(ctx, input)
		},
	}
	for _, option := range options {
		if option == nil {
			return Tool{}, fmt.Errorf("%w: tool options cannot be nil", ErrInvalidInput)
		}
		if err := option(&tool); err != nil {
			return Tool{}, err
		}
	}
	return tool, nil
}

// Name is the stable name sent to the model.
func (t Tool) Name() string { return t.name }

// With returns a copy of the tool with options applied, for a caller that
// decides at run time what a tool it did not build must do: an application
// whose users choose which of an agent's actions wait for their approval.
func (t Tool) With(options ...ToolOption) (Tool, error) {
	if t.execute == nil {
		return Tool{}, fmt.Errorf("%w: tool is not initialised", ErrInvalidInput)
	}
	for _, option := range options {
		if option == nil {
			continue
		}
		if err := option(&t); err != nil {
			return Tool{}, err
		}
	}
	return t, nil
}

// Description explains the tool's safe intended use to the model.
func (t Tool) Description() string { return t.description }

// Parameters returns a copy of the tool's JSON Schema object.
func (t Tool) Parameters() json.RawMessage { return append(json.RawMessage(nil), t.parameters...) }

func (t Tool) invoke(ctx context.Context, arguments json.RawMessage) (string, error) {
	if t.execute == nil {
		return "", fmt.Errorf("%w: tool is not initialized", ErrInvalidInput)
	}
	return t.execute(ctx, arguments)
}

// Request is a provider-neutral text-generation request.
type Request struct {
	Provider     string
	Model        string
	Instructions string
	Messages     []Message
	Tools        []Tool
	MaxTokens    int
	Temperature  *float64
	// Output asks for the final answer as JSON matching a schema, which
	// DecodeOutput reads back. Nil leaves the answer free text.
	Output *OutputSchema
	// OnToolResult, when set, is called after each tool the model invoked
	// has run, with the call and the text it returned, in the order the
	// tools ran — so an application can show what an agent is doing while
	// it works rather than after the whole run. It is not sent to the
	// provider, and a tool that failed ends the run before it is called.
	OnToolResult func(ctx context.Context, call ToolCall, result string)
}

// OutputSchema names the JSON a structured answer must match. Schema is a
// JSON Schema object; providers that enforce it strictly need every
// property listed in "required" and "additionalProperties": false.
type OutputSchema struct {
	Name   string
	Schema json.RawMessage
}

// DecodeOutput reads a structured answer into T. It tolerates the Markdown
// code fence some models wrap JSON in even when asked not to.
func DecodeOutput[T any](response Response) (T, error) {
	var out T
	content := strings.TrimSpace(response.Content)
	if strings.HasPrefix(content, "```") {
		content = strings.TrimPrefix(strings.TrimPrefix(content, "```json"), "```")
		content = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(content), "```"))
	}
	if err := json.Unmarshal([]byte(content), &out); err != nil {
		return out, fmt.Errorf("ai: decode structured output: %w", err)
	}
	return out, nil
}

// Usage reports provider-supplied token counts. Providers that do not return
// usage in a stream leave these fields zero; applications may estimate them.
type Usage struct {
	InputTokens  int
	OutputTokens int
}

// Response is the provider's final assistant turn.
type Response struct {
	ID               string
	Model            string
	Content          string
	ToolCalls        []ToolCall
	PendingApprovals []ToolCall
	Transcript       []Message
	Usage            Usage
	StopReason       string
	// Parts is the reply as a client shows it: a text part holding Content
	// parsed as safetext under the context's parts.Policy, when the model
	// wrote any and the request asked for no structured Output, then every
	// part a tool appended with parts.Append, in the order they were
	// appended. The model writes none of them: a part exists only because a
	// tool the application wrote built it. A run that stops on an error
	// still returns what its tools appended.
	Parts parts.List
}

// Decode parses structured JSON returned in Content. It is DecodeOutput as a
// method, so both read a fenced answer the same way.
func (r Response) Decode[T any]() (T, error) {
	return DecodeOutput[T](r)
}

// Provider translates requests to one model service.
type Provider interface {
	Generate(context.Context, Request) (Response, error)
	Stream(context.Context, Request, func(string) error) (Response, error)
}
