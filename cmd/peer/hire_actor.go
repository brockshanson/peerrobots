package main

import (
	"fmt"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func extractActorFlag(args []string) (string, []string, error) {
	var actor string
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			return actor, append(out, args[i:]...), nil
		case arg == "--actor":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return "", nil, fmt.Errorf("--actor requires a value")
			}
			i++
			actor = args[i]
		case strings.HasPrefix(arg, "--actor="):
			actor = strings.TrimPrefix(arg, "--actor=")
			if strings.TrimSpace(actor) == "" {
				return "", nil, fmt.Errorf("--actor requires a value")
			}
		default:
			out = append(out, arg)
		}
	}
	return actor, out, nil
}

func resolveHireActor(flag string, row *registry.Row, getenv func(string) string) (string, error) {
	return resolveHireActorMode(flag, row, getenv, false)
}

func resolveHireActorMode(flag string, row *registry.Row, getenv func(string) string, devBuild bool) (string, error) {
	if row != nil {
		if row.SkipsSharedLedger() {
			return "", nil
		}
		if row.BeadActor != "" {
			return row.BeadActor, nil
		}
	} else if hireNoBead(getenv, devBuild) {
		return "", nil
	}
	return bead.ResolveActor(flag, getenv, bead.GitUserName)
}
