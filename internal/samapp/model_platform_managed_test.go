// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package samapp

import "testing"

func TestParseModelConfig_MarksAModelSavedOnThePlatform(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  map[string]any
		want bool
	}{
		{"a model saved on the platform", map[string]any{"model": "openai/gpt-4o", ModelConfigIDKey: "0190c6a2-5b1e-7c3d-9e4f-a1b2c3d4e5f6"}, true},
		{"an operator's runtime model block", map[string]any{"model": "openai/gpt-4o"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := ParseModelConfig(tc.raw, nil)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if cfg.PlatformManaged != tc.want {
				t.Errorf("PlatformManaged = %v, want %v", cfg.PlatformManaged, tc.want)
			}
		})
	}
}
