// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package apiv2

import entplatform "github.com/SolaceProducts/solace-agent-mesh/internal/platform/admin"

const redactedSentinel = "<REDACTED>"

func redactModelAuthConfig(stored map[string]any) map[string]any {
	out := make(map[string]any, len(stored))
	authType, _ := stored["type"].(string)
	for k, v := range stored {
		switch {
		case v == nil && k != "type":
			out[k] = nil
		case k == "type" && isString(v):
			out[k] = v
		case entplatform.ModelAuthValueHidden(authType, k, v):
			out[k] = redactedSentinel
		default:
			out[k] = v
		}
	}
	return out
}

func isString(v any) bool {
	_, ok := v.(string)
	return ok
}
