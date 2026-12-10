// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package sdkvendor

import (
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestVendoredGoSDKImportsOnlyTheStandardLibrary(t *testing.T) {
	liveDir := filepath.Join("..", "..", "pkg", "samtoolsdk")
	entries, err := os.ReadDir(liveDir)
	if err != nil {
		t.Fatalf("read live SDK dir %s: %v", liveDir, err)
	}

	checked := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || isMainModuleOnly(name) {
			continue
		}
		checked++
		file, parseErr := parser.ParseFile(token.NewFileSet(), filepath.Join(liveDir, name), nil, parser.ImportsOnly)
		if parseErr != nil {
			t.Errorf("parse %s: %v", name, parseErr)
			continue
		}
		for _, imp := range file.Imports {
			path, unquoteErr := strconv.Unquote(imp.Path.Value)
			if unquoteErr != nil {
				t.Errorf("%s: bad import literal %s", name, imp.Path.Value)
				continue
			}
			first, _, _ := strings.Cut(path, "/")
			if strings.Contains(first, ".") {
				t.Errorf("%s imports %q: vendored SDK files must import only the standard library; move main-module code to a file listed in mainModuleOnlySDKFiles", name, path)
			}
		}
	}
	if checked == 0 {
		t.Fatalf("checked no vendored SDK files in %s", liveDir)
	}
}

func TestVendoredGoSDKBuildsAsAStandaloneModule(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go binary not found")
	}
	toolDir := t.TempDir()
	if err = ForceGoSDK(toolDir); err != nil {
		t.Fatalf("ForceGoSDK: %v", err)
	}
	sdkDir := filepath.Join(toolDir, VendorDirName(), GoSDKDirName())

	cmd := exec.Command(goBin, "build", "./...")
	cmd.Dir = sdkDir
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOWORK=off", "GOPROXY=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("vendored SDK does not build standalone: %v\n%s", err, out)
	}
}
