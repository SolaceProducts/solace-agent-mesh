// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package awe

import "github.com/SolaceProducts/solace-agent-mesh/internal/proxy"

var _ interface {
	Replacer
	FirstCardWaiter
} = (*proxy.ProxyInstance)(nil)
