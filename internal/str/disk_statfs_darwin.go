// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import "golang.org/x/sys/unix"

func statfsBlockSize(st *unix.Statfs_t) int64 {
	return int64(st.Bsize)
}
