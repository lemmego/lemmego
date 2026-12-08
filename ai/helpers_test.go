package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
)

type emptyProvider struct{}

func (emptyProvider) Generate(context.Context, Request) (Response, error) { return Response{}, nil }
func (emptyProvider) Stream(context.Context, Request, func(string) error) (Response, error) {
	return Response{}, nil
}

type capabilityListProvider struct {
	emptyProvider
	capabilities []Capability
}

func (p capabilityListProvider) Capabilities() []Capability { return p.capabilities }

func TestInternalCapabilityAndRequestValidationHelpers(t *testing.T) {
	if set, list, err := collectCapabilities(emptyProvider{}); err != nil || len(set) != 0 || len(list) != 0 {
		t.Fatalf("collect absent capabilities = %v, %v, %v", set, list, err)
	}
	set, list, err := collectCapabilities(capabilityListProvider{capabilities: []Capability{CapabilityText, CapabilityTextStreaming, CapabilityText}})
	if err != nil || len(set) != 2 || len(list) != 2 || list[0] != CapabilityText || list[1] != CapabilityTextStreaming {
		t.Fatalf("collect capabilities = %v, %v, %v", set, list, err)
	}
	if _, _, err := collectCapabilities(capabilityListProvider{capabilities: []Capability{""}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty capability error = %v", err)
	}
	descriptor := ProviderDescriptor{Capabilities: []Capability{CapabilityText}}
	if !descriptor.Supports(CapabilityText) || descriptor.Supports(CapabilityEmbeddings) {
		t.Fatal("descriptor capability lookup is incorrect")
	}

	for _, tc := range []struct {
		name string
		want bool
	}{{"good_name-1", true}, {"", false}, {"has space", false}, {"has.dot", false}, {string(make([]byte, 65)), false}} {
		if got := validToolName(tc.name); got != tc.want {
			t.Errorf("validToolName(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
	if steps, err := validateRun(0, 3); err != nil || steps != DefaultMaxSteps && steps != 3 {
		t.Fatalf("validateRun default = %d, %v", steps, err)
	}
	if steps, err := validateRun(2, 3); err != nil || steps != 2 {
		t.Fatalf("validateRun explicit = %d, %v", steps, err)
	}
	if _, err := validateRun(-1, 3); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("validateRun negative error = %v", err)
	}
	if err := validateRequest(Request{Model: "m", Messages: []Message{{Role: RoleUser, Content: "hi"}}}); err != nil {
		t.Fatalf("valid request error = %v", err)
	}
	for _, request := range []Request{
		{Model: "m", MaxTokens: -1},
		{Model: "m", Temperature: ptrFloat64(-.01)},
		{Model: "m", Temperature: ptrFloat64(2.01)},
	} {
		if err := validateRequest(request); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("validateRequest(%+v) error = %v", request, err)
		}
	}
	if err := validateRequest(Request{}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty request error = %v", err)
	}
}

func TestInternalToolIndexAndApprovalTranscriptValidation(t *testing.T) {
	makeTool := func(name string, approval bool) Tool {
		options := []ToolOption{}
		if approval {
			options = append(options, WithApprovalRequired())
		}
		tool, err := NewTool(name, "", json.RawMessage(`{"type":"object"}`), func(struct{}) error { return nil }, func(context.Context, struct{}) (string, error) { return "ok", nil }, options...)
		if err != nil {
			t.Fatal(err)
		}
		return tool
	}
	approved := makeTool("approve", true)
	ordinary := makeTool("ordinary", false)
	if indexed, err := indexTools([]Tool{approved, ordinary}); err != nil || len(indexed) != 2 {
		t.Fatalf("indexTools = %v, %v", indexed, err)
	}
	for _, tools := range [][]Tool{{{}}, {approved, approved}} {
		if _, err := indexTools(tools); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("indexTools(%+v) error = %v", tools, err)
		}
	}
	calls := []ToolCall{{ID: "pending", Name: "approve", Arguments: []byte(`{}`)}, {ID: "done", Name: "approve", Arguments: []byte(`{}`)}}
	messages := []Message{{Role: RoleAssistant, ToolCalls: calls}, {Role: RoleTool, ToolCallID: "done"}}
	pending, err := unresolvedApprovals(messages, map[string]Tool{"approve": approved})
	if err != nil || len(pending) != 1 || pending["pending"].ID != "pending" {
		t.Fatalf("unresolved approvals = %v, %v", pending, err)
	}
	for _, bad := range [][]Message{
		{{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "x", Name: "missing"}}}},
		{{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "x", Name: "ordinary"}}}},
		{{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "x", Name: "approve"}, {ID: "x", Name: "approve"}}}},
		{{Role: RoleAssistant, ToolCalls: []ToolCall{{Name: "approve"}}}},
	} {
		if _, err := unresolvedApprovals(bad, map[string]Tool{"approve": approved, "ordinary": ordinary}); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("unresolvedApprovals(%+v) error = %v", bad, err)
		}
	}
}

func TestInternalMediaAndRetrievalValidation(t *testing.T) {
	if err := (Media{MIMEType: "text/plain", Data: []byte("x")}).Validate(); err != nil {
		t.Fatalf("valid media error = %v", err)
	}
	for _, media := range []Media{{}, {MIMEType: "text/plain"}, {MIMEType: "text/plain", URL: "url", Data: []byte("x")}} {
		if err := media.Validate(); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("Media.Validate(%+v) error = %v", media, err)
		}
	}
	valid := RetrievalScope{TenantID: "tenant", ParticipantType: "user", ParticipantID: "1"}
	if !validRetrievalScope(valid) || validRetrievalScope(RetrievalScope{}) {
		t.Fatal("retrieval scope validation is incorrect")
	}
}

type fullCapabilityProvider struct{ emptyProvider }

func (fullCapabilityProvider) Capabilities() []Capability {
	return []Capability{CapabilityImageGeneration, CapabilitySpeechSynthesis, CapabilityTranscription, CapabilityEmbeddings, CapabilityReranking, CapabilityClassification, CapabilityProviderFiles}
}
func (fullCapabilityProvider) GenerateImage(context.Context, ImageRequest) (ImageResponse, error) {
	return ImageResponse{Images: []Media{{MIMEType: "image/png", Data: []byte("png")}}}, nil
}
func (fullCapabilityProvider) SynthesizeSpeech(context.Context, SpeechRequest) (SpeechResponse, error) {
	return SpeechResponse{Audio: Media{MIMEType: "audio/wav", Data: []byte("wav")}}, nil
}
func (fullCapabilityProvider) Transcribe(context.Context, TranscriptionRequest) (TranscriptionResponse, error) {
	return TranscriptionResponse{Text: "recognized"}, nil
}
func (fullCapabilityProvider) Embed(_ context.Context, request EmbeddingRequest) (EmbeddingResponse, error) {
	return EmbeddingResponse{Vectors: [][]float32{{float32(len(request.Inputs[0]))}}, Usage: Usage{InputTokens: 1}}, nil
}
func (fullCapabilityProvider) Rerank(_ context.Context, request RerankRequest) ([]RankedDocument, Usage, error) {
	return []RankedDocument{{Document: request.Documents[0], Score: .9}}, Usage{InputTokens: 2}, nil
}
func (fullCapabilityProvider) Classify(_ context.Context, request ClassificationRequest) (ClassificationResponse, error) {
	return ClassificationResponse{Answers: []ClassificationAnswer{{Name: request.Questions[0].Name, Value: "yes"}}}, nil
}
func (fullCapabilityProvider) UploadFile(_ context.Context, file FileUpload) (ProviderFile, error) {
	content, _ := io.ReadAll(file.Content)
	return ProviderFile{ID: string(content), Name: file.Name, MIMEType: file.MIMEType}, nil
}
func (fullCapabilityProvider) GetFile(_ context.Context, id string) (ProviderFile, error) {
	return ProviderFile{ID: id}, nil
}
func (fullCapabilityProvider) DeleteFile(context.Context, string) error { return nil }

func TestClientDispatchesEveryDeclaredCapability(t *testing.T) {
	provider := fullCapabilityProvider{}
	client, err := NewClient("primary", map[string]Provider{"primary": provider})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if response, err := client.GenerateImage(ctx, ImageRequest{Prompt: "a gate", Model: "image"}); err != nil || len(response.Images) != 1 {
		t.Fatalf("GenerateImage = %+v, %v", response, err)
	}
	if response, err := client.SynthesizeSpeech(ctx, SpeechRequest{Text: "hello", Model: "speech"}); err != nil || response.Audio.MIMEType != "audio/wav" {
		t.Fatalf("SynthesizeSpeech = %+v, %v", response, err)
	}
	if response, err := client.Transcribe(ctx, TranscriptionRequest{Audio: Media{MIMEType: "audio/wav", URL: "https://example.test/audio"}, Model: "stt"}); err != nil || response.Text != "recognized" {
		t.Fatalf("Transcribe = %+v, %v", response, err)
	}
	if response, err := client.Embed(ctx, EmbeddingRequest{Inputs: []string{"hello"}, Model: "embed"}); err != nil || response.Vectors[0][0] != 5 {
		t.Fatalf("Embed = %+v, %v", response, err)
	}
	ranked, usage, err := client.Rerank(ctx, RerankRequest{Query: "guard", Documents: []Document{{ID: "doc"}}, Model: "rerank"})
	if err != nil || len(ranked) != 1 || usage.InputTokens != 2 {
		t.Fatalf("Rerank = %+v, %+v, %v", ranked, usage, err)
	}
	classified, err := client.Classify(ctx, ClassificationRequest{Input: "visitor arrived", Questions: []ClassificationQuestion{{Name: "visitor", Prompt: "is this a visitor?"}}, Model: "classify"})
	if err != nil || classified.Answers[0].Value != "yes" {
		t.Fatalf("Classify = %+v, %v", classified, err)
	}
	file, err := client.UploadFile(ctx, "", FileUpload{Name: "doc.txt", MIMEType: "text/plain", Content: bytes.NewReader([]byte("uploaded"))})
	if err != nil || file.ID != "uploaded" || file.Name != "doc.txt" {
		t.Fatalf("UploadFile = %+v, %v", file, err)
	}
	if file, err := client.GetFile(ctx, "", "file-1"); err != nil || file.ID != "file-1" {
		t.Fatalf("GetFile = %+v, %v", file, err)
	}
	if err := client.DeleteFile(ctx, "", "file-1"); err != nil {
		t.Fatalf("DeleteFile = %v", err)
	}
}

func TestClientCapabilityValidationAndUnsupportedImplementations(t *testing.T) {
	client, _ := NewClient("p", map[string]Provider{"p": fullCapabilityProvider{}})
	for name, err := range map[string]error{
		"image":  func() error { _, err := client.GenerateImage(nil, ImageRequest{}); return err }(),
		"speech": func() error { _, err := client.SynthesizeSpeech(context.Background(), SpeechRequest{}); return err }(),
		"audio": func() error {
			_, err := client.Transcribe(context.Background(), TranscriptionRequest{Model: "m"})
			return err
		}(),
		"embedding": func() error {
			_, err := client.Embed(context.Background(), EmbeddingRequest{Model: "m", Inputs: []string{" "}})
			return err
		}(),
		"rerank": func() error {
			_, _, err := client.Rerank(context.Background(), RerankRequest{Query: "q", Model: "m"})
			return err
		}(),
		"classification": func() error {
			_, err := client.Classify(context.Background(), ClassificationRequest{Input: "x", Model: "m", Questions: []ClassificationQuestion{{Name: "x"}}})
			return err
		}(),
		"upload": func() error {
			_, err := client.UploadFile(context.Background(), "", FileUpload{Name: "x", MIMEType: "text/plain"})
			return err
		}(),
		"get":    func() error { _, err := client.GetFile(context.Background(), "", " "); return err }(),
		"delete": func() error { return client.DeleteFile(context.Background(), "", " ") }(),
	} {
		if !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s validation error = %v", name, err)
		}
	}
	if _, err := client.Transcribe(context.Background(), TranscriptionRequest{Model: "m", Audio: Media{MIMEType: "audio/wav"}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid media error = %v", err)
	}
	if _, err := client.Classify(context.Background(), ClassificationRequest{Input: "x", Model: "m", Questions: []ClassificationQuestion{{Name: " "}}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid classification question error = %v", err)
	}
	unsupported, _ := NewClient("p", map[string]Provider{"p": capabilityListProvider{capabilities: []Capability{CapabilitySpeechSynthesis}}})
	if _, err := unsupported.SynthesizeSpeech(context.Background(), SpeechRequest{Text: "x", Model: "m"}); !errors.Is(err, ErrUnsupportedCapability) {
		t.Fatalf("missing capability implementation error = %v", err)
	}
}

type recordingVectorStore struct {
	scope RetrievalScope
	query []float32
	limit int
}

func (s *recordingVectorStore) Index(context.Context, RetrievalScope, []Document, [][]float32) error {
	return nil
}
func (s *recordingVectorStore) Search(_ context.Context, scope RetrievalScope, query []float32, limit int) ([]Document, error) {
	s.scope, s.query, s.limit = scope, query, limit
	return []Document{{ID: "matching"}}, nil
}

func TestRetrieverEmbedsAndSearchesInsideTrustedScope(t *testing.T) {
	client, _ := NewClient("primary", map[string]Provider{"primary": fullCapabilityProvider{}})
	store := &recordingVectorStore{}
	retriever := Retriever{Client: client, Store: store}
	scope := RetrievalScope{TenantID: "tenant-a", ParticipantType: "user", ParticipantID: "4"}
	documents, err := retriever.Retrieve(context.Background(), scope, RetrievalRequest{Query: "guard", Model: "embed", Limit: 3})
	if err != nil || len(documents) != 1 || store.scope != scope || store.query[0] != 5 || store.limit != 3 {
		t.Fatalf("Retrieve = %+v, scope=%+v query=%v limit=%d err=%v", documents, store.scope, store.query, store.limit, err)
	}
	if _, err := (Retriever{}).Retrieve(context.Background(), scope, RetrievalRequest{Query: "x", Model: "m", Limit: 1}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("missing client/store error = %v", err)
	}
	for _, request := range []RetrievalRequest{{Query: "x", Model: "m"}, {Query: " ", Model: "m", Limit: 1}} {
		if _, err := retriever.Retrieve(context.Background(), scope, request); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("invalid retrieve request error = %v", err)
		}
	}
	if _, err := retriever.Retrieve(context.Background(), RetrievalScope{}, RetrievalRequest{Query: "x", Model: "m", Limit: 1}); !errors.Is(err, ErrConversationScope) {
		t.Fatalf("invalid scope error = %v", err)
	}
}

func ptrFloat64(value float64) *float64 { return &value }
