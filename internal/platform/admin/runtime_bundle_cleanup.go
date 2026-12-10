// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/leader"
	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
	platpkg "github.com/SolaceProducts/solace-agent-mesh/internal/platform"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

const (
	eventToolDeleted = "tool.deleted"

	runtimeBundleSweepInterval = 10 * time.Minute
	unreferencedZipAge         = time.Hour
	goneToolRowAge             = 30 * 24 * time.Hour

	missingZipReason = "the uploaded zip is no longer in the object store; upload it again"
)

type runtimeZipDeleter struct {
	toolsetStore ResourceStore
	skillStore   ResourceStore
	toolsets     *store.ToolPackageRepo
	skills       *store.SkillRepo
	namespace    string
	logger       *slog.Logger
}

func (d *runtimeZipDeleter) PublishOutboxEvent(ctx context.Context, event store.OutboxEvent) error {
	name := nameFromOutboxPayload(event.Payload)
	if name == "" {
		return nil
	}
	var err error
	switch event.EventType {
	case eventToolDeleted:
		err = d.deleteZipWithoutRow(ctx, d.toolsetStore, packageKey(d.namespace, name), func() (bool, error) {
			row, lookupErr := d.toolsets.GetByName(ctx, name)
			return row != nil, lookupErr
		})
	case eventSkillDeleted:
		err = d.deleteZipWithoutRow(ctx, d.skillStore, skillRuntimeKey(d.namespace, name), func() (bool, error) {
			row, lookupErr := d.skills.GetByName(ctx, name)
			return row != nil, lookupErr
		})
	}
	if err == nil {
		return nil
	}
	d.logger.Warn("runtime zip delete failed; the sweep removes the zip once no row names it", "name", name, "event", event.EventType, "error", err)
	return nil
}

func (d *runtimeZipDeleter) deleteZipWithoutRow(ctx context.Context, rs ResourceStore, key string, rowExists func() (bool, error)) error {
	if rs == nil {
		return nil
	}
	exists, err := rowExists()
	if err != nil || exists {
		return err
	}
	return deleteRuntimeZIP(ctx, rs, key)
}

var _ platpkg.OutboxPublisher = (*runtimeZipDeleter)(nil)

func runtimeZipOutboxRoutes(d *runtimeZipDeleter) []platpkg.OutboxRoute {
	return []platpkg.OutboxRoute{
		{Prefix: eventToolDeleted, Publisher: d},
		{Prefix: eventSkillDeleted, Publisher: d},
	}
}

type objectLister interface {
	ListObjects(ctx context.Context, prefix string) ([]objectstore.ObjectInfo, error)
}

type runtimeBundleSweep struct {
	toolsetStore ResourceStore
	skillStore   ResourceStore
	toolsets     *store.ToolPackageRepo
	skills       *store.SkillRepo
	tools        *store.ToolRepo
	namespace    string
	logger       *slog.Logger
	now          func() time.Time

	unrecordedZipsHashed     bool
	unrecordedZipsHashedTerm uint64
}

func (s *runtimeBundleSweep) LeaderJob() leader.Job {
	return leader.Job{
		Name:  leader.JobPlatformRuntimeBundleSweep,
		Every: runtimeBundleSweepInterval,
		Run:   func(ctx context.Context, term leader.Term) error { return s.run(ctx, term) },
	}
}

func (s *runtimeBundleSweep) run(ctx context.Context, term leader.Term) error {
	toolsetRows, err := s.toolsets.ListRuntimeBundles(ctx)
	if err != nil {
		return err
	}
	skillRows, err := s.skills.ListRuntimeBundles(ctx)
	if err != nil {
		return err
	}
	toolsetNames := make(map[string]struct{}, len(toolsetRows))
	for _, row := range toolsetRows {
		toolsetNames[row.Name] = struct{}{}
	}
	skillNames := bundledSkillNames()
	for _, row := range skillRows {
		skillNames[row.Name] = struct{}{}
	}

	toolsetPrefix := strings.TrimSuffix(packageKey(s.namespace, ""), "/package.zip")
	s.deleteUnreferencedZips(ctx, s.toolsetStore, toolsetPrefix, "package.zip", toolsetNames, false)
	s.deleteUnreferencedZips(ctx, s.skillStore, skillRuntimePrefix(s.namespace), "skill.zip", skillNames, true)
	hashUnrecorded := !s.unrecordedZipsHashed || s.unrecordedZipsHashedTerm != term.Number
	checkedToolsets, toolsetsHashed := s.checkLiveZips(ctx, runtimeZipCheck{folder: "toolsets", store: s.toolsetStore, rows: toolsetRows, repo: s.toolsets,
		liveKey: func(name string) string { return packageKey(s.namespace, name) }, hashUnrecorded: hashUnrecorded})
	checkedSkills, skillsHashed := s.checkLiveZips(ctx, runtimeZipCheck{folder: "skills", store: s.skillStore, rows: skillRows, repo: s.skills,
		liveKey: func(name string) string { return skillRuntimeKey(s.namespace, name) }, hashUnrecorded: hashUnrecorded})
	if toolsetsHashed && skillsHashed {
		s.unrecordedZipsHashed, s.unrecordedZipsHashedTerm = true, term.Number
	}
	toolsetStaging := s.deleteUnneededStagingZips(ctx, s.toolsetStore, "toolsets", toolsetRows, checkedToolsets)
	skillStaging := s.deleteUnneededStagingZips(ctx, s.skillStore, "skills", skillRows, checkedSkills)
	s.logger.Debug("runtime bundle sweep: run done",
		"toolsets", len(toolsetRows), "skills", len(skillRows),
		"toolsetLiveChecked", len(checkedToolsets), "skillLiveChecked", len(checkedSkills),
		"stagingListed", toolsetStaging.listed+skillStaging.listed,
		"stagingDeleted", toolsetStaging.deleted+skillStaging.deleted,
		"stagingKept", toolsetStaging.kept+skillStaging.kept)

	deleted, err := s.tools.DeleteUnlistedOwnedBefore(ctx, bundledSkillNames(), s.now().Add(-goneToolRowAge).UnixMilli())
	if err != nil {
		return err
	}
	if deleted > 0 {
		s.logger.Info("runtime bundle sweep: deleted tool rows no version listed for 30 days", "rows", deleted)
	}
	return nil
}

func (s *runtimeBundleSweep) deleteUnreferencedZips(ctx context.Context, rs ResourceStore, prefix, zipName string, referenced map[string]struct{}, skipBuiltIn bool) {
	lister, ok := rs.(objectLister)
	if !ok {
		return
	}
	objects, err := lister.ListObjects(ctx, prefix)
	if err != nil {
		s.logger.Warn("runtime bundle sweep: list failed; nothing deleted", "prefix", prefix, "error", err)
		return
	}
	cutoff := s.now().Add(-unreferencedZipAge)
	for _, obj := range objects {
		name, file, ok := strings.Cut(strings.TrimPrefix(obj.Key, prefix), "/")
		if !ok || name == "" || (file != zipName && file != zipName+extractedZIPSuffix) {
			continue
		}
		if _, hasRow := referenced[name]; hasRow {
			continue
		}
		if skipBuiltIn && strings.HasPrefix(name, builtinSkillNamePrefix) {
			continue
		}
		if obj.Modified.After(cutoff) {
			continue
		}
		if delErr := rs.Delete(ctx, obj.Key); delErr != nil {
			s.logger.Warn("runtime bundle sweep: delete unreferenced zip failed", "key", obj.Key, "error", delErr)
			continue
		}
		s.logger.Info("runtime bundle sweep: deleted a zip no row refers to", "key", obj.Key)
	}
}

type stagingSweepCounts struct {
	listed  int
	deleted int
	kept    int
}

func (s *runtimeBundleSweep) deleteUnneededStagingZips(ctx context.Context, rs ResourceStore, folder string, rows []store.RuntimeBundleRow, checked map[string]struct{}) stagingSweepCounts {
	var counts stagingSweepCounts
	lister, ok := rs.(objectLister)
	if !ok || !usesStaging(rs) {
		return counts
	}
	prefix := runtimeZipStagingPrefix(s.namespace) + folder + "/"
	objects, err := lister.ListObjects(ctx, prefix)
	if err != nil {
		s.logger.Warn("runtime bundle sweep: list staging files failed; nothing deleted", "prefix", prefix, "error", err)
		return counts
	}
	counts.listed = len(objects)
	keepReason := make(map[string]string, len(rows))
	for _, row := range rows {
		if row.ContentHash == nil || *row.ContentHash == "" {
			continue
		}
		file := row.Name + "/" + *row.ContentHash + ".zip"
		_, liveChecked := checked[row.Name]
		switch {
		case row.CopyPending():
			keepReason[file] = "its copy is pending"
		case !liveChecked && !row.LoadFailed():
			keepReason[file] = "its live zip is not checked yet"
		}
	}
	cutoff := s.now().Add(-unreferencedZipAge)
	for _, obj := range objects {
		reason, needed := keepReason[strings.TrimPrefix(obj.Key, prefix)]
		switch {
		case needed:
		case obj.Modified.After(cutoff):
			reason = "younger than the sweep age"
		case rewrittenSince(ctx, lister, obj.Key, cutoff):
			reason = "rewritten since it was listed"
		}
		if reason != "" {
			counts.kept++
			s.logger.Debug("runtime bundle sweep: kept a staging file", "key", obj.Key, "reason", reason)
			continue
		}
		if delErr := rs.Delete(ctx, obj.Key); delErr != nil {
			s.logger.Warn("runtime bundle sweep: delete a staging file failed", "key", obj.Key, "error", delErr)
			continue
		}
		counts.deleted++
		s.logger.Info("runtime bundle sweep: deleted a staging file no copy needs", "key", obj.Key)
	}
	return counts
}

type runtimeZipCheckRows interface {
	ClearCheckedBucketHash(ctx context.Context, name, contentHash string) (bool, error)
	FailMissingZip(ctx context.Context, name, contentHash, reason string) (bool, error)
}

type runtimeZipCheck struct {
	folder  string
	store   ResourceStore
	rows    []store.RuntimeBundleRow
	repo    runtimeZipCheckRows
	liveKey func(name string) string

	hashUnrecorded bool
}

func (s *runtimeBundleSweep) checkLiveZips(ctx context.Context, c runtimeZipCheck) (map[string]struct{}, bool) {
	checked := map[string]struct{}{}
	everyUnrecordedZipHashed := true
	if c.store == nil {
		return checked, everyUnrecordedZipHashed
	}
	for _, row := range c.rows {
		if !row.HasZip || row.CopyPending() || row.LoadFailed() || row.ContentHash == nil {
			continue
		}
		contentHash := *row.ContentHash
		if !usesStaging(c.store) {
			s.failWhenZipMissing(ctx, c, row.Name, contentHash)
			continue
		}
		holds, unrecorded, err := liveZipRecordedHash(ctx, c.store, c.liveKey(row.Name), contentHash)
		if err != nil {
			s.logger.Warn("runtime bundle sweep: could not check a live zip; checking again next run", "folder", c.folder, "name", row.Name, "error", err)
			continue
		}
		if unrecorded && c.hashUnrecorded {
			same, hashErr := liveZipHolds(ctx, c.store, c.liveKey(row.Name), contentHash)
			if hashErr != nil {
				everyUnrecordedZipHashed = false
				s.logger.Warn("runtime bundle sweep: could not hash a live zip an earlier release wrote; hashing it again next run", "folder", c.folder, "name", row.Name, "error", hashErr)
				continue
			}
			if !same {
				s.failReplacedZip(ctx, c, row.Name, contentHash)
				continue
			}
		}
		if holds {
			checked[row.Name] = struct{}{}
			continue
		}
		s.recopyOrFail(ctx, c, row.Name, contentHash)
	}
	return checked, everyUnrecordedZipHashed
}

func (s *runtimeBundleSweep) failReplacedZip(ctx context.Context, c runtimeZipCheck, name, contentHash string) {
	if failed, failErr := c.repo.FailMissingZip(ctx, name, contentHash, runtimeZipReplacedMsg); failErr != nil {
		s.logger.Warn("runtime bundle sweep: mark a bundle whose zip is another upload failed", "folder", c.folder, "name", name, "error", failErr)
	} else if failed {
		s.logger.Warn("runtime bundle sweep: the live zip an earlier release wrote is not the upload the row names; marked failed", "folder", c.folder, "name", name)
	}
}

func (s *runtimeBundleSweep) recopyOrFail(ctx context.Context, c runtimeZipCheck, name, contentHash string) {
	staging := runtimeZipStagingPrefix(s.namespace) + c.folder + "/" + name + "/" + contentHash + ".zip"
	_, err := c.store.Head(ctx, staging)
	switch {
	case err == nil:
		if cleared, clearErr := c.repo.ClearCheckedBucketHash(ctx, name, contentHash); clearErr != nil {
			s.logger.Warn("runtime bundle sweep: could not ask for a new copy", "folder", c.folder, "name", name, "error", clearErr)
		} else if cleared {
			s.logger.Warn("runtime bundle sweep: the live zip is not the copied upload; copying it again", "folder", c.folder, "name", name)
		}
	case objectstore.IsNotFound(err):
		if failed, failErr := c.repo.FailMissingZip(ctx, name, contentHash, missingZipReason); failErr != nil {
			s.logger.Warn("runtime bundle sweep: mark a bundle without its zip failed", "folder", c.folder, "name", name, "error", failErr)
		} else if failed {
			s.logger.Warn("runtime bundle sweep: the live zip is not the copied upload and no staging file is left; marked failed", "folder", c.folder, "name", name)
		}
	default:
		s.logger.Warn("runtime bundle sweep: could not check a staging file; checking again next run", "folder", c.folder, "name", name, "error", err)
	}
}

func (s *runtimeBundleSweep) failWhenZipMissing(ctx context.Context, c runtimeZipCheck, name, contentHash string) {
	if !s.zipMissing(ctx, c.store, c.liveKey(name)) {
		return
	}
	if failed, failErr := c.repo.FailMissingZip(ctx, name, contentHash, missingZipReason); failErr != nil {
		s.logger.Warn("runtime bundle sweep: mark a bundle without its zip failed", "folder", c.folder, "name", name, "error", failErr)
	} else if failed {
		s.logger.Warn("runtime bundle sweep: zip is missing; marked failed", "folder", c.folder, "name", name)
	}
}

func liveZipRecordedHash(ctx context.Context, rs ResourceStore, key, contentHash string) (holds, unrecorded bool, err error) {
	metadata, err := rs.Head(ctx, key)
	if objectstore.IsNotFound(err) {
		_, extractedErr := rs.Head(ctx, key+extractedZIPSuffix)
		if objectstore.IsNotFound(extractedErr) {
			return false, false, nil
		}
		return extractedErr == nil, false, extractedErr
	}
	if err != nil {
		return false, false, err
	}
	recorded, ok := metadata[runtimeZipHashMetadata]
	return !ok || recorded == contentHash, !ok, nil
}

func rewrittenSince(ctx context.Context, lister objectLister, key string, cutoff time.Time) bool {
	current, err := lister.ListObjects(ctx, key)
	if err != nil {
		return true
	}
	for _, obj := range current {
		if obj.Key == key && obj.Modified.After(cutoff) {
			return true
		}
	}
	return false
}

func (s *runtimeBundleSweep) zipMissing(ctx context.Context, rs ResourceStore, key string) bool {
	if rs == nil {
		return false
	}
	for _, candidate := range []string{key, key + extractedZIPSuffix} {
		if _, err := rs.Head(ctx, candidate); err == nil || !objectstore.IsNotFound(err) {
			return false
		}
	}
	return true
}

func builtinSkillsLeaderJob(rs ResourceStore, namespace string, publishRuntimeState func(ctx context.Context), logger *slog.Logger) leader.Job {
	return leader.Job{
		Name:         leader.JobPlatformBuiltinSkills,
		OverdueAfter: leader.NeverOverdue,
		Run: func(ctx context.Context, _ leader.Term) error {
			if err := reconcileBuiltinSkills(ctx, rs, namespace, logger); err != nil {
				return err
			}
			if err := reconcileBundledAgentSkills(ctx, rs, namespace, logger); err != nil {
				logger.Warn("reconcile bundled agent skills failed", "error", err)
			}
			pruneOrphanedBundledSkills(ctx, rs, namespace, logger)
			publishRuntimeState(ctx)
			return nil
		},
	}
}
