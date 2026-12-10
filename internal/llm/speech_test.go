// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/maximhq/bifrost/core/schemas"
)

const speechPCM = "\x00\x01\x02\x03"

const geminiSpeechResponse = `{
	"candidates": [{"content": {"role": "model", "parts": [{"inlineData": {"mimeType": "audio/L16;codec=pcm;rate=24000", "data": "AAECAw=="}}]}, "finishReason": "STOP"}],
	"usageMetadata": {"promptTokenCount": 12, "candidatesTokenCount": 345, "totalTokenCount": 357,
		"promptTokensDetails": [{"modality": "TEXT", "tokenCount": 12}]}
}`

func geminiSpeechServer(t *testing.T, status int, body string, gotRequest *map[string]any) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, gotRequest)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func newGeminiSpeechClient(t *testing.T, serverURL string) *BifrostClient {
	t.Helper()
	t.Setenv("GEMINI_API_KEY", "test-key")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := NewBifrostClient(ctx, BifrostConfig{Provider: "gemini", Model: "gemini-2.5-flash-preview-tts", BaseURL: serverURL})
	if err != nil {
		t.Fatalf("NewBifrostClient(gemini, %s): %v", serverURL, err)
	}
	t.Cleanup(client.Shutdown)
	return client
}

func TestSynthesize_SendsTheVoiceConfigurationAndReturnsWAVAudioWithItsUsage(t *testing.T) {
	tests := []struct {
		name           string
		req            SpeechRequest
		wantGeneration map[string]any
	}{
		{
			name: "single voice with a language",
			req:  SpeechRequest{Text: "Bonjour", Voice: "Puck", LanguageCode: "fr-FR"},
			wantGeneration: map[string]any{
				"responseModalities": []any{"AUDIO"},
				"speechConfig": map[string]any{
					"languageCode": "fr-FR",
					"voice_config": map[string]any{"prebuiltVoiceConfig": map[string]any{"voiceName": "Puck"}},
				},
			},
		},
		{
			name: "two speakers without a language",
			req:  SpeechRequest{Text: "Ana: Hi\nBo: Hello", Speakers: []SpeakerVoice{{Speaker: "Ana", Voice: "Kore"}, {Speaker: "Bo", Voice: "Puck"}}},
			wantGeneration: map[string]any{
				"responseModalities": []any{"AUDIO"},
				"speechConfig": map[string]any{
					"multiSpeakerVoiceConfig": map[string]any{"speakerVoiceConfigs": []any{
						map[string]any{"speaker": "Ana", "voiceConfig": map[string]any{"prebuiltVoiceConfig": map[string]any{"voiceName": "Kore"}}},
						map[string]any{"speaker": "Bo", "voiceConfig": map[string]any{"prebuiltVoiceConfig": map[string]any{"voiceName": "Puck"}}},
					}},
				},
			},
		},
		{
			name: "two speakers with a language",
			req:  SpeechRequest{Text: "Ana: Hola\nBo: Buenas", LanguageCode: "es-ES", Speakers: []SpeakerVoice{{Speaker: "Ana", Voice: "Kore"}, {Speaker: "Bo", Voice: "Puck"}}},
			wantGeneration: map[string]any{
				"responseModalities": []any{"AUDIO"},
				"speechConfig": map[string]any{
					"languageCode": "es-ES",
					"multiSpeakerVoiceConfig": map[string]any{"speakerVoiceConfigs": []any{
						map[string]any{"speaker": "Ana", "voiceConfig": map[string]any{"prebuiltVoiceConfig": map[string]any{"voiceName": "Kore"}}},
						map[string]any{"speaker": "Bo", "voiceConfig": map[string]any{"prebuiltVoiceConfig": map[string]any{"voiceName": "Puck"}}},
					}},
				},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got map[string]any
			client := newGeminiSpeechClient(t, geminiSpeechServer(t, http.StatusOK, geminiSpeechResponse, &got))

			resp, err := client.Synthesize(t.Context(), &tc.req)
			if err != nil {
				t.Fatalf("Synthesize(%+v): %v", tc.req, err)
			}

			if diff := cmp.Diff(tc.wantGeneration, got["generationConfig"]); diff != "" {
				t.Errorf("Synthesize(%+v) generationConfig mismatch (-want +got):\n%s", tc.req, diff)
			}
			wantContents := []any{map[string]any{"parts": []any{map[string]any{"text": tc.req.Text}}}}
			if diff := cmp.Diff(wantContents, got["contents"]); diff != "" {
				t.Errorf("Synthesize(%+v) contents mismatch (-want +got):\n%s", tc.req, diff)
			}
			want := &SpeechResponse{
				MIMEType: "audio/wav",
				Model:    "gemini/gemini-2.5-flash-preview-tts",
				Usage:    &Usage{PromptTokens: 12, CompletionTokens: 345, TotalTokens: 357, CompletionAudioTokens: new(345)},
				Attempts: 1,
			}
			if diff := cmp.Diff(want, resp, cmpopts.IgnoreFields(SpeechResponse{}, "Audio")); diff != "" {
				t.Errorf("Synthesize(%+v) response mismatch (-want +got):\n%s", tc.req, diff)
			}
			if !bytes.HasPrefix(resp.Audio, []byte("RIFF")) || !bytes.HasSuffix(resp.Audio, []byte(speechPCM)) {
				t.Errorf("Synthesize(%+v) audio = %q, want a WAV file carrying the provider's PCM %q", tc.req, resp.Audio, speechPCM)
			}
		})
	}
}

func TestSynthesize_AResponseWithoutTokenCountsReportsNoUsage(t *testing.T) {
	var got map[string]any
	body := `{"candidates": [{"content": {"role": "model", "parts": [{"inlineData": {"mimeType": "audio/L16;codec=pcm;rate=24000", "data": "AAECAw=="}}]}, "finishReason": "STOP"}]}`
	client := newGeminiSpeechClient(t, geminiSpeechServer(t, http.StatusOK, body, &got))

	resp, err := client.Synthesize(t.Context(), &SpeechRequest{Text: "hi", Voice: "Kore"})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if resp.Usage != nil {
		t.Errorf("Synthesize usage = %+v, want nil so the call is not booked", resp.Usage)
	}
}

func TestSynthesize_AProviderErrorIsReturned(t *testing.T) {
	var got map[string]any
	body := `{"error": {"code": 400, "message": "voice not found", "status": "INVALID_ARGUMENT"}}`
	client := newGeminiSpeechClient(t, geminiSpeechServer(t, http.StatusBadRequest, body, &got))

	resp, err := client.Synthesize(t.Context(), &SpeechRequest{Text: "hi", Voice: "Nobody"})
	if err == nil || resp != nil {
		t.Fatalf("Synthesize = %+v, %v, want the provider's error", resp, err)
	}
	if text := SanitizeErrorText(err); !bytes.Contains([]byte(text), []byte("voice not found")) {
		t.Errorf("Synthesize error text = %q, want it to carry the provider's message", text)
	}
}

func TestSynthesize_AResponseWithoutAudioIsAnErrorThatKeepsTheBilledUsage(t *testing.T) {
	var got map[string]any
	body := `{"candidates": [{"content": {"role": "model", "parts": [{"text": "I cannot read that aloud."}]}, "finishReason": "OTHER"}],
		"usageMetadata": {"promptTokenCount": 12, "candidatesTokenCount": 3, "totalTokenCount": 15}}`
	client := newGeminiSpeechClient(t, geminiSpeechServer(t, http.StatusOK, body, &got))

	resp, err := client.Synthesize(t.Context(), &SpeechRequest{Text: "hi", Voice: "Kore"})

	llmErr, ok := errors.AsType[*Error](err)
	if !ok || resp != nil || llmErr.Message != errNoSpeechAudio.Error() {
		t.Fatalf("Synthesize = %+v, %v, want an *Error saying no audio came back", resp, err)
	}
	wantBilled := &Usage{PromptTokens: 12, CompletionTokens: 3, TotalTokens: 15, CompletionAudioTokens: new(3)}
	if diff := cmp.Diff(wantBilled, llmErr.BilledUsage); diff != "" {
		t.Errorf("BilledUsage mismatch (-want +got):\n%s", diff)
	}
}

func TestSynthesize_OpenAIIsNotSentALanguageItDoesNotDocument(t *testing.T) {
	var gotBody map[string]any
	server := mockOpenAIServer(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = io.WriteString(w, "RIFF-openai")
	})
	t.Cleanup(server.Close)
	client := newTestClientWithModel(t, server.URL, "gpt-4o-mini-tts")

	resp, err := client.Synthesize(t.Context(), &SpeechRequest{Text: "Bonjour", Voice: "alloy", LanguageCode: "fr-FR"})
	if err != nil {
		t.Fatalf("Synthesize(openai, fr-FR): %v", err)
	}

	_, sentGemini := gotBody["generationConfig"]
	_, sentLanguage := gotBody["language_code"]
	if sentGemini || sentLanguage {
		t.Errorf("Synthesize(openai, fr-FR) sent body %v, want neither language_code nor a Gemini generationConfig", gotBody)
	}
	if string(resp.Audio) != "RIFF-openai" {
		t.Errorf("Synthesize(openai) audio = %q, want the provider's bytes", resp.Audio)
	}
}

func TestSetSpeechLanguage_SendsTheLanguageOnlyWhereTheProviderMapsIt(t *testing.T) {
	t.Parallel()
	tests := []struct {
		provider     schemas.ModelProvider
		wantLanguage *string
		wantExtra    map[string]any
	}{
		{provider: schemas.Gemini, wantExtra: languageCodeAsGeminiPassthrough("fr-FR")},
		{provider: schemas.Azure, wantLanguage: new("fr-FR")},
		{provider: schemas.Elevenlabs, wantLanguage: new("fr-FR")},
		{provider: schemas.Sarvam, wantLanguage: new("fr-FR")},
		{provider: schemas.OpenAI},
	}
	for _, tc := range tests {
		t.Run(string(tc.provider), func(t *testing.T) {
			t.Parallel()
			params := &schemas.SpeechParameters{}

			setSpeechLanguage(params, tc.provider, "fr-FR")

			want := &schemas.SpeechParameters{LanguageCode: tc.wantLanguage, ExtraParams: tc.wantExtra}
			if diff := cmp.Diff(want, params); diff != "" {
				t.Errorf("setSpeechLanguage(%s) mismatch (-want +got):\n%s", tc.provider, diff)
			}
		})
	}
}
