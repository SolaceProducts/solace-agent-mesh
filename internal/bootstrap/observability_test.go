// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package bootstrap

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
	"github.com/SolaceProducts/solace-agent-mesh/internal/samapp"
)

func TestCreateMetricsRecorder_NoExporters(t *testing.T) {
	apps := []map[string]any{
		{
			"management_server": map[string]any{
				"observability": map[string]any{
					"enabled":       true,
					"metric_prefix": "sam_test",
				},
			},
		},
	}
	logger := slog.Default()
	rec := createMetricsRecorder(nil, apps, logger, "sam-test")
	if rec == nil {
		t.Fatal("expected non-nil metrics recorder")
	}
}

func TestCreateMetricsRecorder_WithExporter(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	apps := []map[string]any{
		{
			"management_server": map[string]any{
				"observability": map[string]any{
					"enabled":       true,
					"metric_prefix": "sam_test",
				},
				"exporters": []any{
					map[string]any{
						"type":     "otlp",
						"endpoint": "http://localhost:4318",
						"protocol": "http",
						"metrics":  true,
					},
					map[string]any{
						"type":     "otlp",
						"endpoint": "localhost:4317",
						"protocol": "grpc",
						"metrics":  true,
						"insecure": true,
					},
				},
			},
		},
	}
	rec := createMetricsRecorder(nil, apps, logger, "sam-test")
	if rec == nil {
		t.Fatal("expected non-nil metrics recorder")
	}

	out := buf.String()
	if !strings.Contains(out, "registered OTLP metric exporter") {
		t.Errorf("expected exporter registration log, got: %s", out)
	}
	count := strings.Count(out, "registered OTLP metric exporter")
	if count != 2 {
		t.Errorf("expected 2 OTLP exporter registrations, got %d. log: %s", count, out)
	}
}

func TestCreateMetricsRecorder_InvalidExporterIsSkipped(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	apps := []map[string]any{
		{
			"management_server": map[string]any{
				"observability": map[string]any{
					"enabled": true,
				},
				"exporters": []any{
					map[string]any{
						"type":     "otlp",
						"endpoint": "http://localhost:4318",
						"protocol": "http",
						"metrics":  true,
					},
					map[string]any{
						"type": "otlp",
					},
				},
			},
		},
	}
	rec := createMetricsRecorder(nil, apps, logger, "sam-test")
	if rec == nil {
		t.Fatal("expected non-nil metrics recorder")
	}
	out := buf.String()
	if !strings.Contains(out, "invalid exporter config") {
		t.Errorf("expected invalid-exporter error, got: %s", out)
	}
	if !strings.Contains(out, "registered OTLP metric exporter") {
		t.Errorf("expected the valid exporter to register, got: %s", out)
	}
}

func TestCreateMetricsRecorder_LogsOnlyExporterDoesNotRegister(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	apps := []map[string]any{
		{
			"management_server": map[string]any{
				"observability": map[string]any{
					"enabled": true,
				},
				"exporters": []any{
					map[string]any{
						"type":     "otlp",
						"endpoint": "http://localhost:4318",
						"protocol": "http",
						"logs":     true,
					},
				},
			},
		},
	}
	rec := createMetricsRecorder(nil, apps, logger, "sam-test")
	if rec == nil {
		t.Fatal("expected non-nil metrics recorder")
	}
	if strings.Contains(buf.String(), "registered OTLP metric exporter") {
		t.Errorf("logs-only exporter must not register as a metric exporter; got: %s", buf.String())
	}
}

func TestBuildOTLPLogProvider_NoLogsReturnsNil(t *testing.T) {
	apps := []map[string]any{
		{
			"management_server": map[string]any{
				"exporters": []any{
					map[string]any{
						"type":     "otlp",
						"endpoint": "http://localhost:4318",
						"protocol": "http",
						"metrics":  true,
					},
				},
			},
		},
	}
	logger := slog.Default()
	lp, err := BuildOTLPLogProvider(context.Background(), apps, nil, logger)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if lp != nil {
		t.Error("expected nil LogProvider when no exporter has logs:true")
	}
}

func TestBuildOTLPLogProvider_AggregatesAcrossApps(t *testing.T) {
	apps := []map[string]any{
		{
			"management_server": map[string]any{
				"exporters": []any{
					map[string]any{
						"type":      "otlp",
						"endpoint":  "http://localhost:4318",
						"protocol":  "http",
						"logs":      true,
						"log_level": "WARNING",
					},
				},
			},
		},
		{
			"management_server": map[string]any{
				"exporters": []any{
					map[string]any{
						"type":      "otlp",
						"endpoint":  "http://localhost:4318",
						"protocol":  "http",
						"logs":      true,
						"log_level": "ERROR",
					},
				},
			},
		},
	}
	logger := slog.Default()
	lp, err := BuildOTLPLogProvider(context.Background(), apps, nil, logger)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if lp == nil {
		t.Fatal("expected non-nil LogProvider")
	}
	defer func() { _ = lp.Stop(context.Background()) }()

	if got := lp.ExporterCount(); got != 2 {
		t.Errorf("ExporterCount: got %d, want 2", got)
	}
}

func TestAttachOTLPLogExporters_NoExportersReturnsBaseLogger(t *testing.T) {
	apps := []samapp.AppEntry{
		{Name: "test", AppConfig: map[string]any{}},
	}
	base := slog.Default()
	merged, lp, err := AttachOTLPLogExporters(context.Background(), apps, nil, base)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if lp != nil {
		t.Error("expected nil LogProvider")
	}
	if merged != base {
		t.Error("expected base logger to be returned unchanged")
	}
}

func TestAttachOTLPLogExporters_WiresHandlers(t *testing.T) {
	apps := []samapp.AppEntry{
		{
			Name: "test",
			AppConfig: map[string]any{
				"management_server": map[string]any{
					"exporters": []any{
						map[string]any{
							"type":     "otlp",
							"endpoint": "http://localhost:4318",
							"protocol": "http",
							"logs":     true,
						},
					},
				},
			},
		},
	}
	base := slog.Default()
	merged, lp, err := AttachOTLPLogExporters(context.Background(), apps, nil, base)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if lp == nil {
		t.Fatal("expected non-nil LogProvider")
	}
	defer func() { _ = lp.Stop(context.Background()) }()
	if merged == base {
		t.Error("expected merged logger to differ from base")
	}
}

func TestBuildOTLPLogProvider_WorksWhenObservabilityDisabled(t *testing.T) {
	apps := []map[string]any{
		{
			"management_server": map[string]any{
				"observability": map[string]any{
					"enabled": false,
				},
				"exporters": []any{
					map[string]any{
						"type":     "otlp",
						"endpoint": "http://localhost:4318",
						"protocol": "http",
						"logs":     true,
					},
				},
			},
		},
	}
	logger := slog.Default()
	lp, err := BuildOTLPLogProvider(context.Background(), apps, nil, logger)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if lp == nil {
		t.Fatal("expected log exporters to be built even when observability.enabled=false")
	}
	_ = lp.Stop(context.Background())
}

func TestCreateMetricsRecorder_PrefersTopLevelOverPerApp(t *testing.T) {
	rootCfg := map[string]any{
		"management_server": map[string]any{
			"observability": map[string]any{
				"enabled":       true,
				"metric_prefix": "from_root",
			},
		},
	}
	appCfgs := []map[string]any{
		{
			"management_server": map[string]any{
				"observability": map[string]any{
					"enabled":       true,
					"metric_prefix": "from_app",
				},
			},
		},
	}
	logger := slog.Default()
	rec := createMetricsRecorder(rootCfg, appCfgs, logger, "sam-test")
	if rec == nil {
		t.Fatal("expected non-nil recorder when root config has observability")
	}
}

func TestCreateMetricsRecorder_FallsBackToPerAppDeprecated(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	appCfgs := []map[string]any{
		{
			"management_server": map[string]any{
				"observability": map[string]any{
					"enabled": true,
				},
			},
		},
	}
	rec := createMetricsRecorder(nil, appCfgs, logger, "sam-test")
	if rec == nil {
		t.Fatal("expected non-nil recorder via per-app fallback")
	}
	if !strings.Contains(buf.String(), "deprecated") {
		t.Errorf("expected deprecation warning, got: %s", buf.String())
	}
}

func TestCreateMetricsRecorder_YAMLExcludeLabelsStarDisablesMetric(t *testing.T) {
	rootCfg := map[string]any{
		"management_server": map[string]any{
			"observability": map[string]any{
				"enabled":       true,
				"metric_prefix": "yaml_test",
				"distribution_metrics": map[string]any{
					"operation.duration": map[string]any{
						"exclude_labels": []any{"*"},
					},
				},
			},
		},
	}
	logger := slog.Default()
	rec := createMetricsRecorder(rootCfg, nil, logger, "sam-test")
	if rec == nil {
		t.Fatal("expected non-nil recorder")
	}

	reg, ok := rec.(*observability.Registry)
	if !ok {
		t.Fatalf("recorder is not *observability.Registry: %T", rec)
	}
	reg.Histogram("operation.duration", 100*time.Millisecond, "type", "agent")

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	w := httptest.NewRecorder()
	reg.Handler().ServeHTTP(w, req)
	body, _ := io.ReadAll(w.Result().Body)

	if strings.Contains(string(body), "yaml_test_operation_duration") {
		t.Errorf("disabled metric appeared in scrape output:\n%s", body)
	}
}

func TestCreateMetricsRecorder_YAMLNamedLabelExclusion(t *testing.T) {
	rootCfg := map[string]any{
		"management_server": map[string]any{
			"observability": map[string]any{
				"enabled":       true,
				"metric_prefix": "yaml_test",
				"distribution_metrics": map[string]any{
					"operation.duration": map[string]any{
						"buckets":        []any{0.1, 1.0, 10.0},
						"exclude_labels": []any{"tokens"},
					},
				},
			},
		},
	}
	logger := slog.Default()
	rec := createMetricsRecorder(rootCfg, nil, logger, "sam-test")
	if rec == nil {
		t.Fatal("expected non-nil recorder")
	}
	reg := rec.(*observability.Registry)
	reg.Histogram("operation.duration", 50*time.Millisecond,
		"type", "agent",
		"tokens", "1234",
	)

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	w := httptest.NewRecorder()
	reg.Handler().ServeHTTP(w, req)
	body, _ := io.ReadAll(w.Result().Body)
	s := string(body)

	if !strings.Contains(s, `type="agent"`) {
		t.Errorf("type label missing in scrape:\n%s", s)
	}
	if strings.Contains(s, "tokens=") {
		t.Errorf("tokens label should be excluded but appeared in scrape:\n%s", s)
	}
	if !strings.Contains(s, `le="1"`) {
		t.Errorf("expected custom bucket le=1 from YAML, got:\n%s", s)
	}
}

func TestCreateMetricsRecorder_YAMLValueMetricExclusionDisablesCounter(t *testing.T) {
	rootCfg := map[string]any{
		"management_server": map[string]any{
			"observability": map[string]any{
				"enabled":       true,
				"metric_prefix": "yaml_test",
				"value_metrics": map[string]any{
					"gen_ai.tokens.used": map[string]any{
						"exclude_labels": []any{"*"},
					},
				},
			},
		},
	}
	logger := slog.Default()
	rec := createMetricsRecorder(rootCfg, nil, logger, "sam-test")
	if rec == nil {
		t.Fatal("expected non-nil recorder")
	}
	reg := rec.(*observability.Registry)
	reg.Counter("gen_ai.tokens.used", 42, "gen_ai.token.type", "input")

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	w := httptest.NewRecorder()
	reg.Handler().ServeHTTP(w, req)
	body, _ := io.ReadAll(w.Result().Body)

	if strings.Contains(string(body), "yaml_test_gen_ai_tokens_used") {
		t.Errorf("disabled counter appeared in scrape:\n%s", body)
	}
}

type fakeRegistrar struct {
	names []string
	comps []runtime.Component
}

func (f *fakeRegistrar) Register(name string, c runtime.Component) {
	f.names = append(f.names, name)
	f.comps = append(f.comps, c)
}

func tracesExporterCfg(endpoint string, extra map[string]any) map[string]any {
	e := map[string]any{"type": "otlp", "endpoint": endpoint, "protocol": "http", "traces": true}
	for k, v := range extra {
		e[k] = v
	}
	return map[string]any{"management_server": map[string]any{"exporters": []any{e}}}
}

func TestTraceExporterConfigs_KeepsOnlyTraceExporters(t *testing.T) {
	logsOnly := map[string]any{"management_server": map[string]any{"exporters": []any{map[string]any{
		"type": "otlp", "endpoint": "http://localhost:4318", "protocol": "http", "logs": true,
	}}}}
	for name, tc := range map[string]struct {
		root map[string]any
		apps []map[string]any
		want int
	}{
		"logs only":  {root: logsOnly, want: 0},
		"root":       {root: tracesExporterCfg("http://localhost:4318", nil), want: 1},
		"app":        {apps: []map[string]any{tracesExporterCfg("http://localhost:4318", nil)}, want: 1},
		"nil app":    {root: tracesExporterCfg("http://localhost:4318", nil), apps: []map[string]any{nil}, want: 1},
		"root + app": {root: tracesExporterCfg("http://a:4318", nil), apps: []map[string]any{tracesExporterCfg("http://b:4318", nil)}, want: 2},
	} {
		t.Run(name, func(t *testing.T) {
			if got := traceExporterConfigs(tc.root, tc.apps, slog.New(slog.DiscardHandler)); len(got) != tc.want {
				t.Fatalf("got %d trace exporters, want %d", len(got), tc.want)
			}
		})
	}
}

func TestInstallOTLPTraces_RegistersComponent(t *testing.T) {
	t.Setenv("SAM_FEATURE_OTEL_TRACING", "true")
	root := tracesExporterCfg("http://localhost:4318", nil)
	register, err := InstallOTLPTraces(context.Background(), root, nil, "sam-test", slog.Default())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	reg := &fakeRegistrar{}
	register(reg)
	if len(reg.names) != 1 || reg.names[0] != "otlp_traces" {
		t.Fatalf("registered %v, want [otlp_traces]", reg.names)
	}
	_ = reg.comps[0].Stop(context.Background())
}

func TestInstallOTLPTraces_GRPCUnreadableCertificateIsError(t *testing.T) {
	t.Setenv("SAM_FEATURE_OTEL_TRACING", "true")
	root := tracesExporterCfg("localhost:4317", map[string]any{"protocol": "grpc", "certificate_file": "/no/such/cert.pem"})
	if _, err := InstallOTLPTraces(context.Background(), root, nil, "sam-test", slog.Default()); err == nil {
		t.Fatal("expected an error for an unreadable certificate_file")
	}
}

func TestInstallOTLPTraces_InvalidTracesEntryFailsStartupInsteadOfFallingBackToAnotherExporter(t *testing.T) {
	t.Setenv("SAM_FEATURE_OTEL_TRACING", "true")
	const leakedSalt = "short-secret"
	cases := []struct {
		name        string
		bad         map[string]any
		badIsSecond bool
		wantKey     string
	}{
		{"hashed with an unset salt", map[string]any{"user_id_mode": "hashed", "user_id_salt": ""}, false, "user_id_salt"},
		{"hashed with a short salt", map[string]any{"user_id_mode": "hashed", "user_id_salt": leakedSalt}, false, "user_id_salt"},
		{"hashed with a short salt on the second traces entry", map[string]any{"user_id_mode": "hashed", "user_id_salt": leakedSalt}, true, "user_id_salt"},
		{"unknown mode", map[string]any{"user_id_mode": "encrypted"}, false, "user_id_mode"},
		{"sample_ratio above one", map[string]any{"sample_ratio": 2}, false, "sample_ratio"},
		{"sample_ratio above one on the second traces entry", map[string]any{"sample_ratio": 2}, true, "sample_ratio"},
		{"unsupported compression", map[string]any{"compression": "zstd"}, false, "compression"},
		{"zero timeout", map[string]any{"timeout": 0}, false, "timeout"},
		{"traces as a quoted string with a valid hashed salt", map[string]any{"traces": "true", "user_id_mode": "hashed", "user_id_salt": "0123456789abcdef"}, false, "traces"},
		{"unsupported protocol before traces is parsed", map[string]any{"protocol": "ws"}, false, "protocol"},
		{"unsupported type before traces is parsed", map[string]any{"type": "jaeger"}, false, "type"},
		{"metrics and logs alongside traces", map[string]any{"metrics": true, "logs": true, "compression": "zstd"}, false, "compression"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := map[string]any{"type": "otlp", "endpoint": "http://a.invalid:4318", "protocol": "http", "traces": true}
			b := map[string]any{"type": "otlp", "endpoint": "http://b.invalid:4318", "protocol": "http", "traces": true, "capture_content": true}
			target := a
			if tc.badIsSecond {
				target = b
			}
			for k, v := range tc.bad {
				target[k] = v
			}
			root := map[string]any{"management_server": map[string]any{"exporters": []any{a, b}}}

			_, err := InstallOTLPTraces(t.Context(), root, nil, "sam-test", slog.New(slog.DiscardHandler))

			if err == nil {
				t.Fatal("expected startup to fail on an invalid traces exporter entry")
			}
			if !strings.Contains(err.Error(), tc.wantKey) {
				t.Errorf("error %q must name %q", err, tc.wantKey)
			}
			if strings.Contains(err.Error(), leakedSalt) {
				t.Errorf("error %q leaks the salt", err)
			}
		})
	}
}

func TestInvalidTraceOnlySettingDoesNotStopMetricsOrLogsExport(t *testing.T) {
	t.Parallel()
	entry := map[string]any{
		"type": "otlp", "endpoint": "http://localhost:4318", "protocol": "http",
		"metrics": true, "logs": true, "traces": false, "sample_ratio": 2,
	}
	root := map[string]any{"management_server": map[string]any{
		"observability": map[string]any{"enabled": true},
		"exporters":     []any{entry},
	}}

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	reg, ok := createMetricsRecorder(root, nil, logger, "sam-test").(*observability.Registry)
	if !ok || reg == nil {
		t.Fatal("createMetricsRecorder did not return a registry, want one")
	}
	t.Cleanup(func() { _ = reg.Shutdown(context.Background()) })
	if got := strings.Count(buf.String(), "registered OTLP metric exporter"); got != 1 {
		t.Errorf("registered OTLP metric exporter logged %d times, want 1: %s", got, buf.String())
	}

	provider, err := BuildOTLPLogProvider(t.Context(), []map[string]any{root}, nil, slog.New(slog.DiscardHandler))
	if err != nil || provider == nil {
		t.Fatalf("BuildOTLPLogProvider = (%v, %v), want a provider and no error", provider, err)
	}
	_ = provider.Stop(t.Context())
}

func TestInstallOTLPTraces_FlagOffWarnsAndRegistersNothing(t *testing.T) {
	t.Setenv("SAM_FEATURE_OTEL_TRACING", "false")
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	root := tracesExporterCfg("http://localhost:4318", nil)

	register, err := InstallOTLPTraces(context.Background(), root, nil, "sam-test", logger)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	reg := &fakeRegistrar{}
	register(reg)
	if len(reg.names) != 0 {
		t.Errorf("registered %v, want nothing while the flag is off", reg.names)
	}
	if !strings.Contains(logs.String(), "otel_tracing feature flag is off") ||
		!strings.Contains(logs.String(), "SAM_FEATURE_OTEL_TRACING=true") {
		t.Errorf("missing flag-off warning naming the env var, logs: %s", logs.String())
	}
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, "otel_tracing feature flag is off") && !strings.Contains(line, "level=WARN") {
			t.Errorf("flag-off message must be logged at WARN, got: %s", line)
		}
	}
}

func TestInstallOTLPTraces_FlagOffWithoutTracesIsSilent(t *testing.T) {
	t.Setenv("SAM_FEATURE_OTEL_TRACING", "false")
	metricsOnly := map[string]any{"management_server": map[string]any{"exporters": []any{map[string]any{
		"type": "otlp", "endpoint": "http://localhost:4318", "protocol": "http", "metrics": true,
	}}}}
	for name, root := range map[string]map[string]any{"no exporters": {}, "metrics-only exporter": metricsOnly} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))

			register, err := InstallOTLPTraces(context.Background(), root, nil, "sam-test", logger)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			reg := &fakeRegistrar{}
			register(reg)
			if len(reg.names) != 0 {
				t.Errorf("registered %v, want nothing", reg.names)
			}
			if logs.Len() != 0 {
				t.Errorf("trace path logged with no traces exporter configured: %s", logs.String())
			}
		})
	}
}

func TestInstallOTLPTraces_DoesNotLogExporterDiagnostics(t *testing.T) {
	t.Setenv("SAM_FEATURE_OTEL_TRACING", "true")
	noSignals := map[string]any{"management_server": map[string]any{"exporters": []any{map[string]any{
		"type": "otlp", "endpoint": "http://localhost:4318", "protocol": "http", "metrics": false, "logs": false,
	}}}}
	unknownKey := tracesExporterCfg("http://localhost:4318", map[string]any{"not_a_real_key": true})

	for name, root := range map[string]map[string]any{"exporter with no signals": noSignals, "exporter with unknown key": unknownKey} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))

			register, err := InstallOTLPTraces(context.Background(), root, nil, "sam-test", logger)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			reg := &fakeRegistrar{}
			register(reg)
			for _, c := range reg.comps {
				t.Cleanup(func() { _ = c.Stop(context.Background()) })
			}
			for _, banned := range []string{"will be a no-op", "unknown exporter config fields", "invalid exporter config"} {
				if strings.Contains(logs.String(), banned) {
					t.Errorf("trace path repeated the validation diagnostic %q: %s", banned, logs.String())
				}
			}
		})
	}
}

func TestInstallOTLPTraces_InvalidRootTraceExporterFailsStartupAndIsLoggedOnce(t *testing.T) {
	t.Setenv("SAM_FEATURE_OTEL_TRACING", "true")
	invalid := tracesExporterCfg("http://localhost:4318", map[string]any{"content_max_bytes": 0})
	withObservability := tracesExporterCfg("http://localhost:4318", map[string]any{"content_max_bytes": 0})
	withObservability["management_server"].(map[string]any)["observability"] = map[string]any{"enabled": true}

	for name, tc := range map[string]struct {
		root map[string]any
		want int
	}{
		"observability off: the trace path reports it": {root: invalid, want: 1},
		"observability on: the metrics path owns it":   {root: withObservability, want: 0},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))

			register, err := InstallOTLPTraces(t.Context(), tc.root, nil, "sam-test", logger)
			if err == nil || !strings.Contains(err.Error(), "content_max_bytes") {
				t.Fatalf("InstallOTLPTraces with content_max_bytes 0 error = %v, want one naming content_max_bytes", err)
			}
			if register != nil {
				t.Error("InstallOTLPTraces returned a register func for an invalid exporter, want nil")
			}
			got := strings.Count(logs.String(), "invalid exporter config")
			if got != tc.want {
				t.Fatalf("logged %d invalid exporter config errors, want %d: %s", got, tc.want, logs.String())
			}
			if tc.want > 0 && !strings.Contains(logs.String(), "level=ERROR") {
				t.Errorf("invalid exporter config must be logged at ERROR: %s", logs.String())
			}
		})
	}
}

func TestInstallOTLPTraces_FlagOffSkipsInvalidTraceConfig(t *testing.T) {
	t.Setenv("SAM_FEATURE_OTEL_TRACING", "false")
	root := tracesExporterCfg("localhost:4317", map[string]any{"protocol": "grpc", "sample_ratio": 2})
	if _, err := InstallOTLPTraces(context.Background(), root, nil, "sam-test", slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatalf("flag off must not fail startup on trace exporter settings, got: %v", err)
	}
}

func TestTLSMisconfigurationWarning_TracesOnlyEntryWarnsOnceWhetherOrNotObservabilityIsEnabled(t *testing.T) {
	t.Setenv("SAM_FEATURE_OTEL_TRACING", "true")
	const warning = "gRPC exporter endpoint uses https://, so 'insecure: true' is ignored"
	for name, enabled := range map[string]bool{"observability off": false, "observability on": true} {
		t.Run(name, func(t *testing.T) {
			root := tracesExporterCfg("https://localhost:4317", map[string]any{"protocol": "grpc", "insecure": true})
			root["management_server"].(map[string]any)["observability"] = map[string]any{"enabled": enabled}
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))

			_ = createMetricsRecorder(root, nil, logger, "sam-test")
			register, err := InstallOTLPTraces(t.Context(), root, nil, "sam-test", logger)
			if err != nil {
				t.Fatalf("InstallOTLPTraces error = %v, want nil", err)
			}
			reg := &fakeRegistrar{}
			register(reg)
			for _, c := range reg.comps {
				t.Cleanup(func() { _ = c.Stop(context.Background()) })
			}
			if got := strings.Count(logs.String(), warning); got != 1 {
				t.Errorf("TLS warning logged %d times, want 1: %s", got, logs.String())
			}
		})
	}
}

func TestTLSMisconfigurationWarning_TracesOnlyAppEntryWarnsOnce(t *testing.T) {
	t.Setenv("SAM_FEATURE_OTEL_TRACING", "true")
	const warning = "gRPC exporter endpoint uses https://, so 'insecure: true' is ignored"
	app := tracesExporterCfg("https://localhost:4317", map[string]any{"protocol": "grpc", "insecure": true})
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))

	_, provider, err := AttachOTLPLogExporters(t.Context(), []samapp.AppEntry{{AppConfig: app}}, nil, logger)
	if err != nil {
		t.Fatalf("AttachOTLPLogExporters error = %v, want nil", err)
	}
	if provider != nil {
		t.Error("a traces-only app entry must not create a log provider")
	}
	register, err := InstallOTLPTraces(t.Context(), nil, []samapp.AppEntry{{AppConfig: app}}, "sam-test", logger)
	if err != nil {
		t.Fatalf("InstallOTLPTraces error = %v, want nil", err)
	}
	reg := &fakeRegistrar{}
	register(reg)
	for _, c := range reg.comps {
		t.Cleanup(func() { _ = c.Stop(context.Background()) })
	}
	if got := strings.Count(logs.String(), warning); got != 1 {
		t.Errorf("TLS warning logged %d times for an app traces entry, want 1: %s", got, logs.String())
	}
}
