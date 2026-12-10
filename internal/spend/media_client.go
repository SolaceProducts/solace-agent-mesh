// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package spend

import (
	"cmp"
	"context"

	"github.com/SolaceProducts/solace-agent-mesh/internal/budget"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

func CheckBudget(gate *budget.Gate, attribution *llm.SpendAttribution) error {
	if gate == nil {
		return nil
	}
	return gate.CheckKnownBlock(attributedUser(attribution))
}

var (
	_ llm.MediaClient = (*gatedClient)(nil)
	_ llm.MediaClient = (*recordingClient)(nil)
)

func (c *gatedClient) GenerateImage(ctx context.Context, req *llm.ImageGenerationRequest) (*llm.ImageResponse, error) {
	return admitMedia(c, req.Spend, func(media llm.MediaClient) (*llm.ImageResponse, error) {
		return media.GenerateImage(ctx, req)
	})
}

func (c *gatedClient) EditImage(ctx context.Context, req *llm.ImageEditRequest) (*llm.ImageResponse, error) {
	return admitMedia(c, req.Spend, func(media llm.MediaClient) (*llm.ImageResponse, error) {
		return media.EditImage(ctx, req)
	})
}

func (c *gatedClient) Transcribe(ctx context.Context, req *llm.TranscriptionRequest) (*llm.TranscriptionResponse, error) {
	return admitMedia(c, req.Spend, func(media llm.MediaClient) (*llm.TranscriptionResponse, error) {
		return media.Transcribe(ctx, req)
	})
}

func (c *gatedClient) Synthesize(ctx context.Context, req *llm.SpeechRequest) (*llm.SpeechResponse, error) {
	return admitMedia(c, req.Spend, func(media llm.MediaClient) (*llm.SpeechResponse, error) {
		return media.Synthesize(ctx, req)
	})
}

func admitMedia[T any](c *gatedClient, attribution *llm.SpendAttribution, call func(llm.MediaClient) (T, error)) (T, error) {
	if err := c.gate.CheckKnownBlock(attributedUser(attribution)); err != nil {
		var zero T
		return zero, err
	}
	return llm.WithMedia(c.inner, call)
}

func (c *recordingClient) GenerateImage(ctx context.Context, req *llm.ImageGenerationRequest) (*llm.ImageResponse, error) {
	return llm.WithMedia(c.inner, func(media llm.MediaClient) (*llm.ImageResponse, error) {
		resp, err := media.GenerateImage(ctx, req)
		c.recordMedia(req.Spend, req.Model, imageCallResult(resp), err)
		return resp, err
	})
}

func (c *recordingClient) EditImage(ctx context.Context, req *llm.ImageEditRequest) (*llm.ImageResponse, error) {
	return llm.WithMedia(c.inner, func(media llm.MediaClient) (*llm.ImageResponse, error) {
		resp, err := media.EditImage(ctx, req)
		c.recordMedia(req.Spend, req.Model, imageCallResult(resp), err)
		return resp, err
	})
}

func (c *recordingClient) Transcribe(ctx context.Context, req *llm.TranscriptionRequest) (*llm.TranscriptionResponse, error) {
	return llm.WithMedia(c.inner, func(media llm.MediaClient) (*llm.TranscriptionResponse, error) {
		resp, err := media.Transcribe(ctx, req)
		var result *mediaCallResult
		if resp != nil {
			result = &mediaCallResult{model: resp.Model, usage: resp.Usage, attempts: resp.Attempts}
		}
		c.recordMedia(req.Spend, req.Model, result, err)
		return resp, err
	})
}

func (c *recordingClient) Synthesize(ctx context.Context, req *llm.SpeechRequest) (*llm.SpeechResponse, error) {
	return llm.WithMedia(c.inner, func(media llm.MediaClient) (*llm.SpeechResponse, error) {
		resp, err := media.Synthesize(ctx, req)
		var result *mediaCallResult
		if resp != nil {
			result = &mediaCallResult{model: resp.Model, usage: resp.Usage, attempts: resp.Attempts}
		}
		c.recordMedia(req.Spend, req.Model, result, err)
		return resp, err
	})
}

type mediaCallResult struct {
	model    string
	usage    *llm.Usage
	attempts int
}

func imageCallResult(resp *llm.ImageResponse) *mediaCallResult {
	if resp == nil {
		return nil
	}
	return &mediaCallResult{model: resp.Model, usage: resp.Usage, attempts: resp.Attempts}
}

func (c *recordingClient) recordMedia(attribution *llm.SpendAttribution, requestedModel string, result *mediaCallResult, err error) {
	if attribution == nil {
		return
	}
	end := callEnd{finished: err == nil, failed: err != nil}
	end.usage, end.attempts = billedUsage(err)
	if result != nil {
		end.model = result.model
		if result.usage != nil && hasTokens(*result.usage) {
			end.usage, end.attempts = result.usage, result.attempts
		}
	}
	c.record(attribution, cmp.Or(requestedModel, c.boundModel), end)
}
