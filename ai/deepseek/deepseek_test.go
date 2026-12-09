package deepseek_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lemmego.org/ai"
	"lemmego.org/ai/deepseek"
)

func TestProviderGeneratesThroughDeepSeek(t *testing.T) {
	var request map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer key" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"resp-1","model":"deepseek-v4-flash","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`))
	}))
	defer server.Close()

	provider, err := deepseek.New(deepseek.Config{
		APIKey:          " key ",
		BaseURL:         server.URL,
		Thinking:        deepseek.ThinkingDisabled,
		ReasoningEffort: deepseek.ReasoningEffortMax,
	})
	if err != nil {
		t.Fatal(err)
	}
	temperature := 0.3
	response, err := provider.Generate(context.Background(), ai.Request{
		Model: "deepseek-v4-flash", MaxTokens: 80, Temperature: &temperature,
		Messages: []ai.Message{{Role: ai.RoleUser, Content: "hello"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if response.Model != "deepseek-v4-flash" || response.Content != "hello" || response.Usage != (ai.Usage{InputTokens: 3, OutputTokens: 2}) {
		t.Fatalf("response = %+v", response)
	}
	if request["model"] != "deepseek-v4-flash" || request["max_tokens"] != float64(80) || request["temperature"] != temperature || request["reasoning_effort"] != "max" {
		t.Fatalf("wire request = %+v", request)
	}
	thinking, ok := request["thinking"].(map[string]any)
	if !ok || thinking["type"] != "disabled" {
		t.Fatalf("thinking config = %#v", request["thinking"])
	}
}

func TestNewValidatesConfiguration(t *testing.T) {
	if _, err := deepseek.New(deepseek.Config{}); err == nil {
		t.Fatal("New accepted an empty API key")
	}
	for _, base := range []string{
		"http://example.test", "https://user:pass@example.test", "https://example.test?key=x", "https://example.test#fragment", "://invalid",
	} {
		if _, err := deepseek.New(deepseek.Config{APIKey: "key", BaseURL: base}); err == nil {
			t.Errorf("New accepted unsafe base URL %q", base)
		}
	}
	if _, err := deepseek.New(deepseek.Config{APIKey: "key", BaseURL: "http://localhost:9999"}); err != nil {
		t.Errorf("New rejected localhost HTTP: %v", err)
	}
	for _, config := range []deepseek.Config{
		{APIKey: "key", Thinking: "sometimes"},
		{APIKey: "key", ReasoningEffort: "extreme"},
	} {
		if _, err := deepseek.New(config); !errors.Is(err, ai.ErrInvalidInput) {
			t.Errorf("New(%+v) error = %v, want invalid input", config, err)
		}
	}
}

func TestProviderStreamsText(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"id":"s-1","model":"deepseek-v4-flash","choices":[{"delta":{"content":"hello "}}]}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"world"},"finish_reason":"stop"}]}`+"\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	provider, err := deepseek.New(deepseek.Config{APIKey: "key", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	var deltas []string
	response, err := provider.Stream(context.Background(), ai.Request{
		Model: "deepseek-v4-flash", Messages: []ai.Message{{Role: ai.RoleUser, Content: "hello"}},
	}, func(delta string) error {
		deltas = append(deltas, delta)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if response.Content != "hello world" || strings.Join(deltas, "") != response.Content {
		t.Fatalf("response = %+v, deltas = %v", response, deltas)
	}
}

func TestProviderValidatesRequestsAndReportsCapabilities(t *testing.T) {
	provider, err := deepseek.New(deepseek.Config{APIKey: "key"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Generate(context.Background(), ai.Request{}); !errors.Is(err, ai.ErrInvalidInput) {
		t.Errorf("Generate missing model error = %v", err)
	}
	if _, err := provider.Generate(nil, ai.Request{Model: "deepseek-v4-flash"}); !errors.Is(err, ai.ErrInvalidInput) {
		t.Errorf("Generate nil context error = %v", err)
	}
	if _, err := provider.Stream(context.Background(), ai.Request{Model: "deepseek-v4-flash"}, nil); !errors.Is(err, ai.ErrInvalidInput) {
		t.Errorf("Stream nil callback error = %v", err)
	}
	for _, capability := range []ai.Capability{
		ai.CapabilityText, ai.CapabilityTextStreaming, ai.CapabilityToolCalling, ai.CapabilityStructuredOutput,
	} {
		if !contains(provider.Capabilities(), capability) {
			t.Errorf("missing capability %q", capability)
		}
	}
	if contains(provider.Capabilities(), ai.CapabilityImageInput) {
		t.Error("DeepSeek incorrectly reports image input support")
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
