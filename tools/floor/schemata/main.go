package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

type entry struct {
	ID      int    `json:"id"`
	File    string `json:"file"`
	Find    string `json:"find"`
	Replace string `json:"replace"`
}

type request struct {
	Root       string  `json:"root"`
	BuildRoot  string  `json:"build_root"`
	Out        string  `json:"out"`
	Go         string  `json:"go"`
	Entries    []entry `json:"entries"`
	BodiesOnly bool    `json:"bodies_only"`
}

type verdict struct {
	ID           int    `json:"id"`
	Reason       string `json:"reason,omitempty"`
	CompileError string `json:"compile_error,omitempty"`
}

type response struct {
	Overlay string    `json:"overlay"`
	Entries []verdict `json:"entries"`
}

func main() {
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == "go" {
		os.Exit(goShim(os.Args[1:]))
	}
	if err := run(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "schemata:", err)
		os.Exit(1)
	}
}

func run(in io.Reader, out io.Writer) error {
	var req request
	if err := json.NewDecoder(in).Decode(&req); err != nil {
		return fmt.Errorf("read request: %w", err)
	}
	module, err := modulePath(filepath.Join(req.Root, "go.mod"))
	if err != nil {
		return err
	}
	byFile := map[string][]entry{}
	for _, e := range req.Entries {
		byFile[e.File] = append(byFile[e.File], e)
	}
	files := make([]string, 0, len(byFile))
	for f := range byFile {
		files = append(files, f)
	}
	sort.Strings(files)

	checker, err := newChecker(req.Go, req.Root)
	if err != nil {
		return err
	}
	if err := checker.control(req.Root, files); err != nil {
		return err
	}
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		verdicts []verdict
		firstErr error
		replace  = map[string]string{}
		slots    = make(chan struct{}, runtime.GOMAXPROCS(0))
	)
	for i, file := range files {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			text, got, err := rewriteFile(req.Root, req.BuildRoot, module, file, byFile[file], req.BodiesOnly, checker)
			mu.Lock()
			defer mu.Unlock()
			verdicts = append(verdicts, got...)
			if err == nil && text != nil {
				path := filepath.Join(req.Out, fmt.Sprintf("f%04d_%s", i, filepath.Base(file)))
				err = os.WriteFile(path, text, 0o644)
				replace[filepath.Join(req.BuildRoot, file)] = path
			}
			if err != nil && firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", file, err)
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	selector := filepath.Join(req.Out, selectorName+".go")
	if err := os.WriteFile(selector, []byte(selectorSource), 0o644); err != nil {
		return err
	}
	replace[filepath.Join(req.BuildRoot, selectorDir, selectorName+".go")] = selector
	overlay, err := json.Marshal(map[string]any{"Replace": replace})
	if err != nil {
		return err
	}
	overlayPath := filepath.Join(req.Out, "overlay.json")
	if err := os.WriteFile(overlayPath, overlay, 0o644); err != nil {
		return err
	}
	sort.Slice(verdicts, func(a, b int) bool { return verdicts[a].ID < verdicts[b].ID })
	return json.NewEncoder(out).Encode(response{Overlay: overlayPath, Entries: verdicts})
}
