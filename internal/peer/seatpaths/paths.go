// Package seatpaths shares setup's detected executable paths with GUI-launched drivers.
package seatpaths

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
)

func ConfigPath(getenv func(string) string, home func() (string, error)) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if home == nil {
		home = func() (string, error) {
			if h := getenv("HOME"); h != "" {
				return h, nil
			}
			return os.UserHomeDir()
		}
	}
	root := getenv("XDG_CONFIG_HOME")
	if root == "" || !filepath.IsAbs(root) {
		h, err := home()
		if err != nil {
			return "", err
		}
		switch runtime.GOOS {
		case "darwin":
			root = filepath.Join(h, "Library", "Application Support")
		case "windows":
			root = getenv("APPDATA")
			if root == "" {
				root = filepath.Join(h, "AppData", "Roaming")
			}
		default:
			root = filepath.Join(h, ".config")
		}
	}
	return filepath.Join(root, "peerrobots", "seat-paths.json"), nil
}
func Saved(name string, getenv func(string) string) string {
	// Injected empty environments describe an isolated world. Do not silently
	// read an operator's real profile when a fixture deliberately omits it.
	if getenv != nil && getenv("XDG_CONFIG_HOME") == "" && getenv("HOME") == "" && getenv("USERPROFILE") == "" && getenv("APPDATA") == "" {
		return ""
	}
	path, err := ConfigPath(getenv, nil)
	if err != nil {
		return ""
	}
	raw, err := fsutil.ReadFile(path)
	if err != nil {
		return ""
	}
	var paths map[string]string
	if json.Unmarshal(raw, &paths) != nil {
		return ""
	}
	p := paths[name]
	if !filepath.IsAbs(p) {
		return ""
	}
	if _, ok := ParseStorePath(p); ok {
		return p
	}
	info, err := os.Stat(p)
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode()&0111 == 0) {
		return ""
	}
	return p
}

// Stored returns the recorded path only when it names a stored copy. It does so
// even when the copy is gone, so the caller refuses instead of trying PATH.
func Stored(name string, getenv func(string) string) string {
	p := Saved(name, getenv)
	if _, ok := ParseStorePath(p); ok {
		return p
	}
	return ""
}

// Command falls back to normal executable lookup when setup has not recorded
// a usable path. Provider-specific explicit overrides are handled first by callers.
func Command(name string, getenv func(string) string) string {
	if p := Saved(name, getenv); p != "" {
		return p
	}
	return name
}

// Read returns the recorded paths, or an empty map when there is no file.
func Read(path string) (map[string]string, error) {
	raw, err := fsutil.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	paths := map[string]string{}
	if err := json.Unmarshal(raw, &paths); err != nil {
		return nil, fmt.Errorf("%s is not valid: %w", path, err)
	}
	if paths == nil {
		paths = map[string]string{}
	}
	return paths, nil
}

// AgyRootCopy is the agy that peer-setup ubuntu installs for Gemini.
const AgyRootCopy = "/usr/local/libexec/peerrobots/agy"

const (
	SystemBwrap = "/usr/bin/bwrap"
	BwrapCopy   = "/usr/local/libexec/peerrobots/bwrap"
)

// KeepStored returns detected with every recorded stored copy and AgyRootCopy put back,
// so a setup run cannot undo a choice by detecting the vendor's own install.
func KeepStored(path string, detected map[string]string) map[string]string {
	recorded, err := Read(path)
	if err != nil {
		return detected
	}
	out := maps.Clone(detected)
	if out == nil {
		out = map[string]string{}
	}
	for name, p := range recorded {
		if _, ok := ParseStorePath(p); ok || p == AgyRootCopy {
			out[name] = p
		}
	}
	return out
}

// Lock follows the config file. Two stores with different data roots can share it.
func Lock(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return lockfile.Acquire(path+".lock", 10*time.Second)
}

func Write(path string, paths map[string]string) error {
	raw, err := json.MarshalIndent(paths, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".seat-paths-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(append(raw, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return fsutil.RenameReplace(name, path)
}
