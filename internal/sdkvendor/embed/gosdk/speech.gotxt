// Copyright Solace Corporation
//
// Use of this software is governed by the Apache License, Version 2.0
// (Apache-2.0) included in the LICENSE-APACHE file.

package samtoolsdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	methodSpeechSynthesize      = "speech/synthesize"
	ipcCodeMethodNotFound       = -32601
	ipcCodeNoModelConfiguration = -32001
	ipcCodeModelUnavailable     = -32002
)

// ErrNoSpeechModel is returned by Synthesize when the tool's tool_config
// "model" names no model configuration, or the STR offers no speech calls (an
// older STR, or one without a model service). A tool that has its own provider
// key can then call the provider itself. The STR checks the invocation's budget
// before it reports a missing model configuration, so a budget that is spent
// fails with an *LLMError of category ChatErrorBudgetExhausted instead.
var ErrNoSpeechModel = errors.New("samtoolsdk: no model configuration for speech")

// ErrSpeechModelUnavailable is returned by Synthesize when the STR could not
// look up the model configuration that the tool's tool_config "model" may name,
// for example while the platform is unreachable. A tool that has its own
// provider key can call the provider itself; a tool without one should report
// the error.
var ErrSpeechModelUnavailable = errors.New("samtoolsdk: speech model configuration could not be resolved")

// SpeakerVoice assigns a prebuilt voice to one named speaker of a
// multi-speaker script.
type SpeakerVoice struct {
	Speaker string `json:"speaker"`
	Voice   string `json:"voice"`
}

// SpeechRequest is the text to speak. Set Voice for a single voice or Speakers
// for a multi-speaker script, not both. LanguageCode is a BCP-47 code such as
// en-US and needs Voice or Speakers; empty lets the model choose.
type SpeechRequest struct {
	Text         string         `json:"text"`
	Voice        string         `json:"voice,omitempty"`
	Speakers     []SpeakerVoice `json:"speakers,omitempty"`
	LanguageCode string         `json:"language_code,omitempty"`
}

// SpeechResult is the synthesized audio. MIMEType is audio/wav.
type SpeechResult struct {
	Audio    []byte `json:"audio"`
	MIMEType string `json:"mime_type"`
	Model    string `json:"model,omitempty"`
}

// Synthesize turns text into speech on the model configuration named by the
// tool's tool_config "model" key. The STR picks the model, checks and books the
// call against the invocation's budget, and releases the tool's compute slot
// while the call is in flight. It returns ErrNoSpeechModel when there is no
// such model configuration and ErrSpeechModelUnavailable when the STR could
// not look it up; other failures come back as *LLMError.
func (tc *ToolContext) Synthesize(ctx context.Context, req SpeechRequest) (*SpeechResult, error) {
	if tc.speechFn != nil {
		return tc.speechFn(ctx, req)
	}
	if tc.ipc == nil {
		return nil, fmt.Errorf("%w: no IPC connection to STR", ErrNoSpeechModel)
	}
	return tc.ipc.Synthesize(ctx, req)
}

func (c *ipcClient) Synthesize(ctx context.Context, req SpeechRequest) (*SpeechResult, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultLLMCallTimeout)
		defer cancel()
	}
	raw, err := c.roundTrip(ctx, methodSpeechSynthesize, req)
	if rpcErr, ok := errors.AsType[*ipcError](err); ok {
		switch rpcErr.Code {
		case ipcCodeMethodNotFound, ipcCodeNoModelConfiguration:
			return nil, fmt.Errorf("%w: %s", ErrNoSpeechModel, rpcErr.Message)
		case ipcCodeModelUnavailable:
			return nil, fmt.Errorf("%w: %s", ErrSpeechModelUnavailable, rpcErr.Message)
		}
		return nil, rpcErr.toLLMError()
	}
	if err != nil {
		return nil, err
	}
	var result SpeechResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("unmarshaling speech result: %w", err)
	}
	return &result, nil
}
