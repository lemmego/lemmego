// Package openai provides a Lemmego adapter for OpenAI and compatible model
// endpoints. It uses Genkit internally while exposing only lemmego.org/ai
// request, response, tool, and capability types.
package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	genkitai "github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
	genkitopenai "github.com/firebase/genkit/go/plugins/compat_oai/openai"
	openaisdk "github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
	"github.com/openai/openai-go/packages/param"

	"lemmego.org/ai"
	"lemmego.org/ai/internal/genkitadapter"
)

const defaultBaseURL = "https://api.openai.com/v1"

// Config configures one OpenAI-compatible endpoint.
type Config struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

// Provider adapts the OpenAI-compatible Genkit plugin to the Lemmego AI API.
type Provider struct {
	engine         *genkit.Genkit
	images         openaisdk.ImageService
	files          openaisdk.FileService
	speech         openaisdk.AudioSpeechService
	transcriptions openaisdk.AudioTranscriptionService
}

// New validates a provider configuration before it can make requests.
func New(config Config) (*Provider, error) {
	apiKey := strings.TrimSpace(config.APIKey)
	if apiKey == "" {
		return nil, errors.New("ai/openai: API key is required")
	}
	base := strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
	if base == "" {
		base = defaultBaseURL
	}
	parsed, err := url.Parse(base)
	if err != nil || parsed.Host == "" || !allowedScheme(parsed) || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("ai/openai: base URL must be an HTTP(S) origin or API path without credentials, query, or fragment")
	}
	if parsed.Scheme != "https" && !localHost(parsed.Hostname()) {
		return nil, errors.New("ai/openai: HTTPS is required except for localhost endpoints")
	}
	if config.HTTPClient == nil {
		config.HTTPClient = &http.Client{Timeout: 2 * time.Minute}
	}
	pluginOptions := []option.RequestOption{option.WithHTTPClient(config.HTTPClient), option.WithBaseURL(base)}
	engine := genkit.Init(context.Background(), genkit.WithPlugins(&genkitopenai.OpenAI{
		APIKey: apiKey,
		Opts:   pluginOptions,
	}))
	serviceOptions := []option.RequestOption{option.WithAPIKey(apiKey), option.WithHTTPClient(config.HTTPClient), option.WithBaseURL(base)}
	return &Provider{
		engine:         engine,
		images:         openaisdk.NewImageService(serviceOptions...),
		files:          openaisdk.NewFileService(serviceOptions...),
		speech:         openaisdk.NewAudioSpeechService(serviceOptions...),
		transcriptions: openaisdk.NewAudioTranscriptionService(serviceOptions...),
	}, nil
}

// Capabilities reports the operations implemented by this adapter.
func (p *Provider) Capabilities() []ai.Capability {
	return []ai.Capability{
		ai.CapabilityText,
		ai.CapabilityTextStreaming,
		ai.CapabilityToolCalling,
		ai.CapabilityStructuredOutput,
		ai.CapabilityImageInput,
		ai.CapabilityEmbeddings,
		ai.CapabilityImageGeneration,
		ai.CapabilitySpeechSynthesis,
		ai.CapabilityTranscription,
		ai.CapabilityProviderFiles,
	}
}

// UploadFile stores a bounded inline file with OpenAI using the user_data
// purpose. The adapter does not accept an implicit provider purpose because
// that can change how the provider uses or retains the file.
func (p *Provider) UploadFile(ctx context.Context, file ai.FileUpload) (ai.ProviderFile, error) {
	if p == nil || p.files.Options == nil {
		return ai.ProviderFile{}, ai.ErrNoProvider
	}
	name := strings.TrimSpace(file.Name)
	if ctx == nil || !safeFilename(name) || file.Content == nil {
		return ai.ProviderFile{}, fmt.Errorf("%w: context, safe file name, and content are required", ai.ErrInvalidInput)
	}
	data, err := io.ReadAll(io.LimitReader(file.Content, (50<<20)+1))
	if err != nil {
		return ai.ProviderFile{}, fmt.Errorf("ai/openai: read file: %w", err)
	}
	if len(data) == 0 || len(data) > 50<<20 {
		return ai.ProviderFile{}, fmt.Errorf("%w: file must be between 1 byte and 50 MiB", ai.ErrInvalidInput)
	}
	contentType := strings.TrimSpace(file.MIMEType)
	if contentType == "" {
		contentType = "application/octet-stream"
	} else {
		parsedType, _, err := mime.ParseMediaType(contentType)
		if err != nil {
			return ai.ProviderFile{}, fmt.Errorf("%w: invalid file MIME type", ai.ErrInvalidInput)
		}
		contentType = parsedType
	}
	reader := namedReader{Reader: bytes.NewReader(data), filename: name, contentType: contentType}
	result, err := p.files.New(ctx, openaisdk.FileNewParams{File: reader, Purpose: openaisdk.FilePurposeUserData})
	if err != nil {
		return ai.ProviderFile{}, fmt.Errorf("ai/openai: upload file: %w", err)
	}
	if result == nil || strings.TrimSpace(result.ID) == "" {
		return ai.ProviderFile{}, errors.New("ai/openai: file service returned no file ID")
	}
	return ai.ProviderFile{ID: result.ID, Name: result.Filename, MIMEType: contentType, Size: result.Bytes}, nil
}

// GetFile retrieves provider-owned file metadata.
func (p *Provider) GetFile(ctx context.Context, id string) (ai.ProviderFile, error) {
	if p == nil || p.files.Options == nil {
		return ai.ProviderFile{}, ai.ErrNoProvider
	}
	if ctx == nil || !safeFileID(id) {
		return ai.ProviderFile{}, fmt.Errorf("%w: context and file ID are required", ai.ErrInvalidInput)
	}
	result, err := p.files.Get(ctx, id)
	if err != nil {
		return ai.ProviderFile{}, fmt.Errorf("ai/openai: get file: %w", err)
	}
	if result == nil {
		return ai.ProviderFile{}, errors.New("ai/openai: file service returned no file")
	}
	return ai.ProviderFile{ID: result.ID, Name: result.Filename, Size: result.Bytes}, nil
}

// DeleteFile removes a provider-owned file.
func (p *Provider) DeleteFile(ctx context.Context, id string) error {
	if p == nil || p.files.Options == nil {
		return ai.ErrNoProvider
	}
	if ctx == nil || !safeFileID(id) {
		return fmt.Errorf("%w: context and file ID are required", ai.ErrInvalidInput)
	}
	result, err := p.files.Delete(ctx, id)
	if err != nil {
		return fmt.Errorf("ai/openai: delete file: %w", err)
	}
	if result == nil || !result.Deleted {
		return errors.New("ai/openai: file service did not confirm deletion")
	}
	return nil
}

func safeFilename(name string) bool {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsAny(name, `/\\`) {
		return false
	}
	for _, char := range name {
		if char < 0x20 || char == 0x7f {
			return false
		}
	}
	return true
}

func safeFileID(id string) bool {
	if id == "" || len(id) > 255 || strings.TrimSpace(id) != id {
		return false
	}
	for _, char := range id {
		if !((char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') || char == '-' || char == '_') {
			return false
		}
	}
	return true
}

// GenerateImage creates an image or edits the supplied inline source images.
// Remote input URLs are rejected so the adapter never fetches arbitrary hosts.
func (p *Provider) GenerateImage(ctx context.Context, request ai.ImageRequest) (ai.ImageResponse, error) {
	if p == nil || p.images.Options == nil {
		return ai.ImageResponse{}, ai.ErrNoProvider
	}
	if ctx == nil || strings.TrimSpace(request.Prompt) == "" {
		return ai.ImageResponse{}, fmt.Errorf("%w: context and prompt are required", ai.ErrInvalidInput)
	}
	model := strings.TrimSpace(request.Model)
	if model == "" {
		model = "gpt-image-1"
	}
	n := request.Count
	if n == 0 {
		n = 1
	}
	if n < 1 || n > 10 || (model == openaisdk.ImageModelDallE3 && n != 1) {
		return ai.ImageResponse{}, fmt.Errorf("%w: image count must be between 1 and 10, and dall-e-3 requires 1", ai.ErrInvalidInput)
	}
	size, err := imageSize(model, request.AspectRatio)
	if err != nil {
		return ai.ImageResponse{}, err
	}
	quality, err := imageQuality(model, request.Quality)
	if err != nil {
		return ai.ImageResponse{}, err
	}
	if len(request.Input) > 0 {
		if len(request.Input) > 16 || (model == openaisdk.ImageModelDallE2 && len(request.Input) != 1) || (model != openaisdk.ImageModelDallE2 && model != openaisdk.ImageModelGPTImage1) {
			return ai.ImageResponse{}, fmt.Errorf("%w: image editing supports gpt-image-1 with up to 16 images or dall-e-2 with one image", ai.ErrInvalidInput)
		}
		readers := make([]io.Reader, 0, len(request.Input))
		for _, input := range request.Input {
			reader, err := imageReader(input)
			if err != nil {
				return ai.ImageResponse{}, err
			}
			readers = append(readers, reader)
		}
		params := openaisdk.ImageEditParams{
			Image:          openaisdk.ImageEditParamsImageUnion{OfFileArray: readers},
			Prompt:         request.Prompt,
			Model:          model,
			N:              param.NewOpt(int64(n)),
			Size:           openaisdk.ImageEditParamsSize(size),
			Quality:        openaisdk.ImageEditParamsQuality(quality),
			ResponseFormat: openaisdk.ImageEditParamsResponseFormatB64JSON,
		}
		response, err := p.images.Edit(ctx, params)
		if err != nil {
			return ai.ImageResponse{}, fmt.Errorf("ai/openai: image edit failed: %w", err)
		}
		return decodeImages(response)
	}
	params := openaisdk.ImageGenerateParams{
		Prompt:         request.Prompt,
		Model:          model,
		N:              param.NewOpt(int64(n)),
		Size:           openaisdk.ImageGenerateParamsSize(size),
		Quality:        openaisdk.ImageGenerateParamsQuality(quality),
		ResponseFormat: openaisdk.ImageGenerateParamsResponseFormatB64JSON,
	}
	response, err := p.images.Generate(ctx, params)
	if err != nil {
		return ai.ImageResponse{}, fmt.Errorf("ai/openai: image generation failed: %w", err)
	}
	return decodeImages(response)
}

// SynthesizeSpeech returns generated audio bytes. The generated response is
// bounded to 32 MiB to avoid unbounded memory use.
func (p *Provider) SynthesizeSpeech(ctx context.Context, request ai.SpeechRequest) (ai.SpeechResponse, error) {
	if p == nil || p.speech.Options == nil {
		return ai.SpeechResponse{}, ai.ErrNoProvider
	}
	if ctx == nil || strings.TrimSpace(request.Text) == "" || strings.TrimSpace(request.Model) == "" || strings.TrimSpace(request.Voice) == "" {
		return ai.SpeechResponse{}, fmt.Errorf("%w: context, text, model, and voice are required", ai.ErrInvalidInput)
	}
	if len(request.Text) > 4096 {
		return ai.SpeechResponse{}, fmt.Errorf("%w: speech input exceeds 4096 characters", ai.ErrInvalidInput)
	}
	params := openaisdk.AudioSpeechNewParams{Input: request.Text, Model: request.Model, Voice: openaisdk.AudioSpeechNewParamsVoice(request.Voice)}
	if request.Format != "" {
		params.ResponseFormat = openaisdk.AudioSpeechNewParamsResponseFormat(request.Format)
	}
	response, err := p.speech.New(ctx, params)
	if err != nil {
		return ai.SpeechResponse{}, fmt.Errorf("ai/openai: speech synthesis failed: %w", err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, (32<<20)+1))
	if err != nil {
		return ai.SpeechResponse{}, fmt.Errorf("ai/openai: read synthesized audio: %w", err)
	}
	if len(data) > 32<<20 {
		return ai.SpeechResponse{}, fmt.Errorf("ai/openai: synthesized audio exceeds 32 MiB")
	}
	contentType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || contentType == "" {
		contentType = "audio/mpeg"
	}
	return ai.SpeechResponse{Audio: ai.Media{MIMEType: contentType, Data: data}}, nil
}

// Transcribe converts a bounded inline audio file into text. URL inputs are not
// fetched by the provider adapter.
func (p *Provider) Transcribe(ctx context.Context, request ai.TranscriptionRequest) (ai.TranscriptionResponse, error) {
	if p == nil || p.transcriptions.Options == nil {
		return ai.TranscriptionResponse{}, ai.ErrNoProvider
	}
	if ctx == nil || strings.TrimSpace(request.Model) == "" || len(request.Audio.Data) == 0 || request.Audio.URL != "" {
		return ai.TranscriptionResponse{}, fmt.Errorf("%w: context, model, and inline audio data are required", ai.ErrInvalidInput)
	}
	if len(request.Audio.Data) > 25<<20 {
		return ai.TranscriptionResponse{}, fmt.Errorf("%w: audio input exceeds 25 MiB", ai.ErrInvalidInput)
	}
	filename, err := audioFilename(request.Audio.MIMEType)
	if err != nil {
		return ai.TranscriptionResponse{}, err
	}
	reader := namedReader{Reader: bytes.NewReader(request.Audio.Data), filename: filename, contentType: request.Audio.MIMEType}
	params := openaisdk.AudioTranscriptionNewParams{File: reader, Model: request.Model}
	if request.Language != "" {
		params.Language = param.NewOpt(request.Language)
	}
	result, err := p.transcriptions.New(ctx, params)
	if err != nil {
		return ai.TranscriptionResponse{}, fmt.Errorf("ai/openai: transcription failed: %w", err)
	}
	return ai.TranscriptionResponse{Text: result.Text, Usage: ai.Usage{InputTokens: int(result.Usage.InputTokens), OutputTokens: int(result.Usage.OutputTokens)}}, nil
}

type namedReader struct {
	io.Reader
	filename, contentType string
}

func (r namedReader) Filename() string    { return r.filename }
func (r namedReader) ContentType() string { return r.contentType }

func imageReader(media ai.Media) (io.Reader, error) {
	if media.URL != "" || len(media.Data) == 0 {
		return nil, fmt.Errorf("%w: image edits require inline image data", ai.ErrInvalidInput)
	}
	if len(media.Data) > 50<<20 {
		return nil, fmt.Errorf("%w: image input exceeds 50 MiB", ai.ErrInvalidInput)
	}
	contentType, _, err := mime.ParseMediaType(strings.TrimSpace(media.MIMEType))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid image MIME type", ai.ErrInvalidInput)
	}
	ext, ok := map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/webp": "webp"}[strings.ToLower(contentType)]
	if !ok {
		return nil, fmt.Errorf("%w: unsupported image MIME type %q", ai.ErrInvalidInput, media.MIMEType)
	}
	return namedReader{Reader: bytes.NewReader(media.Data), filename: "image." + ext, contentType: media.MIMEType}, nil
}

func audioFilename(mimeType string) (string, error) {
	contentType, _, err := mime.ParseMediaType(strings.TrimSpace(mimeType))
	if err != nil {
		return "", fmt.Errorf("%w: invalid audio MIME type", ai.ErrInvalidInput)
	}
	ext, ok := map[string]string{"audio/wav": "wav", "audio/x-wav": "wav", "audio/mpeg": "mp3", "audio/mp3": "mp3", "audio/mp4": "mp4", "audio/x-m4a": "m4a", "audio/ogg": "ogg", "audio/flac": "flac", "audio/webm": "webm"}[strings.ToLower(contentType)]
	if !ok {
		return "", fmt.Errorf("%w: unsupported audio MIME type %q", ai.ErrInvalidInput, mimeType)
	}
	return "audio." + ext, nil
}

func imageSize(model, ratio string) (string, error) {
	if model != openaisdk.ImageModelGPTImage1 && model != openaisdk.ImageModelDallE2 && model != openaisdk.ImageModelDallE3 {
		return "", fmt.Errorf("%w: unsupported image model %q", ai.ErrInvalidInput, model)
	}
	switch strings.TrimSpace(ratio) {
	case "", "square":
		return "1024x1024", nil
	case "landscape", "16:9":
		if model == openaisdk.ImageModelDallE2 {
			return "", fmt.Errorf("%w: dall-e-2 supports square images only", ai.ErrInvalidInput)
		}
		if model == openaisdk.ImageModelDallE3 {
			return "1792x1024", nil
		}
		return "1536x1024", nil
	case "portrait", "9:16":
		if model == openaisdk.ImageModelDallE2 {
			return "", fmt.Errorf("%w: dall-e-2 supports square images only", ai.ErrInvalidInput)
		}
		if model == openaisdk.ImageModelDallE3 {
			return "1024x1792", nil
		}
		return "1024x1536", nil
	default:
		return "", fmt.Errorf("%w: unsupported image aspect ratio %q", ai.ErrInvalidInput, ratio)
	}
}

func imageQuality(model, quality string) (string, error) {
	switch strings.TrimSpace(quality) {
	case "":
		if model == openaisdk.ImageModelDallE2 {
			return "standard", nil
		}
		return "auto", nil
	case "auto":
		return quality, nil
	case "low", "medium", "high":
		if model != openaisdk.ImageModelGPTImage1 {
			return "", fmt.Errorf("%w: quality %q is supported only by gpt-image-1", ai.ErrInvalidInput, quality)
		}
		return quality, nil
	case "standard":
		if model == openaisdk.ImageModelGPTImage1 {
			return "", fmt.Errorf("%w: gpt-image-1 uses auto, low, medium, or high quality", ai.ErrInvalidInput)
		}
		return quality, nil
	case "hd":
		if model != openaisdk.ImageModelDallE3 {
			return "", fmt.Errorf("%w: hd quality is supported only by dall-e-3", ai.ErrInvalidInput)
		}
		return quality, nil
	default:
		return "", fmt.Errorf("%w: unsupported image quality %q", ai.ErrInvalidInput, quality)
	}
}

func decodeImages(response *openaisdk.ImagesResponse) (ai.ImageResponse, error) {
	if response == nil || len(response.Data) == 0 {
		return ai.ImageResponse{}, errors.New("ai/openai: image endpoint returned no image data")
	}
	format := strings.ToLower(string(response.OutputFormat))
	if format == "" {
		format = "png"
	}
	mimeType := map[string]string{"png": "image/png", "jpeg": "image/jpeg", "webp": "image/webp"}[format]
	if mimeType == "" {
		return ai.ImageResponse{}, fmt.Errorf("ai/openai: unsupported returned image format %q", format)
	}
	images := make([]ai.Media, 0, len(response.Data))
	for _, item := range response.Data {
		if item.B64JSON == "" {
			return ai.ImageResponse{}, errors.New("ai/openai: endpoint omitted inline image bytes")
		}
		data, err := base64.StdEncoding.DecodeString(item.B64JSON)
		if err != nil {
			return ai.ImageResponse{}, fmt.Errorf("ai/openai: decode image bytes: %w", err)
		}
		images = append(images, ai.Media{MIMEType: mimeType, Data: data})
	}
	return ai.ImageResponse{Images: images, Usage: ai.Usage{InputTokens: int(response.Usage.InputTokens), OutputTokens: int(response.Usage.OutputTokens)}}, nil
}

// Embed returns one vector for each input using Genkit's registered OpenAI
// compatible embedder. The model name selects the provider embedder at call
// time so the same adapter can target OpenAI and compatible services.
func (p *Provider) Embed(ctx context.Context, request ai.EmbeddingRequest) (ai.EmbeddingResponse, error) {
	if p == nil || p.engine == nil {
		return ai.EmbeddingResponse{}, ai.ErrNoProvider
	}
	if ctx == nil || strings.TrimSpace(request.Model) == "" || len(request.Inputs) == 0 {
		return ai.EmbeddingResponse{}, fmt.Errorf("%w: context, model, and input are required", ai.ErrInvalidInput)
	}
	for _, input := range request.Inputs {
		if strings.TrimSpace(input) == "" {
			return ai.EmbeddingResponse{}, fmt.Errorf("%w: embedding inputs cannot be empty", ai.ErrInvalidInput)
		}
	}
	response, err := genkit.Embed(ctx, p.engine,
		genkitai.WithEmbedder(genkitopenai.NewEmbedderRef(request.Model, nil)),
		genkitai.WithTextDocs(request.Inputs...),
	)
	if err != nil {
		return ai.EmbeddingResponse{}, fmt.Errorf("ai/openai: embedding failed: %w", err)
	}
	result := ai.EmbeddingResponse{Vectors: make([][]float32, 0, len(response.Embeddings))}
	for _, embedding := range response.Embeddings {
		if embedding == nil {
			return ai.EmbeddingResponse{}, fmt.Errorf("ai/openai: embedder returned an empty vector")
		}
		result.Vectors = append(result.Vectors, append([]float32(nil), embedding.Embedding...))
	}
	if len(result.Vectors) != len(request.Inputs) {
		return ai.EmbeddingResponse{}, fmt.Errorf("ai/openai: embedder returned %d vectors for %d inputs", len(result.Vectors), len(request.Inputs))
	}
	return result, nil
}

// Generate returns one completion without executing returned tool calls.
func (p *Provider) Generate(ctx context.Context, request ai.Request) (ai.Response, error) {
	return p.generate(ctx, request, nil)
}

// Stream sends text deltas through onText and returns the completed response.
func (p *Provider) Stream(ctx context.Context, request ai.Request, onText func(string) error) (ai.Response, error) {
	if onText == nil {
		return ai.Response{}, fmt.Errorf("%w: stream callback is required", ai.ErrInvalidInput)
	}
	return p.generate(ctx, request, onText)
}

func (p *Provider) generate(ctx context.Context, request ai.Request, onText func(string) error) (ai.Response, error) {
	if p == nil || p.engine == nil {
		return ai.Response{}, ai.ErrNoProvider
	}
	if ctx == nil {
		return ai.Response{}, fmt.Errorf("%w: context is required", ai.ErrInvalidInput)
	}
	if strings.TrimSpace(request.Model) == "" {
		return ai.Response{}, fmt.Errorf("%w: model is required", ai.ErrInvalidInput)
	}
	modelConfig := &openaisdk.ChatCompletionNewParams{}
	if request.MaxTokens > 0 {
		modelConfig.MaxCompletionTokens = openaisdk.Int(int64(request.MaxTokens))
	}
	if request.Temperature != nil {
		modelConfig.Temperature = openaisdk.Float(*request.Temperature)
	}
	model := genkitopenai.ModelRef(request.Model, modelConfig)
	response, err := genkitadapter.Generate(ctx, p.engine, request, model, onText)
	if err != nil {
		return ai.Response{}, fmt.Errorf("ai/openai: generation failed: %w", err)
	}
	return response, nil
}

func allowedScheme(parsed *url.URL) bool { return parsed.Scheme == "https" || parsed.Scheme == "http" }

func localHost(host string) bool { return host == "localhost" || host == "127.0.0.1" || host == "::1" }
