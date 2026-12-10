// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

func envNames(env []string) []string {
	names := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		names = append(names, name)
	}
	return names
}

func TestToolChildEnv_KeepsOnlyAllowedNamesAndNoWorkloadIdentity(t *testing.T) {
	parent := []string{
		"PATH=/usr/bin",
		"HOME=/home/sam",
		"LC_ALL=C.UTF-8",
		"XDG_CACHE_HOME=/home/sam/.cache",
		"SystemRoot=C:\\Windows",
		"LLM_SERVICE_API_KEY=k",
		"ANTHROPIC_API_KEY=k",
		"SOLACE_BROKER_PASSWORD=p",
		"OIDC_CLIENT_SECRET=s",
		"SESSION_SECRET_KEY=s",
		"AWS_ACCESS_KEY_ID=k",
		"AWS_SECRET_ACCESS_KEY=k",
		"AWS_SESSION_TOKEN=k",
		"GITHUB_TOKEN=k",
		"GOPROXY=https://proxy.golang.org",
		"AWS_PROFILE=dev",
		"AWS_WEB_IDENTITY_TOKEN_FILE=/var/run/secrets/eks/token",
		"AWS_ROLE_ARN=arn:aws:iam::123456789012:role/str",
		"AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE=/var/run/secrets/pods.eks.amazonaws.com/serviceaccount/eks-pod-identity-token",
		"not-a-pair",
	}

	got := envNames(toolChildEnv(parent, nil))

	want := []string{"PATH", "HOME", "LC_ALL", "XDG_CACHE_HOME", "SystemRoot", "GOPROXY", "AWS_PROFILE"}
	if !slices.Equal(got, want) {
		t.Fatalf("toolChildEnv kept %v, want %v", got, want)
	}
}

func TestToolChildEnv_PassthroughAddsNamedVariables(t *testing.T) {
	parent := []string{"PATH=/usr/bin", "PIP_INDEX_URL=https://pypi.example", "UV_CACHE_DIR=/cache", "LLM_SERVICE_API_KEY=k"}

	got := envNames(toolChildEnv(parent, []string{" pip_index_url ", "UV_CACHE_DIR", ""}))

	want := []string{"PATH", "PIP_INDEX_URL", "UV_CACHE_DIR"}
	if !slices.Equal(got, want) {
		t.Fatalf("toolChildEnv with passthrough kept %v, want %v", got, want)
	}
}

func TestBuildDirectCommand_ToolDoesNotInheritSTRSecrets(t *testing.T) {
	t.Setenv("LLM_SERVICE_API_KEY", "secret")
	t.Setenv("SOLACE_BROKER_PASSWORD", "secret")
	t.Setenv("PIP_INDEX_URL", "https://pypi.example/simple")
	t.Setenv("SAM_CHROMIUM_PATH", "/opt/chromium/chrome")
	t.Setenv("PATH", "/usr/bin:/bin")

	for _, mode := range []string{"direct", "prlimit-only"} {
		t.Run(mode, func(t *testing.T) {
			runner := &SandboxRunner{
				cfg:    SandboxConfig{Mode: mode, PrlimitBin: "/usr/bin/prlimit", ToolEnvPassthrough: []string{"PIP_INDEX_URL"}},
				logger: slog.Default(),
			}
			runner.cfg.setDefaults()
			entry := &ManifestEntry{ToolName: "test_tool", Executable: "/usr/local/bin/test_tool"}

			cmd, err := runner.buildCommand(t.Context(), entry, []string{"/tmp/args.json"}, "/tmp/work", nil, "", slog.Default())
			if err != nil {
				t.Fatalf("buildCommand: %v", err)
			}

			names := envNames(cmd.Env)
			for _, secret := range []string{"LLM_SERVICE_API_KEY", "SOLACE_BROKER_PASSWORD"} {
				if slices.Contains(names, secret) {
					t.Errorf("buildCommand(%s) env carries the STR's %s: %v", mode, secret, names)
				}
			}
			for _, kv := range []string{"PATH=/usr/bin:/bin", "PIP_INDEX_URL=https://pypi.example/simple", "SAM_CHROMIUM_PATH=/opt/chromium/chrome", "SAM_RUNNER_ARGS_EPHEMERAL=1"} {
				if !slices.Contains(cmd.Env, kv) {
					t.Errorf("buildCommand(%s) env = %v, want it to hold %s", mode, cmd.Env, kv)
				}
			}
		})
	}
}

func TestBuildDirectCommand_EgressProxyReplacesTheSTRsProxyVariables(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://host-proxy:3128")
	t.Setenv("ALL_PROXY", "socks5://host-proxy:1080")
	const egressProxy = "http://127.0.0.1:9000"

	for _, mode := range []string{"direct", "prlimit-only"} {
		t.Run(mode, func(t *testing.T) {
			runner := &SandboxRunner{
				cfg:    SandboxConfig{Mode: mode, PrlimitBin: "/usr/bin/prlimit", ToolEnvPassthrough: []string{"ALL_PROXY"}},
				logger: slog.Default(),
			}
			runner.cfg.setDefaults()
			entry := &ManifestEntry{ToolName: "test_tool", Executable: "/usr/local/bin/test_tool"}

			cmd, err := runner.buildCommand(t.Context(), entry, []string{"/tmp/args.json"}, "/tmp/work", nil, egressProxy, slog.Default())
			if err != nil {
				t.Fatalf("buildCommand: %v", err)
			}

			proxyNames := []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "NO_PROXY", "no_proxy", "ALL_PROXY", "all_proxy"}
			var proxyVars []string
			for _, kv := range cmd.Env {
				name, _, _ := strings.Cut(kv, "=")
				if slices.Contains(proxyNames, name) {
					proxyVars = append(proxyVars, kv)
				}
			}
			want := []string{
				"HTTP_PROXY=" + egressProxy,
				"HTTPS_PROXY=" + egressProxy,
				"http_proxy=" + egressProxy,
				"https_proxy=" + egressProxy,
				"NO_PROXY=127.0.0.1:9000",
				"no_proxy=127.0.0.1:9000",
			}
			if !slices.Equal(proxyVars, want) {
				t.Errorf("buildCommand(%s, proxy %s) proxy env = %v, want %v", mode, egressProxy, proxyVars, want)
			}
		})
	}
}

func TestExecute_DirectMode_ToolSeesOnlyAllowlistedEnvironment(t *testing.T) {
	skipOnWindows(t)
	t.Setenv("LLM_SERVICE_API_KEY", "llm-key-must-not-reach-the-tool")
	t.Setenv("PIP_INDEX_URL", "https://pypi.example/simple")
	script := writeScript(t, t.TempDir(), "env.sh",
		`printf '{"result":{"llm":"%s","pip":"%s","ephemeral":"%s"}}' "$LLM_SERVICE_API_KEY" "$PIP_INDEX_URL" "$SAM_RUNNER_ARGS_EPHEMERAL" > result.json`)
	runner := NewSandboxRunner(SandboxConfig{
		Mode:                    "direct",
		WorkBaseDir:             t.TempDir(),
		DefaultTimeoutSeconds:   10,
		MaxConcurrentExecutions: 2,
		ToolEnvPassthrough:      []string{"PIP_INDEX_URL"},
	}, slog.Default())
	t.Cleanup(runner.releaseInstanceDir)

	res, invokeErr := runner.Execute(t.Context(), minimalParams(), minimalEntry(script), nil, func(string) {})
	if invokeErr != nil {
		t.Fatalf("Execute: %s %s", invokeErr.Code, invokeErr.Message)
	}

	want := map[string]any{"llm": "", "pip": "https://pypi.example/simple", "ephemeral": "1"}
	if diff := cmp.Diff(want, res.ToolResult); diff != "" {
		t.Errorf("Execute(direct) tool env mismatch (-want +got):\n%s", diff)
	}
}

func withSecretMountRoots(t *testing.T, roots []string) {
	t.Helper()
	saved := secretMountRoots
	secretMountRoots = roots
	t.Cleanup(func() { secretMountRoots = saved })
}

func resolvedTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("filepath.EvalSymlinks(temp dir): %v", err)
	}
	return dir
}

func TestBuildBwrapCommand_MasksMountedSecrets(t *testing.T) {
	root := resolvedTempDir(t)
	clearWorkloadIdentityTokenFiles(t)
	runner := invariantTestRunner(t, true)
	withSecretMountRoots(t, []string{root, filepath.Join(root, "missing")})

	entry := &ManifestEntry{ToolName: "test-tool", SandboxProfile: "standard"}
	cmd, err := runner.buildBwrapCommand(t.Context(), entry, []string{"/tmp/args.json"}, "/tmp/work", nil, "", slog.Default())
	if err != nil {
		t.Fatalf("buildBwrapCommand: %v", err)
	}
	args := cmd.Args

	mask := findFlagTriple(args, "--tmpfs", root, "--remount-ro")
	if mask < 0 || mask+3 >= len(args) || args[mask+3] != root {
		t.Fatalf("buildBwrapCommand args = %v, want --tmpfs %s --remount-ro %s", args, root, root)
	}
	if slices.Contains(args, filepath.Join(root, "missing")) {
		t.Errorf("buildBwrapCommand args = %v, want no mask for a secret root that does not exist", args)
	}
	if rootBind := slices.Index(args, "/"); rootBind < 0 || rootBind > mask {
		t.Errorf("buildBwrapCommand args = %v, want the secrets mask after the root bind", args)
	}
	if !slices.Contains(args, "SAM_RUNNER_ARGS_EPHEMERAL") {
		t.Errorf("buildBwrapCommand args = %v, want --setenv SAM_RUNNER_ARGS_EPHEMERAL", args)
	}
}

func TestBuildBwrapCommand_RefusesMountUnderMaskedSecretRoot(t *testing.T) {
	root := resolvedTempDir(t)
	alias := filepath.Join(resolvedTempDir(t), "secrets")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatalf("os.Symlink(%s, %s): %v", root, alias, err)
	}
	source := resolvedTempDir(t)
	if err := os.Mkdir(filepath.Join(root, "placed"), 0o755); err != nil {
		t.Fatalf("os.Mkdir: %v", err)
	}
	clearWorkloadIdentityTokenFiles(t)
	runner := invariantTestRunner(t, true)
	withSecretMountRoots(t, []string{alias})

	for name, mountPath := range map[string]string{
		"configured root name": filepath.Join(alias, "placed"),
		"resolved root":        filepath.Join(root, "placed"),
	} {
		t.Run(name, func(t *testing.T) {
			entry := &ManifestEntry{ToolName: "test-tool", SandboxProfile: "standard", ExtraMounts: []ExtraMount{{HostPath: source, MountPath: mountPath, ReadOnly: true}}}

			_, err := runner.buildBwrapCommand(t.Context(), entry, []string{"/tmp/args.json"}, "/tmp/work", nil, "", slog.Default())

			if !errors.Is(err, errBindUnderSecretRoot) {
				t.Errorf("buildBwrapCommand(mount at %s) error = %v, want %v", mountPath, err, errBindUnderSecretRoot)
			}
		})
	}
}

func TestBuildBwrapCommand_TokenUnderSecretRootIsHiddenByTheRootMask(t *testing.T) {
	root := resolvedTempDir(t)
	tokenDir := filepath.Join(root, "azure-identity-token")
	if err := os.Mkdir(tokenDir, 0o755); err != nil {
		t.Fatalf("os.Mkdir(%s): %v", tokenDir, err)
	}
	clearWorkloadIdentityTokenFiles(t)
	t.Setenv(llm.AzureFederatedTokenFileEnv, filepath.Join(tokenDir, "azure-identity-token"))
	runner := invariantTestRunner(t, true)
	withSecretMountRoots(t, []string{root})

	entry := &ManifestEntry{ToolName: "test-tool", SandboxProfile: "standard"}
	cmd, err := runner.buildBwrapCommand(t.Context(), entry, []string{"/tmp/args.json"}, "/tmp/work", nil, "", slog.Default())
	if err != nil {
		t.Fatalf("buildBwrapCommand: %v", err)
	}

	var remounted []string
	for i, a := range cmd.Args {
		if a == "--remount-ro" && i+1 < len(cmd.Args) {
			remounted = append(remounted, cmd.Args[i+1])
		}
	}
	if want := []string{root}; !slices.Equal(remounted, want) {
		t.Errorf("buildBwrapCommand(token under %s) remounted %v, want %v", root, remounted, want)
	}
}
