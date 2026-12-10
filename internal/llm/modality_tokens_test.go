// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func newGeminiTestClient(t *testing.T, usageMetadata map[string]any) *BifrostClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": "a cat on a mat"}}},
				"finishReason": "STOP",
			}},
			"usageMetadata": usageMetadata,
		})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GEMINI_API_KEY", "test-key")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := NewBifrostClient(ctx, BifrostConfig{Provider: "gemini", Model: "gemini-2.5-flash", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Shutdown)
	return client
}

func describeCall(t *testing.T, client *BifrostClient) *Usage {
	t.Helper()
	resp, err := client.ChatCompletion(t.Context(), &ChatRequest{Messages: []ChatMessage{{Role: "user", Content: "describe"}}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Usage == nil {
		t.Fatal("response carried no usage")
	}
	return resp.Usage
}

func assertCount(t *testing.T, name string, got *int, want *int) {
	t.Helper()
	if (got == nil) != (want == nil) || (want != nil && *got != *want) {
		t.Errorf("%s = %s, want %s", name, countString(got), countString(want))
	}
}

func countString(n *int) string {
	if n == nil {
		return "not reported"
	}
	return strconv.Itoa(*n)
}

func TestGeminiUsage_KeepsTheImageCountAndLeavesTheModalitiesNotUsedUnreported(t *testing.T) {
	usage := describeCall(t, newGeminiTestClient(t, map[string]any{
		"promptTokenCount": 300, "candidatesTokenCount": 5, "totalTokenCount": 305,
		"promptTokensDetails": []any{
			map[string]any{"modality": "TEXT", "tokenCount": 42},
			map[string]any{"modality": "IMAGE", "tokenCount": 258},
		},
		"candidatesTokensDetails": []any{map[string]any{"modality": "TEXT", "tokenCount": 5}},
	}))

	if usage.PromptTokens != 300 || usage.CompletionTokens != 5 {
		t.Errorf("prompt/completion = %d/%d, want 300/5", usage.PromptTokens, usage.CompletionTokens)
	}
	assertCount(t, "prompt image tokens", usage.PromptImageTokens, new(258))
	assertCount(t, "prompt audio tokens", usage.PromptAudioTokens, nil)
	assertCount(t, "completion image tokens", usage.CompletionImageTokens, nil)
	assertCount(t, "completion audio tokens", usage.CompletionAudioTokens, nil)
}

func TestGeminiUsage_KeepsAnAudioPromptsCount(t *testing.T) {
	usage := describeCall(t, newGeminiTestClient(t, map[string]any{
		"promptTokenCount": 832, "candidatesTokenCount": 12, "totalTokenCount": 844,
		"promptTokensDetails": []any{
			map[string]any{"modality": "TEXT", "tokenCount": 32},
			map[string]any{"modality": "AUDIO", "tokenCount": 800},
		},
	}))

	assertCount(t, "prompt audio tokens", usage.PromptAudioTokens, new(800))
	assertCount(t, "prompt image tokens", usage.PromptImageTokens, nil)
	assertCount(t, "completion audio tokens", usage.CompletionAudioTokens, nil)
	assertCount(t, "completion image tokens", usage.CompletionImageTokens, nil)
}

func TestGeminiUsage_LeavesTheCountsUnreportedWhenItSendsNoBreakdown(t *testing.T) {
	usage := describeCall(t, newGeminiTestClient(t, map[string]any{
		"promptTokenCount": 300, "candidatesTokenCount": 5, "totalTokenCount": 305,
	}))

	assertCount(t, "prompt image tokens", usage.PromptImageTokens, nil)
	assertCount(t, "prompt audio tokens", usage.PromptAudioTokens, nil)
	assertCount(t, "completion image tokens", usage.CompletionImageTokens, nil)
	assertCount(t, "completion audio tokens", usage.CompletionAudioTokens, nil)
}

func TestOpenAIUsage_KeepsTheAudioCountButLeavesImagesUnreported(t *testing.T) {
	server := mockOpenAIServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-test", "object": "chat.completion", "created": 1234567890, "model": "test-model",
			"choices": []map[string]any{{
				"index": 0, "finish_reason": "stop",
				"message": map[string]any{"role": "assistant", "content": "reply"},
			}},
			"usage": map[string]any{
				"prompt_tokens": 500, "completion_tokens": 3, "total_tokens": 503,
				"prompt_tokens_details":     map[string]any{"cached_tokens": 0, "audio_tokens": 400},
				"completion_tokens_details": map[string]any{"reasoning_tokens": 0, "audio_tokens": 0},
			},
		})
	})
	defer server.Close()

	usage := describeCall(t, newTestClient(t, server.URL))

	assertCount(t, "prompt audio tokens", usage.PromptAudioTokens, new(400))
	assertCount(t, "prompt image tokens", usage.PromptImageTokens, nil)
	assertCount(t, "completion audio tokens", usage.CompletionAudioTokens, nil)
	assertCount(t, "completion image tokens", usage.CompletionImageTokens, nil)
}

func TestLiteLLMFrontingClaudeUsage_LeavesAnImagePromptsCountUnreported(t *testing.T) {
	server := mockOpenAIServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-test", "object": "chat.completion", "created": 1234567890, "model": "bedrock-claude-4-5-sonnet",
			"choices": []map[string]any{{
				"index": 0, "finish_reason": "stop",
				"message": map[string]any{"role": "assistant", "content": "a gradient"},
			}},
			"usage": map[string]any{
				"prompt_tokens": 118, "completion_tokens": 49, "total_tokens": 167,
				"prompt_tokens_details":     map[string]any{"cached_tokens": 0, "text_tokens": 118, "cache_write_tokens": 0, "cache_creation_tokens": 0},
				"completion_tokens_details": map[string]any{"reasoning_tokens": 0, "text_tokens": 49},
			},
		})
	})
	defer server.Close()

	usage := describeCall(t, newTestClient(t, server.URL))

	assertCount(t, "prompt image tokens", usage.PromptImageTokens, nil)
	assertCount(t, "prompt audio tokens", usage.PromptAudioTokens, nil)
	assertCount(t, "completion image tokens", usage.CompletionImageTokens, nil)
	assertCount(t, "completion audio tokens", usage.CompletionAudioTokens, nil)
}

func TestAnthropicUsage_ReportsNoImageOrAudioCounts(t *testing.T) {
	client := newAnthropicTestClient(t, anthropicMessage(map[string]any{
		"input_tokens": 1600, "cache_read_input_tokens": 50, "cache_creation_input_tokens": 0, "output_tokens": 3,
	}))

	usage := describeCall(t, client)

	assertCount(t, "prompt image tokens", usage.PromptImageTokens, nil)
	assertCount(t, "prompt audio tokens", usage.PromptAudioTokens, nil)
	assertCount(t, "completion image tokens", usage.CompletionImageTokens, nil)
	assertCount(t, "completion audio tokens", usage.CompletionAudioTokens, nil)
}
