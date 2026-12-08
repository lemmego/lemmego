package ai_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"lemmego.org/ai"
)

type staticToolsAgent struct {
	supportAgent
	tools []ai.Tool
}

func (a staticToolsAgent) Tools(context.Context) ([]ai.Tool, error) { return a.tools, nil }

func TestSubagentToolRequiresApprovalAndDelegatesToAllowlistedAgent(t *testing.T) {
	provider := &scriptedProvider{responses: []ai.Response{
		{ToolCalls: []ai.ToolCall{{ID: "delegate-1", Name: "delegate_to_agent", Arguments: json.RawMessage(`{"agent":"specialist","prompt":"Find incident procedure"}`)}}},
		{Content: "Procedure 12 applies."},
		{Content: "The specialist found procedure 12."},
	}}
	client, err := ai.NewClient("primary", map[string]ai.Provider{"primary": provider})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := ai.NewRuntime(client)
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.Register(supportAgent{name: "specialist"}); err != nil {
		t.Fatal(err)
	}
	tool, err := ai.NewSubagentTool(runtime, []string{"specialist"}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.Register(staticToolsAgent{supportAgent: supportAgent{name: "lead"}, tools: []ai.Tool{tool}}); err != nil {
		t.Fatal(err)
	}
	request := ai.Request{Model: "test", Messages: []ai.Message{{Role: ai.RoleUser, Content: "check the report"}}, Tools: []ai.Tool{tool}}
	paused, err := client.Run(context.Background(), request, 3)
	if err != nil || len(paused.PendingApprovals) != 1 || len(provider.requests) != 1 {
		t.Fatalf("Run = %+v, %v, calls=%d", paused, err, len(provider.requests))
	}
	request.Messages = append(request.Messages, ai.Message{Role: ai.RoleAssistant, ToolCalls: paused.ToolCalls})
	response, err := client.Resume(context.Background(), request, 3, map[string]bool{"delegate-1": true})
	if err != nil || response.Content != "The specialist found procedure 12." || len(provider.requests) != 3 {
		t.Fatalf("Resume = %+v, %v, calls=%d", response, err, len(provider.requests))
	}
	parentContinuation := provider.requests[2].Messages
	if len(parentContinuation) != 3 || parentContinuation[2].Role != ai.RoleTool || parentContinuation[2].Content != "Procedure 12 applies." {
		t.Fatalf("delegated tool result = %+v", parentContinuation)
	}
}

func TestSubagentToolRejectsUnregisteredAndDuplicateTargets(t *testing.T) {
	client, _ := ai.NewClient("p", map[string]ai.Provider{"p": &scriptedProvider{}})
	runtime, _ := ai.NewRuntime(client)
	if err := runtime.Register(supportAgent{name: "known"}); err != nil {
		t.Fatal(err)
	}
	for _, allowed := range [][]string{nil, {"missing"}, {"known", "known"}} {
		if _, err := ai.NewSubagentTool(runtime, allowed, 1); err == nil {
			t.Errorf("NewSubagentTool accepted targets %#v", allowed)
		}
	}
	if _, err := ai.NewSubagentTool(runtime, []string{"known"}, 0); !errors.Is(err, ai.ErrInvalidInput) {
		t.Fatalf("invalid max steps error = %v", err)
	}
}
