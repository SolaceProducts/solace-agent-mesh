// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"slices"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/runas"
)

var entrypointTypesWithoutRunAs = []string{"agent_link", "email", "http", "httpsse"}

func TestEveryCreatableEntrypointTypeIsCheckedOrHasNoRunAs(t *testing.T) {
	t.Parallel()
	for entrypointType := range creatableGatewayTypes() {
		t.Run(entrypointType, func(t *testing.T) {
			t.Parallel()
			_, checked := runas.RunAsSetting(entrypointType)
			hasNoRunAs := slices.Contains(entrypointTypesWithoutRunAs, entrypointType)
			if checked == hasNoRunAs {
				t.Errorf("entrypoint type %q: Run As check covers it = %v, listed as having no Run As = %v; exactly one must hold", entrypointType, checked, hasNoRunAs)
			}
		})
	}
}
