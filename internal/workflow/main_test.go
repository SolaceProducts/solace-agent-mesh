// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"os"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
)

func TestMain(m *testing.M) {
	for _, key := range []string{
		features.KeyWorkflowDecisionNode,
		features.KeyWorkflowToolApprovalEnforcement,
		features.KeyDecisionMediaInput,
	} {
		if err := os.Unsetenv(features.EnvVarName(key)); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}
