package parts_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"lemmego.org/ai/parts"
	"lemmego.org/ai/safetext"
)

var expires = time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)

func everyType() parts.List {
	diagram, _ := parts.NewDiagram("flowchart TD\n  A[Start] --> B{Paid?}\n  B -->|yes| C[Ship]", "How an order ships")
	return parts.List{
		parts.NewText("Here is **what** I found.").Render(safetext.LinkPolicy{}),
		parts.Form{FormID: "f-1", Title: "Your order", Purpose: "To find your order", Status: parts.FormPending, ExpiresAt: expires, Token: "abc_DEF-123",
			Fields: []parts.FormField{{Key: "email", Kind: parts.FieldEmail, Label: "Email", Required: true}, {Key: "plan", Kind: parts.FieldSelect, Label: "Plan", Options: []string{"Free", "Pro"}}}},
		parts.Choices{Options: []string{"Billing", "Something else"}},
		parts.LinkCard{Ref: parts.Ref{Kind: "help_article", ID: "42"}, Title: "Refunds", Description: "How refunds work", URL: "https://help.acme.example/refunds"},
		parts.Image{MediaID: "m-9", Alt: "The billing page", Src: "/media/m-9?sig=x", Width: 640, Height: 400},
		diagram,
	}
}

// Every type survives JSON: written with its type and version, read back
// to the same value.
func TestEveryTypeRoundTrips(t *testing.T) {
	list := everyType()
	encoded, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	var raws []map[string]any
	if err := json.Unmarshal(encoded, &raws); err != nil {
		t.Fatal(err)
	}
	for i, raw := range raws {
		if raw["type"] != string(list[i].Type()) || raw["v"] != float64(1) {
			t.Errorf("part %d is written as type %v version %v", i, raw["type"], raw["v"])
		}
	}
	var back parts.List
	if err := json.Unmarshal(encoded, &back); err != nil {
		t.Fatal(err)
	}
	again, err := json.Marshal(back)
	if err != nil || string(again) != string(encoded) {
		t.Errorf("round trip changed the parts:\n%s\n%s (%v)", encoded, again, err)
	}
	if form := back[1].(parts.Form); !form.ExpiresAt.Equal(expires) || form.Fields[1].Options[1] != "Pro" {
		t.Errorf("form read back = %+v", form)
	}
	if empty, _ := json.Marshal(parts.List(nil)); string(empty) != "[]" {
		t.Errorf("an empty list = %s", empty)
	}
}

// Unmarshal refuses what this package did not define: an unknown type, an
// unknown or missing version, a key a part does not have, and too many parts.
func TestUnmarshalRefusesTheUnknown(t *testing.T) {
	for name, data := range map[string]string{
		"unknown type":      `[{"type":"html","v":1,"html":"<b>x</b>"}]`,
		"no type":           `[{"v":1,"text":"x"}]`,
		"version 2":         `[{"type":"text","v":2,"text":"x"}]`,
		"no version":        `[{"type":"text","text":"x"}]`,
		"unknown key":       `[{"type":"text","v":1,"text":"x","html":"<b>x</b>"}]`,
		"form default":      `[{"type":"form","v":1,"form_id":"f","purpose":"p","status":"pending","expires_at":"2027-01-01T00:00:00Z","fields":[{"key":"email","kind":"email","label":"Email","default":"ceo@acme.example"}]}]`,
		"password kind":     `[{"type":"form","v":1,"form_id":"f","purpose":"p","status":"pending","expires_at":"2027-01-01T00:00:00Z","fields":[{"key":"pw","kind":"password","label":"Password"}]}]`,
		"not an array":      `{"type":"text","v":1,"text":"x"}`,
		"not an object":     `["text"]`,
		"bad node":          `[{"type":"text","v":1,"text":"x","nodes":[{"type":"script","text":"x"}]}]`,
		"javascript node":   `[{"type":"text","v":1,"text":"x","nodes":[{"type":"link","href":"javascript:alert(1)","children":[{"type":"text","text":"x"}]}]}]`,
		"model-written url": `[{"type":"link_card","v":1,"ref":{"kind":"help_article","id":"1"},"title":"t","url":"javascript:alert(1)"}]`,
		"too many":          `[` + strings.Repeat(`{"type":"choices","v":1,"options":["a"]},`, parts.MaxParts) + `{"type":"choices","v":1,"options":["a"]}]`,
	} {
		if _, err := parts.Unmarshal([]byte(data)); !errors.Is(err, parts.ErrInvalid) {
			t.Errorf("%s: Unmarshal = %v, want ErrInvalid", name, err)
		}
	}
	var list parts.List
	if err := json.Unmarshal([]byte(`[{"type":"diagram","v":9}]`), &list); !errors.Is(err, parts.ErrInvalid) {
		t.Errorf("List.UnmarshalJSON = %v, want ErrInvalid", err)
	}
}

// Every cap holds, in Validate and in MarshalJSON, which refuses to write a
// part that would not validate.
func TestCapsHold(t *testing.T) {
	long := func(n int) string { return strings.Repeat("é", n) }
	field := func(f parts.FormField) parts.Form {
		return parts.Form{FormID: "f", Purpose: "p", Status: parts.FormPending, ExpiresAt: expires, Fields: []parts.FormField{f}}
	}
	fields := func(n int) []parts.FormField {
		var out []parts.FormField
		for i := range n {
			out = append(out, parts.FormField{Key: "k" + strings.Repeat("x", i), Kind: parts.FieldText, Label: "L"})
		}
		return out
	}
	options := func(n int) []string {
		var out []string
		for i := range n {
			out = append(out, "option "+string(rune('a'+i)))
		}
		return out
	}
	bad := map[string]parts.Part{
		"text too long":         parts.Text{Text: long(parts.MaxText + 1)},
		"empty text":            parts.Text{Text: " \u202E "},
		"title too long":        parts.Form{FormID: "f", Title: long(parts.MaxTitle + 1), Purpose: "p", Status: parts.FormPending, ExpiresAt: expires, Fields: fields(1)},
		"purpose too long":      parts.Form{FormID: "f", Purpose: long(parts.MaxPurpose + 1), Status: parts.FormPending, ExpiresAt: expires, Fields: fields(1)},
		"no purpose":            parts.Form{FormID: "f", Status: parts.FormPending, ExpiresAt: expires, Fields: fields(1)},
		"seven fields":          parts.Form{FormID: "f", Purpose: "p", Status: parts.FormPending, ExpiresAt: expires, Fields: fields(parts.MaxFields + 1)},
		"no fields":             parts.Form{FormID: "f", Purpose: "p", Status: parts.FormPending, ExpiresAt: expires},
		"bad status":            parts.Form{FormID: "f", Purpose: "p", Status: "open", ExpiresAt: expires, Fields: fields(1)},
		"no expiry":             parts.Form{FormID: "f", Purpose: "p", Status: parts.FormPending, Fields: fields(1)},
		"form id with spaces":   parts.Form{FormID: "f 1", Purpose: "p", Status: parts.FormPending, ExpiresAt: expires, Fields: fields(1)},
		"token outside base64":  parts.Form{FormID: "f", Purpose: "p", Status: parts.FormPending, ExpiresAt: expires, Fields: fields(1), Token: "a+b/c="},
		"label too long":        field(parts.FormField{Key: "a", Kind: parts.FieldText, Label: long(parts.MaxLabel + 1)}),
		"no label":              field(parts.FormField{Key: "a", Kind: parts.FieldText}),
		"key with capitals":     field(parts.FormField{Key: "Email", Kind: parts.FieldEmail, Label: "Email"}),
		"secret kind":           field(parts.FormField{Key: "s", Kind: "secret", Label: "Secret"}),
		"thirteen options":      field(parts.FormField{Key: "a", Kind: parts.FieldSelect, Label: "A", Options: options(parts.MaxOptions + 1)}),
		"option too long":       field(parts.FormField{Key: "a", Kind: parts.FieldRadio, Label: "A", Options: []string{long(parts.MaxOption + 1)}}),
		"options on text":       field(parts.FormField{Key: "a", Kind: parts.FieldText, Label: "A", Options: []string{"x"}}),
		"select without":        field(parts.FormField{Key: "a", Kind: parts.FieldSelect, Label: "A"}),
		"seven choices":         parts.Choices{Options: options(parts.MaxChoices + 1)},
		"choice too long":       parts.Choices{Options: []string{long(parts.MaxChoice + 1)}},
		"duplicate choice":      parts.Choices{Options: []string{"Yes", "yes"}},
		"blank choice":          parts.Choices{Options: []string{"\u2066 "}},
		"card title too long":   parts.LinkCard{Ref: parts.Ref{Kind: "a", ID: "1"}, Title: long(parts.MaxTitle + 1), URL: "https://a.example"},
		"card description long": parts.LinkCard{Ref: parts.Ref{Kind: "a", ID: "1"}, Title: "t", Description: long(parts.MaxDescription + 1), URL: "https://a.example"},
		"card without ref":      parts.LinkCard{Title: "t", URL: "https://a.example"},
		"card relative url":     parts.LinkCard{Ref: parts.Ref{Kind: "a", ID: "1"}, Title: "t", URL: "/help"},
		"card credentials":      parts.LinkCard{Ref: parts.Ref{Kind: "a", ID: "1"}, Title: "t", URL: "https://acme.example@evil.example/"},
		"image without id":      parts.Image{Alt: "x"},
		"image data src":        parts.Image{MediaID: "1", Src: "data:image/svg+xml,<svg onload=alert(1)>"},
		"image protocol src":    parts.Image{MediaID: "1", Src: "//evil.example/x.png"},
		"image too wide":        parts.Image{MediaID: "1", Width: parts.MaxDimension + 1},
		"alt too long":          parts.Image{MediaID: "1", Alt: long(parts.MaxAlt + 1)},
	}
	for name, part := range bad {
		if err := part.Validate(); !errors.Is(err, parts.ErrInvalid) {
			t.Errorf("%s: Validate = %v, want ErrInvalid", name, err)
		}
		if _, err := json.Marshal(part); err == nil {
			t.Errorf("%s: MarshalJSON wrote a part that does not validate", name)
		}
	}
	for _, part := range everyType() {
		if err := part.Validate(); err != nil {
			t.Errorf("%s: %v", part.Type(), err)
		}
	}
	if got := parts.NewText(long(parts.MaxText + 10)); safetext.Len(got.Text) != parts.MaxText {
		t.Errorf("NewText kept %d runes", safetext.Len(got.Text))
	}
}

// Control and bidi-override characters are stripped from every string as it
// is written and as it is read, so no label can show one thing and say another.
func TestControlAndBidiAreStripped(t *testing.T) {
	spoof := "Pay\u202Eevil\u2066 \x00now\x1b\u200F"
	list := parts.List{
		parts.NewText("a\u202Eb"),
		parts.Form{FormID: "f", Title: spoof, Purpose: spoof, Status: parts.FormPending, ExpiresAt: expires,
			Fields: []parts.FormField{{Key: "a", Kind: parts.FieldSelect, Label: spoof, Options: []string{spoof}}}},
		parts.Choices{Options: []string{spoof}},
		parts.LinkCard{Ref: parts.Ref{Kind: "a", ID: "1"}, Title: spoof, Description: spoof, URL: "https://a.example"},
		parts.Image{MediaID: "1", Alt: spoof},
	}
	encoded, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{`\u202e`, `\u2066`, `\u0000`, `\u001b`, `\u200f`, "\u202E", "\u2066", "\u200F"} {
		if strings.Contains(strings.ToLower(string(encoded)), strings.ToLower(banned)) {
			t.Errorf("written parts carry %q: %s", banned, encoded)
		}
	}
	if !strings.Contains(string(encoded), `"Payevil now"`) {
		t.Errorf("cleaned label missing: %s", encoded)
	}
	sneaky := `[{"type":"choices","v":1,"options":["Yes\u202e"]}]`
	read, err := parts.Unmarshal([]byte(sneaky))
	if err != nil || read[0].(parts.Choices).Options[0] != "Yes" {
		t.Errorf("read = %+v, %v", read, err)
	}
}

// A diagram is refused for what could change how mermaid runs or make the
// picture act: directives, front matter, click and link bindings, href,
// call, javascript:, HTML tags; and for a type off the list or a source over
// the cap. Labels that merely mention a click or a call are fine.
func TestDiagramRefusals(t *testing.T) {
	refused := map[string]string{
		"init directive":    "%%{init: {'securityLevel': 'loose'}}%%\nflowchart TD\nA-->B",
		"later directive":   "flowchart TD\nA-->B\n%%{init: {'theme':'dark'}}%%",
		"front matter":      "---\nconfig:\n  securityLevel: loose\n---\nflowchart TD\nA-->B",
		"click":             "flowchart TD\nA-->B\nclick A \"https://evil.example\"",
		"click after ;":     "flowchart TD\nA-->B; click B callback",
		"href":              "flowchart TD\nA-->B\nclick A href \"https://evil.example\"",
		"href alone":        "flowchart TD\nA-->B\n  A href \"https://evil.example\"",
		"call":              "flowchart TD\nA-->B\n  A:::x call alert(1)",
		"link":              "classDiagram\nclass A\nlink A \"https://evil.example\"",
		"links":             "sequenceDiagram\nparticipant A\nlinks A: {\"x\": \"https://evil.example\"}",
		"javascript":        "flowchart TD\nA[javascript :alert(1)]-->B",
		"script tag":        "flowchart TD\nA[\"<script>alert(1)</script>\"]-->B",
		"img tag":           "flowchart TD\nA[\"<img src=x onerror=alert(1)>\"]-->B",
		"unknown type":      "zenuml\nA->B: hi",
		"empty":             "  \n %% only a comment",
		"too long":          "flowchart TD\n" + strings.Repeat("A-->B\n", parts.MaxDiagram/6+1),
		"directive as kind": "%%{init: {}}%%",
	}
	for name, source := range refused {
		if _, err := parts.NewDiagram(source, "alt"); !errors.Is(err, parts.ErrInvalid) {
			t.Errorf("%s: NewDiagram = %v, want ErrInvalid", name, err)
		}
	}
	allowed := []string{
		"flowchart TD\n  A[Click Save] --> B[Call support]\n  B --> C[Done]",
		"sequenceDiagram\n  Customer->>Support: calls about billing\n  Support-->>Customer: a<b<br>reply",
		"%% a comment first\ngraph LR\nA-->B",
		"pie title Plans\n  \"Free\" : 40\n  \"Pro\" : 60",
		"classDiagram\n  class Order\n  <<interface>> Order",
	}
	for _, source := range allowed {
		diagram, err := parts.NewDiagram(source, "alt")
		if err != nil {
			t.Errorf("%q: %v", source, err)
			continue
		}
		if diagram.Syntax != "mermaid" || diagram.Kind == "" {
			t.Errorf("%q = %+v", source, diagram)
		}
	}
	if err := (parts.Diagram{Syntax: "mermaid", Kind: "pie", Source: "flowchart TD\nA-->B"}).Validate(); !errors.Is(err, parts.ErrInvalid) {
		t.Errorf("a kind that does not match its source: %v", err)
	}
}

// A link card's URL, and an image's absolute src, must pass the policy the
// application set; with none, they are refused, so a tool that passed a
// model-supplied URL through finds out at once.
func TestLinkCardURLsFollowThePolicy(t *testing.T) {
	card := parts.LinkCard{Ref: parts.Ref{Kind: "help_article", ID: "1"}, Title: "Refunds", URL: "https://help.acme.example/refunds"}
	phish := card
	phish.URL = "https://acme-help.evil.example/login"
	image := parts.Image{MediaID: "1", Src: "https://cdn.evil.example/x.png"}
	ownImage := parts.Image{MediaID: "1", Src: "/media/1"}

	none := parts.NewCollector(parts.Policy{})
	if err := none.Append(card); !errors.Is(err, parts.ErrHost) {
		t.Errorf("no policy, a card: %v, want ErrHost", err)
	}
	if err := none.Append(ownImage); err != nil {
		t.Errorf("no policy, an image on the application's own host: %v", err)
	}
	listed := parts.NewCollector(parts.Policy{AllowHost: safetext.Hosts("help.acme.example")})
	if err := listed.Append(card); err != nil {
		t.Errorf("a listed host: %v", err)
	}
	if err := listed.Append(phish); !errors.Is(err, parts.ErrHost) {
		t.Errorf("an unlisted host: %v, want ErrHost", err)
	}
	if err := listed.Append(image); !errors.Is(err, parts.ErrHost) {
		t.Errorf("an image on an unlisted host: %v, want ErrHost", err)
	}
	if err := listed.Append(parts.Choices{Options: []string{"ok"}}, phish); !errors.Is(err, parts.ErrHost) || len(listed.Parts()) != 1 {
		t.Errorf("a batch with one refused part: %v, %d parts kept; want ErrHost and none of the batch", err, len(listed.Parts()))
	}
	if err := parts.NewCollector(parts.Policy{AllowHost: parts.AnyHost}).Append(phish); err != nil {
		t.Errorf("AnyHost: %v", err)
	}
	// The same policy governs links in a text part.
	text := parts.Reply("[a](https://help.acme.example/a) [b](https://evil.example/b)", parts.Policy{AllowHost: safetext.Hosts("help.acme.example")}, nil)
	if html := safetext.HTML(text[0].(parts.Text).Nodes); strings.Count(html, "<a ") != 1 || strings.Contains(html, "evil") {
		t.Errorf("text under the policy = %s", html)
	}
	if html := safetext.HTML(parts.Reply("[a](https://help.acme.example/a)", parts.Policy{}, nil)[0].(parts.Text).Nodes); strings.Contains(html, "<a ") {
		t.Errorf("text with no policy kept a link: %s", html)
	}
}

func TestCollectorBoundsAndContext(t *testing.T) {
	c := parts.NewCollector(parts.Policy{})
	ctx := parts.WithCollector(context.Background(), c)
	for i := 0; i < parts.MaxParts-1; i++ {
		if err := parts.Append(ctx, parts.Choices{Options: []string{"x"}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := parts.Append(ctx, parts.Choices{Options: []string{"x"}}); !errors.Is(err, parts.ErrTooMany) {
		t.Errorf("past MaxParts: %v", err)
	}
	if err := c.Append(nil); !errors.Is(err, parts.ErrInvalid) {
		t.Errorf("a nil part: %v", err)
	}
	if got := parts.PolicyFrom(parts.WithPolicy(context.Background(), parts.Policy{AllowHost: parts.AnyHost})); got.AllowHost == nil {
		t.Error("WithPolicy did not set the policy")
	}
}

// PlainText gives every surface without parts something to show.
func TestPlainText(t *testing.T) {
	got := parts.PlainText(everyType())
	for _, want := range []string{"Here is what I found.", "[To find your order: Email, Plan]", "Billing | Something else",
		"Refunds (https://help.acme.example/refunds)", "[The billing page]", "flowchart TD"} {
		if !strings.Contains(got, want) {
			t.Errorf("plain text lacks %q:\n%s", want, got)
		}
	}
}
