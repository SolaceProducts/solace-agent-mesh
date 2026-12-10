// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

//go:build linux

package str

import (
	"log/slog"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

func TestBuildCommand_DirectModesPassOnlyIsolatedEnv(t *testing.T) {
	for _, mode := range []string{"direct", "prlimit-only"} {
		t.Run(mode, func(t *testing.T) {
			setSTREnv(t, map[string]string{"PATH": "/host/bin", "HOME": "/home/str", "SOLACE_BROKER_PASSWORD": "broker-secret", "AWS_ROLE_ARN": "arn:aws:iam::123456789012:role/str"})
			runner := &SandboxRunner{cfg: SandboxConfig{Mode: mode}, logger: slog.Default()}
			runner.cfg.setDefaults()
			entry := &ManifestEntry{ToolName: "t", Executable: "/tools/x/run", ToolDir: "/tools/x"}
			want := slices.Concat([]string{"PATH=/host/bin", "HOME=/work/home", "PYTHONPATH=/tools/x"}, workScratchEnv)

			cmd, err := runner.buildCommand(t.Context(), entry, []string{"/tmp/args.json"}, testWorkDir, nil, "", slog.Default())
			if err != nil {
				t.Fatalf("buildCommand(%s): %v", mode, err)
			}

			if diff := cmp.Diff(want, cmd.Env, cmpopts.SortSlices(func(a, b string) bool { return a < b })); diff != "" {
				t.Errorf("buildCommand(%s) env mismatch (-want +got):\n%s", mode, diff)
			}
		})
	}
}
