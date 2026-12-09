// Package deepseek provides a Lemmego AI adapter for DeepSeek models.
// Genkit types stay behind this package boundary.
package deepseek

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/firebase/genkit/go/genkit"
	genkitdeepseek "github.com/firebase/genkit/go/plugins/compat_oai/deepseek"
	"github.com/openai/openai-go/option"

	"lemmego.org/ai"
	"lemmego.org/ai/internal/genkitadapter"
	"lemmego.org/ai/internal/providerconfig"
)

const defaultBaseURL = "https://api.deepseek.com"

// ThinkingMode controls whether DeepSeek uses its reasoning mode. The empty
// value leaves the provider default unchanged.
type ThinkingMode string

const (
	ThinkingEnabled  ThinkingMode = "enabled"
	ThinkingDisabled ThinkingMode = "disabled"
)

// ReasoningEffort controls how much reasoning a DeepSeek model performs. The
// empty value leaves the provider default unchanged.
type ReasoningEffort string

const (
	ReasoningEffortLow  ReasoningEffort = "low"
	ReasoningEffortHigh ReasoningEffort = "high"
	ReasoningEffortMax  ReasoningEffort = "max"
)

// Config configures one DeepSeek endpoint and its provider-specific reasoning
// defaults. APIKey is required; it is never read implicitly from the process
// environment.
type Config struct {
	APIKey          string
	BaseURL         string
	HTTPClient      *http.Client
	Thinking        ThinkingMode
	ReasoningEffort ReasoningEffort
}

// Provider adapts Genkit's DeepSeek plugin to the Lemmego AI API.
type Provider struct {
	engine          *genkit.Genkit
	thinking        ThinkingMode
	reasoningEffort ReasoningEffort
}

// New validates provider configuration before it can make requests.
func New(config Config) (*Provider, error) {
	apiKey := strings.TrimSpace(config.APIKey)
	if apiKey == "" {
		return nil, errors.New("ai/deepseek: API key is required")
	}
	base, ok := providerconfig.ValidateHTTPS(config.BaseURL, defaultBaseURL)
	if !ok {
		return nil, errors.New("ai/deepseek: base URL must use HTTPS except for localhost and cannot include credentials, query, or fragment")
	}
	if !validThinkingMode(config.Thinking) {
		return nil, fmt.Errorf("%w: unsupported thinking mode %q", ai.ErrInvalidInput, config.Thinking)
	}
	if !validReasoningEffort(config.ReasoningEffort) {
		return nil, fmt.Errorf("%w: unsupported reasoning effort %q", ai.ErrInvalidInput, config.ReasoningEffort)
	}
	if config.HTTPClient == nil {
		config.HTTPClient = &http.Client{Timeout: 2 * time.Minute}
	}
	plugin := &genkitdeepseek.DeepSeek{
		APIKey: apiKey,
		Opts: []option.RequestOption{
			option.WithHTTPClient(config.HTTPClient),
			option.WithBaseURL(base),
		},
	}
	engine := genkit.Init(context.Background(), genkit.WithPlugins(plugin))
	return &Provider{engine: engine, thinking: config.Thinking, reasoningEffort: config.ReasoningEffort}, nil
}

// Capabilities reports the operations implemented by this adapter. DeepSeek
// supports JSON mode, but its API does not enforce arbitrary JSON Schemas.
func (p *Provider) Capabilities() []ai.Capability {
	return []ai.Capability{
		ai.CapabilityText,
		ai.CapabilityTextStreaming,
		ai.CapabilityToolCalling,
		ai.CapabilityStructuredOutput,
	}
}

// Generate returns a completion without executing returned tool calls.
func (p *Provider) Generate(ctx context.Context, request ai.Request) (ai.Response, error) {
	return p.generate(ctx, request, nil)
}

// Stream sends text deltas through onText and returns the completed response.
func (p *Provider) Stream(ctx context.Context, request ai.Request, onText func(string) error) (ai.Response, error) {
	if onText == nil {
		return ai.Response{}, fmt.Errorf("%w: stream callback is required", ai.ErrInvalidInput)
	}
	return p.generate(ctx, request, onText)
}

func (p *Provider) generate(ctx context.Context, request ai.Request, onText func(string) error) (ai.Response, error) {
	if p == nil || p.engine == nil {
		return ai.Response{}, ai.ErrNoProvider
	}
	if ctx == nil || strings.TrimSpace(request.Model) == "" {
		return ai.Response{}, fmt.Errorf("%w: context and model are required", ai.ErrInvalidInput)
	}
	modelConfig := &genkitdeepseek.ChatConfig{
		MaxOutputTokens: request.MaxTokens,
		Temperature:     request.Temperature,
		ReasoningEffort: genkitdeepseek.ReasoningEffort(p.reasoningEffort),
	}
	if p.thinking != "" {
		modelConfig.Thinking = &genkitdeepseek.ThinkingConfig{Type: genkitdeepseek.ThinkingType(p.thinking)}
	}
	model := genkitdeepseek.ModelRef(request.Model, modelConfig)
	response, err := genkitadapter.Generate(ctx, p.engine, request, model, onText)
	if err != nil {
		return ai.Response{}, fmt.Errorf("ai/deepseek: generation failed: %w", err)
	}
	return response, nil
}

func validThinkingMode(mode ThinkingMode) bool {
	return mode == "" || mode == ThinkingEnabled || mode == ThinkingDisabled
}

func validReasoningEffort(effort ReasoningEffort) bool {
	return effort == "" || effort == ReasoningEffortLow || effort == ReasoningEffortHigh || effort == ReasoningEffortMax
}
