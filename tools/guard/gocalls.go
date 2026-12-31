package main

import (
	"go/ast"
	"go/token"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const peerPath = "github.com/peerrobots/peerrobots/internal/peer/"

const standIns = peerPath + "standin"

var fileModeArg = map[string]int{peerPath + "fsutil.WriteFile": 2, peerPath + "fsutil.WriteNewFile": 2, "os.WriteFile": 2, "os.MkdirAll": 1, "os.Mkdir": 1, "os.OpenFile": 2, "os.Chmod": 1}

var rawFileCalls = map[string]bool{"ReadFile": true, "Open": true, "OpenFile": true, "WriteFile": true, "MkdirAll": true, "Create": true, "ReadDir": true}

func execName(pkg, fn string) bool {
	return pkg == "os/exec" && (fn == "Command" || fn == "CommandContext") ||
		strings.HasSuffix(pkg, "/winshim") && fn == "CommandContext" ||
		pkg == standIns && (fn == "Exec" || fn == "Git")
}

func (s *source) calls(decl ast.Decl, scope string) {
	selected := map[string]bool{}
	ast.Inspect(decl, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			selected[sel.Sel.Name] = true
		}
		if kv, ok := n.(*ast.KeyValueExpr); ok {
			if id, ok := kv.Key.(*ast.Ident); ok {
				selected[id.Name] = true
			}
		}
		return true
	})
	dir := path.Dir(s.name)
	ast.Inspect(decl, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		pkg, fn := s.callee(call)
		at := s.line(call)
		if pkg == "bufio" && fn == "NewScanner" {
			s.report.saw("scanner")
			if !selected["Buffer"] || !selected["Err"] {
				s.report.add("scanner", s.name, at, scope, "Scanner without a stated limit and an Err check")
			}
		}
		if i, ok := fileModeArg[pkg+"."+fn]; ok && len(call.Args) > i && strings.Contains(s.name, "peer") {
			s.report.saw("private-mode")
			if lit, ok := call.Args[i].(*ast.BasicLit); ok {
				if mode, err := strconv.ParseUint(lit.Value, 0, 32); err == nil && mode&0o077 != 0 {
					s.report.add("private-mode", s.name, at, scope, "%s with mode %s", fn, lit.Value)
				}
			}
		}
		if execName(pkg, fn) && dir != "internal/peer/standin" {
			s.report.saw("exec-bound")
			if fn == "Command" {
				s.report.add("exec-bound", s.name, at, scope, "command without a context")
			}
			if !selected["WaitDelay"] {
				s.report.add("exec-bound", s.name, at, scope, "command without a WaitDelay")
			}
			direct := pkg == standIns && fn == "Git"
			for _, arg := range call.Args {
				v, _ := text(arg)
				direct = direct || v == "git"
			}
			if direct {
				s.report.saw("raw-git")
				s.report.add("raw-git", s.name, at, scope, "Git started directly")
			}
		}
		if pkg == peerPath+"registry" && fn == "Save" {
			s.report.saw("save-row")
			s.report.add("save-row", s.name, at, scope, "whole-row Save")
		}
		if pkg == "os" && fn == "Rename" {
			s.report.saw("raw-rename")
			if dir != "internal/peer/fsutil" {
				s.report.add("raw-rename", s.name, at, scope, "os.Rename")
			}
		}
		if fn == "Format" && len(call.Args) == 1 {
			if sel, ok := call.Args[0].(*ast.SelectorExpr); ok && hasAnyPrefix(sel.Sel.Name, "RFC3339") {
				s.report.saw("time-text")
				if sel.Sel.Name == "RFC3339" {
					s.report.add("time-text", s.name, at, scope, "time written in whole seconds")
				}
			}
		}
		if pkg == "encoding/json" && fn == "Unmarshal" && dir == "internal/peer/mcpserver" {
			s.report.saw("loose-json")
			s.report.add("loose-json", s.name, at, scope, "json.Unmarshal in the MCP server")
		}
		if pkg == "os" && rawFileCalls[fn] && jobFolders[dir] {
			s.report.saw("job-file")
			s.report.add("job-file", s.name, at, scope, "os.%s in a package that works in a job's folder", fn)
		}
		return true
	})
}

var jobFolders = map[string]bool{"internal/peer/worktree": true, "internal/peer/engage": true, "internal/peer/reaper": true, "internal/peer/effect": true, "internal/peer/jobplaces": true}

var (
	toolPath   = regexp.MustCompile(`(?:^|[\s"'=;(|&])(/(?:usr/|usr/local/)?s?bin/[a-z][\w.-]*)(?:$|[\s"';)|&])`)
	flagText   = regexp.MustCompile(`^(--[a-z][a-zA-Z0-9-]+)(=.*)?$`)
	osNames    = map[string]bool{"darwin": true, "linux": true, "windows": true}
	timeField  = regexp.MustCompile(`(At|Timestamp|TS)$`)
	fixedTools = map[string]string{
		"/usr/bin/codesign":     "macOS only, and a copy on PATH must not be trusted",
		"/usr/bin/security":     "macOS only, and a copy on PATH must not be trusted",
		"/usr/bin/sandbox-exec": "macOS only, and a copy on PATH must not be trusted",
		"/usr/bin/plutil":       "macOS only",
		"/usr/bin/getconf":      "macOS only",
		"/bin/sh":               "POSIX systems keep it here, NixOS too",
	}
)

func (s *source) literals(decl ast.Decl, scope string, surfaces map[string]map[string]bool) {
	seat := ""
	if rest, ok := strings.CutPrefix(path.Dir(s.name), "internal/peer/driver/"); ok {
		seat = rest
	}
	compared := map[ast.Node]bool{}
	mark := func(list []ast.Expr) {
		for _, e := range list {
			compared[e] = true
		}
	}
	report := func(e ast.Expr) {
		if v, ok := text(e); ok && osNames[v] && !compared[e] {
			s.report.add("os-literal", s.name, s.line(e), scope, "%q passed as the platform", v)
		}
	}
	ast.Inspect(decl, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.CallExpr:
			for _, a := range v.Args {
				s.report.saw("os-literal")
				report(a)
			}
			s.textAfterFlag(v.Args, scope)
		case *ast.CompositeLit:
			s.textAfterFlag(v.Elts, scope)
		case *ast.CaseClause:
			mark(v.List)
		case *ast.ValueSpec:
			for _, e := range v.Values {
				report(e)
			}
		case *ast.BasicLit:
			value, ok := text(v)
			if !ok {
				return true
			}
			for _, m := range toolPath.FindAllStringSubmatch(value, -1) {
				s.report.saw("tool-path")
				if fixedTools[m[1]] == "" {
					s.report.add("tool-path", s.name, s.line(v), scope, "%s", m[1])
				}
			}
			known := surfaces[seat]
			if m := flagText.FindStringSubmatch(value); m != nil && known != nil {
				s.report.saw("cli-flag")
				if !known[m[1]] {
					s.report.add("cli-flag", s.name, s.line(v), scope, "%s is not in the recorded help of %s", m[1], seat)
				}
			}
		}
		return true
	})
}

var promptName = regexp.MustCompile(`(?i)(prompt|brief|reason|title|description|message|request|question)$`)

func lastName(e ast.Expr) string {
	switch v := e.(type) {
	case *ast.Ident:
		return v.Name
	case *ast.SelectorExpr:
		return v.Sel.Name
	}
	return ""
}

func (s *source) textAfterFlag(list []ast.Expr, scope string) {
	for i := 1; i < len(list); i++ {
		flag, ok := text(list[i-1])
		if !ok || len(flag) < 2 || flag[0] != '-' {
			continue
		}
		name := lastName(list[i])
		if name == "" {
			continue
		}
		s.report.saw("text-as-flag")
		if flag != "--" && promptName.MatchString(name) {
			s.report.add("text-as-flag", s.name, s.line(list[i]), scope, "%s %s", flag, name)
		}
	}
}

func isPathCall(s *source, e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	pkg, fn := s.callee(call)
	return pkg == "path/filepath" && (fn == "Clean" || fn == "Abs" || fn == "Join" || fn == "FromSlash" || fn == "Dir")
}

func (s *source) compares(decl ast.Decl, scope string) {
	resolved, paths := false, map[string]bool{}
	ast.Inspect(decl, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.CallExpr:
			switch pkg, fn := s.callee(v); {
			case fn == "SameFile", fn == "EvalSymlinks", fn == "EqualFold", strings.HasSuffix(pkg, "/seatfile"):
				resolved = true
			}
		case *ast.AssignStmt:
			if len(v.Rhs) == 1 && isPathCall(s, v.Rhs[0]) {
				if id, ok := v.Lhs[0].(*ast.Ident); ok {
					paths[id.Name] = true
				}
			}
		}
		return true
	})
	isPath := func(e ast.Expr) bool {
		id, ok := e.(*ast.Ident)
		return isPathCall(s, e) || ok && paths[id.Name]
	}
	ast.Inspect(decl, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.BinaryExpr:
			if (v.Op == token.EQL || v.Op == token.NEQ) && (isPath(v.X) || isPath(v.Y)) {
				if _, constant := text(v.X); constant {
					return true
				}
				if _, constant := text(v.Y); constant {
					return true
				}
				s.report.saw("path-compare")
				if !resolved {
					s.report.add("path-compare", s.name, s.line(v), scope, "paths compared as text")
				}
			}
			if v.Op == token.LSS || v.Op == token.GTR || v.Op == token.LEQ || v.Op == token.GEQ {
				x, xok := v.X.(*ast.SelectorExpr)
				y, yok := v.Y.(*ast.SelectorExpr)
				if xok && yok && timeField.MatchString(x.Sel.Name) && timeField.MatchString(y.Sel.Name) {
					s.report.add("time-text", s.name, s.line(v), scope, "%s and %s compared as text", x.Sel.Name, y.Sel.Name)
				}
			}
		case *ast.CallExpr:
			if pkg, fn := s.callee(v); pkg == "strings" && fn == "HasPrefix" && len(v.Args) == 2 {
				if sum, ok := v.Args[1].(*ast.BinaryExpr); ok && mentionsSeparator(sum) {
					s.report.saw("path-compare")
					if !resolved {
						s.report.add("path-compare", s.name, s.line(v), scope, "folder check by text prefix")
					}
				}
			}
		}
		return true
	})
}

func mentionsSeparator(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && strings.HasSuffix(sel.Sel.Name, "Separator") {
			found = true
		}
		return true
	})
	return found
}

var citedTest = regexp.MustCompile(`\b(Test[A-Z]\w{6,})\b(\*|\.\.\.)?`)

func (s *source) citedTests(tests map[string]bool) {
	check := func(text string, at int) {
		for _, m := range citedTest.FindAllStringSubmatch(text, -1) {
			s.report.saw("missing-test")
			if m[2] == "" && !tests[m[1]] && !strings.HasSuffix(m[1], "_") {
				s.report.add("missing-test", s.name, at, "file", "%s does not exist", m[1])
			}
		}
	}
	for _, group := range s.file.Comments {
		check(group.Text(), s.line(group))
	}
	ast.Inspect(s.file, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok {
			if v, ok := text(lit); ok {
				check(v, s.line(lit))
			}
		}
		return true
	})
}

func seatOfSurface(name string) string {
	base := filepath.Base(name)
	seat, _, _ := strings.Cut(base, "-")
	if seat == "agy" {
		return "gemini"
	}
	return seat
}
