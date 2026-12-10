// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

const inviteOnlyMarkerEmail = "invite-only@placeholder.invalid"

const (
	realInvitee    = `user_email <> '` + inviteOnlyMarkerEmail + `'`
	realInviteeSLU = `slu.user_email <> '` + inviteOnlyMarkerEmail + `'`
)

var ErrReservedInviteeEmail = errors.New("this address is reserved and cannot be invited")

func IsReservedInviteeEmail(email string) bool {
	return strings.EqualFold(strings.TrimSpace(email), inviteOnlyMarkerEmail)
}

func syncInviteOnlyMarker(ctx context.Context, q dbutil.Querier, shareID string) error {
	if _, err := q.ExecContext(ctx,
		`DELETE FROM shared_link_users
		 WHERE share_id = ? AND user_email = ?
		   AND NOT EXISTS (SELECT 1 FROM shared_links sl WHERE sl.share_id = ? AND sl.general_access = ?)`,
		shareID, inviteOnlyMarkerEmail, shareID, GeneralAccessInvited); err != nil {
		return fmt.Errorf("remove the invite-only placeholder of %s: %w", shareID, err)
	}
	if _, err := q.ExecContext(ctx,
		`INSERT INTO shared_link_users (id, share_id, user_email, access_level, added_at, added_by_user_id)
		 SELECT ?, sl.share_id, ?, ?, 0, sl.user_id
		   FROM shared_links sl
		  WHERE sl.share_id = ? AND sl.general_access = ?
		 ON CONFLICT (share_id, user_email) DO NOTHING`,
		idgen.New(), inviteOnlyMarkerEmail, accessLevelViewer, shareID, GeneralAccessInvited); err != nil {
		return fmt.Errorf("write the invite-only placeholder of %s: %w", shareID, err)
	}
	return nil
}

const accessLevelViewer = "resource_viewer"
