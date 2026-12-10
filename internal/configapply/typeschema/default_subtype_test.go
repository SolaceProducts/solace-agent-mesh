// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package typeschema

import "testing"

func TestDefaultSubtypeSkipsOnlySubtypesWithTheirOwnFeatureFlag(t *testing.T) {
	t.Parallel()
	tests := []struct {
		connType string
		names    []string
		want     string
	}{
		{connType: "mcp", names: []string{"aws_context", "remote"}, want: "remote"},
		{connType: "document_db", names: []string{"dynamodb", "mongodb"}, want: "dynamodb"},
		{connType: "sql", names: []string{"mysql", "postgres"}, want: "mysql"},
	}
	for _, tc := range tests {
		if got := defaultSubtype(tc.connType, tc.names); got != tc.want {
			t.Errorf("defaultSubtype(%q, %v) = %q, want %q", tc.connType, tc.names, got, tc.want)
		}
	}
}
