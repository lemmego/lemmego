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
