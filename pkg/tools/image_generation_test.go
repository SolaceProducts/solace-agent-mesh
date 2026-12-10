// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tools

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const spentBudgetMessage = "the mesh usage budget is used up until 2099-11-01T00:00:00Z"

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(tinyPNGBase64)
	if err != nil {
		t.Fatalf("decode tinyPNGBase64: %v", err)
	}
	return data
}

func countingProvider(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &requests
}

func TestMediaTools_ASpentBudgetRefusesTheDirectCallBeforeTheProvider(t *testing.T) {
	t.Parallel()
	providerURL, requests := countingProvider(t)
	directKeys := map[string]any{"model": "provider-model", "api_key": "key", "api_base": providerURL}
	geminiKeys := map[string]any{"gemini_api_key": "key", "gemini_api_base": providerURL}
	audio := &tool.Artifact{Filename: "call.wav", Version: 1, MIMEType: "audio/wav", Content: []byte("wav")}
	image := &tool.Artifact{Filename: "input.png", Version: 1, Content: tinyPNG(t)}
	tests := []struct {
		name string
		tool tool.BuiltinTool
		args map[string]any
	}{
		{name: "create_image_from_description", tool: NewCreateImageFromDescriptionTool(directKeys),
			args: map[string]any{"image_description": "a red fox"}},
		{name: "transcribe_audio", tool: NewTranscribeAudioTool(directKeys),
			args: map[string]any{"input_audio": audio}},
		{name: "generate_image_with_gemini", tool: NewGenerateImageWithGeminiTool(geminiKeys),
			args: map[string]any{"image_description": "a red fox"}},
		{name: "edit_image_with_gemini", tool: NewEditImageWithGeminiTool(geminiKeys),
			args: map[string]any{"input_image": image, "edit_prompt": "make it blue"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			toolCtx := newImageToolContext(t)
			toolCtx.CheckSpendBudget = func() error { return errors.New(spentBudgetMessage) }

			res, err := tc.tool.Execute(t.Context(), tc.args, toolCtx)

			if err != nil {
				t.Fatalf("%s Execute: %v", tc.name, err)
			}
			if res.Status != tool.StatusError || res.Message != spentBudgetMessage {
				t.Errorf("%s result = %q %q, want an error carrying the budget refusal", tc.name, res.Status, res.Message)
			}
		})
	}
	t.Cleanup(func() {
		if n := requests.Load(); n != 0 {
			t.Errorf("the provider received %d requests while the budget was spent, want none", n)
		}
	})
}

func TestMediaTools_AFailedCallOnAModelConfigurationIsReportedWithoutFallingBackToTheToolsOwnKey(t *testing.T) {
	t.Parallel()
	providerURL, requests := countingProvider(t)
	directKeys := map[string]any{"model": "media-model", "api_key": "key", "api_base": providerURL}
	geminiKeys := map[string]any{"model": "media-model", "gemini_api_key": "key", "gemini_api_base": providerURL}
	audio := &tool.Artifact{Filename: "call.wav", Version: 1, MIMEType: "audio/wav", Content: []byte("wav")}
	image := &tool.Artifact{Filename: "input.png", Version: 1, Content: tinyPNG(t)}
	tests := []struct {
		name string
		tool tool.BuiltinTool
		args map[string]any
	}{
		{name: "create_image_from_description", tool: NewCreateImageFromDescriptionTool(directKeys),
			args: map[string]any{"image_description": "a red fox"}},
		{name: "transcribe_audio", tool: NewTranscribeAudioTool(directKeys),
			args: map[string]any{"input_audio": audio}},
		{name: "generate_image_with_gemini", tool: NewGenerateImageWithGeminiTool(geminiKeys),
			args: map[string]any{"image_description": "a red fox"}},
		{name: "edit_image_with_gemini", tool: NewEditImageWithGeminiTool(geminiKeys),
			args: map[string]any{"input_image": image, "edit_prompt": "make it blue"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			providerDown := &llm.Error{StatusCode: http.StatusBadGateway, Message: "upstream unavailable"}
			toolCtx := newImageToolContext(t)
			toolCtx.InternalGenerateImage = func(context.Context, string, tool.ImageGenerationRequest) (*tool.GeneratedImages, error) {
				return nil, providerDown
			}
			toolCtx.InternalEditImage = func(context.Context, string, tool.ImageEditRequest) (*tool.GeneratedImages, error) {
				return nil, providerDown
			}
			toolCtx.InternalTranscribe = func(context.Context, string, tool.TranscriptionRequest) (*tool.Transcription, error) {
				return nil, providerDown
			}

			res, err := tc.tool.Execute(t.Context(), tc.args, toolCtx)

			if err != nil {
				t.Fatalf("%s Execute: %v", tc.name, err)
			}
			if res.Status != tool.StatusError || res.ErrorCode != "DISPATCH_BACKEND_5XX" {
				t.Errorf("%s result = %q code %q (%q), want an error coded for the provider's 502", tc.name, res.Status, res.ErrorCode, res.Message)
			}
		})
	}
	t.Cleanup(func() {
		if n := requests.Load(); n != 0 {
			t.Errorf("the tools' own provider received %d requests after a model configuration failed, want none", n)
		}
	})
}

type recordedImageCall struct {
	modelConfig string
	generate    *tool.ImageGenerationRequest
	edit        *tool.ImageEditRequest
}

func modelConfigImageContext(t *testing.T, got *recordedImageCall) *tool.Context {
	t.Helper()
	toolCtx := newImageToolContext(t)
	images := &tool.GeneratedImages{Model: "openai/provider-media-model", Images: []tool.GeneratedImage{{Data: tinyPNG(t), MIMEType: "image/png"}}}
	toolCtx.InternalGenerateImage = func(_ context.Context, modelConfig string, req tool.ImageGenerationRequest) (*tool.GeneratedImages, error) {
		got.modelConfig, got.generate = modelConfig, &req
		return images, nil
	}
	toolCtx.InternalEditImage = func(_ context.Context, modelConfig string, req tool.ImageEditRequest) (*tool.GeneratedImages, error) {
		got.modelConfig, got.edit = modelConfig, &req
		return images, nil
	}
	toolCtx.CheckSpendBudget = func() error { return errors.New("the direct path must not be taken") }
	return toolCtx
}

func TestGenerateImageWithGemini_OnAModelConfigurationGeneratesThroughItWithoutAnAPIKey(t *testing.T) {
	t.Parallel()
	var got recordedImageCall
	tl := NewGenerateImageWithGeminiTool(map[string]any{"model": "media-model"})

	res, err := tl.Execute(t.Context(), map[string]any{"image_description": "a red fox", "output_filename": "fox"}, modelConfigImageContext(t, &got))

	if err != nil || res.Status != tool.StatusSuccess {
		t.Fatalf("Execute = %+v, %v; want success", res, err)
	}
	want := recordedImageCall{modelConfig: "media-model", generate: &tool.ImageGenerationRequest{Prompt: "a red fox"}}
	if diff := cmp.Diff(want, got, cmp.AllowUnexported(recordedImageCall{})); diff != "" {
		t.Errorf("image call mismatch (-want +got):\n%s", diff)
	}
	if res.Data["output_filename"] != "fox.png" {
		t.Errorf("output_filename = %v, want fox.png", res.Data["output_filename"])
	}
	if res.Data["model_used"] != "openai/provider-media-model" {
		t.Errorf("model_used = %v, want the model the configuration sent", res.Data["model_used"])
	}
}

func TestEditImageWithGemini_OnAModelConfigurationEditsThroughItWithoutAnAPIKey(t *testing.T) {
	t.Parallel()
	var got recordedImageCall
	tl := NewEditImageWithGeminiTool(map[string]any{"pro_model": "media-pro-model"})
	source := tinyPNG(t)

	res, err := tl.Execute(t.Context(), map[string]any{
		"input_image":   &tool.Artifact{Filename: "input.png", Version: 1, Content: source},
		"edit_prompt":   "make it blue",
		"use_pro_model": true,
	}, modelConfigImageContext(t, &got))

	if err != nil || res.Status != tool.StatusSuccess {
		t.Fatalf("Execute = %+v, %v; want success", res, err)
	}
	want := recordedImageCall{modelConfig: "media-pro-model", edit: &tool.ImageEditRequest{
		Prompt: "make it blue", Images: []tool.InputImage{{Data: source, MIMEType: "image/png"}},
	}}
	if diff := cmp.Diff(want, got, cmp.AllowUnexported(recordedImageCall{})); diff != "" {
		t.Errorf("image call mismatch (-want +got):\n%s", diff)
	}
	if len(res.DataObjects) != 1 || string(res.DataObjects[0].Content) != string(source) {
		t.Fatalf("edited image = %+v, want the image the model configuration returned", res.DataObjects)
	}
	if got := res.DataObjects[0].Metadata["editing_model"]; got != "openai/provider-media-model" {
		t.Errorf("editing_model = %v, want the model the configuration sent", got)
	}
}

func TestGenerateImageWithGemini_ANameThatIsNoModelConfigurationNeedsTheAPIKey(t *testing.T) {
	t.Parallel()
	toolCtx := newImageToolContext(t)
	toolCtx.InternalGenerateImage = func(context.Context, string, tool.ImageGenerationRequest) (*tool.GeneratedImages, error) {
		return nil, tool.ErrNoModelConfiguration
	}
	tl := NewGenerateImageWithGeminiTool(map[string]any{"model": "gemini-image-model"})

	res, err := tl.Execute(t.Context(), map[string]any{"image_description": "a red fox"}, toolCtx)

	if err != nil || res.Status != tool.StatusError || res.Message != "'gemini_api_key' configuration is missing in tool_config." {
		t.Errorf("Execute = %+v, %v; want the missing gemini_api_key error", res, err)
	}
}

func TestCreateImageFromDescription_RejectsAModelConfigurationResultWithNoUsableImage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		images      []tool.GeneratedImage
		wantMessage string
	}{
		{name: "no image returned", images: nil, wantMessage: "Image generation API did not return valid image data."},
		{name: "an image URL on a non-public address", images: []tool.GeneratedImage{{URL: "http://127.0.0.1:9/fox.png"}},
			wantMessage: "image URL returned by API points to a non-public address"},
		{name: "neither image data nor a URL", images: []tool.GeneratedImage{{MIMEType: "image/png"}},
			wantMessage: "No valid image data (URL or b64_json) found in response."},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			toolCtx := newImageToolContext(t)
			toolCtx.InternalGenerateImage = func(context.Context, string, tool.ImageGenerationRequest) (*tool.GeneratedImages, error) {
				return &tool.GeneratedImages{Model: "openai/provider-media-model", Images: tc.images}, nil
			}
			tl := NewCreateImageFromDescriptionTool(map[string]any{"model": "media-model"})

			res, err := tl.Execute(t.Context(), map[string]any{"image_description": "a red fox"}, toolCtx)

			if err != nil || res.Status != tool.StatusError || res.Message != tc.wantMessage {
				t.Errorf("Execute = %+v, %v; want an error %q", res, err, tc.wantMessage)
			}
		})
	}
}

func TestMediaTools_TheDirectPathNeedsTheToolsOwnKeyAndBase(t *testing.T) {
	t.Parallel()
	audio := &tool.Artifact{Filename: "call.wav", Version: 1, MIMEType: "audio/wav", Content: []byte("wav")}
	tests := []struct {
		name        string
		tool        tool.BuiltinTool
		args        map[string]any
		wantMessage string
	}{
		{name: "create_image_from_description without api_key",
			tool:        NewCreateImageFromDescriptionTool(map[string]any{"model": "dall-e-3", "api_base": "https://images.example.com"}),
			args:        map[string]any{"image_description": "a red fox"},
			wantMessage: "'api_key' configuration is missing in tool_config."},
		{name: "create_image_from_description without api_base",
			tool:        NewCreateImageFromDescriptionTool(map[string]any{"model": "dall-e-3", "api_key": "key"}),
			args:        map[string]any{"image_description": "a red fox"},
			wantMessage: "'api_base' configuration is missing in tool_config."},
		{name: "transcribe_audio without api_key",
			tool:        NewTranscribeAudioTool(map[string]any{"model": "whisper-1", "api_base": "https://audio.example.com"}),
			args:        map[string]any{"input_audio": audio},
			wantMessage: "'api_key' configuration is missing in tool_config."},
		{name: "transcribe_audio without api_base",
			tool:        NewTranscribeAudioTool(map[string]any{"model": "whisper-1", "api_key": "key"}),
			args:        map[string]any{"input_audio": audio},
			wantMessage: "'api_base' configuration is missing in tool_config."},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			toolCtx := newImageToolContext(t)
			toolCtx.InternalGenerateImage = func(context.Context, string, tool.ImageGenerationRequest) (*tool.GeneratedImages, error) {
				return nil, tool.ErrNoModelConfiguration
			}
			toolCtx.InternalTranscribe = func(context.Context, string, tool.TranscriptionRequest) (*tool.Transcription, error) {
				return nil, tool.ErrNoModelConfiguration
			}

			res, err := tc.tool.Execute(t.Context(), tc.args, toolCtx)

			if err != nil || res.Status != tool.StatusError || res.Message != tc.wantMessage {
				t.Errorf("%s Execute = %+v, %v; want an error %q", tc.name, res, err, tc.wantMessage)
			}
		})
	}
}

func TestMediaTools_AModelConfigurationThatCannotBeResolvedFallsBackOnlyToTheToolsOwnKey(t *testing.T) {
	t.Parallel()
	audio := &tool.Artifact{Filename: "call.wav", Version: 1, MIMEType: "audio/wav", Content: []byte("wav")}
	image := &tool.Artifact{Filename: "input.png", Version: 1, Content: tinyPNG(t)}
	tools := []struct {
		name   string
		keyKey string
		newFn  func(map[string]any) tool.BuiltinTool
		args   map[string]any
	}{
		{name: "create_image_from_description", keyKey: "api_key",
			newFn: func(c map[string]any) tool.BuiltinTool { return NewCreateImageFromDescriptionTool(c) },
			args:  map[string]any{"image_description": "a red fox"}},
		{name: "transcribe_audio", keyKey: "api_key",
			newFn: func(c map[string]any) tool.BuiltinTool { return NewTranscribeAudioTool(c) },
			args:  map[string]any{"input_audio": audio}},
		{name: "generate_image_with_gemini", keyKey: "gemini_api_key",
			newFn: func(c map[string]any) tool.BuiltinTool { return NewGenerateImageWithGeminiTool(c) },
			args:  map[string]any{"image_description": "a red fox"}},
		{name: "edit_image_with_gemini", keyKey: "gemini_api_key",
			newFn: func(c map[string]any) tool.BuiltinTool { return NewEditImageWithGeminiTool(c) },
			args:  map[string]any{"input_image": image, "edit_prompt": "make it blue"}},
	}
	for _, tc := range tools {
		for _, withKey := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/own key %t", tc.name, withKey), func(t *testing.T) {
				t.Parallel()
				providerURL, requests := countingProvider(t)
				baseKey := strings.Replace(tc.keyKey, "_key", "_base", 1)
				config := map[string]any{"model": "media-model", baseKey: providerURL}
				if withKey {
					config[tc.keyKey] = "key"
				}
				unavailable := fmt.Errorf("%w: platform fetch timed out", tool.ErrModelConfigurationUnavailable)
				toolCtx := newImageToolContext(t)
				toolCtx.InternalGenerateImage = func(context.Context, string, tool.ImageGenerationRequest) (*tool.GeneratedImages, error) {
					return nil, unavailable
				}
				toolCtx.InternalEditImage = func(context.Context, string, tool.ImageEditRequest) (*tool.GeneratedImages, error) {
					return nil, unavailable
				}
				toolCtx.InternalTranscribe = func(context.Context, string, tool.TranscriptionRequest) (*tool.Transcription, error) {
					return nil, unavailable
				}

				res, err := tc.newFn(config).Execute(t.Context(), tc.args, toolCtx)

				if err != nil || res.Status != tool.StatusError {
					t.Fatalf("Execute = %+v, %v; want an error result (the provider stub answers 500)", res, err)
				}
				reachedProvider := requests.Load() > 0
				if reachedProvider != withKey {
					t.Errorf("tool's own provider reached = %t, want %t (result %q)", reachedProvider, withKey, res.Message)
				}
				if !withKey && !strings.Contains(res.Message, "could not be resolved") {
					t.Errorf("message = %q, want the resolution failure reported", res.Message)
				}
			})
		}
	}
}

func TestGeminiImageTools_TheDefaultModelNeverConsultsAModelConfiguration(t *testing.T) {
	t.Parallel()
	image := &tool.Artifact{Filename: "input.png", Version: 1, Content: tinyPNG(t)}
	tests := []struct {
		name  string
		newFn func(map[string]any) tool.BuiltinTool
		args  map[string]any
	}{
		{name: "generate_image_with_gemini",
			newFn: func(c map[string]any) tool.BuiltinTool { return NewGenerateImageWithGeminiTool(c) },
			args:  map[string]any{"image_description": "a red fox"}},
		{name: "edit_image_with_gemini",
			newFn: func(c map[string]any) tool.BuiltinTool { return NewEditImageWithGeminiTool(c) },
			args:  map[string]any{"input_image": image, "edit_prompt": "make it blue", "use_pro_model": true}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			providerURL, requests := countingProvider(t)
			config := map[string]any{"gemini_api_key": "key", "gemini_api_base": providerURL}
			var consulted atomic.Bool
			toolCtx := newImageToolContext(t)
			toolCtx.InternalGenerateImage = func(context.Context, string, tool.ImageGenerationRequest) (*tool.GeneratedImages, error) {
				consulted.Store(true)
				return nil, tool.ErrNoModelConfiguration
			}
			toolCtx.InternalEditImage = func(context.Context, string, tool.ImageEditRequest) (*tool.GeneratedImages, error) {
				consulted.Store(true)
				return nil, tool.ErrNoModelConfiguration
			}

			if _, err := tc.newFn(config).Execute(t.Context(), tc.args, toolCtx); err != nil {
				t.Fatalf("Execute: %v", err)
			}

			if consulted.Load() {
				t.Error("the built-in default model was resolved as a model configuration, want the tool's own key used directly")
			}
			if requests.Load() == 0 {
				t.Error("the tool's own provider was never called")
			}
		})
	}
}

func TestGenerateImageWithGemini_ReadsAModelConfigurationsImageURLThroughTheSafeFetch(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		images      []tool.GeneratedImage
		wantMessage string
	}{
		{name: "an image URL on a non-public address", images: []tool.GeneratedImage{{URL: "http://127.0.0.1:9/fox.png"}},
			wantMessage: "image URL returned by API points to a non-public address"},
		{name: "neither image data nor a URL", images: []tool.GeneratedImage{{MIMEType: "image/png"}},
			wantMessage: "No image data received from Gemini API."},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			toolCtx := newImageToolContext(t)
			toolCtx.InternalGenerateImage = func(context.Context, string, tool.ImageGenerationRequest) (*tool.GeneratedImages, error) {
				return &tool.GeneratedImages{Model: "openai/provider-media-model", Images: tc.images}, nil
			}
			tl := NewGenerateImageWithGeminiTool(map[string]any{"model": "media-model"})

			res, err := tl.Execute(t.Context(), map[string]any{"image_description": "a red fox"}, toolCtx)

			if err != nil || res.Status != tool.StatusError || res.Message != tc.wantMessage {
				t.Errorf("Execute = %+v, %v; want an error %q", res, err, tc.wantMessage)
			}
		})
	}
}
