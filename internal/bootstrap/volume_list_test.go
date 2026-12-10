// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package bootstrap

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
)

type listInASharedDatabase struct {
	volume.Service
	objectStore bool
}

func (listInASharedDatabase) ListLocation() string       { return "db.internal:5432/orchestrator" }
func (listInASharedDatabase) ListIsSingleHostFile() bool { return false }

func (l listInASharedDatabase) ObjectStoreBacked() bool { return l.objectStore }

func TestTheVolumeListIsReportedWhileVolumesAreOnAndASingleHostFileIsWarnedAboutOrRefusedForObjectStoreVolumesInKubernetes(t *testing.T) {
	t.Setenv("SAM_FEATURE_VOLUMES", "")
	root := t.TempDir()
	singleHostFile, err := volume.NewFilesystemStore(root, nil)
	if err != nil {
		t.Fatalf("volume.NewFilesystemStore: %v", err)
	}
	t.Cleanup(func() { _ = singleHostFile.Close() })
	objectStoreRoot := t.TempDir()
	objectStoreFile, err := volume.NewFilesystemStore(objectStoreRoot, nil)
	if err != nil {
		t.Fatalf("volume.NewFilesystemStore: %v", err)
	}
	t.Cleanup(func() { _ = objectStoreFile.Close() })
	objectStoreFile.SetObjectStoreBacked(true)
	volumesFlag := func(on bool) *features.Registry {
		flags := features.NewRegistry()
		flags.Register(features.Definition{Key: volumesFeatureKey, Default: on})
		return flags
	}

	for _, tc := range []struct {
		name         string
		volumes      volume.Service
		flags        *features.Registry
		inKubernetes bool
		wantNamed    string
		wantWarn     bool
		wantErr      error
	}{
		{name: "list file under the volume root", volumes: singleHostFile, flags: volumesFlag(true), wantNamed: filepath.Join(root, "volumes.db"), wantWarn: true},
		{name: "list in a shared database", volumes: listInASharedDatabase{}, flags: volumesFlag(true), wantNamed: "db.internal:5432/orchestrator"},
		{name: "list file under the volume root while volumes are off", volumes: singleHostFile, flags: volumesFlag(false)},
		{name: "list file under the volume root without a flag registry", volumes: singleHostFile},
		{name: "in-memory list", volumes: volume.NewMemoryStore(), flags: volumesFlag(true)},
		{name: "no volume service", flags: volumesFlag(true)},
		{name: "object-store list file in Kubernetes", volumes: objectStoreFile, flags: volumesFlag(true), inKubernetes: true, wantNamed: filepath.Join(objectStoreRoot, "volumes.db"), wantErr: errObjectStoreVolumesNeedASharedList},
		{name: "object-store list file outside Kubernetes", volumes: objectStoreFile, flags: volumesFlag(true), wantNamed: filepath.Join(objectStoreRoot, "volumes.db"), wantWarn: true},
		{name: "object-store list file in Kubernetes while volumes are off", volumes: objectStoreFile, flags: volumesFlag(false), inKubernetes: true},
		{name: "shared-disk list file in Kubernetes", volumes: singleHostFile, flags: volumesFlag(true), inKubernetes: true, wantNamed: filepath.Join(root, "volumes.db"), wantWarn: true},
		{name: "object-store list in a shared database in Kubernetes", volumes: listInASharedDatabase{objectStore: true}, flags: volumesFlag(true), inKubernetes: true, wantNamed: "db.internal:5432/orchestrator"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			err := reportVolumeList(tc.volumes, tc.flags, tc.inKubernetes, slog.New(slog.NewJSONHandler(&logs, nil)))
			if !errors.Is(err, tc.wantErr) || (err == nil) != (tc.wantErr == nil) {
				t.Errorf("reportVolumeList() error = %v, want %v", err, tc.wantErr)
			}

			named, warned := "", false
			for line := range strings.Lines(logs.String()) {
				var record struct {
					Level      string `json:"level"`
					Msg        string `json:"msg"`
					VolumeList string `json:"volumeList"`
				}
				if err := json.Unmarshal([]byte(line), &record); err != nil {
					t.Fatalf("log line %q: %v", line, err)
				}
				if record.Level == "INFO" {
					named = record.VolumeList
				}
				if record.Level == "WARN" && strings.Contains(record.Msg, "volume_database_url") {
					warned = true
				}
			}
			if named != tc.wantNamed || warned != tc.wantWarn {
				t.Fatalf("named %q, warned=%v; want named %q, warned=%v; logs: %s", named, warned, tc.wantNamed, tc.wantWarn, logs.String())
			}
		})
	}
}
