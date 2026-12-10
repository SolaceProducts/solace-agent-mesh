// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package volume

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWriteLinkedSidecar_WritesRestrictedJSON(t *testing.T) {
	dir := t.TempDir()
	if err := writeLinkedSidecar(dir, "vol-abc", "/host/work", "/host/home/work"); err != nil {
		t.Fatalf("writeLinkedSidecar: %v", err)
	}

	path := filepath.Join(dir, sidecarFilename)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat sidecar: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("sidecar mode = %v, want 0o600 (host path is sensitive)", got)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var sc sidecar
	if err := json.Unmarshal(data, &sc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if sc.ID != "vol-abc" || !sc.Linked ||
		sc.ExternalPath != "/host/work" || sc.ExternalPathContainer != "/host/home/work" {
		t.Errorf("sidecar payload mismatch: %+v", sc)
	}
}

func TestWriteLinkedSidecar_ReplacesTheSidecarAndLeavesNoTempFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := writeLinkedSidecar(dir, "vol-abc", "/host/old", ""); err != nil {
		t.Fatalf("writeLinkedSidecar(%s) first write: %v", dir, err)
	}
	if err := writeLinkedSidecar(dir, "vol-abc", "/host/new", ""); err != nil {
		t.Fatalf("writeLinkedSidecar(%s) second write: %v", dir, err)
	}

	sc, err := readSidecar(dir)
	if err != nil || sc == nil || sc.ExternalPath != "/host/new" {
		t.Errorf("readSidecar(%s) after a rewrite = %+v, %v; want ExternalPath /host/new", dir, sc, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	if len(entries) != 1 || entries[0].Name() != sidecarFilename {
		t.Errorf("ReadDir(%s) after a rewrite = %v, want only %s", dir, entries, sidecarFilename)
	}
}

func TestWriteLinkedSidecar_MissingDirReturnsError(t *testing.T) {
	tmp := t.TempDir()
	missing := filepath.Join(tmp, "does", "not", "exist")
	err := writeLinkedSidecar(missing, "vol-x", "/host", "/host/home")
	if err == nil {
		t.Fatal("expected error when volume dir is missing")
	}
}

func TestReadSidecar_AbsentReturnsNilNil(t *testing.T) {
	dir := t.TempDir()
	sc, err := readSidecar(dir)
	if err != nil {
		t.Fatalf("readSidecar absent: %v", err)
	}
	if sc != nil {
		t.Errorf("expected nil sidecar, got %+v", sc)
	}
}

func TestReadSidecar_MalformedJSON(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, sidecarFilename), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	sc, err := readSidecar(dir)
	if err == nil {
		t.Fatalf("expected parse error, got sidecar=%+v", sc)
	}
}

func TestSidecar_WriteReadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	const (
		id        = "vol-roundtrip"
		host      = "/Users/me/work"
		container = "/host/home/me/work"
	)
	if err := writeLinkedSidecar(dir, id, host, container); err != nil {
		t.Fatalf("write: %v", err)
	}
	sc, err := readSidecar(dir)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if sc == nil {
		t.Fatal("expected sidecar, got nil")
	}
	if sc.ID != id || !sc.Linked || sc.ExternalPath != host || sc.ExternalPathContainer != container {
		t.Errorf("round-trip mismatch: %+v", sc)
	}
}

func TestLinkedVolumeHostPaths(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for id, host := range map[string]string{"vol-b": "/Users/me/b", "vol-a": "/Users/me/a", "vol-a2": "/Users/me/a"} {
		dir := filepath.Join(root, id)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatalf("Mkdir(%s): %v", dir, err)
		}
		if err := writeLinkedSidecar(dir, id, host, ""); err != nil {
			t.Fatalf("writeLinkedSidecar(%s): %v", dir, err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "vol-managed"), 0o755); err != nil {
		t.Fatalf("Mkdir(vol-managed): %v", err)
	}
	malformed := filepath.Join(root, "vol-malformed")
	if err := os.Mkdir(malformed, 0o755); err != nil {
		t.Fatalf("Mkdir(%s): %v", malformed, err)
	}
	if err := os.WriteFile(filepath.Join(malformed, sidecarFilename), []byte("{not json"), 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", malformed, err)
	}
	strayFile := filepath.Join(root, "stray.json")
	if err := os.WriteFile(strayFile, []byte(`{"linked":true,"external_path":"/Users/me/stray"}`), 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", strayFile, err)
	}

	got, err := LinkedVolumeHostPaths(root)
	if err != nil {
		t.Fatalf("LinkedVolumeHostPaths(%s): %v", root, err)
	}
	if want := []string{"/Users/me/a", "/Users/me/b"}; !slices.Equal(got, want) {
		t.Errorf("LinkedVolumeHostPaths(%s) = %v, want %v", root, got, want)
	}

	missing := filepath.Join(root, "absent")
	if got, err := LinkedVolumeHostPaths(missing); err != nil || got != nil {
		t.Errorf("LinkedVolumeHostPaths(%s) = %v, %v; want nil, nil", missing, got, err)
	}
	if got, err := LinkedVolumeHostPaths(strayFile); err == nil {
		t.Errorf("LinkedVolumeHostPaths(%s) on a regular file = %v, nil; want an error", strayFile, got)
	}
}
