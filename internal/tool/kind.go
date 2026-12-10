// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tool

type Kind string

const (
	KindBuiltin   Kind = "builtin"
	KindFunction  Kind = "function"
	KindMCP       Kind = "mcp"
	KindOpenAPI   Kind = "openapi"
	KindPeerAgent Kind = "peer_agent"
	KindWorkflow  Kind = "workflow"
)

type KindReporter interface {
	ToolKind() Kind
}

func KindOf(t Tool) Kind {
	if r, ok := t.(KindReporter); ok {
		return r.ToolKind()
	}
	return KindBuiltin
}
