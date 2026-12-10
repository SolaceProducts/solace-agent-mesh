// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package observability

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

type mediaStubClient struct {
	stubClient
}

func (mediaStubClient) GenerateImage(context.Context, *llm.ImageGenerationRequest) (*llm.ImageResponse, error) {
	return &llm.ImageResponse{Model: "generated"}, nil
}

func (mediaStubClient) EditImage(context.Context, *llm.ImageEditRequest) (*llm.ImageResponse, error) {
	return &llm.ImageResponse{Model: "edited"}, nil
}

func (mediaStubClient) Transcribe(context.Context, *llm.TranscriptionRequest) (*llm.TranscriptionResponse, error) {
	return &llm.TranscriptionResponse{Model: "transcribed"}, nil
}

func (mediaStubClient) Synthesize(context.Context, *llm.SpeechRequest) (*llm.SpeechResponse, error) {
	return &llm.SpeechResponse{Model: "synthesized"}, nil
}

func instrumentedMediaCalls(t *testing.T, inner llm.Client) ([]string, []error) {
	t.Helper()
	c := NewInstrumentedLLMClient(inner, "test-model")
	generated, generateErr := c.GenerateImage(t.Context(), &llm.ImageGenerationRequest{})
	edited, editErr := c.EditImage(t.Context(), &llm.ImageEditRequest{})
	transcribed, transcribeErr := c.Transcribe(t.Context(), &llm.TranscriptionRequest{})
	synthesized, synthesizeErr := c.Synthesize(t.Context(), &llm.SpeechRequest{})
	var served []string
	for _, model := range []string{modelOf(generated), modelOf(edited), transcriptionModelOf(transcribed), speechModelOf(synthesized)} {
		if model != "" {
			served = append(served, model)
		}
	}
	return served, []error{generateErr, editErr, transcribeErr, synthesizeErr}
}

func modelOf(r *llm.ImageResponse) string {
	if r == nil {
		return ""
	}
	return r.Model
}

func transcriptionModelOf(r *llm.TranscriptionResponse) string {
	if r == nil {
		return ""
	}
	return r.Model
}

func speechModelOf(r *llm.SpeechResponse) string {
	if r == nil {
		return ""
	}
	return r.Model
}

func TestInstrumentedLLMClient_PassesEachMediaCallToItsInnerClient(t *testing.T) {
	t.Parallel()
	served, errs := instrumentedMediaCalls(t, &mediaStubClient{})

	if diff := cmp.Diff([]string{"generated", "edited", "transcribed", "synthesized"}, served); diff != "" {
		t.Errorf("media calls served (-want +got):\n%s", diff)
	}
	for _, err := range errs {
		if err != nil {
			t.Errorf("media call through the instrumented client: %v", err)
		}
	}
}

func TestInstrumentedLLMClient_RefusesMediaCallsOverAChatOnlyClient(t *testing.T) {
	t.Parallel()
	served, errs := instrumentedMediaCalls(t, &stubClient{})

	if len(served) != 0 {
		t.Errorf("a chat-only inner client served %v, want nothing", served)
	}
	for _, err := range errs {
		if !errors.Is(err, llm.ErrMediaUnsupported) {
			t.Errorf("media call over a chat-only client: err = %v, want llm.ErrMediaUnsupported", err)
		}
	}
}
