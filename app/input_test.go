package app

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type binderTestInput struct {
	Name string `json:"name"`
	ctx  Context
}

func (i *binderTestInput) Validate(c Context) error {
	i.ctx = c
	return nil
}

func TestInputBinderValidateParsesAndValidatesTypedInput(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"Ada"}`))
	request.Header.Set("Content-Type", "application/json")
	context := NewContext(nil, httptest.NewRecorder(), request)

	input, err := context.Inputs().Validate[binderTestInput]()
	if err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if input.Name != "Ada" {
		t.Fatalf("Validate() input.Name = %q, want Ada", input.Name)
	}
	if input.ctx != context {
		t.Fatal("Validate() did not pass the request context to the input validator")
	}
}

func TestInputBinderValidateReturnsParseError(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{"))
	request.Header.Set("Content-Type", "application/json")
	context := NewContext(nil, httptest.NewRecorder(), request)

	if _, err := context.Inputs().Validate[binderTestInput](); err == nil {
		t.Fatal("Validate() accepted malformed JSON")
	}
}

func TestInputBinderValidateReturnsValidationError(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"Ada"}`))
	request.Header.Set("Content-Type", "application/json")
	context := NewContext(nil, httptest.NewRecorder(), request)

	input, err := context.Inputs().Validate[binderTestInputWithError]()
	if !errors.Is(err, errInputBinderValidation) {
		t.Fatalf("Validate() error = %v, want %v", err, errInputBinderValidation)
	}
	if input.Name != "Ada" {
		t.Fatalf("Validate() input.Name = %q, want parsed value Ada", input.Name)
	}
}

type binderTestInputWithError struct {
	Name string `json:"name"`
}

var errInputBinderValidation = errors.New("invalid input")

func (i *binderTestInputWithError) Validate(Context) error { return errInputBinderValidation }

func TestInputBinderValidateRejectsTypeWithoutValidator(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{}`))
	request.Header.Set("Content-Type", "application/json")
	context := NewContext(nil, httptest.NewRecorder(), request)

	if _, err := context.Inputs().Validate[struct{}](); err == nil {
		t.Fatal("Validate() accepted an input type without RequestInputValidator")
	}
}

func TestInputBinderValidateRejectsMissingContext(t *testing.T) {
	var binder *InputBinder
	if _, err := binder.Validate[binderTestInput](); err == nil {
		t.Fatal("Validate() accepted a nil binder")
	}
	if _, err := (&InputBinder{}).Validate[binderTestInput](); err == nil {
		t.Fatal("Validate() accepted a binder without a request context")
	}
}
