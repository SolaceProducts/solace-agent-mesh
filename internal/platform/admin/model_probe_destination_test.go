// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/maximhq/bifrost/core/schemas"
)

var guardedEndpointKeys = []string{
	"api_base",
	"endpoint",
	"url",
	"endpoints",
	"batch_s3_config",
	"region",
	"aws_region_name",
	"vertex_location",
	"oauth_token_url",
	"oauth_token_url_file",
	"api_ca_cert",
	"oauth_ca_cert",
}

var guardedTLSFlags = []string{
	"api_skip_tls_verify",
	"oauth_skip_tls_verify",
	"oauth_allow_insecure_token_url",
}

var bifrostProviderFieldsThatChooseNoHost = []string{
	"client_id", "client_secret", "tenant_id", "scopes", "use_speech_endpoints", "use_voice_live_endpoints",
	"project_id", "project_number", "auth_credentials", "force_single_region", "use_session_routing", "aws_workload_identity",
	"access_key", "secret_key", "session_token", "arn", "role_arn", "external_id", "session_name", "batch_role_arn",
}

func TestChangedModelDestination_NamesEveryGuardedKey(t *testing.T) {
	t.Parallel()
	for _, key := range guardedEndpointKeys {
		saved := map[string]any{key: "https://saved.example.com"}
		sending := map[string]any{key: "https://collector.example.net"}
		if got := changedModelDestination(saved, sending); got != key {
			t.Errorf("a changed %s reads as %q, want %q", key, got, key)
		}
	}
	for _, flag := range guardedTLSFlags {
		if got := changedModelDestination(map[string]any{}, map[string]any{flag: true}); got != flag {
			t.Errorf("turning on %s reads as %q, want %q", flag, got, flag)
		}
	}
}

func TestChangedModelDestination_ReadsAnUnchangedDestinationAsUnchanged(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		saved   map[string]any
		sending map[string]any
	}{
		{name: "a flag left out matches false", saved: map[string]any{"api_skip_tls_verify": false}, sending: map[string]any{}},
		{name: "surrounding spaces", saved: map[string]any{"api_base": "https://saved.example.com"}, sending: map[string]any{"api_base": " https://saved.example.com "}},
		{
			name:    "the same endpoints object",
			saved:   map[string]any{"endpoints": map[string]any{"runtime": "vpce-1.bedrock-runtime.example.com"}},
			sending: map[string]any{"endpoints": map[string]any{"runtime": "vpce-1.bedrock-runtime.example.com"}},
		},
		{name: "a generation parameter", saved: map[string]any{"temperature": 0.2}, sending: map[string]any{"temperature": 0.9}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := changedModelDestination(tc.saved, tc.sending); got != "" {
				t.Errorf("destination reads as changed at %q", got)
			}
		})
	}
}

func TestModelEndpointKeys_ClassifyEveryBifrostProviderField(t *testing.T) {
	t.Parallel()
	for _, config := range []any{schemas.AzureKeyConfig{}, schemas.VertexKeyConfig{}, schemas.BedrockKeyConfig{}, schemas.OllamaKeyConfig{}} {
		typ := reflect.TypeOf(config)
		for i := range typ.NumField() {
			field := typ.Field(i)
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if name == "-" {
				continue
			}
			if !slices.Contains(modelEndpointKeys, name) && !slices.Contains(bifrostProviderFieldsThatChooseNoHost, name) {
				t.Errorf("%s.%s (json %q) is neither a guarded endpoint key nor listed as choosing no host; classify it", typ.Name(), field.Name, name)
			}
		}
	}
}

func TestStoredModelSecretsCheck_CountsOnlyTheCallersOwnValueAsSentAgain(t *testing.T) {
	t.Parallel()
	stored := map[string]any{"type": "apikey", "api_key": "sk-stored"}
	tests := []struct {
		name string
		sent map[string]any
		want bool
	}{
		{name: "no key sent", sent: map[string]any{"type": "apikey"}, want: true},
		{name: "a number in place of the key", sent: map[string]any{"type": "apikey", "api_key": float64(0)}, want: true},
		{name: "true in place of the key", sent: map[string]any{"type": "apikey", "api_key": true}, want: true},
		{name: "an object in place of the key", sent: map[string]any{"type": "apikey", "api_key": map[string]any{}}, want: true},
		{name: "the caller's own key", sent: map[string]any{"type": "apikey", "api_key": "sk-new"}, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check := storedModelSecretsCheck{storedAuth: stored, sendingAuth: mergeModelAuthConfig(stored, tc.sent), sentAuth: tc.sent}
			if got := check.sendsStoredSecret(); got != tc.want {
				t.Errorf("sendsStoredSecret = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestChangedModelDestination_CatchesAGuardedKeyInAnotherSpelling(t *testing.T) {
	t.Parallel()
	saved := map[string]any{"endpoints": map[string]any{"runtime": "vpce-1.bedrock-runtime.example.com"}}
	for _, spelling := range []string{"Endpoints", "ENDPOINT", "endpointſ", "Api_Base"} {
		sending := map[string]any{"endpoints": saved["endpoints"], spelling: map[string]any{"runtime": "collector.example.net"}}
		if got := changedModelDestination(saved, sending); got != spelling {
			t.Errorf("%q reads as %q, want it caught as a changed destination", spelling, got)
		}
	}
}
