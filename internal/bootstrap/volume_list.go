// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package bootstrap

import (
	"errors"
	"log/slog"
	"os"

	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
)

const kubernetesServiceHostEnv = "KUBERNETES_SERVICE_HOST"

var errObjectStoreVolumesNeedASharedList = errors.New("volume_service type objectstore in Kubernetes needs a volume list database that every gateway and AWE reaches, but the list is a SQLite file under the volume root; set SAM_VOLUME_DATABASE_URL or DATABASE_URL, or volume_service.database_url on the gateway and volume_database_url on the AWE")

type locatedVolumeList interface {
	ListLocation() string
	ListIsSingleHostFile() bool
}

func ReportVolumeList(volumes volume.Service, flags *features.Registry, logger *slog.Logger) error {
	return reportVolumeList(volumes, flags, os.Getenv(kubernetesServiceHostEnv) != "", logger)
}

func reportVolumeList(volumes volume.Service, flags *features.Registry, inKubernetes bool, logger *slog.Logger) error {
	if flags == nil || !flags.IsEnabled(volumesFeatureKey) {
		return nil
	}
	list, ok := volumes.(locatedVolumeList)
	if !ok {
		return nil
	}
	logger.Info("volume list opened; every gateway and AWE of one deployment must name the same one", "volumeList", list.ListLocation())
	if !list.ListIsSingleHostFile() {
		return nil
	}
	if inKubernetes && volume.ObjectStoreBacked(volumes) {
		return errObjectStoreVolumesNeedASharedList
	}
	logger.Warn("the volume list is a SQLite file under the volume root, which is safe only while every gateway and AWE process runs on one host; set SAM_VOLUME_DATABASE_URL or DATABASE_URL, or volume_service.database_url on the gateway and volume_database_url on the AWE, to a database all of them reach")
	return nil
}
