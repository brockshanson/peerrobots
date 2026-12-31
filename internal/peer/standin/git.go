package standin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// ErrOnlyStandIns means that PATH has the program only through a version manager that didn't say which one it would run.
var ErrOnlyStandIns = errors.New("peer found it only through a version manager, which didn't name a default version")

var found sync.Map

type lookup struct {
	path string
	err  error
}

// Find is the first program called name on PATH that a project can't choose. It goes past a stand-in it can't follow.
func Find(name string) (string, error) {
	key := name + "\x00" + os.Getenv("PATH") + "\x00" + os.Getenv("PATHEXT")
	if known, ok := found.Load(key); ok {
		if l := known.(lookup); l.err != nil || isFile(l.path) {
			return l.path, l.err
		}
	}
	path, err := find(name)
	if err == nil || errors.Is(err, ErrOnlyStandIns) {
		found.Store(key, lookup{path, err})
	}
	return path, err
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func find(name string) (string, error) {
	skipped := false
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(dir) {
			continue
		}
		path, err := exec.LookPath(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		if runtime.GOOS == "windows" {
			if managedOnWindows(dir) {
				skipped = true
				continue
			}
			return path, nil
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			continue
		}
		switch real := Program(path, resolved); real {
		case "":
			skipped = true
		case resolved:
			return path, nil
		default:
			return real, nil
		}
	}
	if skipped {
		return "", fmt.Errorf("%s: %w; install %s without the version manager, or set its default version there", name, ErrOnlyStandIns, name)
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

func managedOnWindows(dir string) bool {
	return strings.EqualFold(filepath.Base(dir), "shims") && strings.EqualFold(filepath.Base(filepath.Dir(dir)), "mise")
}

// Exec is exec.CommandContext for a program that peer runs itself.
func Exec(ctx context.Context, name string, args ...string) *exec.Cmd {
	if name == "git" {
		args = append(filters(ctx), args...)
	}
	return start(ctx, name, args...)
}

func start(ctx context.Context, name string, args ...string) *exec.Cmd {
	if filepath.IsAbs(name) {
		return exec.CommandContext(ctx, name, args...)
	}
	path, err := Find(name)
	if err != nil {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Path, cmd.Err = "", err
		return cmd
	}
	return exec.CommandContext(ctx, path, args...)
}

// Git is Exec for Git.
func Git(ctx context.Context, args ...string) *exec.Cmd {
	return Exec(ctx, "git", args...)
}

var filterKey = regexp.MustCompile(`^filter\..+\.(clean|smudge|process)$`)

func filters(ctx context.Context) []string {
	if runtime.GOOS == "windows" || !slices.ContainsFunc(filepath.SplitList(os.Getenv("PATH")), holdsStandIns) {
		return nil
	}
	key := "filters\x00" + os.Getenv("PATH") + "\x00" + os.Getenv("HOME") + "\x00" + os.Getenv("XDG_CONFIG_HOME") + "\x00" + os.Getenv("GIT_CONFIG_GLOBAL")
	if known, ok := found.Load(key); ok {
		return known.([]string)
	}
	list := start(ctx, "git", "config", "--includes", "-z", "--list")
	list.Dir, list.WaitDelay = "/", time.Second
	out, err := list.Output()
	if err != nil {
		return nil
	}
	var args []string
	for setting := range strings.SplitSeq(string(out), "\x00") {
		name, value, _ := strings.Cut(setting, "\n")
		program, rest, _ := strings.Cut(value, " ")
		if !filterKey.MatchString(name) || program == "" || strings.ContainsAny(program, "/'\"$`\\;&|(") {
			continue
		}
		path, err := exec.LookPath(program)
		if err != nil {
			continue
		}
		real, err := Find(program)
		if real == path {
			continue
		}
		run := "false"
		if err == nil {
			run = "'" + strings.ReplaceAll(real, "'", `'\''`) + "' " + rest
		}
		args = append(args, "-c", name+"="+run)
	}
	found.Store(key, args)
	return args
}

func holdsStandIns(dir string) bool {
	return filepath.Base(dir) == "shims" || isFile(filepath.Join(dir, "volta-shim"))
}
