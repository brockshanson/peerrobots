//go:build !windows

package procjob

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"testing"
)

func TestContainedWindowsSourceBoundary(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	f, e := parser.ParseFile(token.NewFileSet(), filepath.Join(filepath.Dir(here), "procjob_windows.go"), nil, 0)
	if e != nil {
		t.Fatal(e)
	}
	funcs := map[string]*ast.FuncDecl{}
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok {
			funcs[fn.Name.Name] = fn
		}
	}
	for name, want := range map[string]string{"Start": "false", "StartContained": "true"} {
		fn := funcs[name]
		if fn == nil {
			t.Fatal("missing API", name)
		}
		ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
		if !ok {
			t.Fatal(name)
		}
		call, ok := ret.Results[0].(*ast.CallExpr)
		if !ok || len(call.Args) != 3 {
			t.Fatal(name)
		}
		flag, ok := call.Args[1].(*ast.Ident)
		if !ok || flag.Name != want {
			t.Fatal("legacy/strict policy changed", name)
		}
	}
	fn := funcs["startWithJobFactory"]
	if fn == nil {
		t.Fatal("missing shared implementation")
	}
	resume := token.NoPos
	ast.Inspect(fn, func(n ast.Node) bool {
		if s, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := s.X.(*ast.Ident); ok && id.Name == "procNtResumeProcess" && s.Sel.Name == "Call" {
				resume = s.Pos()
			}
		}
		return true
	})
	found := false
	for _, statement := range fn.Body.List {
		branch, ok := statement.(*ast.IfStmt)
		if !ok || branch.Pos() >= resume {
			continue
		}
		guard, ok := branch.Cond.(*ast.BinaryExpr)
		if !ok || guard.Op != token.LAND {
			continue
		}
		id, ok := guard.X.(*ast.Ident)
		if !ok || id.Name != "requireJob" {
			continue
		}
		kill, wait, returned := false, false, false
		ast.Inspect(branch.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				if x.Sel.Name == "Kill" {
					kill = true
				}
				if x.Sel.Name == "Wait" {
					wait = true
				}
			case *ast.ReturnStmt:
				returned = true
			}
			return true
		})
		if kill && wait && returned {
			found = true
		}
	}
	if !found || resume == token.NoPos {
		t.Fatal("strict failure must kill, reap and return before resume")
	}
}
