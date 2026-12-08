package google_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"lemmego.org/ai"
	"lemmego.org/ai/google"
)

func TestGoogleProviderGeneratesThroughGenkit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !contains(r.URL.Path, ":generateContent") {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":5}}`))
	}))
	defer server.Close()
	provider, err := google.New(google.Config{APIKey: "key", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	response, err := provider.Generate(context.Background(), ai.Request{Model: "gemini-2.5-flash", Messages: []ai.Message{{Role: ai.RoleUser, Content: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	if response.Content != "hello" || response.Model != "gemini-2.5-flash" {
		t.Fatalf("response = %+v", response)
	}
}

func TestGoogleValidatesConfigurationAndRequests(t *testing.T) {
	if _, err := google.New(google.Config{}); err == nil {
		t.Fatal("New accepted an empty API key")
	}
	for _, base := range []string{"http://example.test", "https://user:pass@example.test", "https://example.test?key=x"} {
		if _, err := google.New(google.Config{APIKey: "key", BaseURL: base}); err == nil {
			t.Errorf("New accepted unsafe base URL %q", base)
		}
	}
	provider, err := google.New(google.Config{APIKey: "key", BaseURL: "http://localhost:9999"})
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
}

func contains(value, part string) bool {
	for i := 0; i+len(part) <= len(value); i++ {
		if value[i:i+len(part)] == part {
			return true
		}
	}
	return false
}
