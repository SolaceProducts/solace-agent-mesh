// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package a2a

import "testing"

func TestTheProjectFramingWireTextIsFixed(t *testing.T) {
	t.Parallel()
	if ProjectFramingPrefix != "You are working in the project workspace:" {
		t.Errorf("ProjectFramingPrefix = %q", ProjectFramingPrefix)
	}
	if ProjectQueryMarker != "\n\nUSER QUERY:\n" {
		t.Errorf("ProjectQueryMarker = %q", ProjectQueryMarker)
	}
}
