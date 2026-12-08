package mcp_test

import (
	"context"
	"errors"
	"iter"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"lemmego.org/ai"
	"lemmego.org/ai/mcp"
)

type fakeSession struct {
	tools   []*sdk.Tool
	call    func(context.Context, *sdk.CallToolParams) (*sdk.CallToolResult, error)
	listErr error
}

func (s *fakeSession) Tools(context.Context, *sdk.ListToolsParams) iter.Seq2[*sdk.Tool, error] {
	return func(yield func(*sdk.Tool, error) bool) {
		if s.listErr != nil {
			yield(nil, s.listErr)
			return
		}
		for _, tool := range s.tools {
			if !yield(tool, nil) {
				return
			}
		}
	}
}

func (s *fakeSession) CallTool(ctx context.Context, params *sdk.CallToolParams) (*sdk.CallToolResult, error) {
	return s.call(ctx, params)
}

type fakeProvider struct{ responses []ai.Response }

func (p *fakeProvider) Generate(context.Context, ai.Request) (ai.Response, error) {
	response := p.responses[0]
	p.responses = p.responses[1:]
	return response, nil
}
func (p *fakeProvider) Stream(context.Context, ai.Request, func(string) error) (ai.Response, error) {
	return p.Generate(context.Background(), ai.Request{})
}

func TestToolsWrapsRemoteMCPToolsAndRequiresApproval(t *testing.T) {
	session := &fakeSession{
		tools: []*sdk.Tool{{Name: "account.lookup", Description: "Find one account", InputSchema: map[string]any{
			"type": "object", "properties": map[string]any{"id": map[string]any{"type": "integer"}}, "required": []any{"id"},
		}}},
		call: func(_ context.Context, params *sdk.CallToolParams) (*sdk.CallToolResult, error) {
			arguments, ok := params.Arguments.(map[string]any)
			if !ok || arguments["id"] != float64(9) {
				return nil, errors.New("arguments were not forwarded")
			}
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "Account found"}}}, nil
		},
	}
	tools, err := mcp.Tools(context.Background(), session)
	if err != nil || len(tools) != 1 {
		t.Fatalf("Tools = %v, %v", tools, err)
	}
	if tools[0].Name() != "account_lookup" {
		t.Fatalf("normalized tool name = %q", tools[0].Name())
	}
	provider := &fakeProvider{responses: []ai.Response{
		{ToolCalls: []ai.ToolCall{{ID: "call-1", Name: "account_lookup", Arguments: []byte(`{"id":9}`)}}},
		{Content: "done"},
	}}
	client, err := ai.NewClient("test", map[string]ai.Provider{"test": provider})
	if err != nil {
		t.Fatal(err)
	}
	request := ai.Request{Model: "test", Messages: []ai.Message{{Role: ai.RoleUser, Content: "look up 9"}}, Tools: tools}
	paused, err := client.Run(context.Background(), request, 2)
	if err != nil || len(paused.PendingApprovals) != 1 {
		t.Fatalf("Run = %+v, %v", paused, err)
	}
	request.Messages = append(request.Messages, ai.Message{Role: ai.RoleAssistant, ToolCalls: paused.ToolCalls})
	response, err := client.Resume(context.Background(), request, 2, map[string]bool{"call-1": true})
	if err != nil || response.Content != "done" || len(response.Transcript) != 1 || !strings.Contains(response.Transcript[0].Content, "Account found") {
		t.Fatalf("Resume = %+v, %v", response, err)
	}
}

func TestToolsRejectsInvalidSchemasAndListErrors(t *testing.T) {
	if _, err := mcp.Tools(context.Background(), nil); err == nil {
		t.Fatal("Tools accepted a nil session")
	}
	if _, err := mcp.Tools(context.Background(), &fakeSession{listErr: errors.New("offline")}); err == nil {
		t.Fatal("Tools hid the list error")
	}
	for _, schema := range []any{nil, map[string]any{"type": "array"}} {
		if _, err := mcp.Tools(context.Background(), &fakeSession{tools: []*sdk.Tool{{Name: "broken", InputSchema: schema}}}); err == nil {
			t.Errorf("Tools accepted schema %#v", schema)
		}
	}
	for _, options := range [][]mcp.Option{{nil}, {mcp.WithNamePrefix("!!!")}} {
		if _, err := mcp.Tools(context.Background(), &fakeSession{}, options...); err == nil {
			t.Errorf("Tools accepted invalid options %#v", options)
		}
	}
	if _, err := mcp.Tools(nil, &fakeSession{}); err == nil {
		t.Fatal("Tools accepted a nil context")
	}
}

func TestToolsSupportPrefixesAutomaticCallsAndRejectNameCollisions(t *testing.T) {
	toolSchema := map[string]any{"type": "object"}
	session := &fakeSession{
		tools: []*sdk.Tool{
			{Name: "account.lookup", InputSchema: toolSchema},
			{Name: "account_lookup", InputSchema: toolSchema},
		},
	}
	if _, err := mcp.Tools(context.Background(), session); err == nil {
		t.Fatal("Tools accepted names that normalize to the same Lemmego tool")
	}
	called := false
	session.tools = session.tools[:1]
	session.call = func(context.Context, *sdk.CallToolParams) (*sdk.CallToolResult, error) {
		called = true
		return &sdk.CallToolResult{StructuredContent: map[string]any{"ok": true}}, nil
	}
	tools, err := mcp.Tools(context.Background(), session, mcp.WithNamePrefix("crm"), mcp.AllowAutomaticExecution())
	if err != nil || len(tools) != 1 || tools[0].Name() != "crm_account_lookup" {
		t.Fatalf("prefixed tools = %v, %v", tools, err)
	}
	provider := &fakeProvider{responses: []ai.Response{
		{ToolCalls: []ai.ToolCall{{ID: "automatic", Name: "crm_account_lookup", Arguments: []byte(`{}`)}}},
		{Content: "done"},
	}}
	client, _ := ai.NewClient("test", map[string]ai.Provider{"test": provider})
	if _, err := client.Run(context.Background(), ai.Request{Model: "test", Messages: []ai.Message{{Role: ai.RoleUser, Content: "lookup"}}, Tools: tools}, 2); err != nil || !called {
		t.Fatalf("automatic MCP tool call err=%v called=%v", err, called)
	}
	session.tools = []*sdk.Tool{nil}
	if _, err := mcp.Tools(context.Background(), session); err == nil {
		t.Fatal("Tools accepted a nil MCP tool descriptor")
	}
}

func TestToolsPropagatesRemoteCallAndNilResponseErrors(t *testing.T) {
	session := &fakeSession{tools: []*sdk.Tool{{Name: "lookup", InputSchema: map[string]any{"type": "object"}}}}
	tools, err := mcp.Tools(context.Background(), session, mcp.AllowAutomaticExecution())
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range []func(context.Context, *sdk.CallToolParams) (*sdk.CallToolResult, error){
		func(context.Context, *sdk.CallToolParams) (*sdk.CallToolResult, error) {
			return nil, errors.New("server offline")
		},
		func(context.Context, *sdk.CallToolParams) (*sdk.CallToolResult, error) { return nil, nil },
	} {
		session.call = call
		provider := &fakeProvider{responses: []ai.Response{{ToolCalls: []ai.ToolCall{{ID: "call", Name: "lookup", Arguments: []byte(`{}`)}}}}}
		client, _ := ai.NewClient("test", map[string]ai.Provider{"test": provider})
		_, err := client.Run(context.Background(), ai.Request{Model: "test", Messages: []ai.Message{{Role: ai.RoleUser, Content: "lookup"}}, Tools: tools}, 1)
		if err == nil {
			t.Fatal("remote MCP call failure was hidden")
		}
	}
}

func TestToolsRejectsOversizedRemoteResult(t *testing.T) {
	session := &fakeSession{tools: []*sdk.Tool{{Name: "lookup", InputSchema: map[string]any{"type": "object"}}}}
	session.call = func(context.Context, *sdk.CallToolParams) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: strings.Repeat("x", 1<<20)}}}, nil
	}
	tools, err := mcp.Tools(context.Background(), session, mcp.AllowAutomaticExecution())
	if err != nil {
		t.Fatal(err)
	}
	provider := &fakeProvider{responses: []ai.Response{{ToolCalls: []ai.ToolCall{{ID: "call", Name: "lookup", Arguments: []byte(`{}`)}}}, {Content: "done"}}}
	client, _ := ai.NewClient("test", map[string]ai.Provider{"test": provider})
	_, err = client.Run(context.Background(), ai.Request{Model: "test", Messages: []ai.Message{{Role: ai.RoleUser, Content: "lookup"}}, Tools: tools}, 2)
	if err == nil || !strings.Contains(err.Error(), "result exceeds") {
		t.Fatalf("oversized result error = %v", err)
	}
}
