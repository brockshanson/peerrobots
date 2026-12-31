package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

// Keep source selection separate from reading: bad syntax or seats must not
// block on stdin or create engagement state.
func extractBriefFileFlag(args []string) (path string, rest []string, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		if arg != "--brief-file" && !strings.HasPrefix(arg, "--brief-file=") {
			rest = append(rest, arg)
			continue
		}
		if path != "" {
			return "", nil, fmt.Errorf("--brief-file may be given only once")
		}
		if arg == "--brief-file" {
			i++
			if i >= len(args) || strings.HasPrefix(args[i], "--") {
				return "", nil, fmt.Errorf("--brief-file requires a path")
			}
			path = args[i]
		} else {
			path = strings.TrimPrefix(arg, "--brief-file=")
		}
		if path == "" || path == "-" {
			return "", nil, fmt.Errorf("--brief-file requires a path; use <agent> - for stdin")
		}
	}
	return
}

func briefPositionals(args []string) []string {
	for i, arg := range args {
		if arg == "--" {
			return append(args[:i:i], args[i+1:]...)
		}
	}
	return args
}

func validBriefSources(args []string, path string) bool {
	return (path == "" && len(args) == 2) || (path != "" && len(args) == 1)
}

func readBriefInput(args []string, path string, stdin io.Reader) (string, int, error) {
	arg := ""
	if path == "" {
		arg = args[1]
	}
	return readBrief(arg, path, stdin)
}

func readBrief(arg, path string, stdin io.Reader) (string, int, error) {
	var data []byte
	var err error
	switch {
	case path != "":
		data, err = os.ReadFile(path)
	case arg == "-":
		data, err = io.ReadAll(stdin)
	default:
		data = []byte(arg)
	}
	if err != nil {
		return "", exitTransactionError, fmt.Errorf("read brief: %w", err)
	}
	if len(data) == 0 || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		return "", exitUsage, fmt.Errorf("brief must be nonempty UTF-8 text without NUL")
	}
	return string(data), exitOK, nil
}
