package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestCompletionParserParity(t *testing.T) {
	funcs := map[string]*ast.FuncDecl{}
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			if f, ok := d.(*ast.FuncDecl); ok {
				funcs[f.Name.Name] = f
			}
		}
	}
	roots := map[string]string{}
	ast.Inspect(funcs["run"].Body, func(n ast.Node) bool {
		sw, ok := n.(*ast.SwitchStmt)
		if !ok || !cliArgExpr(sw.Tag) {
			return true
		}
		for _, stmt := range sw.Body.List {
			c := stmt.(*ast.CaseClause)
			if len(c.List) == 0 {
				continue
			}
			var handler string
			ast.Inspect(c, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					if id, ok := call.Fun.(*ast.Ident); ok && strings.HasPrefix(id.Name, "run") {
						handler = id.Name
					}
				}
				return true
			})
			if handler == "" {
				t.Fatalf("unhandled dispatch branch %v", c.List)
			}
			for _, expr := range c.List {
				word, ok := cliLiteral(expr)
				if !ok {
					t.Fatal("nonliteral dispatch token needs extractor support")
				}
				if strings.HasPrefix(word, "__") || strings.HasPrefix(word, "-") {
					continue
				}
				roots[word] = handler
			}
		}
		return false
	})
	if roots["ask"] != "runAsk" || roots["hire"] != "runHire" {
		t.Fatal("positive controls: missing ask/hire dispatch")
	}
	for _, verb := range helpVerbNames() {
		if roots[verb] == "" {
			t.Errorf("help verb %s absent from dispatch", verb)
		}
	}
	for verb, root := range roots {
		t.Run(verb, func(t *testing.T) {
			if _, ok := helpTopics[verb]; !ok {
				t.Fatalf("dispatch verb %s missing help/completion", verb)
			}
			want, err := cliParserInventory(funcs, root, verb)
			if err != nil {
				t.Fatal(err)
			}
			if verb == "help" {
				for _, topic := range helpTopicNames() {
					want[topic] = true
				}
			}
			offered := map[string]bool{}
			for _, c := range candidatesFor(verb) {
				offered[c] = true
			}
			refused := map[string]string{"ask": "--net"}[verb]
			if offered[refused] {
				t.Errorf("completion offers %q, which %s always refuses", refused, verb)
			}
			for token := range want {
				if !offered[token] && token != refused {
					t.Errorf("parser accepts %q but completion omits it (handler %s)", token, root)
				}
			}
		})
	}
}

func cliParserInventory(funcs map[string]*ast.FuncDecl, root, verb string) (map[string]bool, error) {
	want := map[string]bool{}
	seen := map[string]bool{}
	var problem error
	fail := func(format string, args ...any) {
		if problem == nil {
			problem = fmt.Errorf(format, args...)
		}
	}
	var visit func(string)
	visit = func(name string) {
		if seen[name] || problem != nil {
			return
		}
		seen[name] = true
		fn := funcs[name]
		if fn == nil {
			fail("argv helper %s not found", name)
			return
		}
		slices := map[string]bool{}
		words := map[string]bool{}
		subWords := map[string]bool{}
		for _, field := range fn.Type.Params.List {
			if arr, ok := field.Type.(*ast.ArrayType); ok && arr.Len == nil {
				if id, ok := arr.Elt.(*ast.Ident); ok && id.Name == "string" {
					for _, id := range field.Names {
						slices[id.Name] = true
					}
				}
			}
		}
		if name == "completionScript" {
			words["shell"] = true
			subWords["shell"] = true
		}
		var sliceExpr func(ast.Expr) bool
		sliceExpr = func(expr ast.Expr) bool {
			switch e := expr.(type) {
			case *ast.Ident:
				return slices[e.Name]
			case *ast.SliceExpr:
				return sliceExpr(e.X)
			}
			return false
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.AssignStmt:
				if len(node.Lhs) == len(node.Rhs) {
					for i, rhs := range node.Rhs {
						if sliceExpr(rhs) {
							if id, ok := node.Lhs[i].(*ast.Ident); ok {
								slices[id.Name] = true
							}
						}
						if indexed, ok := rhs.(*ast.IndexExpr); ok && sliceExpr(indexed.X) {
							if id, ok := node.Lhs[i].(*ast.Ident); ok {
								words[id.Name] = true
								if lit, ok := indexed.Index.(*ast.BasicLit); ok && lit.Value == "0" {
									subWords[id.Name] = true
								}
							}
						}
					}
				}
			case *ast.RangeStmt:
				if sliceExpr(node.X) {
					if id, ok := node.Value.(*ast.Ident); ok {
						words[id.Name] = true
					}
				}
			}
			return true
		})
		wordExpr := func(expr ast.Expr) bool {
			switch e := expr.(type) {
			case *ast.Ident:
				return words[e.Name]
			case *ast.IndexExpr:
				return sliceExpr(e.X)
			}
			return false
		}
		add := func(expr ast.Expr, text string) {
			sub := false
			switch e := expr.(type) {
			case *ast.Ident:
				sub = subWords[e.Name]
			case *ast.IndexExpr:
				if lit, ok := e.Index.(*ast.BasicLit); ok && lit.Value == "0" {
					sub = true
				}
			}
			if strings.HasPrefix(text, "--") || sub {
				cliAddToken(want, text)
			}
		}

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if problem != nil {
				return false
			}
			switch node := n.(type) {
			case *ast.SwitchStmt:
				if name == "classifyCLITokens" {
					if id, ok := node.Tag.(*ast.Ident); ok && id.Name == "verb" {
						for _, stmt := range node.Body.List {
							c := stmt.(*ast.CaseClause)
							for _, expr := range c.List {
								s, ok := cliLiteral(expr)
								if !ok {
									fail("nonliteral classifier profile")
									return false
								}
								if s == verb {
									ast.Inspect(c, func(n ast.Node) bool {
										if literal, ok := n.(*ast.CompositeLit); ok {
											if arr, ok := literal.Type.(*ast.ArrayType); ok {
												if typ, ok := arr.Elt.(*ast.Ident); ok && typ.Name == "string" {
													for _, element := range literal.Elts {
														if _, ok := cliLiteral(element); !ok {
															fail("nonliteral classifier option needs extractor support")
															return false
														}
													}
												}
											}
										}

										if lit, ok := n.(*ast.BasicLit); ok {
											if s, ok := cliLiteral(lit); ok && strings.HasPrefix(s, "--") {
												want[s] = true
											}
										}
										return true
									})
								}
							}
						}
						return false
					}
				}
				if wordExpr(node.Tag) {
					for _, stmt := range node.Body.List {
						c := stmt.(*ast.CaseClause)
						for _, expr := range c.List {
							s, ok := cliLiteral(expr)
							if !ok {
								fail("%s: nonliteral argv switch token", name)
								return false
							}
							add(node.Tag, s)
						}
					}
				}
			case *ast.BinaryExpr:
				if node.Op != token.EQL && node.Op != token.NEQ {
					return true
				}
				var other ast.Expr
				if wordExpr(node.X) {
					other = node.Y
				} else if wordExpr(node.Y) {
					other = node.X
				}
				if other != nil {
					if s, ok := cliLiteral(other); ok {
						expr := node.X
						if !wordExpr(expr) {
							expr = node.Y
						}
						add(expr, s)
					} else {
						// classifyCLITokens' contains loop compares a token with option,
						// whose values were read from the selected literal profile above.
						id, ok := other.(*ast.Ident)
						if name != "classifyCLITokens" || !ok || id.Name != "option" {
							fail("%s: nonliteral argv comparison needs extractor support", name)
							return false
						}
					}
				}
			case *ast.CallExpr:
				argvCall := false
				for _, arg := range node.Args {
					if sliceExpr(arg) {
						argvCall = true
					}
				}
				if id, ok := node.Fun.(*ast.Ident); ok {
					// `ask kill` owns a nested argv grammar. Its --help is not
					// an `ask` completion candidate; only the `kill` subcommand
					// belongs to the top-level ask inventory.
					if name == "runAsk" && id.Name == "runAskKill" {
						return true
					}
					if funcs[id.Name] != nil && (argvCall || id.Name == "completionScript") {
						visit(id.Name)
					}
					if argvCall && funcs[id.Name] == nil && id.Name != "len" && id.Name != "append" {
						fail("%s: unresolved argv helper %s", name, id.Name)
						return false
					}
				} else if argvCall {
					fail("%s: external argv helper needs extractor support", name)
					return false
				}
				if len(node.Args) >= 2 && wordExpr(node.Args[0]) {
					if s, ok := cliLiteral(node.Args[1]); ok && strings.HasPrefix(s, "--") {
						sel, ok := node.Fun.(*ast.SelectorExpr)
						if !ok || (sel.Sel.Name != "HasPrefix" && sel.Sel.Name != "TrimPrefix") {
							fail("%s: unsupported argv-token call shape", name)
							return false
						}
						if strings.HasSuffix(s, "=") {
							cliAddToken(want, strings.TrimSuffix(s, "="))
						}
					}
				}
			}
			return true
		})
	}
	visit(root)
	return want, problem
}

func cliLiteral(expr ast.Expr) (string, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}
func cliArgExpr(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name == "arg" || e.Name == "a" || e.Name == "shell"
	case *ast.IndexExpr:
		id, ok := e.X.(*ast.Ident)
		return ok && id.Name == "args"
	}
	return false
}
func cliAddToken(set map[string]bool, s string) {
	if s == "" || s == "-" || s == "--" || s == "-h" || s == "help" {
		return
	}
	if strings.HasPrefix(s, "--") {
		s = strings.TrimSuffix(s, "=")
	}
	set[s] = true
}

func TestHireRecoveryHelpAndSynopses(t *testing.T) {
	body, _ := helpBody("hire")
	for _, sub := range verbSubcommands["hire"] {
		if !strings.Contains(body, "peer hire "+sub) {
			t.Errorf("public hire subcommand %s absent from help", sub)
		}
	}
	for _, text := range []string{
		"7 when only part of the tree was retired",
		"0, 2 for usage, 5 on read error",
		"3 if already decided",
		"--remove-worktrees",
	} {
		if !strings.Contains(body, text) {
			t.Errorf("hire help missing %q", text)
		}
	}
	for _, tc := range []struct{ verb, flag string }{{"hire", "--detach"}, {"plugin", "--host-version"}} {
		body, _ := helpBody(tc.verb)
		synopsis := strings.SplitN(body, "\n\n", 2)[0]
		if !strings.Contains(synopsis, tc.flag) {
			t.Errorf("%s synopsis missing %s: %s", tc.verb, tc.flag, synopsis)
		}
	}
}

func TestCompletionInventoryExtractorShapes(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		want         []string
		rejected     bool
	}{
		{"switch-helper-alias", `func root(args []string){ rest:=args; parseFoo(rest) };func parseFoo(tokens []string){for _,word:=range tokens{switch word{case "--new":}}}`, []string{"--new"}, false},
		{"equality-alias", `func root(args []string){word:=args[0];if word=="--new"{}}`, []string{"--new"}, false},
		{"equals-prefix", `func root(args []string){if strings.HasPrefix(args[0],"--new=") {}}`, []string{"--new"}, false},
		{"scoped-profile", `func root(args []string){classifyCLITokens(args,"ask")};func classifyCLITokens(args []string,verb string){switch verb{case "ask":values=[]string{"--ask-only"};case "hire":values=[]string{"--hire-only"}}}`, []string{"--ask-only"}, false},
		{"constant-equality", `const option="--new";func root(args []string){if args[0]==option{}}`, nil, true},
		{"constant-switch", `const option="--new";func root(args []string){switch args[0]{case option:}}`, nil, true},
		{"unresolved-helper", `func root(args []string){parseFoo(args)}`, nil, true},
		{"unhandled-call", `func root(args []string){strings.EqualFold(args[0],"--new")}`, nil, true},
		{"constant-profile", `const option="--new";func root(args []string){classifyCLITokens(args,"ask")};func classifyCLITokens(args []string,verb string){switch verb{case "ask":values=[]string{option}}}`, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file, err := parser.ParseFile(token.NewFileSet(), "fixture.go", "package main;"+tc.source, 0)
			if err != nil {
				t.Fatal(err)
			}
			funcs := map[string]*ast.FuncDecl{}
			for _, decl := range file.Decls {
				if fn, ok := decl.(*ast.FuncDecl); ok {
					funcs[fn.Name.Name] = fn
				}
			}
			got, err := cliParserInventory(funcs, "root", "ask")
			if tc.rejected {
				if err == nil {
					t.Fatalf("unsupported parser silently accepted: tokens=%v", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("tokens=%v want=%v", got, tc.want)
			}
			for _, word := range tc.want {
				if !got[word] {
					t.Errorf("missing %s in %v", word, got)
				}
			}
		})
	}
}
