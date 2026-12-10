// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/samapp"
)

const (
	authConfigField  = "authConfig"
	modelParamsField = "modelParams"

	serviceAccountCredentialType = "service_account"
	liteLLMVertexCredentialsKey  = "vertex_ai_credentials"
	extraHeadersKey              = "extra_headers"

	hostReadsMessage       = "Agent Mesh does not accept these model settings, which would read from the server: change "
	fileKeyReason          = "Agent Mesh does not accept a key ending in _file in a model's settings."
	secretReferenceReason  = "Agent Mesh does not read a model's settings from the server's environment or a vault."
	vertexCredentialReason = `Agent Mesh accepts only a service-account key here, with "type": "service_account".`
	configFileReference    = "a ${VAR} or vault:// reference, which sam config resolves on your machine"
)

var (
	tokenURLKeys          = []string{"token_url", "oauth_token_url"}
	liteLLMSecretPrefixes = []string{"os.environ/", "oidc/"}
)

type hostRead struct {
	path    string
	value   any
	problem string
}

type hostReadAdvice struct {
	fileKey         func(field, key string) string
	secretReference func(field string) string
}

var (
	apiAdvice        = hostReadAdvice{fileKey: fileKeyProblem, secretReference: secretReferenceProblem}
	configFileAdvice = hostReadAdvice{fileKey: configFileFileKeyProblem, secretReference: configFileSecretReferenceProblem}
)

func RefuseModelHostReads(authConfig, modelParams map[string]any) error {
	return hostReadRefusal(findModelHostReads(authConfig, modelParams, apiAdvice))
}

func RefuseModelHostReadsInConfigFile(authConfig, modelParams map[string]any) error {
	return hostReadRefusal(findModelHostReads(authConfig, modelParams, configFileAdvice))
}

func RefuseNewModelHostReads(authConfig, modelParams, savedAuthConfig, savedModelParams map[string]any) error {
	saved := make(map[string]any)
	for _, read := range findModelHostReads(savedAuthConfig, savedModelParams, apiAdvice) {
		saved[read.path] = read.value
	}
	sentAgain := func(read hostRead) bool {
		savedValue, wasSaved := saved[read.path]
		return wasSaved && reflect.DeepEqual(savedValue, read.value)
	}
	return hostReadRefusal(slices.DeleteFunc(findModelHostReads(authConfig, modelParams, apiAdvice), sentAgain))
}

func WithoutModelHostReads(settings string) string {
	decoded := decodeSettings(settings)
	if decoded == nil {
		return settings
	}
	kept := withoutHostReads(decoded)
	if reflect.DeepEqual(kept, decoded) {
		return settings
	}
	encoded, err := json.Marshal(kept)
	if err != nil {
		return settings
	}
	return string(encoded)
}

func ModelSettingsWithoutHostReads(settings map[string]any) map[string]any {
	if settings == nil {
		return nil
	}
	return withoutHostReads(settings)
}

func ModelHostReadPaths(authConfig, modelParams map[string]any) []string {
	found := findModelHostReads(authConfig, modelParams, apiAdvice)
	paths := make([]string, 0, len(found))
	for _, read := range found {
		paths = append(paths, read.path)
	}
	slices.Sort(paths)
	return paths
}

func WriteModelParamsToRaw(raw, modelParams map[string]any) {
	kept := withoutHostReads(modelParams)
	maps.Copy(raw, kept)
	samapp.WithModelParams(raw, kept)
}

func hostReadRefusal(found []hostRead) error {
	if len(found) == 0 {
		return nil
	}
	details := make(map[string][]string, len(found))
	for _, read := range found {
		details[read.path] = append(details[read.path], read.problem)
	}
	return &ValidationError{
		Message: hostReadsMessage + strings.Join(slices.Sorted(maps.Keys(details)), ", "),
		Details: details,
	}
}

func decodeSettings(text string) map[string]any {
	var settings map[string]any
	if json.Unmarshal([]byte(text), &settings) != nil {
		return nil
	}
	return settings
}

func findModelHostReads(authConfig, modelParams map[string]any, advice hostReadAdvice) []hostRead {
	return append(findHostReads(authConfigField, authConfig, advice), findHostReads(modelParamsField, modelParams, advice)...)
}

func findHostReads(field string, settings map[string]any, advice hostReadAdvice) []hostRead {
	var found []hostRead
	for key, value := range settings {
		path := field + "." + key
		if problem, refused := refusedSetting(field, key, value, advice); refused {
			found = append(found, hostRead{path, value, problem})
			continue
		}
		for _, ref := range secretReferences(path, value, serverSecretTestFor(key)) {
			ref.problem = advice.secretReference(field)
			found = append(found, ref)
		}
	}
	return found
}

func refusedSetting(field, key string, value any, advice hostReadAdvice) (string, bool) {
	switch {
	case value == nil:
		return "", false
	case samapp.IsFileKey(key):
		return advice.fileKey(field, key), true
	case isRefusedVertexCredential(key, value):
		return vertexCredentialReason, true
	case tokenURLTenantReadsServer(key, value):
		return advice.secretReference(field), true
	}
	return "", false
}

func fileKeyProblem(field, key string) string {
	if field == modelParamsField {
		return fileKeyReason + " Remove " + key + " and send the credential in authConfig as the value itself."
	}
	return fileKeyReason + " Send " + strings.TrimSuffix(key, samapp.FileKeySuffix) + " with the value itself."
}

func secretReferenceProblem(field string) string {
	if field == modelParamsField {
		return secretReferenceReason + " Send the value itself, and put a credential in authConfig, not here."
	}
	return secretReferenceReason + " Send the value itself."
}

func configFileFileKeyProblem(field, key string) string {
	if field == modelParamsField {
		return fileKeyReason + " Remove " + key + " and set the credential in authConfig to " + configFileReference + "."
	}
	return fileKeyReason + " Instead, set authConfig." + strings.TrimSuffix(key, samapp.FileKeySuffix) + " to " + configFileReference + "."
}

func configFileSecretReferenceProblem(field string) string {
	if field == modelParamsField {
		return secretReferenceReason + " Write the credential in authConfig as " + configFileReference + "."
	}
	return secretReferenceReason + " Write the value as " + configFileReference + "."
}

func secretReferences(path string, value any, readsSecret func(any) bool) []hostRead {
	if readsSecret(value) {
		return []hostRead{{path: path, value: value}}
	}
	var found []hostRead
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			found = append(found, secretReferences(path+"."+key, child, readsSecret)...)
		}
	case []any:
		for i, child := range v {
			found = append(found, secretReferences(fmt.Sprintf("%s[%d]", path, i), child, readsSecret)...)
		}
	}
	return found
}

func serverSecretTestFor(key string) func(any) bool {
	if key == extraHeadersKey {
		return isLiteLLMSecretReference
	}
	return readsServerSecret
}

func readsServerSecret(value any) bool {
	return isLiteLLMSecretReference(value) || llm.IsSecretReference(value)
}

func isLiteLLMSecretReference(value any) bool {
	text, isText := value.(string)
	if !isText {
		return false
	}
	normalized := strings.ToLower(strings.TrimSpace(text))
	return slices.ContainsFunc(liteLLMSecretPrefixes, func(prefix string) bool { return strings.HasPrefix(normalized, prefix) })
}

func tokenURLTenantReadsServer(key string, value any) bool {
	tokenURL, isText := value.(string)
	if !isText || !slices.Contains(tokenURLKeys, key) {
		return false
	}
	tenant, found := samapp.EntraTenantID(tokenURL)
	return found && readsServerSecret(tenant)
}

func isRefusedVertexCredential(key string, value any) bool {
	if !isVertexCredentialKey(key) || credentialAbsent(value) || readsServerSecret(value) {
		return false
	}
	return !isServiceAccountKey(value)
}

func isVertexCredentialKey(key string) bool {
	return llm.IsVertexCredentialKey(key) || strings.EqualFold(key, liteLLMVertexCredentialsKey)
}

func credentialAbsent(value any) bool {
	text, isText := value.(string)
	return value == nil || isText && (strings.TrimSpace(text) == "" || text == RedactedSentinel)
}

func isServiceAccountKey(value any) bool {
	credential, isObject := value.(map[string]any)
	if text, isText := value.(string); isText {
		isObject = json.Unmarshal([]byte(text), &credential) == nil
	}
	if !isObject || llm.IsSecretVarObject(credential) {
		return false
	}
	types := googleCredentialTypes(credential)
	return len(types) > 0 && !slices.ContainsFunc(types, func(credentialType any) bool {
		return credentialType != serviceAccountCredentialType
	})
}

func googleCredentialTypes(credential map[string]any) []any {
	var types []any
	for key, credentialType := range credential {
		if strings.EqualFold(key, "type") {
			types = append(types, credentialType)
		}
	}
	return types
}

func withoutHostReads(settings map[string]any) map[string]any {
	kept := make(map[string]any, len(settings))
	for key, value := range settings {
		if samapp.IsFileKey(key) {
			continue
		}
		if _, refused := refusedSetting(modelParamsField, key, value, apiAdvice); refused {
			continue
		}
		if keptValue, keep := withoutSecretReferences(value, serverSecretTestFor(key)); keep {
			kept[key] = keptValue
		}
	}
	return kept
}

func withoutSecretReferences(value any, readsSecret func(any) bool) (any, bool) {
	if readsSecret(value) {
		return nil, false
	}
	switch v := value.(type) {
	case map[string]any:
		kept := make(map[string]any, len(v))
		for key, child := range v {
			if keptChild, keep := withoutSecretReferences(child, readsSecret); keep {
				kept[key] = keptChild
			}
		}
		return kept, !emptiedByStripping(len(v), len(kept))
	case []any:
		kept := make([]any, 0, len(v))
		for _, child := range v {
			if keptChild, keep := withoutSecretReferences(child, readsSecret); keep {
				kept = append(kept, keptChild)
			}
		}
		return kept, !emptiedByStripping(len(v), len(kept))
	}
	return value, true
}

func emptiedByStripping(before, after int) bool {
	return before > 0 && after == 0
}
