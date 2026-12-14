// Package genkitadapter translates Genkit internals at Lemmego provider
// adapter boundaries. It is internal so Genkit types never become part of the
// public Lemmego AI API.
package genkitadapter

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	genkitai "github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
	"lemmego.org/ai"
)

func Generate(ctx context.Context, engine *genkit.Genkit, request ai.Request, model genkitai.ModelRef, onText func(string) error) (ai.Response, error) {
	options := []genkitai.GenerateOption{genkitai.WithModel(model)}
	if request.Instructions != "" {
		options = append(options, genkitai.WithSystem(request.Instructions))
	}
	messages, err := Messages(request.Messages)
	if err != nil {
		return ai.Response{}, err
	}
	if len(messages) > 0 {
		options = append(options, genkitai.WithMessages(messages...))
	}
	if len(request.Tools) > 0 {
		tools, err := Tools(request.Tools)
		if err != nil {
			return ai.Response{}, err
		}
		options = append(options, genkitai.WithTools(tools...), genkitai.WithReturnToolRequests(true))
	}
	if request.Output != nil {
		var schema map[string]any
		if err := json.Unmarshal(request.Output.Schema, &schema); err != nil || schema == nil {
			return ai.Response{}, fmt.Errorf("%w: structured output schema must be a JSON object", ai.ErrInvalidInput)
		}
		options = append(options, genkitai.WithOutputSchema(schema))
	}
	var streamed strings.Builder
	if onText != nil {
		options = append(options, genkitai.WithStreaming(func(_ context.Context, chunk *genkitai.ModelResponseChunk) error {
			text := chunk.Text()
			if text == "" {
				return nil
			}
			streamed.WriteString(text)
			return onText(text)
		}))
	}
	generated, err := genkit.Generate(ctx, engine, options...)
	if err != nil {
		return ai.Response{}, err
	}
	content := generated.Text()
	if onText != nil {
		content = streamed.String()
	}
	response := ai.Response{Model: request.Model, Content: content, StopReason: string(generated.FinishReason)}
	if generated.Usage != nil {
		response.Usage = ai.Usage{InputTokens: generated.Usage.InputTokens, OutputTokens: generated.Usage.OutputTokens}
	}
	for _, part := range generated.ToolRequests() {
		if part == nil || part.ToolRequest == nil {
			continue
		}
		arguments, err := json.Marshal(part.ToolRequest.Input)
		if err != nil {
			return ai.Response{}, fmt.Errorf("ai: encode tool arguments: %w", err)
		}
		response.ToolCalls = append(response.ToolCalls, ai.ToolCall{ID: part.ToolRequest.Ref, Name: part.ToolRequest.Name, Arguments: arguments})
	}
	return response, nil
}

func Messages(messages []ai.Message) ([]*genkitai.Message, error) {
	toolNames := make(map[string]string)
	result := make([]*genkitai.Message, 0, len(messages))
	for _, message := range messages {
		parts := make([]*genkitai.Part, 0, len(message.ContentParts)+len(message.ToolCalls)+1)
		if message.Content != "" {
			parts = append(parts, genkitai.NewTextPart(message.Content))
		}
		for _, part := range message.ContentParts {
			if err := part.Validate(); err != nil {
				return nil, err
			}
			if part.Type == ai.ContentText {
				parts = append(parts, genkitai.NewTextPart(part.Text))
				continue
			}
			if part.Type != ai.ContentImage {
				return nil, fmt.Errorf("%w: Genkit adapter has no %q content mapping", ai.ErrUnsupportedCapability, part.Type)
			}
			contents := part.Media.URL
			if contents == "" {
				contents = "data:" + part.Media.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(part.Media.Data)
			}
			parts = append(parts, genkitai.NewMediaPart(part.Media.MIMEType, contents))
		}
		role := genkitai.Role(message.Role)
		switch message.Role {
		case ai.RoleUser:
			role = genkitai.RoleUser
		case ai.RoleAssistant:
			role = genkitai.RoleModel
			for _, call := range message.ToolCalls {
				if call.ID == "" || call.Name == "" || len(call.Arguments) == 0 {
					return nil, fmt.Errorf("%w: prior tool calls need an id, name, and arguments", ai.ErrInvalidInput)
				}
				var input any
				if err := json.Unmarshal(call.Arguments, &input); err != nil {
					return nil, fmt.Errorf("ai: parse prior tool call %q: %w", call.Name, err)
				}
				parts = append(parts, genkitai.NewToolRequestPart(&genkitai.ToolRequest{Name: call.Name, Ref: call.ID, Input: input}))
				toolNames[call.ID] = call.Name
			}
		case ai.RoleTool:
			if message.ToolCallID == "" {
				return nil, fmt.Errorf("%w: tool response is missing its call id", ai.ErrInvalidInput)
			}
			role = genkitai.RoleTool
			parts = []*genkitai.Part{genkitai.NewToolResponsePart(&genkitai.ToolResponse{Name: toolNames[message.ToolCallID], Ref: message.ToolCallID, Output: message.Content})}
		default:
			return nil, fmt.Errorf("%w: unsupported message role %q", ai.ErrInvalidInput, message.Role)
		}
		result = append(result, genkitai.NewMessage(role, nil, parts...))
	}
	return result, nil
}

// maxStrictTools is the most strict tools Anthropic accepts in one request; it
// refuses the whole request past it. Tools strictly decode their own
// arguments, so a request over the limit is sent with none strict rather than
// with an arbitrary twenty.
const maxStrictTools = 20

func Tools(tools []ai.Tool) ([]genkitai.ToolRef, error) {
	strict := len(tools) <= maxStrictTools
	result := make([]genkitai.ToolRef, 0, len(tools))
	for _, tool := range tools {
		var schema map[string]any
		if err := json.Unmarshal(tool.Parameters(), &schema); err != nil || schema == nil {
			return nil, fmt.Errorf("%w: tool %q schema must be a JSON object", ai.ErrInvalidInput, tool.Name())
		}
		dispatch := genkitai.NewTool[any, any](tool.Name(), tool.Description(), func(*genkitai.ToolContext, any) (any, error) {
			return nil, fmt.Errorf("ai: tool execution belongs to the Lemmego client")
		}, genkitai.WithInputSchema(schema), genkitai.WithStrictSchema(strict))
		result = append(result, dispatch)
	}
	return result, nil
}
