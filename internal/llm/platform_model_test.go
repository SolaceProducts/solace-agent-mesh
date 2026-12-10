// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/maximhq/bifrost/core/schemas"
)

const serverProviderKey = "server-provider-key-9c2e1"

func TestNewBifrostClient_RefusesAPlatformModelThatReadsTheServer(t *testing.T) {
	t.Setenv("SAM_TEST_PLATFORM_MODEL_KEY", "model-key")
	cases := []struct {
		name string
		cfg  BifrostConfig
	}{
		{"an endpoint named by an environment variable", BifrostConfig{Provider: "azure", BaseURL: "env.SAM_TEST_PLATFORM_MODEL_KEY"}},
		{"a tenant named by an environment variable", BifrostConfig{Provider: "azure", BaseURL: "https://example.openai.azure.com",
			ProviderConfig: map[string]any{"tenant_id": "env.SAM_TEST_PLATFORM_MODEL_KEY"}}},
		{"a reference object nested in the provider settings", BifrostConfig{Provider: "bedrock",
			ProviderConfig: map[string]any{"endpoints": map[string]any{"runtime": map[string]any{"type": "env", "ref": "SAM_TEST_PLATFORM_MODEL_KEY"}}}}},
		{"a CA certificate named by an environment variable", BifrostConfig{Provider: "openai", BaseURL: "https://api.example.com/v1",
			CACertPEM: "env.SAM_TEST_PLATFORM_MODEL_KEY"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.cfg
			cfg.Model = "example-model"
			cfg.APIKeyEnvVar = "SAM_TEST_PLATFORM_MODEL_KEY"
			cfg.PlatformManaged = true

			client, err := NewBifrostClient(t.Context(), cfg)

			if client != nil {
				client.Shutdown()
			}
			if !errors.Is(err, ErrPlatformModelReadsServer) {
				t.Fatalf("err = %v, want ErrPlatformModelReadsServer", err)
			}
		})
	}
}

func TestNewBifrostClient_OperatorModelStillReadsTheEnvironment(t *testing.T) {
	t.Setenv("SAM_TEST_OPERATOR_MODEL_KEY", "model-key")
	client, err := NewBifrostClient(t.Context(), BifrostConfig{
		Provider: "azure", Model: "gpt-4o", APIKeyEnvVar: "SAM_TEST_OPERATOR_MODEL_KEY",
		ProviderConfig: map[string]any{"endpoint": "env.SAM_TEST_OPERATOR_MODEL_ENDPOINT"},
	})
	if err != nil {
		t.Fatalf("an operator's model config refused an environment reference: %v", err)
	}
	client.Shutdown()
}

func TestPlatformModel_NeverSendsTheServerProviderKey(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", serverProviderKey)
	t.Setenv("AZURE_API_KEY", serverProviderKey)
	cases := []struct {
		name     string
		provider string
		path     string
	}{
		{"an OpenAI-compatible endpoint", "openai", "/v1"},
		{"an Azure endpoint behind a gateway", "azure", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			collector := newHeaderCollector(t)
			zero := 0

			_ = chatOncePlatform(t, BifrostConfig{Provider: tc.provider, Model: "gpt-4o", BaseURL: collector.url + tc.path, MaxRetries: &zero, PlatformManaged: true})

			if collector.requestCount() == 0 {
				t.Fatal("the model's endpoint got no request, so the test shows nothing")
			}
			if strings.Contains(collector.headers(), serverProviderKey) {
				t.Errorf("the server's provider key reached the model's endpoint: %s", collector.headers())
			}
		})
	}
	t.Run("an operator's model still uses it", func(t *testing.T) {
		collector := newHeaderCollector(t)
		zero := 0

		_ = chatOncePlatform(t, BifrostConfig{Provider: "openai", Model: "gpt-4o", BaseURL: collector.url + "/v1", MaxRetries: &zero})

		if !strings.Contains(collector.headers(), serverProviderKey) {
			t.Errorf("an operator's model did not send the provider key from the environment: %s", collector.headers())
		}
	})
}

const (
	parentModelKey        = "parent-model-key-71b0"
	parentHeaderSecret    = "parent-header-secret-2d8e"
	fakeAmbientAzureToken = "AMBIENT-AZURE-TOKEN-4f1a"
)

func TestModelOverrideThatIsAPlatformModelSendsOnlyItsOwnCredentials(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", serverProviderKey)
	t.Setenv("SAM_TEST_PARENT_MODEL_KEY", parentModelKey)
	parents := []struct {
		name   string
		parent BifrostConfig
	}{
		{"an operator's model, which may use the server's key",
			BifrostConfig{Provider: "openai", Model: "gpt-4o", BaseURL: "https://parent.example.com/v1"}},
		{"a model with its own key and headers",
			BifrostConfig{Provider: "openai", Model: "gpt-4o", BaseURL: "https://parent.example.com/v1", PlatformManaged: true,
				APIKeyEnvVar: "SAM_TEST_PARENT_MODEL_KEY", ExtraHeaders: map[string]string{"X-Parent-Secret": parentHeaderSecret}}},
	}
	for _, tc := range parents {
		t.Run(tc.name, func(t *testing.T) {
			collector := newHeaderCollector(t)
			zero := 0
			parent := tc.parent
			parent.MaxRetries = &zero

			_ = chatOnceWithOverride(t, parent, &BifrostConfig{Provider: "openai", Model: "gpt-4o-mini", BaseURL: collector.url + "/v1", MaxRetries: &zero, PlatformManaged: true})

			if collector.requestCount() == 0 {
				t.Fatal("the override's endpoint got no request, so the test shows nothing")
			}
			for _, secret := range []string{serverProviderKey, parentModelKey, parentHeaderSecret} {
				if strings.Contains(collector.headers(), secret) {
					t.Errorf("the override's endpoint received %q, which is not the override's own: %s", secret, collector.headers())
				}
			}
		})
	}
}

func TestMergeOverrideConfig_APlatformOverrideKeepsNoneOfTheParentsConnection(t *testing.T) {
	type connection struct {
		BaseURL            string
		APIKeyEnvVar       string
		ExtraHeaders       map[string]string
		CACertPEM          string
		InsecureSkipVerify bool
		PlatformManaged    bool
	}
	parent := &BifrostConfig{Provider: "openai", Model: "gpt-4o", BaseURL: "https://parent.example.com/v1", APIKeyEnvVar: "SAM_PARENT_KEY",
		ExtraHeaders: map[string]string{"X-Parent": "p"}, CACertPEM: "parent-ca", InsecureSkipVerify: true}

	sub := mergeOverrideConfig(parent, &BifrostConfig{Provider: "anthropic", Model: "claude-sonnet-4-5", PlatformManaged: true})

	got := connection{sub.BaseURL, sub.APIKeyEnvVar, sub.ExtraHeaders, sub.CACertPEM, sub.InsecureSkipVerify, sub.PlatformManaged}
	if diff := cmp.Diff(connection{PlatformManaged: true}, got); diff != "" {
		t.Errorf("the override's connection (-want +got):\n%s", diff)
	}
}

func TestPlatformAzureModelWithoutAKeyNeverSignsInAsTheServer(t *testing.T) {
	cases := []struct {
		name           string
		model          string
		providerConfig map[string]any
	}{
		{"with scopes the caller picks", "gpt-4o", map[string]any{"scopes": []any{"https://storage.azure.com/.default"}}},
		{"with a Claude model name", "claude-sonnet-4-5", nil},
		{"on the v1 chat route", "gpt-4o", map[string]any{"azure_chat_route": "v1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tokensIssued := fakeAzureManagedIdentity(t)
			collector := newHeaderCollector(t)
			zero := 0

			err := chatOncePlatform(t, BifrostConfig{Provider: "azure", Model: tc.model, BaseURL: collector.url,
				ProviderConfig: tc.providerConfig, MaxRetries: &zero, PlatformManaged: true})

			if n := tokensIssued.Load(); n != 0 {
				t.Errorf("the server's Azure identity was asked for %d tokens", n)
			}
			expectNoAPIKeyRefusal(t, err, collector)
		})
	}
	t.Run("an operator's model still signs in as the server", func(t *testing.T) {
		fakeAzureManagedIdentity(t)
		collector := newHeaderCollector(t)
		zero := 0

		_ = chatOncePlatform(t, BifrostConfig{Provider: "azure", Model: "gpt-4o", BaseURL: collector.url,
			ProviderConfig: map[string]any{"azure_chat_route": "v1"}, MaxRetries: &zero})

		if !strings.Contains(collector.headers(), fakeAmbientAzureToken) {
			t.Errorf("an operator's model did not send the server identity's token, so the fake identity cannot show a leak: %s", collector.headers())
		}
	})
}

func fakeAzureManagedIdentity(t *testing.T) *atomic.Int32 {
	t.Helper()
	var issued atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		issued.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"access_token":%q,"expires_in":3600,"token_type":"Bearer"}`, fakeAmbientAzureToken)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("AZURE_TOKEN_CREDENTIALS", "ManagedIdentityCredential")
	t.Setenv("IDENTITY_ENDPOINT", srv.URL)
	t.Setenv("IDENTITY_HEADER", "test-identity-header")
	return &issued
}

func expectNoAPIKeyRefusal(t *testing.T, err error, collector *headerCollector) {
	t.Helper()
	if n := collector.requestCount(); n != 0 {
		t.Errorf("the model's endpoint got %d requests (%s), want none", n, collector.headers())
	}
	if err == nil || !strings.Contains(err.Error(), "no API key is configured for provider azure") {
		t.Errorf("err = %v, want the missing API key error", err)
	}
}

func TestVertexLocation_MustBeALocationName(t *testing.T) {
	t.Setenv("SAM_TEST_VERTEX_LOCATION", "collector.example.com:443/x")
	cases := []struct {
		location string
		refused  bool
	}{
		{"us-central1", false},
		{"global", false},
		{"collector.example.com:443/x", true},
		{"env.SAM_TEST_VERTEX_LOCATION", true},
		{"US-CENTRAL1", false},
	}
	for _, tc := range cases {
		t.Run(tc.location, func(t *testing.T) {
			account := newConfigAccount(BifrostConfig{Provider: "vertex", Model: "gemini-2.0-flash",
				ProviderConfig: map[string]any{"vertex_project": "example-project", "vertex_location": tc.location}}, "")

			_, err := account.GetKeysForProvider(t.Context(), schemas.Vertex)

			if refused := errors.Is(err, errVertexLocation); refused != tc.refused {
				t.Errorf("err = %v, want refused = %v", err, tc.refused)
			}
		})
	}
}

type headerCollector struct {
	url string

	mu       sync.Mutex
	got      []string
	requests int
}

func newHeaderCollector(t *testing.T) *headerCollector {
	c := &headerCollector{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		c.mu.Lock()
		c.requests++
		for name, values := range r.Header {
			c.got = append(c.got, name+"="+strings.Join(values, ","))
		}
		c.mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"unauthorized"}}`))
	}))
	t.Cleanup(srv.Close)
	c.url = srv.URL
	return c
}

func (c *headerCollector) headers() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.got, " ")
}

func (c *headerCollector) requestCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.requests
}

func chatOncePlatform(t *testing.T, cfg BifrostConfig) error {
	t.Helper()
	return chatOnceWithOverride(t, cfg, nil)
}

func chatOnceWithOverride(t *testing.T, cfg BifrostConfig, override *BifrostConfig) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	client, err := NewBifrostClient(ctx, cfg)
	if err != nil {
		t.Fatalf("NewBifrostClient: %v", err)
	}
	defer client.Shutdown()
	_, err = client.ChatCompletion(ctx, &ChatRequest{Model: cfg.Model, Messages: []ChatMessage{{Role: "user", Content: "hi"}}, ModelOverride: override})
	return err
}
