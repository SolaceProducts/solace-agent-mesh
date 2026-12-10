// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tlsutil

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

const MaxCAFileBytes = 1 << 20

var (
	ErrCAFileNotRegular = errors.New("not a regular file")
	ErrCAFileTooLarge   = fmt.Errorf("larger than %d bytes", MaxCAFileBytes)
)

func ReadCAFile(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrCAFileNotRegular
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxCAFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxCAFileBytes {
		return nil, ErrCAFileTooLarge
	}
	return data, nil
}
