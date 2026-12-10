// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package exporters

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

const traceOffWarning = "exporter entry has invalid trace settings; traces are off, so metrics and logs still export"

func newTestLogger() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	l := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return l, &buf
}

func TestValidateExporterConfig_Defaults(t *testing.T) {
	logger, _ := newTestLogger()
	raw := map[string]any{
		"type":     "otlp",
		"endpoint": "http://localhost:4318",
		"protocol": "http",
		"metrics":  true,
	}
	cfg, err := ValidateExporterConfig(raw, logger)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if cfg.Type != "otlp" {
		t.Errorf("type: got %q, want otlp", cfg.Type)
	}
	if cfg.Timeout != DefaultTimeoutSec {
		t.Errorf("timeout default: got %v, want %v", cfg.Timeout, DefaultTimeoutSec)
	}
	if cfg.Compression != DefaultCompression {
		t.Errorf("compression default: got %q, want %q", cfg.Compression, DefaultCompression)
	}
	if cfg.LogLevel != DefaultLogLevel {
		t.Errorf("log_level default: got %q, want %q", cfg.LogLevel, DefaultLogLevel)
	}
}

func TestValidateExporterConfig_MissingRequired(t *testing.T) {
	logger, _ := newTestLogger()
	tests := []struct {
		name string
		raw  map[string]any
	}{
		{"missing all", map[string]any{}},
		{"missing endpoint", map[string]any{"type": "otlp", "protocol": "http"}},
		{"missing type", map[string]any{"endpoint": "x", "protocol": "http"}},
		{"missing protocol", map[string]any{"type": "otlp", "endpoint": "x"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ValidateExporterConfig(tt.raw, logger); err == nil {
				t.Errorf("expected error, got nil")
			}
		})
	}
}

func TestValidateExporterConfig_RejectsBadType(t *testing.T) {
	logger, _ := newTestLogger()
	raw := map[string]any{"type": "jaeger", "endpoint": "x", "protocol": "http"}
	if _, err := ValidateExporterConfig(raw, logger); err == nil {
		t.Error("expected unsupported type error")
	}
}

func TestValidateExporterConfig_RejectsBadProtocol(t *testing.T) {
	logger, _ := newTestLogger()
	raw := map[string]any{"type": "otlp", "endpoint": "x", "protocol": "tcp"}
	if _, err := ValidateExporterConfig(raw, logger); err == nil {
		t.Error("expected unsupported protocol error")
	}
}

func TestValidateExporterConfig_RejectsEmptyEndpoint(t *testing.T) {
	logger, _ := newTestLogger()
	raw := map[string]any{"type": "otlp", "endpoint": "   ", "protocol": "http"}
	if _, err := ValidateExporterConfig(raw, logger); err == nil {
		t.Error("expected empty endpoint error")
	}
}

func TestValidateExporterConfig_LogLevelCaseInsensitive(t *testing.T) {
	logger, _ := newTestLogger()
	raw := map[string]any{
		"type":      "otlp",
		"endpoint":  "x",
		"protocol":  "http",
		"log_level": "warning",
	}
	cfg, err := ValidateExporterConfig(raw, logger)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.LogLevel != "WARNING" {
		t.Errorf("log_level: got %q, want WARNING", cfg.LogLevel)
	}
}

func TestValidateExporterConfig_RejectsBadLogLevel(t *testing.T) {
	logger, _ := newTestLogger()
	raw := map[string]any{
		"type":      "otlp",
		"endpoint":  "x",
		"protocol":  "http",
		"log_level": "TRACE",
	}
	if _, err := ValidateExporterConfig(raw, logger); err == nil {
		t.Error("expected invalid log_level error")
	}
}

func TestValidateExporterConfig_RejectsBadCompression(t *testing.T) {
	logger, _ := newTestLogger()
	raw := map[string]any{
		"type":        "otlp",
		"endpoint":    "x",
		"protocol":    "http",
		"compression": "snappy",
	}
	if _, err := ValidateExporterConfig(raw, logger); err == nil {
		t.Error("expected invalid compression error")
	}
}

func TestValidateExporterConfig_RejectsBadTimeout(t *testing.T) {
	logger, _ := newTestLogger()
	for _, bad := range []any{0, -5, "ten", 0.0} {
		raw := map[string]any{
			"type":     "otlp",
			"endpoint": "x",
			"protocol": "http",
			"timeout":  bad,
		}
		if _, err := ValidateExporterConfig(raw, logger); err == nil {
			t.Errorf("expected error for timeout=%v", bad)
		}
	}
}

func TestValidateExporterConfig_AcceptsTimeout(t *testing.T) {
	logger, _ := newTestLogger()
	for _, ok := range []any{1, 2.5, int64(15), uint(20)} {
		raw := map[string]any{
			"type":     "otlp",
			"endpoint": "x",
			"protocol": "http",
			"timeout":  ok,
		}
		if _, err := ValidateExporterConfig(raw, logger); err != nil {
			t.Errorf("unexpected error for timeout=%v: %v", ok, err)
		}
	}
}

func TestValidateExporterConfig_HeadersTypes(t *testing.T) {
	logger, _ := newTestLogger()
	raw := map[string]any{
		"type":     "otlp",
		"endpoint": "x",
		"protocol": "http",
		"headers": map[string]any{
			"api-key": "secret",
		},
	}
	cfg, err := ValidateExporterConfig(raw, logger)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Headers["api-key"] != "secret" {
		t.Errorf("headers: got %v", cfg.Headers)
	}

	bad := map[string]any{
		"type":     "otlp",
		"endpoint": "x",
		"protocol": "http",
		"headers": map[string]any{
			"api-key": 123,
		},
	}
	if _, err := ValidateExporterConfig(bad, logger); err == nil {
		t.Error("expected error for non-string header value")
	}
}

func TestValidateExporterConfig_InsecureCertMutex(t *testing.T) {
	logger, _ := newTestLogger()
	raw := map[string]any{
		"type":             "otlp",
		"endpoint":         "x",
		"protocol":         "grpc",
		"insecure":         true,
		"certificate_file": "/tmp/ca.pem",
	}
	if _, err := ValidateExporterConfig(raw, logger); err == nil {
		t.Error("expected mutex error for insecure+certificate_file")
	}
}

func TestValidateExporterConfig_UnknownFieldsWarn(t *testing.T) {
	logger, buf := newTestLogger()
	raw := map[string]any{
		"type":      "otlp",
		"endpoint":  "x",
		"protocol":  "http",
		"future":    "value",
		"frobulate": true,
	}
	if _, err := ValidateExporterConfig(raw, logger); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "unknown exporter config fields") {
		t.Errorf("expected unknown fields warning, got: %s", out)
	}
	if !strings.Contains(out, "future") || !strings.Contains(out, "frobulate") {
		t.Errorf("expected unknown field names in warning, got: %s", out)
	}
}

func TestValidateExporterConfig_BothDisabledLogsInfo(t *testing.T) {
	logger, buf := newTestLogger()
	raw := map[string]any{
		"type":     "otlp",
		"endpoint": "x",
		"protocol": "http",
		"metrics":  false,
		"logs":     false,
	}
	if _, err := ValidateExporterConfig(raw, logger); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(buf.String(), "no-op") {
		t.Errorf("expected no-op info log, got: %s", buf.String())
	}
}

func TestParseExporters_NotAList(t *testing.T) {
	logger, buf := newTestLogger()
	raw := map[string]any{
		"management_server": map[string]any{
			"exporters": map[string]any{"foo": "bar"},
		},
	}
	out := ParseExporters(raw, logger)
	if len(out) != 0 {
		t.Errorf("expected 0 exporters, got %d", len(out))
	}
	if !strings.Contains(buf.String(), "must be a list") {
		t.Errorf("expected error log, got: %s", buf.String())
	}
}

func TestParseExporters_SkipsInvalid(t *testing.T) {
	logger, _ := newTestLogger()
	raw := map[string]any{
		"management_server": map[string]any{
			"exporters": []any{
				map[string]any{"type": "otlp", "endpoint": "x", "protocol": "http", "metrics": true},
				map[string]any{"type": "bogus"},
				map[string]any{"type": "otlp", "endpoint": "y", "protocol": "grpc", "metrics": true},
			},
		},
	}
	out := ParseExporters(raw, logger)
	if len(out) != 2 {
		t.Errorf("expected 2 valid exporters, got %d", len(out))
	}
}

func TestParseExporters_NoConfig(t *testing.T) {
	logger, _ := newTestLogger()
	if out := ParseExporters(map[string]any{}, logger); out != nil {
		t.Errorf("expected nil, got %v", out)
	}
	if out := ParseExporters(map[string]any{"management_server": map[string]any{}}, logger); out != nil {
		t.Errorf("expected nil, got %v", out)
	}
}

func TestValidateExporterConfig_TracesDefaults(t *testing.T) {
	logger, _ := newTestLogger()
	raw := map[string]any{
		"type":     "otlp",
		"endpoint": "https://api.smith.langchain.com/otel",
		"protocol": "http",
		"traces":   true,
	}
	cfg, err := ValidateExporterConfig(raw, logger)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.Traces {
		t.Error("Traces: got false, want true")
	}
	if cfg.CaptureContent {
		t.Error("CaptureContent must default to false")
	}
	if cfg.ContentMaxBytes != tracing.DefaultContentMaxBytes {
		t.Errorf("ContentMaxBytes: got %d, want %d", cfg.ContentMaxBytes, tracing.DefaultContentMaxBytes)
	}
}

func TestValidateExporterConfig_TracesContentKeys(t *testing.T) {
	logger, buf := newTestLogger()
	raw := map[string]any{
		"type":                  "otlp",
		"endpoint":              "x",
		"protocol":              "http",
		"traces":                true,
		"capture_content":       true,
		"content_max_bytes":     4096,
		"inbound_trace_context": "parent",
	}
	cfg, err := ValidateExporterConfig(raw, logger)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.CaptureContent || cfg.ContentMaxBytes != 4096 {
		t.Errorf("got CaptureContent=%v ContentMaxBytes=%d", cfg.CaptureContent, cfg.ContentMaxBytes)
	}
	if strings.Contains(buf.String(), "unknown exporter config fields") {
		t.Errorf("new keys must not be reported as unknown: %s", buf.String())
	}
}

func TestValidateExporterConfig_RejectsBadTraceTypes(t *testing.T) {
	cases := map[string]any{
		"traces":            "yes",
		"capture_content":   1,
		"content_max_bytes": "big",
	}
	for key, val := range cases {
		logger, _ := newTestLogger()
		raw := map[string]any{"type": "otlp", "endpoint": "x", "protocol": "http", key: val}
		if _, err := ValidateExporterConfig(raw, logger); err == nil {
			t.Errorf("%s=%v: expected error", key, val)
		}
	}
	for _, bad := range []any{0, -5, 1.5} {
		logger, _ := newTestLogger()
		raw := map[string]any{"type": "otlp", "endpoint": "x", "protocol": "http", "content_max_bytes": bad}
		if _, err := ValidateExporterConfig(raw, logger); err == nil {
			t.Errorf("content_max_bytes=%v: expected error", bad)
		}
	}
}

func TestValidateExporterConfig_TracesOnlyIsNotNoop(t *testing.T) {
	logger, buf := newTestLogger()
	raw := map[string]any{
		"type": "otlp", "endpoint": "x", "protocol": "http",
		"metrics": false, "logs": false, "traces": true,
	}
	if _, err := ValidateExporterConfig(raw, logger); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(buf.String(), "no-op") {
		t.Errorf("traces-only exporter must not warn no-op: %s", buf.String())
	}
}

func TestValidateExporterConfig_UserIDDefaults(t *testing.T) {
	logger, buf := newTestLogger()
	cfg, err := ValidateExporterConfig(map[string]any{"type": "otlp", "endpoint": "x", "protocol": "http", "traces": true}, logger)
	if err != nil {
		t.Fatalf("ValidateExporterConfig with only traces enabled error = %v, want nil", err)
	}
	if cfg.UserIDMode != "raw" || cfg.UserIDSalt != "" {
		t.Errorf("got mode=%q salt=%q, want raw and no salt", cfg.UserIDMode, cfg.UserIDSalt)
	}
	if strings.Contains(buf.String(), "unknown exporter config fields") {
		t.Errorf("user id keys must not be reported as unknown: %s", buf.String())
	}
}

func TestValidateExporterConfig_UserIDModes(t *testing.T) {
	salt := "0123456789abcdef"
	cases := []struct {
		name    string
		extra   map[string]any
		wantErr string
		want    string
	}{
		{"raw", map[string]any{"user_id_mode": "raw"}, "", "raw"},
		{"omit", map[string]any{"user_id_mode": "omit"}, "", "omit"},
		{"hashed with a salt", map[string]any{"user_id_mode": "hashed", "user_id_salt": salt}, "", "hashed"},
		{"hashed with a salt at the minimum length", map[string]any{"user_id_mode": "hashed", "user_id_salt": strings.Repeat("s", 16)}, "", "hashed"},
		{"hashed without a salt", map[string]any{"user_id_mode": "hashed"}, "user_id_salt", ""},
		{"hashed with a short salt", map[string]any{"user_id_mode": "hashed", "user_id_salt": strings.Repeat("s", 15)}, "user_id_salt", ""},
		{"unknown mode", map[string]any{"user_id_mode": "encrypted"}, "user_id_mode", ""},
		{"mode is not a string", map[string]any{"user_id_mode": true}, "user_id_mode", ""},
		{"salt is not a string", map[string]any{"user_id_mode": "hashed", "user_id_salt": 12345678901234567}, "user_id_salt", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logger, _ := newTestLogger()
			raw := map[string]any{"type": "otlp", "endpoint": "x", "protocol": "http", "traces": true}
			for k, v := range tc.extra {
				raw[k] = v
			}
			cfg, err := ValidateExporterConfig(raw, logger)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want one naming %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ValidateExporterConfig(%v) error = %v, want nil", tc.extra, err)
			}
			if cfg.UserIDMode != tc.want {
				t.Errorf("UserIDMode = %q, want %q", cfg.UserIDMode, tc.want)
			}
		})
	}
}

func TestExporterConfigStringRedactsTheUserIDSalt(t *testing.T) {
	cfg := ExporterConfig{Type: "otlp", Endpoint: "x", UserIDMode: "hashed", UserIDSalt: "super-secret-salt-value"}
	for _, out := range []string{cfg.String(), fmt.Sprintf("%v", cfg), fmt.Sprintf("%+v", cfg)} {
		if strings.Contains(out, "super-secret-salt-value") {
			t.Errorf("salt leaked: %s", out)
		}
	}
}

func TestExporterConfigUserIDSaltRedactsItselfInEveryFormat(t *testing.T) {
	const secret = "super-secret-salt-value"
	cfg := ExporterConfig{Type: "otlp", Endpoint: "x", UserIDMode: "hashed", UserIDSalt: secret}
	jsonOut, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("json.Marshal(cfg) error = %v, want nil", err)
	}
	outputs := map[string]string{
		"%#v of the config":  fmt.Sprintf("%#v", cfg),
		"%#v of the salt":    fmt.Sprintf("%#v", cfg.UserIDSalt),
		"%v of the salt":     fmt.Sprintf("%v", cfg.UserIDSalt),
		"json of the config": string(jsonOut),
	}
	for name, out := range outputs {
		if strings.Contains(out, secret) {
			t.Errorf("%s = %s, want the salt redacted", name, out)
		}
	}
}

func TestRedactedStringOfAnUnsetSaltIsEmpty(t *testing.T) {
	var salt RedactedString
	jsonOut, err := json.Marshal(salt)
	if err != nil {
		t.Fatalf("json.Marshal(unset salt) error = %v, want nil", err)
	}
	got := []string{salt.String(), fmt.Sprintf("%#v", salt), string(jsonOut), salt.LogValue().String()}
	want := []string{"", `""`, `""`, ""}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("unset salt rendering %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestExporterConfigLogValueRedactsTheUserIDSalt(t *testing.T) {
	cfg := ExporterConfig{Type: "otlp", Endpoint: "x", UserIDMode: "hashed", UserIDSalt: "super-secret-salt-value"}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("exporter", "cfg", cfg)
	if strings.Contains(buf.String(), "super-secret-salt-value") {
		t.Errorf("salt leaked into a JSON log record: %s", buf.String())
	}
}

func TestValidateExporterConfig_UnknownUserIDModeIsNotEchoed(t *testing.T) {
	logger, _ := newTestLogger()
	raw := map[string]any{"type": "otlp", "endpoint": "x", "protocol": "http", "traces": true, "user_id_mode": "pasted-secret-value"}
	_, err := ValidateExporterConfig(raw, logger)
	if err == nil || !strings.Contains(err.Error(), "user_id_mode") {
		t.Fatalf("ValidateExporterConfig(unknown mode) error = %v, want one naming user_id_mode", err)
	}
	if strings.Contains(err.Error(), "pasted-secret-value") {
		t.Errorf("error %q echoes the configured value, want it omitted", err)
	}
}

func TestParseExportersKeepsATracesEntryWithAnyInvalidSettingAndRecordsTheError(t *testing.T) {
	cases := []struct {
		name         string
		entry        map[string]any
		wantEndpoint string
		wantKept     bool
	}{
		{"unsupported compression", map[string]any{"traces": true, "compression": "zstd"}, "x", true},
		{"zero timeout", map[string]any{"traces": true, "timeout": 0}, "x", true},
		{"headers not a map", map[string]any{"traces": true, "headers": "a=b"}, "x", true},
		{"traces as a quoted string", map[string]any{"traces": "true"}, "x", true},
		{"traces as a quoted string with a valid hashed salt", map[string]any{"traces": "true", "user_id_mode": "hashed", "user_id_salt": "0123456789abcdef"}, "x", true},
		{"unsupported protocol before traces is parsed", map[string]any{"traces": true, "protocol": "ws"}, "x", true},
		{"unsupported type before traces is parsed", map[string]any{"traces": true, "type": "jaeger"}, "x", true},
		{"metrics and logs alongside traces", map[string]any{"traces": true, "metrics": true, "logs": true, "compression": "zstd"}, "x", true},
		{"unsupported compression with traces off", map[string]any{"traces": false, "compression": "zstd"}, "", false},
		{"unsupported compression for metrics only", map[string]any{"metrics": true, "compression": "zstd"}, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logger, _ := newTestLogger()
			entry := map[string]any{"type": "otlp", "endpoint": "x", "protocol": "http"}
			for k, v := range tc.entry {
				entry[k] = v
			}
			raw := map[string]any{"management_server": map[string]any{"exporters": []any{entry}}}

			got := ParseExporters(raw, logger)

			if !tc.wantKept {
				if len(got) != 0 {
					t.Fatalf("ParseExporters(%v) = %+v, want the entry dropped", tc.entry, got)
				}
				return
			}
			if len(got) != 1 || got[0].TraceConfigError == nil || !got[0].Traces || got[0].Endpoint != tc.wantEndpoint {
				t.Fatalf("ParseExporters(%v) = %+v, want one traces entry for %q carrying the error", tc.entry, got, tc.wantEndpoint)
			}
			if got[0].Metrics || got[0].Logs {
				t.Errorf("kept entry = %+v, want metrics and logs off", got[0])
			}
		})
	}
}

func TestParseExportersKeepsAnEntryWithABadUserIDConfigAndRecordsTheError(t *testing.T) {
	cases := []struct {
		name        string
		traces      bool
		metrics     bool
		wantLevel   string
		wantMessage string
	}{
		{"traces on logs an error", true, false, "level=ERROR", "invalid exporter config"},
		{"traces off with metrics on logs a warning", false, true, "level=WARN", traceOffWarning},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logger, buf := newTestLogger()
			raw := map[string]any{"management_server": map[string]any{"exporters": []any{map[string]any{
				"type": "otlp", "endpoint": "x", "protocol": "http", "traces": tc.traces, "metrics": tc.metrics,
				"user_id_mode": "hashed", "user_id_salt": "tiny",
			}}}}

			got := ParseExporters(raw, logger)

			if len(got) != 1 || got[0].Traces != tc.traces || got[0].Metrics != tc.metrics {
				t.Fatalf("got %+v, want one entry with traces=%v metrics=%v", got, tc.traces, tc.metrics)
			}
			if tc.traces && got[0].TraceConfigError == nil {
				t.Error("a traces entry must carry the user id error, got nil")
			}
			if got[0].UserIDSalt != "" {
				t.Errorf("UserIDSalt = %q, want empty: the rejected salt must not be kept", got[0].UserIDSalt)
			}
			var line string
			for l := range strings.Lines(buf.String()) {
				if strings.Contains(l, tc.wantMessage) {
					line = l
				}
			}
			if !strings.Contains(line, tc.wantLevel) {
				t.Errorf("want %q logged at %s, logs: %s", tc.wantMessage, tc.wantLevel, buf.String())
			}
			if strings.Contains(buf.String(), "tiny") {
				t.Errorf("logs leak the salt: %s", buf.String())
			}
		})
	}
}

func TestParseExportersKeepsTheOtherSignalsWhenATraceOnlySettingIsInvalid(t *testing.T) {
	t.Parallel()
	settings := []struct {
		name    string
		key     string
		value   any
		wantErr string
	}{
		{"sample_ratio above one", "sample_ratio", 2, "sample_ratio"},
		{"content_max_bytes zero", "content_max_bytes", 0, "content_max_bytes"},
		{"capture_content not a bool", "capture_content", "yes", "capture_content"},
		{"inbound_trace_context unknown", "inbound_trace_context", "child", "inbound_trace_context"},
	}
	modes := []struct {
		name      string
		traces    bool
		wantLevel string
		wantMsg   string
	}{
		{"traces off", false, "level=WARN", traceOffWarning},
		{"traces on", true, "level=ERROR", "invalid exporter config"},
	}
	for _, st := range settings {
		for _, m := range modes {
			t.Run(st.name+", "+m.name, func(t *testing.T) {
				t.Parallel()
				logger, buf := newTestLogger()
				raw := map[string]any{"management_server": map[string]any{"exporters": []any{map[string]any{
					"type": "otlp", "endpoint": "x", "protocol": "http", "metrics": true, "traces": m.traces,
					"headers": map[string]any{"x-api-key": "k"}, "timeout": 7, st.key: st.value,
				}}}}

				got := ParseExporters(raw, logger)

				if len(got) != 1 {
					t.Fatalf("ParseExporters returned %d entries, want 1: %+v", len(got), got)
				}
				e := got[0]
				if !e.Metrics || e.Traces != m.traces {
					t.Errorf("entry has metrics=%v traces=%v, want metrics=true traces=%v", e.Metrics, e.Traces, m.traces)
				}
				if e.TraceConfigError == nil || !strings.Contains(e.TraceConfigError.Error(), st.wantErr) {
					t.Errorf("TraceConfigError = %v, want one naming %q", e.TraceConfigError, st.wantErr)
				}
				if !maps.Equal(e.Headers, map[string]string{"x-api-key": "k"}) {
					t.Errorf("Headers = %v, want map[x-api-key:k]", e.Headers)
				}
				if e.Timeout != 7 {
					t.Errorf("Timeout = %v, want 7", e.Timeout)
				}
				var line string
				for l := range strings.Lines(buf.String()) {
					if strings.Contains(l, m.wantMsg) {
						line = l
					}
				}
				if !strings.Contains(line, m.wantLevel) {
					t.Errorf("want %q logged at %s, logs: %s", m.wantMsg, m.wantLevel, buf.String())
				}
			})
		}
	}
}

func TestValidateExporterConfig_SampleRatio(t *testing.T) {
	t.Parallel()
	logger, _ := newTestLogger()
	valid := []struct {
		name string
		raw  map[string]any
		want float64
	}{
		{"absent defaults to 1", map[string]any{}, 1},
		{"zero", map[string]any{"sample_ratio": 0.0}, 0},
		{"half", map[string]any{"sample_ratio": 0.5}, 0.5},
		{"one", map[string]any{"sample_ratio": 1.0}, 1},
		{"integer one", map[string]any{"sample_ratio": 1}, 1},
		{"integer zero", map[string]any{"sample_ratio": 0}, 0},
	}
	for _, tt := range valid {
		t.Run(tt.name, func(t *testing.T) {
			raw := map[string]any{"type": "otlp", "endpoint": "x", "protocol": "http", "traces": true}
			maps.Copy(raw, tt.raw)
			cfg, err := ValidateExporterConfig(raw, logger)
			if err != nil {
				t.Fatalf("ValidateExporterConfig(%v) error = %v, want nil", tt.raw, err)
			}
			if cfg.SampleRatio != tt.want {
				t.Errorf("ValidateExporterConfig(%v).SampleRatio = %v, want %v", tt.raw, cfg.SampleRatio, tt.want)
			}
		})
	}

	invalid := []struct {
		name  string
		value any
	}{
		{"negative", -0.1},
		{"above one", 1.5},
		{"string", "0.5"},
		{"bool", true},
		{"NaN", math.NaN()},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			raw := map[string]any{"type": "otlp", "endpoint": "x", "protocol": "http", "traces": true, "sample_ratio": tt.value}
			_, err := ValidateExporterConfig(raw, logger)
			if err == nil || !strings.Contains(err.Error(), "sample_ratio") {
				t.Errorf("ValidateExporterConfig(sample_ratio: %v) error = %v, want an error naming sample_ratio", tt.value, err)
			}
		})
	}
}

func TestValidateExporterConfig_InboundTraceContext(t *testing.T) {
	t.Parallel()
	logger, _ := newTestLogger()
	valid := []struct {
		name string
		raw  map[string]any
		want tracing.InboundMode
	}{
		{"absent defaults to link", map[string]any{}, tracing.InboundModeLink},
		{"parent", map[string]any{"inbound_trace_context": "parent"}, tracing.InboundModeParent},
		{"link", map[string]any{"inbound_trace_context": "link"}, tracing.InboundModeLink},
	}
	for _, tt := range valid {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			raw := map[string]any{"type": "otlp", "endpoint": "x", "protocol": "http", "traces": true}
			maps.Copy(raw, tt.raw)
			cfg, err := ValidateExporterConfig(raw, logger)
			if err != nil {
				t.Fatalf("ValidateExporterConfig(%v) error = %v, want nil", tt.raw, err)
			}
			if cfg.InboundTraceContext != tt.want {
				t.Errorf("ValidateExporterConfig(%v).InboundTraceContext = %q, want %q", tt.raw, cfg.InboundTraceContext, tt.want)
			}
		})
	}

	for _, value := range []any{"child", "", true, 1} {
		t.Run(fmt.Sprintf("invalid %v", value), func(t *testing.T) {
			t.Parallel()
			raw := map[string]any{"type": "otlp", "endpoint": "x", "protocol": "http", "traces": true, "inbound_trace_context": value}
			_, err := ValidateExporterConfig(raw, logger)
			if err == nil || !strings.Contains(err.Error(), "inbound_trace_context") {
				t.Errorf("ValidateExporterConfig(inbound_trace_context: %v) error = %v, want an error naming inbound_trace_context", value, err)
			}
		})
	}
}

func TestExporterConfigString_IncludesSampleRatio(t *testing.T) {
	t.Parallel()
	cfg := ExporterConfig{Type: "otlp", Endpoint: "http://a.test", Protocol: "http", Traces: true, UserIDMode: "raw", SampleRatio: 0.25, PropagateTraceContext: true}
	want := "ExporterConfig{Type:otlp Endpoint:http://a.test Protocol:http Traces:true CaptureContent:false UserIDMode:raw UserIDSalt: SampleRatio:0.25 PropagateTraceContext:true LangSmithAttributes:auto}"
	if got := cfg.String(); got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}

func TestValidateExporterConfig_LangSmithAttributes(t *testing.T) {
	t.Parallel()
	logger, _ := newTestLogger()
	valid := []struct {
		name string
		raw  map[string]any
		want LangSmithAttributes
	}{
		{"absent defaults to auto", map[string]any{}, LangSmithAttributesAuto},
		{"auto", map[string]any{"langsmith_attributes": "auto"}, LangSmithAttributesAuto},
		{"true", map[string]any{"langsmith_attributes": true}, LangSmithAttributesOn},
		{"false", map[string]any{"langsmith_attributes": false}, LangSmithAttributesOff},
	}
	for _, tt := range valid {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			raw := map[string]any{"type": "otlp", "endpoint": "x", "protocol": "http", "traces": true}
			maps.Copy(raw, tt.raw)
			cfg, err := ValidateExporterConfig(raw, logger)
			if err != nil {
				t.Fatalf("ValidateExporterConfig(%v) error = %v, want nil", tt.raw, err)
			}
			if cfg.LangSmithAttrs != tt.want {
				t.Errorf("LangSmithAttrs = %q, want %q", cfg.LangSmithAttrs, tt.want)
			}
		})
	}
	for _, value := range []any{"yes", "true", 1, "AUTO"} {
		raw := map[string]any{"type": "otlp", "endpoint": "x", "protocol": "http", "traces": true, "langsmith_attributes": value}
		_, err := ValidateExporterConfig(raw, logger)
		var traceErr *TraceSettingsError
		if !errors.As(err, &traceErr) || !strings.Contains(err.Error(), "langsmith_attributes") {
			t.Errorf("langsmith_attributes %v: error = %v, want a trace settings error naming the field", value, err)
		}
	}
}

func TestLangSmithAttributesEnabled(t *testing.T) {
	t.Parallel()
	entry := func(endpoint string, setting LangSmithAttributes) ExporterConfig {
		return ExporterConfig{Endpoint: endpoint, LangSmithAttrs: setting}
	}
	cases := []struct {
		name    string
		entries []ExporterConfig
		want    bool
	}{
		{"auto with the LangSmith cloud endpoint", []ExporterConfig{entry("https://api.smith.langchain.com/otel", "")}, true},
		{"auto with the EU endpoint", []ExporterConfig{entry("https://eu.api.smith.langchain.com/otel", LangSmithAttributesAuto)}, true},
		{"auto with the bare domain and a port", []ExporterConfig{entry("smith.langchain.com:443", LangSmithAttributesAuto)}, true},
		{"auto with an upper-case host and a trailing dot", []ExporterConfig{entry("https://API.Smith.LangChain.com./otel", LangSmithAttributesAuto)}, true},
		{"auto when only the second exporter is LangSmith", []ExporterConfig{entry("http://collector:4318", LangSmithAttributesAuto), entry("https://api.smith.langchain.com/otel", LangSmithAttributesAuto)}, true},
		{"auto with a Collector", []ExporterConfig{entry("http://otel-collector:4318", LangSmithAttributesAuto)}, false},
		{"auto with a look-alike host", []ExporterConfig{entry("https://smith.langchain.com.example.net/otel", LangSmithAttributesAuto)}, false},
		{"auto with a look-alike suffix", []ExporterConfig{entry("https://evilsmith.langchain.com/otel", LangSmithAttributesAuto)}, false},
		{"auto with the domain only in the path", []ExporterConfig{entry("https://collector.example.net/smith.langchain.com", LangSmithAttributesAuto)}, false},
		{"auto with an IP address", []ExporterConfig{entry("http://10.0.0.5:4318", LangSmithAttributesAuto)}, false},
		{"auto with an endpoint that does not parse", []ExporterConfig{entry("http://[::1", LangSmithAttributesAuto)}, false},
		{"true with a Collector", []ExporterConfig{entry("http://otel-collector:4318", LangSmithAttributesOn)}, true},
		{"false with LangSmith", []ExporterConfig{entry("https://api.smith.langchain.com/otel", LangSmithAttributesOff)}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := langSmithAttributesEnabled(tc.entries); got != tc.want {
				t.Errorf("langSmithAttributesEnabled = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestValidateExporterConfig_PropagateTraceContext(t *testing.T) {
	t.Parallel()
	logger, _ := newTestLogger()
	valid := []struct {
		name string
		raw  map[string]any
		want bool
	}{
		{"absent defaults to true", map[string]any{}, true},
		{"explicit true", map[string]any{"propagate_trace_context": true}, true},
		{"explicit false", map[string]any{"propagate_trace_context": false}, false},
	}
	for _, tt := range valid {
		t.Run(tt.name, func(t *testing.T) {
			raw := map[string]any{"type": "otlp", "endpoint": "x", "protocol": "http", "traces": true}
			maps.Copy(raw, tt.raw)
			cfg, err := ValidateExporterConfig(raw, logger)
			if err != nil {
				t.Fatalf("ValidateExporterConfig(%v) error = %v, want nil", tt.raw, err)
			}
			if cfg.PropagateTraceContext != tt.want {
				t.Errorf("ValidateExporterConfig(%v).PropagateTraceContext = %v, want %v", tt.raw, cfg.PropagateTraceContext, tt.want)
			}
		})
	}

	for _, value := range []any{"false", 0, 1.0} {
		raw := map[string]any{"type": "otlp", "endpoint": "x", "protocol": "http", "traces": true, "propagate_trace_context": value}
		_, err := ValidateExporterConfig(raw, logger)
		if err == nil || !strings.Contains(err.Error(), "propagate_trace_context") {
			t.Errorf("ValidateExporterConfig(propagate_trace_context: %#v) error = %v, want an error naming propagate_trace_context", value, err)
		}
	}
}

func TestValidateExporterConfig_BrokerTraceContext(t *testing.T) {
	t.Parallel()
	logger, _ := newTestLogger()
	valid := []struct {
		name string
		raw  map[string]any
		want bool
	}{
		{"absent defaults to false", map[string]any{}, false},
		{"explicit true", map[string]any{"broker_trace_context": true}, true},
		{"explicit false", map[string]any{"broker_trace_context": false}, false},
	}
	for _, tt := range valid {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			raw := map[string]any{"type": "otlp", "endpoint": "x", "protocol": "http", "traces": true}
			maps.Copy(raw, tt.raw)
			cfg, err := ValidateExporterConfig(raw, logger)
			if err != nil {
				t.Fatalf("ValidateExporterConfig(%v) error = %v, want nil", tt.raw, err)
			}
			if cfg.BrokerTraceContext != tt.want {
				t.Errorf("ValidateExporterConfig(%v).BrokerTraceContext = %v, want %v", tt.raw, cfg.BrokerTraceContext, tt.want)
			}
		})
	}

	for _, value := range []any{"true", 1, 1.0} {
		raw := map[string]any{"type": "otlp", "endpoint": "x", "protocol": "http", "traces": true, "broker_trace_context": value}
		_, err := ValidateExporterConfig(raw, logger)
		if err == nil || !strings.Contains(err.Error(), "broker_trace_context") {
			t.Errorf("ValidateExporterConfig(broker_trace_context: %#v) error = %v, want an error naming broker_trace_context", value, err)
		}
	}
}
