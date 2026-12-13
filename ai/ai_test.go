package ai_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"lemmego.org/ai"
)

type scriptedProvider struct {
	responses []ai.Response
	requests  []ai.Request
	streamErr error
}

func (p *scriptedProvider) Generate(_ context.Context, request ai.Request) (ai.Response, error) {
	p.requests = append(p.requests, request)
	response := p.responses[0]
	p.responses = p.responses[1:]
	return response, nil
}

func (p *scriptedProvider) Stream(ctx context.Context, request ai.Request, onText func(string) error) (ai.Response, error) {
	p.requests = append(p.requests, request)
	if err := onText("delta"); err != nil {
		return ai.Response{}, err
	}
	if p.streamErr != nil {
		return ai.Response{}, p.streamErr
	}
	return ai.Response{Content: "delta"}, nil
}

func TestNewToolStrictlyValidatesArgumentsBeforeExecuting(t *testing.T) {
	type lookup struct {
		Slug string `json:"slug"`
	}
	var executed bool
	tool, err := ai.NewTool("lookup", "Find a record", json.RawMessage(`{"type":"object","properties":{"slug":{"type":"string"}}}`),
		func(input lookup) error {
			if input.Slug == "" {
				return errors.New("slug required")
			}
			return nil
		},
		func(_ context.Context, input lookup) (string, error) {
			executed = true
			return "found " + input.Slug, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if tool.Name() != "lookup" || tool.Description() != "Find a record" {
		t.Fatalf("tool metadata = %q, %q", tool.Name(), tool.Description())
	}
	params := tool.Parameters()
	params[0] = ' '
	if string(tool.Parameters()) != `{"type":"object","properties":{"slug":{"type":"string"}}}` {
		t.Fatal("Parameters exposed the tool's internal schema buffer")
	}

	for _, raw := range []string{`{"slug":"x","extra":true}`, `{"slug":"x"} {}`, `{"slug":""}`} {
		if _, err := invokeForTest(tool, raw); err == nil {
			t.Errorf("invoke(%s) succeeded, want rejected arguments", raw)
		}
	}
	if executed {
		t.Fatal("executor ran despite invalid tool arguments")
	}
	got, err := invokeForTest(tool, `{"slug":"north"}`)
	if err != nil || got != "found north" || !executed {
		t.Fatalf("invoke = %q, %v, executed=%v", got, err, executed)
	}
}

func TestNewToolRejectsInvalidDefinitions(t *testing.T) {
	validate := func(struct{}) error { return nil }
	execute := func(context.Context, struct{}) (string, error) { return "ok", nil }
	for _, tc := range []struct {
		name, schema string
	}{
		{"bad name", `{"type":"object"}`},
		{"valid", `not-json`},
		{"valid", `[]`},
		{"valid", `{"type":"array"}`},
	} {
		if _, err := ai.NewTool(tc.name, "", json.RawMessage(tc.schema), validate, execute); !errors.Is(err, ai.ErrInvalidInput) {
			t.Errorf("NewTool(%q, %s) error = %v", tc.name, tc.schema, err)
		}
	}
	if _, err := ai.NewTool("ok", "", json.RawMessage(`{"type":"object"}`), nil, execute); !errors.Is(err, ai.ErrInvalidInput) {
		t.Errorf("missing validator error = %v", err)
	}
	if _, err := ai.NewTool("ok", "", json.RawMessage(`{"type":"object"}`), validate, nil); !errors.Is(err, ai.ErrInvalidInput) {
		t.Errorf("missing executor error = %v", err)
	}
}

func TestDecodeOutputAcceptsFenceAndRejectsInvalidJSON(t *testing.T) {
	type answer struct {
		Count int `json:"count"`
	}
	got, err := ai.DecodeOutput[answer](ai.Response{Content: "```json\n{\"count\":3}\n```"})
	if err != nil || got.Count != 3 {
		t.Fatalf("decoded answer = %+v, %v", got, err)
	}
	if _, err := (ai.Response{Content: "not json"}).Decode[answer](); err == nil {
		t.Fatal("invalid JSON answer was accepted")
	}
}

func TestClientRunsOnlyDeclaredToolsAndSumsUsage(t *testing.T) {
	provider := &scriptedProvider{responses: []ai.Response{
		{Content: "checking", ToolCalls: []ai.ToolCall{{ID: "call-1", Name: "lookup", Arguments: json.RawMessage(`{"slug":"north"}`)}}, Usage: ai.Usage{InputTokens: 4, OutputTokens: 2}},
		{Content: "all clear", Usage: ai.Usage{InputTokens: 3, OutputTokens: 5}},
	}}
	client, err := ai.NewClient("primary", map[string]ai.Provider{"primary": provider})
	if err != nil {
		t.Fatal(err)
	}
	tool, err := ai.NewTool("lookup", "lookup", json.RawMessage(`{"type":"object"}`), func(input struct {
		Slug string `json:"slug"`
	}) error {
		if input.Slug != "north" {
			return errors.New("unexpected slug")
		}
		return nil
	}, func(_ context.Context, input struct {
		Slug string `json:"slug"`
	}) (string, error) {
		return "record " + input.Slug, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.Run(context.Background(), ai.Request{Model: "small", Messages: []ai.Message{{Role: ai.RoleUser, Content: "check"}}, Tools: []ai.Tool{tool}}, 3)
	if err != nil {
		t.Fatal(err)
	}
	if result.Content != "all clear" || result.Usage != (ai.Usage{InputTokens: 7, OutputTokens: 7}) {
		t.Fatalf("run result = %+v", result)
	}
	if len(provider.requests) != 2 {
		t.Fatalf("provider calls = %d, want two rounds", len(provider.requests))
	}
	lastMessages := provider.requests[1].Messages
	if len(lastMessages) != 3 || lastMessages[2].Role != ai.RoleTool || lastMessages[2].ToolCallID != "call-1" || lastMessages[2].Content != "record north" {
		t.Fatalf("tool result message = %+v", lastMessages)
	}
}

func TestClientRejectsInvalidRegistriesRequestsAndToolCalls(t *testing.T) {
	provider := &scriptedProvider{}
	if _, err := ai.NewClient("", nil); !errors.Is(err, ai.ErrNoProvider) {
		t.Errorf("empty registry error = %v", err)
	}
	if _, err := ai.NewClient("missing", map[string]ai.Provider{"known": provider}); !errors.Is(err, ai.ErrInvalidInput) {
		t.Errorf("missing default error = %v", err)
	}
	if _, err := ai.NewClient("known", map[string]ai.Provider{"known": nil}); !errors.Is(err, ai.ErrInvalidInput) {
		t.Errorf("nil provider error = %v", err)
	}
	client, err := ai.NewClient("known", map[string]ai.Provider{"known": provider}, ai.WithMaxToolSteps(2))
	if err != nil || client.MaxToolSteps() != 2 {
		t.Fatalf("custom step ceiling = %v, %v", client, err)
	}
	if _, err := ai.NewClient("known", map[string]ai.Provider{"known": provider}, ai.WithMaxToolSteps(0)); !errors.Is(err, ai.ErrInvalidInput) {
		t.Errorf("invalid ceiling error = %v", err)
	}
	if _, err := client.Generate(context.Background(), ai.Request{Model: " "}); !errors.Is(err, ai.ErrInvalidInput) {
		t.Errorf("missing model error = %v", err)
	}
	for _, maxSteps := range []int{-1, 3} {
		if _, err := client.Run(context.Background(), ai.Request{Model: "small"}, maxSteps); !errors.Is(err, ai.ErrInvalidInput) {
			t.Errorf("Run(%d) error = %v", maxSteps, err)
		}
	}
	if _, err := client.Stream(context.Background(), ai.Request{Model: "small"}, 1, nil); !errors.Is(err, ai.ErrInvalidInput) {
		t.Errorf("nil stream callback error = %v", err)
	}
	if _, err := client.Generate(context.Background(), ai.Request{Provider: "unknown", Model: "small"}); !errors.Is(err, ai.ErrNoProvider) {
		t.Errorf("unknown provider error = %v", err)
	}
	if _, err := client.Run(context.Background(), ai.Request{Model: "small", Tools: []ai.Tool{{}}}, 1); !errors.Is(err, ai.ErrInvalidInput) {
		t.Errorf("uninitialized tool error = %v", err)
	}
	tool, err := ai.NewTool("ok", "", json.RawMessage(`{"type":"object"}`), func(struct{}) error { return nil }, func(context.Context, struct{}) (string, error) { return "ok", nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Run(context.Background(), ai.Request{Model: "small", Tools: []ai.Tool{tool, tool}}, 1); !errors.Is(err, ai.ErrInvalidInput) {
		t.Errorf("duplicate tool error = %v", err)
	}
	if _, err := client.Generate(context.Background(), ai.Request{Model: "small", Messages: []ai.Message{{Role: "system"}}}); !errors.Is(err, ai.ErrInvalidInput) {
		t.Errorf("unsupported role error = %v", err)
	}
	if _, err := client.Generate(context.Background(), ai.Request{Model: "small", Messages: []ai.Message{{Role: ai.RoleTool}}}); !errors.Is(err, ai.ErrInvalidInput) {
		t.Errorf("missing tool call id error = %v", err)
	}
}

func TestClientStopsAtStepLimitAndSurfacesStreamErrors(t *testing.T) {
	provider := &scriptedProvider{responses: []ai.Response{{ToolCalls: []ai.ToolCall{{ID: "call", Name: "lookup", Arguments: json.RawMessage(`{}`)}}}}}
	client, _ := ai.NewClient("p", map[string]ai.Provider{"p": provider})
	tool, _ := ai.NewTool("lookup", "", json.RawMessage(`{"type":"object"}`), func(struct{}) error { return nil }, func(context.Context, struct{}) (string, error) { return "ok", nil })
	if _, err := client.Run(context.Background(), ai.Request{Model: "m", Tools: []ai.Tool{tool}}, 1); !errors.Is(err, ai.ErrMaxSteps) {
		t.Fatalf("step limit error = %v", err)
	}

	streamErr := errors.New("consumer stopped")
	streamProvider := &scriptedProvider{streamErr: streamErr}
	streamClient, _ := ai.NewClient("p", map[string]ai.Provider{"p": streamProvider})
	_, err := streamClient.Stream(context.Background(), ai.Request{Model: "m"}, 1, func(string) error { return streamErr })
	if !errors.Is(err, streamErr) {
		t.Fatalf("stream error = %v", err)
	}
	if _, err := streamClient.Stream(context.Background(), ai.Request{Model: "m"}, 1, func(string) error { return nil }); !errors.Is(err, streamErr) {
		t.Fatalf("provider stream error = %v", err)
	}
}

func invokeForTest(tool ai.Tool, input string) (string, error) {
	// Run reaches the same unexported tool invocation path through the public API.
	callProvider := &scriptedProvider{responses: []ai.Response{{ToolCalls: []ai.ToolCall{{ID: "call", Name: tool.Name(), Arguments: json.RawMessage(input)}}}, {Content: "done"}}}
	client, _ := ai.NewClient("p", map[string]ai.Provider{"p": callProvider})
	_, err := client.Run(context.Background(), ai.Request{Model: "m", Tools: []ai.Tool{tool}}, 2)
	if err != nil {
		return "", err
	}
	return callProvider.requests[1].Messages[len(callProvider.requests[1].Messages)-1].Content, nil
}

type declaredCapabilitiesProvider struct {
	scriptedProvider
	capabilities []ai.Capability
}

func (p *declaredCapabilitiesProvider) Capabilities() []ai.Capability {
	if p.capabilities == nil {
		return []ai.Capability{ai.CapabilityText, ai.CapabilityStructuredOutput}
	}
	return p.capabilities
}

func TestClientReportsOnlyExplicitProviderCapabilities(t *testing.T) {
	provider := declaredCapabilitiesProvider{}
	client, err := ai.NewClient("primary", map[string]ai.Provider{"primary": &provider})
	if err != nil {
		t.Fatal(err)
	}
	if !client.Supports("primary", ai.CapabilityStructuredOutput) {
		t.Fatal("provider should report structured output")
	}
	if client.Supports("primary", ai.CapabilityImageGeneration) {
		t.Fatal("text provider must not imply image generation")
	}
	if client.Supports("missing", ai.CapabilityText) {
		t.Fatal("unregistered provider must not report capabilities")
	}
	descriptors := client.ProviderDescriptors()
	if len(descriptors) != 1 || descriptors[0].Name != "primary" || len(descriptors[0].Capabilities) != 2 {
		t.Fatalf("provider descriptors = %#v", descriptors)
	}
	descriptors[0].Capabilities[0] = ai.CapabilityImageGeneration
	if client.Supports("primary", ai.CapabilityImageGeneration) {
		t.Fatal("descriptor mutation changed the client's registry")
	}
}

func TestContentPartValidation(t *testing.T) {
	cases := []struct {
		name string
		part ai.ContentPart
		want bool
	}{
		{"text", ai.ContentPart{Type: ai.ContentText, Text: "describe"}, false},
		{"image url", ai.ContentPart{Type: ai.ContentImage, Media: ai.Media{MIMEType: "image/png", URL: "https://example.test/image.png"}}, false},
		{"audio bytes", ai.ContentPart{Type: ai.ContentAudio, Media: ai.Media{MIMEType: "audio/wav", Data: []byte{1}}}, false},
		{"video url", ai.ContentPart{Type: ai.ContentVideo, Media: ai.Media{MIMEType: "video/mp4", URL: "https://example.test/video.mp4"}}, false},
		{"empty text", ai.ContentPart{Type: ai.ContentText}, true},
		{"text with media", ai.ContentPart{Type: ai.ContentText, Text: "text", Media: ai.Media{MIMEType: "image/png", URL: "https://example.test/x"}}, true},
		{"missing media source", ai.ContentPart{Type: ai.ContentImage, Media: ai.Media{MIMEType: "image/png"}}, true},
		{"two media sources", ai.ContentPart{Type: ai.ContentImage, Media: ai.Media{MIMEType: "image/png", URL: "https://example.test/x", Data: []byte{1}}}, true},
		{"missing mime", ai.ContentPart{Type: ai.ContentImage, Media: ai.Media{URL: "https://example.test/x"}}, true},
		{"unknown type", ai.ContentPart{Type: "document"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.part.Validate()
			if (err != nil) != tc.want {
				t.Fatalf("Validate() error = %v, want error %v", err, tc.want)
			}
		})
	}
}

func TestClientCapabilityErrorsAndProviderSnapshot(t *testing.T) {
	provider := declaredCapabilitiesProvider{}
	client, err := ai.NewClient("primary", map[string]ai.Provider{"primary": &provider})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.RequireCapability("primary", ai.CapabilityText); err != nil {
		t.Fatalf("RequireCapability supported = %v", err)
	}
	if err := client.RequireCapability("primary", ai.CapabilitySpeechSynthesis); !errors.Is(err, ai.ErrUnsupportedCapability) {
		t.Fatalf("RequireCapability unsupported = %v", err)
	}
	if err := client.RequireCapability("missing", ai.CapabilityText); !errors.Is(err, ai.ErrUnsupportedCapability) {
		t.Fatalf("RequireCapability unknown provider = %v", err)
	}
	provider.capabilities = []ai.Capability{""}
	if _, err := ai.NewClient("primary", map[string]ai.Provider{"primary": &provider}); !errors.Is(err, ai.ErrInvalidInput) {
		t.Fatalf("empty provider capability error = %v", err)
	}
}

type multimodalProvider struct{ scriptedProvider }

func (multimodalProvider) Capabilities() []ai.Capability {
	return []ai.Capability{ai.CapabilityEmbeddings, ai.CapabilityImageGeneration}
}
func (multimodalProvider) Embed(_ context.Context, request ai.EmbeddingRequest) (ai.EmbeddingResponse, error) {
	return ai.EmbeddingResponse{Vectors: [][]float32{{float32(len(request.Inputs[0]))}}, Usage: ai.Usage{InputTokens: 1}}, nil
}
func (multimodalProvider) GenerateImage(_ context.Context, request ai.ImageRequest) (ai.ImageResponse, error) {
	return ai.ImageResponse{Images: []ai.Media{{MIMEType: "image/png", URL: "https://images.test/" + request.Prompt}}}, nil
}

func TestClientDispatchesDeclaredImageAndEmbeddingCapabilities(t *testing.T) {
	provider := multimodalProvider{}
	client, err := ai.NewClient("media", map[string]ai.Provider{"media": &provider})
	if err != nil {
		t.Fatal(err)
	}
	images, err := client.GenerateImage(context.Background(), ai.ImageRequest{Prompt: "guard", Model: "image-model"})
	if err != nil || len(images.Images) != 1 || images.Images[0].MIMEType != "image/png" {
		t.Fatalf("GenerateImage = %+v, %v", images, err)
	}
	embeddings, err := client.Embed(context.Background(), ai.EmbeddingRequest{Inputs: []string{"guard"}, Model: "embed-model"})
	if err != nil || len(embeddings.Vectors) != 1 || embeddings.Vectors[0][0] != 5 {
		t.Fatalf("Embed = %+v, %v", embeddings, err)
	}
	if _, err := client.SynthesizeSpeech(context.Background(), ai.SpeechRequest{Text: "hello", Model: "speech-model"}); !errors.Is(err, ai.ErrUnsupportedCapability) {
		t.Fatalf("unsupported speech error = %v", err)
	}
}

type failingProvider struct{ scriptedProvider }

func (failingProvider) Generate(context.Context, ai.Request) (ai.Response, error) {
	return ai.Response{}, errors.New("primary unavailable")
}
func (failingProvider) Stream(context.Context, ai.Request, func(string) error) (ai.Response, error) {
	return ai.Response{}, errors.New("primary unavailable")
}

type partialStreamFailure struct{ failingProvider }

func (partialStreamFailure) Stream(_ context.Context, _ ai.Request, onText func(string) error) (ai.Response, error) {
	if err := onText("partial"); err != nil {
		return ai.Response{}, err
	}
	return ai.Response{}, errors.New("stream interrupted")
}

func TestClientFailoverAndMiddlewareWrapEachProviderCall(t *testing.T) {
	secondary := &scriptedProvider{responses: []ai.Response{{Content: "fallback answer"}}}
	var order []string
	middleware := func(next ai.ProviderCall) ai.ProviderCall {
		return func(ctx context.Context, request ai.Request, onText func(string) error) (ai.Response, error) {
			order = append(order, "before")
			response, err := next(ctx, request, onText)
			order = append(order, "after")
			return response, err
		}
	}
	client, err := ai.NewClient("primary", map[string]ai.Provider{
		"primary": failingProvider{}, "secondary": secondary,
	}, ai.WithFallbacks("primary", "secondary"), ai.WithMiddleware(middleware))
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Generate(context.Background(), ai.Request{Model: "test", Messages: []ai.Message{{Role: ai.RoleUser, Content: "question"}}})
	if err != nil || response.Content != "fallback answer" {
		t.Fatalf("Generate = %+v, %v", response, err)
	}
	if len(order) != 4 || order[0] != "before" || order[1] != "after" || order[2] != "before" || order[3] != "after" {
		t.Fatalf("middleware calls = %v", order)
	}
	if secondary.requests[0].Provider != "secondary" {
		t.Fatalf("fallback request provider = %q", secondary.requests[0].Provider)
	}
}

func TestClientRejectsInvalidFallbackConfiguration(t *testing.T) {
	provider := &scriptedProvider{}
	for _, option := range []ai.Option{
		ai.WithFallbacks("missing", "known"),
		ai.WithFallbacks("known", "missing"),
		ai.WithFallbacks("known", "known"),
		ai.WithMiddleware(nil),
	} {
		if _, err := ai.NewClient("known", map[string]ai.Provider{"known": provider}, option); !errors.Is(err, ai.ErrInvalidInput) {
			t.Errorf("NewClient with invalid option error = %v", err)
		}
	}
}

func TestClientDoesNotFailOverAfterStreamingOutputOrToIncompatibleProvider(t *testing.T) {
	secondary := &scriptedProvider{responses: []ai.Response{{Content: "should not run"}}}
	client, err := ai.NewClient("primary", map[string]ai.Provider{"primary": partialStreamFailure{}, "secondary": secondary}, ai.WithFallbacks("primary", "secondary"))
	if err != nil {
		t.Fatal(err)
	}
	var deltas int
	_, err = client.Stream(context.Background(), ai.Request{Model: "test"}, 1, func(string) error { deltas++; return errors.New("consumer stopped") })
	if err == nil || deltas != 1 || len(secondary.requests) != 0 {
		t.Fatalf("stream failover err=%v deltas=%d fallback calls=%d", err, deltas, len(secondary.requests))
	}

	incompatible := &declaredCapabilitiesProvider{capabilities: []ai.Capability{ai.CapabilityText}}
	client, err = ai.NewClient("primary", map[string]ai.Provider{"primary": failingProvider{}, "secondary": incompatible}, ai.WithFallbacks("primary", "secondary"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Generate(context.Background(), ai.Request{Model: "test", Output: &ai.OutputSchema{Name: "answer", Schema: json.RawMessage(`{"type":"object"}`)}})
	if !errors.Is(err, ai.ErrUnsupportedCapability) {
		t.Fatalf("incompatible fallback error = %v", err)
	}
}

func TestClientPausesForToolApprovalAndResumes(t *testing.T) {
	provider := &scriptedProvider{responses: []ai.Response{
		{ToolCalls: []ai.ToolCall{{ID: "call-1", Name: "delete_record", Arguments: json.RawMessage(`{"id":7}`)}}},
		{Content: "record removed"},
	}}
	var executed bool
	type input struct {
		ID int `json:"id"`
	}
	tool, err := ai.NewTool("delete_record", "Delete one record", json.RawMessage(`{"type":"object","properties":{"id":{"type":"integer"}},"required":["id"]}`),
		func(value input) error {
			if value.ID < 1 {
				return errors.New("id required")
			}
			return nil
		},
		func(_ context.Context, _ input) (string, error) { executed = true; return "deleted", nil },
		ai.WithApprovalRequired(),
	)
	if err != nil {
		t.Fatal(err)
	}
	client, err := ai.NewClient("primary", map[string]ai.Provider{"primary": provider})
	if err != nil {
		t.Fatal(err)
	}
	request := ai.Request{Model: "test", Messages: []ai.Message{{Role: ai.RoleUser, Content: "remove it"}}, Tools: []ai.Tool{tool}}
	paused, err := client.Run(context.Background(), request, 3)
	if err != nil || len(paused.PendingApprovals) != 1 || executed {
		t.Fatalf("Run = %+v, %v, executed=%v", paused, err, executed)
	}
	if _, err := client.Resume(context.Background(), requestWith(paused, request), 3, map[string]bool{}); !errors.Is(err, ai.ErrInvalidInput) {
		t.Fatalf("Resume with no decision error = %v", err)
	}
	resumed, err := client.Resume(context.Background(), requestWith(paused, request), 3, map[string]bool{"call-1": true})
	if err != nil || resumed.Content != "record removed" || !executed {
		t.Fatalf("Resume = %+v, %v, executed=%v", resumed, err, executed)
	}
	if got := provider.requests[1].Messages[len(provider.requests[1].Messages)-1]; got.Role != ai.RoleTool || got.ToolCallID != "call-1" || got.Content != "deleted" {
		t.Fatalf("resumed tool result = %+v", got)
	}
}

func requestWith(response ai.Response, request ai.Request) ai.Request {
	request.Messages = append(request.Messages, ai.Message{Role: ai.RoleAssistant, Content: response.Content, ToolCalls: response.ToolCalls})
	return request
}

// OnToolResult sees each tool the model ran, in order, as it finishes — what
// an application needs to show an agent's work while it is still working.
func TestRunReportsEachToolResultAsItFinishes(t *testing.T) {
	provider := &scriptedProvider{responses: []ai.Response{
		{ToolCalls: []ai.ToolCall{
			{ID: "call-1", Name: "lookup", Arguments: json.RawMessage(`{"slug":"north"}`)},
			{ID: "call-2", Name: "lookup", Arguments: json.RawMessage(`{"slug":"south"}`)},
		}},
		{Content: "done"},
	}}
	client, err := ai.NewClient("primary", map[string]ai.Provider{"primary": provider})
	if err != nil {
		t.Fatal(err)
	}
	tool, err := ai.NewTool("lookup", "lookup", json.RawMessage(`{"type":"object"}`), func(struct {
		Slug string `json:"slug"`
	}) error {
		return nil
	}, func(_ context.Context, input struct {
		Slug string `json:"slug"`
	}) (string, error) {
		return "record " + input.Slug, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	request := ai.Request{Model: "small", Messages: []ai.Message{{Role: ai.RoleUser, Content: "check"}}, Tools: []ai.Tool{tool},
		OnToolResult: func(_ context.Context, call ai.ToolCall, result string) {
			seen = append(seen, call.ID+" "+call.Name+" -> "+result)
		}}
	if _, err := client.Run(context.Background(), request, 3); err != nil {
		t.Fatal(err)
	}
	want := []string{"call-1 lookup -> record north", "call-2 lookup -> record south"}
	if len(seen) != len(want) || seen[0] != want[0] || seen[1] != want[1] {
		t.Fatalf("reported %q, want %q", seen, want)
	}
}
