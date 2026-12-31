package ai_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"lemmego.org/ai"
	"lemmego.org/ai/parts"
	"lemmego.org/ai/safetext"
)

// suggestTool appends a choices part with the labels it was given, as an
// application's quick-reply tool would after checking them.
func suggestTool(t *testing.T) ai.Tool {
	t.Helper()
	type input struct {
		Options []string `json:"options"`
	}
	tool, err := ai.NewTool("suggest_replies", "Offer quick replies", json.RawMessage(`{"type":"object"}`),
		func(input) error { return nil },
		func(ctx context.Context, in input) (string, error) {
			choices, err := parts.NewChoices(in.Options...)
			if err != nil {
				return "Those replies cannot be shown: " + err.Error(), nil
			}
			if err := parts.Append(ctx, choices); err != nil {
				return "", err
			}
			return "Quick replies shown.", nil
		})
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

// A tool appends a part during the run; the response carries the model's
// answer as a text part, rendered as safetext under the context's policy,
// and then the tool's parts in the order they were appended.
func TestARunsReplyIsItsTextThenThePartsItsToolsAppended(t *testing.T) {
	provider := &scriptedProvider{responses: []ai.Response{
		{ToolCalls: []ai.ToolCall{
			{ID: "call-1", Name: "suggest_replies", Arguments: json.RawMessage(`{"options":["Billing","Bugs"]}`)},
			{ID: "call-2", Name: "suggest_replies", Arguments: json.RawMessage(`{"options":["Something else"]}`)},
		}},
		{Content: "Which is it about? See [our help](https://help.acme.example/x) or [this](https://evil.example/verify)."},
	}}
	client, err := ai.NewClient("primary", map[string]ai.Provider{"primary": provider})
	if err != nil {
		t.Fatal(err)
	}
	ctx := parts.WithPolicy(context.Background(), parts.Policy{AllowHost: safetext.Hosts("help.acme.example")})
	response, err := client.Run(ctx, ai.Request{Model: "m", Messages: []ai.Message{{Role: ai.RoleUser, Content: "help"}}, Tools: []ai.Tool{suggestTool(t)}}, 3)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(response.Parts)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"type":"text","v":1,"text":"Which is it about? See [our help](https://help.acme.example/x) or [this](https://evil.example/verify).",` +
		`"nodes":[{"type":"paragraph","children":[{"type":"text","text":"Which is it about? See "},{"type":"link","href":"https://help.acme.example/x","children":[{"type":"text","text":"our help"}]},{"type":"text","text":" or this."}]}]},` +
		`{"type":"choices","v":1,"options":["Billing","Bugs"]},` +
		`{"type":"choices","v":1,"options":["Something else"]}]`
	if string(encoded) != want {
		t.Errorf("parts:\n got %s\nwant %s", encoded, want)
	}
	// The model never sees the part: its tool result is the tool's text.
	if got := provider.requests[1].Messages[2].Content; got != "Quick replies shown." {
		t.Errorf("the model was told %q", got)
	}
}

// Parts are the run's own: a second run starts empty, a tool outside a run
// has nowhere to append, a structured answer is not a text part, and a part
// the run's policy refuses is an error the tool sees.
func TestPartsBelongToOneRun(t *testing.T) {
	if err := parts.Append(context.Background(), parts.Choices{Options: []string{"x"}}); !errors.Is(err, parts.ErrNoCollector) {
		t.Errorf("Append outside a run = %v, want ErrNoCollector", err)
	}
	provider := &scriptedProvider{responses: []ai.Response{
		{ToolCalls: []ai.ToolCall{{ID: "c1", Name: "suggest_replies", Arguments: json.RawMessage(`{"options":["A"]}`)}}},
		{Content: "one"},
		{Content: `{"ok":true}`},
	}}
	client, err := ai.NewClient("primary", map[string]ai.Provider{"primary": provider})
	if err != nil {
		t.Fatal(err)
	}
	request := ai.Request{Model: "m", Messages: []ai.Message{{Role: ai.RoleUser, Content: "x"}}, Tools: []ai.Tool{suggestTool(t)}}
	first, err := client.Run(context.Background(), request, 3)
	if err != nil || len(first.Parts) != 2 {
		t.Fatalf("first run = %d parts, %v", len(first.Parts), err)
	}
	request.Output = &ai.OutputSchema{Name: "ok", Schema: json.RawMessage(`{"type":"object"}`)}
	second, err := client.Run(context.Background(), request, 3)
	if err != nil || len(second.Parts) != 0 {
		t.Errorf("a structured second run = %+v, %v; want no parts", second.Parts, err)
	}
	single, err := ai.NewClient("primary", map[string]ai.Provider{"primary": &scriptedProvider{responses: []ai.Response{{Content: "**hi**"}}}})
	if err != nil {
		t.Fatal(err)
	}
	generated, err := single.Generate(context.Background(), ai.Request{Model: "m", Messages: request.Messages[:1]})
	if err != nil || len(generated.Parts) != 1 || safetext.HTML(generated.Parts[0].(parts.Text).Nodes) != "<p><strong>hi</strong></p>" {
		t.Errorf("Generate parts = %+v, %v", generated.Parts, err)
	}
}

// Parts appended by a tool approved on Resume lead the resumed reply.
func TestResumedToolsAppendToTheResumedReply(t *testing.T) {
	provider := &scriptedProvider{responses: []ai.Response{
		{ToolCalls: []ai.ToolCall{{ID: "c1", Name: "suggest_replies", Arguments: json.RawMessage(`{"options":["Yes","No"]}`)}}},
		{Content: "Pick one."},
	}}
	client, err := ai.NewClient("primary", map[string]ai.Provider{"primary": provider})
	if err != nil {
		t.Fatal(err)
	}
	tool, err := suggestTool(t).With(ai.WithApprovalRequired())
	if err != nil {
		t.Fatal(err)
	}
	request := ai.Request{Model: "m", Messages: []ai.Message{{Role: ai.RoleUser, Content: "x"}}, Tools: []ai.Tool{tool}}
	paused, err := client.Run(context.Background(), request, 3)
	if err != nil || len(paused.Parts) != 0 {
		t.Fatalf("paused = %+v, %v", paused.Parts, err)
	}
	resumed, err := client.Resume(context.Background(), requestWith(paused, request), 3, map[string]bool{"c1": true})
	if err != nil {
		t.Fatal(err)
	}
	if len(resumed.Parts) != 2 || resumed.Parts[0].Type() != parts.TypeText || resumed.Parts[1].Type() != parts.TypeChoices {
		t.Fatalf("resumed parts = %+v", resumed.Parts)
	}
}
