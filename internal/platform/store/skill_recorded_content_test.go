// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

func newSkillWithUpload(t *testing.T, db *DB, name, contentHash string) {
	t.Helper()
	if err := NewSkillRepo(db).Create(t.Context(), &Skill{Name: name, Origin: "platform", CreatedBy: "u", UpdatedBy: "u"}); err != nil {
		t.Fatalf("create skill: %v", err)
	}
	setContentHash(t, db, "skills", name, contentHash)
}

func setContentHash(t *testing.T, db *DB, table, name, contentHash string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `UPDATE `+table+` SET content_hash = ? WHERE name = ?`, contentHash, name); err != nil {
		t.Fatalf("set content hash: %v", err)
	}
}

type recordedContent struct {
	hash string
	time int64
}

func recordedContentOf(t *testing.T, db *DB, table, name string) recordedContent {
	t.Helper()
	var hash *string
	var at *int64
	if err := db.QueryRowContext(t.Context(), `SELECT recorded_content_hash, recorded_content_time FROM `+table+` WHERE name = ?`, name).Scan(&hash, &at); err != nil {
		t.Fatalf("read recorded content: %v", err)
	}
	var got recordedContent
	if hash != nil {
		got.hash = *hash
	}
	if at != nil {
		got.time = *at
	}
	return got
}

func setRecordedTime(t *testing.T, db *DB, name string, at int64) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `UPDATE skills SET recorded_content_time = ? WHERE name = ?`, at, name); err != nil {
		t.Fatalf("set recorded time: %v", err)
	}
}

func TestRecordingANewBucketHashOfASkillStampsWhenItsContentWasRecorded(t *testing.T) {
	db := TestDB(t)
	repo := NewSkillRepo(db)
	newSkillWithUpload(t, db, "triage", "v1")

	recorded, err := repo.RecordBucketHash(t.Context(), "triage", "v1")
	if err != nil || !recorded {
		t.Fatalf("RecordBucketHash = %v, %v; want recorded", recorded, err)
	}

	got := recordedContentOf(t, db, "skills", "triage")
	if got.hash != "v1" || got.time <= 0 {
		t.Errorf("recorded content = %+v, want v1 with a stamped time", got)
	}
}

func TestRecordingTheRecordedBucketHashAgainKeepsTheTimeItsContentWasRecorded(t *testing.T) {
	db := TestDB(t)
	repo := NewSkillRepo(db)
	newSkillWithUpload(t, db, "triage", "v1")
	if _, err := repo.RecordBucketHash(t.Context(), "triage", "v1"); err != nil {
		t.Fatal(err)
	}
	setRecordedTime(t, db, "triage", 1000)

	if _, err := repo.RecordBucketHash(t.Context(), "triage", "v1"); err != nil {
		t.Fatal(err)
	}

	if got := recordedContentOf(t, db, "skills", "triage"); got != (recordedContent{hash: "v1", time: 1000}) {
		t.Errorf("recorded content = %+v, want v1 still since 1000", got)
	}
}

func TestForgettingAndRecordingTheSameSkillHashKeepsTheTimeItsContentWasRecorded(t *testing.T) {
	db := TestDB(t)
	repo := NewSkillRepo(db)
	newSkillWithUpload(t, db, "triage", "v1")
	if _, err := repo.RecordBucketHash(t.Context(), "triage", "v1"); err != nil {
		t.Fatal(err)
	}
	setRecordedTime(t, db, "triage", 1000)

	tx, err := db.BeginTx(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.ForgetBucketHashInTx(t.Context(), tx, "triage"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := recordedContentOf(t, db, "skills", "triage"); got != (recordedContent{hash: "v1", time: 1000}) {
		t.Fatalf("recorded content after forgetting the bucket hash = %+v, want v1 still since 1000", got)
	}

	if _, err := repo.RecordBucketHash(t.Context(), "triage", "v1"); err != nil {
		t.Fatal(err)
	}

	if got := recordedContentOf(t, db, "skills", "triage"); got != (recordedContent{hash: "v1", time: 1000}) {
		t.Errorf("recorded content = %+v, want v1 still since 1000", got)
	}
}

func TestRecordingADifferentSkillHashMovesTheTimeItsContentWasRecorded(t *testing.T) {
	db := TestDB(t)
	repo := NewSkillRepo(db)
	newSkillWithUpload(t, db, "triage", "v1")
	if _, err := repo.RecordBucketHash(t.Context(), "triage", "v1"); err != nil {
		t.Fatal(err)
	}
	setRecordedTime(t, db, "triage", 1000)
	setContentHash(t, db, "skills", "triage", "v2")

	tx, err := db.BeginTx(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := repo.RecordBucketHashInTx(t.Context(), tx, "triage", "v2")
	if err != nil || !recorded {
		t.Fatalf("RecordBucketHashInTx = %v, %v; want recorded", recorded, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	if got := recordedContentOf(t, db, "skills", "triage"); got.hash != "v2" || got.time <= 1000 {
		t.Errorf("recorded content = %+v, want v2 with a time later than 1000", got)
	}
}

func TestRecordingABucketHashThatIsNotTheSkillsContentChangesNothing(t *testing.T) {
	db := TestDB(t)
	repo := NewSkillRepo(db)
	newSkillWithUpload(t, db, "triage", "v2")

	recorded, err := repo.RecordBucketHash(t.Context(), "triage", "v1")

	if err != nil || recorded {
		t.Fatalf("RecordBucketHash = %v, %v; want not recorded", recorded, err)
	}
	if got := recordedContentOf(t, db, "skills", "triage"); got != (recordedContent{}) {
		t.Errorf("recorded content = %+v, want none", got)
	}
}

func TestRecordingABucketHashOfAToolsetStillRecordsItWithoutRecordedContentColumns(t *testing.T) {
	db := TestDB(t)
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO tool_packages (id, name, discovery_status, content_hash, created_by, updated_by, created_time, updated_time)
		 VALUES (?, 'weather', 'ready', 'v1', 'u', 'u', 1, 1)`, idgen.New()); err != nil {
		t.Fatal(err)
	}

	recorded, err := NewToolPackageRepo(db).RecordBucketHash(t.Context(), "weather", "v1")

	if err != nil || !recorded {
		t.Fatalf("RecordBucketHash = %v, %v; want recorded", recorded, err)
	}
	if hash, err := NewToolPackageRepo(db).RuntimeZipState(t.Context(), "weather"); err != nil || hash.BucketHash == nil || *hash.BucketHash != "v1" {
		t.Errorf("toolset zip state = %+v, %v; want bucket hash v1", hash, err)
	}
}

func TestMigratingBackfillsTheRecordedContentHashOfExistingSkillsWithoutATime(t *testing.T) {
	t.Parallel()
	forEachPlatformDialectAt(t, "skill_recorded_content", func(t *testing.T, db *DB, version int64) {
		if err := dbutil.MigrateUpTo(t.Context(), db.migrateConfig(), version-1); err != nil {
			t.Fatalf("migrate up to %d: %v", version-1, err)
		}
		if _, err := db.ExecContext(t.Context(),
			`INSERT INTO skills (id, name, origin, discovery_status, content_hash, bucket_hash, created_by, updated_by, created_time, updated_time)
			 VALUES (?, 'old', 'platform', 'ready', 'v1', 'v1', 'u', 'u', 1, 1)`, idgen.New()); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(),
			`INSERT INTO skills (id, name, origin, discovery_status, content_hash, created_by, updated_by, created_time, updated_time)
			 VALUES (?, 'pending', 'platform', 'ready', 'v1', 'u', 'u', 1, 1)`, idgen.New()); err != nil {
			t.Fatal(err)
		}

		if err := dbutil.MigrateUpTo(t.Context(), db.migrateConfig(), version); err != nil {
			t.Fatalf("migrate up to %d: %v", version, err)
		}

		if got := recordedContentOf(t, db, "skills", "old"); got != (recordedContent{hash: "v1"}) {
			t.Errorf("recorded content of a skill with a bucket copy = %+v, want v1 with no time", got)
		}
		if got := recordedContentOf(t, db, "skills", "pending"); got != (recordedContent{}) {
			t.Errorf("recorded content of a skill whose bucket copy was pending = %+v, want none", got)
		}
	})
}
