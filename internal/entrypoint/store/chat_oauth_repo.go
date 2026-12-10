// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

type ChatOAuthRepo struct {
	db *DB
}

func NewChatOAuthRepo(db *DB) *ChatOAuthRepo {
	return &ChatOAuthRepo{db: db}
}

type chatOAuthKind struct {
	table     string
	keyColumn string
}

var chatCodeTable = chatOAuthKind{table: "chat_oauth_code", keyColumn: "code_hash"}

type chatOAuthDataRow struct {
	Data string `db:"data"`
}

func (r *ChatOAuthRepo) PutCode(ctx context.Context, gatewayID, codeHash, data string, expiresAt, now int64) error {
	return r.put(ctx, chatCodeTable, gatewayID, codeHash, data, expiresAt, now)
}

func (r *ChatOAuthRepo) TakeCode(ctx context.Context, gatewayID, codeHash string, now int64) (string, bool, error) {
	return r.take(ctx, chatCodeTable, gatewayID, codeHash, now)
}

func (r *ChatOAuthRepo) PutRefresh(ctx context.Context, gatewayID, tokenHash, familyID, data string, expiresAt, now int64) error {
	if _, err := r.db.ExecContext(ctx,
		`INSERT INTO chat_oauth_refresh (token_hash, gateway_id, family_id, data, expires_at, created_time) VALUES (?, ?, ?, ?, ?, ?)`,
		tokenHash, gatewayID, familyID, data, expiresAt, now); err != nil {
		return fmt.Errorf("ChatOAuthRepo.PutRefresh: %w", err)
	}
	return nil
}

func (r *ChatOAuthRepo) GetRefresh(ctx context.Context, gatewayID, tokenHash string, now int64) (string, bool, error) {
	row, err := dbutil.QueryRow[chatOAuthDataRow](ctx, r.db,
		`SELECT data FROM chat_oauth_refresh WHERE token_hash = ? AND gateway_id = ? AND expires_at > ? AND used_time IS NULL`,
		tokenHash, gatewayID, now)
	if err != nil {
		return "", false, fmt.Errorf("ChatOAuthRepo.GetRefresh: %w", err)
	}
	if row == nil {
		return "", false, nil
	}
	return row.Data, true, nil
}

type chatOAuthFamilyRow struct {
	FamilyID string `db:"family_id"`
}

func (r *ChatOAuthRepo) RotateRefresh(ctx context.Context, gatewayID, oldHash, newHash, data string, expiresAt, now int64) (bool, error) {
	rotated := false
	err := r.db.WithTx(ctx, func(tx *dbutil.Tx) error {
		row, err := dbutil.QueryRow[chatOAuthFamilyRow](ctx, tx,
			`UPDATE chat_oauth_refresh SET used_time = ? WHERE token_hash = ? AND gateway_id = ? AND expires_at > ? AND used_time IS NULL RETURNING family_id`,
			now, oldHash, gatewayID, now)
		if err != nil || row == nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO chat_oauth_refresh (token_hash, gateway_id, family_id, data, expires_at, created_time) VALUES (?, ?, ?, ?, ?, ?)`,
			newHash, gatewayID, row.FamilyID, data, expiresAt, now); err != nil {
			return err
		}
		rotated = true
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("ChatOAuthRepo.RotateRefresh: %w", err)
	}
	return rotated, nil
}

const maxFamilyRevokePasses = 10

const errRevokeReplayedFamily = "ChatOAuthRepo.RevokeReplayedFamily: %w"

var errFamilyStillRotating = errors.New("token family still rotating after every revoke pass")

func (r *ChatOAuthRepo) RevokeReplayedFamily(ctx context.Context, gatewayID, tokenHash string) (bool, error) {
	row, err := dbutil.QueryRow[chatOAuthFamilyRow](ctx, r.db,
		`SELECT family_id FROM chat_oauth_refresh WHERE token_hash = ? AND gateway_id = ? AND used_time IS NOT NULL`,
		tokenHash, gatewayID)
	if err != nil {
		return false, fmt.Errorf(errRevokeReplayedFamily, err)
	}
	if row == nil {
		return false, nil
	}
	for range maxFamilyRevokePasses {
		res, err := r.db.ExecContext(ctx,
			`DELETE FROM chat_oauth_refresh WHERE family_id = ? AND gateway_id = ?`, row.FamilyID, gatewayID)
		if err != nil {
			return false, fmt.Errorf(errRevokeReplayedFamily, err)
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return true, err
		}
	}
	return true, fmt.Errorf(errRevokeReplayedFamily, errFamilyStillRotating)
}

func (r *ChatOAuthRepo) DeleteExpired(ctx context.Context, now int64) error {
	for _, table := range []string{"chat_oauth_code", "chat_oauth_refresh"} {
		if _, err := r.db.ExecContext(ctx, `DELETE FROM `+table+` WHERE expires_at <= ?`, now); err != nil {
			return fmt.Errorf("ChatOAuthRepo.DeleteExpired %s: %w", table, err)
		}
	}
	return nil
}

func (r *ChatOAuthRepo) put(ctx context.Context, kind chatOAuthKind, gatewayID, keyHash, data string, expiresAt, now int64) error {
	if _, err := r.db.ExecContext(ctx,
		`INSERT INTO `+kind.table+` (`+kind.keyColumn+`, gateway_id, data, expires_at, created_time) VALUES (?, ?, ?, ?, ?)`,
		keyHash, gatewayID, data, expiresAt, now); err != nil {
		return fmt.Errorf("ChatOAuthRepo.Put %s: %w", kind.table, err)
	}
	return nil
}

func (r *ChatOAuthRepo) take(ctx context.Context, kind chatOAuthKind, gatewayID, keyHash string, now int64) (string, bool, error) {
	row, err := dbutil.QueryRow[chatOAuthDataRow](ctx, r.db,
		`DELETE FROM `+kind.table+` WHERE `+kind.keyColumn+` = ? AND gateway_id = ? AND expires_at > ? RETURNING data`,
		keyHash, gatewayID, now)
	if err != nil {
		return "", false, fmt.Errorf("ChatOAuthRepo.Take %s: %w", kind.table, err)
	}
	if row == nil {
		return "", false, nil
	}
	return row.Data, true, nil
}
