package req

import (
	"bytes"
	"encoding/json"
	"reflect"
)

// FormUnmarshaler can bind a form field that needs semantics beyond ordinary
// scalar assignment. The values are those submitted for the named field.
type FormUnmarshaler interface {
	UnmarshalForm([]string) error
}

// Optional records whether a request field was supplied, whether it was
// explicitly null, and its decoded value. Use it for partial updates where an
// omitted field must leave stored data unchanged while null clears it.
//
// Optional is an input-binding type. It implements JSON and form decoding;
// its exported fields make the three states available to validation and
// service code.
type Optional[T any] struct {
	Value   T
	Present bool
	Null    bool
}

// UnmarshalJSON marks the field present and distinguishes null from a value.
func (o *Optional[T]) UnmarshalJSON(data []byte) error {
	*o = Optional[T]{Present: true}
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		o.Null = true
		return nil
	}
	return json.Unmarshal(data, &o.Value)
}

// UnmarshalForm records a supplied form value using the same scalar rules as
// the request form binder.
func (o *Optional[T]) UnmarshalForm(values []string) error {
	*o = Optional[T]{Present: true}
	return setField(reflect.ValueOf(&o.Value).Elem(), values)
}

// Get returns the decoded value and whether it was supplied as a non-null
// value.
func (o Optional[T]) Get() (T, bool) {
	return o.Value, o.Present && !o.Null
}
