// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package objectvol

import (
	"path"
	"runtime"
	"strings"
	"unicode/utf8"
)

const maxPathBytes = 1024

var windowsReservedNames = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true, "com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true, "lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

func validSum(sum string) bool {
	if len(sum) != 64 {
		return false
	}
	return strings.IndexFunc(sum, func(c rune) bool {
		return (c < '0' || c > '9') && (c < 'a' || c > 'f')
	}) < 0
}

func checkRelPath(p string) error {
	reason := relPathProblem(p, runtime.GOOS == "windows")
	if reason == "" {
		return nil
	}
	return &UnsafePathError{Path: p, Reason: reason}
}

func relPathProblem(p string, windows bool) string {
	switch {
	case p == "" || p == ".":
		return "empty"
	case !utf8.ValidString(p):
		return "is not valid UTF-8"
	case len(p) > maxPathBytes:
		return "too long"
	case strings.ContainsAny(p, "\\\x00"):
		return "contains a backslash or NUL"
	case path.IsAbs(p):
		return "absolute"
	case path.Clean(p) != p:
		return "not in clean form"
	case p == ".." || strings.HasPrefix(p, "../"):
		return "leaves the volume"
	case windows && hasWindowsReservedName(p):
		return "uses a name Windows reserves"
	}
	return ""
}

func hasWindowsReservedName(p string) bool {
	for part := range strings.SplitSeq(p, "/") {
		stem, _, _ := strings.Cut(strings.ToLower(part), ".")
		if windowsReservedNames[stem] || strings.ContainsAny(part, "<>:\"|?*") {
			return true
		}
	}
	return false
}

func checkManifestPaths(files map[string]FileEntry) error {
	for p := range files {
		if err := checkRelPath(p); err != nil {
			return err
		}
		if !validSum(files[p].SHA256) || files[p].Size < 0 {
			return &UnsafePathError{Path: p, Reason: "malformed checksum or size"}
		}
		for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
			if _, isFile := files[dir]; isFile {
				return &UnsafePathError{Path: p, Reason: "a parent folder is recorded as a file"}
			}
		}
	}
	return nil
}

func validKeySegment(s string) bool {
	if s == "" || s == "." || s == ".." || len(s) > 128 {
		return false
	}
	return strings.IndexFunc(s, func(c rune) bool { return !keyChar(c) }) < 0
}

func keyChar(c rune) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.'
}
