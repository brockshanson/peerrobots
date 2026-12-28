package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var fenceJargon = regexp.MustCompile(`(?i)\b(slats?|honou?r(ed|s|ing)?)\b`)

var quotedJSONWord = regexp.MustCompile("[`\"](honor|slat|fence\\.honor)[`\"]")

func TestPlainWords_NoFenceJargonInPrintedText(t *testing.T) {
	root := filepath.Join("..", "..")
	scanned := 0
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			tags := map[*ast.BasicLit]bool{}
			ast.Inspect(file, func(n ast.Node) bool {
				if field, ok := n.(*ast.Field); ok && field.Tag != nil {
					tags[field.Tag] = true
				}
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING || tags[lit] {
					return true
				}
				value, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				scanned++
				if value == "honor" || value == "slat" {
					return true
				}
				if word := fenceJargon.FindString(quotedJSONWord.ReplaceAllString(value, "")); word != "" {
					t.Errorf("%s: printed text says %q; say \"limit\" and \"not enforced\"", fset.Position(lit.Pos()), word)
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if scanned < 1000 {
		t.Fatalf("scanned only %d string literals; the walk is not reaching the source", scanned)
	}
	if fenceJargon.FindString("every slat reads honor") == "" {
		t.Fatal("the pattern no longer matches the words it bans")
	}
}

var (
	houseJargon   = regexp.MustCompile(`(?i)\b(posture|legs?|needs[- ]you pile)\b`)
	shoutedWord   = regexp.MustCompile(`\b(NOT|NEVER|ONLY|ALWAYS|MUST|RAW|STILL|LOUDLY)\b`)
	headingInCaps = regexp.MustCompile(`^[^a-z]*$`)
)

func TestPlainWords_NoHouseWordsOrShoutingInCommands(t *testing.T) {
	root := filepath.Join("..", "..")
	scanned := 0
	for _, dir := range []string{"cmd", "internal/peer/mcpserver", "internal/peer/status", "internal/peer/setup", "internal/peer/mcpinstall"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				if field, ok := n.(*ast.Field); ok && field.Tag != nil {
					return false
				}
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				value, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				scanned++
				for _, line := range strings.Split(value, "\n") {
					if word := houseJargon.FindString(line); word != "" {
						t.Errorf("%s: printed text says %q, a word only this repo uses: %s", fset.Position(lit.Pos()), word, line)
					}
					if word := shoutedWord.FindString(line); word != "" && !headingInCaps.MatchString(line) {
						t.Errorf("%s: printed text shouts %q: %s", fset.Position(lit.Pos()), word, line)
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if scanned < 1000 {
		t.Fatalf("scanned only %d string literals; the walk is not reaching the source", scanned)
	}
}

func TestPlainWords_NoFenceJargonInUserDocs(t *testing.T) {
	root := filepath.Join("..", "..")
	for _, name := range []string{
		"README.md", "SECURITY.md", "docs/install.md", "docs/guides/standalone.md",
		"docs/windows/support.md", "docs/reference/json-output.md", "docs/reference/reading-ask-results.md",
		"integrations/codex/marketplace/peer/skills/peer/SKILL.md",
	} {
		raw, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if word := fenceJargon.FindString(quotedJSONWord.ReplaceAllString(line, "")); word != "" {
				t.Errorf("%s:%d says %q; say \"limit\" and \"not enforced\"", name, i+1, word)
			}
		}
	}
}
