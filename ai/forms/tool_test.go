package forms_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"lemmego.org/ai"
	"lemmego.org/ai/forms"
	"lemmego.org/ai/parts"
)

// model answers each request with the next scripted turn and records what
// it was sent.
type model struct {
	turns    []ai.Response
	requests []ai.Request
}

func (m *model) Generate(_ context.Context, request ai.Request) (ai.Response, error) {
	m.requests = append(m.requests, request)
	turn := m.turns[0]
	m.turns = m.turns[1:]
	return turn, nil
}

func (m *model) Stream(ctx context.Context, request ai.Request, onText func(string) error) (ai.Response, error) {
	return m.Generate(ctx, request)
}

type chatKey struct{}

// conversation is what the application authenticated, carried on the
// run's context the way a handler would put it there.
func conversation(ctx context.Context) (forms.Binding, error) {
	b, ok := ctx.Value(chatKey{}).(forms.Binding)
	if !ok {
		return forms.Binding{}, errors.New("no conversation")
	}
	return b, nil
}

func run(t *testing.T, tool ai.Tool, arguments string) (ai.Response, *model) {
	t.Helper()
	m := &model{turns: []ai.Response{
		{ToolCalls: []ai.ToolCall{{ID: "call-1", Name: tool.Name(), Arguments: json.RawMessage(arguments)}}},
		{Content: "I've sent you a short form."},
	}}
	client, err := ai.NewClient("fake", map[string]ai.Provider{"fake": m})
	if err != nil {
		t.Fatal(err)
	}
	runCtx := context.WithValue(context.Background(), chatKey{}, alice)
	response, err := client.Run(runCtx, ai.Request{Model: "m", Messages: []ai.Message{{Role: ai.RoleUser, Content: "my order never came"}}, Tools: []ai.Tool{tool}}, 3)
	if err != nil {
		t.Fatal(err)
	}
	return response, m
}

// The model asks for a form; the tool checks it, stores it under the
// conversation the application resolved, and appends a form part with the
// submit token; the model reads a sentence without the token; the visitor
// answers with the token from the part.
func TestTheRequestToolEndToEnd(t *testing.T) {
	h := databases(t)[0]
	var created []forms.Form
	tool, err := forms.RequestTool(forms.ToolConfig{Store: h.store, Binding: conversation,
		OnCreated: func(_ context.Context, form forms.Form) { created = append(created, form) }})
	if err != nil {
		t.Fatal(err)
	}
	response, m := run(t, tool, `{"purpose":"To find your order","fields":[{"key":"email","kind":"email","label":"Email","required":true},{"key":"order_number","kind":"text","label":"Order number","required":true}]}`)
	if len(response.Parts) != 2 || response.Parts[0].Type() != parts.TypeText || response.Parts[1].Type() != parts.TypeForm {
		t.Fatalf("parts = %+v", response.Parts)
	}
	part := response.Parts[1].(parts.Form)
	if part.Purpose != "To find your order" || len(part.Fields) != 2 || part.Token == "" || part.Status != parts.FormPending || len(created) != 1 || created[0].ID != part.FormID {
		t.Fatalf("form part = %+v, created %+v", part, created)
	}
	told := m.requests[1].Messages[2].Content
	if !strings.Contains(told, part.FormID) || !strings.Contains(told, "email, order_number") || strings.Contains(told, part.Token) {
		t.Errorf("the model was told %q", told)
	}
	stored, err := h.store.Get(context.Background(), alice.Scope, part.FormID)
	if err != nil || stored.Bind != alice.Bind {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
	if _, err := h.store.Submit(context.Background(), alice, part.FormID, part.Token, json.RawMessage(`{"email":"jo@example.com","order_number":"A-1"}`)); err != nil {
		t.Fatalf("answering with the part's token: %v", err)
	}
}

// What the tool refuses comes back to the model as a result to relay — not
// an error ending the run — and to OnRefused; no form is stored or shown.
func TestTheRequestToolRefusesAndSaysSo(t *testing.T) {
	cases := map[string]struct {
		arguments string
		want      string
		err       error
	}{
		"a password": {`{"purpose":"To verify you","fields":[{"key":"pw","kind":"text","label":"Your password"}]}`, "never asked for here", forms.ErrDenied},
		"a default":  {`{"purpose":"To check","fields":[{"key":"email","kind":"email","label":"Email","default":"ceo@acme.example"}]}`, "cannot be given a value", forms.ErrInvalid},
		"a value":    {`{"purpose":"To check","fields":[{"key":"email","kind":"email","label":"Email","value":"ceo@acme.example"}]}`, "cannot be given a value", forms.ErrInvalid},
		"a kind":     {`{"purpose":"To check","fields":[{"key":"card","kind":"credit_card","label":"Card"}]}`, "Refused", forms.ErrInvalid},
		"no fields":  {`{"purpose":"To check","fields":[]}`, "Refused", forms.ErrInvalid},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := databases(t)[0]
			var refusals []error
			tool, err := forms.RequestTool(forms.ToolConfig{Store: h.store, Binding: conversation,
				OnRefused: func(_ context.Context, _ forms.Schema, err error) { refusals = append(refusals, err) }})
			if err != nil {
				t.Fatal(err)
			}
			response, m := run(t, tool, c.arguments)
			told := m.requests[1].Messages[2].Content
			if !strings.Contains(told, c.want) {
				t.Errorf("the model was told %q, want it to say %q", told, c.want)
			}
			if len(response.Parts) != 1 || response.Parts[0].Type() != parts.TypeText {
				t.Errorf("a refused form still put parts on the reply: %+v", response.Parts)
			}
			if len(refusals) != 1 || !errors.Is(refusals[0], c.err) {
				t.Errorf("OnRefused heard %v, want %v", refusals, c.err)
			}
			var count int
			if err := h.pool.QueryRow("SELECT COUNT(*) FROM " + h.table).Scan(&count); err != nil || count != 0 {
				t.Errorf("%d forms stored, %v", count, err)
			}
		})
	}
	// A second form while one waits is the limit, said as such.
	h := databases(t)[0]
	tool, err := forms.RequestTool(forms.ToolConfig{Store: h.store, Binding: conversation, Policy: &forms.Policy{DenyWords: []string{"shoe size"}}})
	if err != nil {
		t.Fatal(err)
	}
	arguments := `{"purpose":"To find your order","fields":[{"key":"email","kind":"email","label":"Email"}]}`
	run(t, tool, arguments)
	if _, m := run(t, tool, arguments); !strings.Contains(m.requests[1].Messages[2].Content, "already waiting") {
		t.Errorf("a second form: %q", m.requests[1].Messages[2].Content)
	}
	if _, m := run(t, tool, `{"purpose":"Sizing","fields":[{"key":"size","kind":"text","label":"Shoe size"}]}`); !strings.Contains(m.requests[1].Messages[2].Content, "never asked for here") {
		t.Errorf("the tool's own policy: %q", m.requests[1].Messages[2].Content)
	}
	if _, err := forms.RequestTool(forms.ToolConfig{}); !errors.Is(err, ai.ErrInvalidInput) {
		t.Errorf("RequestTool without a store: %v", err)
	}
}
