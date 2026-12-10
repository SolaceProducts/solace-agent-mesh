// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package pull

import (
	"net/http"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/wire"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform"
)

func TestPullLeavesOutASettingThatReadsFromTheServer(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+platform.APIV2Prefix+"/models", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Page(w, []wire.ModelResponse{{
			ID: "id-1", Alias: "from-a-file", Provider: new("openai"), ModelName: new("gpt-4o"),
			AuthType:    "apikey",
			AuthConfig:  map[string]any{"type": "apikey", "api_key": "<REDACTED>", "api_key_file": "/etc/secrets/openai"},
			ModelParams: map[string]any{"temperature": 0.2, "endpoints": map[string]any{"runtime": "env.BEDROCK_RUNTIME"}},
		}})
	})
	res := &Result{}

	entries, _, err := pullModels(t.Context(), newV2PlatformClient(t, mux), Options{}, res)

	if err != nil || len(entries) != 1 {
		t.Fatalf("pullModels: %d entries, err %v", len(entries), err)
	}
	yaml := string(entries[0].content)
	for _, setting := range []string{"api_key_file", "/etc/secrets/openai", "endpoints", "BEDROCK_RUNTIME"} {
		if strings.Contains(yaml, setting) {
			t.Errorf("the pulled model carries %q:\n%s", setting, yaml)
		}
	}
	if !strings.Contains(yaml, "temperature: 0.2") {
		t.Errorf("the pulled model lost a setting that reads nothing:\n%s", yaml)
	}
	warnings := strings.Join(res.Warnings, "\n")
	for _, path := range []string{"authConfig.api_key_file", "modelParams.endpoints.runtime"} {
		if !strings.Contains(warnings, path) {
			t.Errorf("warnings = %q, want one naming %s", warnings, path)
		}
	}
	if !strings.Contains(warnings, "${VAR} or vault:// reference") {
		t.Errorf("warnings = %q, want them to say to write a reference that sam config resolves, not a secret", warnings)
	}
}
