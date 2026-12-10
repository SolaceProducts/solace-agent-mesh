// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

type ownedToolRow struct {
	Name      string `db:"name"`
	OwnerKind string `db:"owner_kind"`
	OwnerName string `db:"owner_name"`
}

type bundleKey struct {
	kind string
	name string
}

type listedBundle struct {
	known bool
	names map[string]struct{}
	live  map[string]struct{}
}

type listedBundles map[bundleKey]*listedBundle

func (r *ToolRepo) RecordOwnedNames(ctx context.Context, owner BundleOwner, names []string) error {
	return recordOwnedNamesOn(ctx, r.db, r.db.Dialect(), owner, names)
}

func (r *ToolRepo) RecordOwnedNamesInTx(ctx context.Context, tx *dbutil.Tx, owner BundleOwner, names []string) error {
	return recordOwnedNamesOn(ctx, tx, tx.Dialect(), owner, names)
}

func recordOwnedNamesOn(ctx context.Context, q dbutil.Querier, dialect string, owner BundleOwner, names []string) error {
	if owner.Kind == "" || owner.Name == "" {
		return nil
	}
	insertSQL := `INSERT INTO tools (id, name, status, origin, created_by, updated_by, created_time, updated_time, owner_kind, owner_name)
		 VALUES (?, ?, 'available', 'filesystem', 'system', 'system', ?, ?, ?, ?)`
	upsertSQL := dbutil.UpsertWhereSQL(dialect, insertSQL, "name", []string{"owner_kind", "owner_name"}, "tools.owner_kind IS NULL")
	now := time.Now().UnixMilli()
	for _, name := range names {
		if name == "" {
			continue
		}
		if _, err := q.ExecContext(ctx, upsertSQL, idgen.New(), name, now, now, owner.Kind, owner.Name); err != nil {
			return fmt.Errorf("ToolRepo.RecordOwnedNames(%s %s): %w", owner.Kind, owner.Name, err)
		}
	}
	return nil
}

func (r *ToolRepo) ComputeGoneNames(ctx context.Context, builtinSkills map[string]struct{}) ([]string, error) {
	var gone []string
	err := r.db.WithReadOnlySnapshot(ctx, func(tx *dbutil.Tx) error {
		var computeErr error
		gone, computeErr = goneNamesOn(ctx, tx, builtinSkills)
		return computeErr
	})
	if err != nil {
		return nil, fmt.Errorf("ToolRepo.ComputeGoneNames: %w", err)
	}
	return gone, nil
}

func (r *ToolRepo) DeleteUnlistedOwnedBefore(ctx context.Context, builtinSkills map[string]struct{}, cutoffMs int64) (int64, error) {
	var deleted int64
	err := r.db.WithTx(ctx, func(tx *dbutil.Tx) error {
		gone, err := goneNamesOlderThanOn(ctx, tx, builtinSkills, cutoffMs)
		if err != nil {
			return err
		}
		for start := 0; start < len(gone); start += dbutil.InClauseCap {
			chunk := gone[start:min(start+dbutil.InClauseCap, len(gone))]
			placeholders, args, inErr := dbutil.InClause(chunk)
			if inErr != nil {
				return inErr
			}
			result, execErr := tx.ExecContext(ctx,
				`DELETE FROM tools WHERE name IN (`+placeholders+`) AND updated_time < ?`, append(args, cutoffMs)...)
			if execErr != nil {
				return execErr
			}
			n, _ := result.RowsAffected()
			deleted += n
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("ToolRepo.DeleteUnlistedOwnedBefore: %w", err)
	}
	return deleted, nil
}

func goneNamesOn(ctx context.Context, q dbutil.Querier, builtinSkills map[string]struct{}) ([]string, error) {
	return goneNamesOlderThanOn(ctx, q, builtinSkills, 0)
}

func goneNamesOlderThanOn(ctx context.Context, q dbutil.Querier, builtinSkills map[string]struct{}, cutoffMs int64) ([]string, error) {
	query := `SELECT name, owner_kind, owner_name FROM tools WHERE owner_kind IS NOT NULL AND owner_name IS NOT NULL`
	var args []any
	if cutoffMs > 0 {
		query += ` AND updated_time < ?`
		args = append(args, cutoffMs)
	}
	owned, err := dbutil.QueryRows[ownedToolRow](ctx, q, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list owned tools: %w", err)
	}
	if len(owned) == 0 {
		return []string{}, nil
	}
	listed, err := listedBundleNamesOn(ctx, q)
	if err != nil {
		return nil, err
	}
	listedAnywhere := listed.allNames()
	gone := []string{}
	for _, t := range owned {
		if _, stillListed := listedAnywhere[t.Name]; stillListed {
			continue
		}
		if ownedNameGone(t, listed, builtinSkills) {
			gone = append(gone, t.Name)
		}
	}
	slices.Sort(gone)
	return gone, nil
}

func ownedNameGone(t ownedToolRow, listed listedBundles, builtinSkills map[string]struct{}) bool {
	switch t.OwnerKind {
	case BundleKindToolset:
	case BundleKindSkill:
		if _, builtIn := builtinSkills[t.OwnerName]; builtIn {
			return false
		}
	default:
		return false
	}
	bundle, exists := listed[bundleKey{kind: t.OwnerKind, name: t.OwnerName}]
	if !exists {
		return true
	}
	if !bundle.known {
		return false
	}
	if _, ok := bundle.names[t.Name]; ok {
		return false
	}
	if t.OwnerKind == BundleKindSkill {
		_, prefixedListed := bundle.names[t.OwnerName+packageToolSeparator+t.Name]
		return !prefixedListed
	}
	return true
}

func (l listedBundles) allNames() map[string]struct{} {
	all := map[string]struct{}{}
	for key, b := range l {
		for _, set := range []map[string]struct{}{b.names, b.live} {
			for name := range set {
				all[name] = struct{}{}
				if key.kind != BundleKindSkill {
					continue
				}
				if bare, prefixed := strings.CutPrefix(name, key.name+packageToolSeparator); prefixed {
					all[bare] = struct{}{}
				}
			}
		}
	}
	return all
}

func listedBundleNamesOn(ctx context.Context, q dbutil.Querier) (listedBundles, error) {
	listed := listedBundles{}
	bundleOf := func(key bundleKey, known bool, saved *string) *listedBundle {
		b := &listedBundle{known: known, names: map[string]struct{}{}, live: map[string]struct{}{}}
		for _, n := range savedToolNames(saved) {
			b.names[n] = struct{}{}
		}
		listed[key] = b
		return b
	}

	type bundleRow struct {
		Name    string  `db:"name"`
		Known   int     `db:"known"`
		Saved   *string `db:"known_tool_names"`
		Bundled *string `db:"bundled_tools"`
	}
	knownSQL := `CASE WHEN COALESCE(tool_list_hash, '') <> '' AND tool_list_hash = content_hash THEN 1 ELSE 0 END AS known`
	toolsets, err := dbutil.QueryRows[bundleRow](ctx, q, `SELECT name, `+knownSQL+`, known_tool_names, NULL AS bundled_tools FROM tool_packages`)
	if err != nil {
		return nil, fmt.Errorf("list toolsets: %w", err)
	}
	for _, t := range toolsets {
		bundleOf(bundleKey{kind: BundleKindToolset, name: t.Name}, t.Known == 1, t.Saved)
	}

	type toolsetTool struct {
		Bundle string `db:"bundle"`
		Tool   string `db:"tool_name"`
	}
	files, err := dbutil.QueryRows[toolsetTool](ctx, q,
		`SELECT p.name AS bundle, f.tool_name FROM tool_package_files f JOIN tool_packages p ON p.id = f.package_id`)
	if err != nil {
		return nil, fmt.Errorf("list toolset tools: %w", err)
	}
	for _, f := range files {
		if b := listed[bundleKey{kind: BundleKindToolset, name: f.Bundle}]; b != nil {
			b.live[f.Bundle+packageToolSeparator+f.Tool] = struct{}{}
		}
	}

	skills, err := dbutil.QueryRows[bundleRow](ctx, q, `SELECT name, `+knownSQL+`, known_tool_names, bundled_tools FROM skills`)
	if err != nil {
		return nil, fmt.Errorf("list skills: %w", err)
	}
	for _, sk := range skills {
		b := bundleOf(bundleKey{kind: BundleKindSkill, name: sk.Name}, sk.Known == 1, sk.Saved)
		for _, n := range BundledToolNames(sk.Bundled) {
			b.live[n] = struct{}{}
		}
	}
	return listed, nil
}
