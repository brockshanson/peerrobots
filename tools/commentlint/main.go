// Command commentlint counts non-functional comment lines in this
// repository and compares the total against a committed ceiling.
//
// A comment line is functional when removing it would change what a tool
// does or what an API reader sees: Go doc comments on exported identifiers
// in non-test files, package docs, compiler and linter directives, build
// constraints, generated-file markers, example output blocks, license
// headers, and script shebangs. Every other comment line counts.
//
// The ceiling only moves down. The test in this package fails when the
// count rises above baseline.json; after deleting comments, lower the
// ceiling with:
//
//	go run ./tools/commentlint -write
//
// Usage:
//
//	go run ./tools/commentlint            # print the count and per-language breakdown
//	go run ./tools/commentlint -check     # exit 1 if the count exceeds baseline.json
//	go run ./tools/commentlint -write     # set baseline.json to the current count
//	go run ./tools/commentlint -list      # print every counted line as file:line
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// scanRoots are the repository-relative trees that hold source. Walking
// named roots rather than the whole checkout keeps the count independent of
// local scratch directories, worktrees and other untracked state.
var scanRoots = []string{
	"cmd", "internal", "tools", "scripts", "tests", "demos",
	"integrations", "plugin", "lib", "schemas",
}

var rootFiles = []string{"Makefile", "assets.go", "assets_test.go"}

var skipDirs = map[string]bool{
	"node_modules": true,
	"testdata":     true,
	"fixtures":     true,
}

type lang string

const (
	langGo     lang = "go"
	langShell  lang = "shell"
	langPython lang = "python"
	langJS     lang = "js"
	langMake   lang = "make"
)

// Line is one counted comment line.
type Line struct {
	File string
	Num  int
}

// Result is the count for one scan.
type Result struct {
	Total  int          `json:"total"`
	ByLang map[lang]int `json:"by_lang"`
	Lines  []Line       `json:"-"`
}

type protectedCommentManifest struct {
	Files []struct {
		Pattern string `json:"pattern"`
	} `json:"files"`
}

var goFunctional = regexp.MustCompile(`^//(go:|line |export |nolint|lint:|\s*\+build )|^//\s*(Output|Unordered output):|Code generated .* DO NOT EDIT\.|^//\s*(SPDX-License-Identifier|Copyright)`)

var hashFunctional = regexp.MustCompile(`^#\s*(shellcheck |noqa|type:|-\*-|pylint:|fmt: |SPDX-License-Identifier|Copyright)`)

var jsFunctional = regexp.MustCompile(`^(//|/\*)\s*(eslint|@ts-|global |SPDX-License-Identifier|Copyright)`)

func classify(path string, head []byte) (lang, bool) {
	base := filepath.Base(path)
	switch {
	case strings.HasSuffix(base, ".go"):
		return langGo, true
	case base == "Makefile" || strings.HasSuffix(base, ".mk"):
		return langMake, true
	case strings.HasSuffix(base, ".sh") || strings.HasSuffix(base, ".bash"):
		return langShell, true
	case strings.HasSuffix(base, ".py"):
		return langPython, true
	case strings.HasSuffix(base, ".js") || strings.HasSuffix(base, ".mjs") || strings.HasSuffix(base, ".cjs"):
		return langJS, true
	case !strings.Contains(base, "."):
		first, _, _ := bytes.Cut(head, []byte{'\n'})
		s := string(first)
		if strings.HasPrefix(s, "#!") {
			switch {
			case strings.Contains(s, "python"):
				return langPython, true
			case strings.Contains(s, "sh"):
				return langShell, true
			case strings.Contains(s, "node"):
				return langJS, true
			}
		}
	}
	return "", false
}

// Scan counts non-functional comment lines under root.
func Scan(root string) (Result, error) {
	res := Result{ByLang: map[lang]int{}}
	protected, err := protectedCommentPatterns(root)
	if err != nil {
		return res, err
	}
	var paths []string
	for _, r := range scanRoots {
		dir := filepath.Join(root, r)
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) && p != dir {
				return nil
			}
			if err != nil {
				return err
			}
			if d.IsDir() {
				if skipDirs[d.Name()] || (strings.HasPrefix(d.Name(), ".") && p != dir) {
					return filepath.SkipDir
				}
				return nil
			}
			if d.Type().IsRegular() {
				paths = append(paths, p)
			}
			return nil
		})
		if err != nil {
			return res, err
		}
	}
	for _, f := range rootFiles {
		p := filepath.Join(root, f)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return res, err
		}
		l, ok := classify(p, data)
		if !ok {
			continue
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if protectedCommentFile(rel, protected) {
			continue
		}
		var nums []int
		switch l {
		case langGo:
			nums, err = goLines(rel, data)
			if err != nil {
				return res, err
			}
		case langJS:
			nums = jsLines(data)
		default:
			nums = hashLines(data)
		}
		for _, n := range nums {
			res.Lines = append(res.Lines, Line{File: rel, Num: n})
		}
		res.ByLang[l] += len(nums)
		res.Total += len(nums)
	}
	return res, nil
}

func protectedCommentPatterns(root string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(root, "tools", "floor", "protected-comments.json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var manifest protectedCommentManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("read protected comments manifest: %w", err)
	}
	patterns := make([]string, 0, len(manifest.Files))
	for _, file := range manifest.Files {
		if file.Pattern == "" {
			return nil, fmt.Errorf("read protected comments manifest: empty file pattern")
		}
		patterns = append(patterns, file.Pattern)
	}
	return patterns, nil
}

func protectedCommentFile(rel string, patterns []string) bool {
	for _, pattern := range patterns {
		matched, err := path.Match(pattern, rel)
		if err == nil && matched {
			return true
		}
	}
	return false
}

func goLines(rel string, data []byte) ([]int, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, rel, data, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", rel, err)
	}
	isTest := strings.HasSuffix(rel, "_test.go")
	functional := map[*ast.CommentGroup]bool{}
	if f.Doc != nil {
		functional[f.Doc] = true
	}
	if !isTest {
		markExportedDocs(f, functional)
	}
	// Comments above the package clause are license headers or build
	// constraints; both are functional.
	pkgLine := fset.Position(f.Package).Line
	lines := strings.Split(string(data), "\n")
	var out []int
	for _, cg := range f.Comments {
		if functional[cg] {
			continue
		}
		if fset.Position(cg.End()).Line < pkgLine {
			continue
		}
		for _, c := range cg.List {
			start := fset.Position(c.Pos()).Line
			end := fset.Position(c.End()).Line
			for n := start; n <= end; n++ {
				text := strings.TrimSpace(lines[n-1])
				if i := strings.Index(text, "//"); i > 0 && start == end {
					text = text[i:]
				}
				if goFunctional.MatchString(text) {
					continue
				}
				out = append(out, n)
			}
		}
	}
	return out, nil
}

func markExportedDocs(f *ast.File, functional map[*ast.CommentGroup]bool) {
	mark := func(cg *ast.CommentGroup) {
		if cg != nil {
			functional[cg] = true
		}
	}
	anyExported := func(names []*ast.Ident) bool {
		for _, n := range names {
			if n.IsExported() {
				return true
			}
		}
		return false
	}
	var fields func(fl *ast.FieldList)
	walkType := func(t ast.Expr) {
		switch tt := t.(type) {
		case *ast.StructType:
			fields(tt.Fields)
		case *ast.InterfaceType:
			fields(tt.Methods)
		}
	}
	fields = func(fl *ast.FieldList) {
		if fl == nil {
			return
		}
		for _, fd := range fl.List {
			// Embedded fields have no names; their doc reads as API.
			if len(fd.Names) == 0 || anyExported(fd.Names) {
				mark(fd.Doc)
			}
			walkType(fd.Type)
		}
	}
	for _, d := range f.Decls {
		switch dd := d.(type) {
		case *ast.FuncDecl:
			if dd.Name.IsExported() {
				mark(dd.Doc)
			}
		case *ast.GenDecl:
			exported := false
			for _, s := range dd.Specs {
				switch ss := s.(type) {
				case *ast.TypeSpec:
					if ss.Name.IsExported() {
						exported = true
						mark(ss.Doc)
						walkType(ss.Type)
					}
				case *ast.ValueSpec:
					if anyExported(ss.Names) {
						exported = true
						mark(ss.Doc)
					}
				}
			}
			if exported {
				mark(dd.Doc)
			}
		}
	}
}

func hashLines(data []byte) []int {
	var out []int
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1024*1024), 16*1024*1024)
	n := 0
	for sc.Scan() {
		n++
		t := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(t, "#") {
			continue
		}
		if n == 1 && strings.HasPrefix(t, "#!") {
			continue
		}
		if hashFunctional.MatchString(t) {
			continue
		}
		out = append(out, n)
	}
	return out
}

func jsLines(data []byte) []int {
	var out []int
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1024*1024), 16*1024*1024)
	n := 0
	inBlock := false
	for sc.Scan() {
		n++
		t := strings.TrimSpace(sc.Text())
		switch {
		case n == 1 && strings.HasPrefix(t, "#!"):
		case inBlock:
			out = append(out, n)
			if strings.Contains(t, "*/") {
				inBlock = false
			}
		case strings.HasPrefix(t, "/*"):
			if !jsFunctional.MatchString(t) {
				out = append(out, n)
			}
			inBlock = !strings.Contains(t, "*/")
		case strings.HasPrefix(t, "//"):
			if !jsFunctional.MatchString(t) {
				out = append(out, n)
			}
		}
	}
	return out
}

// Baseline is the committed ceiling.
type Baseline struct {
	Total int `json:"total"`
}

func baselinePath(root string) string {
	return filepath.Join(root, "tools", "commentlint", "baseline.json")
}

// ReadBaseline loads the committed ceiling.
func ReadBaseline(root string) (Baseline, error) {
	var b Baseline
	data, err := os.ReadFile(baselinePath(root))
	if err != nil {
		return b, err
	}
	err = json.Unmarshal(data, &b)
	return b, err
}

func main() {
	root := flag.String("root", ".", "repository root")
	check := flag.Bool("check", false, "exit 1 if the count exceeds baseline.json")
	write := flag.Bool("write", false, "write the current count to baseline.json")
	list := flag.Bool("list", false, "print every counted line as file:line")
	flag.Parse()

	res, err := Scan(*root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "commentlint:", err)
		os.Exit(2)
	}
	if *list {
		for _, l := range res.Lines {
			fmt.Printf("%s:%d\n", l.File, l.Num)
		}
	}
	langs := make([]string, 0, len(res.ByLang))
	for l := range res.ByLang {
		langs = append(langs, string(l))
	}
	sort.Strings(langs)
	parts := make([]string, 0, len(langs))
	for _, l := range langs {
		parts = append(parts, fmt.Sprintf("%s=%d", l, res.ByLang[lang(l)]))
	}
	fmt.Fprintf(os.Stderr, "commentlint: %d non-functional comment lines (%s)\n", res.Total, strings.Join(parts, " "))

	if *write {
		out, _ := json.MarshalIndent(Baseline{Total: res.Total}, "", "  ")
		if err := os.WriteFile(baselinePath(*root), append(out, '\n'), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "commentlint:", err)
			os.Exit(2)
		}
		return
	}
	if *check {
		b, err := ReadBaseline(*root)
		if err != nil {
			fmt.Fprintln(os.Stderr, "commentlint:", err)
			os.Exit(2)
		}
		if res.Total > b.Total {
			fmt.Fprintf(os.Stderr, "commentlint: count %d exceeds baseline %d; delete comments the code can say for itself, or explain why in an ADR\n", res.Total, b.Total)
			os.Exit(1)
		}
	}
}
