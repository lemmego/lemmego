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

type audited struct {
	CreatedBy string `json:"created_by"`
}

type withEmbedded struct {
	audited
	Title string `json:"title"`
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
	has := map[string]bool{}
	for _, name := range required {
		has[name] = true
	}
	if has["tags"] || !has["note"] {
		t.Errorf("required = %v; want note (a pointer, always written, maybe null) and not tags (omitempty)", required)
	}
	owner := properties["owner"].(map[string]any)
	if owner["properties"].(map[string]any)["name"] == nil {
		t.Errorf("a nested struct = %v", owner)
	}
}

// An upsert's other success status answers the same body, and errors
// carry their body's schema.
func TestAlsoStatusAndErrorBodies(t *testing.T) {
	type problem struct {
		Message string `json:"message"`
	}
	Describe("PUT /api/v1/widgets", Spec{Response: widget{}, AlsoStatus: []int{201}, ErrorBody: problem{}, Errors: map[int]string{422: "Invalid"}})
	doc := Build(Info{Title: "T", Version: "1"}, []app.RouteInfo{{Method: "PUT", Path: "/api/v1/widgets", Handler: "WidgetUpdateHandler"}}, "/api")
	op := doc.Paths["/api/v1/widgets"]["put"]
	if op.Responses["201"].Content == nil || op.Responses["200"].Content == nil {
		t.Errorf("200 and 201 should both carry the body: %+v", op.Responses)
	}
	if op.Responses["422"].Content == nil {
		t.Error("the error has no body schema")
	}
}

// An unexported struct embedded without a tag promotes its exported fields,
// as encoding/json does; a 204's description is its own status text.
func TestEmbeddedFieldsAndStatusText(t *testing.T) {
	properties := SchemaOf(withEmbedded{})["properties"].(map[string]any)
	if properties["created_by"] == nil || properties["title"] == nil {
		t.Errorf("properties = %v; want the embedded created_by and title", properties)
	}
	Describe("DELETE /api/v1/widgets/{widget}", Spec{Status: 204})
	doc := Build(Info{Title: "T", Version: "1"}, []app.RouteInfo{{Method: "DELETE", Path: "/api/v1/widgets/{widget}", Handler: "WidgetDeleteHandler"}}, "/api")
	if got := doc.Paths["/api/v1/widgets/{widget}"]["delete"].Responses["204"].Description; got != "No Content" {
		t.Errorf("204 description = %q", got)
	}
}
