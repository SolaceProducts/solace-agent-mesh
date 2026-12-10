// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"os"
	"runtime"
	"slices"
	"strings"

	samtoolsdk "github.com/SolaceProducts/solace-agent-mesh/pkg/samtoolsdk"
)

var hostToolSettingKeys = []string{
	"TZ",
	"SSL_CERT_FILE", "SSL_CERT_DIR", "REQUESTS_CA_BUNDLE", "CURL_CA_BUNDLE", "NODE_EXTRA_CA_CERTS", "PGSSLROOTCERT",
	"SAM_CHROMIUM_PATH",
	"AWS_CA_BUNDLE", "AWS_EC2_METADATA_DISABLED", "AWS_EC2_METADATA_SERVICE_ENDPOINT", "AWS_USE_FIPS_ENDPOINT", "AWS_MAX_ATTEMPTS", "AWS_RETRY_MODE",
}

var hostProxyKeys = []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "NO_PROXY", "no_proxy", "ALL_PROXY", "all_proxy"}

var desktopToolEnvNames = map[string]bool{
	"PATH":                        true,
	"HOME":                        true,
	"USER":                        true,
	"LOGNAME":                     true,
	"USERNAME":                    true,
	"SHELL":                       true,
	"LANG":                        true,
	"LANGUAGE":                    true,
	"TERM":                        true,
	"HTTP_PROXY":                  true,
	"HTTPS_PROXY":                 true,
	"NO_PROXY":                    true,
	"ALL_PROXY":                   true,
	"SAM_SKILLS_DIR":              true,
	"SAM_BUILTIN_SKILLS_DIR":      true,
	"GOPATH":                      true,
	"GOROOT":                      true,
	"GOMODCACHE":                  true,
	"GOCACHE":                     true,
	"GOFLAGS":                     true,
	"GOPROXY":                     true,
	"GOPRIVATE":                   true,
	"GONOPROXY":                   true,
	"GONOSUMDB":                   true,
	"GOSUMDB":                     true,
	"GOTOOLCHAIN":                 true,
	"NODE_PATH":                   true,
	"NODE_OPTIONS":                true,
	"VIRTUAL_ENV":                 true,
	"PYENV_ROOT":                  true,
	"ASDF_DATA_DIR":               true,
	"JAVA_HOME":                   true,
	"LD_LIBRARY_PATH":             true,
	"KUBECONFIG":                  true,
	"SSH_AUTH_SOCK":               true,
	"AWS_REGION":                  true,
	"AWS_DEFAULT_REGION":          true,
	"AWS_PROFILE":                 true,
	"AWS_CONFIG_FILE":             true,
	"AWS_SHARED_CREDENTIALS_FILE": true,
	"SYSTEMROOT":                  true,
	"SYSTEMDRIVE":                 true,
	"WINDIR":                      true,
	"COMSPEC":                     true,
	"PATHEXT":                     true,
	"USERPROFILE":                 true,
	"APPDATA":                     true,
	"LOCALAPPDATA":                true,
	"PROGRAMDATA":                 true,
	"PROGRAMFILES":                true,
	"PROGRAMFILES(X86)":           true,
	"PROGRAMW6432":                true,
	"COMMONPROGRAMFILES":          true,
	"ALLUSERSPROFILE":             true,
	"PUBLIC":                      true,
	"HOMEDRIVE":                   true,
	"HOMEPATH":                    true,
	"NUMBER_OF_PROCESSORS":        true,
	"PROCESSOR_ARCHITECTURE":      true,
	"OS":                          true,
}

var desktopToolEnvPrefixes = []string{"LC_", "XDG_"}

func upperNameSet(names []string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" {
			set[strings.ToUpper(name)] = true
		}
	}
	return set
}

func keepEnv(parent []string, allowed func(upper string) bool) []string {
	var out []string
	for _, kv := range parent {
		name, _, ok := strings.Cut(kv, "=")
		if !ok || name == "" {
			continue
		}
		if allowed(strings.ToUpper(name)) {
			out = append(out, kv)
		}
	}
	return out
}

func toolChildEnv(parent, passthrough []string) []string {
	extra := upperNameSet(slices.Concat(hostToolSettingKeys, passthrough))
	return keepEnv(parent, func(upper string) bool {
		if desktopToolEnvNames[upper] || extra[upper] {
			return true
		}
		for _, p := range desktopToolEnvPrefixes {
			if strings.HasPrefix(upper, p) {
				return true
			}
		}
		return false
	})
}

func toolEnv(path, home, tmp, pythonPath, proxyURL string) []string {
	env := []string{
		"PATH=" + path,
		"HOME=" + home,
		"TMPDIR=" + tmp,
		"TMP=" + tmp,
		"TEMP=" + tmp,
		"LANG=C.UTF-8",
		"_SAM_SANDBOX_LIGHT=1",
		samtoolsdk.RunnerArgsEphemeralEnv + "=1",
		"PYTHONDONTWRITEBYTECODE=1",
		"PYTHONNOUSERSITE=1",
	}
	if pythonPath != "" {
		env = append(env, "PYTHONPATH="+pythonPath)
	}
	return append(env, proxyEnv(proxyURL)...)
}

func proxyEnv(proxyURL string) []string {
	if proxyURL == "" {
		return nil
	}
	proxyHostPort := strings.TrimPrefix(proxyURL, "http://")
	return []string{
		"HTTP_PROXY=" + proxyURL,
		"HTTPS_PROXY=" + proxyURL,
		"http_proxy=" + proxyURL,
		"https_proxy=" + proxyURL,
		"NO_PROXY=" + proxyHostPort,
		"no_proxy=" + proxyHostPort,
	}
}

func directToolEnv(workDir, pythonPath, proxyURL string, passthrough []string) []string {
	if runtime.GOOS != "linux" {
		return desktopDirectToolEnv(workDir, pythonPath, proxyURL, passthrough)
	}
	return isolatedDirectToolEnv(workDir, pythonPath, proxyURL, passthrough)
}

func isolatedDirectToolEnv(workDir, pythonPath, proxyURL string, passthrough []string) []string {
	keys := slices.Clone(hostToolSettingKeys)
	if proxyURL == "" {
		keys = slices.Concat(keys, hostProxyKeys)
	}
	allowed := upperNameSet(slices.Concat(keys, passthrough))
	env := keepEnv(os.Environ(), func(upper string) bool { return allowed[upper] })
	env = withoutHostProxyWhenRouted(env, proxyURL)
	home, tmp := scratchEnv(workDir)
	return append(env, toolEnv(os.Getenv("PATH"), home, tmp, pythonPath, proxyURL)...)
}

func desktopDirectToolEnv(workDir, pythonPath, proxyURL string, passthrough []string) []string {
	_, tmp := scratchEnv(workDir)
	env := withoutHostProxyWhenRouted(toolChildEnv(os.Environ(), passthrough), proxyURL)
	if pythonPath != "" {
		env = append(env, "PYTHONPATH="+pythonPath)
	}
	env = append(env, "_SAM_SANDBOX_LIGHT=1", samtoolsdk.RunnerArgsEphemeralEnv+"=1", "PYTHONDONTWRITEBYTECODE=1", "PYTHONNOUSERSITE=1",
		"TMPDIR="+tmp, "TMP="+tmp, "TEMP="+tmp)
	return append(env, proxyEnv(proxyURL)...)
}

func withoutHostProxyWhenRouted(env []string, proxyURL string) []string {
	if proxyURL == "" {
		return env
	}
	proxyNames := upperNameSet(hostProxyKeys)
	return keepEnv(env, func(upper string) bool { return !proxyNames[upper] })
}
