// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tool

import (
	"sync"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/taxonomy"
)

var knownErrorCodes = sync.OnceValue(func() map[string]struct{} {
	codes := map[string]struct{}{}
	for _, c := range taxonomy.RuntimeErrorCodes {
		codes[c] = struct{}{}
	}
	for _, c := range taxonomy.ToolFailureCodes {
		codes[c] = struct{}{}
	}
	for _, c := range remotetool.AllErrorCodes() {
		codes[string(c)] = struct{}{}
	}
	for _, class := range taxonomy.DispatchErrorClasses {
		codes[DispatchErrorCode(class)] = struct{}{}
	}
	for _, refusal := range AllApprovalRefusals() {
		codes[HILRefusalErrorCode(refusal)] = struct{}{}
	}
	return codes
})

func IsKnownErrorCode(code string) bool {
	_, ok := knownErrorCodes()[code]
	return ok
}
