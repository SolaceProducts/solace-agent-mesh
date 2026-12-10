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
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/budget"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

type speechWireResponse struct {
	Result *struct {
		Audio    []byte `json:"audio"`
		MIMEType string `json:"mime_type"`
		Model    string `json:"model"`
	} `json:"result"`
	Error *struct {
		Code    int           `json:"code"`
		Message string        `json:"message"`
		Data    chatErrorData `json:"data"`
	} `json:"error"`
}

type recordedSpeech struct {
	component string
	req       llm.SpeechRequest
}

func serveSpeech(t *testing.T, err error) (send func(params string) speechWireResponse, got *[]recordedSpeech) {
	t.Helper()
	var calls []recordedSpeech
	call := dialIPC(t, func(server *IPCServer) {
		server.SetSpeech(func(_ context.Context, component string, req *llm.SpeechRequest) (*llm.SpeechResponse, error) {
			calls = append(calls, recordedSpeech{component: component, req: *req})
			return &llm.SpeechResponse{Audio: []byte("RIFF-audio"), MIMEType: "audio/wav", Model: "gemini/gemini-tts"}, err
		})
	})
	return func(params string) speechWireResponse {
		line := call(methodSpeechSynthesize, json.RawMessage(params))
		var resp speechWireResponse
		if uerr := json.Unmarshal(line, &resp); uerr != nil {
			t.Fatalf("unmarshal %s: %v", line, uerr)
		}
		return resp
	}, &calls
}

func TestIPCServer_SpeechSynthesizeHandsTheRequestToTheSTRAndReturnsTheAudio(t *testing.T) {
	tests := []struct {
		name   string
		params string
		want   llm.SpeechRequest
	}{
		{
			name:   "single voice",
			params: `{"text": "Bonjour", "voice": "Puck", "language_code": "fr-FR"}`,
			want:   llm.SpeechRequest{Text: "Bonjour", Voice: "Puck", LanguageCode: "fr-FR"},
		},
		{
			name:   "two speakers",
			params: `{"text": "Ana: Hi", "speakers": [{"speaker": "Ana", "voice": "Kore"}, {"speaker": "Bo", "voice": "Puck"}]}`,
			want:   llm.SpeechRequest{Text: "Ana: Hi", Speakers: []llm.SpeakerVoice{{Speaker: "Ana", Voice: "Kore"}, {Speaker: "Bo", Voice: "Puck"}}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			send, got := serveSpeech(t, nil)

			resp := send(tc.params)

			if resp.Error != nil || resp.Result == nil {
				t.Fatalf("speech/synthesize(%s) = error %+v, want a result", tc.params, resp.Error)
			}
			if string(resp.Result.Audio) != "RIFF-audio" || resp.Result.MIMEType != "audio/wav" || resp.Result.Model != "gemini/gemini-tts" {
				t.Errorf("speech/synthesize(%s) result = %q %q %q, want RIFF-audio audio/wav gemini/gemini-tts",
					tc.params, resp.Result.Audio, resp.Result.MIMEType, resp.Result.Model)
			}
			want := []recordedSpeech{{component: "sam_coder", req: tc.want}}
			if diff := cmp.Diff(want, *got, cmp.AllowUnexported(recordedSpeech{})); diff != "" {
				t.Errorf("speech/synthesize(%s) handed the STR (-want +got):\n%s", tc.params, diff)
			}
		})
	}
}

func TestIPCServer_SpeechSynthesizeRefusesAnInvalidRequestBeforeTheSTR(t *testing.T) {
	tests := []struct {
		name   string
		params string
	}{
		{name: "no text", params: `{"voice": "Kore"}`},
		{name: "voice and speakers both set", params: `{"text": "hi", "voice": "Kore", "speakers": [{"speaker": "A", "voice": "Puck"}]}`},
		{name: "a speaker without a voice", params: `{"text": "hi", "speakers": [{"speaker": "A"}]}`},
		{name: "text is not a string", params: `{"text": 42}`},
		{name: "a language without a voice or speakers", params: `{"text": "hi", "language_code": "fr-FR"}`},
		{name: "over the size limit", params: `{"text": "` + strings.Repeat("x", maxSpeechParamsBytes) + `"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			send, got := serveSpeech(t, nil)

			resp := send(tc.params)

			if resp.Error == nil || resp.Error.Code != ipcCodeInvalidParams || resp.Error.Data.Category != chatErrorInvalidRequest {
				t.Errorf("speech/synthesize = %+v, want code %d category %q", resp.Error, ipcCodeInvalidParams, chatErrorInvalidRequest)
			}
			if len(*got) != 0 {
				t.Errorf("the STR received %d requests, want none", len(*got))
			}
		})
	}
}

func TestIPCServer_SpeechSynthesizeReportsTheSTRsFailure(t *testing.T) {
	tests := []struct {
		name        string
		err         error
		wantCode    int
		wantCat     string
		wantMessage string
	}{
		{
			name: "no model configuration", err: fmt.Errorf("%w: %q", errNoSpeechModelConfiguration, "tts"),
			wantCode: ipcCodeNoModelConfiguration, wantCat: speechErrorNoModelConfiguration, wantMessage: `no model configuration for speech: "tts"`,
		},
		{
			name: "a model configuration lookup that failed", err: fmt.Errorf("%w: %q: %w", errSpeechModelUnavailable, "tts", errors.New("platform unreachable")),
			wantCode: ipcCodeModelUnavailable, wantCat: speechErrorModelUnavailable,
			wantMessage: `speech model configuration could not be resolved: "tts": platform unreachable`,
		},
		{
			name: "spent budget", err: fmt.Errorf("gate: %w", budget.ErrExhausted),
			wantCode: ipcCodeLLMFailed, wantCat: chatErrorBudgetExhausted, wantMessage: "speech synthesis failed: gate: budget exhausted",
		},
		{
			name: "provider error", err: &llm.Error{StatusCode: 429, Message: "slow down"},
			wantCode: ipcCodeLLMFailed, wantCat: llm.ErrorCategoryRateLimit, wantMessage: "speech synthesis failed: The AI provider is rate-limiting requests; try again shortly: slow down",
		},
		{
			name: "other", err: errors.New("boom"),
			wantCode: ipcCodeLLMFailed, wantCat: llm.ErrorCategoryUnknown, wantMessage: "speech synthesis failed: boom",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			send, _ := serveSpeech(t, tc.err)

			resp := send(`{"text": "hi", "voice": "Kore"}`)

			if resp.Error == nil {
				t.Fatalf("speech/synthesize = result %+v, want an error", resp.Result)
			}
			if resp.Error.Code != tc.wantCode || resp.Error.Data.Category != tc.wantCat || resp.Error.Message != tc.wantMessage {
				t.Errorf("speech/synthesize error = %d %q %q, want %d %q %q",
					resp.Error.Code, resp.Error.Data.Category, resp.Error.Message, tc.wantCode, tc.wantCat, tc.wantMessage)
			}
		})
	}
}

func TestIPCServer_SpeechSynthesizeWithoutASpeechServiceIsNoModelConfiguration(t *testing.T) {
	call := dialIPC(t, func(*IPCServer) {})

	var resp speechWireResponse
	line := call(methodSpeechSynthesize, map[string]any{"text": "hi"})
	if err := json.Unmarshal(line, &resp); err != nil {
		t.Fatalf("unmarshal speech/synthesize response %s: %v", line, err)
	}

	if resp.Error == nil || resp.Error.Code != ipcCodeNoModelConfiguration || resp.Error.Data.Category != speechErrorNoModelConfiguration {
		t.Errorf("speech/synthesize = %+v, want code %d category %q", resp.Error, ipcCodeNoModelConfiguration, speechErrorNoModelConfiguration)
	}
}
