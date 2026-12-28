// Command genplanfixture regenerates schemas/examples-setup-plan.v1.jsonl,
// the fixture the JSON Schema conformance suite validates.
//
// The fixture is generated rather than hand-written for one reason: a
// hand-written example drifts from the code the moment a field moves, and
// a stale example that still validates is worse than none — it certifies a
// shape nothing emits. Regenerating is one command:
//
//	go run ./tools/genplanfixture /home/example > schemas/examples-setup-plan.v1.jsonl
//
// The synthetic home and the fixed timestamp/build stamp keep the output
// byte-identical across machines, so regenerating on a different host
// produces no diff unless the artifact shape actually changed.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/setup"
)

func main() {
	home := os.Args[1]
	env := setup.Env{
		Executable: func() (string, error) { return "", os.ErrNotExist },
		Getenv:     func(string) string { return "" },
		HomeDir:    func() (string, error) { return home, nil },
		LookPath: func(name string) (string, error) {
			switch name {
			case "peer":
				return "/usr/local/bin/peer", nil
			case "claude":
				return "/usr/local/bin/claude", nil
			case "codex":
				return "/usr/local/bin/codex", nil
			case "go":
				return "/usr/local/bin/go", nil
			}
			return "", os.ErrNotExist
		},
		Run: func(name string, args ...string) ([]byte, error) {
			switch name {
			case "/usr/local/bin/peer":
				return []byte(`{"version":"v0.30.0","commit":"0000000","dirty":false}`), nil
			case "/usr/local/bin/claude":
				return []byte("2.1.238 (Claude Code)"), nil
			case "/usr/local/bin/codex":
				return []byte("codex-cli 0.146.0"), nil
			case "/usr/local/bin/go":
				return []byte("go1.24.6\n"), nil
			}
			return nil, os.ErrNotExist
		},
		Now:     func() time.Time { return time.Date(2026, 8, 20, 12, 0, 0, 0, time.UTC) },
		GoFloor: setup.GoFloor,
	}
	d, err := setup.Detect(env)
	if err != nil {
		panic(err)
	}
	for _, preset := range []setup.Preset{setup.PresetStandalone, setup.PresetAllHosts} {
		pl, err := setup.BuildPlan(env, d, preset)
		if err != nil {
			panic(err)
		}
		pl.CreatedBy = setup.Creator{Tool: "peer-setup", Version: "v0.30.0", Commit: "0000000", Dirty: false}
		if err := pl.Freeze(); err != nil {
			panic(err)
		}
		raw, err := json.Marshal(pl)
		if err != nil {
			panic(err)
		}
		fmt.Println(string(raw))
	}
}
