package openai

import (
	"encoding/base64"
	"strings"
	"testing"

	openaisdk "github.com/openai/openai-go"
	"lemmego.org/ai"
)

func TestMediaHelperValidation(t *testing.T) {
	for _, name := range []string{"", ".", "..", "../secret", `folder\\file`, "bad\nname"} {
		if safeFilename(name) {
			t.Errorf("safeFilename(%q) = true", name)
		}
	}
	if !safeFilename("brief.txt") {
		t.Fatal("safeFilename rejected an ordinary file name")
	}
	for _, id := range []string{"", " file-1", "file/1", "file?x=1", "file\\\\1", strings.Repeat("x", 256)} {
		if safeFileID(id) {
			t.Errorf("safeFileID(%q) = true", id)
		}
	}
	if !safeFileID("file-abc_123") {
		t.Fatal("safeFileID rejected a provider file ID")
	}
	for _, media := range []ai.Media{
		{URL: "https://example.test/image.png", MIMEType: "image/png"},
		{Data: []byte("image"), MIMEType: "image/svg+xml"},
		{Data: make([]byte, (50<<20)+1), MIMEType: "image/png"},
	} {
		if _, err := imageReader(media); err == nil {
			t.Errorf("imageReader(%+v) accepted invalid image", media)
		}
	}
	if _, err := audioFilename("audio/unknown"); err == nil {
		t.Fatal("audioFilename accepted an unsupported type")
	}
	if got, err := audioFilename("audio/wav"); err != nil || got != "audio.wav" {
		t.Fatalf("audioFilename = %q, %v", got, err)
	}
}

func TestImageSizingAndQualityValidation(t *testing.T) {
	for _, tc := range []struct{ model, ratio, want string }{
		{openaisdk.ImageModelGPTImage1, "square", "1024x1024"},
		{openaisdk.ImageModelGPTImage1, "landscape", "1536x1024"},
		{openaisdk.ImageModelGPTImage1, "portrait", "1024x1536"},
		{openaisdk.ImageModelDallE3, "16:9", "1792x1024"},
		{openaisdk.ImageModelDallE3, "9:16", "1024x1792"},
		{openaisdk.ImageModelDallE2, "square", "1024x1024"},
	} {
		got, err := imageSize(tc.model, tc.ratio)
		if err != nil || got != tc.want {
			t.Errorf("imageSize(%q,%q) = %q, %v", tc.model, tc.ratio, got, err)
		}
	}
	for _, tc := range []struct{ model, ratio string }{
		{"unknown", "square"}, {openaisdk.ImageModelDallE2, "landscape"}, {openaisdk.ImageModelDallE2, "portrait"}, {openaisdk.ImageModelGPTImage1, "wide"},
	} {
		if _, err := imageSize(tc.model, tc.ratio); err == nil {
			t.Errorf("imageSize(%q,%q) accepted invalid input", tc.model, tc.ratio)
		}
	}
	for _, tc := range []struct{ model, quality, want string }{
		{openaisdk.ImageModelDallE2, "", "standard"},
		{openaisdk.ImageModelDallE3, "hd", "hd"},
		{openaisdk.ImageModelGPTImage1, "medium", "medium"},
		{openaisdk.ImageModelDallE3, "standard", "standard"},
	} {
		got, err := imageQuality(tc.model, tc.quality)
		if err != nil || got != tc.want {
			t.Errorf("imageQuality(%q,%q) = %q, %v", tc.model, tc.quality, got, err)
		}
	}
	for _, tc := range []struct{ model, quality string }{
		{openaisdk.ImageModelGPTImage1, "standard"}, {openaisdk.ImageModelDallE2, "hd"}, {openaisdk.ImageModelDallE3, "high"}, {openaisdk.ImageModelGPTImage1, "ultra"},
	} {
		if _, err := imageQuality(tc.model, tc.quality); err == nil {
			t.Errorf("imageQuality(%q,%q) accepted invalid input", tc.model, tc.quality)
		}
	}
}

func TestDecodeImagesRejectsEmptyMalformedAndUnsupportedOutput(t *testing.T) {
	for _, response := range []*openaisdk.ImagesResponse{
		nil,
		{},
		{Data: []openaisdk.Image{{B64JSON: "not-base64"}}},
		{Data: []openaisdk.Image{{B64JSON: base64.StdEncoding.EncodeToString([]byte("x"))}}, OutputFormat: "tiff"},
	} {
		if _, err := decodeImages(response); err == nil {
			t.Errorf("decodeImages(%+v) accepted invalid response", response)
		}
	}
	if _, err := decodeImages(&openaisdk.ImagesResponse{Data: []openaisdk.Image{{}}}); err == nil || !strings.Contains(err.Error(), "omitted") {
		t.Fatalf("decodeImages missing bytes error = %v", err)
	}
}
