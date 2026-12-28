package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"sort"
	"strings"
)

// sourceRange returns the original bytes for an AST node. Hashing source
// rather than pretty-printed AST preserves semantic changes and keeps the
// manifest independently reproducible from the checked-out file.
func sourceRange(fset *token.FileSet, source []byte, node ast.Node) ([]byte, error) {
	start := fset.File(node.Pos()).Offset(node.Pos())
	end := fset.File(node.End()).Offset(node.End())
	if start < 0 || end < start || end > len(source) {
		return nil, fmt.Errorf("invalid source positions")
	}
	return source[start:end], nil
}

func calledName(expr ast.Expr) string {
	switch call := expr.(type) {
	case *ast.Ident:
		return call.Name
	case *ast.IndexExpr:
		return calledName(call.X)
	case *ast.IndexListExpr:
		return calledName(call.X)
	default:
		return ""
	}
}

func buildTags(source []byte) [][]byte {
	var tags [][]byte
	for _, line := range bytes.Split(source, []byte("\n")) {
		trimmed := bytes.TrimSpace(line)
		if bytes.HasPrefix(trimmed, []byte("//go:build")) || bytes.HasPrefix(trimmed, []byte("// +build")) {
			tags = append(tags, append([]byte(nil), trimmed...))
		}
	}
	return tags
}

func writePart(output *bytes.Buffer, label string, content []byte) {
	fmt.Fprintf(output, "-- %s --\n", label)
	output.Write(content)
	output.WriteByte('\n')
}

func main() {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: protect_ast.go <file> <test-function>")
		os.Exit(2)
	}
	path, name := args[0], args[1]
	var source []byte
	var err error
	if path == "-" {
		source, err = io.ReadAll(os.Stdin)
	} else {
		source, err = os.ReadFile(path)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, source, parser.ParseComments)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	functions := make(map[string]*ast.FuncDecl)
	var target *ast.FuncDecl
	for _, declaration := range file.Decls {
		function, ok := declaration.(*ast.FuncDecl)
		if !ok {
			continue
		}
		// Only package functions can be reached by an unqualified helper call.
		// Methods may legitimately share a name across receiver types.
		if function.Recv != nil {
			continue
		}
		if _, exists := functions[function.Name.Name]; exists {
			fmt.Fprintf(os.Stderr, "function %q is ambiguous in %s\n", function.Name.Name, path)
			os.Exit(2)
		}
		functions[function.Name.Name] = function
		if function.Name.Name != name {
			continue
		}
		if target != nil {
			fmt.Fprintf(os.Stderr, "test function %q is ambiguous in %s\n", name, path)
			os.Exit(2)
		}
		target = function
	}
	if target == nil {
		fmt.Fprintf(os.Stderr, "test function %q is absent from %s\n", name, path)
		os.Exit(2)
	}

	visited := map[string]bool{name: true}
	var visit func(*ast.FuncDecl)
	visit = func(function *ast.FuncDecl) {
		ast.Inspect(function.Body, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			called := calledName(call.Fun)
			helper, exists := functions[called]
			if exists && !visited[called] {
				visited[called] = true
				visit(helper)
			}
			return true
		})
	}
	visit(target)

	var output bytes.Buffer
	writePart(&output, "build-tags", bytes.Join(buildTags(source), []byte("\n")))
	writePart(&output, "package", []byte(file.Name.Name))
	for _, declaration := range file.Decls {
		general, ok := declaration.(*ast.GenDecl)
		if !ok || (general.Tok != token.CONST && general.Tok != token.VAR) {
			continue
		}
		content, err := sourceRange(fset, source, general)
		if err != nil {
			fmt.Fprintf(os.Stderr, "package data in %s has %v\n", path, err)
			os.Exit(2)
		}
		writePart(&output, "package-data", content)
	}
	targetSource, err := sourceRange(fset, source, target)
	if err != nil {
		fmt.Fprintf(os.Stderr, "test function %q has %v in %s\n", name, err, path)
		os.Exit(2)
	}
	writePart(&output, "test "+name, targetSource)
	helpers := make([]string, 0, len(visited)-1)
	for helper := range visited {
		if helper != name {
			helpers = append(helpers, helper)
		}
	}
	sort.Strings(helpers)
	for _, helperName := range helpers {
		content, err := sourceRange(fset, source, functions[helperName])
		if err != nil {
			fmt.Fprintf(os.Stderr, "helper %q has %v in %s\n", helperName, err, path)
			os.Exit(2)
		}
		writePart(&output, "helper "+helperName, content)
	}
	var skips []string
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !strings.HasPrefix(selector.Sel.Name, "Skip") {
			return true
		}
		content, err := sourceRange(fset, source, call)
		if err == nil {
			skips = append(skips, string(content))
		}
		return true
	})
	sort.Strings(skips)
	for _, skip := range skips {
		writePart(&output, "skip", []byte(skip))
	}
	if _, err := os.Stdout.Write(output.Bytes()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
}
