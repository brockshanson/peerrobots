// Package jobplaces finds the folders outside a job's own that its commands
// need, for a seat whose reads are limited.
package jobplaces

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

// ModuleFolders lists the parts of a Go module cache that commit's go.sum files
// name. The list comes from the starting commit, because a job can edit its go.sum.
func ModuleFolders(cache, dir, commit string) []string {
	repo := GitCommonDir(dir)
	if cache == "" || commit == "" || repo == "" {
		return moduleFolders(cache, nil)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	git := func(args ...string) string {
		text, err := seatfile.GitAt(ctx, repo, args...).Output()
		if err != nil {
			return ""
		}
		return string(text)
	}
	var sums []string
	for _, file := range strings.Split(git("ls-tree", "-r", "-z", "--full-tree", "--name-only", commit), "\x00") {
		if name := path.Base(file); name == "go.sum" || name == "go.work.sum" {
			sums = append(sums, git("cat-file", "blob", commit+":"+file))
		}
	}
	return moduleFolders(cache, sums)
}

// ProjectModules is ModuleFolders for go.sum files that the peer cannot edit.
func ProjectModules(cache string, files []string) []string {
	var sums []string
	for _, file := range files {
		if text, err := os.ReadFile(file); err == nil {
			sums = append(sums, string(text))
		}
	}
	return moduleFolders(cache, sums)
}

func moduleFolders(cache string, sums []string) []string {
	if cache == "" {
		return nil
	}
	download := filepath.Join(cache, "cache", "download")
	out := []string{filepath.Join(cache, "cache", "lock"), filepath.Join(download, "sumdb"), filepath.Join(download, "golang.org", "toolchain")}
	toolchains, _ := filepath.Glob(filepath.Join(cache, "golang.org", "toolchain@*"))
	out = append(out, toolchains...)
	for _, sum := range sums {
		for _, line := range strings.Split(sum, "\n") {
			fields := strings.Fields(line)
			if len(fields) != 3 {
				continue
			}
			module, version := escapedCacheName(fields[0]), escapedCacheName(strings.TrimSuffix(fields[1], "/go.mod"))
			if !filepath.IsLocal(module) || strings.ContainsAny(version, `/\`) {
				continue
			}
			out = append(out, filepath.Join(cache, module+"@"+version), filepath.Join(download, module, "@v"))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func escapedCacheName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if 'A' <= r && r <= 'Z' {
			b.WriteByte('!')
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// GitCommonDir is the .git folder that dir's worktree belongs to, or "".
func GitCommonDir(dir string) string {
	common, _ := GitDirs(dir)
	return common
}

// GitDirs also returns the worktree's own folder in that .git folder. Neither
// comes from the job's .git file, which it can rewrite (docs/adr/0020).
func GitDirs(dir string) (common, admin string) {
	if admin = seatfile.AdminDir(dir); admin == "" {
		return "", ""
	}
	return filepath.Dir(filepath.Dir(admin)), admin
}

// GoModules is the Go module cache, or "" when there is none.
func GoModules(getenv func(string) string) string {
	dir := getenv("GOMODCACHE")
	if dir == "" {
		root, _, _ := strings.Cut(getenv("GOPATH"), string(os.PathListSeparator))
		if root == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return ""
			}
			root = filepath.Join(home, "go")
		}
		dir = filepath.Join(root, "pkg", "mod")
	}
	real, err := Resolve(dir)
	if err != nil || filepath.Dir(real) == real {
		return ""
	}
	return real
}

// Resolve returns the absolute path with its links followed.
func Resolve(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return seatfile.RealPath(abs)
}

var xcodeLink = "/var/db/xcode_select_link"

func selectedXcode(link string) string {
	dir, err := Resolve(link)
	if err != nil {
		return ""
	}
	if app, ok := strings.CutSuffix(filepath.ToSlash(dir), "/Contents/Developer"); ok {
		return filepath.FromSlash(app)
	}
	return dir
}

var brewFolders = []string{"Cellar", "opt", "bin", "lib", "include", "share"}

// Tools lists where this machine keeps the programs a job runs: Homebrew's
// program folders, Apple's, and the install folder of each of go, node, python3 and git.
func Tools(getenv func(string) string, platform string) []string {
	var out []string
	if platform == "darwin" {
		for _, name := range brewFolders {
			out = append(out, filepath.Join("/opt/homebrew", name))
		}
		out = append(out, "/Library/Developer", "/Applications/Xcode.app", "/opt/homebrew/etc/ca-certificates/cert.pem")
		if xcode := selectedXcode(xcodeLink); xcode != "" {
			out = append(out, xcode)
		}
		settings, _ := filepath.Glob("/opt/homebrew/etc/openssl@*/openssl.cnf")
		out = append(out, settings...)
	}
	name, suffix, tools := "HOME", "", []string{"go", "node", "python3", "git"}
	if platform == "windows" {
		name, suffix = "USERPROFILE", ".exe"
		tools = append(tools, "python")
	}
	home, err := Resolve(getenv(name))
	if err != nil || getenv(name) == "" {
		return Existing(out)
	}
	if roaming := getenv("APPDATA"); platform == "windows" && roaming != "" {
		out = append(out, filepath.Join(roaming, "go", "telemetry"))
	}
	out = append(out, filepath.Join(home, "Library", "Application Support", "go", "telemetry"), filepath.Join(home, ".config", "go", "telemetry"), filepath.Join(home, ".config", "git", "ignore"))
	for _, tool := range tools {
		for _, dir := range filepath.SplitList(getenv("PATH")) {
			program, err := Resolve(filepath.Join(dir, tool+suffix))
			if err != nil || !filepath.IsAbs(dir) || platform == "windows" && strings.EqualFold(filepath.Base(dir), "WindowsApps") {
				continue
			}
			if info, err := os.Stat(program); err != nil || !info.Mode().IsRegular() || platform != "windows" && info.Mode()&0o111 == 0 {
				continue
			}
			if folder := installFolder(program, home, platform); folder != "" {
				out = append(out, folder)
			}
			break
		}
	}
	slices.Sort(out)
	return Existing(slices.Compact(out))
}

// DirectPath resolves the links version managers put on a Windows PATH:
// PowerShell finds nothing through one whose parent it cannot read (measured).
func DirectPath(env []string) []string {
	out := slices.Clone(env)
	for i, kv := range out {
		name, value, _ := strings.Cut(kv, "=")
		if !strings.EqualFold(name, "PATH") {
			continue
		}
		dirs := filepath.SplitList(value)
		for j, dir := range dirs {
			if real, err := seatfile.RealPath(dir); err == nil && filepath.IsAbs(dir) {
				dirs[j] = real
			}
		}
		out[i] = name + "=" + strings.Join(dirs, string(os.PathListSeparator))
	}
	return out
}

const ScriptPolicy = "PSExecutionPolicyPreference"

func RunsOwnScripts() bool { return runsOwnScripts() }

func installFolder(program, home, platform string) string {
	bin := filepath.Dir(program)
	folder, inBin := filepath.Dir(bin), filepath.Base(bin) == "bin"
	if platform == "windows" {
		if inBin = inBin || filepath.Base(bin) == "cmd"; !inBin {
			folder, inBin = bin, true
		}
	}
	if !inBin || filepath.Dir(folder) == folder {
		return ""
	}
	if inside, err := filepath.Rel(folder, home); err != nil || filepath.IsLocal(inside) {
		return ""
	}
	if below, err := filepath.Rel(home, folder); err == nil && filepath.IsLocal(below) && filepath.Dir(below) == "." {
		return ""
	}
	return folder
}

// Existing drops the paths that are not there.
func Existing(paths []string) []string {
	return slices.DeleteFunc(paths, func(p string) bool {
		_, err := os.Stat(p)
		return err != nil
	})
}
