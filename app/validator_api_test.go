package app

import (
	"testing"
	"time"
)

func TestValidatorFieldAccessorsAndRequiredKinds(t *testing.T) {
	v := NewValidator()
	f := v.Field("name", "Ada")
	if f.Name() != "name" || f.Value() != "Ada" {
		t.Fatalf("field accessors = %q, %v", f.Name(), f.Value())
	}
	if f.SetValue("Grace") != f || f.Value() != "Grace" {
		t.Fatal("SetValue did not update and return the field")
	}

	var nilPointer *string
	for _, value := range []any{nil, "", int(0), int8(0), int16(0), int32(0), int64(0), uint(0), uint8(0), uint16(0), uint32(0), uint64(0), float32(0), float64(0), false, nilPointer, []string(nil)} {
		v := NewValidator()
		v.Field("required", value).Required()
		if v.IsValid() {
			t.Errorf("Required accepted zero value %#v (%T)", value, value)
		}
	}
	for _, value := range []any{"value", 1, uint(1), 1.0, true, []string{"item"}} {
		v := NewValidator()
		v.Field("required", value).Required()
		if !v.IsValid() {
			t.Errorf("Required rejected non-empty value %#v", value)
		}
	}
}

func TestValidatorAdditionalScalarRules(t *testing.T) {
	tests := []struct {
		name  string
		value any
		rule  func(*vField) *vField
	}{
		{"equals", "different", func(f *vField) *vField { return f.Equals("expected") }},
		{"alpha numeric", "abc!", func(f *vField) *vField { return f.AlphaNumeric() }},
		{"boolean string", "yes", func(f *vField) *vField { return f.Boolean() }},
		{"boolean integer", 2, func(f *vField) *vField { return f.Boolean() }},
		{"boolean type", 2.0, func(f *vField) *vField { return f.Boolean() }},
		{"after date", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), func(f *vField) *vField { return f.AfterDate(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) }},
		{"before date", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), func(f *vField) *vField { return f.BeforeDate(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) }},
		{"ends with", "filename.txt", func(f *vField) *vField { return f.EndsWith(".png") }},
		{"contains", "hello world", func(f *vField) *vField { return f.Contains("absent") }},
		{"ascii", "café", func(f *vField) *vField { return f.Ascii() }},
		{"mac address", "not-a-mac", func(f *vField) *vField { return f.MacAddress() }},
		{"ulid", "bad-ulid", func(f *vField) *vField { return f.ULID() }},
		{"distinct", []any{"one", "one"}, func(f *vField) *vField { return f.Distinct() }},
		{"filled string", "", func(f *vField) *vField { return f.Filled() }},
		{"filled slice", []any{}, func(f *vField) *vField { return f.Filled() }},
		{"filled map", map[string]any{}, func(f *vField) *vField { return f.Filled() }},
		{"filled nil", nil, func(f *vField) *vField { return f.Filled() }},
		{"hex color", "#xyz", func(f *vField) *vField { return f.HexColor() }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := NewValidator()
			tt.rule(v.Field(tt.name, tt.value))
			if v.IsValid() {
				t.Errorf("%s accepted %v", tt.name, tt.value)
			}
		})
	}
}

func TestValidatorAdditionalScalarRulesAcceptValidValues(t *testing.T) {
	date := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	v := NewValidator()
	v.Field("equals", "same").Equals("same")
	v.Field("alpha_numeric", "abc123").AlphaNumeric()
	v.Field("boolean", "TRUE").Boolean()
	v.Field("after", date.Add(time.Hour)).AfterDate(date)
	v.Field("before", date.Add(-time.Hour)).BeforeDate(date)
	v.Field("suffix", "file.txt").EndsWith(".txt")
	v.Field("contains", "hello world").Contains("world")
	v.Field("ascii", "hello").Ascii()
	v.Field("mac", "00:11:22:33:44:55").MacAddress()
	v.Field("ulid", "01ARZ3NDEKTSV4RRFFQ69G5FAV").ULID()
	v.Field("distinct", []any{"one", "two"}).Distinct()
	v.Field("filled", map[string]any{"key": "value"}).Filled()
	v.Field("color", "#abc").HexColor()
	if err := v.Validate(); err != nil {
		t.Fatalf("valid scalar rules returned %v", err)
	}
}
