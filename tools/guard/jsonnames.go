package main

import (
	"go/ast"
	"path"
	"strings"
)

type structInfo struct {
	src    *source
	spec   *ast.TypeSpec
	fields *ast.StructType
	tagged bool
}

func jsonNames(products []*source, report *Report) error {
	types := map[string]*structInfo{}
	for _, src := range products {
		for _, decl := range src.file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gen.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				if st, ok := ts.Type.(*ast.StructType); ok {
					info := &structInfo{src: src, spec: ts, fields: st}
					for _, f := range st.Fields.List {
						info.tagged = info.tagged || hasJSONTag(f)
					}
					types[path.Dir(src.name)+"."+ts.Name.Name] = info
				}
			}
		}
	}
	held := map[*structInfo]bool{}
	for _, info := range types {
		if !info.tagged {
			continue
		}
		for _, f := range info.fields.Fields.List {
			if f.Tag == nil || !hasJSONTag(f) || strings.Contains(f.Tag.Value, `json:"-"`) {
				continue
			}
			if target := types[info.src.typeKey(f.Type)]; target != nil {
				held[target] = true
			}
		}
	}
	for _, info := range types {
		if !info.tagged && !held[info] {
			continue
		}
		for _, f := range info.fields.Fields.List {
			for _, name := range f.Names {
				if !name.IsExported() {
					continue
				}
				report.saw("json-name")
				if !hasJSONTag(f) {
					report.add("json-name", info.src.name, info.src.line(f), info.spec.Name.Name, "%s.%s has no json tag", info.spec.Name.Name, name.Name)
				}
			}
		}
	}
	return nil
}

func hasJSONTag(f *ast.Field) bool {
	return f.Tag != nil && strings.Contains(f.Tag.Value, `json:"`)
}

func (s *source) typeKey(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.StarExpr:
		return s.typeKey(t.X)
	case *ast.ArrayType:
		return s.typeKey(t.Elt)
	case *ast.MapType:
		return s.typeKey(t.Value)
	case *ast.Ident:
		return path.Dir(s.name) + "." + t.Name
	case *ast.SelectorExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return strings.TrimPrefix(s.imports[id.Name], "github.com/peerrobots/peerrobots/") + "." + t.Sel.Name
		}
	}
	return ""
}
