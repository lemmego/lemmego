package anthropic_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"lemmego.org/ai"
	"lemmego.org/ai/anthropic"
)

func TestAnthropicProviderGeneratesThroughGenkit(t *testing.T) {
	var request map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Method != http.MethodPost {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("x-api-key") != "key" {
			t.Errorf("x-api-key = %q", r.Header.Get("x-api-key"))
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":2}}`))
	}))
	defer server.Close()
	provider, err := anthropic.New(anthropic.Config{APIKey: "key", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	response, err := provider.Generate(context.Background(), ai.Request{Model: "claude-sonnet-4-5", Messages: []ai.Message{{Role: ai.RoleUser, Content: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	if response.Content != "hello" || response.Model != "claude-sonnet-4-5" {
		t.Fatalf("response = %+v", response)
	}
	if request["max_tokens"] != float64(1024) {
		t.Fatalf("request max_tokens = %v", request["max_tokens"])
	}
}

func TestAnthropicValidatesConfigurationAndRequests(t *testing.T) {
	if _, err := anthropic.New(anthropic.Config{}); err == nil {
		t.Fatal("New accepted an empty API key")
	}
	for _, base := range []string{"http://example.test", "https://user:pass@example.test", "https://example.test?key=x"} {
		if _, err := anthropic.New(anthropic.Config{APIKey: "key", BaseURL: base}); err == nil {
			t.Errorf("New accepted unsafe base URL %q", base)
		}
	}
	provider, err := anthropic.New(anthropic.Config{APIKey: "key", BaseURL: "http://localhost:9999"})
	if err != nil {
		t.Fatalf("New rejected localhost HTTP: %v", err)
	}
	if _, err := provider.Generate(context.Background(), ai.Request{}); !errors.Is(err, ai.ErrInvalidInput) {
		t.Fatalf("Generate missing model error = %v", err)
	}
	if _, err := provider.Generate(nil, ai.Request{Model: "m"}); !errors.Is(err, ai.ErrInvalidInput) {
		t.Fatalf("Generate nil context error = %v", err)
	}
	if _, err := provider.Stream(context.Background(), ai.Request{Model: "m"}, nil); !errors.Is(err, ai.ErrInvalidInput) {
		t.Fatalf("Stream nil callback error = %v", err)
	}
	capabilities := provider.Capabilities()
	for _, required := range []ai.Capability{ai.CapabilityText, ai.CapabilityTextStreaming, ai.CapabilityToolCalling, ai.CapabilityStructuredOutput, ai.CapabilityImageInput} {
		if !contains(capabilities, required) {
			t.Errorf("missing capability %q", required)
		}
	}
}

func contains(capabilities []ai.Capability, wanted ai.Capability) bool {
	for _, capability := range capabilities {
		if capability == wanted {
			return true
		}
	}
	return false
}
