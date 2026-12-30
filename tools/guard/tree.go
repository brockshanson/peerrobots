package main

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

func git(root string, args ...string) ([]string, error) {
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.Trim(string(out), "\x00"), "\x00"), nil
}

func listFiles(root string) ([]string, error) {
	if _, err := os.Lstat(filepath.Join(root, ".git")); err == nil {
		names, err := git(root, "ls-files", "-z")
		if err != nil {
			return nil, err
		}
		var here []string
		for _, name := range names {
			if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name))); err == nil {
				here = append(here, name)
			}
		}
		return here, nil
	}
	var names []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || d.Name() == ".peerrobots" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, p)
		names = append(names, filepath.ToSlash(rel))
		return err
	})
	return names, err
}

// flatLinks lists the links that Git wrote as plain files holding the target, as it does on Windows.
func flatLinks(root string) (map[string]bool, error) {
	if _, err := os.Lstat(filepath.Join(root, ".git")); err != nil {
		return nil, nil
	}
	if set, err := git(root, "config", "--type=bool", "--default=true", "core.symlinks"); err != nil || strings.TrimSpace(set[0]) != "false" {
		return nil, err
	}
	entries, err := git(root, "ls-files", "-s", "-z")
	flat := map[string]bool{}
	for _, entry := range entries {
		if about, name, ok := strings.Cut(entry, "\t"); ok && strings.HasPrefix(about, "120000 ") {
			info, statErr := os.Lstat(filepath.Join(root, filepath.FromSlash(name)))
			flat[name] = statErr == nil && info.Mode().IsRegular()
		}
	}
	return flat, err
}

var (
	runnable     = regexp.MustCompile(`(\.sh|\.mjs|\.ya?ml|(^|/)Makefile|(^|/)package\.json)$`)
	repoFile     = regexp.MustCompile("(?:^|[\\s\"'`=(])(?:\\./|\\$\\{?(?:REPO_ROOT|ROOT|SCRIPT_DIR|script_dir|repo_root|here|HERE)\\}?/)?((?:(?:scripts|tools|lib|tests|cmd|integrations|demos)/)?[\\w./-]*\\w\\.(?:sh|py|mjs|js|go))\\b")
	scriptSpot   = regexp.MustCompile(`\$\{?(?:SCRIPT_DIR|script_dir|here|HERE)\}?/([\w./-]+\.(?:sh|py|mjs|js))\b`)
	fixedTmp     = regexp.MustCompile(`(?:>|--(?:out|output|receipt|plan|file)[= ]|\btee |-o )\s*"?/tmp/[\w.-]+`)
	arrayMade    = regexp.MustCompile(`(?m)^\s*(?:local |declare |readonly )?(?:-a )?(\w+)=\(\)`)
	flagLine     = regexp.MustCompile(`(?:^|\s)(--[a-z][a-zA-Z0-9-]+)`)
	documentName = regexp.MustCompile(`\b((?:docs/[\w./-]+|[A-Z][A-Z-]+)\.md)\b`)
)

func scanTree(root string, files []string, report *Report) error {
	have := map[string]bool{}
	for _, name := range files {
		have[name] = true
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			have[dir] = true
		}
	}
	flat, err := flatLinks(root)
	if err != nil {
		return err
	}
	private := exportRules(root)
	for _, name := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		info, err := os.Lstat(full)
		if err != nil {
			return err
		}
		report.saw("bad-link")
		if info.Mode()&fs.ModeSymlink != 0 || flat[name] {
			target, err := os.Readlink(full)
			if flat[name] {
				var raw []byte
				raw, err = os.ReadFile(full)
				target = string(raw)
			}
			if err != nil {
				return err
			}
			if filepath.IsAbs(target) || !have[path.Join(path.Dir(name), filepath.ToSlash(target))] {
				report.add("bad-link", name, 1, "file", "link to %s", target)
			}
			continue
		}
		report.saw("nested-module")
		if path.Base(name) == "go.mod" && name != "go.mod" && !strings.Contains(name, "testdata/") {
			report.add("nested-module", name, 1, "file", "a second module")
		}
		if !info.Mode().IsRegular() || isNote(name) {
			continue
		}
		raw, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		report.saw("built-file")
		if hasAnyPrefix(string(raw[:min(len(raw), 4)]), "\x7fELF", "\xcf\xfa\xed\xfe", "\xca\xfe\xba\xbe", "MZ\x90") {
			report.add("built-file", name, 1, "file", "compiled program")
			continue
		}
		body := string(raw)
		if runnable.MatchString(name) && !strings.HasPrefix(name, "tests/") {
			missingFiles(name, body, have, report)
		}
		if strings.HasSuffix(name, ".sh") {
			emptyArrays(name, body, report)
		}
		if strings.HasSuffix(name, ".md") && !private(name) {
			for i, line := range strings.Split(body, "\n") {
				report.saw("shared-tmp")
				if m := fixedTmp.FindString(line); m != "" {
					report.add("shared-tmp", name, i+1, "file", "%s", strings.TrimSpace(m))
				}
			}
		}
		if isProduct(name) && !private(name) {
			privateDocs(name, body, private, have, report)
		}
	}
	report.saw("ignored-file")
	if _, err := os.Lstat(filepath.Join(root, ".git")); err == nil {
		names, err := git(root, "ls-files", "-z", "-c", "-i", "--exclude-standard")
		if err != nil {
			return err
		}
		for _, name := range names {
			if name != "" && have[name] && !isNote(name) {
				report.add("ignored-file", name, 1, "file", "tracked, and .gitignore matches it")
			}
		}
	}
	return nil
}

func isNote(name string) bool {
	return hasAnyPrefix(name, ".agents/", ".beads/", ".claude-logs/", ".context/")
}

func missingFiles(name, body string, have map[string]bool, report *Report) {
	for i, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") || strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		for _, m := range scriptSpot.FindAllStringSubmatch(line, -1) {
			report.saw("missing-file")
			if !have[path.Join(path.Dir(name), m[1])] && !have[m[1]] {
				report.add("missing-file", name, i+1, m[1], "%s is not in the repository", m[1])
			}
		}
		for _, m := range repoFile.FindAllStringSubmatch(line, -1) {
			if !hasAnyPrefix(m[1], "scripts/", "tools/", "lib/", "cmd/", "integrations/", "demos/") {
				continue
			}
			report.saw("missing-file")
			if !have[m[1]] {
				report.add("missing-file", name, i+1, m[1], "%s is not in the repository", m[1])
			}
		}
	}
}

func emptyArrays(name, body string, report *Report) {
	if !regexp.MustCompile(`(?m)^\s*set -\w*u|nounset`).MatchString(body) {
		return
	}
	for _, m := range arrayMade.FindAllStringSubmatch(body, -1) {
		report.saw("empty-array")
		bare := regexp.MustCompile(`"?\$\{` + m[1] + `\[[@*]\]\}"?`)
		for i, line := range strings.Split(body, "\n") {
			if bare.MatchString(line) && !strings.Contains(line, "${"+m[1]+"[@]+") && !strings.Contains(line, "${#"+m[1]) {
				report.add("empty-array", name, i+1, m[1], "%s may be empty here", m[1])
			}
		}
	}
}

func exportRules(root string) func(string) bool {
	raw, err := os.ReadFile(filepath.Join(root, "tools/snapshot/exclude.txt"))
	if err != nil {
		return func(string) bool { return false }
	}
	var out, in []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || line[0] == '#':
		case line[0] == '!':
			in = append(in, line[1:])
		default:
			out = append(out, line)
		}
	}
	match := func(list []string, name string) bool {
		for _, p := range list {
			if name == p || strings.HasSuffix(p, "/") && strings.HasPrefix(name, p) {
				return true
			}
		}
		return false
	}
	return func(name string) bool { return match(out, name) && !match(in, name) }
}

func privateDocs(name, body string, private func(string) bool, have map[string]bool, report *Report) {
	for i, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		for _, m := range documentName.FindAllStringSubmatch(line, -1) {
			if !have[m[1]] {
				continue
			}
			report.saw("private-doc")
			if private(m[1]) {
				report.add("private-doc", name, i+1, "file", "%s is not in the public copy", m[1])
			}
		}
	}
}

func readSurfaces(root string, files []string) (map[string]map[string]bool, error) {
	out := map[string]map[string]bool{}
	for _, name := range files {
		if !strings.HasPrefix(name, "docs/reference/seat-surfaces/") || !strings.HasSuffix(name, ".txt") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			return nil, err
		}
		seat := seatOfSurface(name)
		if out[seat] == nil {
			out[seat] = map[string]bool{}
		}
		for _, m := range flagLine.FindAllSubmatch(bytes.ReplaceAll(raw, []byte(","), []byte(" ")), -1) {
			out[seat][string(m[1])] = true
		}
	}
	return out, nil
}
