package main

import (
	"fmt"
	"strings"
)

func extractAttachFlags(args []string) (paths, rest []string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		if a != "--attach" && !strings.HasPrefix(a, "--attach=") {
			rest = append(rest, a)
			continue
		}
		var path string
		if a == "--attach" {
			i++
			if i >= len(args) {
				return nil, nil, fmt.Errorf("--attach requires a path")
			}
			path = args[i]
		} else {
			path = strings.TrimPrefix(a, "--attach=")
		}
		if path == "" {
			return nil, nil, fmt.Errorf("--attach requires a path")
		}
		paths = append(paths, path)
	}
	return
}
