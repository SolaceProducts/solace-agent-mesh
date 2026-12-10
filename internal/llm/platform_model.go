// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package llm

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
)

var ErrPlatformModelReadsServer = errors.New("a model saved on the platform cannot read the server's environment or a vault")

var errVertexLocation = errors.New("vertex_location must be a Google Cloud location name, such as us-central1")

var vertexLocationPattern = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

func refusePlatformModelServerReads(cfg BifrostConfig) error {
	if !cfg.PlatformManaged {
		return nil
	}
	if IsSecretReference(cfg.BaseURL) {
		return fmt.Errorf("%w: api_base", ErrPlatformModelReadsServer)
	}
	if IsSecretReference(cfg.CACertPEM) {
		return fmt.Errorf("%w: api_ca_cert", ErrPlatformModelReadsServer)
	}
	providerConfig := normalizeForJSON(cfg.ProviderConfig)
	for _, key := range slices.Sorted(maps.Keys(providerConfig)) {
		if path, found := findSecretReference(key, providerConfig[key]); found {
			return fmt.Errorf("%w: %s", ErrPlatformModelReadsServer, path)
		}
	}
	return nil
}

func (c BifrostConfig) serverKeyEnv(provider string) string {
	if c.PlatformManaged {
		return ""
	}
	return defaultAPIKeyEnv(provider)
}

func checkVertexLocation(location string) error {
	if location != "" && !vertexLocationPattern.MatchString(location) {
		return errVertexLocation
	}
	return nil
}
