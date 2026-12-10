// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package apiv2

import (
	"cmp"
	"net/http"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/runas"
)

func runAsRefusal(err error) error {
	if refused, ok := runas.Refusal(err); ok {
		return &CallerError{Status: http.StatusForbidden, Message: refused.Message, Cause: err}
	}
	if unavailable, ok := runas.Unavailable(err); ok {
		return &CallerError{Status: http.StatusServiceUnavailable, Message: unavailable.Message, Cause: cmp.Or(unavailable.Cause, err)}
	}
	return err
}
