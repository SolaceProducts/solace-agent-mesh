// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package main

import (
	"errors"
	"syscall"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	sdk "github.com/SolaceProducts/solace-agent-mesh/pkg/samtoolsdk"
)

func writeFailure(err error, message string) *sdk.Result {
	if errors.Is(err, syscall.ENOSPC) {
		return sdk.Error(remotetool.VolumeDiskFullMessage, sdk.WithErrorCode(string(remotetool.ErrVolumeError)))
	}
	return sdk.Error(message)
}
