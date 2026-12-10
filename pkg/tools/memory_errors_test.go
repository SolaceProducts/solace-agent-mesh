// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tools

import (
	"fmt"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/taxonomy"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func TestMemorySaveErrorsForProjectOwnershipAndProposalCap(t *testing.T) {
	t.Parallel()
	cases := []struct {
		err  error
		code string
	}{
		{agentmemory.ErrNotYourNote, taxonomy.ToolFailurePermissionDenied},
		{fmt.Errorf("wrapped: %w", agentmemory.ErrTooManyProposals), taxonomy.ToolFailureInvalidQuery},
	}
	for _, c := range cases {
		res, err := memorySaveError(c.err)
		if err != nil || res.Status != tool.StatusError || res.ErrorCode != c.code {
			t.Errorf("memorySaveError(%v) = %+v, %v; want a tool error with code %s", c.err, res, err, c.code)
		}
	}
}
