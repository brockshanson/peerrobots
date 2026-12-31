package codex

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
	"github.com/peerrobots/peerrobots/internal/peer/standin"
)

type trustGuard struct {
	path    string
	existed bool
	before  []byte
	mode    fs.FileMode
	roots   []string
}

func newTrustGuard(codexHome, workdir string) (*trustGuard, error) {
	g := &trustGuard{path: filepath.Join(codexHome, "config.toml"), mode: 0o600}
	if workdir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("codex trust guard: resolve cwd: %w", err)
		}
		workdir = wd
	}
	if abs, err := filepath.Abs(workdir); err == nil {
		workdir = abs
	}
	g.addRoot(workdir)
	if main := mainRepoRoot(workdir); main != "" {
		g.addRoot(main)
	}
	b, err := fsutil.ReadFile(g.path)
	switch {
	case err == nil:
		g.existed = true
		g.before = b
		if fi, serr := os.Stat(g.path); serr == nil {
			g.mode = fi.Mode().Perm()
		}
	case errors.Is(err, fs.ErrNotExist):
	default:
		return nil, fmt.Errorf("codex trust guard: read %s: %w", g.path, err)
	}
	return g, nil
}

func (g *trustGuard) restore() ([]string, error) {
	after, err := fsutil.ReadFile(g.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("codex trust guard: re-read %s: %w", g.path, err)
	}
	if g.existed && bytes.Equal(after, g.before) {
		return nil, nil
	}
	unlock, err := lockfile.Acquire(g.path+".peer.lock", 5*time.Second)
	if err != nil {
		return nil, fmt.Errorf("codex trust guard: lock %s: %w", g.path, err)
	}
	defer unlock()
	after, err = fsutil.ReadFile(g.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("codex trust guard: re-read %s: %w", g.path, err)
	}
	out, reverted := revertProjectTables(string(g.before), string(after), g.eligible)
	if len(reverted) == 0 {
		return nil, nil
	}
	if !g.existed && strings.TrimSpace(out) == "" {
		if err := os.Remove(g.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return reverted, fmt.Errorf("codex trust guard: remove %s: %w", g.path, err)
		}
		return reverted, nil
	}
	if err := writeFileAtomic(g.path, []byte(out), g.mode); err != nil {
		return reverted, err
	}
	return reverted, nil
}

func (g *trustGuard) addRoot(p string) {
	g.roots = append(g.roots, filepath.Clean(p))
	if real, err := filepath.EvalSymlinks(p); err == nil && filepath.Clean(real) != filepath.Clean(p) {
		g.roots = append(g.roots, filepath.Clean(real))
	}
}

func mainRepoRoot(dir string) string {
	common := jobplaces.GitCommonDir(dir)
	if common == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := standin.Git(ctx, "-C", dir, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
		if err != nil {
			return ""
		}
		common = strings.TrimSpace(string(out))
	}
	if filepath.Base(common) != ".git" {
		return "" // a bare or unusual layout: no worktree root to name
	}
	return filepath.Dir(common)
}

func (g *trustGuard) eligible(p string) bool {
	p = filepath.Clean(p)
	for _, r := range g.roots {
		if r == p || (runtime.GOOS == "windows" && strings.EqualFold(r, p)) {
			return true
		}
		rel, err := filepath.Rel(p, r)
		if err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
			return true
		}
	}
	return false
}

type projectTable struct {
	path       string
	start, end int // line indexes, end exclusive
}

func parseProjectTables(lines []string) []projectTable {
	var tables []projectTable
	cur := -1
	for i, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if !strings.HasPrefix(trimmed, "[") {
			continue
		}
		if cur >= 0 {
			tables[cur].end = i
			cur = -1
		}
		if p, ok := projectHeaderPath(trimmed); ok {
			tables = append(tables, projectTable{path: p, start: i, end: len(lines)})
			cur = len(tables) - 1
		}
	}
	return tables
}

func projectHeaderPath(h string) (string, bool) {
	const pre = "[projects."
	if !strings.HasPrefix(h, pre) || !strings.HasSuffix(h, "]") || strings.HasPrefix(h, "[[") {
		return "", false
	}
	key := h[len(pre) : len(h)-1]
	if len(key) < 2 {
		return "", false
	}
	switch {
	case key[0] == '\'' && key[len(key)-1] == '\'':
		inner := key[1 : len(key)-1]
		if strings.ContainsRune(inner, '\'') {
			return "", false
		}
		return inner, true
	case key[0] == '"' && key[len(key)-1] == '"':
		inner := key[1 : len(key)-1]
		var b strings.Builder
		for i := 0; i < len(inner); i++ {
			c := inner[i]
			if c == '"' {
				return "", false
			}
			if c == '\\' {
				if i+1 >= len(inner) {
					return "", false
				}
				i++
				switch inner[i] {
				case '\\', '"':
					b.WriteByte(inner[i])
				default:
					return "", false
				}
				continue
			}
			b.WriteByte(c)
		}
		return b.String(), true
	}
	return "", false
}

func splitKeepNL(s string) []string {
	if s == "" {
		return nil
	}
	return strings.SplitAfter(s, "\n")
}

func revertProjectTables(before, after string, eligible func(string) bool) (string, []string) {
	bl, al := splitKeepNL(before), splitKeepNL(after)
	bt := map[string]string{}
	for _, t := range parseProjectTables(bl) {
		bt[t.path] = strings.Join(bl[t.start:t.end], "")
	}
	var reverted []string
	var out strings.Builder
	prev := 0
	for _, t := range parseProjectTables(al) {
		if !eligible(t.path) {
			continue
		}
		text := strings.Join(al[t.start:t.end], "")
		orig, had := bt[t.path]
		if had && normalizeBlank(orig) == normalizeBlank(text) {
			continue
		}
		out.WriteString(strings.Join(al[prev:t.start], ""))
		if had {
			out.WriteString(orig)
		}
		prev = t.end
		reverted = append(reverted, t.path)
	}
	if len(reverted) == 0 {
		return after, nil
	}
	out.WriteString(strings.Join(al[prev:], ""))
	res := out.String()
	if normalizeBlank(res) == normalizeBlank(before) {
		return before, reverted
	}
	return res, reverted
}

func normalizeBlank(s string) string {
	var b strings.Builder
	for _, ln := range strings.Split(s, "\n") {
		ln = strings.TrimRight(ln, " \t\r")
		if ln == "" {
			continue
		}
		b.WriteString(ln)
		b.WriteByte('\n')
	}
	return b.String()
}

func writeFileAtomic(path string, data []byte, mode fs.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".config.toml.peer-*")
	if err != nil {
		return fmt.Errorf("codex trust guard: temp file: %w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("codex trust guard: write temp: %w", err)
	}
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return fmt.Errorf("codex trust guard: chmod temp: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("codex trust guard: close temp: %w", err)
	}
	if err := fsutil.RenameReplace(tmp, path); err != nil {
		return fmt.Errorf("codex trust guard: replace %s: %w", path, err)
	}
	return nil
}
