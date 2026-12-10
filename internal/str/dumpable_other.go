// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

//go:build !linux

package str

func DisableProcessInspection() error {
	return nil
}
