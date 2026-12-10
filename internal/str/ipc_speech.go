// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

type LLMSpeechFunc func(ctx context.Context, componentName string, req *llm.SpeechRequest) (*llm.SpeechResponse, error)

const (
	methodSpeechSynthesize = "speech/synthesize"

	maxSpeechParamsBytes = 1 << 20

	ipcCodeNoModelConfiguration = -32001
	ipcCodeModelUnavailable     = -32002

	speechErrorNoModelConfiguration = "no_model_configuration"
	speechErrorModelUnavailable     = "model_configuration_unavailable"
)

func (s *IPCServer) SetSpeech(fn LLMSpeechFunc) {
	s.llmSpeech = fn
}

type speechParams struct {
	Text         string          `json:"text"`
	Voice        string          `json:"voice,omitempty"`
	Speakers     []speechSpeaker `json:"speakers,omitempty"`
	LanguageCode string          `json:"language_code,omitempty"`
}

type speechSpeaker struct {
	Speaker string `json:"speaker"`
	Voice   string `json:"voice"`
}

type speechResult struct {
	Audio    []byte `json:"audio"`
	MIMEType string `json:"mime_type"`
	Model    string `json:"model,omitempty"`
}

func (s *IPCServer) handleSpeech(ctx context.Context, req ipcRequest) *ipcResponse {
	if s.llmSpeech == nil {
		return chatFailure(req.ID, ipcCodeNoModelConfiguration, speechErrorNoModelConfiguration, "speech synthesis not available")
	}
	if len(req.Params) > maxSpeechParamsBytes {
		return chatFailure(req.ID, ipcCodeInvalidParams, chatErrorInvalidRequest,
			fmt.Sprintf("request is %d bytes, over the %d byte limit", len(req.Params), maxSpeechParamsBytes))
	}
	var params speechParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return chatFailure(req.ID, ipcCodeInvalidParams, chatErrorInvalidRequest, fmt.Sprintf("invalid params: %v", err))
	}
	speechReq, err := params.toLLM()
	if err != nil {
		return chatFailure(req.ID, ipcCodeInvalidParams, chatErrorInvalidRequest, err.Error())
	}
	resp, err := s.llmSpeech(ctx, s.componentName, speechReq)
	if err != nil {
		return speechFailure(ctx, req.ID, err)
	}
	return &ipcResponse{JSONRPC: "2.0", ID: req.ID, Result: speechResult{Audio: resp.Audio, MIMEType: resp.MIMEType, Model: resp.Model}}
}

func (p speechParams) toLLM() (*llm.SpeechRequest, error) {
	if p.Text == "" {
		return nil, errors.New("text must not be empty")
	}
	if p.Voice != "" && len(p.Speakers) > 0 {
		return nil, errors.New("set voice or speakers, not both")
	}
	if p.LanguageCode != "" && p.Voice == "" && len(p.Speakers) == 0 {
		return nil, errors.New("language_code needs a voice or speakers")
	}
	req := &llm.SpeechRequest{Text: p.Text, Voice: p.Voice, LanguageCode: p.LanguageCode}
	for i, s := range p.Speakers {
		if s.Speaker == "" || s.Voice == "" {
			return nil, fmt.Errorf("speakers[%d]: speaker and voice are required", i)
		}
		req.Speakers = append(req.Speakers, llm.SpeakerVoice{Speaker: s.Speaker, Voice: s.Voice})
	}
	return req, nil
}

func speechFailure(ctx context.Context, id string, err error) *ipcResponse {
	switch {
	case errors.Is(err, errNoSpeechModelConfiguration):
		return chatFailure(id, ipcCodeNoModelConfiguration, speechErrorNoModelConfiguration, err.Error())
	case errors.Is(err, errSpeechModelUnavailable):
		return chatFailure(id, ipcCodeModelUnavailable, speechErrorModelUnavailable, llm.SanitizeErrorText(err))
	}
	code, category, message := speechCallFailure(ctx, err)
	return chatFailure(id, code, category, message)
}

const speechFailurePrefix = "speech synthesis failed: "

func speechCallFailure(ctx context.Context, err error) (code int, category, message string) {
	return ipcCodeLLMFailed, chatErrorCategory(ctx, err), speechFailurePrefix + llm.SanitizeErrorText(err)
}
