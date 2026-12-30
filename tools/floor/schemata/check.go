package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

type listed struct {
	ImportPath string
	Dir        string
	Export     string
	ForTest    string
	GoFiles    []string
	CgoFiles   []string
	ImportMap  map[string]string
}

type unit struct {
	listed
	once     sync.Once
	err      error
	fset     *token.FileSet
	stripped map[string]*ast.File
	imports  *mapped
}

type checker struct {
	units   map[string]*unit
	byFile  map[string]*unit
	version string
}

func newChecker(goBin, root string) (*checker, error) {
	cmd := exec.Command(goBin, "list", "-export", "-test", "-deps",
		"-json=ImportPath,Dir,Export,ForTest,GoFiles,CgoFiles,ImportMap", "./...")
	cmd.Dir = root
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list -export: %w", err)
	}
	c := &checker{units: map[string]*unit{}, byFile: map[string]*unit{}}
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		u := &unit{}
		if err := dec.Decode(&u.listed); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, err
		}
		c.units[u.ImportPath] = u
		if !strings.HasPrefix(u.Dir, root+string(filepath.Separator)) && u.Dir != root {
			continue
		}
		for _, f := range u.GoFiles {
			path := filepath.Join(u.Dir, f)
			if c.byFile[path] == nil || u.ForTest == "" {
				c.byFile[path] = u
			}
		}
	}
	version, err := exec.Command(goBin, "env", "GOVERSION").Output()
	if err != nil {
		return nil, err
	}
	c.version = strings.TrimSpace(string(version))
	return c, nil
}

func (u *unit) prepare(lookup importer.Lookup) error {
	u.once.Do(func() {
		u.fset = token.NewFileSet()
		u.imports = &mapped{names: u.ImportMap, next: importer.ForCompiler(u.fset, "gc", lookup)}
		u.stripped = map[string]*ast.File{}
		for _, name := range u.GoFiles {
			path := filepath.Join(u.Dir, name)
			f, err := parser.ParseFile(u.fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				u.err = err
				return
			}
			for _, d := range f.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name != "init" {
					fn.Body = nil
				}
			}
			u.stripped[path] = f
		}
	})
	return u.err
}

func (c *checker) control(root string, files []string) error {
	for _, rel := range files {
		abs := filepath.Join(root, rel)
		if c.byFile[abs] == nil {
			continue
		}
		text, err := os.ReadFile(abs)
		if err != nil {
			return err
		}
		if typeErr, why := c.mutant(abs, text); typeErr != "" || why != "" {
			return fmt.Errorf("control: unchanged %s was refused: %s%s", rel, typeErr, why)
		}
		bad := append(text[:len(text):len(text)], "\nfunc zzmutControl() { var unused int }\n"...)
		if typeErr, _ := c.mutant(abs, bad); typeErr == "" {
			return fmt.Errorf("control: a broken %s was accepted", rel)
		}
		return nil
	}
	return nil
}

func (c *checker) mutant(abs string, text []byte) (typeErr, why string) {
	u := c.byFile[abs]
	if u == nil {
		return "", "is not in this platform's default build"
	}
	if len(u.CgoFiles) > 0 {
		return "", "is in a cgo package"
	}
	lookup := func(path string) (io.ReadCloser, error) {
		dep := c.units[path]
		if dep == nil || dep.Export == "" {
			return nil, fmt.Errorf("no export data for %q", path)
		}
		return os.Open(dep.Export)
	}
	if err := u.prepare(lookup); err != nil {
		return "", "package does not parse: " + err.Error()
	}
	file, err := parser.ParseFile(u.fset, abs, text, parser.SkipObjectResolution)
	if err != nil {
		return err.Error(), ""
	}
	files := []*ast.File{file}
	for path, f := range u.stripped {
		if path != abs {
			files = append(files, f)
		}
	}
	var first string
	conf := types.Config{
		Importer:  u.imports,
		GoVersion: c.version,
		Error: func(err error) {
			var te types.Error
			if first == "" && errors.As(err, &te) && te.Pos >= file.FileStart && te.Pos <= file.FileEnd {
				first = err.Error()
			}
		},
	}
	path, _, _ := strings.Cut(u.ImportPath, " ")
	conf.Check(path, u.fset, files, nil)
	return first, ""
}

type mapped struct {
	mu    sync.Mutex
	names map[string]string
	next  types.Importer
}

func (m *mapped) Import(path string) (*types.Package, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if to, ok := m.names[path]; ok {
		path = to
	}
	return m.next.Import(path)
}
