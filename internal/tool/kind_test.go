// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tool_test

import (
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/auth/toolauth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool/authwrap"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool/mcp"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool/openapi"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool/remote"
	"github.com/SolaceProducts/solace-agent-mesh/pkg/tools"
)

func TestKindOfNamesEachToolFamily(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		t    tool.Tool
		want tool.Kind
	}{
		{"a tool that reports no kind is built in", &tools.ListArtifactsTool{}, tool.KindBuiltin},
		{"mcp", &mcp.MCPTool{}, tool.KindMCP},
		{"openapi", &openapi.OpenAPITool{}, tool.KindOpenAPI},
		{"a remote tool runs a custom function", &remote.Tool{}, tool.KindFunction},
		{"an auth wrapper reports its inner tool's kind", authwrap.Wrap(&openapi.OpenAPITool{}, toolauth.NewAuthHandler(&toolauth.AuthConfig{Type: "none"}, nil), nil), tool.KindOpenAPI},
		{"an auth wrapper around a built-in stays built in", authwrap.Wrap(&tools.ListArtifactsTool{}, toolauth.NewAuthHandler(&toolauth.AuthConfig{Type: "none"}, nil), nil), tool.KindBuiltin},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tool.KindOf(tc.t); got != tc.want {
				t.Errorf("KindOf(%T) = %q, want %q", tc.t, got, tc.want)
			}
		})
	}
}
