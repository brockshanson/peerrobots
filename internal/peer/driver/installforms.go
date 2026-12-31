package driver

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
)

var ErrNoNPMCopilot = errors.New("the npm package of Copilot starts a second package with its program (such as @github/copilot-darwin-arm64), which is not installed, so Copilot cannot start. Run `npm install -g @github/copilot`, or use another agent")

const npmCopilotLoader = "npm-loader.js"

// NPMCopilotProgram returns the program behind npm's Copilot loader, because a
// private copy of Homebrew's or conda's Node.js can't find the libraries kept beside it.
func NPMCopilotProgram(path, platform string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if resolved, err = filepath.Abs(resolved); err != nil {
		return "", err
	}
	if filepath.Base(resolved) != npmCopilotLoader {
		return path, nil
	}
	arches := []string{"arm64", "x64"}
	if runtime.GOARCH == "amd64" {
		slices.Reverse(arches)
	}
	for _, arch := range arches {
		for dir := filepath.Dir(resolved); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
			program := filepath.Join(dir, "node_modules", "@github", "copilot-"+platform+"-"+arch, "copilot")
			if info, err := os.Stat(program); err == nil && info.Mode().IsRegular() {
				return filepath.EvalSymlinks(program)
			}
		}
	}
	return "", ErrNoNPMCopilot
}

var homebrewAgy = regexp.MustCompile("^#!/bin/bash\nAGY_CLI_DISABLE_AUTO_UPDATE=\"true\" +exec \"(/[^\"$`\\\\\n]+)\" +\"\\$@\"\n?$")

// AgyProgram returns the program behind Homebrew's agy script, because a pinned
// script would start a program that peer has not pinned.
func AgyProgram(path string) (string, error) {
	for range 4 {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
			return path, err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return path, nil
		}
		found := homebrewAgy.FindSubmatch(raw)
		if found == nil {
			return path, nil
		}
		if path, err = filepath.EvalSymlinks(string(found[1])); err != nil {
			return "", err
		}
	}
	return "", errors.New("agy is a script that only starts other scripts")
}
