// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package objectvol

import (
	"errors"
	"fmt"
	"strings"
)

var (
	ErrContended     = errors.New("the volume kept changing while saving; too many calls saved it at the same time")
	ErrVolumeDeleted = errors.New("the volume was deleted while the call ran")
	ErrInvalidKey    = errors.New("invalid volume owner or id")
	ErrBaseTooOld    = errors.New("the call started from a volume version that is no longer retained")
	ErrFileNotFound  = errors.New("the volume holds no such file")
	ErrFileTooLarge  = errors.New("the volume file exceeds the download size limit")

	ErrStoreUnavailable = errors.New("the volume store is unavailable")
)

type UnsupportedFormatError struct {
	Manifest int64
	Format   int
}

func (e *UnsupportedFormatError) Error() string {
	return fmt.Sprintf("volume manifest %d uses format %d, which this release cannot read; it reads only format %d", e.Manifest, e.Format, manifestFormat)
}

type ConflictError struct {
	Paths     []string
	Manifest  int64
	PathError error
}

func (e *ConflictError) Error() string {
	if e.PathError != nil {
		return fmt.Sprintf("this call's file changes conflict with the current volume at manifest %d: %v", e.Manifest, e.PathError)
	}
	const maxConflictPaths = 20
	paths := strings.Join(e.Paths[:min(len(e.Paths), maxConflictPaths)], ", ")
	if remaining := len(e.Paths) - maxConflictPaths; remaining > 0 {
		paths += fmt.Sprintf(" and %d more", remaining)
	}
	return fmt.Sprintf("another call changed the same files since this call started (volume now at manifest %d): %s",
		e.Manifest, paths)
}

type LimitError struct {
	Files  int
	Bytes  int64
	Limits Limits
}

func (e *LimitError) Error() string {
	return fmt.Sprintf("the volume holds more than the allowed %d files or %d bytes (found %d files, %d bytes)",
		e.Limits.MaxFiles, e.Limits.MaxBytes, e.Files, e.Bytes)
}

type QuotaError struct {
	GrowthBytes int64
	LeftBytes   int64
}

func (e *QuotaError) Error() string {
	return fmt.Sprintf("saving would add %d bytes, more than the %d bytes left in the user's volume storage quota", e.GrowthBytes, max(e.LeftBytes, 0))
}

type UnsafePathError struct {
	Path   string
	Reason string
}

func (e *UnsafePathError) Error() string {
	return fmt.Sprintf("unsafe volume path %q: %s", e.Path, e.Reason)
}

type CorruptBlobError struct {
	Path string
}

func (e *CorruptBlobError) Error() string {
	return fmt.Sprintf("stored content of %q does not match its recorded size or checksum", e.Path)
}
