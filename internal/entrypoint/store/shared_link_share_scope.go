// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"fmt"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

const (
	ShareScopePrivate      = "private"
	ShareScopeInvited      = "invited"
	ShareScopeOrganization = "organization"
)

type SessionShareScope struct {
	SessionID   string `db:"session_id"`
	OwnerUserID string `db:"user_id"`
	ShareScope  string `db:"share_scope"`
}

const shareScopeExpression = `CASE
		WHEN ` + effectiveGeneralAccess + ` = '` + GeneralAccessOrganization + `' THEN '` + ShareScopeOrganization + `'
		WHEN EXISTS (SELECT 1 FROM shared_link_users u WHERE u.share_id = shared_links.share_id AND u.` + realInvitee + `) THEN '` + ShareScopeInvited + `'
		ELSE '` + ShareScopePrivate + `'
	END`

func (r *SharedLinkRepo) ShareScopesForSessions(ctx context.Context, sessionIDs []string) ([]*SessionShareScope, error) {
	if len(sessionIDs) == 0 {
		return nil, nil
	}
	ph, args, err := dbutil.InClause(sessionIDs)
	if err != nil {
		return nil, fmt.Errorf("SharedLinkRepo.ShareScopesForSessions: %w", err)
	}
	query := fmt.Sprintf(
		`SELECT session_id, user_id, %s AS share_scope
		 FROM shared_links WHERE session_id IN (%s) AND deleted_at IS NULL`, shareScopeExpression, ph,
	)
	rows, err := dbutil.QueryRowPtrs[SessionShareScope](ctx, r.db, query, args...)
	if err != nil {
		return nil, fmt.Errorf("SharedLinkRepo.ShareScopesForSessions: %w", err)
	}
	return rows, nil
}
