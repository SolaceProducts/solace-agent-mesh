// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package embedded

import (
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/httputil"
	"github.com/SolaceProducts/solace-agent-mesh/internal/notify"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform"
	"github.com/SolaceProducts/solace-agent-mesh/internal/samapp"
)

func gatewayWith(extra map[string]any) EmbeddedApps {
	cfg := map[string]any{"gateway_id": "gw-1", "namespace": "ns"}
	for k, v := range extra {
		cfg[k] = v
	}
	return EmbeddedApps{Gateway: []samapp.AppEntry{{Name: "gw", AppConfig: cfg}}}
}

func TestEmbedded_EveryHTTPServiceAnswersTheDesktopOrigins(t *testing.T) {
	t.Parallel()
	const operatorOrigin = "https://ui.example.com"
	for name, tc := range map[string]struct {
		gatewayConfig map[string]any
		allowed       map[string]bool
	}{
		"nothing configured": {nil, map[string]bool{
			"wails://wails": true, "http://wails.localhost": true, "https://wails.localhost": true, operatorOrigin: false, "https://evil.example.net": false,
		}},
		"operator list": {map[string]any{"cors_allowed_origins": []any{operatorOrigin}}, map[string]bool{
			"wails://wails": false, operatorOrigin: true, "https://evil.example.net": false,
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			classified := gatewayWith(tc.gatewayConfig)
			inst := newTestInstance(Config{})
			setupMinimalRuntime(t, inst)
			if _, err := inst.registerGatewayExecutor(classified); err != nil {
				t.Fatalf("registerGatewayExecutor() = %v", err)
			}
			_, _, platformConfig := inst.buildPlatformCore(classified, "ns", 0, nil)
			gatewayCfg, err := entrypoint.ParseGatewayConfig(classified.Gateway[0].AppConfig)
			if err != nil {
				t.Fatalf("ParseGatewayConfig() = %v", err)
			}
			notifyCfg, err := notify.ParseNotifyConfig(notifyAppConfig(classified, "ns"))
			if err != nil {
				t.Fatalf("ParseNotifyConfig() = %v", err)
			}
			platformCfg, platformErr := platform.ParsePlatformConfig(platformConfig)
			if platformErr != nil {
				t.Fatalf("ParsePlatformConfig() = %v", platformErr)
			}
			assertOriginsAnswered(t, "platform", platformCfg.CORSAllowedOrigins, tc.allowed)
			assertOriginsAnswered(t, "gateway", gatewayCfg.CORSAllowedOrigins, tc.allowed)
			assertOriginsAnswered(t, "notify", notifyCfg.CORSAllowedOrigins, tc.allowed)
		})
	}
}

func assertOriginsAnswered(t *testing.T, service string, configured []string, want map[string]bool) {
	t.Helper()
	answers := httputil.OriginMatcher(configured, nil)
	for origin, wantAnswered := range want {
		if got := answers(origin); got != wantAnswered {
			t.Errorf("%s answers CORS for Origin %q = %v, want %v (configured %v)", service, origin, got, wantAnswered, configured)
		}
	}
}

func TestEmbedded_PlatformAndNotifyFollowTheProxiedGateway(t *testing.T) {
	t.Parallel()
	const uiOrigin = "https://ui.example.com"
	classified := EmbeddedApps{Gateway: []samapp.AppEntry{
		{Name: "webhook", AppConfig: map[string]any{"gateway_id": "gw-hook", "namespace": "ns"}},
		{Name: "webui", AppConfig: map[string]any{"gateway_id": "gw-ui", "namespace": "ns", "fastapi_port": 0, "cors_allowed_origins": []any{uiOrigin}}},
	}}
	inst := newTestInstance(Config{})
	setupMinimalRuntime(t, inst)
	if _, err := inst.registerGatewayExecutor(classified); err != nil {
		t.Fatalf("registerGatewayExecutor() = %v", err)
	}
	_, _, platformConfig := inst.buildPlatformCore(classified, "ns", 0, nil)
	platformCfg, err := platform.ParsePlatformConfig(platformConfig)
	if err != nil {
		t.Fatalf("ParsePlatformConfig() = %v", err)
	}
	notifyCfg, err := notify.ParseNotifyConfig(notifyAppConfig(classified, "ns"))
	if err != nil {
		t.Fatalf("ParseNotifyConfig() = %v", err)
	}
	want := map[string]bool{uiOrigin: true, "wails://wails": false}
	assertOriginsAnswered(t, "platform", platformCfg.CORSAllowedOrigins, want)
	assertOriginsAnswered(t, "notify", notifyCfg.CORSAllowedOrigins, want)
}
