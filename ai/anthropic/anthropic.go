// Package anthropic provides a Lemmego AI adapter for Anthropic models. Genkit
// and the Anthropic SDK stay behind this package boundary.
package anthropic

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	sdk "github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/firebase/genkit/go/genkit"
	genkitanthropic "github.com/firebase/genkit/go/plugins/anthropic"

	"lemmego.org/ai"
	"lemmego.org/ai/internal/genkitadapter"
	"lemmego.org/ai/internal/providerconfig"
)

const defaultBaseURL = "https://api.anthropic.com"

// defaultMaxTokens is sent when a request sets no MaxTokens, because the
// Anthropic API requires a value. It is what every Claude model can answer,
// and enough for a structured answer of a few pages, which 1024 was not.
const defaultMaxTokens = 4096

// Config configures one Anthropic API endpoint.
type Config struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

// Provider adapts the Genkit Anthropic plugin to the Lemmego AI API.
type Provider struct{ engine *genkit.Genkit }

func New(config Config) (*Provider, error) {
	key := strings.TrimSpace(config.APIKey)
	if key == "" {
		return nil, errors.New("ai/anthropic: API key is required")
	}
	base, ok := providerconfig.ValidateHTTPS(config.BaseURL, defaultBaseURL)
	if !ok {
		return nil, errors.New("ai/anthropic: base URL must use HTTPS except for localhost and cannot include credentials, query, or fragment")
	}
	if config.HTTPClient == nil {
		config.HTTPClient = &http.Client{Timeout: 2 * time.Minute}
	}
	engine := genkit.Init(context.Background(), genkit.WithPlugins(&genkitanthropic.Anthropic{
		APIKey: key, BaseURL: base, Opts: []option.RequestOption{option.WithHTTPClient(config.HTTPClient)},
	}))
	return &Provider{engine: engine}, nil
}

func (p *Provider) Capabilities() []ai.Capability {
	return []ai.Capability{ai.CapabilityText, ai.CapabilityTextStreaming, ai.CapabilityToolCalling, ai.CapabilityStructuredOutput, ai.CapabilityImageInput}
}

func (p *Provider) Generate(ctx context.Context, request ai.Request) (ai.Response, error) {
	return p.generate(ctx, request, nil)
}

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
	maxTokens := request.MaxTokens
	if maxTokens <= 0 {
		maxTokens = defaultMaxTokens
	}
	params := &sdk.MessageNewParams{MaxTokens: int64(maxTokens)}
	if request.Temperature != nil {
		params.Temperature = sdk.Float(*request.Temperature)
	}
	model := genkitanthropic.ModelRef(request.Model, params)
	response, err := genkitadapter.Generate(ctx, p.engine, request, model, onText)
	if err != nil {
		return ai.Response{}, fmt.Errorf("ai/anthropic: generation failed: %w", err)
	}
	return response, nil
}
