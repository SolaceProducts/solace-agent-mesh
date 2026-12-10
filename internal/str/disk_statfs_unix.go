// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

//go:build linux || darwin

package str

import (
	"io/fs"
	"math"
	"syscall"

	"golang.org/x/sys/unix"
)

func workDiskFree(dir string) (diskFree, bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return diskFree{}, false
	}
	blockSize := statfsBlockSize(&st)
	if blockSize <= 0 {
		return diskFree{}, false
	}
	return diskFree{bytes: blocksToBytes(st.Bavail, blockSize), total: blocksToBytes(st.Blocks, blockSize), inodes: int64(min(st.Ffree, uint64(math.MaxInt64))), inodesKnown: st.Files > 0}, true
}

func blocksToBytes(blocks uint64, blockSize int64) int64 {
	return int64(min(blocks, uint64(math.MaxInt64/blockSize))) * blockSize
}

func allocatedDiskBytes(info fs.FileInfo) (int64, diskInode) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return apparentDiskBytes(info), diskInode{}
	}
	var inode diskInode
	if st.Nlink > 1 && !info.IsDir() {
		inode = diskInode{device: deviceNumber(st.Dev), number: st.Ino}
	}
	return max(st.Blocks, 0) * 512, inode
}

func deviceNumber[T ~int32 | ~uint64](dev T) uint64 {
	return uint64(dev)
}
