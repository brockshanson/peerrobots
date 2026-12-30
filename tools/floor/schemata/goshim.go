package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type shimConfig struct {
	Go        string `json:"go"`
	Tree      string `json:"tree"`
	Overlay   string `json:"overlay"`
	Checkouts string `json:"checkouts"`
}

var runName = regexp.MustCompile(`^m([0-9]+)-`)

const leaveIndexAlone = "GIT_OPTIONAL_LOCKS=0"

func goShim(args []string) int {
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "go shim:", err)
		return 2
	}
	run := filepath.Dir(filepath.Dir(self))
	dir := filepath.Dir(filepath.Dir(run))
	var cfg shimConfig
	data, err := os.ReadFile(filepath.Join(dir, "shim.json"))
	if err == nil {
		err = json.Unmarshal(data, &cfg)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "go shim:", err)
		return 2
	}
	if b, ok := ownBuild(cfg, args); ok {
		id := "-1"
		if m := runName.FindStringSubmatch(filepath.Base(run)); m != nil {
			id = m[1]
		}
		if b.install(cfg, filepath.Join(dir, "commands"), id) == nil {
			return 0
		}
	}
	cmd := exec.Command(cfg.Go, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	} else if err != nil {
		fmt.Fprintln(os.Stderr, "go shim:", err)
		return 2
	}
	return 0
}

type commandBuild struct {
	pkg   string
	out   string
	flags []string
}

func ownBuild(cfg shimConfig, args []string) (commandBuild, bool) {
	var b commandBuild
	if len(args) == 0 || args[0] != "build" {
		return b, false
	}
	for _, name := range []string{"GOOS", "GOARCH", "GOFLAGS", "CGO_ENABLED", "GOWORK"} {
		if os.Getenv(name) != "" {
			return b, false
		}
	}
	rest := args[1:]
	for len(rest) >= 2 && strings.HasPrefix(rest[0], "-") {
		switch rest[0] {
		case "-o":
			b.out = rest[1]
		case "-tags", "-ldflags":
			b.flags = append(b.flags, rest[0], rest[1])
		default:
			return b, false
		}
		rest = rest[2:]
	}
	if b.out == "" || len(rest) != 1 || !(rest[0] == "." || strings.HasPrefix(rest[0], "./") || strings.HasPrefix(rest[0], "../")) {
		return b, false
	}
	cwd, err := os.Getwd()
	if err != nil {
		return b, false
	}
	if cwd, err = filepath.EvalSymlinks(cwd); err != nil {
		return b, false
	}
	rel, err := filepath.Rel(cfg.Checkouts, filepath.Join(cwd, rest[0]))
	if err != nil {
		return b, false
	}
	parts := strings.SplitN(filepath.ToSlash(rel), "/", 3)
	if len(parts) != 3 || !strings.HasPrefix(parts[0], "slot-") || parts[1] != "repo" {
		return b, false
	}
	b.pkg = "./" + parts[2]
	if info, err := os.Stat(filepath.Join(cfg.Tree, b.pkg)); err != nil || !info.IsDir() {
		return b, false
	}
	if info, err := os.Stat(b.out); err == nil && info.IsDir() {
		return b, false
	}
	return b, true
}

func (b commandBuild) install(cfg shimConfig, cache, id string) error {
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return err
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(append([]string{b.pkg}, b.flags...), "\x00"))))[:24]
	built := filepath.Join(cache, key)
	if err := once(built, func(tmp string) error {
		args := append([]string{"build", "-overlay", cfg.Overlay, "-o", tmp}, b.flags...)
		cmd := exec.Command(cfg.Go, append(args, b.pkg)...)
		cmd.Dir = cfg.Tree
		cmd.Env = append(os.Environ(), leaveIndexAlone, "PWD="+cfg.Tree)
		return cmd.Run()
	}); err != nil {
		return err
	}
	in, err := os.Open(built)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(b.out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.WriteFile(b.out+selectorSuffix, []byte(id), 0o644)
}

func once(path string, build func(tmp string) error) error {
	for deadline := time.Now().Add(5 * time.Minute); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		lock := path + ".lock"
		if err := os.Mkdir(lock, 0o755); err != nil {
			continue
		}
		defer os.Remove(lock)
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		tmp := path + ".tmp"
		if err := build(tmp); err != nil {
			return err
		}
		return os.Rename(tmp, path)
	}
	return errors.New("timed out waiting for another process's build")
}
