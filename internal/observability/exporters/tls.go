// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package exporters

import (
	"crypto/tls"
	"log/slog"
	"os"
	"strings"

	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/SolaceProducts/solace-agent-mesh/internal/logging"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tlsutil"
)

const (
	schemeHTTPS = "https://"
	schemeHTTP  = "http://"
)

func hasScheme(endpoint, scheme string) bool {
	return len(endpoint) >= len(scheme) && strings.EqualFold(endpoint[:len(scheme)], scheme)
}

func grpcUsesTLS(endpoint string, insecure bool) bool {
	if hasScheme(endpoint, schemeHTTPS) {
		return true
	}
	return !insecure
}

func grpcTransportCredentials(cfg ExporterConfig) (credentials.TransportCredentials, error) {
	if !grpcUsesTLS(cfg.Endpoint, cfg.Insecure) {
		return insecure.NewCredentials(), nil
	}
	tlsCfg, err := tlsutil.BuildTLSConfig(tlsutil.TLSSettings{CAFile: cfg.CertificateFile}, os.ReadFile)
	if err != nil {
		return nil, err
	}
	return credentials.NewTLS(tlsCfg), nil
}

func httpTLSConfig(cfg ExporterConfig) (*tls.Config, error) {
	if cfg.CertificateFile == "" || !hasScheme(cfg.Endpoint, schemeHTTPS) {
		return nil, nil
	}
	return tlsutil.BuildTLSConfig(tlsutil.TLSSettings{CAFile: cfg.CertificateFile}, os.ReadFile)
}

func WarnTLSMisconfiguration(cfg ExporterConfig, logger *slog.Logger) {
	warnTLSMisconfiguration(cfg, logger)
}

func warnTLSMisconfiguration(cfg ExporterConfig, logger *slog.Logger) {
	endpoint := logging.RedactURL(cfg.Endpoint)
	plaintextScheme := hasScheme(cfg.Endpoint, schemeHTTP)
	switch cfg.Protocol {
	case ProtocolGRPC:
		if hasScheme(cfg.Endpoint, schemeHTTPS) && cfg.Insecure {
			logger.Warn("gRPC exporter endpoint uses https://, so 'insecure: true' is ignored and the connection uses TLS",
				"endpoint", endpoint)
		}
		if plaintextScheme && !cfg.Insecure {
			logger.Warn("gRPC exporter endpoint uses http:// but 'insecure' is not true, so the connection uses TLS; set 'insecure: true' for plaintext",
				"endpoint", endpoint)
		}
	case ProtocolHTTP:
		if cfg.Insecure {
			logger.Warn("'insecure' has no effect for protocol http; the endpoint scheme decides whether TLS is used",
				"endpoint", endpoint)
		}
		if plaintextScheme && cfg.CertificateFile != "" {
			logger.Warn("'certificate_file' is unused because the http exporter endpoint uses plaintext http://",
				"endpoint", endpoint)
		}
	}
}
