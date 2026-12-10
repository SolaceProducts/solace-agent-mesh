// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package exporters

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/logging"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

const (
	ProtocolHTTP = "http"
	ProtocolGRPC = "grpc"
)

const (
	CompressionNone    = "none"
	CompressionGzip    = "gzip"
	CompressionDeflate = "deflate"
)

const TypeOTLP = "otlp"

const DefaultSampleRatio = 1.0

const (
	DefaultLogLevel    = "INFO"
	DefaultTimeoutSec  = 10
	DefaultCompression = CompressionNone
)

var (
	requiredFields = map[string]struct{}{
		"type":     {},
		"endpoint": {},
		"protocol": {},
	}
	optionalFields = map[string]struct{}{
		"metrics":                 {},
		"logs":                    {},
		"traces":                  {},
		"capture_content":         {},
		"content_max_bytes":       {},
		"user_id_mode":            {},
		"user_id_salt":            {},
		"sample_ratio":            {},
		"propagate_trace_context": {},
		"langsmith_attributes":    {},
		"inbound_trace_context":   {},
		"broker_trace_context":    {},
		"log_level":               {},
		"headers":                 {},
		"timeout":                 {},
		"compression":             {},
		"insecure":                {},
		"certificate_file":        {},
	}
	validProtocols = map[string]struct{}{
		ProtocolHTTP: {},
		ProtocolGRPC: {},
	}
	validCompressions = map[string]struct{}{
		CompressionNone:    {},
		CompressionGzip:    {},
		CompressionDeflate: {},
	}
	validUserIDModes = map[string]struct{}{
		string(tracing.UserIDModeRaw):    {},
		string(tracing.UserIDModeHashed): {},
		string(tracing.UserIDModeOmit):   {},
	}
	validInboundModes = map[string]struct{}{
		string(tracing.InboundModeParent): {},
		string(tracing.InboundModeLink):   {},
	}
	validLogLevels = map[string]struct{}{
		"DEBUG":    {},
		"INFO":     {},
		"WARNING":  {},
		"ERROR":    {},
		"CRITICAL": {},
	}
)

type ExporterConfig struct {
	Type                  string
	Endpoint              string
	Protocol              string
	Metrics               bool
	Logs                  bool
	Traces                bool
	CaptureContent        bool
	ContentMaxBytes       int
	UserIDMode            string
	UserIDSalt            RedactedString
	SampleRatio           float64
	PropagateTraceContext bool
	LangSmithAttrs        LangSmithAttributes
	InboundTraceContext   tracing.InboundMode
	BrokerTraceContext    bool
	TraceConfigError      error
	LogLevel              string
	Headers               map[string]string
	Timeout               float64
	Compression           string
	Insecure              bool
	CertificateFile       string
}

func ParseExporters(raw map[string]any, logger *slog.Logger) []ExporterConfig {
	if logger == nil {
		logger = slog.Default()
	}
	mgmt, ok := raw["management_server"].(map[string]any)
	if !ok {
		return nil
	}
	rawExporters, ok := mgmt["exporters"]
	if !ok {
		return nil
	}
	list, ok := rawExporters.([]any)
	if !ok {
		logger.Error("management_server.exporters must be a list",
			"got", fmt.Sprintf("%T", rawExporters))
		return nil
	}

	out := make([]ExporterConfig, 0, len(list))
	for idx, entry := range list {
		m, ok := entry.(map[string]any)
		if !ok {
			logger.Error("exporter entry must be a map",
				"index", idx, "got", fmt.Sprintf("%T", entry))
			continue
		}
		cfg, err := ValidateExporterConfig(m, logger)
		if err != nil {
			var traceErr *TraceSettingsError
			isTraceErr := errors.As(err, &traceErr)
			if isTraceErr && !tracesEnabled(m) {
				logger.Warn("exporter entry has invalid trace settings; traces are off, so metrics and logs still export",
					"index", idx,
					"endpoint", logging.RedactURL(stringOr(m["endpoint"], "unknown")),
					"error", err)
			} else {
				logger.Error("invalid exporter config",
					"index", idx,
					"endpoint", logging.RedactURL(stringOr(m["endpoint"], "unknown")),
					"error", err)
			}
			if isTraceErr {
				cfg.TraceConfigError = err
				cfg.UserIDSalt = ""
			} else if tracesEnabled(m) {
				cfg = ExporterConfig{
					Endpoint:         stringOr(m["endpoint"], "unknown"),
					Traces:           true,
					TraceConfigError: err,
				}
			} else {
				continue
			}
		}
		out = append(out, cfg)
	}
	return out
}

func ValidateExporterConfig(raw map[string]any, logger *slog.Logger) (ExporterConfig, error) {
	if logger == nil {
		logger = slog.Default()
	}
	var cfg ExporterConfig

	if missing := missingRequired(raw); len(missing) > 0 {
		return cfg, fmt.Errorf("missing required fields: %v", missing)
	}

	t, ok := raw["type"].(string)
	if !ok || t != TypeOTLP {
		return cfg, fmt.Errorf("unsupported exporter type: %v. Only %q is supported", raw["type"], TypeOTLP)
	}
	cfg.Type = t

	endpoint, ok := raw["endpoint"].(string)
	if !ok || strings.TrimSpace(endpoint) == "" {
		return cfg, fmt.Errorf("'endpoint' must be a non-empty string")
	}
	cfg.Endpoint = endpoint

	protocol, ok := raw["protocol"].(string)
	if !ok {
		return cfg, fmt.Errorf("'protocol' must be a string")
	}
	if _, ok := validProtocols[protocol]; !ok {
		return cfg, fmt.Errorf("'protocol' must be one of %v, got: %s", sortedKeys(validProtocols), protocol)
	}
	cfg.Protocol = protocol

	for _, f := range []struct {
		key string
		dst *bool
	}{
		{"metrics", &cfg.Metrics},
		{"logs", &cfg.Logs},
		{"traces", &cfg.Traces},
	} {
		if err := setBool(raw, f.key, f.dst); err != nil {
			return cfg, err
		}
	}
	if !cfg.Metrics && !cfg.Logs && !cfg.Traces {
		logger.Warn("exporter configured with metrics, logs and traces all disabled — will be a no-op",
			"endpoint", logging.RedactURL(cfg.Endpoint))
	}

	cfg.LogLevel = DefaultLogLevel
	if v, present := raw["log_level"]; present {
		s, ok := v.(string)
		if !ok {
			return cfg, fmt.Errorf("'log_level' must be a string, got: %T", v)
		}
		upper := strings.ToUpper(s)
		if _, ok := validLogLevels[upper]; !ok {
			return cfg, fmt.Errorf("'log_level' must be one of %v, got: %s", sortedKeys(validLogLevels), s)
		}
		cfg.LogLevel = upper
	}

	if v, present := raw["headers"]; present {
		m, ok := v.(map[string]any)
		if !ok {
			return cfg, fmt.Errorf("'headers' must be a map, got: %T", v)
		}
		cfg.Headers = make(map[string]string, len(m))
		for k, val := range m {
			vs, ok := val.(string)
			if !ok {
				return cfg, fmt.Errorf("header value for %q must be string, got: %T", k, val)
			}
			cfg.Headers[k] = vs
		}
	}

	cfg.Timeout = DefaultTimeoutSec
	if v, present := raw["timeout"]; present {
		f, ok := toFloat(v)
		if !ok || f <= 0 {
			return cfg, fmt.Errorf("'timeout' must be a positive number, got: %v", v)
		}
		cfg.Timeout = f
	}

	cfg.Compression = DefaultCompression
	if v, present := raw["compression"]; present {
		s, ok := v.(string)
		if !ok {
			return cfg, fmt.Errorf("'compression' must be a string, got: %T", v)
		}
		if _, ok := validCompressions[s]; !ok {
			return cfg, fmt.Errorf("'compression' must be one of %v, got: %s", sortedKeys(validCompressions), s)
		}
		cfg.Compression = s
	}

	if v, present := raw["insecure"]; present {
		b, ok := v.(bool)
		if !ok {
			return cfg, fmt.Errorf("'insecure' must be a boolean, got: %T", v)
		}
		cfg.Insecure = b
	}

	if v, present := raw["certificate_file"]; present {
		s, ok := v.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return cfg, fmt.Errorf("'certificate_file' must be a non-empty string")
		}
		cfg.CertificateFile = s
	}

	if cfg.Insecure && cfg.CertificateFile != "" {
		return cfg, fmt.Errorf("'insecure: true' and 'certificate_file' are mutually exclusive")
	}

	warnTLSMisconfiguration(cfg, logger)

	if unknown := unknownFields(raw); len(unknown) > 0 {
		logger.Warn("unknown exporter config fields will be ignored", "fields", unknown)
	}

	if err := parseTraceSettings(raw, &cfg); err != nil {
		return cfg, &TraceSettingsError{Err: err}
	}

	return cfg, nil
}

func parseTraceSettings(raw map[string]any, cfg *ExporterConfig) error {
	if err := setBool(raw, "capture_content", &cfg.CaptureContent); err != nil {
		return err
	}
	maxBytes, err := parseContentMaxBytes(raw)
	if err != nil {
		return err
	}
	cfg.ContentMaxBytes = maxBytes
	sampleRatio, err := parseSampleRatio(raw)
	if err != nil {
		return err
	}
	cfg.SampleRatio = sampleRatio
	propagate, err := parsePropagateTraceContext(raw)
	if err != nil {
		return err
	}
	cfg.PropagateTraceContext = propagate
	langSmith, err := parseLangSmithAttributes(raw)
	if err != nil {
		return err
	}
	cfg.LangSmithAttrs = langSmith
	inbound, err := parseInboundTraceContext(raw)
	if err != nil {
		return err
	}
	cfg.InboundTraceContext = inbound
	if err := setBool(raw, "broker_trace_context", &cfg.BrokerTraceContext); err != nil {
		return err
	}
	return parseUserID(raw, cfg)
}

func parseInboundTraceContext(raw map[string]any) (tracing.InboundMode, error) {
	v, present := raw["inbound_trace_context"]
	if !present {
		return tracing.DefaultInboundMode, nil
	}
	s, ok := v.(string)
	if _, valid := validInboundModes[s]; !ok || !valid {
		return "", fmt.Errorf("'inbound_trace_context' must be one of %v, got: %v", sortedKeys(validInboundModes), v)
	}
	return tracing.InboundMode(s), nil
}

func parseLangSmithAttributes(raw map[string]any) (LangSmithAttributes, error) {
	v, present := raw["langsmith_attributes"]
	if !present {
		return LangSmithAttributesAuto, nil
	}
	switch val := v.(type) {
	case bool:
		if val {
			return LangSmithAttributesOn, nil
		}
		return LangSmithAttributesOff, nil
	case string:
		if val == string(LangSmithAttributesAuto) {
			return LangSmithAttributesAuto, nil
		}
	}
	return "", fmt.Errorf("'langsmith_attributes' must be true, false or %q, got: %v", LangSmithAttributesAuto, v)
}

func tracesEnabled(raw map[string]any) bool {
	v, present := raw["traces"]
	return present && v != false
}

type RedactedString string

const redactedPlaceholder = "[redacted]"

func (r RedactedString) String() string {
	if r == "" {
		return ""
	}
	return redactedPlaceholder
}

func (r RedactedString) GoString() string { return strconv.Quote(r.String()) }

func (r RedactedString) MarshalJSON() ([]byte, error) {
	return json.Marshal(r.String())
}

func (r RedactedString) LogValue() slog.Value { return slog.StringValue(r.String()) }

type TraceSettingsError struct{ Err error }

func (e *TraceSettingsError) Error() string { return e.Err.Error() }

func (e *TraceSettingsError) Unwrap() error { return e.Err }

func setBool(raw map[string]any, key string, dst *bool) error {
	v, present := raw[key]
	if !present {
		return nil
	}
	b, ok := v.(bool)
	if !ok {
		return fmt.Errorf("'%s' must be a boolean, got: %T", key, v)
	}
	*dst = b
	return nil
}

func parseContentMaxBytes(raw map[string]any) (int, error) {
	v, present := raw["content_max_bytes"]
	if !present {
		return tracing.DefaultContentMaxBytes, nil
	}
	f, ok := toFloat(v)
	if !ok || f <= 0 || f != float64(int(f)) {
		return 0, fmt.Errorf("'content_max_bytes' must be a positive integer, got: %v", v)
	}
	return int(f), nil
}

func parseSampleRatio(raw map[string]any) (float64, error) {
	v, present := raw["sample_ratio"]
	if !present {
		return DefaultSampleRatio, nil
	}
	f, ok := toFloat(v)
	if !ok || math.IsNaN(f) || f < 0 || f > 1 {
		return 0, fmt.Errorf("'sample_ratio' must be a number between 0 and 1, got: %v", v)
	}
	return f, nil
}

func parsePropagateTraceContext(raw map[string]any) (bool, error) {
	propagate := true
	err := setBool(raw, "propagate_trace_context", &propagate)
	return propagate, err
}

func parseUserID(raw map[string]any, cfg *ExporterConfig) error {
	cfg.UserIDMode = string(tracing.UserIDModeRaw)
	if v, present := raw["user_id_mode"]; present {
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("'user_id_mode' must be a string, got: %T", v)
		}
		if _, ok := validUserIDModes[s]; !ok {
			return fmt.Errorf("'user_id_mode' must be one of %v (the configured value of %d bytes is not valid)", sortedKeys(validUserIDModes), len(s))
		}
		cfg.UserIDMode = s
	}
	if v, present := raw["user_id_salt"]; present {
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("'user_id_salt' must be a string, got: %T", v)
		}
		cfg.UserIDSalt = RedactedString(s)
	}
	if cfg.UserIDMode == string(tracing.UserIDModeHashed) && len(cfg.UserIDSalt) < tracing.MinUserIDSaltBytes {
		return fmt.Errorf("'user_id_salt' must be at least %d bytes when 'user_id_mode' is %q", tracing.MinUserIDSaltBytes, tracing.UserIDModeHashed)
	}
	return nil
}

func (c ExporterConfig) LogValue() slog.Value {
	return slog.StringValue(c.String())
}

func (c ExporterConfig) String() string {
	salt := ""
	if c.UserIDSalt != "" {
		salt = redactedPlaceholder
	}
	return fmt.Sprintf("ExporterConfig{Type:%s Endpoint:%s Protocol:%s Traces:%t CaptureContent:%t UserIDMode:%s UserIDSalt:%s SampleRatio:%g PropagateTraceContext:%t LangSmithAttributes:%s}",
		c.Type, c.Endpoint, c.Protocol, c.Traces, c.CaptureContent, c.UserIDMode, salt, c.SampleRatio, c.PropagateTraceContext, c.LangSmithAttrs.normalized())
}

func missingRequired(raw map[string]any) []string {
	var missing []string
	for k := range requiredFields {
		if _, ok := raw[k]; !ok {
			missing = append(missing, k)
		}
	}
	slices.Sort(missing)
	return missing
}

func unknownFields(raw map[string]any) []string {
	var unknown []string
	for k := range raw {
		if _, ok := requiredFields[k]; ok {
			continue
		}
		if _, ok := optionalFields[k]; ok {
			continue
		}
		unknown = append(unknown, k)
	}
	slices.Sort(unknown)
	return unknown
}

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint64:
		return float64(n), true
	default:
		return 0, false
	}
}

func stringOr(v any, def string) string {
	if s, ok := v.(string); ok {
		return s
	}
	return def
}
