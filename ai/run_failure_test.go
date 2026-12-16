package ai_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"lemmego.org/ai"
)

// A run that stops on an error has still spent what its model calls cost.
// Returning an empty Response made every failed run free to its caller.
func TestAFailedRunReportsWhatItUsed(t *testing.T) {
	call := func(id string, usage ai.Usage) ai.Response {
		return ai.Response{ToolCalls: []ai.ToolCall{{ID: id, Name: "lookup", Arguments: json.RawMessage(`{}`)}}, Usage: usage}
	}
	lookup, err := ai.NewTool("lookup", "", json.RawMessage(`{"type":"object"}`), func(struct{}) error { return nil },
		func(context.Context, struct{}) (string, error) { return "found", nil })
	if err != nil {
		t.Fatal(err)
	}
	provider := &scriptedProvider{responses: []ai.Response{call("call-1", ai.Usage{InputTokens: 4, OutputTokens: 2}), call("call-2", ai.Usage{InputTokens: 3, OutputTokens: 1})}}
	client, _ := ai.NewClient("p", map[string]ai.Provider{"p": provider})
	response, err := client.Run(context.Background(), ai.Request{Model: "m", Messages: []ai.Message{{Role: ai.RoleUser, Content: "go"}}, Tools: []ai.Tool{lookup}}, 2)
	if !errors.Is(err, ai.ErrMaxSteps) {
		t.Fatalf("err = %v, want ErrMaxSteps", err)
	}
	if response.Usage != (ai.Usage{InputTokens: 7, OutputTokens: 3}) || len(response.Transcript) != 4 {
		t.Errorf("a run out of steps reported usage %+v and %d turns, want 7/3 and 4", response.Usage, len(response.Transcript))
	}

	broken := errors.New("database is down")
	failing, err := ai.NewTool("lookup", "", json.RawMessage(`{"type":"object"}`), func(struct{}) error { return nil },
		func(context.Context, struct{}) (string, error) { return "", broken })
	if err != nil {
		t.Fatal(err)
	}
	provider = &scriptedProvider{responses: []ai.Response{call("call-1", ai.Usage{InputTokens: 5, OutputTokens: 2})}}
	client, _ = ai.NewClient("p", map[string]ai.Provider{"p": provider})
	response, err = client.Run(context.Background(), ai.Request{Model: "m", Messages: []ai.Message{{Role: ai.RoleUser, Content: "go"}}, Tools: []ai.Tool{failing}}, 3)
	if !errors.Is(err, broken) || response.Usage != (ai.Usage{InputTokens: 5, OutputTokens: 2}) {
		t.Errorf("a run whose tool failed returned %+v, %v; want usage 5/2 and the tool's error", response.Usage, err)
	}
}

// An application decides at run time which of a built tool's calls wait for
// a person; With marks a copy and leaves the original as it was.
func TestToolWithRequiresApprovalOnACopy(t *testing.T) {
	var executed int
	tool, err := ai.NewTool("archive", "", json.RawMessage(`{"type":"object"}`), func(struct{}) error { return nil },
		func(context.Context, struct{}) (string, error) { executed++; return "archived", nil })
	if err != nil {
		t.Fatal(err)
	}
	gated, err := tool.With(ai.WithApprovalRequired())
	if err != nil {
		t.Fatal(err)
	}
	script := func() *scriptedProvider {
		return &scriptedProvider{responses: []ai.Response{
			{ToolCalls: []ai.ToolCall{{ID: "call-1", Name: "archive", Arguments: json.RawMessage(`{}`)}}},
			{Content: "done"},
		}}
	}
	request := ai.Request{Model: "m", Messages: []ai.Message{{Role: ai.RoleUser, Content: "archive it"}}}

	client, _ := ai.NewClient("p", map[string]ai.Provider{"p": script()})
	request.Tools = []ai.Tool{gated}
	paused, err := client.Run(context.Background(), request, 3)
	if err != nil || len(paused.PendingApprovals) != 1 || executed != 0 {
		t.Fatalf("the gated copy ran: %+v, %v, executed=%d", paused, err, executed)
	}
	client, _ = ai.NewClient("p", map[string]ai.Provider{"p": script()})
	request.Tools = []ai.Tool{tool}
	ran, err := client.Run(context.Background(), request, 3)
	if err != nil || len(ran.PendingApprovals) != 0 || executed != 1 {
		t.Fatalf("the original changed: %+v, %v, executed=%d", ran, err, executed)
	}
	if _, err := (ai.Tool{}).With(ai.WithApprovalRequired()); !errors.Is(err, ai.ErrInvalidInput) {
		t.Errorf("an uninitialised tool's With error = %v", err)
	}
}
