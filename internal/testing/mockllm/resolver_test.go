// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package mockllm

import (
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

const resolverScenarioContent = "scenario-content"

func resolverTestServer(t *testing.T) *MockLLMServer {
	t.Helper()
	sc, err := ParseScenario([]byte(`{
		"id": "resolver-test",
		"responses": [
			{"choices": [{"index": 0, "message": {"role": "assistant", "content": "` + resolverScenarioContent + `"}, "finish_reason": "stop"}]}
		]
	}`))
	if err != nil {
		t.Fatalf("parse scenario: %v", err)
	}
	srv := NewMockLLMServer("127.0.0.1:0", 0, 0, slog.Default())
	srv.LoadScenarios(sc)
	return srv
}

func resolverRequest() *ChatCompletionRequest {
	return &ChatCompletionRequest{Messages: []RequestMessage{{Role: "user", Content: "hello [scenario:resolver-test]"}}}
}

func TestResolverHook(t *testing.T) {
	const resolverContent = "resolver-content"
	handled := func(*ChatCompletionRequest) (json.RawMessage, bool, error) {
		return json.RawMessage(`{"choices": [{"index": 0, "message": {"role": "assistant", "content": "` + resolverContent + `"}, "finish_reason": "stop"}]}`), true, nil
	}
	tests := []struct {
		name        string
		resolver    Resolver
		cleared     bool
		wantContent string
		wantErr     string
	}{
		{name: "a resolver that handles the request answers it", resolver: handled, wantContent: resolverContent},
		{name: "a resolver error comes back wrapped", resolver: func(*ChatCompletionRequest) (json.RawMessage, bool, error) {
			return nil, false, errors.New("boom")
		}, wantErr: "resolver: boom"},
		{name: "a resolver that declines leaves the scenario tag in charge", resolver: func(*ChatCompletionRequest) (json.RawMessage, bool, error) {
			return nil, false, nil
		}, wantContent: resolverScenarioContent},
		{name: "clearing the resolver restores the scenario", resolver: handled, cleared: true, wantContent: resolverScenarioContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := resolverTestServer(t)
			srv.SetResolver(tt.resolver)
			if tt.cleared {
				srv.SetResolver(nil)
			}
			got, err := srv.resolveResponse(resolverRequest())
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("resolveResponse error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveResponse = %v", err)
			}
			if !strings.Contains(string(got.FullJSON), tt.wantContent) {
				t.Errorf("resolveResponse body = %s, want content %q", got.FullJSON, tt.wantContent)
			}
		})
	}
}
