// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package toolinit

import "testing"

func STRToolNamesForTest(t *testing.T) map[string]bool { return strToolNames(t) }

type STRPackageManifestForTest = strPackageManifest
