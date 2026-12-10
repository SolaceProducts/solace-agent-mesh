// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChatOAuthRepo_CodeTakenOnceAndOnlyByItsGateway(t *testing.T) {
	repo := NewChatOAuthRepo(TestDB(t))
	ctx := context.Background()
	now := time.Now().UnixMilli()
	require.NoError(t, repo.PutCode(ctx, "gw-1", "h1", "sealed", now+60_000, now))

	_, ok, err := repo.TakeCode(ctx, "gw-2", "h1", now)
	require.NoError(t, err)
	assert.False(t, ok, "another gateway cannot take it")

	data, ok, err := repo.TakeCode(ctx, "gw-1", "h1", now)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "sealed", data)

	_, ok, err = repo.TakeCode(ctx, "gw-1", "h1", now)
	require.NoError(t, err)
	assert.False(t, ok, "second take finds nothing")
}

func TestChatOAuthRepo_ExpiredRecordsReadAsAbsent(t *testing.T) {
	repo := NewChatOAuthRepo(TestDB(t))
	ctx := context.Background()
	now := time.Now().UnixMilli()
	require.NoError(t, repo.PutCode(ctx, "gw", "c", "x", now-1, now-100))
	require.NoError(t, repo.PutRefresh(ctx, "gw", "r", "fam", "x", now-1, now-100))

	_, ok, _ := repo.TakeCode(ctx, "gw", "c", now)
	assert.False(t, ok)
	_, ok, _ = repo.GetRefresh(ctx, "gw", "r", now)
	assert.False(t, ok)
	rotated, err := repo.RotateRefresh(ctx, "gw", "r", "r2", "y", now+1000, now)
	require.NoError(t, err)
	assert.False(t, rotated)
}

func TestChatOAuthRepo_RotateReplacesTheOldMappingOnce(t *testing.T) {
	repo := NewChatOAuthRepo(TestDB(t))
	ctx := context.Background()
	now := time.Now().UnixMilli()
	require.NoError(t, repo.PutRefresh(ctx, "gw", "old", "fam", "v1", now+60_000, now))

	rotated, err := repo.RotateRefresh(ctx, "gw", "old", "new", "v2", now+60_000, now)
	require.NoError(t, err)
	assert.True(t, rotated)

	_, ok, _ := repo.GetRefresh(ctx, "gw", "old", now)
	assert.False(t, ok)
	data, ok, _ := repo.GetRefresh(ctx, "gw", "new", now)
	assert.True(t, ok)
	assert.Equal(t, "v2", data)

	rotated, err = repo.RotateRefresh(ctx, "gw", "old", "new2", "v3", now+60_000, now)
	require.NoError(t, err)
	assert.False(t, rotated, "the old token cannot rotate twice")
	_, ok, _ = repo.GetRefresh(ctx, "gw", "new2", now)
	assert.False(t, ok)
}

func TestChatOAuthRepo_DeleteExpiredKeepsLiveRows(t *testing.T) {
	db := TestDB(t)
	repo := NewChatOAuthRepo(db)
	ctx := context.Background()
	now := time.Now().UnixMilli()
	require.NoError(t, repo.PutCode(ctx, "gw", "old", "x", now-1, now))
	require.NoError(t, repo.PutCode(ctx, "gw", "live", "x", now+60_000, now))
	require.NoError(t, repo.DeleteExpired(ctx, now))

	var n int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_oauth_code`).Scan(&n))
	assert.Equal(t, 1, n)
}

func TestChatOAuthRepo_ErrorsOnAClosedDatabase(t *testing.T) {
	db := TestDB(t)
	repo := NewChatOAuthRepo(db)
	require.NoError(t, db.Close())
	ctx := context.Background()
	assert.Error(t, repo.PutCode(ctx, "gw", "h", "x", 1, 1))
	_, _, err := repo.TakeCode(ctx, "gw", "h", 1)
	assert.Error(t, err)
	_, err = repo.RotateRefresh(ctx, "gw", "a", "b", "x", 1, 1)
	assert.Error(t, err)
	_, err = repo.RevokeReplayedFamily(ctx, "gw", "a")
	assert.Error(t, err)
}

func TestChatOAuthRepo_ReplayRevokesOnlyTheUsedTokensFamily(t *testing.T) {
	repo := NewChatOAuthRepo(TestDB(t))
	ctx := context.Background()
	now := time.Now().UnixMilli()
	require.NoError(t, repo.PutRefresh(ctx, "gw", "a1", "fam-a", "v", now+60_000, now))
	require.NoError(t, repo.PutRefresh(ctx, "gw", "b1", "fam-b", "v", now+60_000, now))
	rotated, err := repo.RotateRefresh(ctx, "gw", "a1", "a2", "v", now+60_000, now)
	require.NoError(t, err)
	require.True(t, rotated)

	for _, tc := range []struct {
		hash        string
		wantRevoked bool
	}{
		{"a2", false},
		{"unknown", false},
		{"a1", true},
		{"a1", false},
	} {
		revoked, err := repo.RevokeReplayedFamily(ctx, "gw", tc.hash)
		require.NoError(t, err)
		assert.Equal(t, tc.wantRevoked, revoked, "RevokeReplayedFamily(%s)", tc.hash)
	}
	_, ok, _ := repo.GetRefresh(ctx, "gw", "a2", now)
	assert.False(t, ok, "the replayed token's successor is revoked")
	_, ok, _ = repo.GetRefresh(ctx, "gw", "b1", now)
	assert.True(t, ok, "another family is untouched")
}

func TestChatOAuthRepo_ReplayRevokesATokenRotatedInMidRevoke(t *testing.T) {
	_ = TestSQLiteDBURL(t)
	db := TestDB(t)
	repo := NewChatOAuthRepo(db)
	ctx := context.Background()
	now := time.Now().UnixMilli()
	require.NoError(t, repo.PutRefresh(ctx, "gw", "a1", "fam-a", "v", now+60_000, now))
	rotated, err := repo.RotateRefresh(ctx, "gw", "a1", "a2", "v", now+60_000, now)
	require.NoError(t, err)
	require.True(t, rotated)
	_, err = db.ExecContext(ctx, `CREATE TRIGGER rotate_during_revoke AFTER DELETE ON chat_oauth_refresh WHEN OLD.token_hash = 'a2'
BEGIN
	INSERT INTO chat_oauth_refresh (token_hash, gateway_id, family_id, data, expires_at, created_time)
	VALUES ('a3', OLD.gateway_id, OLD.family_id, OLD.data, OLD.expires_at, OLD.created_time);
END`)
	require.NoError(t, err)

	revoked, err := repo.RevokeReplayedFamily(ctx, "gw", "a1")
	require.NoError(t, err)
	require.True(t, revoked)

	_, ok, err := repo.GetRefresh(ctx, "gw", "a3", now)
	require.NoError(t, err)
	assert.False(t, ok, "GetRefresh(a3) after RevokeReplayedFamily(a1): a token rotated in during the first delete is still live")
}
