// Package mcp adapts tools from a connected Model Context Protocol session to
// Lemmego's provider-neutral typed tool interface.
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"lemmego.org/ai"
)

const MaxToolResultBytes = 1 << 20

// Session is the subset of an MCP client session needed to discover and call
// remote tools. *mcp.ClientSession satisfies this interface.
type Session interface {
	Tools(context.Context, *sdk.ListToolsParams) iter.Seq2[*sdk.Tool, error]
	CallTool(context.Context, *sdk.CallToolParams) (*sdk.CallToolResult, error)
}

type options struct {
	namePrefix      string
	requireApproval bool
}

// Option configures how remote MCP tools are exposed to an agent.
type Option func(*options) error

// WithNamePrefix adds a normalized prefix to each remote tool name. Use it
// when an agent combines tools from several MCP servers.
func WithNamePrefix(prefix string) Option {
	return func(config *options) error {
		if strings.TrimSpace(prefix) == "" {
			return fmt.Errorf("%w: MCP tool name prefix cannot be empty", ai.ErrInvalidInput)
		}
		config.namePrefix = normalizeName(prefix)
		if config.namePrefix == "" {
			return fmt.Errorf("%w: MCP tool name prefix has no usable characters", ai.ErrInvalidInput)
		}
		return nil
	}
}

// AllowAutomaticExecution allows the model to call remote MCP tools without
// an approval pause. By default every remote MCP tool requires approval.
func AllowAutomaticExecution() Option {
	return func(config *options) error {
		config.requireApproval = false
		return nil
	}
}

// Tools discovers tools from session and wraps them as Lemmego tools. Remote
// tools require explicit approval by default because their effects are owned
// by another server and cannot be inferred locally.
func Tools(ctx context.Context, session Session, opts ...Option) ([]ai.Tool, error) {
	if ctx == nil || session == nil {
		return nil, fmt.Errorf("%w: context and MCP session are required", ai.ErrInvalidInput)
	}
	config := options{requireApproval: true}
	for _, option := range opts {
		if option == nil {
			return nil, fmt.Errorf("%w: MCP options cannot be nil", ai.ErrInvalidInput)
		}
		if err := option(&config); err != nil {
			return nil, err
		}
	}
	var result []ai.Tool
	seen := make(map[string]struct{})
	for remote, err := range session.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("ai/mcp: list tools: %w", err)
		}
		if remote == nil || strings.TrimSpace(remote.Name) == "" {
			return nil, fmt.Errorf("%w: MCP tool name is required", ai.ErrInvalidInput)
		}
		name := normalizeName(remote.Name)
		if config.namePrefix != "" {
			name = config.namePrefix + "_" + name
		}
		if name == "" || len(name) > 64 {
			return nil, fmt.Errorf("%w: MCP tool %q has an invalid normalized name", ai.ErrInvalidInput, remote.Name)
		}
		if _, duplicate := seen[name]; duplicate {
			return nil, fmt.Errorf("%w: MCP tools collide at normalized name %q", ai.ErrInvalidInput, name)
		}
		seen[name] = struct{}{}
		schema, err := json.Marshal(remote.InputSchema)
		if err != nil {
			return nil, fmt.Errorf("ai/mcp: encode schema for %q: %w", remote.Name, err)
		}
		remoteName := remote.Name
		var toolOptions []ai.ToolOption
		if config.requireApproval {
			toolOptions = append(toolOptions, ai.WithApprovalRequired())
		}
		tool, err := ai.NewTool(name, remote.Description, schema,
			func(input map[string]any) error {
				if input == nil {
					return fmt.Errorf("%w: MCP tool arguments must be an object", ai.ErrInvalidInput)
				}
				return nil
			},
			func(ctx context.Context, input map[string]any) (string, error) {
				response, err := session.CallTool(ctx, &sdk.CallToolParams{Name: remoteName, Arguments: input})
				if err != nil {
					return "", fmt.Errorf("ai/mcp: call tool %q: %w", remoteName, err)
				}
				if response == nil {
					return "", fmt.Errorf("ai/mcp: tool %q returned an empty response", remoteName)
				}
				encoded, err := json.Marshal(response)
				if err != nil {
					return "", fmt.Errorf("ai/mcp: encode result from %q: %w", remoteName, err)
				}
				if len(encoded) > MaxToolResultBytes {
					return "", fmt.Errorf("ai/mcp: result exceeds the %d byte limit", MaxToolResultBytes)
				}
				return string(encoded), nil
			}, toolOptions...,
		)
		if err != nil {
			return nil, fmt.Errorf("ai/mcp: import tool %q: %w", remote.Name, err)
		}
		result = append(result, tool)
	}
	return result, nil
}

func normalizeName(name string) string {
	var result strings.Builder
	lastUnderscore := false
	for _, char := range strings.TrimSpace(name) {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9', char == '-':
			result.WriteRune(char)
			lastUnderscore = false
		default:
			if !lastUnderscore && result.Len() > 0 {
				result.WriteByte('_')
				lastUnderscore = true
			}
		}
	}
	return strings.Trim(result.String(), "_")
}
