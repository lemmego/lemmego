package req

import (
	"encoding/json"
	"testing"
)

func TestJSONOptionalDistinguishesOmittedNullAndValue(t *testing.T) {
	type updateInput struct {
		Description Optional[string] `json:"description"`
	}
	for _, test := range []struct {
		name       string
		body       string
		present    bool
		null       bool
		value      string
		getPresent bool
	}{
		{name: "omitted", body: `{}`, present: false, getPresent: false},
		{name: "null", body: `{"description":null}`, present: true, null: true, getPresent: false},
		{name: "value", body: `{"description":"updated"}`, present: true, value: "updated", getPresent: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var input updateInput
			if err := json.Unmarshal([]byte(test.body), &input); err != nil {
				t.Fatal(err)
			}
			gotValue, gotPresent := input.Description.Get()
			if input.Description.Present != test.present || input.Description.Null != test.null || gotValue != test.value || gotPresent != test.getPresent {
				t.Fatalf("got %#v and Get() = (%q, %t)", input.Description, gotValue, gotPresent)
			}
		})
	}
}

func TestOptionalFormBindingTracksPresenceAndEmptyValue(t *testing.T) {
	type updateInput struct {
		Description Optional[string] `json:"description" form:"description"`
	}
	for _, test := range []struct {
		name    string
		body    string
		present bool
		value   string
	}{
		{name: "omitted", body: "title=Post", present: false},
		{name: "empty", body: "description=", present: true, value: ""},
		{name: "value", body: "description=updated", present: true, value: "updated"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var input updateInput
			if err := ParseInput(post(test.body, urlencoded), &input); err != nil {
				t.Fatal(err)
			}
			if input.Description.Present != test.present || input.Description.Value != test.value {
				t.Fatalf("got %#v", input.Description)
			}
		})
	}
}

func TestOptionalFormBindingReturnsScalarDecodeErrors(t *testing.T) {
	type updateInput struct {
		Count Optional[int] `form:"count"`
	}
	var input updateInput
	if err := ParseInput(post("count=not-a-number", urlencoded), &input); err == nil {
		t.Fatal("invalid integer was accepted")
	}
}

func TestOptionalRejectsInvalidJSONValues(t *testing.T) {
	type updateInput struct {
		Count Optional[int] `json:"count"`
	}
	var input updateInput
	if err := json.Unmarshal([]byte(`{"count":"not-a-number"}`), &input); err == nil {
		t.Fatal("string value was accepted for an integer field")
	}
}

func TestOptionalFormUnmarshalReceivesRepeatedValues(t *testing.T) {
	type updateInput struct {
		Count Optional[int] `form:"count"`
	}
	var input updateInput
	if err := ParseInput(post("count=4&count=5", urlencoded), &input); err != nil {
		t.Fatal(err)
	}
	if !input.Count.Present || input.Count.Value != 4 {
		t.Fatalf("got %#v", input.Count)
	}
}
