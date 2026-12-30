package main

import (
	"bytes"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

type source struct {
	name    string
	fset    *token.FileSet
	file    *ast.File
	imports map[string]string
	report  *Report
}

func isProduct(name string) bool {
	return strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") &&
		hasAnyPrefix(name, "cmd/", "internal/") &&
		!hasAnyPrefix(name, "internal/testutil/", "internal/peer/hostilerepo/", "internal/snapshot/", "internal/peer/cassette/")
}

func scanGo(root string, files []string, report *Report) error {
	surfaces, err := readSurfaces(root, files)
	if err != nil {
		return err
	}
	pinned := isPinnedGo(root)
	tests := map[string]bool{}
	var products []*source
	for _, name := range files {
		if !strings.HasSuffix(name, ".go") || strings.Contains(name, "testdata/") || strings.HasPrefix(name, ".context/") {
			continue
		}
		fset := token.NewFileSet()
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			return err
		}
		if pinned {
			report.saw("gofmt")
			if formatted, err := format.Source(raw); err != nil || !bytes.Equal(formatted, raw) {
				report.add("gofmt", name, 1, "file", "not formatted")
			}
		}
		if strings.HasSuffix(name, "_test.go") {
			for _, m := range testDecl.FindAllSubmatch(raw, -1) {
				tests[string(m[1])] = true
			}
			continue
		}
		if !isProduct(name) {
			continue
		}
		file, err := parser.ParseFile(fset, name, raw, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		products = append(products, &source{name: name, fset: fset, file: file, imports: importNames(file), report: report})
	}
	for _, src := range products {
		src.check(surfaces)
		src.citedTests(tests)
	}
	return jsonNames(products, report)
}

func isPinnedGo(root string) bool {
	raw, err := os.ReadFile(filepath.Join(root, "go.mod"))
	return err == nil && strings.Contains(string(raw), "\ntoolchain "+runtime.Version()+"\n")
}

var testDecl = regexp.MustCompile(`(?m)^func ((?:Test|Fuzz|Benchmark)\w*)\(`)

func importNames(file *ast.File) map[string]string {
	out := map[string]string{}
	for _, spec := range file.Imports {
		p, _ := strconv.Unquote(spec.Path.Value)
		name := path.Base(p)
		if spec.Name != nil {
			name = spec.Name.Name
		}
		out[name] = p
	}
	return out
}

func (s *source) line(n ast.Node) int { return s.fset.Position(n.Pos()).Line }

func (s *source) callee(call *ast.CallExpr) (string, string) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		if id, ok := call.Fun.(*ast.Ident); ok {
			return ".", id.Name
		}
		return "", ""
	}
	if id, ok := sel.X.(*ast.Ident); ok {
		if p, ok := s.imports[id.Name]; ok {
			return p, sel.Sel.Name
		}
	}
	return "", sel.Sel.Name
}

func text(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	v, err := strconv.Unquote(lit.Value)
	return v, err == nil
}

func scopeName(d *ast.FuncDecl) string {
	if d.Recv == nil || len(d.Recv.List) == 0 {
		return d.Name.Name
	}
	t := d.Recv.List[0].Type
	if star, ok := t.(*ast.StarExpr); ok {
		t = star.X
	}
	if id, ok := t.(*ast.Ident); ok {
		return id.Name + "." + d.Name.Name
	}
	return d.Name.Name
}

func (s *source) check(surfaces map[string]map[string]bool) {
	for _, decl := range s.file.Decls {
		scope := "package"
		if fn, ok := decl.(*ast.FuncDecl); ok {
			if fn.Body == nil {
				continue
			}
			scope = scopeName(fn)
		}
		s.calls(decl, scope)
		s.literals(decl, scope, surfaces)
		s.compares(decl, scope)
	}
}
