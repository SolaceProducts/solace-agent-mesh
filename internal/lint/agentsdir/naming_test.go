// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentsdir

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const agentsRoot = "../../../.agents"

var lowercaseHyphenated = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

var namesFixedByOtherTools = map[string]bool{
	"README.md": true,
	"AGENTS.md": true,
	".gitkeep":  true,
}

func nameProblem(rel string, isDir bool) string {
	hook, inHooks := strings.CutPrefix(rel, "hooks/")
	if inHooks && (isDir || strings.Contains(hook, "/")) {
		return "hooks are .sh files directly in hooks/"
	}
	name := rel[strings.LastIndex(rel, "/")+1:]
	if isDir {
		if !lowercaseHyphenated.MatchString(name) {
			return "folder names are lowercase words joined by hyphens"
		}
		return ""
	}
	if namesFixedByOtherTools[name] {
		return ""
	}
	extension := ".md"
	if inHooks {
		extension = ".sh"
	}
	stem, hasExtension := strings.CutSuffix(name, extension)
	if !hasExtension {
		return "only " + extension + " files belong here"
	}
	if !lowercaseHyphenated.MatchString(stem) {
		return "file names are lowercase words joined by hyphens, ending in " + extension
	}
	return ""
}

func isLinkedSkillFolder(path, rel string, d fs.DirEntry) bool {
	if d.Type()&fs.ModeSymlink == 0 || !isSkillFolder(rel) {
		return false
	}
	target, err := os.Stat(path)
	return err == nil && target.IsDir()
}

func isSkillFolder(rel string) bool {
	parts := strings.Split(rel, "/")
	return len(parts) == 2 && parts[0] == "skills"
}

func TestNameProblem(t *testing.T) {
	cases := []struct {
		rel   string
		isDir bool
		ok    bool
	}{
		{"rules", true, true},
		{"rules/backend", true, true},
		{"rules/backend/go.md", false, true},
		{"rules/authoring/writing-rules.md", false, true},
		{"rules/backend/api-standards-v2.md", false, true},
		{"skills/dev-up", true, true},
		{"rules/security/rbac-scopes.md", false, true},
		{"README.md", false, true},
		{"rules/backend/.gitkeep", false, true},
		{"hooks/go-lint.sh", false, true},

		{"rules/Backend", true, false},
		{"rules/back_end", true, false},
		{"skills/devUp", true, false},
		{"skills/dev--up", true, false},
		{"skills/-dev-up", true, false},
		{"rules/backend/Go.md", false, false},
		{"rules/backend/api_standards.md", false, false},
		{"rules/backend/api standards.md", false, false},
		{"rules/backend/go.MD", false, false},
		{"rules/backend/go.txt", false, false},
		{"rules/security/rbac-scopes-.md", false, false},
		{"hooks/go_lint.sh", false, false},
		{"hooks/go-lint.md", false, false},
		{"rules/backend/go.sh", false, false},
		{"hooks/sub", true, false},
		{"hooks/sub/go-lint.sh", false, false},
	}
	for _, c := range cases {
		problem := nameProblem(c.rel, c.isDir)
		if c.ok && problem != "" {
			t.Errorf("%s: want accepted, got %q", c.rel, problem)
		}
		if !c.ok && problem == "" {
			t.Errorf("%s: want rejected, got accepted", c.rel)
		}
	}
}

func TestIsLinkedSkillFolder(t *testing.T) {
	root := t.TempDir()
	skills := filepath.Join(root, "skills")
	if err := os.MkdirAll(filepath.Join(root, "real-skill"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "file.md"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(skills, "plain-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		"to-dir":   filepath.Join(root, "real-skill"),
		"to-file":  filepath.Join(root, "file.md"),
		"dangling": filepath.Join(root, "missing"),
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(skills, name)); err != nil {
			t.Fatal(err)
		}
	}
	nested := filepath.Join(skills, "plain-dir", "to-dir")
	if err := os.Symlink(filepath.Join(root, "real-skill"), nested); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		rel  string
		want bool
	}{
		{"skills/to-dir", true},
		{"skills/to-file", false},
		{"skills/dangling", false},
		{"skills/plain-dir", false},
		{"skills/plain-dir/to-dir", false},
	}
	for _, c := range cases {
		path := filepath.Join(root, filepath.FromSlash(c.rel))
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := isLinkedSkillFolder(path, c.rel, fs.FileInfoToDirEntry(info)); got != c.want {
			t.Errorf("%s: isLinkedSkillFolder = %v, want %v", c.rel, got, c.want)
		}
	}
}

func TestAgentsTreeNaming(t *testing.T) {
	if _, err := os.Stat(agentsRoot); os.IsNotExist(err) {
		t.Skip(".agents is not part of the published source tree")
	}
	err := filepath.WalkDir(agentsRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == agentsRoot {
			return err
		}
		rel, err := filepath.Rel(agentsRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if problem := nameProblem(rel, d.IsDir() || isLinkedSkillFolder(path, rel, d)); problem != "" {
			t.Errorf(".agents/%s: %s", rel, problem)
		}
		if d.IsDir() && isSkillFolder(rel) {
			return fs.SkipDir
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", agentsRoot, err)
	}
}
