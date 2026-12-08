// Package openai implements the OpenAI Chat Completions protocol. It also
// supports compatible services such as DeepSeek when configured with their
// documented base URL.
package openai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"lemmego.org/ai"
)

const (
	defaultBaseURL = "https://api.openai.com/v1"
	maxErrorBody   = 8 << 10
	maxStreamLine  = 1 << 20
)

// Config configures one OpenAI-compatible endpoint.
type Config struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

// Provider calls an OpenAI-compatible Chat Completions endpoint.
type Provider struct {
	apiKey   string
	endpoint string
	client   *http.Client
}

// New validates a provider configuration before it can make requests.
func New(config Config) (*Provider, error) {
	apiKey := strings.TrimSpace(config.APIKey)
	if apiKey == "" {
		return nil, errors.New("ai/openai: API key is required")
	}
	base := strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
	if base == "" {
		base = defaultBaseURL
	}
	parsed, err := url.Parse(base)
	if err != nil || parsed.Host == "" || !allowedScheme(parsed) || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("ai/openai: base URL must be an HTTP(S) origin or API path without credentials, query, or fragment")
	}
	if parsed.Scheme != "https" && !localHost(parsed.Hostname()) {
		return nil, errors.New("ai/openai: HTTPS is required except for localhost endpoints")
	}
	if config.HTTPClient == nil {
		config.HTTPClient = &http.Client{Timeout: 2 * time.Minute}
	}
	return &Provider{
		apiKey: apiKey, endpoint: base + "/chat/completions", client: config.HTTPClient,
	}, nil
}

// Generate returns one completion without executing any returned tool calls.
func (p *Provider) Generate(ctx context.Context, request ai.Request) (ai.Response, error) {
	response, err := p.send(ctx, request, false, nil)
	if err != nil {
		return ai.Response{}, err
	}
	defer response.Body.Close()
	return decodeResponse(response.Body)
}

// Stream streams text deltas and returns the final response, including any
// accumulated tool calls and usage supplied by the endpoint.
func (p *Provider) Stream(ctx context.Context, request ai.Request, onText func(string) error) (ai.Response, error) {
	response, err := p.send(ctx, request, true, nil)
	if err != nil {
		return ai.Response{}, err
	}
	defer response.Body.Close()
	return decodeStream(response.Body, onText)
}

func (p *Provider) send(ctx context.Context, request ai.Request, stream bool, body io.Reader) (*http.Response, error) {
	if ctx == nil {
		return nil, errors.New("ai/openai: context is required")
	}
	if strings.TrimSpace(request.Model) == "" {
		return nil, errors.New("ai/openai: model is required")
	}
	payload, err := encodeRequest(request, stream)
	if err != nil {
		return nil, err
	}
	if body == nil {
		body = bytes.NewReader(payload)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("ai/openai: create request: %w", err)
	}
	httpRequest.Header.Set("Authorization", "Bearer "+p.apiKey)
	httpRequest.Header.Set("Content-Type", "application/json")
	httpRequest.Header.Set("Accept", "application/json")
	if stream {
		httpRequest.Header.Set("Accept", "text/event-stream")
	}
	response, err := p.client.Do(httpRequest)
	if err != nil {
		return nil, fmt.Errorf("ai/openai: request failed: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		defer response.Body.Close()
		message, _ := io.ReadAll(io.LimitReader(response.Body, maxErrorBody))
		return nil, fmt.Errorf("ai/openai: endpoint returned %s: %s", response.Status, strings.TrimSpace(string(message)))
	}
	return response, nil
}

func encodeRequest(request ai.Request, stream bool) ([]byte, error) {
	messages := make([]wireMessage, 0, len(request.Messages)+1)
	if request.Instructions != "" {
		messages = append(messages, wireMessage{Role: "system", Content: request.Instructions})
	}
	for _, message := range request.Messages {
		if message.Role != ai.RoleUser && message.Role != ai.RoleAssistant && message.Role != ai.RoleTool {
			return nil, fmt.Errorf("ai/openai: unsupported message role %q", message.Role)
		}
		messages = append(messages, wireMessage{
			Role: string(message.Role), Content: message.Content,
			ToolCalls: wireToolCalls(message.ToolCalls), ToolCallID: message.ToolCallID,
		})
	}
	payload := wireRequest{Model: request.Model, Messages: messages, Stream: stream}
	if request.MaxTokens > 0 {
		payload.MaxTokens = request.MaxTokens
	}
	if request.Temperature != nil {
		payload.Temperature = request.Temperature
	}
	if request.Output != nil {
		payload.ResponseFormat = &wireResponseFormat{Type: "json_schema", JSONSchema: wireJSONSchema{Name: request.Output.Name, Schema: request.Output.Schema, Strict: true}}
	}
	if len(request.Tools) > 0 {
		payload.ToolChoice = "auto"
		for _, tool := range request.Tools {
			payload.Tools = append(payload.Tools, wireTool{Type: "function", Function: wireFunction{
				Name: tool.Name(), Description: tool.Description(), Parameters: tool.Parameters(),
			}})
		}
	}
	return json.Marshal(payload)
}

func decodeResponse(body io.Reader) (ai.Response, error) {
	var wire wireResponse
	if err := json.NewDecoder(io.LimitReader(body, 16<<20)).Decode(&wire); err != nil {
		return ai.Response{}, fmt.Errorf("ai/openai: decode response: %w", err)
	}
	if len(wire.Choices) == 0 {
		return ai.Response{}, errors.New("ai/openai: response contained no choices")
	}
	choice := wire.Choices[0]
	return ai.Response{
		ID: wire.ID, Model: wire.Model, Content: choice.Message.Content,
		ToolCalls:  decodeToolCalls(choice.Message.ToolCalls),
		Usage:      ai.Usage{InputTokens: wire.Usage.PromptTokens, OutputTokens: wire.Usage.CompletionTokens},
		StopReason: choice.FinishReason,
	}, nil
}

func decodeStream(body io.Reader, onText func(string) error) (ai.Response, error) {
	response := ai.Response{}
	toolCalls := map[int]*ai.ToolCall{}
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), maxStreamLine)
	finished := false
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			finished = true
			break
		}
		var chunk wireChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return ai.Response{}, fmt.Errorf("ai/openai: decode stream event: %w", err)
		}
		response.ID, response.Model = firstNonempty(response.ID, chunk.ID), firstNonempty(response.Model, chunk.Model)
		if chunk.Usage != nil {
			response.Usage = ai.Usage{InputTokens: chunk.Usage.PromptTokens, OutputTokens: chunk.Usage.CompletionTokens}
		}
		for _, choice := range chunk.Choices {
			if choice.FinishReason != "" {
				response.StopReason = choice.FinishReason
			}
			if choice.Delta.Content != "" {
				if len(response.Content)+len(choice.Delta.Content) > ai.MaxResponseContent {
					return ai.Response{}, errors.New("ai/openai: streamed content exceeds the response limit")
				}
				response.Content += choice.Delta.Content
				if onText != nil {
					if err := onText(choice.Delta.Content); err != nil {
						return ai.Response{}, err
					}
				}
			}
			for _, delta := range choice.Delta.ToolCalls {
				call := toolCalls[delta.Index]
				if call == nil {
					call = &ai.ToolCall{}
					toolCalls[delta.Index] = call
				}
				if len(call.Arguments)+len(delta.Function.Arguments) > ai.MaxToolArguments {
					return ai.Response{}, errors.New("ai/openai: streamed tool arguments exceed the limit")
				}
				call.ID = firstNonempty(call.ID, delta.ID)
				call.Name += delta.Function.Name
				call.Arguments = append(call.Arguments, delta.Function.Arguments...)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return ai.Response{}, fmt.Errorf("ai/openai: read stream: %w", err)
	}
	if !finished {
		return ai.Response{}, io.ErrUnexpectedEOF
	}
	indices := make([]int, 0, len(toolCalls))
	for index := range toolCalls {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	for _, index := range indices {
		response.ToolCalls = append(response.ToolCalls, *toolCalls[index])
	}
	return response, nil
}

func decodeToolCalls(calls []wireToolCall) []ai.ToolCall {
	result := make([]ai.ToolCall, 0, len(calls))
	for _, call := range calls {
		result = append(result, ai.ToolCall{ID: call.ID, Name: call.Function.Name, Arguments: json.RawMessage(call.Function.Arguments)})
	}
	return result
}

func wireToolCalls(calls []ai.ToolCall) []wireToolCall {
	result := make([]wireToolCall, 0, len(calls))
	for _, call := range calls {
		result = append(result, wireToolCall{ID: call.ID, Type: "function", Function: wireCallFunction{
			Name: call.Name, Arguments: string(call.Arguments),
		}})
	}
	return result
}

func allowedScheme(parsed *url.URL) bool { return parsed.Scheme == "https" || parsed.Scheme == "http" }

func localHost(host string) bool { return host == "localhost" || host == "127.0.0.1" || host == "::1" }

func firstNonempty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

type wireRequest struct {
	Model       string        `json:"model"`
	Messages    []wireMessage `json:"messages"`
	Tools       []wireTool    `json:"tools,omitempty"`
	ToolChoice  string        `json:"tool_choice,omitempty"`
	MaxTokens   int           `json:"max_tokens,omitempty"`
	Temperature *float64      `json:"temperature,omitempty"`
	Stream      bool          `json:"stream"`
	// ResponseFormat carries Request.Output.
	ResponseFormat *wireResponseFormat `json:"response_format,omitempty"`
}

type wireResponseFormat struct {
	Type       string         `json:"type"`
	JSONSchema wireJSONSchema `json:"json_schema"`
}

type wireJSONSchema struct {
	Name   string          `json:"name"`
	Schema json.RawMessage `json:"schema"`
	Strict bool            `json:"strict"`
}

type wireMessage struct {
	Role       string         `json:"role"`
	Content    string         `json:"content,omitempty"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

type wireTool struct {
	Type     string       `json:"type"`
	Function wireFunction `json:"function"`
}

type wireFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
}

type wireToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function wireCallFunction `json:"function"`
}

type wireCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type wireResponse struct {
	ID      string       `json:"id"`
	Model   string       `json:"model"`
	Choices []wireChoice `json:"choices"`
	Usage   wireUsage    `json:"usage"`
}

type wireChoice struct {
	Message      wireMessage `json:"message"`
	Delta        wireDelta   `json:"delta"`
	FinishReason string      `json:"finish_reason"`
}

type wireDelta struct {
	Content   string          `json:"content"`
	ToolCalls []wireToolDelta `json:"tool_calls"`
}

type wireToolDelta struct {
	Index    int              `json:"index"`
	ID       string           `json:"id"`
	Function wireFunctionPart `json:"function"`
}

type wireFunctionPart struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type wireChunk struct {
	ID      string       `json:"id"`
	Model   string       `json:"model"`
	Choices []wireChoice `json:"choices"`
	Usage   *wireUsage   `json:"usage"`
}

type wireUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}
