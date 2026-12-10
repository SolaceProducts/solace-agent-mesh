// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package mcp

func UsesAWSSigV4(raw map[string]any) bool {
	connParams, _ := raw["connection_params"].(map[string]any)
	auth, _ := connParams["auth"].(map[string]any)
	return auth["type"] == AuthTypeAWSSigV4
}
