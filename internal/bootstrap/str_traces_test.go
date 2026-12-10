// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package bootstrap

import (
	"context"
	"log/slog"
	"slices"
	"testing"
)

func TestInstallSTROTLPTraces(t *testing.T) {
	mismatched := map[string]any{"management_server": map[string]any{"exporters": []any{
		map[string]any{"type": "otlp", "endpoint": "http://a:4318", "protocol": "http", "traces": true, "sample_ratio": 0.5},
		map[string]any{"type": "otlp", "endpoint": "http://b:4318", "protocol": "http", "traces": true, "sample_ratio": 1.0},
	}}}
	for name, tc := range map[string]struct {
		flag     string
		root     map[string]any
		app      map[string]any
		wantErr  bool
		wantName []string
	}{
		"root exporter with flag on": {
			flag: "true", root: tracesExporterCfg("http://localhost:4318", nil),
			wantName: []string{"otlp_traces"},
		},
		"app exporter with flag on": {
			flag: "true", app: tracesExporterCfg("http://localhost:4318", nil),
			wantName: []string{"otlp_traces"},
		},
		"flag off": {
			flag: "false", root: tracesExporterCfg("http://localhost:4318", nil),
		},
		"no exporters": {
			flag: "true",
		},
		"must-match mismatch": {
			flag: "true", root: mismatched, wantErr: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("SAM_FEATURE_OTEL_TRACING", tc.flag)
			register, err := InstallSTROTLPTraces(context.Background(), tc.root, tc.app, "sam-str", slog.New(slog.DiscardHandler))
			if (err != nil) != tc.wantErr {
				t.Fatalf("InstallSTROTLPTraces error = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			reg := &fakeRegistrar{}
			register(reg)
			t.Cleanup(func() {
				for _, c := range reg.comps {
					_ = c.Stop(context.Background())
				}
			})
			if !slices.Equal(reg.names, tc.wantName) {
				t.Fatalf("registered %v, want %v", reg.names, tc.wantName)
			}
		})
	}
}
