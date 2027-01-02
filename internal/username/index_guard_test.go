package username

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoDirectUserNameMapReads fails when production code outside this
// package reads a userNames / UserNames map by index. Writes, range
// loops, and passing the map on are fine: the UI owns its snapshot and
// still patches it. Compose is skipped because it builds a local
// reverse map for MentionsForEdit, and PR #674 is editing that file.
func TestNoDirectUserNameMapReads(t *testing.T) {
	root := moduleRoot(t)
	var hits []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "vendor", "testdata", "docs", "wiki":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "internal/username/") || strings.HasPrefix(rel, "internal/ui/compose/") {
			return nil
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		writes := writeIndexPos(file)
		ast.Inspect(file, func(n ast.Node) bool {
			idx, ok := n.(*ast.IndexExpr)
			if !ok || !isUserNameMap(idx.X) {
				return true
			}
			if writes[idx.Pos()] {
				return true
			}
			hits = append(hits, fset.Position(idx.Pos()).String())
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) > 0 {
		t.Errorf("read user names through username.Lookup / DisplayName / Known, not by indexing the map:\n  %s", strings.Join(hits, "\n  "))
	}
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

func isUserNameMap(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name == "userNames" || e.Name == "UserNames"
	case *ast.SelectorExpr:
		return e.Sel.Name == "userNames" || e.Sel.Name == "UserNames"
	default:
		return false
	}
}

func writeIndexPos(file *ast.File) map[token.Pos]bool {
	writes := map[token.Pos]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}
		for _, lhs := range assign.Lhs {
			if idx, ok := lhs.(*ast.IndexExpr); ok {
				writes[idx.Pos()] = true
			}
		}
		return true
	})
	return writes
}
