package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"lemmego.org/ai/parts"
)

const (
	DefaultMaxSteps    = 10
	MaxToolSteps       = 25
	MaxToolArguments   = 1 << 20
	MaxResponseContent = 8 << 20
)

// Client selects providers and runs bounded tool loops.
type Client struct {
	providers        map[string]Provider
	capabilities     map[string]map[Capability]struct{}
	providerFeatures map[string][]Capability
	fallbacks        map[string][]string
	middleware       []ProviderMiddleware
	defaultProvider  string
	maxToolSteps     int
}

// Option adjusts a Client while it is being built.
type Option func(*Client) error

// ProviderCall performs one provider request. Middleware can observe or wrap
// generation and streaming calls without depending on a vendor SDK.
type ProviderCall func(context.Context, Request, func(string) error) (Response, error)

// ProviderMiddleware wraps one provider call. It runs separately for each
// failover attempt, so instrumentation can record which provider succeeded.
type ProviderMiddleware func(ProviderCall) ProviderCall

// WithFallbacks configures an ordered fallback chain for primary. Failover is
// attempted only when a provider returns an error. Streaming calls fail over
// only before their first text delta to avoid duplicating partial output.
func WithFallbacks(primary string, fallbacks ...string) Option {
	return func(c *Client) error {
		if strings.TrimSpace(primary) == "" || len(fallbacks) == 0 {
			return fmt.Errorf("%w: fallback primary and at least one fallback are required", ErrInvalidInput)
		}
		seen := map[string]struct{}{primary: {}}
		for _, name := range fallbacks {
			if strings.TrimSpace(name) == "" {
				return fmt.Errorf("%w: fallback provider names cannot be empty", ErrInvalidInput)
			}
			if _, exists := seen[name]; exists {
				return fmt.Errorf("%w: duplicate fallback provider %q", ErrInvalidInput, name)
			}
			if c.providers[name] == nil {
				return fmt.Errorf("%w: fallback provider %q is not registered", ErrInvalidInput, name)
			}
			seen[name] = struct{}{}
		}
		if c.providers[primary] == nil {
			return fmt.Errorf("%w: fallback primary %q is not registered", ErrInvalidInput, primary)
		}
		c.fallbacks[primary] = append([]string(nil), fallbacks...)
		return nil
	}
}

// WithMiddleware adds a provider-call wrapper in declaration order; the first
// middleware is the outermost wrapper.
func WithMiddleware(middleware ...ProviderMiddleware) Option {
	return func(c *Client) error {
		if len(middleware) == 0 {
			return fmt.Errorf("%w: at least one provider middleware is required", ErrInvalidInput)
		}
		for _, item := range middleware {
			if item == nil {
				return fmt.Errorf("%w: provider middleware cannot be nil", ErrInvalidInput)
			}
			c.middleware = append(c.middleware, item)
		}
		return nil
	}
}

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
	capabilitySets := make(map[string]map[Capability]struct{}, len(providers))
	providerFeatures := make(map[string][]Capability, len(providers))
	for name, provider := range providers {
		if strings.TrimSpace(name) == "" || provider == nil {
			return nil, fmt.Errorf("%w: provider names and values must be non-empty", ErrInvalidInput)
		}
		copyOfProviders[name] = provider
		set, list, err := collectCapabilities(provider)
		if err != nil {
			return nil, fmt.Errorf("ai: provider %q capabilities: %w", name, err)
		}
		capabilitySets[name] = set
		providerFeatures[name] = list
	}
	if copyOfProviders[defaultProvider] == nil {
		return nil, fmt.Errorf("%w: default provider %q is not registered", ErrInvalidInput, defaultProvider)
	}
	client := &Client{providers: copyOfProviders, capabilities: capabilitySets, providerFeatures: providerFeatures, fallbacks: make(map[string][]string), defaultProvider: defaultProvider, maxToolSteps: MaxToolSteps}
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

// Supports reports whether a named provider declared the requested capability.
func (c *Client) Supports(provider string, capability Capability) bool {
	if c == nil || capability == "" {
		return false
	}
	_, ok := c.capabilities[provider][capability]
	return ok
}

// RequireCapability returns a descriptive error when a configured provider
// does not declare the requested operation.
func (c *Client) RequireCapability(provider string, capability Capability) error {
	if c.Supports(provider, capability) {
		return nil
	}
	return fmt.Errorf("%w: %q on provider %q", ErrUnsupportedCapability, capability, provider)
}

// ProviderDescriptors returns a stable, detached view of configured providers
// and their declared capabilities.
func (c *Client) ProviderDescriptors() []ProviderDescriptor {
	if c == nil {
		return nil
	}
	names := make([]string, 0, len(c.providers))
	for name := range c.providers {
		names = append(names, name)
	}
	sort.Strings(names)
	descriptors := make([]ProviderDescriptor, 0, len(names))
	for _, name := range names {
		features := append([]Capability(nil), c.providerFeatures[name]...)
		descriptors = append(descriptors, ProviderDescriptor{Name: name, Capabilities: features})
	}
	return descriptors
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
	_, request, err := c.prepare(request)
	if err != nil {
		return Response{}, err
	}
	if err := validateRequest(request); err != nil {
		return Response{}, err
	}
	response, _, err := c.call(ctx, request, nil)
	if err != nil {
		return response, err
	}
	return withParts(ctx, request, response, nil), nil
}

// Run lets the model use only the tools explicitly attached to the request.
// Tool arguments are bounded and checked as JSON before dispatch.
func (c *Client) Run(ctx context.Context, request Request, maxSteps int) (Response, error) {
	return c.run(ctx, request, maxSteps, nil, nil)
}

// Stream runs the same bounded tool loop as Run and sends text deltas to onText.
func (c *Client) Stream(ctx context.Context, request Request, maxSteps int, onText func(string) error) (Response, error) {
	if ctx == nil {
		return Response{}, fmt.Errorf("%w: context is required", ErrInvalidInput)
	}
	if onText == nil {
		return Response{}, fmt.Errorf("%w: stream callback is required", ErrInvalidInput)
	}
	return c.run(ctx, request, maxSteps, onText, nil)
}

// run is the tool loop. collector gathers the parts the run's tools append;
// nil starts a new one, so each run's reply holds its own parts and a
// delegated agent's never reach its parent's reply.
func (c *Client) run(ctx context.Context, request Request, maxSteps int, onText func(string) error, collector *parts.Collector) (Response, error) {
	if ctx == nil {
		return Response{}, fmt.Errorf("%w: context is required", ErrInvalidInput)
	}
	if collector == nil {
		collector = parts.NewCollector(parts.PolicyFrom(ctx))
		ctx = parts.WithCollector(ctx, collector)
	}
	_, request, err := c.prepare(request)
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
	var transcript []Message
	// failed is what a run that stops on an error still reports: the tokens
	// already spent and the turns already taken, so a caller can bill them.
	failed := func(err error) (Response, error) {
		return Response{Usage: totalUsage, Transcript: cloneMessages(transcript), Parts: collector.Parts()}, err
	}
	for step := 0; step < steps; step++ {
		if err := validateRequest(request); err != nil {
			return failed(err)
		}
		response, usedProvider, err := c.call(ctx, request, onText)
		if err != nil {
			return failed(err)
		}
		request.Provider = usedProvider
		totalUsage.InputTokens += response.Usage.InputTokens
		totalUsage.OutputTokens += response.Usage.OutputTokens
		if len(response.ToolCalls) == 0 {
			response.Usage = totalUsage
			response.Transcript = cloneMessages(transcript)
			return withParts(ctx, request, response, collector), nil
		}
		assistantTurn := Message{
			Role: RoleAssistant, Content: response.Content, ToolCalls: response.ToolCalls,
		}
		request.Messages = append(request.Messages, assistantTurn)
		transcript = append(transcript, assistantTurn)
		var pending []ToolCall
		for _, call := range response.ToolCalls {
			tool := tools[call.Name]
			if tool.approval {
				pending = append(pending, call)
				continue
			}
			result, err := invokeTool(ctx, tools, call)
			if err != nil {
				return failed(err)
			}
			reportToolResult(ctx, request, call, result)
			toolResult := Message{Role: RoleTool, Content: result, ToolCallID: call.ID}
			request.Messages = append(request.Messages, toolResult)
			transcript = append(transcript, toolResult)
		}
		if len(pending) > 0 {
			response.PendingApprovals = append([]ToolCall(nil), pending...)
			response.Usage = totalUsage
			response.Transcript = cloneMessages(transcript)
			return withParts(ctx, request, response, collector), nil
		}
		if step+1 == steps {
			return failed(ErrMaxSteps)
		}
	}
	return failed(ErrMaxSteps)
}

// Resume continues a paused tool loop after every pending approval has an
// explicit decision. The map key is the provider's pending tool-call ID; true
// approves execution, false records a declined action in the transcript.
func (c *Client) Resume(ctx context.Context, request Request, maxSteps int, decisions map[string]bool) (Response, error) {
	if ctx == nil {
		return Response{}, fmt.Errorf("%w: context is required", ErrInvalidInput)
	}
	_, request, err := c.prepare(request)
	if err != nil {
		return Response{}, err
	}
	if _, err := validateRun(maxSteps, c.MaxToolSteps()); err != nil {
		return Response{}, err
	}
	tools, err := indexTools(request.Tools)
	if err != nil {
		return Response{}, err
	}
	pending, err := unresolvedApprovals(request.Messages, tools)
	if err != nil {
		return Response{}, err
	}
	if len(pending) == 0 || len(decisions) != len(pending) {
		return Response{}, fmt.Errorf("%w: provide one decision for every pending approval", ErrInvalidInput)
	}
	for id := range decisions {
		if _, ok := pending[id]; !ok {
			return Response{}, fmt.Errorf("%w: tool call %q is not pending approval", ErrInvalidInput, id)
		}
	}
	ids := make([]string, 0, len(pending))
	for id := range pending {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	// Approved tools run before the loop resumes, under the same collector,
	// so the parts they append lead the reply.
	collector := parts.NewCollector(parts.PolicyFrom(ctx))
	ctx = parts.WithCollector(ctx, collector)
	var transcript []Message
	for _, id := range ids {
		call := pending[id]
		if decisions[call.ID] {
			result, err := invokeTool(ctx, tools, call)
			if err != nil {
				return Response{}, err
			}
			reportToolResult(ctx, request, call, result)
			toolResult := Message{Role: RoleTool, Content: result, ToolCallID: call.ID}
			request.Messages = append(request.Messages, toolResult)
			transcript = append(transcript, toolResult)
		} else {
			toolResult := Message{Role: RoleTool, Content: "The user declined this action.", ToolCallID: call.ID}
			request.Messages = append(request.Messages, toolResult)
			transcript = append(transcript, toolResult)
		}
	}
	response, err := c.run(ctx, request, maxSteps, nil, collector)
	response.Transcript = append(transcript, response.Transcript...)
	return response, err
}

// withParts sets a finished response's Parts: the answer as a text part,
// unless the request asked for structured output, then what tools appended.
func withParts(ctx context.Context, request Request, response Response, collector *parts.Collector) Response {
	var appended parts.List
	policy := parts.PolicyFrom(ctx)
	if collector != nil {
		appended, policy = collector.Parts(), collector.Policy()
	}
	answer := response.Content
	if request.Output != nil {
		answer = ""
	}
	response.Parts = parts.Reply(answer, policy, appended)
	return response
}

func unresolvedApprovals(messages []Message, tools map[string]Tool) (map[string]ToolCall, error) {
	allCalls := make(map[string]ToolCall)
	resolved := make(map[string]struct{})
	for _, message := range messages {
		if message.Role == RoleAssistant {
			for _, call := range message.ToolCalls {
				if _, duplicate := allCalls[call.ID]; duplicate || call.ID == "" {
					return nil, fmt.Errorf("%w: duplicate or empty tool call id", ErrInvalidInput)
				}
				allCalls[call.ID] = call
			}
		}
		if message.Role == RoleTool {
			resolved[message.ToolCallID] = struct{}{}
		}
	}
	pending := make(map[string]ToolCall)
	for id, call := range allCalls {
		if _, done := resolved[id]; done {
			continue
		}
		tool, ok := tools[call.Name]
		if !ok || !tool.approval {
			return nil, fmt.Errorf("%w: tool call %q is not an approval-required tool", ErrInvalidInput, id)
		}
		pending[id] = call
	}
	return pending, nil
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

func (c *Client) call(ctx context.Context, request Request, onText func(string) error) (Response, string, error) {
	primary := request.Provider
	names := append([]string{primary}, c.fallbacks[primary]...)
	var lastErr error
	for _, name := range names {
		if name != primary {
			if missing := c.missingCapabilities(name, request, onText); len(missing) > 0 {
				lastErr = fmt.Errorf("%w: fallback provider %q lacks %s", ErrUnsupportedCapability, name, strings.Join(capabilityStrings(missing), ", "))
				continue
			}
		}
		provider := c.providers[name]
		attempt := request
		attempt.Provider = name
		var emitted bool
		callback := onText
		if onText != nil {
			callback = func(text string) error {
				emitted = true
				return onText(text)
			}
		}
		next := ProviderCall(func(ctx context.Context, request Request, onText func(string) error) (Response, error) {
			return callProvider(ctx, provider, request, onText)
		})
		for i := len(c.middleware) - 1; i >= 0; i-- {
			next = c.middleware[i](next)
			if next == nil {
				return Response{}, "", fmt.Errorf("%w: provider middleware returned a nil call", ErrInvalidInput)
			}
		}
		response, err := next(ctx, attempt, callback)
		if err == nil {
			return response, name, nil
		}
		lastErr = err
		if ctx.Err() != nil || emitted || len(response.ToolCalls) > 0 {
			break
		}
	}
	return Response{}, "", lastErr
}

func (c *Client) missingCapabilities(provider string, request Request, onText func(string) error) []Capability {
	if len(c.providerFeatures[provider]) == 0 {
		return nil
	}
	required := []Capability{CapabilityText}
	if onText != nil {
		required = append(required, CapabilityTextStreaming)
	}
	if len(request.Tools) > 0 {
		required = append(required, CapabilityToolCalling)
	}
	if request.Output != nil {
		required = append(required, CapabilityStructuredOutput)
	}
	for _, message := range request.Messages {
		for _, part := range message.ContentParts {
			switch part.Type {
			case ContentImage:
				required = append(required, CapabilityImageInput)
			case ContentAudio:
				required = append(required, CapabilityAudioInput)
			case ContentVideo:
				required = append(required, CapabilityVideoInput)
			}
		}
	}
	var missing []Capability
	seen := make(map[Capability]struct{}, len(required))
	for _, capability := range required {
		if _, duplicate := seen[capability]; duplicate {
			continue
		}
		seen[capability] = struct{}{}
		if !c.Supports(provider, capability) {
			missing = append(missing, capability)
		}
	}
	return missing
}

func capabilityStrings(capabilities []Capability) []string {
	values := make([]string, len(capabilities))
	for i, capability := range capabilities {
		values[i] = string(capability)
	}
	return values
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

// reportToolResult hands a finished tool call to Request.OnToolResult.
func reportToolResult(ctx context.Context, request Request, call ToolCall, result string) {
	if request.OnToolResult != nil {
		request.OnToolResult(ctx, call, result)
	}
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

// GenerateImage asks a provider that declared image generation to create or
// edit an image. It returns ErrUnsupportedCapability when the selected
// provider does not implement the capability.
func (c *Client) GenerateImage(ctx context.Context, request ImageRequest) (ImageResponse, error) {
	if ctx == nil || strings.TrimSpace(request.Prompt) == "" || strings.TrimSpace(request.Model) == "" {
		return ImageResponse{}, fmt.Errorf("%w: context, prompt, and model are required", ErrInvalidInput)
	}
	provider, err := c.capabilityProvider(request.Provider, CapabilityImageGeneration)
	if err != nil {
		return ImageResponse{}, err
	}
	generator, ok := provider.(ImageGenerator)
	if !ok {
		return ImageResponse{}, unsupportedCapability(CapabilityImageGeneration, request.Provider)
	}
	return generator.GenerateImage(ctx, request)
}

// SynthesizeSpeech converts text into audio through a provider that declares
// speech synthesis support.
func (c *Client) SynthesizeSpeech(ctx context.Context, request SpeechRequest) (SpeechResponse, error) {
	if ctx == nil || strings.TrimSpace(request.Text) == "" || strings.TrimSpace(request.Model) == "" {
		return SpeechResponse{}, fmt.Errorf("%w: context, text, and model are required", ErrInvalidInput)
	}
	provider, err := c.capabilityProvider(request.Provider, CapabilitySpeechSynthesis)
	if err != nil {
		return SpeechResponse{}, err
	}
	synthesizer, ok := provider.(SpeechSynthesizer)
	if !ok {
		return SpeechResponse{}, unsupportedCapability(CapabilitySpeechSynthesis, request.Provider)
	}
	return synthesizer.SynthesizeSpeech(ctx, request)
}

// Transcribe converts audio into text through a provider that declares
// transcription support.
func (c *Client) Transcribe(ctx context.Context, request TranscriptionRequest) (TranscriptionResponse, error) {
	if ctx == nil || strings.TrimSpace(request.Model) == "" {
		return TranscriptionResponse{}, fmt.Errorf("%w: context and model are required", ErrInvalidInput)
	}
	if err := request.Audio.Validate(); err != nil {
		return TranscriptionResponse{}, err
	}
	provider, err := c.capabilityProvider(request.Provider, CapabilityTranscription)
	if err != nil {
		return TranscriptionResponse{}, err
	}
	transcriber, ok := provider.(Transcriber)
	if !ok {
		return TranscriptionResponse{}, unsupportedCapability(CapabilityTranscription, request.Provider)
	}
	return transcriber.Transcribe(ctx, request)
}

// Embed turns text into vectors through a provider that declared embedding
// support.
func (c *Client) Embed(ctx context.Context, request EmbeddingRequest) (EmbeddingResponse, error) {
	if ctx == nil || strings.TrimSpace(request.Model) == "" || len(request.Inputs) == 0 {
		return EmbeddingResponse{}, fmt.Errorf("%w: context, model, and at least one input are required", ErrInvalidInput)
	}
	for _, input := range request.Inputs {
		if strings.TrimSpace(input) == "" {
			return EmbeddingResponse{}, fmt.Errorf("%w: embedding inputs cannot be empty", ErrInvalidInput)
		}
	}
	provider, err := c.capabilityProvider(request.Provider, CapabilityEmbeddings)
	if err != nil {
		return EmbeddingResponse{}, err
	}
	embedder, ok := provider.(Embedder)
	if !ok {
		return EmbeddingResponse{}, unsupportedCapability(CapabilityEmbeddings, request.Provider)
	}
	return embedder.Embed(ctx, request)
}

// Rerank reorders documents through a provider that declared reranking
// support.
func (c *Client) Rerank(ctx context.Context, request RerankRequest) ([]RankedDocument, Usage, error) {
	if ctx == nil || strings.TrimSpace(request.Query) == "" || strings.TrimSpace(request.Model) == "" || len(request.Documents) == 0 {
		return nil, Usage{}, fmt.Errorf("%w: context, query, model, and documents are required", ErrInvalidInput)
	}
	provider, err := c.capabilityProvider(request.Provider, CapabilityReranking)
	if err != nil {
		return nil, Usage{}, err
	}
	reranker, ok := provider.(Reranker)
	if !ok {
		return nil, Usage{}, unsupportedCapability(CapabilityReranking, request.Provider)
	}
	return reranker.Rerank(ctx, request)
}

// Classify returns typed answers through a provider that declared
// classification support.
func (c *Client) Classify(ctx context.Context, request ClassificationRequest) (ClassificationResponse, error) {
	if ctx == nil || strings.TrimSpace(request.Input) == "" || strings.TrimSpace(request.Model) == "" || len(request.Questions) == 0 {
		return ClassificationResponse{}, fmt.Errorf("%w: context, input, model, and questions are required", ErrInvalidInput)
	}
	for _, question := range request.Questions {
		if strings.TrimSpace(question.Name) == "" || strings.TrimSpace(question.Prompt) == "" {
			return ClassificationResponse{}, fmt.Errorf("%w: classification question name and prompt are required", ErrInvalidInput)
		}
	}
	provider, err := c.capabilityProvider(request.Provider, CapabilityClassification)
	if err != nil {
		return ClassificationResponse{}, err
	}
	classifier, ok := provider.(Classifier)
	if !ok {
		return ClassificationResponse{}, unsupportedCapability(CapabilityClassification, request.Provider)
	}
	return classifier.Classify(ctx, request)
}

// UploadFile sends a file to a provider-managed file store.
func (c *Client) UploadFile(ctx context.Context, providerName string, file FileUpload) (ProviderFile, error) {
	if ctx == nil || strings.TrimSpace(file.Name) == "" || strings.TrimSpace(file.MIMEType) == "" || file.Content == nil {
		return ProviderFile{}, fmt.Errorf("%w: context, file name, MIME type, and content are required", ErrInvalidInput)
	}
	provider, err := c.capabilityProvider(providerName, CapabilityProviderFiles)
	if err != nil {
		return ProviderFile{}, err
	}
	files, ok := provider.(FileProvider)
	if !ok {
		return ProviderFile{}, unsupportedCapability(CapabilityProviderFiles, providerName)
	}
	return files.UploadFile(ctx, file)
}

// GetFile retrieves a provider-managed file's metadata.
func (c *Client) GetFile(ctx context.Context, providerName, id string) (ProviderFile, error) {
	if ctx == nil || strings.TrimSpace(id) == "" {
		return ProviderFile{}, fmt.Errorf("%w: context and file id are required", ErrInvalidInput)
	}
	provider, err := c.capabilityProvider(providerName, CapabilityProviderFiles)
	if err != nil {
		return ProviderFile{}, err
	}
	files, ok := provider.(FileProvider)
	if !ok {
		return ProviderFile{}, unsupportedCapability(CapabilityProviderFiles, providerName)
	}
	return files.GetFile(ctx, id)
}

// DeleteFile removes a provider-managed file.
func (c *Client) DeleteFile(ctx context.Context, providerName, id string) error {
	if ctx == nil || strings.TrimSpace(id) == "" {
		return fmt.Errorf("%w: context and file id are required", ErrInvalidInput)
	}
	provider, err := c.capabilityProvider(providerName, CapabilityProviderFiles)
	if err != nil {
		return err
	}
	files, ok := provider.(FileProvider)
	if !ok {
		return unsupportedCapability(CapabilityProviderFiles, providerName)
	}
	return files.DeleteFile(ctx, id)
}

func (c *Client) capabilityProvider(name string, capability Capability) (Provider, error) {
	if c == nil {
		return nil, ErrNoProvider
	}
	if name == "" {
		name = c.defaultProvider
	}
	provider := c.providers[name]
	if provider == nil {
		return nil, fmt.Errorf("%w: %q is not registered", ErrNoProvider, name)
	}
	if !c.Supports(name, capability) {
		return nil, unsupportedCapability(capability, name)
	}
	return provider, nil
}

func unsupportedCapability(capability Capability, provider string) error {
	return fmt.Errorf("%w: %q on provider %q", ErrUnsupportedCapability, capability, provider)
}
