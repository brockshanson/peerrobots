package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	selectorName   = "zzfloormut"
	selectorDir    = "internal/" + selectorName
	helperPrefix   = "zzmut"
	selectorSuffix = ".zzfloormut"
)

const selectorSource = `// Package zzfloormut exists only inside a floor mutation overlay.
package zzfloormut

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

var ID = id()

// Var picks a package variable's value. Every candidate is evaluated, so the
// rewriter only offers it expressions without side effects.
func Var[T any](original T, mutants ...Candidate[T]) T {
	for _, m := range mutants {
		if m.ID == ID {
			return m.Value
		}
	}
	return original
}

type Candidate[T any] struct {
	ID    int
	Value T
}

// Mutant lets the element type come from the value, as the original's does.
func Mutant[T any](id int, value T) Candidate[T] { return Candidate[T]{id, value} }

func id() int {
	exe, err := os.Executable()
	if err != nil {
		return -1
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	name, ok := strings.CutPrefix(filepath.Base(filepath.Dir(exe)), "zzmutant-")
	if !ok {
		beside, err := os.ReadFile(exe + ".zzfloormut")
		if err != nil {
			return -1
		}
		name = string(beside)
	}
	n, err := strconv.Atoi(name)
	if err != nil {
		return -1
	}
	return n
}
`

var moduleLine = regexp.MustCompile(`(?m)^module\s+"?([^\s"]+)"?`)

func modulePath(goMod string) (string, error) {
	data, err := os.ReadFile(goMod)
	if err != nil {
		return "", err
	}
	m := moduleLine.FindSubmatch(data)
	if m == nil {
		return "", fmt.Errorf("%s has no module line", goMod)
	}
	return string(m[1]), nil
}

type source struct {
	text []byte
	fset *token.FileSet
	file *ast.File
}

func parse(name string, text []byte) (*source, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, text, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	return &source{text: text, fset: fset, file: file}, nil
}

func (s *source) offset(p token.Pos) int { return s.fset.File(p).Offset(p) }

func (s *source) slice(from, to token.Pos) string {
	return string(s.text[s.offset(from):s.offset(to)])
}

func (s *source) line(p token.Pos) int { return s.fset.PositionFor(p, false).Line }

type edit struct {
	from, to int
	text     string
}

type change struct {
	decl int
	orig *ast.ValueSpec
	spec *ast.ValueSpec
}

func changes(orig, mutant *source) ([]change, string) {
	if len(orig.file.Decls) != len(mutant.file.Decls) || orig.file.Name.Name != mutant.file.Name.Name {
		return nil, "changes the set of declarations"
	}
	if directives(orig) != directives(mutant) {
		return nil, "changes a compiler directive"
	}
	var changed []change
	for i, od := range orig.file.Decls {
		md := mutant.file.Decls[i]
		of, isFunc := od.(*ast.FuncDecl)
		mf, bothFunc := md.(*ast.FuncDecl)
		if isFunc != bothFunc {
			return nil, "changes the set of declarations"
		}
		if !isFunc || of.Body == nil || mf.Body == nil {
			if orig.slice(od.Pos(), od.End()) == mutant.slice(md.Pos(), md.End()) {
				continue
			}
			vars, why := changedVars(orig, mutant, od, md)
			if why != "" {
				return nil, why
			}
			for _, v := range vars {
				v.decl = i
				changed = append(changed, v)
			}
			continue
		}
		if orig.slice(of.Type.Func, of.Body.Lbrace) != mutant.slice(mf.Type.Func, mf.Body.Lbrace) {
			return nil, "changes a function signature"
		}
		if orig.slice(of.Body.Pos(), of.Body.End()) != mutant.slice(mf.Body.Pos(), mf.Body.End()) {
			changed = append(changed, change{decl: i})
		}
	}
	if len(changed) == 0 {
		return nil, "changes nothing that runs"
	}
	return changed, ""
}

func changedVars(orig, mutant *source, od, md ast.Decl) ([]change, string) {
	const outside = "changes a declaration outside a function body"
	og, ok := od.(*ast.GenDecl)
	mg, both := md.(*ast.GenDecl)
	if !ok || !both || og.Tok != token.VAR || mg.Tok != token.VAR || len(og.Specs) != len(mg.Specs) {
		return nil, outside
	}
	var out []change
	for i := range og.Specs {
		o, m := og.Specs[i].(*ast.ValueSpec), mg.Specs[i].(*ast.ValueSpec)
		if orig.slice(o.Pos(), o.End()) == mutant.slice(m.Pos(), m.End()) {
			continue
		}
		if len(o.Names) != 1 || len(m.Names) != 1 || len(o.Values) != 1 || len(m.Values) != 1 || o.Type != nil || m.Type != nil ||
			orig.slice(o.Pos(), o.Values[0].Pos()) != mutant.slice(m.Pos(), m.Values[0].Pos()) {
			return nil, outside
		}
		if !inert(o.Values[0]) || !inert(m.Values[0]) {
			return nil, "changes a variable whose initializer may have side effects"
		}
		out = append(out, change{orig: o, spec: m})
	}
	if len(out) == 0 {
		return nil, outside
	}
	return out, ""
}

func inert(e ast.Expr) bool {
	ok := true
	ast.Inspect(e, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.UnaryExpr:
			ok = ok && n.Op != token.ARROW
		case *ast.CallExpr:
			switch f := n.Fun.(type) {
			case *ast.Ident:
				ok = ok && (f.Name == "string" || f.Name == "len" || f.Name == "append" || f.Name == "new" || f.Name == "make")
			case *ast.SelectorExpr:
				x, isPkg := f.X.(*ast.Ident)
				ok = ok && isPkg && (x.Name == "regexp" || x.Name == "strings" || x.Name == "errors")
			case *ast.ArrayType:
			default:
				ok = false
			}
		}
		return ok
	})
	return ok
}

func directives(s *source) string {
	var b strings.Builder
	for _, g := range s.file.Comments {
		for _, c := range g.List {
			for _, p := range []string{"//go:", "// +build", "//line ", "/*line ", "//export "} {
				if strings.HasPrefix(c.Text, p) {
					b.WriteString(c.Text + "\n")
				}
			}
		}
	}
	return b.String()
}

func frameSensitive(body *ast.BlockStmt) string {
	reason := ""
	var visit func(n ast.Node, nested bool)
	visit = func(n ast.Node, nested bool) {
		ast.Inspect(n, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncLit:
				if !nested {
					visit(n.Body, true)
					return false
				}
			case *ast.CallExpr:
				switch f := n.Fun.(type) {
				case *ast.Ident:
					if f.Name == "recover" && !nested {
						reason = "calls recover directly"
					}
				case *ast.SelectorExpr:
					if x, ok := f.X.(*ast.Ident); ok && x.Name == "runtime" && strings.HasPrefix(f.Sel.Name, "Caller") {
						reason = "inspects its own call stack"
					}
				}
			}
			return true
		})
	}
	visit(body, false)
	return reason
}

type call struct {
	edits    []edit
	receiver string
	generics string
	args     string
	returns  bool
}

func forwarding(s *source, fn *ast.FuncDecl) call {
	var c call
	n := 0
	names := func(list *ast.FieldList) []string {
		var out []string
		for _, f := range list.List {
			if len(f.Names) == 0 {
				name := fmt.Sprintf("%sarg%d", helperPrefix, n)
				n++
				at := s.offset(f.Type.Pos())
				c.edits = append(c.edits, edit{at, at, name + " "})
				out = append(out, name)
			}
			for _, id := range f.Names {
				name := id.Name
				if name == "_" {
					name = fmt.Sprintf("%sarg%d", helperPrefix, n)
					n++
					c.edits = append(c.edits, edit{s.offset(id.Pos()), s.offset(id.End()), name})
				}
				out = append(out, name)
			}
		}
		return out
	}
	if fn.Recv != nil {
		c.receiver = names(fn.Recv)[0] + "."
	}
	args := names(fn.Type.Params)
	if l := fn.Type.Params.List; len(l) > 0 {
		if _, variadic := l[len(l)-1].Type.(*ast.Ellipsis); variadic {
			args[len(args)-1] += "..."
		}
	}
	c.args = strings.Join(args, ", ")
	if fn.Type.TypeParams != nil {
		var tp []string
		for _, f := range fn.Type.TypeParams.List {
			for _, id := range f.Names {
				tp = append(tp, id.Name)
			}
		}
		c.generics = "[" + strings.Join(tp, ", ") + "]"
	}
	c.returns = fn.Type.Results != nil && len(fn.Type.Results.List) > 0
	return c
}

func rewriteFile(root, buildRoot, module, rel string, entries []entry, bodiesOnly bool, check *checker) ([]byte, []verdict, error) {
	abs := filepath.Join(root, rel)
	built := filepath.Join(buildRoot, rel)
	text, err := os.ReadFile(abs)
	if err != nil {
		return nil, nil, err
	}
	orig, err := parse(abs, text)
	if err != nil {
		return nil, nil, err
	}
	var verdicts []verdict
	cases := map[int][]string{}
	vars := map[*ast.ValueSpec][]string{}
	var helpers bytes.Buffer
	for _, e := range entries {
		v := verdict{ID: e.ID}
		if bytes.Count(text, []byte(e.Find)) != 1 {
			v.Reason = "anchor is not unique"
			verdicts = append(verdicts, v)
			continue
		}
		mutantText := bytes.Replace(text, []byte(e.Find), []byte(e.Replace), 1)
		mutant, err := parse(abs, mutantText)
		if err != nil {
			v.Reason, v.CompileError = "does not parse", err.Error()
			verdicts = append(verdicts, v)
			continue
		}
		changed, why := changes(orig, mutant)
		for _, c := range changed {
			if c.spec != nil {
				if bodiesOnly {
					why = "changes a variable the shared build could not hold"
				}
				continue
			}
			i := c.decl
			fn := mutant.file.Decls[i].(*ast.FuncDecl)
			if why == "" {
				why = frameSensitive(fn.Body)
			}
			if why == "" {
				why = frameSensitive(orig.file.Decls[i].(*ast.FuncDecl).Body)
			}
		}
		if why == "" {
			var typeErr string
			typeErr, why = check.mutant(abs, mutantText)
			if typeErr != "" {
				v.CompileError, why = typeErr, "does not type-check"
			}
		}
		if why != "" {
			v.Reason = why
			verdicts = append(verdicts, v)
			continue
		}
		for _, ch := range changed {
			if ch.spec != nil {
				value := ch.spec.Values[0]
				vars[ch.orig] = append(vars[ch.orig], fmt.Sprintf(", %s.Mutant(%d, %s)", selectorName, e.ID,
					mutant.slice(value.Pos(), value.End())))
				continue
			}
			i := ch.decl
			fn := mutant.file.Decls[i].(*ast.FuncDecl)
			helper := fmt.Sprintf("%s%d_%s", helperPrefix, e.ID, fn.Name.Name)
			fmt.Fprintf(&helpers, "\n//line %s:%d\n%s%s%s\n", built, mutant.line(fn.Type.Func),
				mutant.slice(fn.Type.Func, fn.Name.Pos()), helper, mutant.slice(fn.Name.End(), fn.Body.End()))
			c := forwarding(orig, orig.file.Decls[i].(*ast.FuncDecl))
			body := c.receiver + helper + c.generics + "(" + c.args + ")"
			if c.returns {
				body = "return " + body
			} else {
				body += "; return"
			}
			cases[i] = append(cases[i], fmt.Sprintf("case %d: %s", e.ID, body))
		}
		verdicts = append(verdicts, v)
	}
	if len(cases)+len(vars) == 0 {
		return nil, verdicts, nil
	}
	nameEnd := orig.offset(orig.file.Name.End())
	edits := []edit{{nameEnd, nameEnd, fmt.Sprintf("; import %s %q", selectorName, module+"/"+selectorDir)}}
	for i, list := range cases {
		fn := orig.file.Decls[i].(*ast.FuncDecl)
		edits = append(edits, forwarding(orig, fn).edits...)
		at := orig.offset(fn.Body.Lbrace) + 1
		edits = append(edits, edit{at, at, " switch " + selectorName + ".ID { " + strings.Join(list, "; ") + " }; "})
	}
	for spec, list := range vars {
		value := spec.Values[0]
		from, to := orig.offset(value.Pos()), orig.offset(value.End())
		edits = append(edits, edit{from, from, selectorName + ".Var("}, edit{to, to, strings.Join(list, "") + ")"})
		if after := bytes.IndexByte(text[to:], '\n'); after >= 0 {
			at := to + after + 1
			edits = append(edits, edit{at, at, fmt.Sprintf("//line %s:%d\n", built, orig.line(value.End())+1)})
		}
	}
	return append(apply(text, edits), helpers.Bytes()...), verdicts, nil
}

func apply(text []byte, edits []edit) []byte {
	sort.SliceStable(edits, func(a, b int) bool { return edits[a].from < edits[b].from })
	var out bytes.Buffer
	last := 0
	for _, e := range edits {
		out.Write(text[last:e.from])
		out.WriteString(e.text)
		last = e.to
	}
	out.Write(text[last:])
	return out.Bytes()
}
