// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package main

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	sdk "github.com/SolaceProducts/solace-agent-mesh/pkg/samtoolsdk"
)

func TestWriteFailure_AFullDiskIsAVolumeErrorWithTheFixedMessage(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		err  error
		want *sdk.Result
	}{
		{
			name: "disk full",
			err:  fmt.Errorf("write: %w", &os.PathError{Op: "write", Path: "/workspace/.notes.tmp-1", Err: syscall.ENOSPC}),
			want: &sdk.Result{Status: sdk.StatusError, Message: remotetool.VolumeDiskFullMessage, ErrorCode: string(remotetool.ErrVolumeError)},
		},
		{
			name: "other failure",
			err:  errors.New("permission denied"),
			want: &sdk.Result{Status: sdk.StatusError, Message: "write notes.txt: permission denied"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := writeFailure(tc.err, "write notes.txt: "+tc.err.Error())
			if got.Status != tc.want.Status || got.Message != tc.want.Message || got.ErrorCode != tc.want.ErrorCode {
				t.Errorf("writeFailure(%v) = %+v, want %+v", tc.err, got, tc.want)
			}
		})
	}
}
