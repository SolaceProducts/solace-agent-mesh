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

const inviteeAddedSinceGeneralAccessSet = `EXISTS (SELECT 1 FROM shared_link_users
	 WHERE shared_link_users.share_id = shared_links.share_id AND ` + realInvitee + `
	   AND shared_link_users.recorded_at IS NULL
	   AND shared_link_users.added_at > COALESCE(shared_links.general_access_set_at, 0))`

const effectiveGeneralAccess = `COALESCE(CASE WHEN general_access = '` + GeneralAccessOrganization + `' AND ` + inviteeAddedSinceGeneralAccessSet + `
	 THEN '` + GeneralAccessInvited + `' ELSE general_access END, ` + previousReleaseGeneralAccess + `)`

func settleGeneralAccess(ctx context.Context, q dbutil.Querier, shareID string, now int64) error {
	if _, err := q.ExecContext(ctx,
		`UPDATE shared_links SET general_access = ?
		 WHERE share_id = ? AND general_access = ? AND `+inviteeAddedSinceGeneralAccessSet,
		GeneralAccessInvited, shareID, GeneralAccessOrganization); err != nil {
		return fmt.Errorf("settle the general access of %s: %w", shareID, err)
	}
	if _, err := q.ExecContext(ctx,
		`UPDATE shared_links SET general_access_set_at = ?
		 WHERE share_id = ? AND general_access = ? AND COALESCE(general_access_set_at, 0) < ?`,
		now, shareID, GeneralAccessOrganization, now); err != nil {
		return fmt.Errorf("stamp the general access of %s: %w", shareID, err)
	}
	if _, err := q.ExecContext(ctx,
		`UPDATE shared_link_users SET recorded_at = added_at WHERE share_id = ? AND recorded_at IS NULL AND `+realInvitee,
		shareID); err != nil {
		return fmt.Errorf("record the invitees of %s: %w", shareID, err)
	}
	return nil
}

func (r *SharedLinkUserRepo) writeInvitee(ctx context.Context, shareID string, now int64, query string, args ...any) (int64, error) {
	var affected int64
	err := r.db.WithTx(ctx, func(tx *dbutil.Tx) error {
		if err := settleGeneralAccess(ctx, tx, shareID, now); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		affected, err = res.RowsAffected()
		if err != nil {
			return err
		}
		return syncInviteOnlyMarker(ctx, tx, shareID)
	})
	return affected, err
}
