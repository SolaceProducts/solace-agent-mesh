// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package awe

import (
	"bytes"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
)

func TestSkillStdioMCPAllowed(t *testing.T) {
	registry := features.NewRegistry()
	if err := features.LoadFlags(registry); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name       string
		allowEnv   string
		legacyFlag string
		registry   *features.Registry
		want       bool
		wantLog    string
	}{
		{name: "off by default", registry: registry, want: false},
		{name: "env var true allows", allowEnv: "true", registry: registry, want: true},
		{name: "env var accepts 1", allowEnv: "1", registry: registry, want: true},
		{name: "env var is case insensitive", allowEnv: " TRUE ", registry: registry, want: true},
		{name: "env var false refuses", allowEnv: "false", registry: registry, want: false},
		{name: "env var false wins over the deprecated flag", allowEnv: "false", legacyFlag: "true", registry: registry, want: false},
		{name: "unrecognised value refuses and warns", allowEnv: "maybe", registry: registry, want: false, wantLog: "unrecognised value for SAM_ALLOW_SKILL_MCP_STDIO"},
		{name: "deprecated flag still allows and warns", legacyFlag: "true", registry: registry, want: true, wantLog: "SAM_FEATURE_SKILL_MCP_STDIO is deprecated"},
		{name: "blank env var falls through to the deprecated flag", allowEnv: "  ", legacyFlag: "true", registry: registry, want: true, wantLog: "SAM_FEATURE_SKILL_MCP_STDIO is deprecated"},
		{name: "nil registry refuses", legacyFlag: "true", registry: nil, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(allowSkillStdioMCPEnvVar, tc.allowEnv)
			t.Setenv(features.EnvVarName(deprecatedSkillStdioMCPFlag), tc.legacyFlag)
			var logs bytes.Buffer
			if got := skillStdioMCPAllowed(tc.registry, captureLogger(&logs)); got != tc.want {
				t.Errorf("skillStdioMCPAllowed() = %v, want %v", got, tc.want)
			}
			if tc.wantLog != "" && !strings.Contains(logs.String(), tc.wantLog) {
				t.Errorf("want log containing %q, got:\n%s", tc.wantLog, logs.String())
			}
			if tc.wantLog == "" && logs.Len() != 0 {
				t.Errorf("want no log, got:\n%s", logs.String())
			}
		})
	}
}
