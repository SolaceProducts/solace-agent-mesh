// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import "slices"

var retiredBuiltinTools = []string{}

func RetiredBuiltinTools() []string {
	return slices.Clone(retiredBuiltinTools)
}
