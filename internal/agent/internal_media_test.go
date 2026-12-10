// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/spend"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func mediaToolSpend() *llm.SpendAttribution {
	return &llm.SpendAttribution{UserSub: "user-1", Surface: string(spend.SurfaceTool), ToolName: "edit_image_with_gemini", TaskID: "task-1"}
}

func TestAToolsMediaCallsRunOnTheBoundModelConfigurationAndAreKeyedToIt(t *testing.T) {
	f := newSpendFixture(t, true)
	platform := serveModels(t, f, modelCatalog{chat: map[string]string{"media-alias": "media-provider-model"}})
	toolCtx := &tool.Context{}
	f.agent.installInternalLLMCallbacks(toolCtx, nil, &TaskExecutionState{}, mediaToolSpend())

	generated, generateErr := toolCtx.InternalGenerateImage(t.Context(), "media-alias",
		tool.ImageGenerationRequest{Prompt: "a red fox", ExtraParams: map[string]any{"size": "1024x1024"}})
	edited, editErr := toolCtx.InternalEditImage(t.Context(), "media-alias",
		tool.ImageEditRequest{Prompt: "make it blue", Images: []tool.InputImage{{Data: []byte("source-image"), MIMEType: "image/png"}}})
	transcribed, transcribeErr := toolCtx.InternalTranscribe(t.Context(), "media-alias",
		tool.TranscriptionRequest{Audio: []byte("wav-bytes"), Filename: "call.wav"})

	for _, err := range []error{generateErr, editErr, transcribeErr} {
		if err != nil {
			t.Fatalf("media call on media-alias: %v", err)
		}
	}
	served := platform.clients["media-provider-model"]
	ignoreSpend := cmp.Options{
		cmpopts.IgnoreFields(llm.ImageGenerationRequest{}, "Spend"),
		cmpopts.IgnoreFields(llm.ImageEditRequest{}, "Spend"),
		cmpopts.IgnoreFields(llm.TranscriptionRequest{}, "Spend"),
	}
	wantSent := []any{
		[]llm.ImageGenerationRequest{{Prompt: "a red fox", ExtraParams: map[string]any{"size": "1024x1024"}}},
		[]llm.ImageEditRequest{{Prompt: "make it blue", Images: []llm.InputImage{{Data: []byte("source-image"), MIMEType: "image/png"}}}},
		[]llm.TranscriptionRequest{{Audio: []byte("wav-bytes"), Filename: "call.wav"}},
	}
	if diff := cmp.Diff(wantSent, []any{served.generations, served.edits, served.transcriptions}, ignoreSpend); diff != "" {
		t.Errorf("requests reaching the bound client mismatch (-want +got):\n%s", diff)
	}
	wantImages := &tool.GeneratedImages{Images: []tool.GeneratedImage{{Data: []byte(mockGeneratedImage)}}}
	if diff := cmp.Diff([]any{wantImages, wantImages, &tool.Transcription{Text: mockTranscript}}, []any{generated, edited, transcribed}); diff != "" {
		t.Errorf("results returned to the tool mismatch (-want +got):\n%s", diff)
	}
	for _, e := range f.recordedCount(t, 3) {
		if e.ModelKey != "media-alias" || e.ModelConfigID != platform.ids["media-alias"] || e.ToolName != "edit_image_with_gemini" {
			t.Errorf("event keyed %s/%s for tool %s, want media-alias/%s for edit_image_with_gemini", e.ModelKey, e.ModelConfigID, e.ToolName, platform.ids["media-alias"])
		}
	}
}

func TestAMultimodalToolCallUsesItsModelOnlyWhenItNamesABoundModelConfiguration(t *testing.T) {
	f := newSpendFixture(t, true)
	serveModels(t, f, modelCatalog{chat: map[string]string{"media-alias": "media-provider-model"}})
	tests := []struct {
		name string
		opts tool.InternalLLMCallMultimodalOpts
		want string
	}{
		{name: "an explicit model wins", opts: tool.InternalLLMCallMultimodalOpts{Model: "explicit-model", ModelConfigIfBound: "media-alias"}, want: "explicit-model"},
		{name: "a bound model configuration", opts: tool.InternalLLMCallMultimodalOpts{ModelConfigIfBound: "media-alias"}, want: "media-alias"},
		{name: "a name that is no model configuration", opts: tool.InternalLLMCallMultimodalOpts{ModelConfigIfBound: "provider-audio-model"}, want: ""},
		{name: "no model at all", opts: tool.InternalLLMCallMultimodalOpts{}, want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := f.agent.multimodalModel(t.Context(), tc.opts); got != tc.want {
				t.Errorf("multimodalModel(%+v) = %q, want %q", tc.opts, got, tc.want)
			}
		})
	}
}

func TestAToolsMediaCallSaysWhetherItsModelConfigurationIsMissingOrCouldNotBeResolved(t *testing.T) {
	f := newSpendFixture(t, true)
	serveModels(t, f, modelCatalog{unreachable: []string{"flaky-alias"}})
	toolCtx := &tool.Context{}
	f.agent.installInternalLLMCallbacks(toolCtx, nil, &TaskExecutionState{}, mediaToolSpend())
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	tests := []struct {
		name            string
		ctx             context.Context
		modelConfig     string
		wantMissing     bool
		wantUnavailable bool
	}{
		{name: "a name the platform has no configuration for", ctx: t.Context(), modelConfig: "dall-e-3", wantMissing: true},
		{name: "a platform fetch that fails", ctx: t.Context(), modelConfig: "flaky-alias", wantUnavailable: true},
		{name: "a canceled call", ctx: canceled, modelConfig: "flaky-alias"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := toolCtx.InternalGenerateImage(tc.ctx, tc.modelConfig, tool.ImageGenerationRequest{Prompt: "a red fox"})

			if err == nil {
				t.Fatal("InternalGenerateImage succeeded, want an error")
			}
			if got := errors.Is(err, tool.ErrNoModelConfiguration); got != tc.wantMissing {
				t.Errorf("errors.Is(%v, ErrNoModelConfiguration) = %t, want %t", err, got, tc.wantMissing)
			}
			if got := errors.Is(err, tool.ErrModelConfigurationUnavailable); got != tc.wantUnavailable {
				t.Errorf("errors.Is(%v, ErrModelConfigurationUnavailable) = %t, want %t", err, got, tc.wantUnavailable)
			}
		})
	}
}
