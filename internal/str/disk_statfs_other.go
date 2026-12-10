// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

//go:build !linux && !darwin

package str

import "io/fs"

func workDiskFree(string) (diskFree, bool) { return diskFree{}, false }

func allocatedDiskBytes(info fs.FileInfo) (int64, diskInode) {
	return apparentDiskBytes(info), diskInode{}
}
