// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/SolaceProducts/solace-agent-mesh/internal/awe/bindings"
	"github.com/SolaceProducts/solace-agent-mesh/internal/budget"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
	"github.com/SolaceProducts/solace-agent-mesh/internal/samapp"
	"github.com/SolaceProducts/solace-agent-mesh/internal/spend"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

type ToolModelResolver struct {
	unbound sync.Map
}

func (r *ToolModelResolver) Resolve(ctx context.Context, reg runtime.ModelBindings, name string) (llm.Client, map[string]any, error) {
	if reg == nil || name == "" || r.knownUnbound(reg, name) {
		return nil, nil, tool.ErrNoModelConfiguration
	}
	client, raw, err := reg.ResolveWithRawOrFetch(ctx, name)
	switch {
	case err == nil:
		return client, raw, nil
	case errors.Is(err, bindings.ErrAliasUnbound), errors.Is(err, bindings.ErrNotChatModel):
		r.unbound.Store(name, struct{}{})
		return nil, nil, tool.ErrNoModelConfiguration
	}
	return nil, nil, fmt.Errorf("resolve model configuration %q: %w", name, err)
}

func (r *ToolModelResolver) knownUnbound(reg runtime.ModelBindings, name string) bool {
	if _, remembered := r.unbound.Load(name); !remembered {
		return false
	}
	_, err := reg.ModelClient(name)
	return err != nil
}

type ToolMedia struct {
	Models      *ToolModelResolver
	Bindings    runtime.ModelBindings
	Publisher   *spend.Publisher
	Gate        *budget.Gate
	Attribution *llm.SpendAttribution
	OnModel     func(modelConfig string)
	OnUsage     func(modelConfig string, usage llm.Usage)
}

func InstallToolMedia(toolCtx *tool.Context, m ToolMedia) {
	toolCtx.InternalGenerateImage = func(ctx context.Context, modelConfig string, req tool.ImageGenerationRequest) (*tool.GeneratedImages, error) {
		media, attribution, err := m.client(ctx, modelConfig)
		if err != nil {
			return nil, err
		}
		resp, err := media.GenerateImage(ctx, &llm.ImageGenerationRequest{
			Prompt: req.Prompt, ExtraParams: req.ExtraParams, Spend: attribution,
		})
		return m.generatedImages(modelConfig, resp, err)
	}
	toolCtx.InternalEditImage = func(ctx context.Context, modelConfig string, req tool.ImageEditRequest) (*tool.GeneratedImages, error) {
		media, attribution, err := m.client(ctx, modelConfig)
		if err != nil {
			return nil, err
		}
		images := make([]llm.InputImage, 0, len(req.Images))
		for _, img := range req.Images {
			images = append(images, llm.InputImage{Data: img.Data, MIMEType: img.MIMEType})
		}
		resp, err := media.EditImage(ctx, &llm.ImageEditRequest{
			Prompt: req.Prompt, Images: images, ExtraParams: req.ExtraParams, Spend: attribution,
		})
		return m.generatedImages(modelConfig, resp, err)
	}
	toolCtx.InternalTranscribe = func(ctx context.Context, modelConfig string, req tool.TranscriptionRequest) (*tool.Transcription, error) {
		media, attribution, err := m.client(ctx, modelConfig)
		if err != nil {
			return nil, err
		}
		resp, err := media.Transcribe(ctx, &llm.TranscriptionRequest{
			Audio: req.Audio, Filename: req.Filename, Spend: attribution,
		})
		if err != nil {
			return nil, err
		}
		m.recordUsage(modelConfig, resp.Usage)
		return &tool.Transcription{Text: resp.Text, Model: resp.Model}, nil
	}
	toolCtx.CheckSpendBudget = func() error {
		return spend.CheckBudget(m.Gate, m.Attribution)
	}
}

func (m ToolMedia) client(ctx context.Context, modelConfig string) (llm.MediaClient, *llm.SpendAttribution, error) {
	client, raw, err := m.Models.Resolve(ctx, m.Bindings, modelConfig)
	switch {
	case err == nil:
	case errors.Is(err, tool.ErrNoModelConfiguration), ctx.Err() != nil:
		return nil, nil, err
	default:
		return nil, nil, fmt.Errorf("%w: %w", tool.ErrModelConfigurationUnavailable, err)
	}
	boundModel, _ := raw["model"].(string)
	media, err := llm.AsMediaClient(spend.NewMeteredClient(client, boundModel, m.Publisher, m.Gate))
	if err != nil {
		return nil, nil, err
	}
	if m.OnModel != nil {
		m.OnModel(modelConfig)
	}
	return media, internalCallSpend(m.Attribution, modelConfig, samapp.ModelConfigID(raw)), nil
}

func (m ToolMedia) generatedImages(modelConfig string, resp *llm.ImageResponse, err error) (*tool.GeneratedImages, error) {
	if err != nil {
		return nil, err
	}
	m.recordUsage(modelConfig, resp.Usage)
	out := &tool.GeneratedImages{Model: resp.Model, Images: make([]tool.GeneratedImage, 0, len(resp.Images))}
	for _, img := range resp.Images {
		out.Images = append(out.Images, tool.GeneratedImage{Data: img.Data, URL: img.URL, MIMEType: img.MIMEType})
	}
	return out, nil
}

func (m ToolMedia) recordUsage(modelConfig string, usage *llm.Usage) {
	if m.OnUsage != nil && usage != nil {
		m.OnUsage(modelConfig, *usage)
	}
}

func (a *Agent) toolMedia(state *TaskExecutionState, sinks internalCallSinks) ToolMedia {
	m := ToolMedia{
		Models:      &a.toolModels,
		Bindings:    a.svc.Bindings(),
		Publisher:   a.spendPublisher,
		Gate:        a.svc.BudgetGate(),
		Attribution: sinks.attribution,
	}
	if state != nil {
		m.OnModel = state.usageFacts.recordToolModel
	}
	if sinks.usage != nil {
		m.OnUsage = sinks.usage.record
	}
	return m
}
