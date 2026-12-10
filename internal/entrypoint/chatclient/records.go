// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatclient

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/atrest"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

type RecordRepo interface {
	PutCode(ctx context.Context, gatewayID, codeHash, data string, expiresAt, now int64) error
	TakeCode(ctx context.Context, gatewayID, codeHash string, now int64) (string, bool, error)
	PutRefresh(ctx context.Context, gatewayID, tokenHash, familyID, data string, expiresAt, now int64) error
	GetRefresh(ctx context.Context, gatewayID, tokenHash string, now int64) (string, bool, error)
	RotateRefresh(ctx context.Context, gatewayID, oldHash, newHash, data string, expiresAt, now int64) (bool, error)
	RevokeReplayedFamily(ctx context.Context, gatewayID, tokenHash string) (bool, error)
}

type Code struct {
	ClientID        string
	RedirectURI     string
	CodeChallenge   string
	AccessToken     string
	AccessExpiresAt time.Time
	IDPRefreshToken string
	Subject         string
}

type Refresh struct {
	ClientID        string
	IDPRefreshToken string
	Subject         string
}

type Records struct {
	repo      RecordRepo
	box       *atrest.Box
	gatewayID string
	logger    *slog.Logger
}

func NewRecords(repo RecordRepo, box *atrest.Box, gatewayID string, logger *slog.Logger) *Records {
	return &Records{repo: repo, box: box, gatewayID: gatewayID, logger: logger}
}

func (r *Records) PutCode(ctx context.Context, code string, c Code, ttl time.Duration) error {
	data, expires, now, err := r.seal(c, ttl)
	if err != nil {
		return err
	}
	return r.repo.PutCode(ctx, r.gatewayID, atrest.Hash(code), data, expires, now)
}

func (r *Records) TakeCode(ctx context.Context, code string) (*Code, error) {
	data, ok, err := r.repo.TakeCode(ctx, r.gatewayID, atrest.Hash(code), time.Now().UnixMilli())
	return open[Code](r, data, ok, err)
}

func (r *Records) PutRefresh(ctx context.Context, token string, e Refresh, ttl time.Duration) error {
	data, expires, now, err := r.seal(e, ttl)
	if err != nil {
		return err
	}
	return r.repo.PutRefresh(ctx, r.gatewayID, atrest.Hash(token), idgen.New(), data, expires, now)
}

func (r *Records) GetRefresh(ctx context.Context, token string) (*Refresh, error) {
	data, ok, err := r.repo.GetRefresh(ctx, r.gatewayID, atrest.Hash(token), time.Now().UnixMilli())
	return open[Refresh](r, data, ok, err)
}

func (r *Records) RotateRefresh(ctx context.Context, oldToken, newToken string, e Refresh, ttl time.Duration) (bool, error) {
	data, expires, now, err := r.seal(e, ttl)
	if err != nil {
		return false, err
	}
	return r.repo.RotateRefresh(ctx, r.gatewayID, atrest.Hash(oldToken), atrest.Hash(newToken), data, expires, now)
}

func (r *Records) RevokeReplayedFamily(ctx context.Context, token string) (bool, error) {
	return r.repo.RevokeReplayedFamily(ctx, r.gatewayID, atrest.Hash(token))
}

func (r *Records) seal(v any, ttl time.Duration) (data string, expiresAt, now int64, err error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", 0, 0, fmt.Errorf("marshal record: %w", err)
	}
	sealed, err := r.box.Seal(b)
	if err != nil {
		return "", 0, 0, err
	}
	created := time.Now()
	return sealed, created.Add(ttl).UnixMilli(), created.UnixMilli(), nil
}

func open[T any](r *Records, sealed string, found bool, err error) (*T, error) {
	if err != nil || !found {
		return nil, err
	}
	b, err := r.box.Open(sealed)
	if err != nil {
		r.logger.Warn("chat OAuth record cannot be opened, treating it as absent", "error", err)
		return nil, nil
	}
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		r.logger.Warn("chat OAuth record is malformed, treating it as absent", "error", err)
		return nil, nil
	}
	return &v, nil
}
