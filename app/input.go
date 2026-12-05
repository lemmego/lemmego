package app

import "fmt"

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
// implements RequestInputValidator.
func (b *InputBinder) Validate[T any]() (T, error) {
	var input T
	if b == nil || b.context == nil {
		return input, fmt.Errorf("app: cannot validate input without a request context")
	}
	validator, ok := any(&input).(RequestInputValidator)
	if !ok {
		return input, fmt.Errorf("app: input type %T must implement RequestInputValidator", &input)
	}
	if err := b.context.ParseInput(&input); err != nil {
		return input, err
	}
	if err := validator.Validate(b.context); err != nil {
		return input, err
	}

	return input, nil
}
