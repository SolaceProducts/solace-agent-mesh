// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package remotetool

import "testing"

func TestErrorCodeCallerFault(t *testing.T) {
	t.Parallel()
	for code, want := range map[ErrorCode]bool{
		ErrArtifactNotFound:   true,
		ErrInvalidRequest:     true,
		ErrToolNotFound:       true,
		ErrSandboxFailed:      false,
		ErrInternalError:      false,
		ErrToolExitNonzero:    false,
		ErrToolTimeout:        false,
		ErrToolMemoryExceeded: false,
		ErrToolDiskExceeded:   false,
	} {
		if got := code.CallerFault(); got != want {
			t.Errorf("%s.CallerFault() = %v, want %v", code, got, want)
		}
	}
}
