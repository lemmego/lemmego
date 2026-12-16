package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"lemmego.org/ai"
	"lemmego.org/netguard"
)

// Endpoint is a remote MCP server: one your users name, so by default it is
// reached only over https and never on your own network.
type Endpoint struct {
	// URL is the server's MCP endpoint.
	URL string
	// Headers are sent with every request, such as an API key.
	Headers map[string]string
	// Guard is the netguard policy for the default client.
	Guard netguard.Options
	// HTTPClient replaces the guarded default, and its policy with it.
	HTTPClient *http.Client
	// ConnectTimeout bounds the handshake. 10s when zero.
	ConnectTimeout time.Duration
	// Client names this application to the server. "lemmego" when nil.
	Client *sdk.Implementation
}

// Connect opens a session with a remote server over Streamable HTTP, or over
// the older HTTP+SSE transport for a server that only speaks that. Close the
// session when the work is done.
//
// The session does not keep a stream open for messages the server starts:
// an agent's tools only answer the calls it makes.
func Connect(ctx context.Context, endpoint Endpoint) (*sdk.ClientSession, error) {
	if ctx == nil {
		return nil, fmt.Errorf("%w: context is required", ai.ErrInvalidInput)
	}
	client, err := endpointClient(endpoint)
	if err != nil {
		return nil, err
	}
	timeout := endpoint.ConnectTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	implementation := endpoint.Client
	if implementation == nil {
		implementation = &sdk.Implementation{Name: "lemmego"}
	}
	mcpClient := sdk.NewClient(implementation, nil)

	handshake, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	session, err := mcpClient.Connect(handshake, &sdk.StreamableClientTransport{
		Endpoint: endpoint.URL, HTTPClient: client, DisableStandaloneSSE: true, MaxRetries: -1,
	}, nil)
	if err == nil {
		return session, nil
	}
	if handshake.Err() != nil || errors.Is(err, netguard.ErrForbiddenAddress) {
		return nil, fmt.Errorf("ai/mcp: connect to %s: %w", endpoint.URL, err)
	}
	// A server from before Streamable HTTP answers the POST with a 4xx and
	// serves its event stream at the same URL.
	session, sseErr := mcpClient.Connect(handshake, &sdk.SSEClientTransport{Endpoint: endpoint.URL, HTTPClient: client}, nil)
	if sseErr != nil {
		return nil, fmt.Errorf("ai/mcp: connect to %s: %w", endpoint.URL, err)
	}
	return session, nil
}

// endpointClient is the client an endpoint is reached with: the caller's,
// or one that checks every address it dials against the endpoint's guard.
func endpointClient(endpoint Endpoint) (*http.Client, error) {
	client := endpoint.HTTPClient
	if client == nil {
		if err := netguard.CheckURL(endpoint.URL, endpoint.Guard); err != nil {
			return nil, fmt.Errorf("ai/mcp: %w", err)
		}
		client = netguard.Client(endpoint.Guard)
	}
	if len(endpoint.Headers) > 0 {
		client = withHeaders(client, endpoint.Headers)
	}
	return client, nil
}

// headerTransport adds fixed headers to every request.
type headerTransport struct {
	base    http.RoundTripper
	headers map[string]string
}

func (t headerTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	for name, value := range t.headers {
		request.Header.Set(name, value)
	}
	return t.base.RoundTrip(request)
}

func withHeaders(client *http.Client, headers map[string]string) *http.Client {
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	copied := *client
	copied.Transport = headerTransport{base: base, headers: headers}
	return &copied
}

// ToolInfo is a tool as a server describes it, for someone to review before
// an agent may call it.
type ToolInfo struct {
	Name        string          `json:"name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
	// ReadOnly and Destructive are the server's own hints, not facts.
	ReadOnly    bool `json:"read_only"`
	Destructive bool `json:"destructive"`
	// Fingerprint changes whenever any of the above does; see PinnedTo.
	Fingerprint string `json:"fingerprint"`
}

// Snapshot lists a server's tools for review.
func Snapshot(ctx context.Context, session Session) ([]ToolInfo, error) {
	if ctx == nil || session == nil {
		return nil, fmt.Errorf("%w: context and MCP session are required", ai.ErrInvalidInput)
	}
	var tools []ToolInfo
	for remote, err := range session.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("ai/mcp: list tools: %w", err)
		}
		if remote == nil {
			continue
		}
		schema, err := json.Marshal(remote.InputSchema)
		if err != nil {
			return nil, fmt.Errorf("ai/mcp: encode schema for %q: %w", remote.Name, err)
		}
		fingerprint, err := Fingerprint(remote)
		if err != nil {
			return nil, err
		}
		info := ToolInfo{Name: remote.Name, Title: remote.Title, Description: remote.Description, InputSchema: schema, Fingerprint: fingerprint}
		if remote.Annotations != nil {
			info.ReadOnly = remote.Annotations.ReadOnlyHint
			info.Destructive = remote.Annotations.DestructiveHint == nil || *remote.Annotations.DestructiveHint
			if info.ReadOnly {
				info.Destructive = false
			}
		}
		tools = append(tools, info)
	}
	return tools, nil
}

// Fingerprint identifies what a tool says it does: its name, title,
// description, input schema and hints. The model reads all of them, so a
// change to any is a change to review.
func Fingerprint(tool *sdk.Tool) (string, error) {
	if tool == nil {
		return "", fmt.Errorf("%w: MCP tool is required", ai.ErrInvalidInput)
	}
	// encoding/json writes map keys sorted, so equal schemas encode alike.
	encoded, err := json.Marshal(struct {
		Name        string               `json:"name"`
		Title       string               `json:"title"`
		Description string               `json:"description"`
		InputSchema any                  `json:"input_schema"`
		Annotations *sdk.ToolAnnotations `json:"annotations"`
	}{tool.Name, tool.Title, tool.Description, tool.InputSchema, tool.Annotations})
	if err != nil {
		return "", fmt.Errorf("ai/mcp: fingerprint %q: %w", tool.Name, err)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}
