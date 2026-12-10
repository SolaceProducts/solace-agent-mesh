// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

//go:build !windows

package tlsutil

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

const caFileReadDeadline = 2 * time.Second

func readCAFileWithin(t *testing.T, path string, release func()) ([]byte, error) {
	t.Helper()
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		data, err := ReadCAFile(path)
		done <- result{data, err}
	}()
	select {
	case r := <-done:
		return r.data, r.err
	case <-time.After(caFileReadDeadline):
		release()
		t.Fatalf("reading %s did not return within %s", path, caFileReadDeadline)
		return nil, nil
	}
}

func releaseFIFOReader(path string) func() {
	return func() {
		f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			_ = f.Close()
		}
	}
}

func TestReadCAFile_ReadsARegularPEMFile(t *testing.T) {
	t.Parallel()
	caPEM, _ := generateCAAndLeaf(t)
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, caPEM, 0o600); err != nil {
		t.Fatalf("write CA: %v", err)
	}

	got, err := ReadCAFile(path)
	if err != nil {
		t.Fatalf("ReadCAFile: %v", err)
	}
	if !bytes.Equal(got, caPEM) {
		t.Errorf("read %d bytes, want the %d written", len(got), len(caPEM))
	}
}

func TestReadCAFile_RefusesWhatIsNotARegularFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fifo := filepath.Join(dir, "ca.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	endless := filepath.Join(dir, "ca-endless.pem")
	if err := os.Symlink("/dev/zero", endless); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	cases := []struct {
		name    string
		path    string
		release func()
	}{
		{"a FIFO, which blocks until a writer opens it", fifo, releaseFIFOReader(fifo)},
		{"a device that never ends", "/dev/zero", func() {}},
		{"a link to a device that never ends", endless, func() {}},
		{"a directory", dir, func() {}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := readCAFileWithin(t, tc.path, tc.release)
			if !errors.Is(err, ErrCAFileNotRegular) {
				t.Errorf("err = %v, want ErrCAFileNotRegular", err)
			}
		})
	}
}

func TestReadCAFile_RefusesAFileOverTheCap(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "huge.pem")
	if err := os.WriteFile(path, bytes.Repeat([]byte("A"), MaxCAFileBytes+1), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	if _, err := ReadCAFile(path); !errors.Is(err, ErrCAFileTooLarge) {
		t.Errorf("err = %v, want ErrCAFileTooLarge", err)
	}
}

func TestReadCAFile_ReadsAFileExactlyAtTheCap(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "at-the-cap.pem")
	if err := os.WriteFile(path, bytes.Repeat([]byte("A"), MaxCAFileBytes), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	if data, err := ReadCAFile(path); err != nil || len(data) != MaxCAFileBytes {
		t.Errorf("read %d bytes, err = %v; want all %d bytes", len(data), err, MaxCAFileBytes)
	}
}

func TestBuildHTTPClient_RefusesAFIFOAsTheCA(t *testing.T) {
	t.Parallel()
	fifo := filepath.Join(t.TempDir(), "ca.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := BuildHTTPClient(fifo, false)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrCAFileNotRegular) {
			t.Errorf("err = %v, want ErrCAFileNotRegular", err)
		}
	case <-time.After(caFileReadDeadline):
		releaseFIFOReader(fifo)()
		t.Fatalf("BuildHTTPClient blocked opening a FIFO as the CA")
	}
}
