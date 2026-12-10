// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package llm

import (
	"context"
	"errors"

	"github.com/maximhq/bifrost/core/schemas"
)

var errNoSpeechAudio = errors.New("speech provider returned no audio")

const (
	speechResponseFormat = "wav"
	speechMIMEType       = "audio/wav"
)

type SpeechRequest struct {
	Model        string
	Text         string
	Voice        string
	Speakers     []SpeakerVoice
	LanguageCode string
	Spend        *SpendAttribution
}

type SpeakerVoice struct {
	Speaker string
	Voice   string
}

type SpeechResponse struct {
	Audio    []byte
	MIMEType string
	Model    string
	Usage    *Usage
	Attempts int
}

func (c *BifrostClient) Synthesize(ctx context.Context, req *SpeechRequest) (*SpeechResponse, error) {
	model, err := c.mediaModel(req.Model)
	if err != nil {
		return nil, err
	}
	provider := c.wireProviderFor(model)
	params := &schemas.SpeechParameters{VoiceConfig: speechVoice(req), ResponseFormat: speechResponseFormat}
	setSpeechLanguage(params, provider, req.LanguageCode)
	bfReq := &schemas.BifrostSpeechRequest{
		Provider: provider,
		Model:    model,
		Input:    &schemas.SpeechInput{Input: req.Text},
		Params:   params,
	}
	resp, attempts, err := sendMedia(ctx, c, "speech", len(params.ExtraParams) > 0,
		func(bfCtx *schemas.BifrostContext) (*schemas.BifrostSpeechResponse, *schemas.BifrostError) {
			return c.bf.SpeechRequest(bfCtx, bfReq)
		})
	if err != nil {
		return nil, err
	}
	if len(resp.Audio) == 0 {
		return nil, &Error{Message: errNoSpeechAudio.Error(), Provider: string(provider),
			BilledUsage: speechUsage(resp.Usage), Attempts: attempts}
	}
	return &SpeechResponse{
		Audio:    resp.Audio,
		MIMEType: speechMIMEType,
		Model:    c.sentModel(model),
		Usage:    speechUsage(resp.Usage),
		Attempts: attempts,
	}, nil
}

func speechVoice(req *SpeechRequest) *schemas.SpeechVoiceInput {
	if len(req.Speakers) > 0 {
		speakers := make([]schemas.VoiceConfig, 0, len(req.Speakers))
		for _, s := range req.Speakers {
			speakers = append(speakers, schemas.VoiceConfig{Speaker: s.Speaker, Voice: s.Voice})
		}
		return &schemas.SpeechVoiceInput{MultiVoiceConfig: speakers}
	}
	if req.Voice == "" {
		return nil
	}
	return &schemas.SpeechVoiceInput{Voice: new(req.Voice)}
}

var speechProvidersWithLanguageCode = map[schemas.ModelProvider]bool{
	schemas.Azure:      true,
	schemas.Elevenlabs: true,
	schemas.Sarvam:     true,
}

func setSpeechLanguage(params *schemas.SpeechParameters, provider schemas.ModelProvider, languageCode string) {
	switch {
	case languageCode == "":
	case provider == schemas.Gemini:
		params.ExtraParams = languageCodeAsGeminiPassthrough(languageCode)
	case speechProvidersWithLanguageCode[provider]:
		params.LanguageCode = &languageCode
	}
}

func languageCodeAsGeminiPassthrough(languageCode string) map[string]any {
	return map[string]any{
		"generationConfig": map[string]any{
			"speechConfig": map[string]any{"languageCode": languageCode},
		},
	}
}

func speechUsage(u *schemas.SpeechUsage) *Usage {
	if u == nil || u.InputTokens == 0 && u.OutputTokens == 0 {
		return nil
	}
	usage := &Usage{
		PromptTokens:          u.InputTokens,
		CompletionTokens:      u.OutputTokens,
		TotalTokens:           u.TotalTokens,
		CompletionAudioTokens: reportedCount(u.OutputTokens),
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	if d := u.InputTokenDetails; d != nil {
		usage.PromptAudioTokens = reportedCount(d.AudioTokens)
	}
	return usage
}
