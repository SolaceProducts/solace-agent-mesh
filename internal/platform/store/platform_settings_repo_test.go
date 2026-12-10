// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

const exampleSettingKey = "example.enabled"

func TestPlatformSettingsRepo_GetOfAKeyWithNoRowIsNilEvenWhenOtherKeysAreStored(t *testing.T) {
	db := TestDB(t)
	repo := NewPlatformSettingsRepo(db, func() time.Time { return time.UnixMilli(1_700_000_000_000) })
	if _, err := repo.UpsertBool(t.Context(), "other.enabled", true, "admin-1"); err != nil {
		t.Fatalf("UpsertBool(other.enabled, true): %v", err)
	}

	got, err := repo.Get(t.Context(), exampleSettingKey)

	if err != nil || got != nil {
		t.Errorf("Get(%s) = %+v, %v, want nil, nil", exampleSettingKey, got, err)
	}
}

func TestPlatformSettingsRepo_ASecondUpsertReplacesTheValueAndKeepsWhoCreatedItAndWhen(t *testing.T) {
	db := TestDB(t)
	clock := time.UnixMilli(1_700_000_000_000)
	repo := NewPlatformSettingsRepo(db, func() time.Time { return clock })
	ctx := t.Context()

	created, err := repo.UpsertBool(ctx, exampleSettingKey, true, "admin-1")
	if err != nil {
		t.Fatalf("first UpsertBool: %v", err)
	}
	wantCreated := PlatformSetting{Key: exampleSettingKey, BoolValue: new(true),
		CreatedBy: "admin-1", UpdatedBy: "admin-1", CreatedTime: 1_700_000_000_000, UpdatedTime: 1_700_000_000_000}
	if diff := cmp.Diff(wantCreated, *created); diff != "" {
		t.Errorf("first UpsertBool mismatch (-want +got):\n%s", diff)
	}

	clock = time.UnixMilli(1_700_000_060_000)
	updated, err := repo.UpsertBool(ctx, exampleSettingKey, false, "admin-2")
	if err != nil {
		t.Fatalf("second UpsertBool: %v", err)
	}
	stored, err := repo.Get(ctx, exampleSettingKey)
	if err != nil {
		t.Fatalf("Get after second UpsertBool: %v", err)
	}

	wantUpdated := PlatformSetting{Key: exampleSettingKey, BoolValue: new(false),
		CreatedBy: "admin-1", UpdatedBy: "admin-2", CreatedTime: 1_700_000_000_000, UpdatedTime: 1_700_000_060_000}
	if diff := cmp.Diff(wantUpdated, *updated); diff != "" {
		t.Errorf("second UpsertBool mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(wantUpdated, *stored); diff != "" {
		t.Errorf("Get after second UpsertBool mismatch (-want +got):\n%s", diff)
	}
}

func TestPlatformSettingsRepo_UpsertBoolOverASettingStoredAsTextKeepsOnlyTheBoolean(t *testing.T) {
	db := TestDB(t)
	repo := NewPlatformSettingsRepo(db, func() time.Time { return time.UnixMilli(1_700_000_000_000) })
	if _, err := db.ExecContext(t.Context(), `INSERT INTO platform_settings (key, text_value) VALUES (?, ?)`, exampleSettingKey, "on"); err != nil {
		t.Fatalf("insert text setting %s: %v", exampleSettingKey, err)
	}

	got, err := repo.UpsertBool(t.Context(), exampleSettingKey, true, "admin-1")

	if err != nil || got.TextValue != nil || got.BoolValue == nil || !*got.BoolValue {
		t.Errorf("UpsertBool(%s, true) over a text value = %+v, %v; want only bool_value true", exampleSettingKey, got, err)
	}
}

func TestPlatformSetting_BoolOfASettingStoredAsTextFails(t *testing.T) {
	t.Parallel()
	setting := PlatformSetting{Key: exampleSettingKey, TextValue: new("on")}

	got, err := setting.Bool()

	if got || !errors.Is(err, ErrSettingNotBool) {
		t.Errorf("Bool() of a text setting = %t, %v; want false, %v", got, err, ErrSettingNotBool)
	}
}
