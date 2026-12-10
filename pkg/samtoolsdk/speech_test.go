// Copyright Solace Corporation
//
// Use of this software is governed by the Apache License, Version 2.0
// (Apache-2.0) included in the LICENSE-APACHE file.

package samtoolsdk

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func replyToSpeech(gotRequest *string, reply string) func([]byte, *bufio.Writer) {
	return func(reqLine []byte, w *bufio.Writer) {
		var req struct {
			ID     string          `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(reqLine, &req)
		*gotRequest = req.Method + " " + string(req.Params)
		_, _ = w.WriteString(`{"jsonrpc":"2.0","id":"` + req.ID + `",` + reply + "}\n")
		_ = w.Flush()
	}
}

func TestIPCSynthesize_SendsTheRequestAndDecodesTheAudio(t *testing.T) {
	var got string
	c := newFakeIPCServer(t, replyToSpeech(&got, `"result":{"audio":"UklGRg==","mime_type":"audio/wav","model":"gemini/gemini-tts"}`))

	res, err := c.Synthesize(context.Background(), SpeechRequest{
		Text: "Ana: Hi", Speakers: []SpeakerVoice{{Speaker: "Ana", Voice: "Kore"}}, LanguageCode: "en-US",
	})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}

	const wantRequest = `speech/synthesize {"text":"Ana: Hi","speakers":[{"speaker":"Ana","voice":"Kore"}],"language_code":"en-US"}`
	if got != wantRequest {
		t.Errorf("Synthesize sent %s, want %s", got, wantRequest)
	}
	want := &SpeechResult{Audio: []byte("RIFF"), MIMEType: "audio/wav", Model: "gemini/gemini-tts"}
	if diff := cmp.Diff(want, res); diff != "" {
		t.Errorf("Synthesize result mismatch (-want +got):\n%s", diff)
	}
}

func TestIPCSynthesize_AnSTRWithoutASpeechModelIsErrNoSpeechModel(t *testing.T) {
	tests := []struct {
		name  string
		reply string
	}{
		{name: "the tool has no model configuration", reply: `"error":{"code":-32001,"message":"no model configuration for speech","data":{"category":"no_model_configuration"}}`},
		{name: "an older STR without the method", reply: `"error":{"code":-32601,"message":"method \"speech/synthesize\" not found"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			c := newFakeIPCServer(t, replyToSpeech(&got, tc.reply))

			_, err := c.Synthesize(context.Background(), SpeechRequest{Text: "hi", Voice: "Kore"})

			if !errors.Is(err, ErrNoSpeechModel) {
				t.Errorf("Synthesize error = %v, want ErrNoSpeechModel", err)
			}
		})
	}
}

func TestIPCSynthesize_AModelConfigurationTheSTRCouldNotLookUpIsErrSpeechModelUnavailable(t *testing.T) {
	var got string
	c := newFakeIPCServer(t, replyToSpeech(&got, `"error":{"code":-32002,"message":"speech model configuration could not be resolved: \"tts\"","data":{"category":"model_configuration_unavailable"}}`))

	_, err := c.Synthesize(context.Background(), SpeechRequest{Text: "hi", Voice: "Kore"})

	if !errors.Is(err, ErrSpeechModelUnavailable) || errors.Is(err, ErrNoSpeechModel) {
		t.Errorf("Synthesize error = %v, want ErrSpeechModelUnavailable and not ErrNoSpeechModel", err)
	}
}

func TestIPCSynthesize_AnotherFailureIsAnLLMErrorWithItsCategory(t *testing.T) {
	var got string
	c := newFakeIPCServer(t, replyToSpeech(&got, `"error":{"code":-32000,"message":"speech synthesis failed: budget exhausted","data":{"category":"budget_exhausted"}}`))

	_, err := c.Synthesize(context.Background(), SpeechRequest{Text: "hi", Voice: "Kore"})

	want := &LLMError{Code: -32000, Category: ChatErrorBudgetExhausted, Message: "speech synthesis failed: budget exhausted"}
	llmErr, ok := errors.AsType[*LLMError](err)
	if !ok {
		t.Fatalf("Synthesize error = %v, want an *LLMError", err)
	}
	if diff := cmp.Diff(want, llmErr); diff != "" {
		t.Errorf("Synthesize error mismatch (-want +got):\n%s", diff)
	}
}

func TestToolContextSynthesize_WithoutAnIPCConnectionIsErrNoSpeechModel(t *testing.T) {
	tc := &ToolContext{}

	if _, err := tc.Synthesize(context.Background(), SpeechRequest{Text: "hi"}); !errors.Is(err, ErrNoSpeechModel) {
		t.Errorf("Synthesize error = %v, want ErrNoSpeechModel", err)
	}
}
