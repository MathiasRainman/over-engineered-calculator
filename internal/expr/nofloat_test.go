package expr_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"strings"
	"testing"
)

// TestNoFloat keeps binary floating point out of the arithmetic: no
// non-test file may import "math" or name float32 or float64.
func TestNoFloat(test *testing.T) {
	fsys := os.DirFS(".")
	files, err := fs.Glob(fsys, "*.go")
	if err != nil {
		test.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := fs.ReadFile(fsys, name)
		if err != nil {
			test.Fatal(err)
		}
		file, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			test.Fatal(err)
		}
		checked++
		for _, imp := range file.Imports {
			if imp.Path.Value == `"math"` {
				test.Errorf("%s imports math", name)
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			switch typed := node.(type) {
			case *ast.Ident:
				if typed.Name == "float32" || typed.Name == "float64" {
					test.Errorf("%s: %s uses %s", fset.Position(typed.Pos()), name, typed.Name)
				}
			case *ast.BasicLit:
				if typed.Kind == token.FLOAT {
					test.Errorf("%s: floating-point literal %s", fset.Position(typed.Pos()), typed.Value)
				}
			}
			return true
		})
	}
	if checked == 0 {
		test.Fatal("no source files checked")
	}
}
