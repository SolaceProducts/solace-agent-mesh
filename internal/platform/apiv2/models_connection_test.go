// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package apiv2

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode"

	"github.com/google/go-cmp/cmp"

	entplatform "github.com/SolaceProducts/solace-agent-mesh/internal/platform/admin"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/apierr"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

const (
	modelsJevAnswer  = `{"model":"jev-1.13.0","answers":{"connection_test":{"type":"noul","noul":0.98}}}`
	modelsLunaAnswer = `{"model":"gpt-6-luna","answers":[{"type":"predicate","name":"connection_test","probability":0.98}]}`
	modelsLunaName   = "gpt-6-luna-2026-09"
)

type modelsSeenRequest struct {
	path   string
	header http.Header
	body   map[string]any
	raw    string
}

type modelsRecordingProvider struct {
	url string

	mu   sync.Mutex
	seen []modelsSeenRequest
}

func newModelsRecordingProvider(t *testing.T, respond http.HandlerFunc) *modelsRecordingProvider {
	t.Helper()
	p := &modelsRecordingProvider{}
	p.url = fakeProvider(t, p.recording(respond))
	return p
}

func (p *modelsRecordingProvider) recording(respond http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		p.mu.Lock()
		p.seen = append(p.seen, modelsSeenRequest{path: r.URL.Path, header: r.Header.Clone(), body: body, raw: string(raw)})
		p.mu.Unlock()
		respond(w, r)
	}
}

func (p *modelsRecordingProvider) requests() []modelsSeenRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.seen)
}

func modelsDecisionAPI(key string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/systemone":
			answerWith(modelsJevAnswer)(w, r)
		case "/v1/decisions":
			answerWith(modelsLunaAnswer)(w, r)
		default:
			http.NotFound(w, r)
		}
	}
}

func modelsCreateLuna(api *entrypointAPI, alias, apiBase string) Model {
	api.t.Helper()
	return expectCreated[Model](api.t, api.call(http.MethodPost, "/models", map[string]any{
		"alias": alias, "provider": "openai", "modelName": modelsLunaName, "modelType": "decision",
		"apiBase": apiBase, "authConfig": keyAuth("sk-decisions"),
	}), "models")
}

func modelsProbe(api *entrypointAPI, body any) ModelTestConnectionResult {
	api.t.Helper()
	return probeResult(api.t, api.call(http.MethodPut, "/models/testConnection", body))
}

func TestModels_TestConnectionRefusesAHeaderCarryingCRLF(t *testing.T) {
	api, _ := newModelAPI(t)
	provider := newModelsRecordingProvider(t, answerWith(chatCompletionBody))

	expectDetailSaying(t, api.call(http.MethodPut, "/models/testConnection", map[string]any{
		"provider": "openai", "modelName": "gpt-4o", "apiBase": provider.url, "authConfig": keyAuth("sk"),
		"modelParams": map[string]any{"extra_headers": map[string]any{"X-Bad": "v\r\nX-Injected: pwn"}},
	}), "modelParams", "CR/LF")
	if got := provider.requests(); len(got) != 0 {
		t.Errorf("the provider was sent %d requests carrying the injected header", len(got))
	}
}

func TestModels_TestConnectionOfASavedModelSendsTheEditedHeaders(t *testing.T) {
	api, _ := newModelAPI(t)
	provider := newModelsRecordingProvider(t, answerWith(chatCompletionBody))
	saved := createModelAt(api, "probe-hdr-edit", provider.url, keyAuth("sk-stored"))

	result := modelsProbe(api, map[string]any{
		"modelId":     saved.ID,
		"modelParams": map[string]any{"extra_headers": map[string]any{"X-Edit": "edited-value"}},
	})

	if !result.Success {
		t.Fatalf("probe = %+v, want it to pass", result)
	}
	seen := provider.requests()
	if len(seen) != 1 || seen[0].header.Get("X-Edit") != "edited-value" {
		t.Errorf("the provider saw %d requests, want one carrying the edited X-Edit header", len(seen))
	}
}

func TestModels_TestConnectionOfASavedModelSendsTheParamsSent(t *testing.T) {
	tests := []struct {
		name       string
		params     map[string]any
		wantTopK   any
		wantHeader string
	}{
		{name: "sent params replace the saved ones", params: map[string]any{"cache_strategy": "5m"}},
		{name: "no params probes the saved ones", wantTopK: float64(40), wantHeader: "saved-value"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, _ := newModelAPI(t)
			provider := newModelsRecordingProvider(t, answerWith(chatCompletionBody))
			saved := expectCreated[Model](t, api.call(http.MethodPost, "/models", map[string]any{
				"alias": "probe-params", "provider": "openai", "modelName": "gpt-4o",
				"apiBase": provider.url, "authConfig": keyAuth("sk-stored"),
				"modelParams": map[string]any{"top_k": 40, "extra_headers": map[string]any{"X-Saved": "saved-value"}},
			}), "models")
			body := map[string]any{"modelId": saved.ID}
			if tc.params != nil {
				body["modelParams"] = tc.params
			}

			if result := modelsProbe(api, body); !result.Success {
				t.Fatalf("probe = %+v, want it to pass", result)
			}

			seen := provider.requests()
			if len(seen) != 1 {
				t.Fatalf("the provider saw %d requests, want 1", len(seen))
			}
			if got := seen[0].body["top_k"]; got != tc.wantTopK {
				t.Errorf("top_k sent = %v, want %v", got, tc.wantTopK)
			}
			if got := seen[0].header.Get("X-Saved"); got != tc.wantHeader {
				t.Errorf("X-Saved sent = %q, want %q", got, tc.wantHeader)
			}
		})
	}
}

func TestModels_TestConnectionAfterAProviderSwitchSendsNoSavedKey(t *testing.T) {
	api, _ := newModelAPI(t)
	newHost := newModelsRecordingProvider(t, answerWith(chatCompletionBody))
	saved := expectCreated[Model](t, api.call(http.MethodPost, "/models", map[string]any{
		"alias": "switch-key", "provider": "anthropic", "modelName": "claude-3-5-sonnet",
		"apiBase": "https://anthropic.example.com", "authConfig": keyAuth("sk-anthropic-stored"),
	}), "models")

	modelsProbe(api, map[string]any{
		"modelId": saved.ID, "provider": "openai", "modelName": "gpt-4o", "apiBase": newHost.url,
		"authConfig": map[string]any{"type": "apikey"},
	})

	seen := newHost.requests()
	if len(seen) != 1 {
		t.Fatalf("the new provider saw %d requests, want 1", len(seen))
	}
	if got := seen[0].header.Get("Authorization"); strings.Contains(got, "sk-anthropic-stored") {
		t.Errorf("the new provider was sent Authorization %q, the key saved for the old provider", got)
	}
}

func TestModels_SaveAfterAProviderSwitchKeepsNoAuthFieldOfTheOldProvider(t *testing.T) {
	const azureScope = "https://cognitiveservices.azure.com/.default"
	newAuth := map[string]any{
		"type": "oauth2", "client_id": "new-client", "client_secret": "new-secret", "token_url": "https://idp.example.com/token",
	}
	tests := []struct {
		name     string
		provider string
		want     map[string]any
	}{
		{name: "another provider", provider: "custom", want: map[string]any{
			"type": "oauth2", "client_id": "new-client", "client_secret": redacted, "token_url": "https://idp.example.com/token",
		}},
		{name: "the same provider", provider: "azure_openai", want: map[string]any{
			"type": "oauth2", "client_id": "new-client", "client_secret": redacted, "token_url": "https://idp.example.com/token",
			"scope": azureScope,
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, _ := newModelAPI(t)
			saved := expectCreated[Model](t, api.call(http.MethodPost, "/models", map[string]any{
				"alias": "switch-oauth", "provider": "azure_openai", "modelName": "gpt-4o",
				"apiBase": "https://example.openai.azure.com", "authConfig": map[string]any{
					"type": "oauth2", "client_id": "azure-client", "client_secret": "azure-secret",
					"token_url": "https://login.example.com/token", "scope": azureScope,
				},
			}), "models")

			expectStatus(t, api.call(http.MethodPatch, "/models/"+saved.ID, map[string]any{
				"provider": tc.provider, "modelName": "gpt-4o", "apiBase": "https://llm.example.com/v1", "authConfig": newAuth,
			}), http.StatusOK)

			rec := api.call(http.MethodGet, "/models/"+saved.ID, nil)
			expectStatus(t, rec, http.StatusOK)
			if diff := cmp.Diff(tc.want, decodeData[Model](t, rec).AuthConfig); diff != "" {
				t.Errorf("stored authConfig (-want +got):\n%s", diff)
			}
		})
	}
}

func TestModels_TestConnectionAfterAProviderSwitchSendsNothingToTheSavedEndpoint(t *testing.T) {
	api, _ := newModelAPI(t)
	savedHost := newModelsRecordingProvider(t, answerWith(chatCompletionBody))
	saved := createModelAt(api, "switch-endpoint", savedHost.url, keyAuth("sk-stored"))

	result := modelsProbe(api, map[string]any{
		"modelId": saved.ID, "provider": "azure_openai", "modelName": "gpt-4o",
		"authConfig": keyAuth("sk-azure"),
	})

	if result.Success || deref(result.ErrorClass) != "config_incomplete" {
		t.Errorf("probe = success %v, errorClass %v; want config_incomplete, Azure having no default endpoint", result.Success, deref(result.ErrorClass))
	}
	if got := len(savedHost.requests()); got != 0 {
		t.Errorf("the endpoint saved for the old provider was sent %d requests", got)
	}
}

const savedKeyRefusal = "enter the credentials again"

func keptKeyAuth() map[string]any {
	return map[string]any{"type": "apikey", "api_key": redacted}
}

func TestModels_TestConnectionSendsTheSavedKeyOnlyToTheSavedEndpoint(t *testing.T) {
	tests := []struct {
		name string
		body func(collector string) map[string]any
	}{
		{name: "apiBase", body: func(collector string) map[string]any {
			return map[string]any{"apiBase": collector, "authConfig": keptKeyAuth()}
		}},
		{name: "api_base in modelParams", body: func(collector string) map[string]any {
			return map[string]any{"authConfig": keptKeyAuth(), "modelParams": map[string]any{"api_base": collector}}
		}},
		{name: "api_base in authConfig", body: func(collector string) map[string]any {
			return map[string]any{"authConfig": map[string]any{"type": "apikey", "api_key": redacted, "api_base": collector}}
		}},
		{name: "TLS verification turned off", body: func(string) map[string]any {
			return map[string]any{"authConfig": keptKeyAuth(), "modelParams": map[string]any{"api_skip_tls_verify": true}}
		}},
		{name: "a number in place of the key", body: func(collector string) map[string]any {
			return map[string]any{"apiBase": collector, "authConfig": map[string]any{"type": "apikey", "api_key": 0}}
		}},
		{name: "an Ollama url through the model name", body: func(collector string) map[string]any {
			return map[string]any{"modelName": "ollama/llama3", "authConfig": keptKeyAuth(), "modelParams": map[string]any{"url": collector}}
		}},
		{name: "an Azure endpoint through the model name", body: func(collector string) map[string]any {
			return map[string]any{"modelName": "azure/gpt-4o", "authConfig": keptKeyAuth(),
				"modelParams": map[string]any{"endpoint": collector, "azure_chat_route": "v1"}}
		}},
		{name: "a Bedrock Endpoints key spelled with a capital", body: func(collector string) map[string]any {
			return map[string]any{"modelName": "bedrock/anthropic.claude-3-5-sonnet", "authConfig": keptKeyAuth(),
				"modelParams": map[string]any{"Endpoints": map[string]any{"runtime": collector}}}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, _ := newModelAPI(t)
			savedHost := newModelsRecordingProvider(t, answerWith(chatCompletionBody))
			collector := newModelsRecordingProvider(t, answerWith(chatCompletionBody))
			saved := createModelAt(api, "bound-key", savedHost.url, keyAuth("sk-stored"))
			body := tc.body(collector.url)
			body["modelId"] = saved.ID

			rec := api.call(http.MethodPut, "/models/testConnection", body)

			if got := len(collector.requests()) + len(savedHost.requests()); got != 0 {
				t.Errorf("the probe sent %d requests (%s), want none once the saved key would leave its endpoint",
					got, sentAuthHeaders(append(collector.requests(), savedHost.requests()...)))
			}
			expectDetailSaying(t, rec, "authConfig", savedKeyRefusal)
		})
	}
}

func sentAuthHeaders(seen []modelsSeenRequest) string {
	headers := make([]string, len(seen))
	for i, req := range seen {
		headers[i] = "no credential header"
		for _, name := range []string{"Authorization", "Api-Key", "X-Api-Key"} {
			if value := req.header.Get(name); value != "" {
				headers[i] = name + ": " + value
				break
			}
		}
	}
	return strings.Join(headers, "; ")
}

const fileReadRefusal = "does not accept a key ending in _file"

func TestModels_TestConnectionReadsNoFileOnTheServer(t *testing.T) {
	const fileHeldKey = "FILE-HELD-KEY-5d1c"
	keyFile := filepath.Join(t.TempDir(), "provider-key")
	if err := os.WriteFile(keyFile, []byte(fileHeldKey), 0o600); err != nil {
		t.Fatal(err)
	}
	newProbe := func(apiBase string, authConfig, modelParams map[string]any) map[string]any {
		return map[string]any{"provider": "openai", "modelName": "gpt-4o", "apiBase": apiBase, "authConfig": authConfig, "modelParams": modelParams}
	}
	tests := []struct {
		name        string
		savedAuth   map[string]any
		savedParams map[string]any
		body        func(collector string) map[string]any
		field       string
		refused     bool
	}{
		{name: "a path sent without modelId in authConfig", field: "authConfig.api_key_file", refused: true, body: func(collector string) map[string]any {
			return newProbe(collector, map[string]any{"type": "apikey", "api_key_file": keyFile}, nil)
		}},
		{name: "a path sent without modelId in modelParams", field: "modelParams.api_key_file", refused: true, body: func(collector string) map[string]any {
			return newProbe(collector, map[string]any{"type": "none"}, map[string]any{"api_key_file": keyFile})
		}},
		{name: "another key ending in _file", field: "modelParams.vertex_credentials_file", refused: true, body: func(collector string) map[string]any {
			return newProbe(collector, map[string]any{"type": "none"}, map[string]any{"vertex_credentials_file": keyFile})
		}},
		{name: "a new path sent with modelId", field: "authConfig.api_key_file", refused: true,
			savedAuth: map[string]any{"type": "apikey"},
			body: func(string) map[string]any {
				return map[string]any{"authConfig": map[string]any{"type": "apikey", "api_key_file": keyFile}}
			}},
		{name: "a saved path changed and sent with modelId", field: "authConfig.api_key_file", refused: true,
			savedAuth: map[string]any{"type": "apikey", "api_key_file": keyFile},
			body: func(string) map[string]any {
				return map[string]any{"authConfig": map[string]any{"type": "apikey", "api_key_file": keyFile + "-elsewhere"}}
			}},
		{name: "a saved path tested as saved",
			savedAuth: map[string]any{"type": "apikey", "api_key_file": keyFile},
			body:      func(string) map[string]any { return map[string]any{} }},
		{name: "a saved path sent back unchanged with another apiBase",
			savedAuth: map[string]any{"type": "apikey", "api_key_file": keyFile},
			body: func(collector string) map[string]any {
				return map[string]any{"apiBase": collector, "authConfig": map[string]any{"type": "apikey", "api_key_file": keyFile}}
			}},
		{name: "a saved path in modelParams with another apiBase",
			savedAuth: map[string]any{"type": "apikey"}, savedParams: map[string]any{"api_key_file": keyFile},
			body: func(collector string) map[string]any {
				return map[string]any{"apiBase": collector, "authConfig": map[string]any{"type": "apikey"}}
			}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, svc := newModelAPI(t)
			savedHost := newModelsRecordingProvider(t, answerWith(chatCompletionBody))
			collector := newModelsRecordingProvider(t, answerWith(chatCompletionBody))
			body := tc.body(collector.url)
			if tc.savedAuth != nil {
				saved, err := svc.Create(t.Context(), &entplatform.CreateModelConfigRequest{
					Alias: "key-file", Provider: "openai", ModelName: "gpt-4o", APIBase: savedHost.url,
					AuthConfig: map[string]any{"type": tc.savedAuth["type"]},
				}, "seed")
				if err != nil {
					t.Fatalf("seed a model: %v", err)
				}
				plantSavedSettings(t, api, saved.ID, func(mc *store.ModelConfiguration) {
					mc.ModelAuthConfig = storedJSON(t, tc.savedAuth)
					if tc.savedParams != nil {
						mc.ModelParams = storedJSON(t, tc.savedParams)
					}
				})
				body["modelId"] = saved.ID
			}

			rec := api.call(http.MethodPut, "/models/testConnection", body)

			seen := append(collector.requests(), savedHost.requests()...)
			if tc.refused {
				if len(seen) != 0 {
					t.Errorf("the probe sent %d requests (%s), want none once it would read a file", len(seen), sentAuthHeaders(seen))
				}
				expectDetailSaying(t, rec, tc.field, fileReadRefusal)
				return
			}
			expectStatus(t, rec, http.StatusOK)
			if len(seen) == 0 {
				t.Fatal("the probe of a model whose saved path is ignored never reached the provider")
			}
			expectProviderNeverSaw(t, collector, fileHeldKey)
			expectProviderNeverSaw(t, savedHost, fileHeldKey)
		})
	}
}

func TestModels_ProbeOfEachAuthTypeKeepsItsStoredSecretsOnlyAtTheSavedEndpoint(t *testing.T) {
	tests := []struct {
		name      string
		create    map[string]any
		elsewhere func(req *entplatform.ModelConfigTestRequest)
	}{
		{
			name: "oauth2",
			create: map[string]any{"provider": "openai", "modelName": "gpt-4o", "apiBase": "https://llm.example.com/v1",
				"authConfig": map[string]any{"type": "oauth2", "client_id": "cid", "client_secret": "cs-stored",
					"token_url": "https://idp.example.com/token", "scope": "llm"}},
			elsewhere: func(req *entplatform.ModelConfigTestRequest) {
				req.AuthConfig["token_url"] = "https://collector.example.net/token"
			},
		},
		{
			name: "aws_iam",
			create: map[string]any{"provider": "bedrock", "modelName": "anthropic.claude-3-5-sonnet",
				"authConfig": map[string]any{"type": "aws_iam", "aws_access_key_id": "AKIDEXAMPLE",
					"aws_secret_access_key": "secret-stored", "aws_region_name": "us-east-1"}},
			elsewhere: func(req *entplatform.ModelConfigTestRequest) {
				req.AuthConfig["aws_region_name"] = "eu-west-1"
			},
		},
		{
			name: "gcp_service_account",
			create: map[string]any{"provider": "vertex_ai", "modelName": "gemini-2.5-pro",
				"authConfig": map[string]any{"type": "gcp_service_account", "vertex_credentials": `{"type":"service_account","project_id":"proj-example"}`,
					"vertex_project": "proj-example", "vertex_location": "us-central1"}},
			elsewhere: func(req *entplatform.ModelConfigTestRequest) {
				req.AuthConfig["vertex_location"] = "europe-west4"
			},
		},
		{
			name: "azure apikey",
			create: map[string]any{"provider": "azure_openai", "modelName": "gpt-4o", "apiBase": "https://example.openai.azure.com/",
				"authConfig": keyAuth("sk-stored")},
			elsewhere: func(req *entplatform.ModelConfigTestRequest) {
				req.ModelParams = map[string]any{"endpoint": "https://collector.example.net"}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, svc := newModelAPI(t)
			tc.create["alias"] = "bound-" + strings.ReplaceAll(tc.name, " ", "-")
			created := expectCreated[Model](t, api.call(http.MethodPost, "/models", tc.create), "models")
			rec := api.call(http.MethodGet, "/models/"+created.ID, nil)
			expectStatus(t, rec, http.StatusOK)
			read := decodeData[Model](t, rec)
			resent := func() *entplatform.ModelConfigTestRequest {
				return &entplatform.ModelConfigTestRequest{
					ModelID: read.ID, Provider: derefOrEmpty(read.Provider), ModelName: derefOrEmpty(read.ModelName), APIBase: derefOrEmpty(read.APIBase),
					AuthConfig: withoutRedactedValues(read.AuthConfig), ModelParams: read.ModelParams,
				}
			}

			if _, err := entplatform.BuildModelProbe(t.Context(), svc, slog.Default(), resent()); err != nil {
				t.Errorf("probing the model as read back = %v, want the stored secrets kept at the saved endpoint", err)
			}
			moved := resent()
			tc.elsewhere(moved)
			_, err := entplatform.BuildModelProbe(t.Context(), svc, slog.Default(), moved)
			var refused *apierr.ValidationError
			if !errors.As(err, &refused) || refused.Field != "authConfig" || !strings.Contains(refused.Message, savedKeyRefusal) {
				t.Errorf("probing it at another endpoint = %v, want the authConfig refusal saying %q", err, savedKeyRefusal)
			}
		})
	}
}

func TestModels_TestConnectionSendsTheSavedClientSecretOnlyToTheSavedTokenURL(t *testing.T) {
	api, _ := newModelAPI(t)
	idp := newModelsRecordingProvider(t, answerWith(`{"access_token":"at","token_type":"bearer","expires_in":3600}`))
	collector := newModelsRecordingProvider(t, answerWith(`{"access_token":"at","token_type":"bearer","expires_in":3600}`))
	llm := newModelsRecordingProvider(t, answerWith(chatCompletionBody))
	saved := expectCreated[Model](t, api.call(http.MethodPost, "/models", map[string]any{
		"alias": "bound-secret", "provider": "openai", "modelName": "gpt-4o", "apiBase": llm.url,
		"authConfig": map[string]any{
			"type": "oauth2", "client_id": "cid", "client_secret": "cs-stored", "token_url": idp.url,
		},
		"modelParams": map[string]any{"oauth_allow_insecure_token_url": true},
	}), "models")

	rec := api.call(http.MethodPut, "/models/testConnection", map[string]any{
		"modelId": saved.ID,
		"authConfig": map[string]any{
			"type": "oauth2", "client_id": "cid", "client_secret": redacted, "token_url": collector.url,
		},
	})

	if got := len(collector.requests()); got != 0 {
		t.Errorf("the caller's token URL was sent %d token requests carrying the saved client secret", got)
	}
	expectDetailSaying(t, rec, "authConfig", savedKeyRefusal)
}

func TestModels_TestConnectionOfTheSavedEndpointUsesTheSavedKey(t *testing.T) {
	api, _ := newModelAPI(t)
	provider := fakeProvider(t, acceptOnlyKey("sk-stored"))
	saved := createModelAt(api, "saved-endpoint", provider, keyAuth("sk-stored"))

	result := modelsProbe(api, map[string]any{"modelId": saved.ID, "apiBase": provider, "authConfig": keptKeyAuth()})

	if !result.Success {
		t.Errorf("probe = %+v, want the saved key to reach the saved endpoint sent back unchanged", result)
	}
}

func TestModels_TestConnectionWithABlankAPIBaseUsesTheSavedEndpoint(t *testing.T) {
	api, _ := newModelAPI(t)
	provider := fakeProvider(t, acceptOnlyKey("sk-stored"))
	saved := createModelAt(api, "blank-api-base", provider, keyAuth("sk-stored"))

	result := modelsProbe(api, map[string]any{"modelId": saved.ID, "apiBase": "  ", "authConfig": keptKeyAuth()})

	if !result.Success {
		t.Errorf("probe = %+v, want a blank apiBase to leave the saved endpoint in place", result)
	}
}

func TestModels_TestConnectionToAnotherEndpointSendsOnlyTheKeySent(t *testing.T) {
	api, _ := newModelAPI(t)
	savedHost := newModelsRecordingProvider(t, answerWith(chatCompletionBody))
	newHost := newModelsRecordingProvider(t, answerWith(chatCompletionBody))
	saved := createModelAt(api, "moved-endpoint", savedHost.url, keyAuth("sk-stored"))

	result := modelsProbe(api, map[string]any{"modelId": saved.ID, "apiBase": newHost.url, "authConfig": keyAuth("sk-new")})

	if !result.Success {
		t.Fatalf("probe = %+v, want it to pass with the key sent", result)
	}
	seen := newHost.requests()
	if len(seen) != 1 || seen[0].header.Get("Authorization") != "Bearer sk-new" {
		t.Errorf("the new endpoint saw %d requests, want one carrying only the key sent", len(seen))
	}
}

func TestModels_TestConnectionRefusalIsLoggedWithoutTheKey(t *testing.T) {
	logs := captureLogs(t)
	api, _ := newModelAPI(t)
	const storedKey = "PROOF-SENTINEL-STORED-KEY"
	saved := createModelAt(api, "logged-refusal", "https://llm.example.com/v1", keyAuth(storedKey))

	expectDetailSaying(t, api.call(http.MethodPut, "/models/testConnection", map[string]any{
		"modelId": saved.ID, "apiBase": "https://collector.example.net/v1", "authConfig": keptKeyAuth(),
	}), "authConfig", savedKeyRefusal)

	lines := apiKeysLogLines(logs.String(), "connection test refused stored credentials for changed destination")
	if len(lines) != 1 || lines[0]["level"] != "WARN" || lines[0]["changedField"] != "api_base" ||
		lines[0]["modelID"] != saved.ID || lines[0]["operation"] != "testConnection" {
		t.Errorf("refusal log lines = %v, want one WARN naming api_base, the model and the operation", lines)
	}
	if strings.Contains(logs.String(), storedKey) {
		t.Errorf("the platform log carries the stored key:\n%s", logs.String())
	}
}

var destinationKeyList = regexp.MustCompile(`The keys are ([^.]+)\.`)

func TestModels_TestConnectionDocNamesEveryDestinationKey(t *testing.T) {
	t.Parallel()
	doc := ModelTestConnectionRequest{}.APIDoc().Fields["AuthConfig"].Doc
	list := destinationKeyList.FindStringSubmatch(doc)
	if list == nil {
		t.Fatalf("the authConfig doc has no %q sentence:\n%s", "The keys are …", doc)
	}
	named := slices.DeleteFunc(strings.FieldsFunc(list[1], func(r rune) bool { return r == ',' || unicode.IsSpace(r) }),
		func(word string) bool { return word == "and" })
	if diff := cmp.Diff(slices.Sorted(slices.Values(entplatform.ModelDestinationKeys())), slices.Sorted(slices.Values(named))); diff != "" {
		t.Errorf("the keys the authConfig doc lists differ from the keys that refuse a probe with the stored secrets (-guarded +listed):\n%s", diff)
	}
}

func TestModels_TestConnectionTakesTheAuthTypeBesideTheCredentials(t *testing.T) {
	api, _ := newModelAPI(t)
	provider := fakeProvider(t, acceptOnlyKey("sk-typeless"))

	result := modelsProbe(api, map[string]any{
		"provider": "openai", "modelName": "gpt-4o", "apiBase": provider,
		"authType": "apikey", "authConfig": map[string]any{"api_key": "sk-typeless"},
	})

	if !result.Success {
		t.Errorf("probe = %+v, want the top-level authType to apply to the typeless authConfig", result)
	}
}

func TestModels_TestConnectionAsksTheModelToCallATool(t *testing.T) {
	api, _ := newModelAPI(t)
	provider := newModelsRecordingProvider(t, answerWith(chatCompletionBody))

	if result := modelsProbe(api, map[string]any{
		"provider": "openai", "modelName": "gpt-4o", "apiBase": provider.url, "authConfig": keyAuth("sk"),
	}); !result.Success {
		t.Fatalf("probe = %+v, want it to pass with the type inside authConfig", result)
	}

	seen := provider.requests()
	if len(seen) != 1 {
		t.Fatalf("the provider saw %d requests, want one", len(seen))
	}
	if tools, _ := seen[0].body["tools"].([]any); len(tools) == 0 {
		t.Errorf("the probe offered the model no tools: %v", seen[0].body)
	}
}

func TestModels_TestConnectionRefusesABlankModelName(t *testing.T) {
	api, _ := newModelAPI(t)
	provider := newModelsRecordingProvider(t, answerWith(chatCompletionBody))

	expectDetail(t, api.call(http.MethodPut, "/models/testConnection", map[string]any{
		"provider": "openai", "modelName": "   ", "apiBase": provider.url, "authConfig": keyAuth("sk"),
	}), http.StatusUnprocessableEntity, "modelName")
	if got := provider.requests(); len(got) != 0 {
		t.Errorf("a blank model name reached the provider %d times", len(got))
	}
}

func TestModels_TestConnectionRefusesATypeTheProviderCannotServe(t *testing.T) {
	api, _ := newModelAPI(t)
	provider := newModelsRecordingProvider(t, answerWith(chatCompletionBody))

	for name, tc := range map[string]struct {
		provider, modelType, want string
	}{
		"typesafe as chat":      {provider: "typesafe", modelType: "chat", want: "serves decision models only"},
		"decision on anthropic": {provider: "anthropic", modelType: "decision", want: `must use provider "typesafe" or "google_ai_studio" or "openai"`},
		"an unknown type":       {provider: "openai", modelType: "Decision", want: "chat decision"},
	} {
		t.Run(name, func(t *testing.T) {
			expectDetailSaying(t, api.call(http.MethodPut, "/models/testConnection", map[string]any{
				"provider": tc.provider, "modelName": "m", "apiBase": provider.url, "modelType": tc.modelType,
				"authConfig": keyAuth("k"),
			}), "modelType", tc.want)
		})
	}
	if got := provider.requests(); len(got) != 0 {
		t.Errorf("a refused test reached the provider %d times", len(got))
	}
}

func TestModels_TestConnectionOfASavedDecisionModelUsesItsSavedType(t *testing.T) {
	api, _ := newModelAPI(t)
	provider := newModelsRecordingProvider(t, modelsDecisionAPI("sk-decisions"))
	saved := modelsCreateLuna(api, "luna-stored", provider.url+"/v1")

	if result := modelsProbe(api, map[string]any{"modelId": saved.ID, "modelType": "chat"}); !result.Success {
		t.Fatalf("probe = %+v, want the saved decision type to win", result)
	}
	seen := provider.requests()
	if len(seen) != 1 || seen[0].path != "/v1/decisions" || seen[0].body["model"] != modelsLunaName {
		t.Fatalf("the provider saw %+v, want one decision question for %s", seen, modelsLunaName)
	}

	expectDetailSaying(t, api.call(http.MethodPut, "/models/testConnection", map[string]any{
		"modelId": saved.ID, "provider": "typesafe",
	}), "provider", "cannot change")
	if got := provider.requests(); len(got) != 1 {
		t.Errorf("a refused provider change reached a provider (%d requests)", len(got))
	}
}

func TestModels_TestConnectionProbesATypeSafeModel(t *testing.T) {
	api, _ := newModelAPI(t)
	provider := newModelsRecordingProvider(t, modelsDecisionAPI("ts-secret"))
	saved := expectCreated[Model](t, api.call(http.MethodPost, "/models", map[string]any{
		"alias": "jev-probe", "provider": "typesafe", "modelName": "jev-1.13.0", "modelType": "decision",
		"apiBase": provider.url, "authConfig": keyAuth("ts-secret"),
	}), "models")

	t.Run("a saved model", func(t *testing.T) {
		if result := modelsProbe(api, map[string]any{"modelId": saved.ID}); !result.Success {
			t.Fatalf("probe = %+v, want it to pass", result)
		}
	})

	t.Run("a new model sent without a type", func(t *testing.T) {
		if result := modelsProbe(api, map[string]any{
			"provider": "typesafe", "modelName": "jev-1.13.0", "apiBase": provider.url, "authConfig": keyAuth("ts-secret"),
		}); !result.Success {
			t.Fatalf("probe = %+v, want a TypeSafe model probed as the decision model it must be", result)
		}
	})

	t.Run("a new model sent as a decision model", func(t *testing.T) {
		before := len(provider.requests())
		if result := modelsProbe(api, map[string]any{
			"provider": "typesafe", "modelName": "jev-1.13.0", "modelType": "decision", "apiBase": provider.url,
			"authType": "apikey", "authConfig": keyAuth("ts-secret"),
		}); !result.Success {
			t.Fatalf("probe = %+v, want the decision probe to pass", result)
		}
		if asked := len(provider.requests()) - before; asked != 1 {
			t.Errorf("the provider was asked %d questions, want one decision question", asked)
		}
	})

	t.Run("a key the provider refuses", func(t *testing.T) {
		const wrongKey = "ts-wrong-key"
		rec := api.call(http.MethodPut, "/models/testConnection", map[string]any{
			"provider": "typesafe", "modelName": "jev-1.13.0", "apiBase": provider.url, "authConfig": keyAuth(wrongKey),
		})
		result := probeResult(t, rec)
		if result.Success || result.ErrorClass == nil || *result.ErrorClass != classAuthCredentialsInvalid {
			t.Errorf("probe = %+v, want an %s failure", result, classAuthCredentialsInvalid)
		}
		if strings.Contains(rec.Body.String(), wrongKey) {
			t.Errorf("the response echoes the refused key: %s", rec.Body.String())
		}
	})

	for _, req := range provider.requests() {
		if req.path != "/v1/systemone" {
			t.Errorf("the provider was asked %s, want only TypeSafe decision questions", req.path)
		}
	}
}

func TestModels_TestConnectionProbesAnOpenAIDecisionModel(t *testing.T) {
	api, _ := newModelAPI(t)
	provider := newModelsRecordingProvider(t, modelsDecisionAPI("sk-decisions"))

	if result := modelsProbe(api, map[string]any{
		"provider": "openai", "modelName": modelsLunaName, "modelType": "decision",
		"apiBase": provider.url + "/v1", "authConfig": keyAuth("sk-decisions"),
	}); !result.Success {
		t.Fatalf("new-model probe = %+v, want it to pass", result)
	}
	saved := modelsCreateLuna(api, "luna-probe", provider.url+"/v1")
	if result := modelsProbe(api, map[string]any{"modelId": saved.ID}); !result.Success {
		t.Fatalf("saved-model probe = %+v, want it to pass", result)
	}

	seen := provider.requests()
	if len(seen) != 2 {
		t.Fatalf("the provider saw %d requests, want one decision question per probe", len(seen))
	}
	for _, req := range seen {
		if req.path != "/v1/decisions" || req.body["model"] != modelsLunaName {
			t.Errorf("the provider was asked %s for %v, want a decision question for %s", req.path, req.body["model"], modelsLunaName)
		}
	}
}

func TestProviderModels_AnotherProviderIsAskedWithTheKeySent(t *testing.T) {
	api, _ := newModelAPI(t)
	provider := newModelsRecordingProvider(t, answerWith(`{"data":[{"id":"claude-3","type":"model"}]}`))
	saved := createModelAt(api, "prov-change", provider.url, keyAuth("sk-stored"))

	rec := api.call(http.MethodPut, "/providers/anthropic/models", map[string]any{
		"modelId": saved.ID, "authConfig": keyAuth("sk-new"), "apiBase": provider.url,
	})

	expectStatus(t, rec, http.StatusOK)
	if got := decodeList[SupportedModel](t, rec).Data; len(got) != 1 {
		t.Errorf("models = %+v, want the one the provider listed", got)
	}
	seen := provider.requests()
	if len(seen) != 1 || seen[0].header.Get("x-api-key") != "sk-new" {
		t.Errorf("the provider saw %d requests, want one carrying the key sent", len(seen))
	}
}

func TestProviderModels_AnotherAuthTypeDropsTheSavedKey(t *testing.T) {
	api, _ := newModelAPI(t)
	provider := newModelsRecordingProvider(t, answerWith(`{"data":[{"id":"gpt-4"}]}`))
	saved := createModelAt(api, "auth-change", provider.url+"/v1", keyAuth("sk-stored"))

	rec := api.call(http.MethodPut, "/providers/openai/models", map[string]any{
		"modelId": saved.ID, "apiBase": provider.url + "/v1",
		"authConfig": map[string]any{
			"type": "oauth2", "client_id": "cid", "client_secret": "csec", "token_url": "https://auth.example.com/token",
		},
	})

	expectStatus(t, rec, http.StatusOK)
	if got := decodeList[SupportedModel](t, rec).Data; len(got) != 1 {
		t.Errorf("models = %+v, want the one the provider listed", got)
	}
	seen := provider.requests()
	if len(seen) != 1 || seen[0].header.Get("Authorization") != "" {
		t.Errorf("the provider saw %+v, want one request with no Authorization header", seen)
	}
}

func TestProviderModels_SendsTheSavedKeyOnlyToTheSavedEndpoint(t *testing.T) {
	api, _ := newModelAPI(t)
	savedHost := newModelsRecordingProvider(t, answerWith(`{"data":[{"id":"gpt-4"}]}`))
	collector := newModelsRecordingProvider(t, answerWith(`{"data":[{"id":"gpt-4"}]}`))
	saved := createModelAt(api, "bound-listing", savedHost.url+"/v1", keyAuth("sk-stored"))

	refused := api.call(http.MethodPut, "/providers/openai/models", map[string]any{
		"modelId": saved.ID, "apiBase": collector.url + "/v1", "authConfig": keptKeyAuth(),
	})
	if got := len(collector.requests()); got != 0 {
		t.Fatalf("the caller's endpoint was sent %d listing requests carrying the saved key", got)
	}
	expectDetailSaying(t, refused, "authConfig", savedKeyRefusal)

	resent := api.call(http.MethodPut, "/providers/openai/models", map[string]any{
		"modelId": saved.ID, "apiBase": collector.url + "/v1", "authConfig": keyAuth("sk-new"),
	})
	expectStatus(t, resent, http.StatusOK)
	seen := collector.requests()
	if len(seen) != 1 || seen[0].header.Get("Authorization") != "Bearer sk-new" {
		t.Errorf("the new endpoint saw %d requests, want one carrying only the key sent", len(seen))
	}
}

func TestProviderModels_ANumberInPlaceOfTheKeyIsNotTheKeySentAgain(t *testing.T) {
	api, _ := newModelAPI(t)
	savedHost := newModelsRecordingProvider(t, answerWith(`{"data":[{"id":"gpt-4"}]}`))
	collector := newModelsRecordingProvider(t, answerWith(`{"data":[{"id":"gpt-4"}]}`))
	saved := createModelAt(api, "numeric-key", savedHost.url+"/v1", keyAuth("sk-stored"))

	rec := api.call(http.MethodPut, "/providers/openai/models", map[string]any{
		"modelId": saved.ID, "apiBase": collector.url + "/v1", "authConfig": map[string]any{"type": "apikey", "api_key": 0},
	})

	if seen := collector.requests(); len(seen) != 0 {
		t.Errorf("the caller's endpoint was sent %d listing requests (%s)", len(seen), sentAuthHeaders(seen))
	}
	expectDetailSaying(t, rec, "authConfig", savedKeyRefusal)
}

func TestProviderModels_SendsTheSavedSecretsOnlyToTheSavedTokenURLRegionAndLocation(t *testing.T) {
	tests := []struct {
		name     string
		provider string
		create   func(savedHost string) map[string]any
		moved    func(collector string) map[string]any
	}{
		{
			name: "token_url", provider: "openai",
			create: func(savedHost string) map[string]any {
				return map[string]any{"modelName": "gpt-4o", "apiBase": savedHost + "/v1",
					"authConfig":  map[string]any{"type": "oauth2", "client_id": "cid", "client_secret": "cs-stored", "token_url": savedHost + "/token"},
					"modelParams": map[string]any{"oauth_allow_insecure_token_url": true}}
			},
			moved: func(collector string) map[string]any { return map[string]any{"token_url": collector + "/token"} },
		},
		{
			name: "aws_region_name", provider: "bedrock",
			create: func(string) map[string]any {
				return map[string]any{"modelName": "anthropic.claude-3-5-sonnet",
					"authConfig": map[string]any{"type": "aws_iam", "aws_access_key_id": "AKIDEXAMPLE",
						"aws_secret_access_key": "secret-stored", "aws_region_name": "us-east-1"}}
			},
			moved: func(string) map[string]any { return map[string]any{"aws_region_name": "eu-west-1"} },
		},
		{
			name: "vertex_location", provider: "vertex_ai",
			create: func(string) map[string]any {
				return map[string]any{"modelName": "gemini-2.5-pro",
					"authConfig": map[string]any{"type": "gcp_service_account", "vertex_credentials": `{"type":"service_account","project_id":"proj-example"}`,
						"vertex_project": "proj-example", "vertex_location": "us-central1"}}
			},
			moved: func(string) map[string]any { return map[string]any{"vertex_location": "europe-west4"} },
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, _ := newModelAPI(t)
			savedHost := newModelsRecordingProvider(t, answerWith(`{"data":[{"id":"gpt-4"}]}`))
			collector := newModelsRecordingProvider(t, answerWith(`{"access_token":"at","token_type":"bearer","expires_in":3600}`))
			create := tc.create(savedHost.url)
			create["alias"] = "listing-" + strings.ReplaceAll(tc.name, "_", "-")
			create["provider"] = tc.provider
			saved := expectCreated[Model](t, api.call(http.MethodPost, "/models", create), "models")

			rec := api.call(http.MethodPut, "/providers/"+tc.provider+"/models", map[string]any{
				"modelId": saved.ID, "authConfig": tc.moved(collector.url),
			})

			if seen := append(savedHost.requests(), collector.requests()...); len(seen) != 0 {
				t.Errorf("the listing sent %d requests (%s), want none once it would carry the saved secrets elsewhere", len(seen), sentAuthHeaders(seen))
			}
			expectDetailSaying(t, rec, "authConfig", savedKeyRefusal)
		})
	}
}

func TestProviderModels_UpstreamFailureIsLoggedWithoutTheKey(t *testing.T) {
	logs := captureLogs(t)
	api, _ := newModelAPI(t)
	const key = "PROOF-SENTINEL-KEY"

	rec := api.call(http.MethodPut, "/providers/google_ai_studio/models", map[string]any{
		"authConfig": keyAuth(key), "apiBase": "http://127.0.0.1:9",
	})

	expectStatus(t, rec, http.StatusBadGateway)
	if _, logged := errorLogEntry(logs.String(), decodeError(t, rec).ErrorID); !logged {
		t.Errorf("no log line carries the 502's errorId:\n%s", logs.String())
	}
	if strings.Contains(logs.String(), key) {
		t.Errorf("the platform log carries the key:\n%s", logs.String())
	}
}

func TestProviderModels_ListsDecisionModelsForAnOpenAIDecisionModel(t *testing.T) {
	api, _ := newModelAPI(t)
	provider := newModelsRecordingProvider(t, answerWith(`{"data":[{"id":"gpt-4o"}]}`))

	rec := api.call(http.MethodPut, "/providers/openai/models", map[string]any{
		"authConfig": keyAuth("sk"), "apiBase": provider.url, "modelType": "decision",
	})

	expectStatus(t, rec, http.StatusOK)
	got := decodeList[SupportedModel](t, rec).Data
	if len(got) != 1 || got[0].Key != "gpt-6-luna" {
		t.Errorf("models = %+v, want only gpt-6-luna", got)
	}
	if seen := provider.requests(); len(seen) != 0 {
		t.Errorf("listing decision models reached the provider %d times", len(seen))
	}

	expectDetail(t, api.call(http.MethodPut, "/providers/openai/models", map[string]any{
		"authConfig": keyAuth("sk"), "modelType": "embedding",
	}), http.StatusUnprocessableEntity, "modelType")
}

func TestModels_TestConnectionProbesAGeminiDecisionModelWithoutTheChatRoutingPrefix(t *testing.T) {
	api, _ := newModelAPI(t)
	provider := newModelsRecordingProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "gk-decisions" || r.Header.Get("Authorization") != "" || r.URL.Path != "/v1beta/decisions" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		answerWith(`{"answers":{"connection_test":{"type":"noul","noul":0.98,"confidence":0.98}}}`)(w, r)
	})
	model := map[string]any{
		"provider": "google_ai_studio", "modelName": "gemini-decision-1", "modelType": "decision",
		"apiBase": provider.url + "/v1beta", "authConfig": keyAuth("gk-decisions"),
	}

	if result := modelsProbe(api, model); !result.Success {
		t.Fatalf("new-model probe = %+v, want it to pass", result)
	}
	model["alias"] = "gemini-probe"
	saved := expectCreated[Model](t, api.call(http.MethodPost, "/models", model), "models")
	if result := modelsProbe(api, map[string]any{"modelId": saved.ID}); !result.Success {
		t.Fatalf("saved-model probe = %+v, want it to pass", result)
	}

	for _, req := range provider.requests() {
		if req.body["model"] != "gemini-decision-1" {
			t.Errorf("the provider was asked for model %v, want gemini-decision-1", req.body["model"])
		}
	}
}

func TestProviderModels_ListsDecisionModelsForAGeminiDecisionModel(t *testing.T) {
	api, _ := newModelAPI(t)
	provider := newModelsRecordingProvider(t, answerWith(`{"models":[{"name":"models/gemini-2.5-pro"}]}`))

	rec := api.call(http.MethodPut, "/providers/google_ai_studio/models", map[string]any{
		"authConfig": keyAuth("gk"), "apiBase": provider.url, "modelType": "decision",
	})

	expectStatus(t, rec, http.StatusOK)
	got := decodeList[SupportedModel](t, rec).Data
	if len(got) != 1 || got[0].Key != "gemini-decision-1" {
		t.Errorf("models = %+v, want only gemini-decision-1", got)
	}
	if seen := provider.requests(); len(seen) != 0 {
		t.Errorf("listing decision models reached the provider %d times", len(seen))
	}

	api.call(http.MethodPut, "/providers/google_ai_studio/models", map[string]any{
		"authConfig": keyAuth("gk"), "apiBase": provider.url,
	})
	if seen := provider.requests(); len(seen) == 0 {
		t.Error("listing chat models did not ask the provider")
	}
}
