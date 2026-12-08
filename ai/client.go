package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	DefaultMaxSteps    = 10
	MaxToolSteps       = 25
	MaxToolArguments   = 1 << 20
	MaxResponseContent = 8 << 20
)

// Client selects providers and runs bounded tool loops.
type Client struct {
	providers       map[string]Provider
	defaultProvider string
	maxToolSteps    int
}

// Option adjusts a Client while it is being built.
type Option func(*Client) error

// WithMaxToolSteps replaces MaxToolSteps as the ceiling Run and Stream accept.
//
// The ceiling exists so a step count read from a request or a database row
// cannot turn one prompt into an unbounded number of provider calls. An
// application that stores a larger per-agent limit raises the ceiling here,
// once, instead of clamping at every call site.
func WithMaxToolSteps(limit int) Option {
	return func(c *Client) error {
		if limit < 1 {
			return fmt.Errorf("%w: max tool steps ceiling must be at least 1", ErrInvalidInput)
		}
		c.maxToolSteps = limit
		return nil
	}
}

// NewClient validates the provider registry. There is no implicit network
// provider: applications choose and configure each endpoint explicitly.
func NewClient(defaultProvider string, providers map[string]Provider, options ...Option) (*Client, error) {
	if strings.TrimSpace(defaultProvider) == "" || len(providers) == 0 {
		return nil, ErrNoProvider
	}
	copyOfProviders := make(map[string]Provider, len(providers))
	for name, provider := range providers {
		if strings.TrimSpace(name) == "" || provider == nil {
			return nil, fmt.Errorf("%w: provider names and values must be non-empty", ErrInvalidInput)
		}
		copyOfProviders[name] = provider
	}
	if copyOfProviders[defaultProvider] == nil {
		return nil, fmt.Errorf("%w: default provider %q is not registered", ErrInvalidInput, defaultProvider)
	}
	client := &Client{providers: copyOfProviders, defaultProvider: defaultProvider, maxToolSteps: MaxToolSteps}
	for _, option := range options {
		if option == nil {
			continue
		}
		if err := option(client); err != nil {
			return nil, err
		}
	}
	return client, nil
}

// MaxToolSteps reports the largest step count Run and Stream accept.
func (c *Client) MaxToolSteps() int {
	if c == nil || c.maxToolSteps < 1 {
		return MaxToolSteps
	}
	return c.maxToolSteps
}

// Generate makes one provider request. Tool calls are returned to the caller
// and are never executed implicitly.
func (c *Client) Generate(ctx context.Context, request Request) (Response, error) {
	if ctx == nil {
		return Response{}, fmt.Errorf("%w: context is required", ErrInvalidInput)
	}
	provider, request, err := c.prepare(request)
	if err != nil {
		return Response{}, err
	}
	if err := validateRequest(request); err != nil {
		return Response{}, err
	}
	return provider.Generate(ctx, request)
}

// Run lets the model use only the tools explicitly attached to the request.
// Tool arguments are bounded and checked as JSON before dispatch.
func (c *Client) Run(ctx context.Context, request Request, maxSteps int) (Response, error) {
	return c.run(ctx, request, maxSteps, nil)
}

// Stream runs the same bounded tool loop as Run and sends text deltas to onText.
func (c *Client) Stream(ctx context.Context, request Request, maxSteps int, onText func(string) error) (Response, error) {
	if ctx == nil {
		return Response{}, fmt.Errorf("%w: context is required", ErrInvalidInput)
	}
	if onText == nil {
		return Response{}, fmt.Errorf("%w: stream callback is required", ErrInvalidInput)
	}
	return c.run(ctx, request, maxSteps, onText)
}

func (c *Client) run(ctx context.Context, request Request, maxSteps int, onText func(string) error) (Response, error) {
	if ctx == nil {
		return Response{}, fmt.Errorf("%w: context is required", ErrInvalidInput)
	}
	provider, request, err := c.prepare(request)
	if err != nil {
		return Response{}, err
	}
	steps, err := validateRun(maxSteps, c.MaxToolSteps())
	if err != nil {
		return Response{}, err
	}
	tools, err := indexTools(request.Tools)
	if err != nil {
		return Response{}, err
	}
	var totalUsage Usage
	for step := 0; step < steps; step++ {
		if err := validateRequest(request); err != nil {
			return Response{}, err
		}
		response, err := callProvider(ctx, provider, request, onText)
		if err != nil {
			return Response{}, err
		}
		totalUsage.InputTokens += response.Usage.InputTokens
		totalUsage.OutputTokens += response.Usage.OutputTokens
		if len(response.ToolCalls) == 0 {
			response.Usage = totalUsage
			return response, nil
		}
		if step+1 == steps {
			return Response{}, ErrMaxSteps
		}
		request.Messages = append(request.Messages, Message{
			Role: RoleAssistant, Content: response.Content, ToolCalls: response.ToolCalls,
		})
		for _, call := range response.ToolCalls {
			result, err := invokeTool(ctx, tools, call)
			if err != nil {
				return Response{}, err
			}
			request.Messages = append(request.Messages, Message{Role: RoleTool, Content: result, ToolCallID: call.ID})
		}
	}
	return Response{}, ErrMaxSteps
}

func (c *Client) prepare(request Request) (Provider, Request, error) {
	if c == nil {
		return nil, Request{}, ErrNoProvider
	}
	name := request.Provider
	if name == "" {
		name = c.defaultProvider
	}
	provider := c.providers[name]
	if provider == nil {
		return nil, Request{}, fmt.Errorf("%w: %q is not registered", ErrNoProvider, name)
	}
	request.Provider = name
	return provider, request, nil
}

func validateRun(maxSteps, ceiling int) (int, error) {
	if maxSteps == 0 {
		maxSteps = min(DefaultMaxSteps, ceiling)
	}
	if maxSteps < 1 || maxSteps > ceiling {
		return 0, fmt.Errorf("%w: max tool steps must be between 1 and %d", ErrInvalidInput, ceiling)
	}
	return maxSteps, nil
}

func validateRequest(request Request) error {
	if strings.TrimSpace(request.Model) == "" {
		return fmt.Errorf("%w: model is required", ErrInvalidInput)
	}
	if request.MaxTokens < 0 {
		return fmt.Errorf("%w: max tokens cannot be negative", ErrInvalidInput)
	}
	if request.Temperature != nil && (*request.Temperature < 0 || *request.Temperature > 2) {
		return fmt.Errorf("%w: temperature must be between 0 and 2", ErrInvalidInput)
	}
	for _, message := range request.Messages {
		switch message.Role {
		case RoleUser, RoleAssistant, RoleTool:
		default:
			return fmt.Errorf("%w: unsupported message role %q", ErrInvalidInput, message.Role)
		}
		if message.Role == RoleTool && message.ToolCallID == "" {
			return fmt.Errorf("%w: tool result is missing its call id", ErrInvalidInput)
		}
	}
	return nil
}

func indexTools(declared []Tool) (map[string]Tool, error) {
	tools := make(map[string]Tool, len(declared))
	for _, tool := range declared {
		if !validToolName(tool.Name()) || len(tool.Parameters()) == 0 {
			return nil, fmt.Errorf("%w: each tool needs a name, JSON schema, and typed executor", ErrInvalidInput)
		}
		if _, exists := tools[tool.Name()]; exists {
			return nil, fmt.Errorf("%w: duplicate tool %q", ErrInvalidInput, tool.Name())
		}
		tools[tool.Name()] = tool
	}
	return tools, nil
}

func validToolName(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for _, char := range name {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '_' || char == '-') {
			return false
		}
	}
	return true
}

func invokeTool(ctx context.Context, tools map[string]Tool, call ToolCall) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	tool, ok := tools[call.Name]
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownTool, call.Name)
	}
	if len(call.Arguments) == 0 || len(call.Arguments) > MaxToolArguments || !json.Valid(call.Arguments) {
		return "", fmt.Errorf("%w: tool %q arguments are missing, too large, or invalid JSON", ErrInvalidInput, call.Name)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(call.Arguments, &object); err != nil || object == nil {
		return "", fmt.Errorf("%w: tool %q arguments must be a JSON object", ErrInvalidInput, call.Name)
	}
	if call.ID == "" {
		return "", fmt.Errorf("%w: tool %q call id is required", ErrInvalidInput, call.Name)
	}
	return tool.invoke(ctx, call.Arguments)
}

func callProvider(ctx context.Context, provider Provider, request Request, onText func(string) error) (Response, error) {
	if onText == nil {
		return provider.Generate(ctx, request)
	}
	return provider.Stream(ctx, request, onText)
}
