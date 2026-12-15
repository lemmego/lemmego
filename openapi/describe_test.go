package openapi

import (
	"testing"
	"time"

	"lemmego.org/app"
)

type widget struct {
	ID       string     `json:"id" doc:"The widget's id"`
	Count    int        `json:"count"`
	Note     *string    `json:"note"`
	Tags     []string   `json:"tags,omitempty"`
	Created  time.Time  `json:"created_at"`
	Internal string     `json:"-"`
	Owner    *widgetRef `json:"owner"`
}

type widgetRef struct {
	Name string `json:"name"`
}

// A described route's operation says what it takes and answers, with
// schemas read from Go types; an undescribed one keeps what its route says.
func TestDescribedOperations(t *testing.T) {
	Describe("POST /api/v1/widgets", Spec{
		Summary: "Create a widget", Description: "Makes one.",
		Query:   []Param{{Name: "dry_run", Type: "boolean", Description: "Validate only"}},
		Request: widgetRef{}, Response: widget{}, Status: 201,
		Errors: map[int]string{422: "Invalid", 401: "No key"},
	})
	doc := Build(Info{Title: "T", Version: "1"}, []app.RouteInfo{
		{Method: "POST", Path: "/api/v1/widgets", Handler: "WidgetStoreHandler"},
		{Method: "GET", Path: "/api/v1/widgets", Handler: "WidgetIndexHandler"},
	}, "/api")
	op := doc.Paths["/api/v1/widgets"]["post"]
	if op.Summary != "Create a widget" || op.Description != "Makes one." || len(op.Parameters) != 1 || op.Parameters[0].Schema.Type != "boolean" {
		t.Fatalf("operation = %+v", op)
	}
	if _, ok := op.Responses["201"]; !ok || op.Responses["422"].Description != "Invalid" || op.RequestBody == nil {
		t.Errorf("responses = %+v, body = %v", op.Responses, op.RequestBody)
	}
	if plain := doc.Paths["/api/v1/widgets"]["get"]; plain.Summary != "Widget index" {
		t.Errorf("an undescribed route's summary = %q", plain.Summary)
	}
	if !Described("POST", "/api/v1/widgets") || Described("GET", "/api/v1/widgets") {
		t.Error("Described disagrees with what was registered")
	}

	schema := SchemaOf(widget{})
	properties := schema["properties"].(map[string]any)
	if _, leaked := properties["Internal"]; leaked || properties["-"] != nil {
		t.Error("a json:\"-\" field is in the schema")
	}
	if properties["id"].(map[string]any)["description"] != "The widget's id" {
		t.Error("the doc tag is not the field's description")
	}
	if created := properties["created_at"].(map[string]any); created["format"] != "date-time" {
		t.Errorf("time.Time = %v", created)
	}
	if note := properties["note"].(map[string]any)["type"].([]any); note[1] != "null" {
		t.Errorf("a pointer field isn't nullable: %v", note)
	}
	required := schema["required"].([]string)
	for _, name := range required {
		if name == "tags" || name == "note" {
			t.Errorf("%s is required, though omitempty or a pointer", name)
		}
	}
	owner := properties["owner"].(map[string]any)
	if owner["properties"].(map[string]any)["name"] == nil {
		t.Errorf("a nested struct = %v", owner)
	}
}
