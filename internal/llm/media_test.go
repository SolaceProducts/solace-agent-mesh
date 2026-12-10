// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package llm

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/maximhq/bifrost/core/schemas"
)

const (
	generatedPNG       = "\x89PNG-generated"
	generatedPNGBase64 = "iVBORy1nZW5lcmF0ZWQ="
)

type recordedMediaRequest struct {
	path   string
	fields map[string]string
	files  map[string]string
}

func mediaServer(t *testing.T, status int, body string, got *recordedMediaRequest) string {
	t.Helper()
	server := mockOpenAIServer(t, func(w http.ResponseWriter, r *http.Request) {
		got.path = r.URL.Path
		got.fields, got.files = map[string]string{}, map[string]string{}
		if r.Header.Get("Content-Type") == "application/json" {
			var decoded map[string]any
			_ = json.NewDecoder(r.Body).Decode(&decoded)
			for k, v := range decoded {
				if s, ok := v.(string); ok {
					got.fields[k] = s
				}
			}
		} else if err := r.ParseMultipartForm(1 << 20); err == nil {
			for k, v := range r.MultipartForm.Value {
				got.fields[k] = v[0]
			}
			for k, headers := range r.MultipartForm.File {
				f, _ := headers[0].Open()
				data, _ := io.ReadAll(f)
				_ = f.Close()
				got.files[k] = string(data)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	})
	t.Cleanup(server.Close)
	return server.URL
}

const imageResponseBody = `{"created": 1, "data": [{"b64_json": "` + generatedPNGBase64 + `"}],
	"usage": {"input_tokens": 12, "output_tokens": 34, "total_tokens": 46}}`

func TestGenerateImage_SendsThePromptAndReturnsTheImageWithItsUsage(t *testing.T) {
	var got recordedMediaRequest
	client := newTestClientWithModel(t, mediaServer(t, http.StatusOK, imageResponseBody, &got), "gpt-image-1")

	resp, err := client.GenerateImage(t.Context(), &ImageGenerationRequest{Prompt: "a red fox", ExtraParams: map[string]any{"size": "1024x1024"}})
	if err != nil {
		t.Fatalf("GenerateImage: %v", err)
	}

	wantRequest := recordedMediaRequest{
		path:   "/v1/images/generations",
		fields: map[string]string{"model": "gpt-image-1", "prompt": "a red fox", "size": "1024x1024"},
		files:  map[string]string{},
	}
	if diff := cmp.Diff(wantRequest, got, cmp.AllowUnexported(recordedMediaRequest{})); diff != "" {
		t.Errorf("request mismatch (-want +got):\n%s", diff)
	}
	want := &ImageResponse{
		Images:   []GeneratedImage{{Data: []byte(generatedPNG)}},
		Model:    "openai/gpt-image-1",
		Usage:    &Usage{PromptTokens: 12, CompletionTokens: 34, TotalTokens: 46, CompletionImageTokens: new(34)},
		Attempts: 1,
	}
	if diff := cmp.Diff(want, resp); diff != "" {
		t.Errorf("GenerateImage mismatch (-want +got):\n%s", diff)
	}
}

func TestEditImage_SendsTheImageAndPromptAndReturnsTheEditedImage(t *testing.T) {
	var got recordedMediaRequest
	client := newTestClientWithModel(t, mediaServer(t, http.StatusOK, imageResponseBody, &got), "gpt-image-1")

	resp, err := client.EditImage(t.Context(), &ImageEditRequest{
		Prompt: "make it blue", Images: []InputImage{{Data: []byte("source-image"), MIMEType: "image/png"}},
	})
	if err != nil {
		t.Fatalf("EditImage: %v", err)
	}

	if got.path != "/v1/images/edits" || got.fields["prompt"] != "make it blue" || got.fields["model"] != "gpt-image-1" {
		t.Errorf("EditImage sent path %q fields %v, want /v1/images/edits with the prompt and model", got.path, got.fields)
	}
	if got.files["image[]"]+got.files["image"] != "source-image" {
		t.Errorf("EditImage sent files %v, want the source image", got.files)
	}
	if diff := cmp.Diff([]GeneratedImage{{Data: []byte(generatedPNG)}}, resp.Images); diff != "" {
		t.Errorf("EditImage images mismatch (-want +got):\n%s", diff)
	}
}

func TestTranscribe_SendsTheAudioAndReturnsTheTextWithItsUsage(t *testing.T) {
	var got recordedMediaRequest
	body := `{"text": "hello there", "usage": {"type": "tokens", "input_tokens": 20, "output_tokens": 5,
		"total_tokens": 25, "input_token_details": {"text_tokens": 0, "audio_tokens": 20}}}`
	client := newTestClientWithModel(t, mediaServer(t, http.StatusOK, body, &got), "gpt-4o-transcribe")

	resp, err := client.Transcribe(t.Context(), &TranscriptionRequest{Audio: []byte("wav-bytes"), Filename: "call.wav"})
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}

	if got.path != "/v1/audio/transcriptions" || got.fields["model"] != "gpt-4o-transcribe" || got.files["file"] != "wav-bytes" {
		t.Errorf("Transcribe sent path %q fields %v files %v, want the audio file and model on /v1/audio/transcriptions", got.path, got.fields, got.files)
	}
	want := &TranscriptionResponse{
		Text:     "hello there",
		Model:    "openai/gpt-4o-transcribe",
		Usage:    &Usage{PromptTokens: 20, CompletionTokens: 5, TotalTokens: 25, PromptAudioTokens: new(20)},
		Attempts: 1,
	}
	if diff := cmp.Diff(want, resp); diff != "" {
		t.Errorf("Transcribe mismatch (-want +got):\n%s", diff)
	}
}

func TestGenerateImage_AProviderRefusalIsAnLLMErrorWithItsStatus(t *testing.T) {
	var got recordedMediaRequest
	body := `{"error": {"message": "Your request was rejected", "type": "invalid_request_error", "code": "moderation_blocked"}}`
	client := newTestClientWithModel(t, mediaServer(t, http.StatusBadRequest, body, &got), "gpt-image-1")

	_, err := client.GenerateImage(t.Context(), &ImageGenerationRequest{Prompt: "a red fox"})

	llmErr, ok := errors.AsType[*Error](err)
	if !ok || llmErr.StatusCode != http.StatusBadRequest {
		t.Errorf("GenerateImage error = %v, want an *Error with status 400", err)
	}
}

func TestGenerateImage_WithNoModelFailsBeforeSending(t *testing.T) {
	var calls atomic.Int32
	server := mockOpenAIServer(t, func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	t.Cleanup(server.Close)
	client := newTestClientWithModel(t, server.URL, "")

	_, err := client.GenerateImage(t.Context(), &ImageGenerationRequest{Prompt: "a red fox"})

	if !errors.Is(err, ErrNoModel) || calls.Load() != 0 {
		t.Errorf("GenerateImage error = %v after %d requests, want ErrNoModel and none sent", err, calls.Load())
	}
}

func TestImageUsage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   *schemas.ImageUsage
		want *Usage
	}{
		{name: "no usage reported", in: nil, want: nil},
		{
			name: "output with no breakdown is all image tokens",
			in:   &schemas.ImageUsage{InputTokens: 10, OutputTokens: 40, TotalTokens: 50},
			want: &Usage{PromptTokens: 10, CompletionTokens: 40, TotalTokens: 50, CompletionImageTokens: new(40)},
		},
		{
			name: "a breakdown gives the image and reasoning parts",
			in: &schemas.ImageUsage{
				InputTokens: 18, OutputTokens: 40, TotalTokens: 58,
				InputTokensDetails:  &schemas.ImageTokenDetails{TextTokens: 10, ImageTokens: 8},
				OutputTokensDetails: &schemas.ImageTokenDetails{TextTokens: 4, ImageTokens: 30, ReasoningTokens: 6},
			},
			want: &Usage{PromptTokens: 18, CompletionTokens: 40, TotalTokens: 58, ReasoningTokens: 6,
				PromptImageTokens: new(8), CompletionImageTokens: new(30)},
		},
		{
			name: "a missing total is the sum of input and output",
			in:   &schemas.ImageUsage{InputTokens: 10, OutputTokens: 40},
			want: &Usage{PromptTokens: 10, CompletionTokens: 40, TotalTokens: 50, CompletionImageTokens: new(40)},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if diff := cmp.Diff(tc.want, imageUsage(tc.in)); diff != "" {
				t.Errorf("imageUsage(%+v) mismatch (-want +got):\n%s", tc.in, diff)
			}
		})
	}
}

func TestTranscriptionUsage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   *schemas.TranscriptionUsage
		want *Usage
	}{
		{name: "no usage reported", in: nil, want: nil},
		{
			name: "duration-billed usage carries no tokens",
			in:   &schemas.TranscriptionUsage{Type: "duration", Seconds: new(12.5)},
			want: nil,
		},
		{
			name: "token usage without a breakdown leaves the audio count unreported",
			in:   &schemas.TranscriptionUsage{Type: "tokens", InputTokens: new(20), OutputTokens: new(5)},
			want: &Usage{PromptTokens: 20, CompletionTokens: 5, TotalTokens: 25},
		},
		{
			name: "a breakdown gives the audio part of the input",
			in: &schemas.TranscriptionUsage{Type: "tokens", InputTokens: new(20), OutputTokens: new(5), TotalTokens: new(25),
				InputTokenDetails: &schemas.TranscriptionUsageInputTokenDetails{TextTokens: 2, AudioTokens: 18}},
			want: &Usage{PromptTokens: 20, CompletionTokens: 5, TotalTokens: 25, PromptAudioTokens: new(18)},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if diff := cmp.Diff(tc.want, transcriptionUsage(tc.in)); diff != "" {
				t.Errorf("transcriptionUsage(%+v) mismatch (-want +got):\n%s", tc.in, diff)
			}
		})
	}
}
