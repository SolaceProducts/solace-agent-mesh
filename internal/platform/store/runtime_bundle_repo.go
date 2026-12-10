// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

const packageToolSeparator = "__"

const failedUploadNumbered = `upload_number = CASE WHEN upload_number = 0 THEN 1 ELSE upload_number END,
		 load_failed_upload = CASE WHEN upload_number = 0 THEN 1 ELSE upload_number END,
		 load_failed_hash = content_hash`

const clearVerdictWhenNewlyFailed = `load_failed_upload = CASE WHEN discovery_status <> 'failed' THEN 0 ELSE load_failed_upload END,
		 load_failed_hash = CASE WHEN discovery_status <> 'failed' THEN NULL ELSE load_failed_hash END`

const clearSkillVerdictWhenNewlyFailed = clearVerdictWhenNewlyFailed + `,
		 load_failed_reason = CASE WHEN discovery_status <> 'failed' THEN NULL ELSE load_failed_reason END`

const failedForEveryoneSQL = `load_failed_upload <> 0 AND load_failed_upload = upload_number AND discovery_status = 'failed'
	 AND COALESCE(load_failed_hash, '') <> '' AND COALESCE(load_failed_hash, '') = COALESCE(content_hash, '')`

type BundleVersion struct {
	ContentHash  string
	UploadNumber int
}

func (r *ToolPackageRepo) FailLoad(ctx context.Context, packageID string, version BundleVersion, reason string) (bool, error) {
	encoded, err := json.Marshal([]string{reason})
	if err != nil {
		return false, fmt.Errorf("marshal discovery errors: %w", err)
	}
	result, err := r.db.ExecContext(ctx,
		`UPDATE tool_packages
		 SET discovery_status = 'failed', discovery_errors = ?, `+failedUploadNumbered+`, updated_time = ?
		 WHERE id = ? AND upload_number = ? AND COALESCE(content_hash, '') = ? AND NOT (`+failedForEveryoneSQL+`)`,
		string(encoded), time.Now().UnixMilli(), packageID,
		version.UploadNumber, version.ContentHash,
	)
	if err != nil {
		return false, fmt.Errorf("ToolPackageRepo.FailLoad(%s): %w", packageID, err)
	}
	n, _ := result.RowsAffected()
	return n > 0, nil
}

func (r *ToolPackageRepo) FailMissingZip(ctx context.Context, name, contentHash, reason string) (bool, error) {
	encoded, err := json.Marshal([]string{reason})
	if err != nil {
		return false, fmt.Errorf("marshal discovery errors: %w", err)
	}
	result, err := r.db.ExecContext(ctx,
		`UPDATE tool_packages
		 SET discovery_status = 'failed', discovery_errors = ?, load_failed_upload = upload_number, load_failed_hash = content_hash, updated_time = ?
		 WHERE name = ? AND content_hash = ? AND bucket_hash = content_hash
		   AND (discovery_status <> 'failed' OR discovery_errors IS NULL OR discovery_errors <> ?)`,
		string(encoded), time.Now().UnixMilli(), name, contentHash, string(encoded),
	)
	if err != nil {
		return false, fmt.Errorf("ToolPackageRepo.FailMissingZip(%s): %w", name, err)
	}
	n, _ := result.RowsAffected()
	return n > 0, nil
}

func (r *SkillRepo) FailMissingZip(ctx context.Context, name, contentHash, reason string) (bool, error) {
	result, err := r.db.ExecContext(ctx,
		`UPDATE skills SET discovery_status = 'failed', load_failed_upload = upload_number, load_failed_hash = content_hash, load_failed_reason = ?, updated_time = ?
		 WHERE name = ? AND content_hash = ? AND bucket_hash = content_hash AND discovery_status <> 'failed'`,
		reason, time.Now().UnixMilli(), name, contentHash,
	)
	if err != nil {
		return false, fmt.Errorf("SkillRepo.FailMissingZip(%s): %w", name, err)
	}
	n, _ := result.RowsAffected()
	return n > 0, nil
}

func (r *ToolPackageRepo) RemoveFromAllWorkflowsInTx(ctx context.Context, tx *dbutil.Tx, packageName string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM workflow_toolsets WHERE toolset = ?`, packageName); err != nil {
		return fmt.Errorf("ToolPackageRepo.RemoveFromAllWorkflows(%s): %w", packageName, err)
	}
	return nil
}

type RuntimeBundleRow struct {
	Name             string  `db:"name"`
	ContentHash      *string `db:"content_hash"`
	UploadNumber     int     `db:"upload_number"`
	LoadFailedUpload int     `db:"load_failed_upload"`
	LoadFailedHash   *string `db:"load_failed_hash"`
	DiscoveryStatus  string  `db:"discovery_status"`
	BucketHash       *string `db:"bucket_hash"`
	HasZip           bool    `db:"has_zip"`
}

func (b RuntimeBundleRow) CopyPending() bool {
	return CopyPending(b.ContentHash, b.BucketHash)
}

func CopyPending(contentHash, bucketHash *string) bool {
	return contentHash != nil && *contentHash != "" && (bucketHash == nil || *bucketHash != *contentHash)
}

func (b RuntimeBundleRow) LoadFailed() bool {
	return LoadFailedForEveryone(FailedLoad{Upload: b.LoadFailedUpload, Hash: b.LoadFailedHash}, b.UploadNumber, b.ContentHash, b.DiscoveryStatus)
}

type FailedLoad struct {
	Upload int
	Hash   *string
}

func LoadFailedForEveryone(failed FailedLoad, uploadNumber int, contentHash *string, discoveryStatus string) bool {
	return failed.Upload != 0 && failed.Upload == uploadNumber && discoveryStatus == "failed" &&
		failed.Hash != nil && *failed.Hash != "" && contentHash != nil && *failed.Hash == *contentHash
}

func (r *ToolPackageRepo) ListRuntimeBundles(ctx context.Context) ([]RuntimeBundleRow, error) {
	rows, err := dbutil.QueryRows[RuntimeBundleRow](ctx, r.db,
		`SELECT name, content_hash, upload_number, load_failed_upload, load_failed_hash, discovery_status, bucket_hash,
			CASE WHEN zip_resource_key IS NULL OR zip_resource_key = '' THEN 0 ELSE 1 END AS has_zip
		 FROM tool_packages ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("ToolPackageRepo.ListRuntimeBundles: %w", err)
	}
	return rows, nil
}

func (r *SkillRepo) ListRuntimeBundles(ctx context.Context) ([]RuntimeBundleRow, error) {
	rows, err := dbutil.QueryRows[RuntimeBundleRow](ctx, r.db,
		`SELECT name, content_hash, upload_number, load_failed_upload, load_failed_hash, discovery_status, bucket_hash,
			CASE WHEN content_hash IS NULL OR content_hash = '' THEN 0 ELSE 1 END AS has_zip
		 FROM skills ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("SkillRepo.ListRuntimeBundles: %w", err)
	}
	return rows, nil
}

func (r *SkillRepo) UploadNumberInTx(ctx context.Context, tx *dbutil.Tx, name string) (int, error) {
	n, err := dbutil.QueryVal[int](ctx, tx, `SELECT upload_number FROM skills WHERE name = ?`, name)
	if err != nil {
		return 0, fmt.Errorf("SkillRepo.UploadNumber(%s): %w", name, err)
	}
	return n, nil
}

func (r *SkillRepo) StartUploadInTx(ctx context.Context, tx *dbutil.Tx, name string) error {
	result, err := tx.ExecContext(ctx,
		`UPDATE skills SET upload_number = upload_number + 1, tool_list_hash = NULL, known_tool_names = NULL, updated_time = ? WHERE name = ?`,
		time.Now().UnixMilli(), name,
	)
	if err != nil {
		return fmt.Errorf("SkillRepo.StartUpload(%s): %w", name, err)
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrSkillNotFound
	}
	return nil
}

func (r *SkillRepo) FailLoad(ctx context.Context, name string, version BundleVersion, reason string) (bool, error) {
	result, err := r.db.ExecContext(ctx,
		`UPDATE skills SET discovery_status = 'failed', `+failedUploadNumbered+`, load_failed_reason = ?, updated_time = ?
		 WHERE name = ? AND upload_number = ? AND COALESCE(content_hash, '') = ? AND NOT (`+failedForEveryoneSQL+`)`,
		reason, time.Now().UnixMilli(), name,
		version.UploadNumber, version.ContentHash,
	)
	if err != nil {
		return false, fmt.Errorf("SkillRepo.FailLoad(%s): %w", name, err)
	}
	n, _ := result.RowsAffected()
	return n > 0, nil
}

func (r *SkillRepo) BundledToolsInTx(ctx context.Context, tx *dbutil.Tx, name string) (*string, error) {
	tools, err := dbutil.QueryVals[*string](ctx, tx, `SELECT bundled_tools FROM skills WHERE name = ?`, name)
	if err != nil {
		return nil, fmt.Errorf("SkillRepo.BundledTools(%s): %w", name, err)
	}
	if len(tools) == 0 {
		return nil, nil
	}
	return tools[0], nil
}

type BundleOwner struct {
	Kind string
	Name string
}

const (
	BundleKindToolset = "toolset"
	BundleKindSkill   = "skill"
)

func knownToolNamesJSON(bundle string, names []string) (string, error) {
	full := make([]string, 0, len(names))
	for _, n := range names {
		if bundle != "" {
			n = bundle + packageToolSeparator + n
		}
		full = append(full, n)
	}
	encoded, err := json.Marshal(full)
	if err != nil {
		return "", fmt.Errorf("marshal the known tool names: %w", err)
	}
	return string(encoded), nil
}

func savedToolNames(raw *string) []string {
	if raw == nil || *raw == "" {
		return nil
	}
	var names []string
	if err := json.Unmarshal([]byte(*raw), &names); err != nil {
		return nil
	}
	return names
}

func BundledToolNames(raw *string) []string {
	if raw == nil || *raw == "" {
		return nil
	}
	var entries []struct {
		ToolName string `json:"tool_name"`
	}
	if err := json.Unmarshal([]byte(*raw), &entries); err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.ToolName != "" {
			names = append(names, e.ToolName)
		}
	}
	return names
}

func PrefixedToolNames(bundleName string, bare []string) []string {
	names := make([]string, 0, len(bare))
	for _, tool := range bare {
		names = append(names, bundleName+packageToolSeparator+tool)
	}
	return names
}

type RuntimeZipState struct {
	ContentHash  *string `db:"content_hash"`
	BucketHash   *string `db:"bucket_hash"`
	UploadNumber int     `db:"upload_number"`
}

func (r *ToolPackageRepo) RuntimeZipState(ctx context.Context, name string) (*RuntimeZipState, error) {
	return runtimeZipState(ctx, r.db, "tool_packages", name)
}

func (r *SkillRepo) RuntimeZipState(ctx context.Context, name string) (*RuntimeZipState, error) {
	return runtimeZipState(ctx, r.db, "skills", name)
}

func runtimeZipState(ctx context.Context, q dbutil.Querier, table, name string) (*RuntimeZipState, error) {
	state, err := dbutil.QueryRow[RuntimeZipState](ctx, q,
		`SELECT content_hash, bucket_hash, upload_number FROM `+table+` WHERE name = ?`, name)
	if err != nil {
		return nil, fmt.Errorf("runtime zip state of %s %s: %w", table, name, err)
	}
	return state, nil
}

func (r *ToolPackageRepo) RecordBucketHash(ctx context.Context, name, contentHash string) (bool, error) {
	return recordBucketHash(ctx, r.db, "tool_packages", name, contentHash)
}

func (r *SkillRepo) RecordBucketHash(ctx context.Context, name, contentHash string) (bool, error) {
	return recordSkillBucketHash(ctx, r.db, name, contentHash)
}

func (r *ToolPackageRepo) RecordBucketHashInTx(ctx context.Context, tx *dbutil.Tx, name, contentHash string) (bool, error) {
	return recordBucketHash(ctx, tx, "tool_packages", name, contentHash)
}

func (r *SkillRepo) RecordBucketHashInTx(ctx context.Context, tx *dbutil.Tx, name, contentHash string) (bool, error) {
	return recordSkillBucketHash(ctx, tx, name, contentHash)
}

func recordBucketHash(ctx context.Context, q dbutil.Querier, table, name, contentHash string) (bool, error) {
	result, err := q.ExecContext(ctx,
		`UPDATE `+table+` SET bucket_hash = ? WHERE name = ? AND content_hash = ?`, contentHash, name, contentHash)
	if err != nil {
		return false, fmt.Errorf("record bucket hash of %s %s: %w", table, name, err)
	}
	n, _ := result.RowsAffected()
	return n > 0, nil
}

func recordSkillBucketHash(ctx context.Context, q dbutil.Querier, name, contentHash string) (bool, error) {
	result, err := q.ExecContext(ctx,
		`UPDATE skills SET bucket_hash = ?,
			recorded_content_time = CASE WHEN recorded_content_hash IS DISTINCT FROM ? THEN ? ELSE recorded_content_time END,
			recorded_content_hash = ?
		 WHERE name = ? AND content_hash = ?`,
		contentHash, contentHash, time.Now().UnixMilli(), contentHash, name, contentHash)
	if err != nil {
		return false, fmt.Errorf("record bucket hash of skill %s: %w", name, err)
	}
	n, _ := result.RowsAffected()
	return n > 0, nil
}

func (r *ToolPackageRepo) NamesWithCopyPending(ctx context.Context) ([]string, error) {
	return namesWithCopyPending(ctx, r.db, "tool_packages")
}

func (r *SkillRepo) NamesWithCopyPending(ctx context.Context) ([]string, error) {
	return namesWithCopyPending(ctx, r.db, "skills")
}

func namesWithCopyPending(ctx context.Context, q dbutil.Querier, table string) ([]string, error) {
	names, err := dbutil.QueryVals[string](ctx, q,
		`SELECT name FROM `+table+` WHERE content_hash IS NOT NULL AND content_hash <> '' AND (bucket_hash IS NULL OR bucket_hash <> content_hash)
		   AND NOT (`+failedForEveryoneSQL+`) ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("names of %s with a copy pending: %w", table, err)
	}
	return names, nil
}

func (r *ToolPackageRepo) ForgetBucketHashInTx(ctx context.Context, tx *dbutil.Tx, name string) error {
	return forgetBucketHash(ctx, tx, "tool_packages", name)
}

func (r *SkillRepo) ForgetBucketHashInTx(ctx context.Context, tx *dbutil.Tx, name string) error {
	return forgetBucketHash(ctx, tx, "skills", name)
}

func forgetBucketHash(ctx context.Context, q dbutil.Querier, table, name string) error {
	if _, err := q.ExecContext(ctx, `UPDATE `+table+` SET bucket_hash = NULL WHERE name = ?`, name); err != nil {
		return fmt.Errorf("forget bucket hash of %s %s: %w", table, name, err)
	}
	return nil
}

func (r *ToolPackageRepo) FailLoadByName(ctx context.Context, name string, version BundleVersion, reason string) (bool, error) {
	id, err := dbutil.QueryVal[string](ctx, r.db, `SELECT id FROM tool_packages WHERE name = ?`, name)
	if err != nil {
		return false, fmt.Errorf("ToolPackageRepo.FailLoadByName(%s): %w", name, err)
	}
	return r.FailLoad(ctx, id, version, reason)
}

func (r *SkillRepo) FailLoadByName(ctx context.Context, name string, version BundleVersion, reason string) (bool, error) {
	return r.FailLoad(ctx, name, version, reason)
}

func (r *ToolPackageRepo) ClearCheckedBucketHash(ctx context.Context, name, contentHash string) (bool, error) {
	return clearCheckedBucketHash(ctx, r.db, "tool_packages", name, contentHash)
}

func (r *SkillRepo) ClearCheckedBucketHash(ctx context.Context, name, contentHash string) (bool, error) {
	return clearCheckedBucketHash(ctx, r.db, "skills", name, contentHash)
}

func clearCheckedBucketHash(ctx context.Context, q dbutil.Querier, table, name, contentHash string) (bool, error) {
	result, err := q.ExecContext(ctx,
		`UPDATE `+table+` SET bucket_hash = NULL WHERE name = ? AND content_hash = ? AND bucket_hash = ?`, name, contentHash, contentHash)
	if err != nil {
		return false, fmt.Errorf("clear bucket hash of %s %s: %w", table, name, err)
	}
	n, _ := result.RowsAffected()
	return n > 0, nil
}
