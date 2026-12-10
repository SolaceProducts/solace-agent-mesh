// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"log/slog"
	"reflect"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

func TestBuildAgentConfig_PlatformKeysReplaceOrRemoveAuthoredOnes(t *testing.T) {
	t.Parallel()
	authored := []byte(`{"generated_rules": {"from": "the author"}, "removed_rules": {"from": "the author"}, "kept": "yes"}`)
	agent := &store.Agent{ID: idgen.New(), Name: "plain-agent", Type: AgentTypeStandard, AdditionalConfigurations: authored}
	generated := map[string]any{"from": "the platform"}

	cfg, err := NewYAMLService("test-ns", slog.Default()).BuildAgentConfig(agent, nil, nil, nil, nil, DeployOptions{
		ExtraAppConfig: map[string]any{"generated_rules": generated, "removed_rules": nil},
	})
	if err != nil {
		t.Fatal(err)
	}

	apps, _ := cfg["apps"].([]map[string]any)
	if len(apps) != 1 {
		t.Fatalf("config = %v, want one app", cfg)
	}
	app, _ := apps[0]["app_config"].(map[string]any)
	if !reflect.DeepEqual(app["generated_rules"], generated) {
		t.Errorf("generated_rules = %#v, want the platform's", app["generated_rules"])
	}
	if got, present := app["removed_rules"]; present {
		t.Errorf("removed_rules = %#v, want it removed", got)
	}
	if app["kept"] != "yes" {
		t.Errorf("kept = %#v, want the authored key the platform did not name", app["kept"])
	}
}
