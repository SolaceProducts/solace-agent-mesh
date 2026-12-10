// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

var ErrSettingNotBool = errors.New("the stored platform setting is not a boolean")

type PlatformSetting struct {
	Key         string  `db:"key"`
	BoolValue   *bool   `db:"bool_value"`
	IntValue    *int64  `db:"int_value"`
	TextValue   *string `db:"text_value"`
	CreatedBy   string  `db:"created_by"`
	UpdatedBy   string  `db:"updated_by"`
	CreatedTime int64   `db:"created_time"`
	UpdatedTime int64   `db:"updated_time"`
}

func (s *PlatformSetting) Bool() (bool, error) {
	if s.BoolValue == nil {
		return false, fmt.Errorf("%w: %q", ErrSettingNotBool, s.Key)
	}
	return *s.BoolValue, nil
}

const platformSettingColumns = `key, bool_value, int_value, text_value, created_by, updated_by, created_time, updated_time`

var platformSettingValueColumns = []string{"bool_value", "int_value", "text_value", "updated_by", "updated_time"}

type PlatformSettingsRepo struct {
	db  *DB
	now func() time.Time
}

func NewPlatformSettingsRepo(db *DB, now func() time.Time) *PlatformSettingsRepo {
	return &PlatformSettingsRepo{db: db, now: now}
}

func (r *PlatformSettingsRepo) Get(ctx context.Context, key string) (*PlatformSetting, error) {
	row, err := dbutil.QueryRow[PlatformSetting](ctx, r.db,
		`SELECT `+platformSettingColumns+` FROM platform_settings WHERE key = ?`, key)
	if err != nil {
		return nil, fmt.Errorf("get platform setting %q: %w", key, err)
	}
	return row, nil
}

func (r *PlatformSettingsRepo) UpsertBool(ctx context.Context, key string, value bool, actor string) (*PlatformSetting, error) {
	now := r.now().UnixMilli()
	insertSQL := `INSERT INTO platform_settings (` + platformSettingColumns + `) VALUES (?, ?, NULL, NULL, ?, ?, ?, ?)`
	upsertSQL := dbutil.UpsertSQL(r.db.Dialect(), insertSQL, "key", platformSettingValueColumns) +
		` RETURNING ` + platformSettingColumns
	row, err := dbutil.QueryRow[PlatformSetting](ctx, r.db, upsertSQL, key, value, actor, actor, now, now)
	if err != nil {
		return nil, fmt.Errorf("upsert platform setting %q: %w", key, err)
	}
	return row, nil
}
