// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package volume

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

const sidecarFilename = "volume.json"

type sidecar struct {
	ID                    string `json:"id"`
	Linked                bool   `json:"linked"`
	ExternalPath          string `json:"external_path,omitempty"`
	ExternalPathContainer string `json:"external_path_in_container,omitempty"`
}

func writeLinkedSidecar(volumeDir, id, externalPath, externalPathContainer string) error {
	sc := sidecar{
		ID:                    id,
		Linked:                true,
		ExternalPath:          externalPath,
		ExternalPathContainer: externalPathContainer,
	}
	data, err := json.MarshalIndent(sc, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal volume sidecar: %w", err)
	}
	path := filepath.Join(volumeDir, sidecarFilename)
	if err := writeFileAtomically(path, data); err != nil {
		return fmt.Errorf("write volume sidecar %s: %w", path, err)
	}
	return nil
}

func writeFileAtomically(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func readSidecar(volumeDir string) (*sidecar, error) {
	path := filepath.Join(volumeDir, sidecarFilename)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read volume sidecar %s: %w", path, err)
	}
	var sc sidecar
	if err := json.Unmarshal(data, &sc); err != nil {
		return nil, fmt.Errorf("parse volume sidecar %s: %w", path, err)
	}
	return &sc, nil
}

func LinkedVolumeHostPaths(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("list volume root %s: %w", root, err)
	}
	var paths []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		sc, readErr := readSidecar(filepath.Join(root, entry.Name()))
		if readErr != nil || sc == nil || !sc.Linked || sc.ExternalPath == "" {
			continue
		}
		paths = append(paths, sc.ExternalPath)
	}
	slices.Sort(paths)
	return slices.Compact(paths), nil
}
