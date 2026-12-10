// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/httputil"
)

func chatPlatformSection(channel string) string {
	name, ok := httputil.ChatPlatformName(channel)
	if !ok {
		return ""
	}
	return "## Chat Platform\n\nThe user is talking to you through " + name +
		". When you describe how to do something in the chat app, describe it for " + name +
		", unless they ask about another app."
}

func userFacingChannel(userProps a2a.UserProperties) string {
	if userProps.CallDepth > 0 || userProps.IsPeerCall() {
		return ""
	}
	return userProps.Channel
}
