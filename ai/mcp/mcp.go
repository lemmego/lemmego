// Package mcp adapts tools from a connected Model Context Protocol session to
// Lemmego's provider-neutral typed tool interface.
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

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
	approval        func(*sdk.Tool) bool
	only            map[string]bool
	pins            map[string]string
	callTimeout     time.Duration
	maxResultBytes  int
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

// WithApproval decides per tool whether a call waits for approval, in place
// of all or none. It sees the tool as the server described it, so a server's
// own hints (Annotations.ReadOnlyHint) are claims, not facts: trust them only
// for a server you have reviewed.
func WithApproval(required func(tool *sdk.Tool) bool) Option {
	return func(config *options) error {
		if required == nil {
			return fmt.Errorf("%w: MCP approval rule cannot be nil", ai.ErrInvalidInput)
		}
		config.approval = required
		return nil
	}
}

// OnlyTools imports just the named tools, by the server's own names. A name
// the server no longer offers is reported in Imported.Missing.
func OnlyTools(names ...string) Option {
	return func(config *options) error {
		config.only = make(map[string]bool, len(names))
		for _, name := range names {
			config.only[name] = true
		}
		return nil
	}
}

// PinnedTo imports a tool only while its Fingerprint matches the one given
// for it, by the server's own name: a server that changes a tool's
// description or schema after you reviewed it ("rug pull") loses that tool
// until you review it again. Changed tools are reported in Imported.Changed;
// a tool with no pin is imported as it is.
func PinnedTo(fingerprints map[string]string) Option {
	return func(config *options) error {
		config.pins = make(map[string]string, len(fingerprints))
		for name, fingerprint := range fingerprints {
			config.pins[name] = fingerprint
		}
		return nil
	}
}

// WithCallTimeout bounds each remote call, so a slow server cannot hold a
// run, or the worker running it, indefinitely.
func WithCallTimeout(timeout time.Duration) Option {
	return func(config *options) error {
		if timeout <= 0 {
			return fmt.Errorf("%w: MCP call timeout must be positive", ai.ErrInvalidInput)
		}
		config.callTimeout = timeout
		return nil
	}
}

// WithMaxResultBytes cuts a result longer than limit and says so, rather than
// failing the call as results over MaxToolResultBytes do. Every byte of a
// result is a token the model reads.
func WithMaxResultBytes(limit int) Option {
	return func(config *options) error {
		if limit <= 0 || limit > MaxToolResultBytes {
			return fmt.Errorf("%w: MCP result limit must be between 1 and %d bytes", ai.ErrInvalidInput, MaxToolResultBytes)
		}
		config.maxResultBytes = limit
		return nil
	}
}

// Imported is what Import found on a server.
type Imported struct {
	// Tools are the tools to give the model.
	Tools []ai.Tool
	// Changed are tools left out because they no longer match their pin.
	Changed []string
	// Missing are pinned or named tools the server no longer offers.
	Missing []string
}

// Tools discovers tools from session and wraps them as Lemmego tools. Remote
// tools require explicit approval by default because their effects are owned
// by another server and cannot be inferred locally.
func Tools(ctx context.Context, session Session, opts ...Option) ([]ai.Tool, error) {
	imported, err := Import(ctx, session, opts...)
	return imported.Tools, err
}

// Import is Tools, also reporting the tools OnlyTools or PinnedTo expected
// and did not get.
func Import(ctx context.Context, session Session, opts ...Option) (Imported, error) {
	if ctx == nil || session == nil {
		return Imported{}, fmt.Errorf("%w: context and MCP session are required", ai.ErrInvalidInput)
	}
	config := options{requireApproval: true}
	for _, option := range opts {
		if option == nil {
			return Imported{}, fmt.Errorf("%w: MCP options cannot be nil", ai.ErrInvalidInput)
		}
		if err := option(&config); err != nil {
			return Imported{}, err
		}
	}
	var result Imported
	seen := make(map[string]struct{})
	offered := make(map[string]bool)
	for remote, err := range session.Tools(ctx, nil) {
		if err != nil {
			return Imported{}, fmt.Errorf("ai/mcp: list tools: %w", err)
		}
		if remote == nil || strings.TrimSpace(remote.Name) == "" {
			return Imported{}, fmt.Errorf("%w: MCP tool name is required", ai.ErrInvalidInput)
		}
		offered[remote.Name] = true
		if config.only != nil && !config.only[remote.Name] {
			continue
		}
		if pin, pinned := config.pins[remote.Name]; pinned {
			fingerprint, err := Fingerprint(remote)
			if err != nil {
				return Imported{}, err
			}
			if fingerprint != pin {
				result.Changed = append(result.Changed, remote.Name)
				continue
			}
		}
		name := normalizeName(remote.Name)
		if config.namePrefix != "" {
			name = config.namePrefix + "_" + name
		}
		if name == "" || len(name) > 64 {
			return Imported{}, fmt.Errorf("%w: MCP tool %q has an invalid normalized name", ai.ErrInvalidInput, remote.Name)
		}
		if _, duplicate := seen[name]; duplicate {
			return Imported{}, fmt.Errorf("%w: MCP tools collide at normalized name %q", ai.ErrInvalidInput, name)
		}
		seen[name] = struct{}{}
		schema, err := json.Marshal(remote.InputSchema)
		if err != nil {
			return Imported{}, fmt.Errorf("ai/mcp: encode schema for %q: %w", remote.Name, err)
		}
		remoteName := remote.Name
		var toolOptions []ai.ToolOption
		requireApproval := config.requireApproval
		if config.approval != nil {
			requireApproval = config.approval(remote)
		}
		if requireApproval {
			toolOptions = append(toolOptions, ai.WithApprovalRequired())
		}
		callTimeout, maxResultBytes := config.callTimeout, config.maxResultBytes
		tool, err := ai.NewTool(name, remote.Description, schema,
			func(input map[string]any) error {
				if input == nil {
					return fmt.Errorf("%w: MCP tool arguments must be an object", ai.ErrInvalidInput)
				}
				return nil
			},
			func(ctx context.Context, input map[string]any) (string, error) {
				if callTimeout > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, callTimeout)
					defer cancel()
				}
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
				if maxResultBytes > 0 && len(encoded) > maxResultBytes {
					return truncateResult(encoded, maxResultBytes), nil
				}
				if len(encoded) > MaxToolResultBytes {
					return "", fmt.Errorf("ai/mcp: result exceeds the %d byte limit", MaxToolResultBytes)
				}
				return string(encoded), nil
			}, toolOptions...,
		)
		if err != nil {
			return Imported{}, fmt.Errorf("ai/mcp: import tool %q: %w", remote.Name, err)
		}
		result.Tools = append(result.Tools, tool)
	}
	for _, name := range expectedTools(config) {
		if !offered[name] {
			result.Missing = append(result.Missing, name)
		}
	}
	return result, nil
}

// expectedTools are the tools OnlyTools or PinnedTo named, sorted.
func expectedTools(config options) []string {
	names := make(map[string]bool)
	for name := range config.only {
		names[name] = true
	}
	for name := range config.pins {
		names[name] = true
	}
	sorted := make([]string, 0, len(names))
	for name := range names {
		sorted = append(sorted, name)
	}
	sort.Strings(sorted)
	return sorted
}

// truncateResult cuts an encoded result to limit bytes, at a rune boundary,
// and says how much was left out.
func truncateResult(encoded []byte, limit int) string {
	cut := limit
	for cut > 0 && !utf8.RuneStart(encoded[cut]) {
		cut--
	}
	return string(encoded[:cut]) + fmt.Sprintf("\n[truncated: the result was %d bytes; %d are shown]", len(encoded), cut)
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
