// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

const externalAccountJSON = `{"type":"external_account","audience":"aud","subject_token_type":"urn:ietf:params:oauth:token-type:jwt",` +
	`"token_url":"https://sts.example.com/token","credential_source":{"file":"/var/run/secrets/token"}}`

func TestRefuseModelHostReads_NamesEverySettingThatReadsFromTheServer(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		authConfig  map[string]any
		modelParams map[string]any
		want        []string
	}{
		{"a key that names a file", map[string]any{"api_key_file": "/etc/key"}, nil, []string{"authConfig.api_key_file"}},
		{"an environment reference", map[string]any{"aws_session_token": "env.SECRET"}, nil, []string{"authConfig.aws_session_token"}},
		{"a vault reference", map[string]any{"aws_secret_access_key": "vault.secret/key"}, nil, []string{"authConfig.aws_secret_access_key"}},
		{"a reference object", map[string]any{"aws_access_key_id": map[string]any{"type": "env", "ref": "env.SECRET"}}, nil, []string{"authConfig.aws_access_key_id"}},
		{"the older reference object", nil, map[string]any{"endpoint": map[string]any{"env_var": "SECRET", "from_env": true}}, []string{"modelParams.endpoint"}},
		{"a reference nested in an object", nil, map[string]any{"endpoints": map[string]any{"runtime": "env.SECRET", "other": "https://bedrock.example.com"}}, []string{"modelParams.endpoints.runtime"}},
		{"a reference in a list", nil, map[string]any{"fallbacks": []any{"https://a.example.com", "env.SECRET"}}, []string{"modelParams.fallbacks[1]"}},
		{"an external account credential as text", map[string]any{"vertex_credentials": externalAccountJSON}, nil, []string{"authConfig.vertex_credentials"}},
		{"an external account credential as an object", nil, map[string]any{"AUTH_CREDENTIALS": map[string]any{"type": "external_account"}}, []string{"modelParams.AUTH_CREDENTIALS"}},
		{"an external account credential whose type is spelled in capitals", map[string]any{"vertex_credentials": `{"TYPE":"external_account"}`}, nil, []string{"authConfig.vertex_credentials"}},
		{"an external account credential wrapped in a value object", map[string]any{"vertex_credentials": map[string]any{"value": externalAccountJSON}}, nil, []string{"authConfig.vertex_credentials"}},
		{"a wrapped external account credential that claims to be a service account", map[string]any{"vertex_credentials": map[string]any{"value": externalAccountJSON, "type": "service_account"}}, nil, []string{"authConfig.vertex_credentials"}},
		{"a credential with no type", nil, map[string]any{"auth_credentials": `{"client_email":"sa@example.com"}`}, []string{"modelParams.auth_credentials"}},
		{"a credential that is not JSON", map[string]any{"vertex_credentials": "/var/run/secrets/key.json"}, nil, []string{"authConfig.vertex_credentials"}},
		{"an environment reference after a space", nil, map[string]any{"endpoint": " env.SECRET"}, []string{"modelParams.endpoint"}},
		{"a vault reference after a tab", nil, map[string]any{"api_base": "\tvault.secret/key"}, []string{"modelParams.api_base"}},
		{"an environment reference as the token URL's tenant", map[string]any{"token_url": "https://login.microsoftonline.com/env.SECRET/oauth2/v2.0/token"}, nil, []string{"authConfig.token_url"}},
		{"an environment reference that LiteLLM reads", map[string]any{"aws_session_token": "os.environ/SECRET"}, nil, []string{"authConfig.aws_session_token"}},
		{"an OIDC token that LiteLLM reads from a file", map[string]any{"aws_web_identity_token": "oidc/file//var/run/secrets/kubernetes.io/serviceaccount/token"}, nil, []string{"authConfig.aws_web_identity_token"}},
		{"an OIDC token that LiteLLM reads from the environment", nil, map[string]any{"aws_web_identity_token": "oidc/env/SECRET"}, []string{"modelParams.aws_web_identity_token"}},
		{"LiteLLM's name for the Vertex credential", map[string]any{"vertex_ai_credentials": externalAccountJSON}, nil, []string{"authConfig.vertex_ai_credentials"}},
		{"a LiteLLM reference in a header", nil, map[string]any{"extra_headers": map[string]any{"X-Key": "os.environ/SECRET"}}, []string{"modelParams.extra_headers.X-Key"}},
		{"a reference object holding another reference", nil, map[string]any{"endpoints": map[string]any{"runtime": map[string]any{"type": "env", "ref": "SECRET", "value": map[string]any{"type": "env", "ref": "env.OTHER"}}}}, []string{"modelParams.endpoints.runtime"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := RefuseModelHostReads(tc.authConfig, tc.modelParams)
			invalid, ok := errors.AsType[*ValidationError](err)
			if !ok {
				t.Fatalf("err = %v, want a ValidationError", err)
			}
			got := make([]string, 0, len(invalid.Details))
			for field := range invalid.Details {
				got = append(got, field)
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("refused %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRefuseModelHostReads_AcceptsSettingsThatReadNothing(t *testing.T) {
	t.Parallel()
	authConfig := map[string]any{
		"type":               "gcp_service_account",
		"vertex_credentials": `{"type":"service_account","project_id":"example-project"}`,
		"api_key_file":       nil,
	}
	modelParams := map[string]any{
		"temperature":   0.2,
		"user":          "environment.team",
		"input_file_id": "file-abc",
		"vault_addr":    "https://vault.example.com",
		"stop":          []any{"env", "vault"},
		"endpoints":     map[string]any{"runtime": "https://bedrock.example.com"},
		"extra_headers": map[string]any{"X-Env": "env.prod", "X-Vault": "vault.corp.example.com"},
	}
	if err := RefuseModelHostReads(authConfig, modelParams); err != nil {
		t.Errorf("err = %v, want none", err)
	}
	for name, credential := range map[string]any{
		"a service-account key as an object": map[string]any{"type": "service_account", "project_id": "example-project"},
		"an empty credential":                "",
		"a credential read back redacted":    RedactedSentinel,
	} {
		if err := RefuseModelHostReads(map[string]any{"type": "gcp_service_account", "vertex_credentials": credential}, nil); err != nil {
			t.Errorf("%s: err = %v, want none", name, err)
		}
	}
	tenantTokenURL := map[string]any{"type": "oauth2", "token_url": "https://login.microsoftonline.com/example.onmicrosoft.com/oauth2/v2.0/token"}
	if err := RefuseModelHostReads(tenantTokenURL, nil); err != nil {
		t.Errorf("a token URL naming a tenant: err = %v, want none", err)
	}
}

func TestModelSettingsWithoutHostReads_LeavesNothingThatReadsFromTheServer(t *testing.T) {
	t.Parallel()
	settings := map[string]any{
		"api_key_file":       "/etc/key",
		"aws_session_token":  "os.environ/SECRET",
		"vertex_credentials": map[string]any{"value": externalAccountJSON, "type": "service_account"},
		"token_url":          "https://login.microsoftonline.com/env.SAM_TEST_STRIPPED_SETTING/oauth2/v2.0/token",
		"endpoint":           " env.SAM_TEST_STRIPPED_SETTING",
		"endpoints": map[string]any{
			"runtime": map[string]any{"type": "env", "ref": "SAM_TEST_STRIPPED_SETTING", "value": map[string]any{"type": "env", "ref": "env.OTHER"}},
			"mantle":  map[string]any{"env_var": "SAM_TEST_STRIPPED_SETTING", "from_env": true},
			"other":   "https://bedrock.example.com",
		},
		"fallbacks":              []any{"https://a.example.com", "env.SAM_TEST_STRIPPED_SETTING", map[string]any{"ref": "env.SAM_TEST_STRIPPED_SETTING", "value": ""}},
		"headers":                map[string]any{"x-key": "env.SAM_TEST_STRIPPED_SETTING"},
		"extra_headers":          map[string]any{"X-Env": "env.prod", "X-Key": "os.environ/SAM_TEST_STRIPPED_SETTING"},
		"vertex_ai_credentials":  externalAccountJSON,
		"aws_web_identity_token": "oidc/file//var/run/secrets/kubernetes.io/serviceaccount/token",
		"extra_body":             map[string]any{},
		"temperature":            0.2,
	}

	stripped := ModelSettingsWithoutHostReads(settings)

	if left := ModelHostReadPaths(stripped, stripped); len(left) > 0 {
		t.Errorf("stripping left %v", left)
	}
	text, _ := json.Marshal(stripped)
	for _, needle := range []string{"SAM_TEST_STRIPPED_SETTING", "os.environ", "oidc/", "/etc/key", "external_account"} {
		if strings.Contains(string(text), needle) {
			t.Errorf("stripped settings still name %q: %s", needle, text)
		}
	}
	want := map[string]any{
		"endpoints":     map[string]any{"other": "https://bedrock.example.com"},
		"fallbacks":     []any{"https://a.example.com"},
		"extra_headers": map[string]any{"X-Env": "env.prod"},
		"extra_body":    map[string]any{},
		"temperature":   0.2,
	}
	if !reflect.DeepEqual(stripped, want) {
		t.Errorf("stripped = %s, want only the settings that read nothing", text)
	}
}

func TestRefuseModelHostReads_CostGrowsLinearlyWithNesting(t *testing.T) {
	const depth = 2000
	shallow := fastestCheckAndStrip(t, depth)
	deep := fastestCheckAndStrip(t, 2*depth)

	if ratio := float64(deep) / float64(shallow); ratio > 3 {
		t.Errorf("doubling the nesting from %d to %d objects multiplied the time by %.1f (%s to %s), want about 2",
			depth, 2*depth, ratio, shallow, deep)
	}
}

func fastestCheckAndStrip(t *testing.T, depth int) time.Duration {
	t.Helper()
	var nested any = map[string]any{"value": "leaf", "type": "plain"}
	for range depth {
		nested = map[string]any{"value": "level", "next": nested}
	}
	settings := map[string]any{"deep": nested}
	fastest := time.Duration(math.MaxInt64)
	for range 3 {
		start := time.Now()
		if err := RefuseModelHostReads(nil, settings); err != nil {
			t.Fatalf("err = %v, want none", err)
		}
		ModelSettingsWithoutHostReads(settings)
		fastest = min(fastest, time.Since(start))
	}
	return fastest
}

func TestToRawLiteLLMConfig_LeavesOutSettingsThatReadFromTheServer(t *testing.T) {
	t.Parallel()
	raw := ToRawLiteLLMConfig(modelConfigWith(
		`{"type":"apikey","api_key":"saved-key","api_key_file":"/etc/key","aws_session_token":"env.SECRET"}`,
		`{"temperature":0.2,"vertex_credentials":`+quoteJSON(externalAccountJSON)+`,"endpoints":{"runtime":"env.SECRET","other":"https://bedrock.example.com"}}`,
	))
	for _, key := range []string{"api_key_file", "aws_session_token", "vertex_credentials"} {
		if _, present := raw[key]; present {
			t.Errorf("the runtime config carries %s: %v", key, raw[key])
		}
	}
	if raw["api_key"] != "saved-key" || raw["temperature"] != 0.2 {
		t.Errorf("the runtime config lost a setting that reads nothing: %v", raw)
	}
	endpoints, _ := raw["endpoints"].(map[string]any)
	if _, present := endpoints["runtime"]; present || endpoints["other"] != "https://bedrock.example.com" {
		t.Errorf("endpoints = %v, want only the one that reads nothing", endpoints)
	}
}

func modelConfigWith(authConfig, modelParams string) *store.ModelConfiguration {
	return &store.ModelConfiguration{Provider: "openai", ModelName: "gpt-4o", ModelAuthConfig: authConfig, ModelParams: modelParams}
}

func quoteJSON(text string) string {
	quoted, _ := json.Marshal(text)
	return string(quoted)
}
