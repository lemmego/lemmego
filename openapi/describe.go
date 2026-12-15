package openapi

import (
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Spec describes one operation beyond what its route says: what it is for,
// what it takes and what it answers. Go handlers don't declare their bodies,
// so you describe them here, next to the routes:
//
//	openapi.Describe("GET /api/v1/posts", openapi.Spec{
//		Summary:  "List posts",
//		Query:    []openapi.Param{{Name: "page", Type: "integer", Description: "Page number, from 1"}},
//		Response: PostList{},
//	})
//
// Request and Response are Go values whose types become JSON Schemas, read
// from their json tags; a `doc:"..."` tag describes a field.
type Spec struct {
	Summary     string
	Description string
	// Query are the query string parameters.
	Query []Param
	// Request is the body's type, sent as JSON.
	Request any
	// Response is the success body's type.
	Response any
	// Status is the success status: 200 when zero.
	Status int
	// AlsoStatus are other success statuses answering the same body, as an
	// upsert answers 201 or 200.
	AlsoStatus []int
	// ErrorBody is the type of every error response's body.
	ErrorBody any
	// Errors are the error statuses it can answer, with what each means.
	Errors map[int]string
	// Example is a success body to show, as it would be encoded.
	Example any
}

// Param is a query string parameter.
type Param struct {
	Name        string
	Description string
	// Type is a JSON Schema type: string, integer, number or boolean.
	// String when empty.
	Type     string
	Required bool
}

var specs struct {
	sync.RWMutex
	byRoute map[string]Spec
}

// Describe registers what a route's operation is, by "METHOD path" as the
// route was registered: "GET /api/v1/posts/{post}". Registering a route
// again replaces its description.
func Describe(route string, spec Spec) {
	specs.Lock()
	defer specs.Unlock()
	if specs.byRoute == nil {
		specs.byRoute = map[string]Spec{}
	}
	method, path, _ := strings.Cut(strings.TrimSpace(route), " ")
	specs.byRoute[strings.ToUpper(method)+" "+strings.TrimSpace(path)] = spec
}

// Described is whether a route has a description: a test can require every
// route of an API to have one.
func Described(method, path string) bool {
	specs.RLock()
	defer specs.RUnlock()
	_, ok := specs.byRoute[strings.ToUpper(method)+" "+path]
	return ok
}

func described(method, path string) (Spec, bool) {
	specs.RLock()
	defer specs.RUnlock()
	spec, ok := specs.byRoute[strings.ToUpper(method)+" "+path]
	return spec, ok
}

func jsonContent(schema map[string]any, example any) map[string]any {
	media := map[string]any{"schema": schema}
	if example != nil {
		media["example"] = example
	}
	return map[string]any{"application/json": media}
}

// apply adds a route's description to its operation.
func (op *Operation) apply(spec Spec) {
	if spec.Summary != "" {
		op.Summary = spec.Summary
	}
	op.Description = spec.Description
	for _, param := range spec.Query {
		kind := param.Type
		if kind == "" {
			kind = "string"
		}
		op.Parameters = append(op.Parameters, Parameter{Name: param.Name, In: "query", Required: param.Required,
			Description: param.Description, Schema: Schema{Type: kind}})
	}
	if spec.Request != nil {
		op.RequestBody = map[string]any{"required": true, "content": jsonContent(SchemaOf(spec.Request), nil)}
	}
	status := spec.Status
	if status == 0 {
		status = 200
	}
	success := Response{Description: "OK"}
	if status == 201 {
		success.Description = "Created"
	}
	if spec.Response != nil || spec.Example != nil {
		schema := map[string]any{}
		if spec.Response != nil {
			schema = SchemaOf(spec.Response)
		}
		success.Content = jsonContent(schema, spec.Example)
	}
	op.Responses = map[string]Response{strconv.Itoa(status): success}
	for _, also := range spec.AlsoStatus {
		alternative := success
		alternative.Description = http.StatusText(also)
		op.Responses[strconv.Itoa(also)] = alternative
	}
	codes := make([]int, 0, len(spec.Errors))
	for code := range spec.Errors {
		codes = append(codes, code)
	}
	sort.Ints(codes)
	for _, code := range codes {
		failure := Response{Description: spec.Errors[code]}
		if spec.ErrorBody != nil {
			failure.Content = jsonContent(SchemaOf(spec.ErrorBody), nil)
		}
		op.Responses[strconv.Itoa(code)] = failure
	}
}

var timeType = reflect.TypeOf(time.Time{})

// SchemaOf is the JSON Schema of a Go value's type, as encoding/json would
// encode it: a struct's exported fields by their json names, "-" left out,
// omitempty fields optional, pointers nullable, time.Time a date-time
// string. A `doc:"..."` tag becomes the field's description.
func SchemaOf(value any) map[string]any {
	return schemaOf(reflect.TypeOf(value), map[reflect.Type]bool{})
}

func schemaOf(t reflect.Type, seen map[reflect.Type]bool) map[string]any {
	if t == nil {
		return map[string]any{}
	}
	nullable := false
	for t.Kind() == reflect.Pointer {
		t, nullable = t.Elem(), true
	}
	schema := map[string]any{}
	switch {
	case t == timeType:
		schema["type"], schema["format"] = "string", "date-time"
	case t.Kind() == reflect.Struct:
		if seen[t] {
			return map[string]any{"type": "object"}
		}
		seen[t] = true
		properties, required := map[string]any{}, []string{}
		structFields(t, seen, properties, &required)
		delete(seen, t)
		schema["type"], schema["properties"] = "object", properties
		if len(required) > 0 {
			sort.Strings(required)
			schema["required"] = required
		}
	case t.Kind() == reflect.Slice || t.Kind() == reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			schema["type"], schema["format"] = "string", "byte"
		} else {
			schema["type"], schema["items"] = "array", schemaOf(t.Elem(), seen)
		}
	case t.Kind() == reflect.Map:
		schema["type"], schema["additionalProperties"] = "object", schemaOf(t.Elem(), seen)
	case t.Kind() == reflect.Bool:
		schema["type"] = "boolean"
	case t.Kind() >= reflect.Int && t.Kind() <= reflect.Uint64:
		schema["type"] = "integer"
	case t.Kind() == reflect.Float32 || t.Kind() == reflect.Float64:
		schema["type"] = "number"
	case t.Kind() == reflect.String:
		schema["type"] = "string"
	}
	if nullable && schema["type"] != nil {
		schema["type"] = []any{schema["type"], "null"}
	}
	return schema
}

func structFields(t reflect.Type, seen map[reflect.Type]bool, properties map[string]any, required *[]string) {
	for i := range t.NumField() {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		name, options, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if field.Anonymous && name == "" {
			embedded := field.Type
			for embedded.Kind() == reflect.Pointer {
				embedded = embedded.Elem()
			}
			if embedded.Kind() == reflect.Struct {
				structFields(embedded, seen, properties, required)
				continue
			}
		}
		if name == "" {
			name = field.Name
		}
		property := schemaOf(field.Type, seen)
		if doc := field.Tag.Get("doc"); doc != "" {
			property["description"] = doc
		}
		properties[name] = property
		// encoding/json writes every field without omitempty, a nil
		// pointer as null: present, so required (and nullable).
		if !strings.Contains(options, "omitempty") {
			*required = append(*required, name)
		}
	}
}
