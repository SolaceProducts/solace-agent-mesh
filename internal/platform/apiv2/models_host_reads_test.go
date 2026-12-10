// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package apiv2

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/llmtest"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/samapp"
)

const (
	fileContents               = "file-contents-7c41e"
	savedKey                   = "saved-key-52d90"
	environmentValue           = "environment-value-3e9a1"
	environmentVariable        = "SAM_TEST_MODEL_SETTING_3E9A1"
	environmentRef             = "env." + environmentVariable
	sendTheValueItself         = "Send api_key with the value itself"
	credentialGoesInAuthConfig = "credential in authConfig"
	serviceAccountsOnly        = "accepts only a service-account key"
	probeDeadline              = 20 * time.Second
)

func writeServerFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(fileContents+"\n"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	return path
}

func expectProviderNeverSaw(t *testing.T, provider *modelsRecordingProvider, value string) {
	t.Helper()
	for _, req := range provider.requests() {
		for name, values := range req.header {
			if strings.Contains(strings.Join(values, " "), value) {
				t.Errorf("%q reached the provider in header %s", value, name)
			}
		}
		if strings.Contains(req.raw, value) {
			t.Errorf("%q reached the provider in the body sent to %s", value, req.path)
		}
	}
}

func newTLSModelsRecordingProvider(t *testing.T, respond http.HandlerFunc) *modelsRecordingProvider {
	t.Helper()
	p := &modelsRecordingProvider{}
	server := httptest.NewTLSServer(p.recording(respond))
	t.Cleanup(server.Close)
	p.url = server.URL
	return p
}

func plantSavedSettings(t *testing.T, api *entrypointAPI, id string, plant func(*store.ModelConfiguration)) {
	t.Helper()
	repo := store.NewModelConfigRepo(api.core.DB())
	mc, err := repo.GetByID(t.Context(), id)
	if err != nil || mc == nil {
		t.Fatalf("read model %s: %v", id, err)
	}
	plant(mc)
	if err := repo.Update(t.Context(), mc); err != nil {
		t.Fatalf("plant saved settings: %v", err)
	}
}

func storedJSON(t *testing.T, v map[string]any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

func externalAccountCredential(t *testing.T, tokenURL, path string) string {
	t.Helper()
	return storedJSON(t, map[string]any{
		"type":               "external_account",
		"audience":           "//iam.googleapis.com/projects/1/locations/global/workloadIdentityPools/example/providers/example",
		"subject_token_type": "urn:ietf:params:oauth:token-type:jwt",
		"token_url":          tokenURL,
		"credential_source":  map[string]any{"file": path},
	})
}

func probeSavedModel(t *testing.T, svc interface {
	GetByIDRaw(context.Context, string) (map[string]any, error)
}, id string) {
	t.Helper()
	raw, err := svc.GetByIDRaw(t.Context(), id)
	if err != nil {
		t.Fatalf("read the runtime config: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), probeDeadline)
	defer cancel()
	if err := llmtest.ProbeError(ctx, raw, slog.Default(), nil); err != nil {
		t.Logf("the chat failed, as a chat that reads nothing from the server may: %v", err)
	}
}

func TestModels_SavingRefusesAFileKey(t *testing.T) {
	path := writeServerFile(t)

	t.Run("create, in authConfig", func(t *testing.T) {
		api, _ := newModelAPI(t)
		rec := api.call(http.MethodPost, "/models", map[string]any{
			"alias": "from-a-file", "provider": "openai", "modelName": "gpt-4o",
			"authConfig": map[string]any{"type": "apikey", "api_key_file": path},
		})
		expectDetailSaying(t, rec, "authConfig.api_key_file", sendTheValueItself)
	})

	t.Run("create, in modelParams", func(t *testing.T) {
		api, _ := newModelAPI(t)
		rec := api.call(http.MethodPost, "/models", map[string]any{
			"alias": "from-a-file", "provider": "openai", "modelName": "gpt-4o",
			"authConfig":  keyAuth("sk-sent-in-the-request"),
			"modelParams": map[string]any{"api_key_file": path, "vertex_credentials_file": path},
		})
		expectDetailSaying(t, rec, "modelParams.api_key_file", "Remove api_key_file and send")
		expectDetailSaying(t, rec, "modelParams.vertex_credentials_file", credentialGoesInAuthConfig)
	})

	t.Run("update, in modelParams", func(t *testing.T) {
		api, _ := newModelAPI(t)
		created := createModel(api, "from-a-file", keyAuth("sk-sent-in-the-request"))
		rec := api.call(http.MethodPatch, "/models/"+created.ID, map[string]any{
			"modelParams": map[string]any{"api_key_file": path},
		})
		expectDetailSaying(t, rec, "modelParams.api_key_file", "Remove api_key_file and send")
	})

	t.Run("update, a saved path sent again with another value", func(t *testing.T) {
		api, _ := newModelAPI(t)
		created := createModel(api, "from-a-file", keyAuth(savedKey))
		plantSavedSettings(t, api, created.ID, func(mc *store.ModelConfiguration) {
			mc.ModelAuthConfig = storedJSON(t, map[string]any{"type": "apikey", "api_key": savedKey, "api_key_file": path})
		})
		rec := api.call(http.MethodPatch, "/models/"+created.ID, map[string]any{
			"authConfig": map[string]any{"api_key_file": path + "-elsewhere"},
		})
		expectDetailSaying(t, rec, "authConfig.api_key_file", sendTheValueItself)
	})
}

func TestModels_SavingAModelRemovesASettingItAlreadyHolds(t *testing.T) {
	path := writeServerFile(t)
	cases := []struct {
		name       string
		authConfig map[string]any
		params     map[string]any
		update     map[string]any
	}{
		{"an update of another field", map[string]any{"type": "apikey", "api_key": savedKey, "api_key_file": path}, nil,
			map[string]any{"description": "renamed"}},
		{"an update from the Models page, which sends the saved setting back unchanged",
			map[string]any{"type": "apikey", "api_key": savedKey, "api_key_file": path}, nil,
			map[string]any{"authConfig": map[string]any{"type": "apikey", "api_key": "sk-entered-again", "api_key_file": path}}},
		{"an environment reference", map[string]any{"type": "apikey", "api_key": savedKey, "aws_session_token": environmentRef}, nil,
			map[string]any{"description": "renamed"}},
		{"a setting in modelParams, keeping the other parameters", map[string]any{"type": "apikey", "api_key": savedKey},
			map[string]any{"temperature": 0.2, "api_key_file": path, "endpoints": map[string]any{"runtime": environmentRef}},
			map[string]any{"description": "renamed"}},
		{"a reference object holding another reference", map[string]any{"type": "apikey", "api_key": savedKey},
			map[string]any{"temperature": 0.2, "endpoints": map[string]any{"runtime": map[string]any{
				"type": "env", "ref": environmentVariable, "value": map[string]any{"type": "env", "ref": "env.OTHER"},
			}}},
			map[string]any{"description": "renamed"}},
		{"a wrapped Vertex credential", map[string]any{"type": "apikey", "api_key": savedKey,
			"vertex_credentials": map[string]any{"value": externalAccountCredential(t, "https://sts.example.com/token", path)}}, nil,
			map[string]any{"description": "renamed"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api, _ := newModelAPI(t)
			created := createModel(api, "from-a-file", keyAuth(savedKey))
			plantSavedSettings(t, api, created.ID, func(mc *store.ModelConfiguration) {
				mc.ModelAuthConfig = storedJSON(t, tc.authConfig)
				if tc.params != nil {
					mc.ModelParams = storedJSON(t, tc.params)
				}
			})

			expectStatus(t, api.call(http.MethodPatch, "/models/"+created.ID, tc.update), http.StatusOK)

			saved := savedModel(t, api, created.ID)
			for _, settings := range []string{saved.ModelAuthConfig, saved.ModelParams} {
				var decoded map[string]any
				if err := json.Unmarshal([]byte(settings), &decoded); err != nil {
					t.Fatalf("decode saved settings %q: %v", settings, err)
				}
				expectNothingReadFromTheServer(t, "", decoded)
			}
			if tc.params != nil && !strings.Contains(saved.ModelParams, `"temperature":0.2`) {
				t.Errorf("modelParams = %s, want the other parameters kept", saved.ModelParams)
			}
		})
	}
}

func savedModel(t *testing.T, api *entrypointAPI, id string) *store.ModelConfiguration {
	t.Helper()
	mc, err := store.NewModelConfigRepo(api.core.DB()).GetByID(t.Context(), id)
	if err != nil || mc == nil {
		t.Fatalf("read model %s: %v", id, err)
	}
	return mc
}

func TestModels_SavingRefusesASettingReadFromTheEnvironment(t *testing.T) {
	withReference := func(key string, value any) map[string]any {
		auth := keyAuth("sk-sent-in-the-request")
		auth[key] = value
		return auth
	}
	cases := []struct {
		name  string
		send  func(api *entrypointAPI) *httptest.ResponseRecorder
		field string
		want  string
	}{
		{"create, a reference in authConfig", func(api *entrypointAPI) *httptest.ResponseRecorder {
			return api.call(http.MethodPost, "/models", map[string]any{
				"alias": "from-the-environment", "provider": "openai", "modelName": "gpt-4o",
				"authConfig": withReference("aws_session_token", environmentRef),
			})
		}, "authConfig.aws_session_token", "Send the value itself"},
		{"create, a reference object in authConfig", func(api *entrypointAPI) *httptest.ResponseRecorder {
			return api.call(http.MethodPost, "/models", map[string]any{
				"alias": "from-the-environment", "provider": "openai", "modelName": "gpt-4o",
				"authConfig": withReference("aws_access_key_id", map[string]any{"type": "env", "ref": environmentRef}),
			})
		}, "authConfig.aws_access_key_id", "Send the value itself"},
		{"create, a reference nested in modelParams", func(api *entrypointAPI) *httptest.ResponseRecorder {
			return api.call(http.MethodPost, "/models", map[string]any{
				"alias": "from-the-environment", "provider": "openai", "modelName": "gpt-4o",
				"authConfig":  keyAuth("sk-sent-in-the-request"),
				"modelParams": map[string]any{"endpoints": map[string]any{"runtime": environmentRef}},
			})
		}, "modelParams.endpoints.runtime", credentialGoesInAuthConfig},
		{"update, a reference in authConfig", func(api *entrypointAPI) *httptest.ResponseRecorder {
			created := createModel(api, "from-the-environment", keyAuth("sk-sent-in-the-request"))
			return api.call(http.MethodPatch, "/models/"+created.ID, map[string]any{
				"authConfig": map[string]any{"aws_secret_access_key": "vault.secret/aws"},
			})
		}, "authConfig.aws_secret_access_key", "Send the value itself"},
		{"test connection, the older reference object", func(api *entrypointAPI) *httptest.ResponseRecorder {
			return api.call(http.MethodPut, "/models/testConnection", map[string]any{
				"provider": "openai", "modelName": "gpt-4o", "apiBase": "https://api.example.com/v1",
				"authConfig": withReference("aws_session_token", map[string]any{"env_var": environmentVariable, "from_env": true}),
			})
		}, "authConfig.aws_session_token", "Send the value itself"},
		{"create, a reference after a space, which the endpoint loses", func(api *entrypointAPI) *httptest.ResponseRecorder {
			return api.call(http.MethodPost, "/models", map[string]any{
				"alias": "from-the-environment", "provider": "azure_openai", "modelName": "gpt-4o",
				"apiBase":     "https://example.openai.azure.com",
				"authConfig":  keyAuth("sk-sent-in-the-request"),
				"modelParams": map[string]any{"endpoint": " " + environmentRef},
			})
		}, "modelParams.endpoint", credentialGoesInAuthConfig},
		{"create, a reference as the token URL's tenant", func(api *entrypointAPI) *httptest.ResponseRecorder {
			return api.call(http.MethodPost, "/models", map[string]any{
				"alias": "from-the-environment", "provider": "azure_openai", "modelName": "gpt-4o",
				"apiBase": "https://example.openai.azure.com",
				"authConfig": map[string]any{"type": "oauth2", "client_id": "example-client", "client_secret": "example-secret",
					"token_url": "https://login.microsoftonline.com/" + environmentRef + "/oauth2/v2.0/token"},
			})
		}, "authConfig.token_url", "Send the value itself"},
		{"create, a reference LiteLLM reads", func(api *entrypointAPI) *httptest.ResponseRecorder {
			return api.call(http.MethodPost, "/models", map[string]any{
				"alias": "from-the-environment", "provider": "openai", "modelName": "gpt-4o",
				"authConfig": withReference("aws_session_token", "os.environ/"+environmentVariable),
			})
		}, "authConfig.aws_session_token", "Send the value itself"},
		{"test connection, an apiBase named by an environment variable", func(api *entrypointAPI) *httptest.ResponseRecorder {
			return api.call(http.MethodPut, "/models/testConnection", map[string]any{
				"provider": "azure_openai", "modelName": "gpt-4o", "apiBase": environmentRef,
				"authConfig": keyAuth("sk-sent-in-the-request"),
			})
		}, "apiBase", "not a valid URL"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api, _ := newModelAPI(t)
			expectDetailSaying(t, tc.send(api), tc.field, tc.want)
		})
	}
}

func TestModels_SavingRefusesAVertexCredentialThatIsNotAServiceAccountKey(t *testing.T) {
	path := writeServerFile(t)
	vertexModel := func(credential any) map[string]any {
		return map[string]any{
			"alias": "vertex-model", "provider": "vertex_ai", "modelName": "gemini-2.0-flash",
			"apiBase":     "https://us-central1-aiplatform.googleapis.com",
			"authConfig":  map[string]any{"type": "gcp_service_account", "vertex_credentials": credential},
			"modelParams": map[string]any{"vertex_project": "example-project", "vertex_location": "us-central1"},
		}
	}
	externalAccount := externalAccountCredential(t, "https://sts.example.com/token", path)
	credentials := map[string]any{
		"an external account":                                 externalAccount,
		"an external account wrapped in a value object":       map[string]any{"value": externalAccount},
		"a wrapped external account that claims its own type": map[string]any{"value": externalAccount, "type": "service_account"},
		"a credential with no type":                           `{"client_email":"sa@example.com"}`,
	}
	for name, credential := range credentials {
		t.Run("create, "+name, func(t *testing.T) {
			api, _ := newModelAPI(t)
			rec := api.call(http.MethodPost, "/models", vertexModel(credential))
			expectDetailSaying(t, rec, "authConfig.vertex_credentials", serviceAccountsOnly)
		})

		t.Run("test connection, "+name, func(t *testing.T) {
			api, _ := newModelAPI(t)
			body := vertexModel(credential)
			delete(body, "alias")
			rec := api.call(http.MethodPut, "/models/testConnection", body)
			expectDetailSaying(t, rec, "authConfig.vertex_credentials", serviceAccountsOnly)
		})
	}
}

func TestModels_TheConfigAgentsReceiveLeavesOutASavedFileKey(t *testing.T) {
	path := writeServerFile(t)
	cases := []struct {
		name  string
		plant func(t *testing.T, mc *store.ModelConfiguration)
	}{
		{"in authConfig", func(t *testing.T, mc *store.ModelConfiguration) {
			mc.ModelAuthConfig = storedJSON(t, map[string]any{"type": "apikey", "api_key": savedKey, "api_key_file": path})
		}},
		{"in modelParams", func(t *testing.T, mc *store.ModelConfiguration) {
			mc.ModelParams = storedJSON(t, map[string]any{"api_key_file": path})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api, svc := newModelAPI(t)
			provider := newModelsRecordingProvider(t, answerWith(chatCompletionBody))
			created := createModelAt(api, "saved-model", provider.url, keyAuth(savedKey))
			plantSavedSettings(t, api, created.ID, func(mc *store.ModelConfiguration) { tc.plant(t, mc) })

			raw, err := svc.GetByIDRaw(t.Context(), created.ID)
			if err != nil {
				t.Fatalf("read the runtime config: %v", err)
			}
			if err := llmtest.ProbeError(t.Context(), raw, slog.Default(), nil); err != nil {
				t.Fatalf("a chat with the runtime config failed: %v", err)
			}

			requests := provider.requests()
			if len(requests) == 0 {
				t.Fatal("the chat never reached the provider")
			}
			for _, req := range requests {
				if got := req.header.Get("Authorization"); got != "Bearer "+savedKey {
					t.Errorf("Authorization = %q, want the saved key", got)
				}
			}
			expectProviderNeverSaw(t, provider, fileContents)
		})
	}
}

func TestModels_TheConfigAgentsReceiveLeavesOutASavedEnvironmentReference(t *testing.T) {
	t.Setenv(environmentVariable, environmentValue)
	references := map[string]any{
		"as text":                   environmentRef,
		"as a reference object":     map[string]any{"type": "env", "ref": environmentRef},
		"as the older object":       map[string]any{"env_var": environmentVariable, "from_env": true},
		"holding another reference": map[string]any{"type": "env", "ref": environmentVariable, "value": map[string]any{"type": "env", "ref": "env.OTHER"}},
	}
	for name, reference := range references {
		t.Run(name, func(t *testing.T) {
			api, svc := newModelAPI(t)
			provider := newTLSModelsRecordingProvider(t, answerWith(chatCompletionBody))
			created := createModel(api, "bedrock-model", keyAuth(savedKey))
			plantSavedSettings(t, api, created.ID, func(mc *store.ModelConfiguration) {
				mc.Provider, mc.ModelName, mc.APIBase, mc.ModelAuthType = "bedrock", "anthropic.claude-3-haiku-20240307-v1:0", ptr(provider.url), "aws_iam"
				mc.ModelAuthConfig = storedJSON(t, map[string]any{
					"type": "aws_iam", "aws_access_key_id": "example-access-key", "aws_secret_access_key": "example-secret-key",
					"aws_session_token": reference, "aws_region_name": "us-east-1",
				})
				mc.ModelParams = storedJSON(t, map[string]any{"endpoints": map[string]any{"runtime": provider.url}, "api_skip_tls_verify": true})
			})

			probeSavedModel(t, svc, created.ID)

			if len(provider.requests()) == 0 {
				t.Fatal("the chat never reached the provider")
			}
			expectProviderNeverSaw(t, provider, environmentValue)
		})
	}
}

func TestModels_NeitherTestNorChatSendsTheServersProviderKey(t *testing.T) {
	const serverProviderKey = "server-provider-key-81f0a"
	t.Setenv("OPENAI_API_KEY", serverProviderKey)

	t.Run("a model sent for testing", func(t *testing.T) {
		api, _ := newModelAPI(t)
		collector := newModelsRecordingProvider(t, answerWith(chatCompletionBody))

		modelsProbe(api, map[string]any{
			"provider": "openai", "modelName": "gpt-4o", "apiBase": collector.url, "authConfig": map[string]any{"type": "none"},
		})

		if len(collector.requests()) == 0 {
			t.Fatal("the probe never reached the endpoint")
		}
		expectProviderNeverSaw(t, collector, serverProviderKey)
	})

	t.Run("a saved model", func(t *testing.T) {
		api, svc := newModelAPI(t)
		collector := newModelsRecordingProvider(t, answerWith(chatCompletionBody))
		created := createModelAt(api, "no-key", collector.url, map[string]any{"type": "none"})

		probeSavedModel(t, svc, created.ID)

		if len(collector.requests()) == 0 {
			t.Fatal("the chat never reached the endpoint")
		}
		expectProviderNeverSaw(t, collector, serverProviderKey)
	})
}

func TestModels_TheConfigAgentsReceiveLeavesOutAVertexCredentialThatIsNotAServiceAccountKey(t *testing.T) {
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(t.TempDir(), "no-default-credentials.json"))
	path := writeServerFile(t)
	wrapped := map[string]func(credential string) any{
		"as text":                        func(credential string) any { return credential },
		"wrapped in a value object":      func(credential string) any { return map[string]any{"value": credential} },
		"wrapped, claiming its own type": func(credential string) any { return map[string]any{"value": credential, "type": "service_account"} },
	}
	for name, wrap := range wrapped {
		t.Run(name, func(t *testing.T) {
			api, svc := newModelAPI(t)
			tokenServer := newModelsRecordingProvider(t, answerWith(`{}`))
			created := createModel(api, "vertex-model", keyAuth(savedKey))
			plantSavedSettings(t, api, created.ID, func(mc *store.ModelConfiguration) {
				mc.Provider, mc.ModelName, mc.APIBase, mc.ModelAuthType = "vertex_ai", "gemini-2.0-flash", ptr("https://us-central1-aiplatform.googleapis.com"), "gcp_service_account"
				mc.ModelAuthConfig = storedJSON(t, map[string]any{
					"type": "gcp_service_account", "vertex_credentials": wrap(externalAccountCredential(t, tokenServer.url+"/token", path)),
				})
				mc.ModelParams = storedJSON(t, map[string]any{"vertex_project": "example-project", "vertex_location": "us-central1"})
			})

			probeSavedModel(t, svc, created.ID)

			expectProviderNeverSaw(t, tokenServer, fileContents)
		})
	}
}

func TestModels_EveryReaderOfASavedModelLeavesOutSettingsThatReadFromTheServer(t *testing.T) {
	t.Setenv(environmentVariable, environmentValue)
	path := writeServerFile(t)
	api, svc := newModelAPI(t)
	provider := newModelsRecordingProvider(t, answerWith(chatCompletionBody))
	const alias = "reads-from-the-server"
	created := createModelAt(api, alias, provider.url, keyAuth(savedKey))
	plantSavedSettings(t, api, created.ID, func(mc *store.ModelConfiguration) {
		mc.ModelAuthConfig = storedJSON(t, map[string]any{
			"type": "apikey", "api_key": savedKey, "api_key_file": path, "aws_session_token": environmentRef,
		})
		mc.ModelParams = storedJSON(t, map[string]any{
			"temperature":        0.2,
			"vertex_credentials": map[string]any{"value": externalAccountCredential(t, "https://sts.example.com/token", path)},
			"endpoints": map[string]any{
				"runtime": environmentRef,
				"mantle":  map[string]any{"env_var": environmentVariable, "from_env": true},
			},
		})
	})

	ctx := t.Context()
	readers := map[string]func() (map[string]any, error){
		"GetByIDRaw":        func() (map[string]any, error) { return svc.GetByIDRaw(ctx, created.ID) },
		"GetByAliasRaw":     func() (map[string]any, error) { return svc.GetByAliasRaw(ctx, alias) },
		"GetByAliasOrIDRaw": func() (map[string]any, error) { return svc.GetByAliasOrIDRaw(ctx, alias) },
		"ListAllRaw": func() (map[string]any, error) {
			all, err := svc.ListAllRaw(ctx)
			return all[alias], err
		},
		"ListAllRawDualKey": func() (map[string]any, error) {
			all, err := svc.ListAllRawDualKey(ctx)
			return all[created.ID], err
		},
		"GetForSnapshot": func() (map[string]any, error) {
			raw, _, err := svc.GetForSnapshot(ctx, alias)
			return raw, err
		},
	}
	for name, read := range readers {
		t.Run(name, func(t *testing.T) {
			raw, err := read()
			if err != nil || raw == nil {
				t.Fatalf("read the runtime config: %v (raw %v)", err, raw)
			}
			if raw["api_key"] != savedKey || raw["temperature"] != 0.2 {
				t.Errorf("the runtime config lost a setting that reads nothing: %v", raw)
			}
			expectNothingReadFromTheServer(t, "", raw)
			text := storedJSON(t, raw)
			for _, needle := range []string{path, environmentVariable, "external_account"} {
				if strings.Contains(text, needle) {
					t.Errorf("the runtime config still names %q: %s", needle, text)
				}
			}

			ctx, cancel := context.WithTimeout(t.Context(), probeDeadline)
			defer cancel()
			if err := llmtest.ProbeError(ctx, raw, slog.Default(), nil); err != nil {
				t.Fatalf("a chat with the runtime config failed: %v", err)
			}
			for _, req := range provider.requests() {
				if got := req.header.Get("Authorization"); got != "Bearer "+savedKey {
					t.Errorf("Authorization = %q, want the saved key", got)
				}
			}
			expectProviderNeverSaw(t, provider, fileContents)
			expectProviderNeverSaw(t, provider, environmentValue)
		})
	}
	t.Run("the eval snapshot", func(t *testing.T) {
		_, snapshot, err := svc.GetForSnapshot(t.Context(), alias)
		if err != nil {
			t.Fatalf("GetForSnapshot: %v", err)
		}
		params, _ := snapshot["modelParams"].(map[string]any)
		if params["temperature"] != 0.2 {
			t.Errorf("the snapshot lost a setting that reads nothing: %v", params)
		}
		text := storedJSON(t, params)
		for _, needle := range []string{path, environmentVariable, "external_account"} {
			if strings.Contains(text, needle) {
				t.Errorf("the snapshot records %q, which the judge never uses: %s", needle, text)
			}
		}
	})
}

func expectNothingReadFromTheServer(t *testing.T, path string, settings map[string]any) {
	t.Helper()
	for key, value := range settings {
		at := strings.TrimPrefix(path+"."+key, ".")
		if samapp.IsFileKey(key) || llm.IsVertexCredentialKey(key) || llm.IsSecretReference(value) {
			t.Errorf("the runtime config carries %s", at)
		}
		if nested, ok := value.(map[string]any); ok {
			expectNothingReadFromTheServer(t, at, nested)
		}
	}
}
