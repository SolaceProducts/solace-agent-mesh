// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	platformStateStartWait = 0
	os.Exit(m.Run())
}
