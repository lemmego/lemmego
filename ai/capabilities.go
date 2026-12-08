package ai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

// Capability names one independently supported operation. Providers report
// only capabilities they can actually perform; text generation does not imply
// image generation, embeddings, or structured output.
type Capability string

const (
	CapabilityText             Capability = "text"
	CapabilityTextStreaming    Capability = "text_streaming"
	CapabilityToolCalling      Capability = "tool_calling"
	CapabilityStructuredOutput Capability = "structured_output"
	CapabilityImageGeneration  Capability = "image_generation"
	CapabilitySpeechSynthesis  Capability = "speech_synthesis"
	CapabilityTranscription    Capability = "transcription"
	CapabilityEmbeddings       Capability = "embeddings"
	CapabilityVectorSearch     Capability = "vector_search"
	CapabilityReranking        Capability = "reranking"
	CapabilityClassification   Capability = "classification"
	CapabilityProviderFiles    Capability = "provider_files"
	CapabilityMultimodalInput  Capability = "multimodal_input"
	CapabilityImageInput       Capability = "image_input"
	CapabilityAudioInput       Capability = "audio_input"
	CapabilityVideoInput       Capability = "video_input"
)

var ErrUnsupportedCapability = errors.New("ai: provider does not support capability")

// CapabilityReporter lets provider adapters declare their supported feature
// set without coupling the core API to vendor SDK types.
type CapabilityReporter interface {
	Capabilities() []Capability
}

// ProviderDescriptor is a stable, provider-neutral capability summary.
type ProviderDescriptor struct {
	Name         string
	Capabilities []Capability
}

// Supports reports whether a descriptor contains capability.
func (d ProviderDescriptor) Supports(capability Capability) bool {
	for _, supported := range d.Capabilities {
		if supported == capability {
			return true
		}
	}
	return false
}

func collectCapabilities(provider Provider) (map[Capability]struct{}, []Capability, error) {
	reporter, ok := provider.(CapabilityReporter)
	if !ok {
		return map[Capability]struct{}{}, nil, nil
	}
	set := make(map[Capability]struct{})
	for _, capability := range reporter.Capabilities() {
		if capability == "" {
			return nil, nil, fmt.Errorf("%w: provider capability cannot be empty", ErrInvalidInput)
		}
		set[capability] = struct{}{}
	}
	list := make([]Capability, 0, len(set))
	for capability := range set {
		list = append(list, capability)
	}
	sort.Slice(list, func(i, j int) bool { return list[i] < list[j] })
	return set, list, nil
}

// ImageRequest describes image generation or editing.
type ImageRequest struct {
	Prompt      string
	Model       string
	Provider    string
	Input       []Media
	AspectRatio string
	Quality     string
	Count       int
}

// ImageResponse contains generated images and provider usage.
type ImageResponse struct {
	Images []Media
	Usage  Usage
}

// ImageGenerator creates or edits images.
type ImageGenerator interface {
	GenerateImage(context.Context, ImageRequest) (ImageResponse, error)
}

// SpeechRequest describes a text-to-speech request.
type SpeechRequest struct {
	Text     string
	Model    string
	Provider string
	Voice    string
	Format   string
}

// SpeechSynthesizer converts text into audio.
type SpeechSynthesizer interface {
	SynthesizeSpeech(context.Context, SpeechRequest) (SpeechResponse, error)
}

// TranscriptionRequest describes an audio-to-text request.
type TranscriptionRequest struct {
	Audio    Media
	Model    string
	Provider string
	Language string
}

// Transcriber converts audio into text.
type Transcriber interface {
	Transcribe(context.Context, TranscriptionRequest) (TranscriptionResponse, error)
}

// EmbeddingRequest describes one or more texts to embed.
type EmbeddingRequest struct {
	Inputs   []string
	Model    string
	Provider string
}

// EmbeddingResponse contains one vector for each input, in order.
type EmbeddingResponse struct {
	Vectors [][]float32
	Usage   Usage
}

// Embedder creates vector embeddings.
type Embedder interface {
	Embed(context.Context, EmbeddingRequest) (EmbeddingResponse, error)
}

// Document is a content record for vector retrieval.
type Document struct {
	ID       string
	Content  string
	Metadata map[string]any
}

// VectorStore stores and searches documents within an explicit trusted scope.
type VectorStore interface {
	Index(context.Context, RetrievalScope, []Document, [][]float32) error
	Search(context.Context, RetrievalScope, []float32, int) ([]Document, error)
}

// RerankRequest asks a provider to reorder candidate documents.
type RerankRequest struct {
	Query     string
	Documents []Document
	Model     string
	Provider  string
	Limit     int
}

// RankedDocument pairs a document with a relevance score and source index.
type RankedDocument struct {
	Document Document
	Score    float64
	Index    int
}

// Reranker sorts candidate documents by relevance to a query.
type Reranker interface {
	Rerank(context.Context, RerankRequest) ([]RankedDocument, Usage, error)
}

// ClassificationRequest describes fixed-choice or scored classification.
type ClassificationRequest struct {
	Input     string
	Questions []ClassificationQuestion
	Model     string
	Provider  string
}

// ClassificationQuestion describes a classification field.
type ClassificationQuestion struct {
	Name    string
	Prompt  string
	Choices []string
}

// ClassificationAnswer is one typed classification result.
type ClassificationAnswer struct {
	Name       string
	Value      string
	Confidence *float64
}

// ClassificationResponse contains answers in question order.
type ClassificationResponse struct {
	Answers []ClassificationAnswer
	Usage   Usage
}

// Classifier performs fixed-schema classification.
type Classifier interface {
	Classify(context.Context, ClassificationRequest) (ClassificationResponse, error)
}

// ProviderFile describes a file uploaded to a model provider.
type ProviderFile struct {
	ID       string
	Name     string
	MIMEType string
	Size     int64
}

// FileProvider manages provider-owned files.
type FileProvider interface {
	UploadFile(context.Context, FileUpload) (ProviderFile, error)
	GetFile(context.Context, string) (ProviderFile, error)
	DeleteFile(context.Context, string) error
}

// SpeechResponse contains synthesized audio and provider usage.
type SpeechResponse struct {
	Audio Media
	Usage Usage
}

// TranscriptionResponse contains recognized text and provider usage.
type TranscriptionResponse struct {
	Text  string
	Usage Usage
}

// FileUpload describes a file submitted to a provider-managed file store.
type FileUpload struct {
	Name     string
	MIMEType string
	Content  io.Reader
}

// RetrievalScope carries tenant and participant identity into vector search.
// Populate it only from authenticated application state.
type RetrievalScope struct {
	TenantID        string
	ParticipantType string
	ParticipantID   string
}

// RetrievalRequest describes a tenant-scoped semantic retrieval operation.
type RetrievalRequest struct {
	Query    string
	Provider string
	Model    string
	Limit    int
}

// Retriever turns a query into an embedding, searches a scoped vector store,
// and returns the selected documents.
type Retriever struct {
	Client *Client
	Store  VectorStore
}

// Retrieve embeds and searches the query using a scope supplied by trusted
// application context.
func (r Retriever) Retrieve(ctx context.Context, scope RetrievalScope, request RetrievalRequest) ([]Document, error) {
	if r.Client == nil || r.Store == nil {
		return nil, fmt.Errorf("%w: client and vector store are required", ErrInvalidInput)
	}
	if !validRetrievalScope(scope) {
		return nil, ErrConversationScope
	}
	if strings.TrimSpace(request.Query) == "" || strings.TrimSpace(request.Model) == "" || request.Limit < 1 {
		return nil, fmt.Errorf("%w: query, embedding model, and positive result limit are required", ErrInvalidInput)
	}
	embeddings, err := r.Client.Embed(ctx, EmbeddingRequest{Inputs: []string{request.Query}, Provider: request.Provider, Model: request.Model})
	if err != nil {
		return nil, err
	}
	if len(embeddings.Vectors) != 1 || len(embeddings.Vectors[0]) == 0 {
		return nil, fmt.Errorf("%w: provider returned no query embedding", ErrInvalidInput)
	}
	return r.Store.Search(ctx, scope, embeddings.Vectors[0], request.Limit)
}

func (m Media) Validate() error {
	if strings.TrimSpace(m.MIMEType) == "" || (m.URL == "") == (len(m.Data) == 0) {
		return fmt.Errorf("%w: media requires a MIME type and exactly one URL or data value", ErrInvalidInput)
	}
	return nil
}

func validRetrievalScope(scope RetrievalScope) bool {
	return strings.TrimSpace(scope.TenantID) != "" && strings.TrimSpace(scope.ParticipantType) != "" && strings.TrimSpace(scope.ParticipantID) != ""
}
