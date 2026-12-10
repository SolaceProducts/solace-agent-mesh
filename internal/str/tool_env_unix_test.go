// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

//go:build unix

package str

import (
	"log/slog"
	"os"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

const testWorkDir = "/work"

var workScratchEnv = []string{
	"TMPDIR=/work/tmp",
	"TMP=/work/tmp",
	"TEMP=/work/tmp",
	"LANG=C.UTF-8",
	"_SAM_SANDBOX_LIGHT=1",
	"SAM_RUNNER_ARGS_EPHEMERAL=1",
	"PYTHONDONTWRITEBYTECODE=1",
	"PYTHONNOUSERSITE=1",
}

var strHostEnv = map[string]string{
	"PATH":                              "/host/bin",
	"HOME":                              "/home/str",
	"SOLACE_BROKER_PASSWORD":            "broker-secret",
	"LLM_SERVICE_API_KEY":               "llm-secret",
	"TZ":                                "Europe/Paris",
	"SSL_CERT_FILE":                     "/certs/ca.pem",
	"PGSSLROOTCERT":                     "/ca-trust/ca-bundle.crt",
	"HTTPS_PROXY":                       "http://corp-proxy:8080",
	"ALL_PROXY":                         "socks5://corp-proxy:1080",
	"AWS_REGION":                        "eu-west-1",
	"AWS_ROLE_ARN":                      "arn:aws:iam::123456789012:role/str",
	"AWS_WEB_IDENTITY_TOKEN_FILE":       "/var/run/secrets/eks.amazonaws.com/serviceaccount/token",
	"AWS_ACCESS_KEY_ID":                 "AKIAEXAMPLE",
	"AWS_SECRET_ACCESS_KEY":             "aws-secret",
	"AWS_SESSION_TOKEN":                 "aws-session",
	"AWS_CONTAINER_AUTHORIZATION_TOKEN": "pod-identity-secret",
	"PIP_INDEX_URL":                     "https://pypi.example",
}

func setSTREnv(t *testing.T, env map[string]string) {
	t.Helper()
	for _, k := range slices.Concat(hostToolSettingKeys, hostProxyKeys) {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
}

func TestIsolatedDirectToolEnv(t *testing.T) {
	tests := []struct {
		name        string
		pythonPath  string
		proxyURL    string
		passthrough []string
		wantExtra   []string
	}{
		{
			name:       "without SAM proxy host settings and host proxy pass, and secrets, AWS workload identity and the host HOME do not",
			pythonPath: "/tools/x",
			wantExtra: []string{
				"PATH=/host/bin",
				"HOME=/work/home",
				"TZ=Europe/Paris",
				"SSL_CERT_FILE=/certs/ca.pem",
				"PGSSLROOTCERT=/ca-trust/ca-bundle.crt",
				"HTTPS_PROXY=http://corp-proxy:8080",
				"ALL_PROXY=socks5://corp-proxy:1080",
				"PYTHONPATH=/tools/x",
			},
		},
		{
			name:     "SAM proxy replaces host proxy and empty python path sets no PYTHONPATH",
			proxyURL: "http://127.0.0.1:3128",
			wantExtra: []string{
				"PATH=/host/bin",
				"HOME=/work/home",
				"TZ=Europe/Paris",
				"SSL_CERT_FILE=/certs/ca.pem",
				"PGSSLROOTCERT=/ca-trust/ca-bundle.crt",
				"HTTP_PROXY=http://127.0.0.1:3128",
				"HTTPS_PROXY=http://127.0.0.1:3128",
				"http_proxy=http://127.0.0.1:3128",
				"https_proxy=http://127.0.0.1:3128",
				"NO_PROXY=127.0.0.1:3128",
				"no_proxy=127.0.0.1:3128",
			},
		},
		{
			name:        "a passthrough name reaches the tool whatever its case",
			proxyURL:    "http://127.0.0.1:3128",
			passthrough: []string{" pip_index_url "},
			wantExtra: []string{
				"PATH=/host/bin",
				"HOME=/work/home",
				"TZ=Europe/Paris",
				"SSL_CERT_FILE=/certs/ca.pem",
				"PGSSLROOTCERT=/ca-trust/ca-bundle.crt",
				"PIP_INDEX_URL=https://pypi.example",
				"HTTP_PROXY=http://127.0.0.1:3128",
				"HTTPS_PROXY=http://127.0.0.1:3128",
				"http_proxy=http://127.0.0.1:3128",
				"https_proxy=http://127.0.0.1:3128",
				"NO_PROXY=127.0.0.1:3128",
				"no_proxy=127.0.0.1:3128",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setSTREnv(t, strHostEnv)
			want := slices.Concat(workScratchEnv, tt.wantExtra)

			got := isolatedDirectToolEnv(testWorkDir, tt.pythonPath, tt.proxyURL, tt.passthrough)

			if diff := cmp.Diff(want, got, cmpopts.SortSlices(func(a, b string) bool { return a < b })); diff != "" {
				t.Errorf("isolatedDirectToolEnv(%q, %q, %q, %q) mismatch (-want +got):\n%s", testWorkDir, tt.pythonPath, tt.proxyURL, tt.passthrough, diff)
			}
		})
	}
}

func TestBuildBwrapCommand_SetsOnlyFixedEnv(t *testing.T) {
	pythonToolDir := t.TempDir()
	if err := os.MkdirAll(pythonToolDir+"/python", 0o755); err != nil {
		t.Fatalf("os.MkdirAll(%s/python): %v", pythonToolDir, err)
	}
	if err := os.WriteFile(pythonToolDir+"/python/dep.py", nil, 0o644); err != nil {
		t.Fatalf("os.WriteFile(%s/python/dep.py): %v", pythonToolDir, err)
	}
	tests := []struct {
		name      string
		toolDir   string
		wantExtra []string
	}{
		{
			name: "tool without python layer gets no PYTHONPATH",
		},
		{
			name:      "tool with python layer gets PYTHONPATH",
			toolDir:   pythonToolDir,
			wantExtra: []string{"PYTHONPATH=" + pythonToolDir + "/python:" + pythonToolDir},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setSTREnv(t, strHostEnv)
			runner := &SandboxRunner{cfg: SandboxConfig{Mode: "bwrap"}, logger: slog.Default()}
			runner.cfg.setDefaults()
			want := slices.Concat([]string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/work/home"}, workScratchEnv, tt.wantExtra)

			cmd, err := runner.buildBwrapCommand(t.Context(), &ManifestEntry{ToolName: "t", ToolDir: tt.toolDir}, []string{"/tmp/args.json"}, testWorkDir, nil, "", slog.Default())
			if err != nil {
				t.Fatalf("buildBwrapCommand(%q): %v", tt.toolDir, err)
			}

			var got []string
			for k, v := range bwrapEnv(cmd.Args) {
				got = append(got, k+"="+v)
			}
			if diff := cmp.Diff(want, got, cmpopts.SortSlices(func(a, b string) bool { return a < b })); diff != "" {
				t.Errorf("buildBwrapCommand(%q) --setenv mismatch (-want +got):\n%s", tt.toolDir, diff)
			}
			clearenv, firstSetenv := slices.Index(cmd.Args, "--clearenv"), slices.Index(cmd.Args, "--setenv")
			if clearenv < 0 || firstSetenv < 0 || clearenv > firstSetenv {
				t.Errorf("buildBwrapCommand(%q) args = %q, want --clearenv before the first --setenv", tt.toolDir, cmd.Args)
			}
		})
	}
}
