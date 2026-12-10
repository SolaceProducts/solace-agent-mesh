// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

func TestUploadTrackingMigrationStartsRowsThatHaveAnUploadAsCopied(t *testing.T) {
	t.Parallel()
	db, err := Open("sqlite:///"+filepath.Join(t.TempDir(), "upload.db"), nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := t.Context()
	if err := dbutil.MigrateUpTo(ctx, db.migrateConfig(), 138); err != nil {
		t.Fatalf("migrate up to 138: %v", err)
	}
	for _, row := range []struct{ name, hash any }{{"uploaded", "zip-hash"}, {"never_uploaded", nil}} {
		if _, err := db.RawDB().ExecContext(ctx,
			`INSERT INTO tool_packages (id, name, discovery_status, content_hash, created_by, updated_by, created_time, updated_time)
			 VALUES (?, ?, 'ready', ?, 'u', 'u', 1, 1)`, "id-"+row.name.(string), row.name, row.hash); err != nil {
			t.Fatalf("seed toolset %v: %v", row.name, err)
		}
		if _, err := db.RawDB().ExecContext(ctx,
			`INSERT INTO skills (id, name, origin, discovery_status, content_hash, created_by, updated_by, created_time, updated_time)
			 VALUES (?, ?, 'platform', 'ready', ?, 'u', 'u', 1, 1)`, "sk-"+row.name.(string), row.name, row.hash); err != nil {
			t.Fatalf("seed skill %v: %v", row.name, err)
		}
	}

	if err := dbutil.MigrateUpTo(ctx, db.migrateConfig(), 139); err != nil {
		t.Fatalf("migrate up to 139: %v", err)
	}

	type row struct {
		UploadNumber int
		BucketHash   string
	}
	got := map[string]row{}
	for _, table := range []string{"tool_packages", "skills"} {
		rows, err := db.RawDB().QueryContext(ctx, `SELECT name, upload_number, COALESCE(bucket_hash, '') FROM `+table)
		if err != nil {
			t.Fatalf("select %s: %v", table, err)
		}
		for rows.Next() {
			var name string
			var r row
			if err := rows.Scan(&name, &r.UploadNumber, &r.BucketHash); err != nil {
				t.Fatalf("scan %s: %v", table, err)
			}
			got[table+" "+name] = r
		}
		if err := rows.Close(); err != nil {
			t.Fatalf("close %s rows: %v", table, err)
		}
	}
	want := map[string]row{
		"tool_packages uploaded": {UploadNumber: 1, BucketHash: "zip-hash"}, "tool_packages never_uploaded": {},
		"skills uploaded": {UploadNumber: 1, BucketHash: "zip-hash"}, "skills never_uploaded": {},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("upload numbers and bucket hashes after the migration mismatch (-want +got):\n%s", diff)
	}
}
