// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import "golang.org/x/sys/unix"

func statfsBlockSize(st *unix.Statfs_t) int64 {
	if st.Frsize > 0 {
		return widenBlockSize(st.Frsize)
	}
	return widenBlockSize(st.Bsize)
}

func widenBlockSize[T int32 | int64](size T) int64 {
	return int64(size)
}
