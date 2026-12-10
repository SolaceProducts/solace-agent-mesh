// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"

	platpkg "github.com/SolaceProducts/solace-agent-mesh/internal/platform"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

const (
	fieldAuthConfig  = "authConfig"
	fieldModelParams = "modelParams"

	msgStoredModelCredentialsBound = "Agent Mesh sends the saved credentials only to the model's saved connection endpoint. If you change where or how Agent Mesh connects, such as the API base URL, token URL, region, or TLS settings, enter the credentials again."
	msgProbeRefusedHostRead        = "connection test refused a setting that reads from the server"

	operationTestConnection     = "testConnection"
	operationListProviderModels = "listProviderModels"
)

var (
	modelEndpointKeys = []string{
		"api_base",
		"endpoint",
		"url",
		"endpoints",
		"batch_s3_config",
		"region",
		"aws_region_name",
		"vertex_location",
		"oauth_token_url",
		"oauth_token_url_file",
		"api_ca_cert",
		"oauth_ca_cert",
	}
	modelTLSRelaxingFlags = []string{
		"api_skip_tls_verify",
		"oauth_skip_tls_verify",
		"oauth_allow_insecure_token_url",
	}
)

func ModelDestinationKeys() []string {
	return slices.Concat(modelEndpointKeys, modelTLSRelaxingFlags)
}

type storedModelSecretsCheck struct {
	modelID            string
	operation          string
	savedDestination   map[string]any
	sendingDestination map[string]any
	storedAuth         map[string]any
	sendingAuth        map[string]any
	sentAuth           map[string]any
}

func (c storedModelSecretsCheck) refusal(ctx context.Context, logger *slog.Logger) error {
	changed := changedModelDestination(c.savedDestination, c.sendingDestination)
	if changed == "" || !c.sendsStoredSecret() {
		return nil
	}
	logProbeRefusal(ctx, logger, changed, "modelID", c.modelID, "operation", c.operation)
	return &ValidationError{Message: msgStoredModelCredentialsBound, Field: fieldAuthConfig}
}

func (c storedModelSecretsCheck) sendsStoredSecret() bool {
	storedType, _ := c.storedAuth["type"].(string)
	for key, value := range c.sendingAuth {
		if key == "type" || !authValueSupplied(value) || reflect.DeepEqual(value, c.sentAuth[key]) {
			continue
		}
		if ModelAuthValueHidden(storedType, key, value) {
			return true
		}
	}
	return false
}

func refuseHostReads(ctx context.Context, logger *slog.Logger, authConfig, modelParams map[string]any, saved *store.ModelConfiguration) error {
	var savedAuthConfig, savedModelParams map[string]any
	if saved != nil {
		savedAuthConfig, savedModelParams = parseJSONMap(saved.ModelAuthConfig), parseJSONMap(saved.ModelParams)
	}
	refused := platpkg.RefuseNewModelHostReads(authConfig, modelParams, savedAuthConfig, savedModelParams)
	invalid, ok := errors.AsType[*ValidationError](refused)
	if !ok {
		return refused
	}
	if logger != nil {
		logger.Warn(msgProbeRefusedHostRead, withCallerIdentity(ctx, []any{"keyCount", len(invalid.Details)})...)
	}
	return refused
}

func authValueSupplied(value any) bool {
	_, supplied := probeScalar(value)
	return supplied
}

func changedModelDestination(saved, sending map[string]any) string {
	for _, key := range modelEndpointKeys {
		if endpointText(saved[key]) != endpointText(sending[key]) {
			return key
		}
	}
	for _, key := range modelTLSRelaxingFlags {
		if flagSet(saved[key]) != flagSet(sending[key]) {
			return key
		}
	}
	return destinationKeyInAnotherSpelling(sending)
}

func destinationKeyInAnotherSpelling(sending map[string]any) string {
	for key := range sending {
		for _, guarded := range ModelDestinationKeys() {
			if key != guarded && strings.EqualFold(key, guarded) {
				return key
			}
		}
	}
	return ""
}

func endpointText(value any) string {
	text, _ := probeScalar(value)
	return text
}

func flagSet(value any) bool {
	set, _ := value.(bool)
	return set
}

func (r *SupportedModelsRequest) destination() map[string]any {
	return map[string]any{
		"api_base":        r.APIBase,
		"oauth_token_url": r.TokenURL,
		"aws_region_name": r.AWSRegionName,
		"vertex_location": r.VertexLocation,
	}
}
