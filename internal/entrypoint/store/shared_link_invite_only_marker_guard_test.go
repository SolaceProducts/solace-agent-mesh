// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const inviteeTable = "shared_link_users"

var placeholderFilters = map[string]bool{"realInvitee": true, "realInviteeSLU": true}

var mayTouchThePlaceholder = map[string]bool{
	"previousReleaseGeneralAccess": true,
	"syncInviteOnlyMarker":         true,
	"SharedLinkUserRepo.Add":       true,
}

type sqlExpr struct {
	pos    token.Pos
	text   string
	idents map[string]bool
}

func collectSQLExprs(n ast.Node) []sqlExpr {
	var out []sqlExpr
	seen := map[ast.Node]bool{}
	ast.Inspect(n, func(node ast.Node) bool {
		if node == nil || seen[node] {
			return true
		}
		switch e := node.(type) {
		case *ast.BinaryExpr:
			if e.Op != token.ADD {
				return true
			}
			expr := sqlExpr{pos: e.Pos(), idents: map[string]bool{}}
			flattenConcat(e, &expr, seen)
			out = append(out, expr)
		case *ast.BasicLit:
			if e.Kind == token.STRING {
				text, _ := strconv.Unquote(e.Value)
				out = append(out, sqlExpr{pos: e.Pos(), text: text})
			}
		}
		return true
	})
	return out
}

func flattenConcat(n ast.Expr, into *sqlExpr, seen map[ast.Node]bool) {
	seen[n] = true
	switch e := n.(type) {
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			flattenConcat(e.X, into, seen)
			flattenConcat(e.Y, into, seen)
		}
	case *ast.BasicLit:
		text, _ := strconv.Unquote(e.Value)
		into.text += text
	case *ast.Ident:
		into.idents[e.Name] = true
	case *ast.ParenExpr:
		flattenConcat(e.X, into, seen)
	}
}

func declName(d ast.Decl) []string {
	switch decl := d.(type) {
	case *ast.FuncDecl:
		if decl.Recv != nil && len(decl.Recv.List) == 1 {
			recv := decl.Recv.List[0].Type
			if star, ok := recv.(*ast.StarExpr); ok {
				recv = star.X
			}
			if id, ok := recv.(*ast.Ident); ok {
				return []string{id.Name + "." + decl.Name.Name}
			}
		}
		return []string{decl.Name.Name}
	case *ast.GenDecl:
		var names []string
		for _, spec := range decl.Specs {
			if vs, ok := spec.(*ast.ValueSpec); ok {
				for _, n := range vs.Names {
					names = append(names, n.Name)
				}
			}
		}
		return names
	}
	return nil
}

func hidesPlaceholder(expr sqlExpr) bool {
	for name := range expr.idents {
		if placeholderFilters[name] {
			return true
		}
	}
	return false
}

func allowed(names []string) bool {
	for _, n := range names {
		if mayTouchThePlaceholder[n] {
			return true
		}
	}
	return false
}

func TestInviteOnlyMarker_EveryInviteeQueryInTheStoreHidesThePlaceholder(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("list store sources: %v", err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, parseErr := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if parseErr != nil {
			t.Fatalf("parse %s: %v", path, parseErr)
		}
		for _, decl := range file.Decls {
			names := declName(decl)
			for _, expr := range collectSQLExprs(decl) {
				if !strings.Contains(expr.text, inviteeTable) {
					continue
				}
				checked++
				if allowed(names) || hidesPlaceholder(expr) {
					continue
				}
				t.Errorf("%s: a query on %s in %v does not hide the invite-only placeholder; add `AND `+realInvitee (or realInviteeSLU for the slu alias), so no list of the people a chat is shared with can show it",
					fset.Position(expr.pos), inviteeTable, names)
			}
		}
	}
	if checked == 0 {
		t.Fatalf("found no query on %s in the store sources; the guard is reading the wrong files", inviteeTable)
	}
}

func TestInviteOnlyMarker_OnlyTheStoreQueriesTheInviteeTable(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	storeDir := filepath.Join(root, "internal", "entrypoint", "store")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "testdata" || name == "webui") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || filepath.Dir(path) == storeDir {
			return nil
		}
		src, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if strings.Contains(string(src), inviteeTable) {
			rel, _ := filepath.Rel(root, path)
			t.Errorf("%s names %s; read invitees through SharedLinkUserRepo, which hides the invite-only placeholder", rel, inviteeTable)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(".")
	if err != nil {
		t.Fatalf("resolve the store directory: %v", err)
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("no go.mod above the store directory")
		}
		dir = parent
	}
}
