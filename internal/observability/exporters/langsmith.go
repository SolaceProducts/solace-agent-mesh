// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package exporters

import (
	"net/url"
	"slices"
	"strings"
)

type LangSmithAttributes string

const (
	LangSmithAttributesAuto LangSmithAttributes = "auto"
	LangSmithAttributesOn   LangSmithAttributes = "true"
	LangSmithAttributesOff  LangSmithAttributes = "false"
)

const langSmithHostDomain = "smith.langchain.com"

func (l LangSmithAttributes) normalized() LangSmithAttributes {
	if l == "" {
		return LangSmithAttributesAuto
	}
	return l
}

func langSmithAttributesEnabled(enabled []ExporterConfig) bool {
	switch enabled[0].LangSmithAttrs.normalized() {
	case LangSmithAttributesOn:
		return true
	case LangSmithAttributesOff:
		return false
	}
	return slices.ContainsFunc(enabled, func(c ExporterConfig) bool { return isLangSmithEndpoint(c.Endpoint) })
}

func isLangSmithEndpoint(endpoint string) bool {
	host := endpointHostname(endpoint)
	return host == langSmithHostDomain || strings.HasSuffix(host, "."+langSmithHostDomain)
}

func endpointHostname(endpoint string) string {
	endpoint = strings.TrimSpace(endpoint)
	if !strings.Contains(endpoint, "://") {
		endpoint = "//" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}
