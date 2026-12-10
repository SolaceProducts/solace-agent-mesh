// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"log/slog"
	"testing"

	"github.com/google/go-cmp/cmp"
	"gopkg.in/yaml.v3"
)

func appConfigFromYAML(t *testing.T, yamlStr string) map[string]any {
	t.Helper()
	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(yamlStr), &parsed); err != nil {
		t.Fatalf("invalid YAML: %v\n%s", err, yamlStr)
	}
	apps := parsed["apps"].([]any)
	return apps[0].(map[string]any)["app_config"].(map[string]any)
}

func TestBuildAgentConfigFull_AgentWithVolumeSlotsGetsNoVolumeServiceFromThePlatform(t *testing.T) {
	t.Parallel()
	a := builtinAgent(t)
	a.AdditionalConfigurations = []byte(`{"volumes":[{"name":"test_ws","provision":"auto_create","ttl":"1h"}]}`)

	svc := NewYAMLService("test-ns", slog.Default())
	yamlStr, err := svc.GenerateAgentYAMLFull(a, []string{"builtin_volume_tools"}, nil, nil, nil,
		ToolEmission{BuiltinVolumeBindings: map[string]map[string]string{"builtin_volume_tools": {"workspace": "test_ws"}}})
	if err != nil {
		t.Fatalf("GenerateAgentYAMLFull: %v", err)
	}

	cfg := appConfigFromYAML(t, yamlStr)
	if vs, ok := cfg["volume_service"]; ok {
		t.Errorf("volume_service = %v, want none: the AWE opens its volume store from its own root config", vs)
	}
	wantSlots := []any{map[string]any{"name": "test_ws", "provision": "auto_create", "ttl": "1h"}}
	if diff := cmp.Diff(wantSlots, cfg["volumes"]); diff != "" {
		t.Errorf("volumes (-want +got):\n%s", diff)
	}
}
