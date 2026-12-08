package ai_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"lemmego.org/ai"
)

type supportAgent struct {
	name string
}

func (a supportAgent) Name() string { return a.name }
func (supportAgent) Instructions(context.Context) (string, error) {
	return "Answer support questions", nil
}
func (supportAgent) Model(context.Context) (string, error)    { return "test-model", nil }
func (supportAgent) Provider(context.Context) (string, error) { return "primary", nil }

type agentProvider struct {
	response ai.Response
	request  ai.Request
}

func (p *agentProvider) Generate(_ context.Context, request ai.Request) (ai.Response, error) {
	p.request = request
	return p.response, nil
}

func (p *agentProvider) Stream(_ context.Context, request ai.Request, onText func(string) error) (ai.Response, error) {
	p.request = request
	if err := onText("streamed"); err != nil {
		return ai.Response{}, err
	}
	return ai.Response{Content: "streamed"}, nil
}

func TestRuntimeRegistersAgentAndBuildsProviderRequest(t *testing.T) {
	provider := &agentProvider{response: ai.Response{Content: "answer"}}
	client, err := ai.NewClient("primary", map[string]ai.Provider{"primary": provider})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := ai.NewRuntime(client)
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.Register(supportAgent{name: "support"}); err != nil {
		t.Fatal(err)
	}
	response, err := runtime.Prompt(context.Background(), "support", "Where is my order?", 0)
	if err != nil {
		t.Fatal(err)
	}
	if response.Content != "answer" {
		t.Fatalf("response = %q, want answer", response.Content)
	}
	if provider.request.Model != "test-model" || provider.request.Provider != "primary" || provider.request.Instructions != "Answer support questions" {
		t.Fatalf("provider request = %#v", provider.request)
	}
	if len(provider.request.Messages) != 1 || provider.request.Messages[0].Content != "Where is my order?" {
		t.Fatalf("messages = %#v", provider.request.Messages)
	}
}

type skilledAgent struct{ supportAgent }

func (skilledAgent) Skills(context.Context) ([]ai.Skill, error) {
	return []ai.Skill{{Name: "incident_triage", Description: "Use for incident reports", Instructions: "Classify urgency before summarizing."}}, nil
}

func TestRuntimeAddsOnlyAgentProvidedSkillsToInstructions(t *testing.T) {
	provider := &agentProvider{response: ai.Response{Content: "classified"}}
	client, _ := ai.NewClient("primary", map[string]ai.Provider{"primary": provider})
	runtime, _ := ai.NewRuntime(client)
	if err := runtime.Register(skilledAgent{supportAgent{name: "support"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Prompt(context.Background(), "support", "visitor report", 0); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(provider.request.Instructions, "Skill: incident_triage") || !strings.Contains(provider.request.Instructions, "Classify urgency") {
		t.Fatalf("agent instructions omitted skill: %q", provider.request.Instructions)
	}
}

func TestRuntimeRejectsDuplicateAndUnknownAgents(t *testing.T) {
	provider := &agentProvider{}
	client, err := ai.NewClient("primary", map[string]ai.Provider{"primary": provider})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := ai.NewRuntime(client)
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.Register(supportAgent{name: "support"}); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Register(supportAgent{name: "support"}); !errors.Is(err, ai.ErrAgentRegistered) {
		t.Fatalf("duplicate registration error = %v, want ErrAgentRegistered", err)
	}
	if _, err := runtime.Prompt(context.Background(), "missing", "hello", 0); !errors.Is(err, ai.ErrAgentNotFound) {
		t.Fatalf("unknown agent error = %v, want ErrAgentNotFound", err)
	}
}

func TestRuntimeStreamsAgentOutput(t *testing.T) {
	provider := &agentProvider{}
	client, err := ai.NewClient("primary", map[string]ai.Provider{"primary": provider})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := ai.NewRuntime(client)
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.Register(supportAgent{name: "support"}); err != nil {
		t.Fatal(err)
	}
	var got string
	response, err := runtime.Stream(context.Background(), "support", "hello", 0, func(delta string) error {
		got += delta
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != "streamed" || response.Content != got {
		t.Fatalf("stream got %q, response %q", got, response.Content)
	}
}

func TestRuntimeStartsAndContinuesScopedConversations(t *testing.T) {
	provider := &scriptedProvider{responses: []ai.Response{{Content: "first answer"}, {Content: "second answer"}}}
	client, err := ai.NewClient("primary", map[string]ai.Provider{"primary": provider})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := ai.NewRuntime(client)
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.Register(supportAgent{name: "support"}); err != nil {
		t.Fatal(err)
	}
	store := ai.NewMemoryConversationStore()
	scope := ai.ConversationScope{TenantID: "tenant-a", ParticipantType: "user", ParticipantID: "user-7"}
	conversation, first, err := runtime.StartConversation(context.Background(), store, scope, "support", "first question", 0)
	if err != nil {
		t.Fatal(err)
	}
	if first.Content != "first answer" || len(conversation.Messages) != 2 || conversation.ID == "" {
		t.Fatalf("started conversation=%+v response=%+v", conversation, first)
	}
	continued, second, err := runtime.ContinueConversation(context.Background(), store, scope, conversation.ID, "follow-up", 0)
	if err != nil {
		t.Fatal(err)
	}
	if second.Content != "second answer" || len(continued.Messages) != 4 {
		t.Fatalf("continued conversation=%+v response=%+v", continued, second)
	}
	if got := provider.requests[1].Messages; len(got) != 3 || got[0].Content != "first question" || got[1].Content != "first answer" || got[2].Content != "follow-up" {
		t.Fatalf("continued request history = %+v", got)
	}
	otherScope := scope
	otherScope.TenantID = "tenant-b"
	if _, _, err := runtime.ContinueConversation(context.Background(), store, otherScope, conversation.ID, "private?", 0); !errors.Is(err, ai.ErrConversationNotFound) {
		t.Fatalf("cross-tenant continuation error = %v", err)
	}
}

type approvalAgent struct{ tool ai.Tool }

func (approvalAgent) Name() string                                 { return "approval" }
func (approvalAgent) Instructions(context.Context) (string, error) { return "Use approved action", nil }
func (approvalAgent) Model(context.Context) (string, error)        { return "test-model", nil }
func (a approvalAgent) Tools(context.Context) ([]ai.Tool, error)   { return []ai.Tool{a.tool}, nil }

func TestRuntimePersistsAndResumesApprovedToolConversation(t *testing.T) {
	type input struct {
		ID int `json:"id"`
	}
	var executed bool
	tool, err := ai.NewTool("delete", "Delete a record", []byte(`{"type":"object","properties":{"id":{"type":"integer"}},"required":["id"]}`),
		func(value input) error {
			if value.ID == 0 {
				return errors.New("id required")
			}
			return nil
		},
		func(context.Context, input) (string, error) { executed = true; return "deleted", nil },
		ai.WithApprovalRequired(),
	)
	if err != nil {
		t.Fatal(err)
	}
	provider := &scriptedProvider{responses: []ai.Response{
		{ToolCalls: []ai.ToolCall{{ID: "delete-1", Name: "delete", Arguments: []byte(`{"id":5}`)}}},
		{Content: "done"},
	}}
	client, err := ai.NewClient("primary", map[string]ai.Provider{"primary": provider})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := ai.NewRuntime(client)
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.Register(approvalAgent{tool: tool}); err != nil {
		t.Fatal(err)
	}
	store := ai.NewMemoryConversationStore()
	scope := ai.ConversationScope{TenantID: "tenant-a", ParticipantType: "user", ParticipantID: "user-3"}
	conversation, paused, err := runtime.StartConversation(context.Background(), store, scope, "approval", "remove record", 3)
	if err != nil || len(paused.PendingApprovals) != 1 || executed || len(conversation.Messages) != 2 {
		t.Fatalf("StartConversation = %+v, %+v, %v, executed=%v", conversation, paused, err, executed)
	}
	continued, response, err := runtime.ResumeConversation(context.Background(), store, scope, conversation.ID, map[string]bool{"delete-1": true}, 3)
	if err != nil || response.Content != "done" || !executed || len(continued.Messages) != 4 {
		t.Fatalf("ResumeConversation = %+v, %+v, %v, executed=%v", continued, response, err, executed)
	}
	if got := provider.requests[1].Messages; len(got) != 3 || got[2].Role != ai.RoleTool || got[2].ToolCallID != "delete-1" {
		t.Fatalf("resumed request history = %+v", got)
	}
}

type failingAgent struct {
	name string
}

func (a failingAgent) Name() string { return a.name }
func (failingAgent) Instructions(context.Context) (string, error) {
	return "", errors.New("instructions unavailable")
}
func (failingAgent) Model(context.Context) (string, error) { return "test", nil }

type noModelAgent struct{}

func (noModelAgent) Name() string                                 { return "no-model" }
func (noModelAgent) Instructions(context.Context) (string, error) { return "instructions", nil }

func TestRuntimeRejectsInvalidAgentsAndPropagatesAgentErrors(t *testing.T) {
	if _, err := ai.NewRuntime(nil); !errors.Is(err, ai.ErrNoProvider) {
		t.Fatalf("NewRuntime(nil) error = %v", err)
	}
	client, err := ai.NewClient("primary", map[string]ai.Provider{"primary": &agentProvider{}})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := ai.NewRuntime(client)
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.Register(failingAgent{name: "  "}); !errors.Is(err, ai.ErrInvalidInput) {
		t.Fatalf("empty agent name error = %v", err)
	}
	if err := runtime.Register(noModelAgent{}); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Prompt(context.Background(), "no-model", "hello", 0); !errors.Is(err, ai.ErrInvalidInput) {
		t.Fatalf("missing model error = %v", err)
	}
	if err := runtime.Register(failingAgent{name: "failure"}); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Prompt(context.Background(), "failure", "hello", 0); err == nil || err.Error() != "instructions unavailable" {
		t.Fatalf("instruction error = %v", err)
	}
	if _, err := runtime.Prompt(context.Background(), "missing", "hello", 0); !errors.Is(err, ai.ErrAgentNotFound) {
		t.Fatalf("missing agent error = %v", err)
	}
	if _, err := runtime.Prompt(nil, "failure", "hello", 0); !errors.Is(err, ai.ErrInvalidInput) {
		t.Fatalf("nil context error = %v", err)
	}
	if _, err := runtime.Stream(context.Background(), "failure", "hello", 0, nil); !errors.Is(err, ai.ErrInvalidInput) {
		t.Fatalf("nil stream callback error = %v", err)
	}
}
