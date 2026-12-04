package game

import (
	"bufio"
	"bytes"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// TestNoFloatArithmetic keeps float64 arithmetic out of the game (ADR 0008):
// amounts are computed by magnitude only. In the package's non-test files
// no operator may take a floating-point operand, nothing may import math,
// there are no floating-point literals, builtin min and max take no
// floating-point argument, and nothing calls strconv.ParseFloat. Converting a count to float64
// for Arithmetic.Scale, and carrying a mantissa, stay allowed.
func TestNoFloatArithmetic(t *testing.T) {
	fsys := os.DirFS(".")
	names, err := fs.Glob(fsys, "*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
		for _, imp := range f.Imports {
			if imp.Path.Value == `"math"` || strings.HasPrefix(imp.Path.Value, `"math/`) {
				t.Errorf("%s imports %s", name, imp.Path.Value)
			}
		}
	}
	if len(files) == 0 {
		t.Fatal("no source files checked")
	}
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Uses: map[*ast.Ident]types.Object{}}
	conf := types.Config{Importer: importer.ForCompiler(fset, "gc", exportData(t))}
	if _, err := conf.Check("game", fset, files, info); err != nil {
		t.Fatalf("type-check: %v", err)
	}
	isFloat := func(e ast.Expr) bool {
		tv, ok := info.Types[e]
		if !ok || tv.Type == nil {
			return false
		}
		b, ok := tv.Type.Underlying().(*types.Basic)
		return ok && b.Info()&types.IsFloat != 0
	}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			bad := false
			switch n := n.(type) {
			case *ast.BasicLit:
				bad = n.Kind == token.FLOAT
			case *ast.BinaryExpr:
				bad = isFloat(n.X) || isFloat(n.Y)
			case *ast.UnaryExpr:
				bad = isFloat(n.X)
			case *ast.CallExpr:
				bad = floatCall(info, n, isFloat)
			case *ast.IncDecStmt:
				bad = isFloat(n.X)
			case *ast.AssignStmt:
				if n.Tok != token.ASSIGN && n.Tok != token.DEFINE {
					for _, l := range n.Lhs {
						bad = bad || isFloat(l)
					}
				}
			}
			if bad {
				t.Errorf("%s: floating-point arithmetic", fset.Position(n.Pos()))
			}
			return true
		})
	}
}

// floatCall reports a call of builtin min or max with a floating-point
// argument, or of strconv.ParseFloat.
func floatCall(info *types.Info, call *ast.CallExpr, isFloat func(ast.Expr) bool) bool {
	var id *ast.Ident
	switch f := call.Fun.(type) {
	case *ast.Ident:
		id = f
	case *ast.SelectorExpr:
		id = f.Sel
	default:
		return false
	}
	switch obj := info.Uses[id].(type) {
	case *types.Builtin:
		if obj.Name() == "min" || obj.Name() == "max" {
			return slices.ContainsFunc(call.Args, isFloat)
		}
	case *types.Func:
		return obj.Pkg() != nil && obj.Pkg().Path() == "strconv" && obj.Name() == "ParseFloat"
	}
	return false
}

// exportData finds the compiler's export data of the package's imports
// through go list, which builds them, so the type check sees every type.
func exportData(t *testing.T) func(path string) (io.ReadCloser, error) {
	t.Helper()
	out, err := exec.Command("go", "list", "-export", "-deps", "-f", "{{.ImportPath}} {{.Export}}", ".").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	files := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		if path, file, ok := strings.Cut(sc.Text(), " "); ok && file != "" {
			files[path] = file
		}
	}
	return func(path string) (io.ReadCloser, error) {
		file, ok := files[path]
		if !ok {
			return nil, fs.ErrNotExist
		}
		return os.Open(file) //nolint:gosec // a path from go list's export data
	}
}
