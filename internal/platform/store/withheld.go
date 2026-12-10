// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

type OwnAgentViewer struct {
	SeesAll            bool
	UserID             string
	ReadableLiveAgents []string
}

type agentSQLHooks struct {
	notHidden  func(agentIDColumn string) (condition string, args []any)
	visibleTo  func(agentIDColumn string, viewer OwnAgentViewer) (condition string, args []any, err error)
	ownedCount func(agentIDColumn string, liveAgentOwned bool) (condition string, args []any)
}

var withheldAgentSQL = agentSQLHooks{
	notHidden: func(string) (string, []any) { return "", nil },
	visibleTo: func(string, OwnAgentViewer) (string, []any, error) { return "", nil, nil },
	ownedCount: func(_ string, liveAgentOwned bool) (string, []any) {
		if liveAgentOwned {
			return "1 = 0", nil
		}
		return "", nil
	},
}

func andCondition(condition string) string {
	if condition == "" {
		return ""
	}
	return " AND " + condition
}
