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
		_, _ = w.Write([]byte(`{"id":"resp-1","model":"gpt-test","choices":[{"message":{"role":"assistant","content":"{\"result\":\"check records\"}","tool_calls":[{"id":"call-1","type":"function","function":{"name":"lookup","arguments":"{\"id\":\"7\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":4}}`))
	}))
	defer server.Close()

	provider, err := openai.New(openai.Config{APIKey: " key ", BaseURL: server.URL + "/v1"})
	if err != nil {
		t.Fatal(err)
	}
	temperature := 0.25
	tool, err := ai.NewTool("lookup", "Look up a record", json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"additionalProperties":false}`), func(input struct {
		ID string `json:"id"`
	}) error {
		return nil
	}, func(context.Context, struct {
		ID string `json:"id"`
	}) (string, error) {
		return "record", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := provider.Generate(context.Background(), ai.Request{
		Model: "gpt-test", Instructions: "Use tools carefully", MaxTokens: 50, Temperature: &temperature,
		Messages: []ai.Message{{Role: ai.RoleUser, Content: "check"}}, Tools: []ai.Tool{tool},
		Output: &ai.OutputSchema{Name: "answer", Schema: json.RawMessage(`{"type":"object"}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.ID != "" || result.Model != "gpt-test" || result.Content != `{"result":"check records"}` || result.StopReason != "stop" || result.Usage != (ai.Usage{InputTokens: 12, OutputTokens: 4}) {
		t.Fatalf("response = %+v", result)
	}
	if len(result.ToolCalls) != 1 || result.ToolCalls[0].ID != "call-1" || result.ToolCalls[0].Name != "lookup" || string(result.ToolCalls[0].Arguments) != `{"id":"7"}` {
		t.Fatalf("tool calls = %+v", result.ToolCalls)
	}
	if request["model"] != "gpt-test" || request["max_completion_tokens"] != float64(50) || request["temperature"] != temperature {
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
		{"bad json", `{`, http.StatusOK, "error parsing response json"},
		{"no choices", `{"id":"x","choices":[]}`, http.StatusOK, "no choices"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			provider, err := openai.New(openai.Config{APIKey: "key", BaseURL: server.URL})
			if err != nil {
				t.Fatal(err)
			}
			_, err = provider.Generate(context.Background(), ai.Request{Model: "m", Messages: []ai.Message{{Role: ai.RoleUser, Content: "hello"}}})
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

		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"id":"s-1","model":"m","choices":[{"delta":{"content":"hello "}}]}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"world"},"finish_reason":"stop"}]}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":7,"completion_tokens":3}}`+"\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	provider, _ := openai.New(openai.Config{APIKey: "key", BaseURL: server.URL})
	var deltas []string
	result, err := provider.Stream(context.Background(), ai.Request{Model: "m", Messages: []ai.Message{{Role: ai.RoleUser, Content: "hello"}}}, func(delta string) error {
		deltas = append(deltas, delta)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Content != "hello world" || strings.Join(deltas, "") != result.Content || result.ID != "" || result.Model != "m" || result.StopReason != "unknown" {
		t.Fatalf("stream result = %+v, deltas=%v", result, deltas)
	}
	if result.Usage != (ai.Usage{InputTokens: 7, OutputTokens: 3}) || len(result.ToolCalls) != 0 {
		t.Fatalf("stream usage/tool calls = %+v %+v", result.ToolCalls, result.Usage)
	}
}

func TestStreamRejectsMalformedOrIncompleteEventsAndCallbackErrors(t *testing.T) {
	for _, body := range []string{"data: {bad}\n\n"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, body) }))
		provider, _ := openai.New(openai.Config{APIKey: "key", BaseURL: server.URL})
		_, err := provider.Stream(context.Background(), ai.Request{Model: "m", Messages: []ai.Message{{Role: ai.RoleUser, Content: "hello"}}}, func(string) error { return nil })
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
	if _, err := provider.Stream(context.Background(), ai.Request{Model: "m", Messages: []ai.Message{{Role: ai.RoleUser, Content: "hello"}}}, func(string) error { return want }); !errors.Is(err, want) {
		t.Fatalf("callback error = %v", err)
	}
}

func TestGenerateEncodesMultimodalUserContent(t *testing.T) {
	var request map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"r1","model":"vision-test","choices":[{"message":{"role":"assistant","content":"a guard at the gate"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()
	provider, err := openai.New(openai.Config{APIKey: "key", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	_, err = provider.Generate(context.Background(), ai.Request{Model: "vision-test", Messages: []ai.Message{{
		Role: ai.RoleUser, ContentParts: []ai.ContentPart{
			{Type: ai.ContentText, Text: "Describe this image"},
			{Type: ai.ContentImage, Media: ai.Media{MIMEType: "image/png", Data: []byte("png-data")}},
		},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	messages := request["messages"].([]any)
	parts, ok := messages[0].(map[string]any)["content"].([]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("multimodal content = %#v", messages[0])
	}
	image := parts[1].(map[string]any)["image_url"].(map[string]any)["url"]
	if image != "data:image/png;base64,cG5nLWRhdGE=" {
		t.Fatalf("image data URL = %v", image)
	}
}

func TestProviderDeclaresOnlyImplementedCapabilities(t *testing.T) {
	provider, err := openai.New(openai.Config{APIKey: "key"})
	if err != nil {
		t.Fatal(err)
	}
	for _, capability := range []ai.Capability{
		ai.CapabilityText, ai.CapabilityTextStreaming, ai.CapabilityToolCalling,
		ai.CapabilityStructuredOutput, ai.CapabilityImageInput, ai.CapabilityEmbeddings,
		ai.CapabilityImageGeneration, ai.CapabilitySpeechSynthesis, ai.CapabilityTranscription,
		ai.CapabilityProviderFiles,
	} {
		if !containsCapability(provider.Capabilities(), capability) {
			t.Errorf("provider did not declare %q", capability)
		}
	}
	if containsCapability(provider.Capabilities(), ai.CapabilityAudioInput) || containsCapability(provider.Capabilities(), ai.CapabilityVideoInput) {
		t.Fatal("chat provider must not claim unsupported audio or video input")
	}
}

func TestGenerateRejectsUnsupportedAudioInput(t *testing.T) {
	provider, err := openai.New(openai.Config{APIKey: "key"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = provider.Generate(context.Background(), ai.Request{Model: "m", Messages: []ai.Message{{Role: ai.RoleUser, ContentParts: []ai.ContentPart{{Type: ai.ContentAudio, Media: ai.Media{MIMEType: "audio/wav", URL: "https://example.test/audio.wav"}}}}}})
	if !errors.Is(err, ai.ErrUnsupportedCapability) {
		t.Fatalf("Generate audio error = %v", err)
	}
}

func TestEmbedUsesGenkitRegisteredOpenAIEmbedder(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" || r.Method != http.MethodPost {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer key" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","model":"embed-test","data":[{"object":"embedding","index":0,"embedding":[0.25,0.5]},{"object":"embedding","index":1,"embedding":[0.75,1]}],"usage":{"prompt_tokens":4,"total_tokens":4}}`))
	}))
	defer server.Close()
	provider, err := openai.New(openai.Config{APIKey: "key", BaseURL: server.URL + "/v1"})
	if err != nil {
		t.Fatal(err)
	}
	response, err := provider.Embed(context.Background(), ai.EmbeddingRequest{Model: "text-embedding-3-small", Inputs: []string{"first", "second"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Vectors) != 2 || response.Vectors[0][0] != .25 || response.Vectors[1][1] != 1 {
		t.Fatalf("Embed response = %+v", response)
	}
	if !containsCapability(provider.Capabilities(), ai.CapabilityEmbeddings) {
		t.Fatal("provider does not declare embeddings capability")
	}
}

func TestGenerateImageReturnsInlineImageBytes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/images/generations" || r.Method != http.MethodPost {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if request["model"] != "gpt-image-1" || request["prompt"] != "a lighthouse" || request["n"] != float64(1) {
			t.Errorf("request = %+v", request)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"created":1,"data":[{"b64_json":"aGVsbG8="}],"usage":{"input_tokens":3,"output_tokens":5,"total_tokens":8,"input_tokens_details":{"image_tokens":1,"text_tokens":2}}}`))
	}))
	defer server.Close()
	provider, err := openai.New(openai.Config{APIKey: "key", BaseURL: server.URL + "/v1"})
	if err != nil {
		t.Fatal(err)
	}
	response, err := provider.GenerateImage(context.Background(), ai.ImageRequest{Prompt: "a lighthouse", Model: "gpt-image-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Images) != 1 || string(response.Images[0].Data) != "hello" || response.Images[0].MIMEType != "image/png" || response.Images[0].URL != "" || response.Usage != (ai.Usage{InputTokens: 3, OutputTokens: 5}) {
		t.Fatalf("images = %+v", response.Images)
	}
}

func TestSynthesizeSpeechAndTranscribeUseOpenAISDK(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/audio/speech":
			var request map[string]any
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode speech request: %v", err)
			}
			if request["model"] != "tts-1" || request["input"] != "hello" || request["voice"] != "alloy" {
				t.Errorf("speech request = %+v", request)
			}
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("mp3-data"))
		case "/v1/audio/transcriptions":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("parse transcription form: %v", err)
			}
			if r.FormValue("model") != "whisper-1" {
				t.Errorf("transcription model = %q", r.FormValue("model"))
			}
			file, header, err := r.FormFile("file")
			if err != nil {
				t.Errorf("transcription file: %v", err)
				return
			}
			defer file.Close()
			if header.Filename != "audio.wav" {
				t.Errorf("filename = %q", header.Filename)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"text":"recognized words","usage":{"type":"tokens","input_tokens":6,"output_tokens":2,"total_tokens":8}}`))
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
	}))
	defer server.Close()
	provider, err := openai.New(openai.Config{APIKey: "key", BaseURL: server.URL + "/v1"})
	if err != nil {
		t.Fatal(err)
	}
	speech, err := provider.SynthesizeSpeech(context.Background(), ai.SpeechRequest{Text: "hello", Model: "tts-1", Voice: "alloy"})
	if err != nil {
		t.Fatal(err)
	}
	if string(speech.Audio.Data) != "mp3-data" || speech.Audio.MIMEType != "audio/mpeg" {
		t.Fatalf("speech = %+v", speech)
	}
	transcription, err := provider.Transcribe(context.Background(), ai.TranscriptionRequest{Audio: ai.Media{MIMEType: "audio/wav", Data: []byte("wav-data")}, Model: "whisper-1", Language: "en"})
	if err != nil {
		t.Fatal(err)
	}
	if transcription.Text != "recognized words" || transcription.Usage != (ai.Usage{InputTokens: 6, OutputTokens: 2}) {
		t.Fatalf("transcription = %+v", transcription)
	}
}

func TestProviderFileOperationsUseOpenAIFileService(t *testing.T) {
	var methods []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/files":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("parse upload: %v", err)
			}
			file, header, err := r.FormFile("file")
			if err != nil {
				t.Errorf("upload file: %v", err)
				return
			}
			defer file.Close()
			if header.Filename != "brief.txt" || r.FormValue("purpose") != "user_data" {
				t.Errorf("upload file=%q purpose=%q", header.Filename, r.FormValue("purpose"))
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"file-1","bytes":5,"filename":"brief.txt","object":"file","purpose":"user_data","status":"processed"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/files/file-1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"file-1","bytes":5,"filename":"brief.txt","object":"file","purpose":"user_data","status":"processed"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/files/file-1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"file-1","object":"file","deleted":true}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	provider, err := openai.New(openai.Config{APIKey: "key", BaseURL: server.URL + "/v1"})
	if err != nil {
		t.Fatal(err)
	}
	client, err := ai.NewClient("openai", map[string]ai.Provider{"openai": provider})
	if err != nil {
		t.Fatal(err)
	}
	file, err := client.UploadFile(context.Background(), "openai", ai.FileUpload{Name: "brief.txt", MIMEType: "text/plain", Content: strings.NewReader("hello")})
	if err != nil || file.ID != "file-1" || file.Name != "brief.txt" || file.Size != 5 {
		t.Fatalf("UploadFile = %+v, %v", file, err)
	}
	file, err = client.GetFile(context.Background(), "openai", "file-1")
	if err != nil || file.ID != "file-1" {
		t.Fatalf("GetFile = %+v, %v", file, err)
	}
	if err := client.DeleteFile(context.Background(), "openai", "file-1"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(methods, ",") != "POST /v1/files,GET /v1/files/file-1,DELETE /v1/files/file-1" {
		t.Fatalf("methods = %v", methods)
	}
}

func TestMediaOperationsRejectInvalidInputsAndSurfaceProviderErrors(t *testing.T) {
	provider, err := openai.New(openai.Config{APIKey: "key", BaseURL: "http://localhost:0/v1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.GenerateImage(context.Background(), ai.ImageRequest{}); err == nil {
		t.Fatal("GenerateImage accepted empty prompt")
	}
	if _, err := provider.GenerateImage(context.Background(), ai.ImageRequest{Prompt: "x", Model: "gpt-image-1", Count: 11}); err == nil {
		t.Fatal("GenerateImage accepted excessive count")
	}
	if _, err := provider.GenerateImage(context.Background(), ai.ImageRequest{Prompt: "x", Model: "dall-e-3", Count: 2}); err == nil {
		t.Fatal("GenerateImage accepted DALL-E 3 count > 1")
	}
	if _, err := provider.GenerateImage(context.Background(), ai.ImageRequest{Prompt: "x", Model: "gpt-image-1", Input: []ai.Media{{URL: "https://example.test/image.png", MIMEType: "image/png"}}}); err == nil {
		t.Fatal("GenerateImage fetched a remote edit image")
	}
	if _, err := provider.SynthesizeSpeech(context.Background(), ai.SpeechRequest{Text: strings.Repeat("x", 4097), Model: "tts-1", Voice: "alloy"}); err == nil {
		t.Fatal("SynthesizeSpeech accepted excessive text")
	}
	if _, err := provider.Transcribe(context.Background(), ai.TranscriptionRequest{Audio: ai.Media{URL: "https://example.test/audio.wav", MIMEType: "audio/wav"}, Model: "whisper-1"}); err == nil {
		t.Fatal("Transcribe accepted a remote audio URL")
	}
	if _, err := provider.Transcribe(context.Background(), ai.TranscriptionRequest{Audio: ai.Media{Data: []byte("x"), MIMEType: "audio/unknown"}, Model: "whisper-1"}); err == nil {
		t.Fatal("Transcribe accepted an unknown audio type")
	}
	if _, err := provider.UploadFile(context.Background(), ai.FileUpload{Name: "../secret", Content: strings.NewReader("secret")}); err == nil {
		t.Fatal("UploadFile accepted a path traversal file name")
	}
	if _, err := provider.UploadFile(context.Background(), ai.FileUpload{Name: "empty.txt", Content: strings.NewReader("")}); err == nil {
		t.Fatal("UploadFile accepted empty content")
	}
	if _, err := provider.GetFile(context.Background(), "file?unexpected=query"); err == nil {
		t.Fatal("GetFile accepted an unsafe file ID")
	}
	if err := provider.DeleteFile(context.Background(), "../file"); err == nil {
		t.Fatal("DeleteFile accepted an unsafe file ID")
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "provider unavailable", http.StatusBadGateway)
	}))
	defer server.Close()
	provider, err = openai.New(openai.Config{APIKey: "key", BaseURL: server.URL + "/v1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.GenerateImage(context.Background(), ai.ImageRequest{Prompt: "x"}); err == nil {
		t.Fatal("GenerateImage hid provider error")
	}
	if _, err := provider.SynthesizeSpeech(context.Background(), ai.SpeechRequest{Text: "hello", Model: "tts-1", Voice: "alloy"}); err == nil {
		t.Fatal("SynthesizeSpeech hid provider error")
	}
	if _, err := provider.Transcribe(context.Background(), ai.TranscriptionRequest{Audio: ai.Media{Data: []byte("wav"), MIMEType: "audio/wav"}, Model: "whisper-1"}); err == nil {
		t.Fatal("Transcribe hid provider error")
	}
	if _, err := provider.UploadFile(context.Background(), ai.FileUpload{Name: "brief.txt", Content: strings.NewReader("hello")}); err == nil {
		t.Fatal("UploadFile hid provider error")
	}
	if _, err := provider.GetFile(context.Background(), "file-1"); err == nil {
		t.Fatal("GetFile hid provider error")
	}
	if err := provider.DeleteFile(context.Background(), "file-1"); err == nil {
		t.Fatal("DeleteFile hid provider error")
	}
}

func containsCapability(capabilities []ai.Capability, expected ai.Capability) bool {
	for _, capability := range capabilities {
		if capability == expected {
			return true
		}
	}
	return false
}

func TestClientRunKeepsToolExecutionInLemmego(t *testing.T) {
	var requests []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		requests = append(requests, request)
		w.Header().Set("Content-Type", "application/json")
		if len(requests) == 1 {
			_, _ = w.Write([]byte(`{"model":"m","choices":[{"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call-1","type":"function","function":{"name":"lookup","arguments":"{\"id\":\"42\"}"}}]},"finish_reason":"tool_calls"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"model":"m","choices":[{"message":{"role":"assistant","content":"record 42 found"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()
	provider, err := openai.New(openai.Config{APIKey: "key", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	client, err := ai.NewClient("openai", map[string]ai.Provider{"openai": provider})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	tool, err := ai.NewTool("lookup", "Find a record", json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"additionalProperties":false}`), func(input struct {
		ID string `json:"id"`
	}) error {
		if input.ID != "42" {
			return fmt.Errorf("id = %q", input.ID)
		}
		return nil
	}, func(_ context.Context, input struct {
		ID string `json:"id"`
	}) (string, error) {
		calls++
		return "record " + input.ID + " found", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Run(context.Background(), ai.Request{Model: "m", Messages: []ai.Message{{Role: ai.RoleUser, Content: "find record 42"}}, Tools: []ai.Tool{tool}}, 3)
	if err != nil {
		t.Fatal(err)
	}
	if response.Content != "record 42 found" || calls != 1 || len(requests) != 2 {
		t.Fatalf("response=%+v tool calls=%d provider requests=%d", response, calls, len(requests))
	}
}
