// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package llm

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/maximhq/bifrost/core/schemas"
)

const vertexCredentialsKey = "vertex_credentials"

var secretVarFieldNames = []string{"value", "ref", "type", "env_var", "from_env"}

func IsSecretReference(value any) bool {
	switch v := value.(type) {
	case string:
		return schemas.IsSecretRef(strings.TrimSpace(v))
	case map[string]any:
		fields := secretVarScalarFields(v)
		if len(fields) == 0 {
			return false
		}
		data, err := json.Marshal(fields)
		return err == nil && schemas.IsSecretRef(string(data))
	}
	return false
}

func IsSecretVarObject(object map[string]any) bool {
	for key := range object {
		if isSecretVarFieldName(key) && !strings.EqualFold(key, "type") {
			return true
		}
	}
	return false
}

func IsVertexCredentialKey(key string) bool {
	return strings.EqualFold(key, vertexCredentialsKey) || strings.EqualFold(key, vertexKeyRename[vertexCredentialsKey])
}

func secretVarScalarFields(object map[string]any) map[string]any {
	fields := make(map[string]any)
	for key, field := range object {
		if !isSecretVarFieldName(key) {
			continue
		}
		switch field.(type) {
		case map[string]any, []any:
			continue
		}
		fields[key] = field
	}
	return fields
}

func isSecretVarFieldName(key string) bool {
	return slices.ContainsFunc(secretVarFieldNames, func(name string) bool { return strings.EqualFold(key, name) })
}

func findSecretReference(path string, value any) (string, bool) {
	if IsSecretReference(value) {
		return path, true
	}
	switch v := value.(type) {
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(v)) {
			if found, ok := findSecretReference(path+"."+key, v[key]); ok {
				return found, true
			}
		}
	case []any:
		for i, child := range v {
			if found, ok := findSecretReference(fmt.Sprintf("%s[%d]", path, i), child); ok {
				return found, true
			}
		}
	}
	return "", false
}
