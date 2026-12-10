// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package llm

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/maximhq/bifrost/core/schemas"
)

var ErrMediaUnsupported = errors.New("model client does not serve image, speech or transcription calls")

type MediaClient interface {
	GenerateImage(ctx context.Context, req *ImageGenerationRequest) (*ImageResponse, error)
	EditImage(ctx context.Context, req *ImageEditRequest) (*ImageResponse, error)
	Transcribe(ctx context.Context, req *TranscriptionRequest) (*TranscriptionResponse, error)
	Synthesize(ctx context.Context, req *SpeechRequest) (*SpeechResponse, error)
}

type ImageGenerationRequest struct {
	Model       string
	Prompt      string
	ExtraParams map[string]any
	Spend       *SpendAttribution
}

type ImageEditRequest struct {
	Model       string
	Prompt      string
	Images      []InputImage
	ExtraParams map[string]any
	Spend       *SpendAttribution
}

type InputImage struct {
	Data     []byte
	MIMEType string
}

type ImageResponse struct {
	Images   []GeneratedImage
	Model    string
	Usage    *Usage
	Attempts int
}

type GeneratedImage struct {
	Data     []byte
	URL      string
	MIMEType string
}

type TranscriptionRequest struct {
	Model    string
	Audio    []byte
	Filename string
	Spend    *SpendAttribution
}

type TranscriptionResponse struct {
	Text     string
	Model    string
	Usage    *Usage
	Attempts int
}

func AsMediaClient(c Client) (MediaClient, error) {
	media, ok := c.(MediaClient)
	if !ok {
		return nil, ErrMediaUnsupported
	}
	return media, nil
}

func WithMedia[T any](c Client, call func(MediaClient) (T, error)) (T, error) {
	media, err := AsMediaClient(c)
	if err != nil {
		var zero T
		return zero, err
	}
	return call(media)
}

var _ MediaClient = (*BifrostClient)(nil)

func (c *BifrostClient) GenerateImage(ctx context.Context, req *ImageGenerationRequest) (*ImageResponse, error) {
	model, err := c.mediaModel(req.Model)
	if err != nil {
		return nil, err
	}
	bfReq := &schemas.BifrostImageGenerationRequest{
		Provider: c.wireProviderFor(model),
		Model:    model,
		Input:    &schemas.ImageGenerationInput{Prompt: req.Prompt},
		Params:   &schemas.ImageGenerationParameters{ExtraParams: req.ExtraParams},
	}
	resp, attempts, err := sendMedia(ctx, c, "imageGeneration", len(req.ExtraParams) > 0,
		func(bfCtx *schemas.BifrostContext) (*schemas.BifrostImageGenerationResponse, *schemas.BifrostError) {
			return c.bf.ImageGenerationRequest(bfCtx, bfReq)
		})
	if err != nil {
		return nil, err
	}
	return c.imageResponse(resp, model, attempts)
}

func (c *BifrostClient) EditImage(ctx context.Context, req *ImageEditRequest) (*ImageResponse, error) {
	model, err := c.mediaModel(req.Model)
	if err != nil {
		return nil, err
	}
	images := make([]schemas.ImageInput, 0, len(req.Images))
	for _, img := range req.Images {
		images = append(images, schemas.ImageInput{Image: img.Data})
	}
	bfReq := &schemas.BifrostImageEditRequest{
		Provider: c.wireProviderFor(model),
		Model:    model,
		Input:    &schemas.ImageEditInput{Images: images, Prompt: req.Prompt},
		Params:   &schemas.ImageEditParameters{ExtraParams: req.ExtraParams},
	}
	resp, attempts, err := sendMedia(ctx, c, "imageEdit", len(req.ExtraParams) > 0,
		func(bfCtx *schemas.BifrostContext) (*schemas.BifrostImageGenerationResponse, *schemas.BifrostError) {
			return c.bf.ImageEditRequest(bfCtx, bfReq)
		})
	if err != nil {
		return nil, err
	}
	return c.imageResponse(resp, model, attempts)
}

func (c *BifrostClient) Transcribe(ctx context.Context, req *TranscriptionRequest) (*TranscriptionResponse, error) {
	model, err := c.mediaModel(req.Model)
	if err != nil {
		return nil, err
	}
	bfReq := &schemas.BifrostTranscriptionRequest{
		Provider: c.wireProviderFor(model),
		Model:    model,
		Input:    &schemas.TranscriptionInput{File: req.Audio, Filename: req.Filename},
		Params:   &schemas.TranscriptionParameters{Format: audioFileFormat(req.Filename)},
	}
	resp, attempts, err := sendMedia(ctx, c, "transcription", false,
		func(bfCtx *schemas.BifrostContext) (*schemas.BifrostTranscriptionResponse, *schemas.BifrostError) {
			return c.bf.TranscriptionRequest(bfCtx, bfReq)
		})
	if err != nil {
		return nil, err
	}
	return &TranscriptionResponse{
		Text:     resp.Text,
		Model:    c.sentModel(model),
		Usage:    transcriptionUsage(resp.Usage),
		Attempts: attempts,
	}, nil
}

func (c *BifrostClient) mediaModel(requested string) (string, error) {
	model := requested
	if model == "" {
		model = c.cfg.Model
	}
	if strings.TrimSpace(model) == "" {
		return "", fmt.Errorf("provider %q: %w", c.cfg.Provider, ErrNoModel)
	}
	return model, nil
}

func sendMedia[T any](ctx context.Context, c *BifrostClient, operation string, passesExtraParams bool,
	send func(*schemas.BifrostContext) (T, *schemas.BifrostError)) (T, int, error) {
	var zero T
	if err := c.injectOAuth2Token(ctx); err != nil {
		return zero, 0, err
	}
	return callWithRetries(ctx, c, operation, nil, c.baseTarget(), func(ctx context.Context, auth attemptAuth) (T, *schemas.BifrostError) {
		reqCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		bfCtx := c.bifrostContext(reqCtx, auth)
		if passesExtraParams {
			bfCtx.SetValue(schemas.BifrostContextKeyPassthroughExtraParams, true)
		}
		return send(bfCtx)
	})
}

func (c *BifrostClient) imageResponse(resp *schemas.BifrostImageGenerationResponse, model string, attempts int) (*ImageResponse, error) {
	out := &ImageResponse{Model: c.sentModel(model), Usage: imageUsage(resp.Usage), Attempts: attempts}
	mimeType := ""
	if resp.ImageGenerationResponseParameters != nil {
		mimeType = imageMIMEFromFormat(resp.OutputFormat)
	}
	for _, d := range resp.Data {
		img := GeneratedImage{URL: d.URL, MIMEType: mimeType}
		if d.B64JSON != "" {
			decoded, err := base64.StdEncoding.DecodeString(d.B64JSON)
			if err != nil {
				return nil, fmt.Errorf("decode generated image: %w", err)
			}
			img.Data = decoded
		}
		out.Images = append(out.Images, img)
	}
	return out, nil
}

func imageMIMEFromFormat(format string) string {
	switch strings.ToLower(strings.TrimPrefix(format, ".")) {
	case "png":
		return "image/png"
	case "jpeg", "jpg":
		return "image/jpeg"
	case "webp":
		return "image/webp"
	}
	return ""
}

func audioFileFormat(filename string) *string {
	dot := strings.LastIndexByte(filename, '.')
	if dot < 0 || dot == len(filename)-1 {
		return nil
	}
	return new(strings.ToLower(filename[dot+1:]))
}

func imageUsage(u *schemas.ImageUsage) *Usage {
	if u == nil {
		return nil
	}
	usage := &Usage{
		PromptTokens:     u.InputTokens,
		CompletionTokens: u.OutputTokens,
		TotalTokens:      u.TotalTokens,
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	if d := u.InputTokensDetails; d != nil {
		usage.PromptImageTokens = reportedCount(d.ImageTokens)
	}
	if d := u.OutputTokensDetails; d != nil {
		usage.CompletionImageTokens = reportedCount(d.ImageTokens)
		usage.ReasoningTokens = d.ReasoningTokens
	} else {
		usage.CompletionImageTokens = reportedCount(u.OutputTokens)
	}
	return usage
}

func transcriptionUsage(u *schemas.TranscriptionUsage) *Usage {
	if u == nil || u.InputTokens == nil && u.OutputTokens == nil {
		return nil
	}
	usage := &Usage{
		PromptTokens:     derefInt(u.InputTokens),
		CompletionTokens: derefInt(u.OutputTokens),
		TotalTokens:      derefInt(u.TotalTokens),
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	if d := u.InputTokenDetails; d != nil {
		usage.PromptAudioTokens = reportedCount(d.AudioTokens)
	}
	return usage
}

func derefInt(n *int) int {
	if n == nil {
		return 0
	}
	return *n
}
