// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tool

import (
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/taxonomy"
)

func TestIsKnownErrorCodeAcceptsEveryTaxonomyCode(t *testing.T) {
	t.Parallel()
	var want []string
	want = append(want, taxonomy.RuntimeErrorCodes...)
	want = append(want, taxonomy.ToolFailureCodes...)
	for _, c := range remotetool.AllErrorCodes() {
		want = append(want, string(c))
	}
	for _, class := range taxonomy.DispatchErrorClasses {
		want = append(want, DispatchErrorCode(class))
	}
	for _, refusal := range AllApprovalRefusals() {
		want = append(want, HILRefusalErrorCode(refusal))
	}
	want = append(want, ErrorCodeDispatchError)
	for status := 400; status <= 599; status++ {
		want = append(want, HTTPFailureCode(status))
	}
	for _, code := range want {
		if !IsKnownErrorCode(code) {
			t.Errorf("IsKnownErrorCode(%q) = false, want true", code)
		}
	}
}

func TestIsKnownErrorCodeRejectsCodesOutsideTheTaxonomy(t *testing.T) {
	t.Parallel()
	for _, code := range []string{
		"",
		"FILE_NOT_FOUND",
		"user_42_not_found",
		"DISPATCH_",
		"DISPATCH_SOMETHING_ELSE",
		"HIL_",
		"HIL_MADE_UP",
		"auth_required",
		"tool_error",
	} {
		if IsKnownErrorCode(code) {
			t.Errorf("IsKnownErrorCode(%q) = true, want false", code)
		}
	}
}
