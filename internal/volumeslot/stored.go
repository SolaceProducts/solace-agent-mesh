// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package volumeslot

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume/objectvol"
)

func BindStored(ctx context.Context, svc volume.Service, userID string, vb *tool.VolumeBinding, logger *slog.Logger) error {
	if svc == nil || !volume.ObjectStoreBacked(svc) {
		return nil
	}
	if userID == "" {
		return fmt.Errorf("a volume needs the user the call runs for")
	}
	if _, err := readOwned(ctx, svc, userID, vb.VolumeID, logger); err != nil {
		return err
	}
	if err := svc.RecordAccess(ctx, vb.VolumeID); err != nil {
		return fmt.Errorf("record use of volume %s: %w", vb.VolumeID, err)
	}
	v, err := readOwned(ctx, svc, userID, vb.VolumeID, logger)
	if err != nil {
		return err
	}
	vb.OwnerUserID = v.UserID
	vb.Generation = v.Generation
	limit := svc.PerUserQuotaBytes()
	if vb.ReadOnly || v.Linked || limit <= 0 {
		return nil
	}
	used, err := svc.UserUsage(ctx, v.UserID)
	if err != nil {
		return fmt.Errorf("read volume storage usage: %w", err)
	}
	left := max(limit-used, 0)
	vb.QuotaBytesLeft = &left
	return nil
}

func readOwned(ctx context.Context, svc volume.Service, userID, volumeID string, logger *slog.Logger) (*volume.Volume, error) {
	v, err := svc.Get(ctx, volumeID)
	if err != nil {
		return nil, fmt.Errorf("read volume %s: %w", volumeID, err)
	}
	if v == nil {
		return nil, volume.ErrNotFound
	}
	if !objectvol.SameOwner(v.UserID, userID) {
		logger.Warn("volume binding refused because its owner could not be confirmed", "volumeID", volumeID)
		return nil, fmt.Errorf("volume %s is not available to the call's user", volumeID)
	}
	return v, nil
}

func SavedRecorder(svc volume.Service, logger *slog.Logger) func(context.Context, tool.VolumeSaved) {
	if svc == nil || !volume.ObjectStoreBacked(svc) {
		return nil
	}
	recorder, ok := svc.(volume.SavedSizeRecorder)
	if !ok {
		return nil
	}
	return func(ctx context.Context, saved tool.VolumeSaved) {
		if err := recorder.RecordSavedSize(ctx, saved.VolumeID, saved.Generation, saved.Manifest, saved.TotalBytes); err != nil {
			logger.Warn("failed to record the size of a saved volume; the volume sweep reconciles it", "volumeID", saved.VolumeID, "error", err)
		}
	}
}

func UnsyncedReason(svc volume.Service, t tool.Tool) string {
	if svc == nil || !volume.ObjectStoreBacked(svc) {
		return ""
	}
	if reporter, ok := t.(tool.VolumeSyncReporter); ok {
		return reporter.VolumeSyncUnsupported()
	}
	return "it does not run on a tool runtime that restores and saves volumes"
}
