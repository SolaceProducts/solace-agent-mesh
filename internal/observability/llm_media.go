// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package observability

import (
	"context"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

var _ llm.MediaClient = (*InstrumentedLLMClient)(nil)

func (c *InstrumentedLLMClient) GenerateImage(ctx context.Context, req *llm.ImageGenerationRequest) (*llm.ImageResponse, error) {
	return llm.WithMedia(c.inner, func(media llm.MediaClient) (*llm.ImageResponse, error) {
		return media.GenerateImage(ctx, req)
	})
}

func (c *InstrumentedLLMClient) EditImage(ctx context.Context, req *llm.ImageEditRequest) (*llm.ImageResponse, error) {
	return llm.WithMedia(c.inner, func(media llm.MediaClient) (*llm.ImageResponse, error) {
		return media.EditImage(ctx, req)
	})
}

func (c *InstrumentedLLMClient) Transcribe(ctx context.Context, req *llm.TranscriptionRequest) (*llm.TranscriptionResponse, error) {
	return llm.WithMedia(c.inner, func(media llm.MediaClient) (*llm.TranscriptionResponse, error) {
		return media.Transcribe(ctx, req)
	})
}

func (c *InstrumentedLLMClient) Synthesize(ctx context.Context, req *llm.SpeechRequest) (*llm.SpeechResponse, error) {
	return llm.WithMedia(c.inner, func(media llm.MediaClient) (*llm.SpeechResponse, error) {
		return media.Synthesize(ctx, req)
	})
}
