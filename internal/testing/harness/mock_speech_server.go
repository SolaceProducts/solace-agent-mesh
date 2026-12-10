// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package harness

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
)

const (
	mockSpeechPCMBase64       = "AAECAw=="
	mockSpeechPromptTokens    = 200
	mockSpeechCandidateTokens = 22
)

func isSpeechRequest(r *http.Request) bool {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	var body struct {
		GenerationConfig struct {
			ResponseModalities []string `json:"responseModalities"`
		} `json:"generationConfig"`
	}
	return json.Unmarshal(raw, &body) == nil && slices.Contains(body.GenerationConfig.ResponseModalities, "AUDIO")
}

func (m *MockImageServer) handleSpeech(w http.ResponseWriter) {
	m.mu.Lock()
	m.speechRequests++
	m.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"candidates": []map[string]any{{
			"content": map[string]any{
				"role": "model",
				"parts": []map[string]any{{
					"inlineData": map[string]any{"mimeType": "audio/L16;codec=pcm;rate=24000", "data": mockSpeechPCMBase64},
				}},
			},
			"finishReason": "STOP",
		}},
		"usageMetadata": map[string]any{
			"promptTokenCount":     mockSpeechPromptTokens,
			"candidatesTokenCount": mockSpeechCandidateTokens,
			"totalTokenCount":      mockSpeechPromptTokens + mockSpeechCandidateTokens,
		},
	})
}

func (m *MockImageServer) SpeechRequests() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.speechRequests
}
