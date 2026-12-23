package app

import (
	"fmt"

	"lemmego.org/req"
)

// RequestInputValidator validates a request input after it has been parsed.
// The request context is passed in so input structs do not need to retain it.
type RequestInputValidator interface {
	// Validate checks the parsed input using services and translation from c.
	Validate(Context) error
}

// InputBinder binds and validates request input for one request context.
// Obtain it from Context.Inputs.
type InputBinder struct {
	context Context
}

// Validate parses the request into T, validates it with the current request
// context, and returns the typed input. T must be a struct whose pointer
// implements RequestInputValidator — Validate(app.Context) error — or
// req.Validator, a Validate() error that needs no request.
func (b *InputBinder) Validate[T any]() (T, error) {
	var input T
	if b == nil || b.context == nil {
		return input, fmt.Errorf("app: cannot validate input without a request context")
	}
	var validate func() error
	switch v := any(&input).(type) {
	case RequestInputValidator:
		validate = func() error { return v.Validate(b.context) }
	case req.Validator:
		validate = v.Validate
	default:
		return input, fmt.Errorf("app: input type %T must implement RequestInputValidator", &input)
	}
	if err := b.context.ParseInput(&input); err != nil {
		return input, err
	}
	if err := validate(); err != nil {
		return input, err
	}

	return input, nil
}
