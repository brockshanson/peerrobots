package claude

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"sort"
	"testing"
)

func TestPackageNeverExecsClaudeWithoutTheGate(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatalf("glob *_test.go: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no test files found — this guard cannot have run against anything")
	}
	sort.Strings(files)

	funcs := map[string]*ast.FuncDecl{}
	var testFuncs []string
	testNameRE := regexp.MustCompile(`^Test`)

	for _, path := range files {
		if path == "roster_gate_guard_test.go" {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			funcs[fn.Name.Name] = fn
			if testNameRE.MatchString(fn.Name.Name) {
				testFuncs = append(testFuncs, fn.Name.Name)
			}
		}
	}

	spawnsMemo := map[string]bool{}
	gatedMemo := map[string]bool{}
	visiting := map[string]bool{}

	var spawnsClaude func(name string) bool
	spawnsClaude = func(name string) bool {
		if v, ok := spawnsMemo[name]; ok {
			return v
		}
		fn, ok := funcs[name]
		if !ok {
			return false
		}
		if visiting[name] {
			return false
		}
		visiting[name] = true
		defer delete(visiting, name)

		result := false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if result {
				return false
			}
			if call, ok := n.(*ast.CallExpr); ok {
				if isExecClaudeCall(call) {
					result = true
					return false
				}
				if callee := calleeName(call); callee != "" && callee != name {
					if spawnsClaude(callee) {
						result = true
						return false
					}
				}
			}
			return true
		})
		spawnsMemo[name] = result
		return result
	}

	var isGated func(name string) bool
	isGated = func(name string) bool {
		if v, ok := gatedMemo[name]; ok {
			return v
		}
		fn, ok := funcs[name]
		if !ok {
			return false
		}
		if visiting[name] {
			return false
		}
		visiting[name] = true
		defer delete(visiting, name)

		result := false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if result {
				return false
			}
			switch v := n.(type) {
			case *ast.BasicLit:
				if v.Kind == token.STRING && v.Value == `"PEER_TEST_CLAUDE_FENCE_PROBES"` {
					result = true
					return false
				}
			case *ast.CallExpr:
				if callee := calleeName(v); callee == "requireClaudeProbeEnv" {
					result = true
					return false
				} else if callee != "" && callee != name {
					if isGated(callee) {
						result = true
						return false
					}
				}
			}
			return true
		})
		gatedMemo[name] = result
		return result
	}

	var offenders []string
	for _, name := range testFuncs {
		if spawnsClaude(name) && !isGated(name) {
			offenders = append(offenders, name)
		}
	}
	sort.Strings(offenders)
	if len(offenders) != 0 {
		t.Fatalf("these test functions reach a `claude` subprocess spawn without ever reaching "+
			"requireClaudeProbeEnv/PEER_TEST_CLAUDE_FENCE_PROBES in their call graph: %v", offenders)
	}
}

func isExecClaudeCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok || pkg.Name != "exec" {
		return false
	}
	switch sel.Sel.Name {
	case "Command", "CommandContext", "LookPath":
	default:
		return false
	}
	for _, arg := range call.Args {
		if lit, ok := arg.(*ast.BasicLit); ok && lit.Kind == token.STRING && lit.Value == `"claude"` {
			return true
		}
	}
	return false
}

func calleeName(call *ast.CallExpr) string {
	id, ok := call.Fun.(*ast.Ident)
	if !ok {
		return ""
	}
	return id.Name
}
