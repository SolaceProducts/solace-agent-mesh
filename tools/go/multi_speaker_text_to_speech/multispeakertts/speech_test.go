// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package multispeakertts

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/go-cmp/cmp"

	sdk "github.com/SolaceProducts/solace-agent-mesh/pkg/samtoolsdk"
)

const (
	pcmFromKeyPath = "\x01\x02"
	wavFromKeyPath = "RIFF&\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\xc0]\x00\x00\x80\xbb\x00\x00\x02\x00\x10\x00data\x02\x00\x00\x00" + pcmFromKeyPath
)

type speechOutcome struct {
	WAV         string
	Model       string
	Err         string
	KeyPathUsed bool
}

func runSynthesizeSpeech(t *testing.T, toolConfig map[string]any, strResult *sdk.SpeechResult, strErr error) speechOutcome {
	t.Helper()
	var out speechOutcome
	probe := sdk.NewTool("probe", "Runs synthesizeSpeech.", func(ctx context.Context, _ struct{}, tc *sdk.ToolContext) (*sdk.Result, error) {
		wav, model, err := synthesizeSpeech(ctx, tc, resolveTTSConfig(tc), sdk.SpeechRequest{Text: "hi", Voice: "Kore"},
			func() ([]byte, error) {
				out.KeyPathUsed = true
				return []byte(pcmFromKeyPath), nil
			})
		out.WAV, out.Model = string(wav), model
		if err != nil {
			out.Err = err.Error()
		}
		return sdk.OK("done"), nil
	})
	bindings := sdk.InProcessBindings{Speech: func(context.Context, sdk.SpeechRequest) (*sdk.SpeechResult, error) { return strResult, strErr }}
	if _, err := sdk.InvokeInProcess(t.Context(), []*sdk.ToolDef{probe}, "probe", map[string]any{}, toolConfig, bindings); err != nil {
		t.Fatalf("InvokeInProcess: %v", err)
	}
	return out
}

func TestSynthesizeSpeech(t *testing.T) {
	keyConfig := map[string]any{"gemini_api_key": "k", "model": "gemini-tts-key-model"}
	tests := []struct {
		name       string
		toolConfig map[string]any
		strResult  *sdk.SpeechResult
		strErr     error
		want       speechOutcome
	}{
		{
			name: "a model configuration's audio is used as is", toolConfig: keyConfig,
			strResult: &sdk.SpeechResult{Audio: []byte("RIFF-config"), Model: "gemini/gemini-tts"},
			want:      speechOutcome{WAV: "RIFF-config", Model: "gemini/gemini-tts"},
		},
		{
			name: "no model configuration falls back to the tool's key", toolConfig: keyConfig,
			strErr: fmt.Errorf("%w: none", sdk.ErrNoSpeechModel),
			want:   speechOutcome{WAV: wavFromKeyPath, Model: "gemini-tts-key-model", KeyPathUsed: true},
		},
		{
			name: "no model configuration and no key is refused", toolConfig: map[string]any{},
			strErr: sdk.ErrNoSpeechModel,
			want:   speechOutcome{Err: "GEMINI_API_KEY is required in tool configuration"},
		},
		{
			name: "a model configuration the STR could not look up falls back to the tool's key", toolConfig: keyConfig,
			strErr: fmt.Errorf("%w: platform unreachable", sdk.ErrSpeechModelUnavailable),
			want:   speechOutcome{WAV: wavFromKeyPath, Model: "gemini-tts-key-model", KeyPathUsed: true},
		},
		{
			name: "a model configuration the STR could not look up and no key is reported", toolConfig: map[string]any{"model": "tts"},
			strErr: fmt.Errorf("%w: platform unreachable", sdk.ErrSpeechModelUnavailable),
			want:   speechOutcome{Err: "samtoolsdk: speech model configuration could not be resolved: platform unreachable"},
		},
		{
			name: "a refused call reports the STR's message and does not fall back", toolConfig: keyConfig,
			strErr: &sdk.LLMError{Code: -32000, Category: sdk.ChatErrorBudgetExhausted, Message: "speech synthesis failed: budget exhausted"},
			want:   speechOutcome{Err: "speech synthesis failed: budget exhausted"},
		},
		{
			name: "a transport failure is reported and does not fall back", toolConfig: keyConfig,
			strErr: errors.New("IPC broken"),
			want:   speechOutcome{Err: "IPC broken"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := runSynthesizeSpeech(t, tc.toolConfig, tc.strResult, tc.strErr)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("synthesizeSpeech mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestSDKSpeakersNamesEachSpeakersVoice(t *testing.T) {
	got := sdkSpeakers([]speakerVoice{{Name: "Ana", Voice: "Kore"}, {Name: "Bo", Voice: "Puck"}})

	want := []sdk.SpeakerVoice{{Speaker: "Ana", Voice: "Kore"}, {Speaker: "Bo", Voice: "Puck"}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("sdkSpeakers mismatch (-want +got):\n%s", diff)
	}
}
