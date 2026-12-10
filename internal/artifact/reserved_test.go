// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package artifact

import "testing"

func TestCheckReservedAppNameRefusesOnlyTheReservedKeySegment(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		wantErr bool
	}{
		{"_sam", true},
		{"team/_sam", true},
		{"_sam/ws", true},
		{"./_sam/ws", true},
		{"team/_sam/ws", false},
		{"_samples", false},
		{"/_samantha", false},
		{"_sa", false},
		{"sam", false},
		{"my_sam", false},
		{"ws", false},
		{"", false},
	}
	for _, tt := range tests {
		if err := CheckReservedAppName(tt.name); (err != nil) != tt.wantErr {
			t.Errorf("CheckReservedAppName(%q) error = %v, want error %v", tt.name, err, tt.wantErr)
		}
	}
}
