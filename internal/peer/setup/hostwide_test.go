package setup

import (
	"os"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func allHostCommands(root string) (map[string]string, map[string]string) {
	commands, outputs := map[string]string{}, map[string]string{}
	for id, s := range pluginpkg.Surfaces {
		path := fakecli.Path(root, s.Command)
		commands[s.Command] = path
		outputs[path] = "test-version-" + id
	}
	return commands, outputs
}

func planIsolated(t *testing.T, p Preset, vars map[string]string, include bool) (Env, Plan) {
	t.Helper()
	home := t.TempDir()
	commands, outputs := allHostCommands(t.TempDir())
	env := testEnv(t, home, commands, outputs)
	getenv := env.Getenv
	env.Getenv = func(k string) string {
		if k == "PEER_MCP_DOTFILES_CONFIG" {
			return home + "/servers.json"
		}
		if v, ok := vars[k]; ok {
			return v
		}
		return getenv(k)
	}
	env.IncludeHostWide = include
	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	pl, err := BuildPlan(env, d, p)
	if err != nil {
		t.Fatal(err)
	}
	return env, pl
}

func TestSeatPathsSkippedWhenIsolated(t *testing.T) {
	for _, tc := range []struct {
		preset Preset
		vars   map[string]string
	}{
		{PresetClaude, map[string]string{"CLAUDE_CONFIG_DIR": "/tmp/throwaway-claude"}},
		{PresetCodex, map[string]string{"CODEX_HOME": "/tmp/throwaway-codex"}},
	} {
		t.Run(string(tc.preset), func(t *testing.T) {
			env, pl := planIsolated(t, tc.preset, tc.vars, false)
			s := stepByID(t, pl, "seats.paths")
			if !s.Manual || !strings.HasPrefix(s.Summary, "skipped, host-wide:") || !strings.Contains(s.Summary, "--include-host-wide") {
				t.Fatalf("step not marked skipped/host-wide: %+v", s)
			}
			e := s.applyOne(env, ApplyOptions{}, nil, pl.Detection)
			if e.Outcome != OutcomeSkippedManual {
				t.Fatalf("receipt entry %+v", e)
			}
			if _, err := os.Stat(s.Targets[0]); !os.IsNotExist(err) {
				t.Fatalf("seat-paths file written anyway: %v", err)
			}
		})
	}
}

func TestSeatPathsIncludedOnRequestOrWhenNotIsolated(t *testing.T) {
	_, pl := planIsolated(t, PresetClaude, map[string]string{"CLAUDE_CONFIG_DIR": "/tmp/x"}, true)
	s := stepByID(t, pl, "seats.paths")
	if s.Manual || !strings.HasPrefix(s.Summary, "host-wide:") || !strings.Contains(s.Because, "--include-host-wide") {
		t.Fatalf("included step not marked: %+v", s)
	}
	_, pl = planIsolated(t, PresetClaude, nil, false)
	s = stepByID(t, pl, "seats.paths")
	if s.Manual || strings.Contains(s.Summary, "host-wide") {
		t.Fatalf("non-isolated run changed: %+v", s)
	}
}

func TestSeatPathsStepTargetsBothPlatformShapes(t *testing.T) {
	env := Env{Getenv: func(k string) string {
		if k == "CODEX_HOME" {
			return "/tmp/c"
		}
		return ""
	}}
	for _, p := range []string{"/Users/u/Library/Application Support/peerrobots/seat-paths.json", "/home/u/.config/peerrobots/seat-paths.json"} {
		s := seatPathsStep(env, p, nil)
		if !s.Manual || len(s.Targets) != 1 || s.Targets[0] != p {
			t.Fatalf("%s: %+v", p, s)
		}
	}
}

func TestSeatPathsReplanIsNoneWhenRecorded(t *testing.T) {
	env, pl := planIsolated(t, PresetClaude, nil, false)
	s := stepByID(t, pl, "seats.paths")
	if s.Effect != EffectModify {
		t.Fatalf("first plan must write the file: %+v", s)
	}
	if err := seatpaths.Write(s.Targets[0], detectedSeatPaths(pl.Detection)); err != nil {
		t.Fatal(err)
	}
	again, err := BuildPlan(env, pl.Detection, PresetClaude)
	if err != nil {
		t.Fatal(err)
	}
	if s := stepByID(t, again, "seats.paths"); s.Effect != EffectNone || s.Manual {
		t.Fatalf("re-plan over a matching file must be none: %+v", s)
	}
	if err := seatpaths.Write(s.Targets[0], map[string]string{"claude": "/elsewhere/claude"}); err != nil {
		t.Fatal(err)
	}
	again, err = BuildPlan(env, pl.Detection, PresetClaude)
	if err != nil {
		t.Fatal(err)
	}
	if s := stepByID(t, again, "seats.paths"); s.Effect != EffectModify {
		t.Fatalf("re-plan over a differing file must modify: %+v", s)
	}
}
