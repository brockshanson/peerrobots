package selfcheck

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
)

type Job string

const (
	Ask      Job = "ask"
	Hire     Job = "hire"
	FollowUp Job = "follow-up"
)

type Key struct {
	Seat     string `json:"seat"`
	Path     string `json:"path"`
	Install  string `json:"install"`
	System   System `json:"system"`
	Launch   string `json:"launch"`
	Job      Job    `json:"job"`
	Worktree bool   `json:"worktree"`
	Peer     string `json:"peer"`
	Check    string `json:"check"`
}

type System struct {
	OS       string            `json:"os"`
	Build    string            `json:"build"`
	Kernel   string            `json:"kernel"`
	CPU      string            `json:"cpu"`
	Helpers  map[string]string `json:"helpers,omitempty"`
	Settings map[string]string `json:"settings,omitempty"`
}

func (k Key) name() (string, error) {
	for field, value := range map[string]string{
		"seat": k.Seat, "path": k.Path, "install": k.Install, "launch": k.Launch, "job": string(k.Job), "peer": k.Peer, "check": k.Check,
		"system": k.System.OS, "system build": k.System.Build, "kernel": k.System.Kernel, "cpu": k.System.CPU,
	} {
		if value == "" {
			return "", fmt.Errorf("the check's key has no %s", field)
		}
	}
	return hashOf(k), nil
}

func hashOf(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type Launch struct {
	Args     []string
	Env      []string
	Settings map[string]string
	Policy   string
	PerJob   map[string]string
}

func (l Launch) Hash() string {
	names := map[string]string{}
	for value, name := range l.PerJob {
		if value != "" {
			names[value], names[strings.ReplaceAll(value, `\`, `\\`)], names[strings.ReplaceAll(value, `\`, "/")] = name, name, name
		}
	}
	values := slices.Collect(maps.Keys(names))
	slices.SortFunc(values, func(a, b string) int { return cmp.Or(len(b)-len(a), strings.Compare(a, b)) })
	var pairs []string
	for _, value := range values {
		pairs = append(pairs, value, "<"+names[value]+">")
	}
	fixed := strings.NewReplacer(pairs...).Replace
	args := make([]string, len(l.Args))
	for i, arg := range l.Args {
		args[i] = fixed(arg)
	}
	variables := make([]string, len(l.Env))
	for i, entry := range l.Env {
		variables[i], _, _ = strings.Cut(entry, "=")
	}
	slices.Sort(variables)
	settings := make(map[string]string, len(l.Settings))
	for name, text := range l.Settings {
		settings[fixed(name)] = fixed(text)
	}
	return hashOf([]any{args, slices.Compact(variables), settings, fixed(l.Policy)})
}

func HashInstall(paths ...string) (string, error) {
	if len(paths) == 0 {
		return "", errors.New("hash an install: no files")
	}
	var all [][]string
	for _, root := range paths {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			var content string
			switch {
			case info.Mode()&fs.ModeSymlink != 0:
				content, err = os.Readlink(path)
				if to, statErr := os.Stat(path); err == nil && statErr == nil && to.Mode().IsRegular() {
					sum, readErr := agyfreeze.SHA256File(path)
					if err = readErr; errors.Is(err, fs.ErrPermission) {
						sum, err = "unreadable", nil
					}
					content += " " + sum
				}
			case info.Mode().IsRegular():
				content, err = agyfreeze.SHA256File(path)
			case !info.IsDir():
				err = fmt.Errorf("%s is not a file, folder or link", path)
			}
			all = append(all, []string{root, filepath.ToSlash(rel), info.Mode().String(), content})
			return err
		})
		if err != nil {
			return "", fmt.Errorf("hash an install: %w", err)
		}
	}
	return hashOf(all), nil
}
