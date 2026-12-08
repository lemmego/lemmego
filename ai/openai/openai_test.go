package openai_test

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
	"lemmego.org/ai/openai"
)

func TestGenerateSendsRequestAndDecodesCompletionAndToolCalls(t *testing.T) {
	var request map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Method != http.MethodPost {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer key" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("Accept = %q", r.Header.Get("Accept"))
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"resp-1","model":"gpt-test","choices":[{"message":{"role":"assistant","content":"check records","tool_calls":[{"id":"call-1","type":"function","function":{"name":"lookup","arguments":"{\"id\":\"7\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":4}}`))
	}))
	defer server.Close()

	provider, err := openai.New(openai.Config{APIKey: " key ", BaseURL: server.URL + "/v1"})
	if err != nil {
		t.Fatal(err)
	}
	temperature := 0.25
	result, err := provider.Generate(context.Background(), ai.Request{
		Model: "gpt-test", Instructions: "Use tools carefully", MaxTokens: 50, Temperature: &temperature,
		Messages: []ai.Message{{Role: ai.RoleUser, Content: "check"}},
		Output:   &ai.OutputSchema{Name: "answer", Schema: json.RawMessage(`{"type":"object"}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.ID != "resp-1" || result.Model != "gpt-test" || result.Content != "check records" || result.StopReason != "tool_calls" || result.Usage != (ai.Usage{InputTokens: 12, OutputTokens: 4}) {
		t.Fatalf("response = %+v", result)
	}
	if len(result.ToolCalls) != 1 || result.ToolCalls[0].ID != "call-1" || result.ToolCalls[0].Name != "lookup" || string(result.ToolCalls[0].Arguments) != `{"id":"7"}` {
		t.Fatalf("tool calls = %+v", result.ToolCalls)
	}
	if request["model"] != "gpt-test" || request["max_tokens"] != float64(50) || request["temperature"] != temperature {
		t.Fatalf("wire request = %+v", request)
	}
	messages := request["messages"].([]any)
	if messages[0].(map[string]any)["role"] != "system" || messages[1].(map[string]any)["role"] != "user" {
		t.Fatalf("wire messages = %+v", messages)
	}
	format := request["response_format"].(map[string]any)
	if format["type"] != "json_schema" {
		t.Fatalf("response format = %+v", format)
	}
}

func TestNewRejectsUnsafeOrMalformedEndpoint(t *testing.T) {
	for _, base := range []string{
		"https://user:pass@example.com/v1", "https://example.com/v1?token=x",
		"https://example.com/v1#fragment", "http://example.com/v1", "://invalid",
	} {
		if _, err := openai.New(openai.Config{APIKey: "key", BaseURL: base}); err == nil {
			t.Errorf("New accepted unsafe endpoint %q", base)
		}
	}
	if _, err := openai.New(openai.Config{}); err == nil {
		t.Fatal("New accepted an empty API key")
	}
	if _, err := openai.New(openai.Config{APIKey: "key", BaseURL: "http://localhost:9999/v1"}); err != nil {
		t.Errorf("New rejected a localhost HTTP endpoint: %v", err)
	}
}

func TestGenerateReportsHTTPAndMalformedResponses(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		want       string
	}{
		{"server error", `{"error":"down"}`, http.StatusBadGateway, "502"},
		{"bad json", `{`, http.StatusOK, "decode response"},
		{"no choices", `{"id":"x","choices":[]}`, http.StatusOK, "no choices"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			provider, err := openai.New(openai.Config{APIKey: "key", BaseURL: server.URL})
			if err != nil {
				t.Fatal(err)
			}
			_, err = provider.Generate(context.Background(), ai.Request{Model: "m"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Generate error = %v, want containing %q", err, tc.want)
			}
		})
	}
	provider, _ := openai.New(openai.Config{APIKey: "key", BaseURL: "http://localhost:1234"})
	if _, err := provider.Generate(context.Background(), ai.Request{}); err == nil || !strings.Contains(err.Error(), "model is required") {
		t.Errorf("missing model error = %v", err)
	}
}

func TestStreamAssemblesTextToolCallsAndUsage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "text/event-stream" {
			t.Errorf("stream Accept = %q", r.Header.Get("Accept"))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: message\n")
		_, _ = fmt.Fprint(w, `data: {"id":"s-1","model":"m","choices":[{"delta":{"content":"hello "}}]}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call-2","function":{"name":"look","arguments":"{\"q\":"}}]}}]}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"world","tool_calls":[{"index":1,"function":{"name":"up","arguments":"\"yes\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":7,"completion_tokens":3}}`+"\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	provider, _ := openai.New(openai.Config{APIKey: "key", BaseURL: server.URL})
	var deltas []string
	result, err := provider.Stream(context.Background(), ai.Request{Model: "m"}, func(delta string) error {
		deltas = append(deltas, delta)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Content != "hello world" || strings.Join(deltas, "") != result.Content || result.ID != "s-1" || result.Model != "m" || result.StopReason != "tool_calls" {
		t.Fatalf("stream result = %+v, deltas=%v", result, deltas)
	}
	if result.Usage != (ai.Usage{InputTokens: 7, OutputTokens: 3}) || len(result.ToolCalls) != 1 || result.ToolCalls[0].Name != "lookup" || string(result.ToolCalls[0].Arguments) != `{"q":"yes"}` {
		t.Fatalf("stream tools/usage = %+v %+v", result.ToolCalls, result.Usage)
	}
}

func TestStreamRejectsMalformedOrIncompleteEventsAndCallbackErrors(t *testing.T) {
	for _, body := range []string{"data: {bad}\n\n", "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, body) }))
		provider, _ := openai.New(openai.Config{APIKey: "key", BaseURL: server.URL})
		_, err := provider.Stream(context.Background(), ai.Request{Model: "m"}, func(string) error { return nil })
		server.Close()
		if err == nil {
			t.Errorf("Stream accepted incomplete event stream %q", body)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\ndata: [DONE]\n")
	}))
	defer server.Close()
	provider, _ := openai.New(openai.Config{APIKey: "key", BaseURL: server.URL})
	want := errors.New("consumer failed")
	if _, err := provider.Stream(context.Background(), ai.Request{Model: "m"}, func(string) error { return want }); !errors.Is(err, want) {
		t.Fatalf("callback error = %v", err)
	}
}
