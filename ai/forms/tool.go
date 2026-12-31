package forms

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"lemmego.org/ai"
	"lemmego.org/ai/parts"
)

// ToolConfig configures RequestTool.
type ToolConfig struct {
	// Store keeps the forms. Required.
	Store *Store
	// Binding says, from the run's context, which tenant, conversation and
	// visitor a form is for: the application's authenticated state, never
	// the model's arguments. Required.
	Binding func(ctx context.Context) (Binding, error)
	// Policy, when set, replaces the store's for this tool: the tenant's
	// own deny words and catalogue. DefaultDenyWords apply either way.
	Policy *Policy
	// TTL is how long a form stays open; zero is the store's default.
	TTL time.Duration
	// Name is the tool's name. Default "request_info".
	Name string
	// Description is what the model is told the tool is for; the default
	// says it collects details with a form and never secrets.
	Description string
	// OnRefused, when set, hears each form the tool refused and why — a
	// denied label is worth logging as a possible prompt injection.
	OnRefused func(ctx context.Context, schema Schema, err error)
	// OnCreated, when set, hears each form the tool created, after its part
	// is appended: for linking it to the message that carries it.
	OnCreated func(ctx context.Context, form Form)
}

// DefaultToolDescription is the description RequestTool gives the model.
const DefaultToolDescription = "Show the person a short form to collect details you need, such as an email address or an order number. " +
	"Give a purpose saying why you ask, and 1 to 6 fields. Never ask for passwords, codes, card or bank details or any other secret: such forms are refused. " +
	"You cannot fill in a field. After calling this, wait for the person's answer."

// toolSchema is the JSON Schema the model is sent. It lists no default,
// value or placeholder property and forbids extra ones, and the decoder
// enforces that: a field cannot be pre-filled.
var toolSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "purpose": {"type": "string", "description": "Why you are asking, shown to the person. Up to 200 characters.", "maxLength": 200},
    "title": {"type": "string", "description": "An optional heading, up to 80 characters.", "maxLength": 80},
    "fields": {
      "type": "array", "minItems": 1, "maxItems": 6,
      "items": {
        "type": "object",
        "properties": {
          "key": {"type": "string", "description": "A short identifier: lower case letters, digits and _.", "pattern": "^[a-z][a-z0-9_]{0,39}$"},
          "kind": {"type": "string", "enum": ["text", "textarea", "email", "phone", "url", "number", "date", "select", "radio", "checkbox"]},
          "label": {"type": "string", "description": "What the field asks, up to 80 characters.", "maxLength": 80},
          "required": {"type": "boolean"},
          "options": {"type": "array", "items": {"type": "string", "maxLength": 60}, "maxItems": 12, "description": "Choices for select and radio only."},
          "min": {"type": "number", "description": "Smallest number allowed, for number only."},
          "max": {"type": "number", "description": "Largest number allowed, for number only."},
          "earliest": {"type": "string", "description": "Earliest date allowed as YYYY-MM-DD, for date only."},
          "latest": {"type": "string", "description": "Latest date allowed as YYYY-MM-DD, for date only."}
        },
        "required": ["key", "kind", "label"],
        "additionalProperties": false
      }
    }
  },
  "required": ["purpose", "fields"],
  "additionalProperties": false
}`)

// The refusals the model reads. They say what to tell the person rather
// than echoing the request back.
const (
	refusedDenied  = "Refused: this form asks for something that is never asked for here (%s). Tell the person you can't ask for that here, and do not ask for it in your reply either."
	refusedInvalid = "Refused: %s. Fix the form and call the tool again, or ask in plain words."
	refusedLimit   = "Refused: a form is already waiting for this person, or too many were sent recently. Wait for their answer, or ask in plain words."
	refusedDecode  = "Refused: the form could not be read (%s). Fields have only key, kind, label, required, options, min, max, earliest and latest; a field cannot be given a value."
)

// RequestTool is a ready-made tool that lets a model ask for details with a
// form. The model supplies a purpose and fields; the tool checks them
// against the policy, stores the form under the binding the application
// resolves from the run's context, and appends a parts.Form — the
// application's reply carries it, the model never sees it. What the model
// reads back is a sentence: the form was shown, with its ID and keys, or
// why it was refused. A refusal is a result, not an error, so the run
// continues and the model can relay it.
func RequestTool(config ToolConfig) (ai.Tool, error) {
	if config.Store == nil || config.Binding == nil {
		return ai.Tool{}, fmt.Errorf("%w: forms.RequestTool needs a Store and a Binding", ai.ErrInvalidInput)
	}
	name := config.Name
	if name == "" {
		name = "request_info"
	}
	description := config.Description
	if description == "" {
		description = DefaultToolDescription
	}
	store := config.Store
	if config.Policy != nil {
		store = store.With(*config.Policy)
	}
	return ai.NewTool(name, description, toolSchema,
		func(json.RawMessage) error { return nil },
		func(ctx context.Context, raw json.RawMessage) (string, error) {
			var schema Schema
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&schema); err != nil {
				refused(ctx, config, schema, fmt.Errorf("%w: %v", ErrInvalid, err))
				return fmt.Sprintf(refusedDecode, err), nil
			}
			binding, err := config.Binding(ctx)
			if err != nil {
				return "", fmt.Errorf("ai/forms: resolve the form's binding: %w", err)
			}
			form, token, err := store.Create(ctx, binding, schema, config.TTL)
			var refusal *Error
			switch {
			case errors.As(err, &refusal) && errors.Is(err, ErrDenied):
				refused(ctx, config, schema, err)
				return fmt.Sprintf(refusedDenied, refusal.Field+" "+refusal.Reason), nil
			case errors.As(err, &refusal):
				refused(ctx, config, schema, err)
				return fmt.Sprintf(refusedInvalid, strings.TrimSpace(refusal.Field+" "+refusal.Reason)), nil
			case errors.Is(err, ErrLimit):
				refused(ctx, config, schema, err)
				return refusedLimit, nil
			case err != nil:
				return "", err
			}
			if err := parts.Append(ctx, form.Part(token)); err != nil {
				_ = store.Cancel(ctx, form.Scope, form.ID)
				return "", fmt.Errorf("ai/forms: show the form: %w", err)
			}
			if config.OnCreated != nil {
				config.OnCreated(ctx, form)
			}
			keys := make([]string, len(form.Schema.Fields))
			for i, field := range form.Schema.Fields {
				keys[i] = field.Key
			}
			return fmt.Sprintf("Form shown to the person: id %s, fields %s. Wait for their answer; it arrives as their next message. Do not ask for these details again in your reply.",
				form.ID, strings.Join(keys, ", ")), nil
		})
}

func refused(ctx context.Context, config ToolConfig, schema Schema, err error) {
	if config.OnRefused != nil {
		config.OnRefused(ctx, schema, err)
	}
}
