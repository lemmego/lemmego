// Package google provides a Lemmego AI adapter for Google Gemini models. Genkit
// types stay behind this package boundary.
package google

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/firebase/genkit/go/genkit"
	"github.com/firebase/genkit/go/plugins/googlegenai"
	"google.golang.org/genai"

	"lemmego.org/ai"
	"lemmego.org/ai/internal/genkitadapter"
	"lemmego.org/ai/internal/providerconfig"
)

const defaultBaseURL = "https://generativelanguage.googleapis.com"

// Config configures the Google AI API endpoint. This package uses API-key
// Gemini access; Vertex AI credentials can be added by a separate adapter.
type Config struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

// Provider adapts the Genkit Google GenAI plugin to the Lemmego AI API.
type Provider struct{ engine *genkit.Genkit }

func New(config Config) (*Provider, error) {
	key := strings.TrimSpace(config.APIKey)
	if key == "" {
		return nil, errors.New("ai/google: API key is required")
	}
	base, ok := providerconfig.ValidateHTTPS(config.BaseURL, defaultBaseURL)
	if !ok {
		return nil, errors.New("ai/google: base URL must use HTTPS except for localhost and cannot include credentials, query, or fragment")
	}
	if config.HTTPClient == nil {
		config.HTTPClient = &http.Client{Timeout: 2 * time.Minute}
	}
	engine := genkit.Init(context.Background(), genkit.WithPlugins(&googlegenai.GoogleAI{APIKey: key, BaseURL: base, HTTPClient: config.HTTPClient}))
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
	config := &genai.GenerateContentConfig{}
	if request.MaxTokens > 0 {
		config.MaxOutputTokens = int32(request.MaxTokens)
	}
	if request.Temperature != nil {
		config.Temperature = genai.Ptr(float32(*request.Temperature))
	}
	modelName := request.Model
	if !strings.Contains(modelName, "/") {
		modelName = "googleai/" + modelName
	}
	model := googlegenai.ModelRef(modelName, config)
	response, err := genkitadapter.Generate(ctx, p.engine, request, model, onText)
	if err != nil {
		return ai.Response{}, fmt.Errorf("ai/google: generation failed: %w", err)
	}
	return response, nil
}
