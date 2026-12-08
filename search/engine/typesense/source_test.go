package typesense

import (
	"errors"
	"testing"

	"lemmego.org/search"
)

func TestSourceMetadataAndValidation(t *testing.T) {
	source := Source{Collection: "workers", QueryBy: []string{"name", "badge_id"}, AtIndexTime: true}
	if source.SourceName() != "workers" || source.SourceLabel() != "workers" {
		t.Fatalf("source identity = %q, %q", source.SourceName(), source.SourceLabel())
	}
	source.Label = "Field workers"
	if source.SourceLabel() != "Field workers" {
		t.Errorf("explicit label = %q", source.SourceLabel())
	}
	if err := source.validate(); err != nil {
		t.Fatalf("valid source rejected: %v", err)
	}
	for _, tc := range []struct {
		name   string
		source Source
	}{
		{"bad collection", Source{Collection: "bad name", QueryBy: []string{"name"}}},
		{"bad query field", Source{Collection: "workers", QueryBy: []string{"bad field"}}},
		{"no query fields", Source{Collection: "workers"}},
		{"spaced query field", Source{Collection: "workers", QueryBy: []string{" name "}}},
		{"bad key", Source{Collection: "workers", Key: "worker_id", QueryBy: []string{"name"}}},
		{"bad snippet field", Source{Collection: "workers", QueryBy: []string{"name"}, Snippet: []string{"bad-field"}}},
		{"bad filterable field", Source{Collection: "workers", QueryBy: []string{"name"}, Filterable: []string{"bad-field"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.source.validate(); err == nil {
				t.Fatal("invalid source was accepted")
			}
		})
	}
}

func TestSourceVisibilityAndFilterRendering(t *testing.T) {
	source := Source{
		Collection: "workers", QueryBy: []string{"name"}, Filter: []string{"  archived:=false  "},
		OwnerAttribute: "owner_id", PublicAttribute: "is_public", Filterable: []string{"owner_id", "is_public", "status"},
	}
	if visibility := source.Visibility(); visibility.Filter != "(archived:=false) && (is_public:=true || owner_id:=`{{viewer}}`)" {
		t.Fatalf("declared visibility = %+v", visibility)
	}
	filter, none, err := source.filter("user-7", []search.Filter{{Field: "status", Op: search.OpEq, Values: []any{"active"}}})
	if err != nil || none || filter != "(archived:=false) && (is_public:=true || owner_id:=`user-7`) && status:=`active`" {
		t.Fatalf("owner filter = %q, none=%v, err=%v", filter, none, err)
	}
	filter, none, err = source.filter(nil, nil)
	if err != nil || none || filter != "(archived:=false) && (is_public:=true)" {
		t.Fatalf("anonymous public filter = %q, none=%v, err=%v", filter, none, err)
	}
	private := Source{Collection: "private", OwnerAttribute: "owner_id"}
	if _, none, err := private.filter(nil, nil); err != nil || !none {
		t.Fatalf("anonymous owner-only source: none=%v err=%v", none, err)
	}
	if _, _, err := (Source{Collection: "empty"}).filter(nil, nil); !errors.Is(err, search.ErrVisibilityUnenforceable) {
		t.Errorf("empty filter error = %v", err)
	}
	if _, _, err := (Source{Collection: "bad-owner", OwnerAttribute: "owner_id"}).filter(struct{}{}, nil); !errors.Is(err, search.ErrBadViewer) {
		t.Errorf("unsupported viewer error = %v", err)
	}
}

func TestSourceRendersEverySupportedFilterOperator(t *testing.T) {
	source := Source{Collection: "workers", Filterable: []string{"age", "status"}}
	for _, tc := range []struct {
		op    search.FilterOp
		value []any
		want  string
	}{
		{search.OpEq, []any{int64(7)}, "age:=7"},
		{search.OpNe, []any{true}, "age:!=true"},
		{search.OpLt, []any{float64(1.5)}, "age:<1.5"},
		{search.OpLte, []any{uint(4)}, "age:<=4"},
		{search.OpGt, []any{int8(2)}, "age:>2"},
		{search.OpGte, []any{[]byte("north")}, "age:>=`north`"},
		{search.OpIn, []any{"active", "pending"}, "status:=[`active`, `pending`]"},
		{search.OpNotIn, []any{uint8(1), uint64(2)}, "age:!=[1, 2]"},
	} {
		field := "age"
		if tc.op == search.OpIn {
			field = "status"
		}
		got, err := source.clause(search.Filter{Field: field, Op: tc.op, Values: tc.value})
		if err != nil || got != tc.want {
			t.Errorf("clause(%s) = %q, %v; want %q", tc.op, got, err, tc.want)
		}
	}
	for _, invalid := range []search.Filter{
		{Field: "unknown", Op: search.OpEq, Values: []any{"x"}},
		{Field: "status", Op: search.OpEq},
		{Field: "status", Op: search.FilterOp(99), Values: []any{"x"}},
		{Field: "status", Op: search.OpIn},
		{Field: "status", Op: search.OpEq, Values: []any{struct{}{}}},
	} {
		if _, err := source.clause(invalid); err == nil {
			t.Errorf("clause accepted invalid filter %+v", invalid)
		}
	}
}

func TestFilterLiteralsEscapeOnlyDocumentedSafeValues(t *testing.T) {
	for _, tc := range []struct {
		value any
		want  string
	}{
		{false, "false"}, {float32(1.25), "1.25"}, {float64(-2), "-2"}, {int(1), "1"}, {int16(2), "2"},
		{int32(3), "3"}, {int64(4), "4"}, {uint(5), "5"}, {uint16(6), "6"}, {uint32(7), "7"}, {uint64(8), "8"},
		{"plain", "`plain`"}, {[]byte("bytes"), "`bytes`"},
	} {
		got, err := literal(tc.value)
		if err != nil || got != tc.want {
			t.Errorf("literal(%T) = %q, %v; want %q", tc.value, got, err, tc.want)
		}
	}
	for _, value := range []any{"has`tick", "has\\slash", "line\nbreak", struct{}{}, nil} {
		if _, err := literal(value); err == nil {
			t.Errorf("literal(%#v) accepted unsafe value", value)
		}
	}
}
