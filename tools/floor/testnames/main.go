// Command testnames indexes Go test declarations without building or running
// the packages. Include tagged and foreign-platform files in the same pass.
// A name it can't resolve from this module's own source marks the parent test as
// unresolved. It never stands for a subtest that may not exist.
package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

func isTest(f *ast.FuncDecl) bool {
	name := f.Name.Name
	if !strings.HasPrefix(name, "Test") || f.Recv != nil || f.Type.TypeParams.NumFields() != 0 || f.Type.Params.NumFields() != 1 || f.Type.Results.NumFields() != 0 || f.Body == nil {
		return false
	}
	if r, _ := utf8.DecodeRuneInString(name[len("Test"):]); unicode.IsLower(r) {
		return false
	}
	ptr, ok := f.Type.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	switch x := ptr.X.(type) {
	case *ast.Ident:
		return x.Name == "T"
	case *ast.SelectorExpr:
		return x.Sel.Name == "T"
	}
	return false
}

func literal(x ast.Expr) (string, bool) {
	s, ok := x.(*ast.BasicLit)
	if !ok || s.Kind != token.STRING {
		return "", false
	}
	text, err := strconv.Unquote(s.Value)
	return text, err == nil
}

func declared(x ast.Expr) ast.Expr {
	if id, ok := x.(*ast.Ident); ok && id.Obj != nil {
		switch decl := id.Obj.Decl.(type) {
		case *ast.ValueSpec:
			if len(decl.Values) == 1 {
				return decl.Values[0]
			}
		case *ast.TypeSpec:
			return decl.Type
		case *ast.AssignStmt:
			if len(decl.Rhs) == 1 {
				return decl.Rhs[0]
			}
		}
	}
	return x
}

func tableField(table *ast.CompositeLit, row ast.Expr, field string) ast.Expr {
	values, ok := row.(*ast.CompositeLit)
	if !ok {
		return nil
	}
	for _, item := range values.Elts {
		if kv, ok := item.(*ast.KeyValueExpr); ok {
			if key, ok := kv.Key.(*ast.Ident); ok && key.Name == field {
				return kv.Value
			}
		}
	}
	if array, ok := table.Type.(*ast.ArrayType); ok {
		if typ, ok := declared(array.Elt).(*ast.StructType); ok {
			index := 0
			for _, f := range typ.Fields.List {
				if len(f.Names) == 0 {
					return nil
				}
				for _, name := range f.Names {
					if name.Name == field && index < len(values.Elts) {
						return values.Elts[index]
					}
					index++
				}
			}
		}
	}
	return nil
}

func (src testFile) caseNames(label ast.Expr) []string {
	if text, ok := literal(label); ok {
		return []string{text}
	}
	if sum, ok := label.(*ast.BinaryExpr); ok && sum.Op == token.ADD {
		return src.joinedNames(sum)
	}
	if conv, ok := label.(*ast.CallExpr); ok && len(conv.Args) == 1 {
		if fn, ok := conv.Fun.(*ast.Ident); ok && fn.Name == "string" {
			label = conv.Args[0]
		}
	}
	field := ""
	if sel, ok := label.(*ast.SelectorExpr); ok {
		field, label = sel.Sel.Name, sel.X
	}
	id, ok := label.(*ast.Ident)
	if !ok || id.Obj == nil {
		return nil
	}
	decl, ok := id.Obj.Decl.(*ast.AssignStmt)
	if !ok || len(decl.Lhs) == 0 || len(decl.Rhs) != 1 {
		return nil
	}
	loop, ok := decl.Rhs[0].(*ast.UnaryExpr)
	if !ok || loop.Op != token.RANGE {
		return nil
	}
	table, ok := declared(loop.X).(*ast.CompositeLit)
	if !ok {
		return nil
	}
	first, ok := decl.Lhs[0].(*ast.Ident)
	key := ok && first.Obj == id.Obj
	_, isMap := table.Type.(*ast.MapType)
	if key && !isMap {
		return nil
	}
	rows := make([]string, 0, len(table.Elts))
	for _, row := range table.Elts {
		if kv, ok := row.(*ast.KeyValueExpr); ok {
			if key {
				row = kv.Key
			} else {
				row = kv.Value
			}
		}
		if field != "" {
			row = tableField(table, row, field)
		}
		text, ok := src.value(row)
		if !ok {
			return nil
		}
		rows = append(rows, text)
	}
	return rows
}

// joinedNames expands a name such as policy+"/"+seat. Two parts from one loop
// would pair rows that never run together, so it leaves that name unresolved.
func (src testFile) joinedNames(sum *ast.BinaryExpr) []string {
	loops := map[any]bool{}
	repeated := false
	ast.Inspect(sum, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Obj != nil {
			repeated = repeated || loops[id.Obj.Decl]
			loops[id.Obj.Decl] = true
		}
		return true
	})
	if repeated {
		return nil
	}
	var names []string
	for _, left := range src.caseNames(sum.X) {
		for _, right := range src.caseNames(sum.Y) {
			names = append(names, left+right)
		}
	}
	return names
}

func (src testFile) register(names map[string]bool, prefix string, body *ast.BlockStmt) {
	names[prefix] = names[prefix] || body == nil
	if body == nil {
		return
	}
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Run" {
			return true
		}
		labels := src.caseNames(call.Args[0])
		if labels == nil {
			names[prefix] = true
			return false
		}
		for _, name := range labels {
			name = strings.Map(func(r rune) rune {
				if unicode.IsSpace(r) {
					return '_'
				}
				return r
			}, name)
			child := prefix + "/" + name
			if fn, ok := call.Args[1].(*ast.FuncLit); ok {
				src.register(names, child, fn.Body)
			} else {
				names[child] = true
			}
		}
		return false
	})
}

type testFile struct {
	dir, root, module string
	file              *ast.File
	values            map[string]map[string]string
}

func (src testFile) value(expr ast.Expr) (string, bool) {
	dir := src.dir
	if name, ok := expr.(*ast.SelectorExpr); ok {
		alias, ok := name.X.(*ast.Ident)
		if !ok || src.module == "" {
			return "", false
		}
		dir = ""
		for _, imp := range src.file.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			pkg := filepath.Base(path)
			if imp.Name != nil {
				pkg = imp.Name.Name
			}
			rel, local := strings.CutPrefix(path, src.module+"/")
			if pkg == alias.Name && local && filepath.IsLocal(rel) {
				dir = filepath.Join(src.root, rel)
				break
			}
		}
		if dir == "" {
			return "", false
		}
		expr = name.Sel
	}
	id, ok := expr.(*ast.Ident)
	if !ok {
		return literal(expr)
	}
	if src.values[dir] == nil {
		src.values[dir] = constantStrings(dir)
	}
	text, ok := src.values[dir][id.Name]
	return text, ok
}

func constantStrings(dir string) map[string]string {
	out := map[string]string{}
	if physical, err := filepath.EvalSymlinks(dir); err != nil || physical != dir {
		return out
	}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, entry.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		for _, d := range file.Decls {
			decl, ok := d.(*ast.GenDecl)
			if !ok || decl.Tok != token.CONST {
				continue
			}
			for _, spec := range decl.Specs {
				v := spec.(*ast.ValueSpec)
				for i, e := range v.Values {
					if text, ok := literal(e); ok && i < len(v.Names) {
						key := v.Names[i].Name
						if old, exists := out[key]; exists && old != text {
							return map[string]string{}
						}
						out[key] = text
					}
				}
			}
		}
	}
	return out
}

func index(dir, root, module string) (map[string]bool, error) {
	src := testFile{dir: dir, root: root, module: module, values: make(map[string]map[string]string)}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, entry := range files {
		name := entry.Name()
		if !entry.Type().IsRegular() || name[0] == '_' || name[0] == '.' || !strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, 0)
		if err != nil {
			return nil, err
		}
		src.file = file
		for _, decl := range file.Decls {
			if f, ok := decl.(*ast.FuncDecl); ok && isTest(f) {
				src.register(names, f.Name.Name, f.Body)
			}
		}
	}
	return names, nil
}

func run() error {
	if len(os.Args) != 3 {
		return fmt.Errorf("expected source root and module path")
	}
	var dirs []string
	if err := json.NewDecoder(os.Stdin).Decode(&dirs); err != nil {
		return err
	}
	byDir := make(map[string]map[string]bool)
	for _, dir := range dirs {
		names, err := index(dir, os.Args[1], os.Args[2])
		if err != nil {
			return err
		}
		byDir[dir] = names
	}
	return json.NewEncoder(os.Stdout).Encode(byDir)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
