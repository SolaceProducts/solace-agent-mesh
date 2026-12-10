// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package bindings

import (
	"context"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

var _ llm.MediaClient = (*modelBinding)(nil)

func (b *modelBinding) GenerateImage(ctx context.Context, req *llm.ImageGenerationRequest) (*llm.ImageResponse, error) {
	return onLiveMediaClient(b, func(media llm.MediaClient) (*llm.ImageResponse, error) {
		return media.GenerateImage(ctx, req)
	})
}

func (b *modelBinding) EditImage(ctx context.Context, req *llm.ImageEditRequest) (*llm.ImageResponse, error) {
	return onLiveMediaClient(b, func(media llm.MediaClient) (*llm.ImageResponse, error) {
		return media.EditImage(ctx, req)
	})
}

func (b *modelBinding) Transcribe(ctx context.Context, req *llm.TranscriptionRequest) (*llm.TranscriptionResponse, error) {
	return onLiveMediaClient(b, func(media llm.MediaClient) (*llm.TranscriptionResponse, error) {
		return media.Transcribe(ctx, req)
	})
}

func (b *modelBinding) Synthesize(ctx context.Context, req *llm.SpeechRequest) (*llm.SpeechResponse, error) {
	return onLiveMediaClient(b, func(media llm.MediaClient) (*llm.SpeechResponse, error) {
		return media.Synthesize(ctx, req)
	})
}

func onLiveMediaClient[T any](b *modelBinding, call func(llm.MediaClient) (T, error)) (T, error) {
	var zero T
	live, err := b.acquire()
	if err != nil {
		return zero, err
	}
	defer live.leave()
	return llm.WithMedia(live.client, call)
}
