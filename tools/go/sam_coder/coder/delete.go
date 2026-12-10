// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package coder

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const createdFileName = "created"

func (w *workspace) createdListPath() string {
	return filepath.Join(stateDir(w.root), createdFileName)
}

func (w *workspace) createdFiles() ([]string, error) {
	data, err := os.ReadFile(w.createdListPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var files []string
	for line := range strings.Lines(string(data)) {
		if line = strings.TrimRight(line, "\r\n"); line != "" {
			files = append(files, line)
		}
	}
	return files, nil
}

func (w *workspace) saveCreatedFiles(files []string) error {
	if err := ensureStateDir(w.root); err != nil {
		return err
	}
	content := ""
	if len(files) > 0 {
		content = strings.Join(files, "\n") + "\n"
	}
	return os.WriteFile(w.createdListPath(), []byte(content), 0o600)
}

func (w *workspace) recordCreated(abs string) error {
	files, err := w.createdFiles()
	if err != nil {
		return err
	}
	rel := w.rel(abs)
	if slices.Contains(files, rel) {
		return nil
	}
	return w.saveCreatedFiles(append(files, rel))
}

func (w *workspace) refuseStateWrite(abs, path string) error {
	rel := w.rel(abs)
	first, _, _ := strings.Cut(rel, "/")
	if strings.EqualFold(first, stateDirName) && !strings.EqualFold(rel, planRelPath) {
		return fmt.Errorf("%s is the coder's own state; only the plan file in it can be changed", path)
	}
	return nil
}

func refuseControlCharacters(path string) error {
	if strings.ContainsAny(path, "\r\n") {
		return fmt.Errorf("path %q has a line break in it", path)
	}
	return nil
}

func (w *workspace) remove(path string) (string, error) {
	abs, err := w.resolve(path)
	if err != nil {
		return "", err
	}
	if within(stateDir(w.root), abs) {
		return "", fmt.Errorf("%s is the coder's own state; it cannot be deleted", path)
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s is a directory; delete removes only files", path)
	}
	files, err := w.createdFiles()
	if err != nil {
		return "", err
	}
	rel := w.rel(abs)
	if !slices.Contains(files, rel) {
		return "", fmt.Errorf("%s existed before this task started or was not created with write; delete removes only files this task created", path)
	}
	if err := os.Remove(abs); err != nil {
		return "", err
	}
	if err := w.saveCreatedFiles(slices.DeleteFunc(files, func(f string) bool { return f == rel })); err != nil {
		return "", err
	}
	return "deleted " + rel, nil
}
