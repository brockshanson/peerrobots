//go:build !windows

package codex

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

const (
	currentModels = `{"models":[{"slug":"gpt-6.2-sol","visibility":"list","priority":2,"experimental_supported_tools":["clock","made_up"],"context_window":500000},` +
		`{"slug":"gpt-6.1-terra","visibility":"list","priority":5,"experimental_supported_tools":["clock"]},` +
		`{"slug":"gpt-7-terra","visibility":"hide","priority":1},{"slug":"gpt-5.5","visibility":"list","priority":0},{"slug":"gpt-9-terra","visibility":"list","priority":9,"minimal_client_version":"9.0.0"}]}`
	builtInModels = `{"models":[{"slug":"gpt-5.6-terra","visibility":"list","priority":1}]}`
)

func modelLister(t *testing.T, current string) (program string, env []string) {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{"current": current, "built-in": builtInModels} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	program = filepath.Join(dir, "codex")
	script := "#!/bin/sh\ncase \"$*\" in 'debug models') echo asked >> '" + dir + "/log'; exec /bin/cat '" + dir + "/current';; 'debug models --bundled') exec /bin/cat '" + dir + "/built-in';; *) exit 1;; esac\n"
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return program, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
}

func TestPeerPicksTheNewestTerraThatCodexOffers(t *testing.T) {
	names := offered(readCatalog(currentModels), "0.180.0")
	if want := []string{"gpt-6.2-sol", "gpt-6.1-terra"}; !slices.Equal(names, want) {
		t.Fatalf("offered %q, want %q", names, want)
	}
	for _, c := range []struct {
		names, refused []string
		want           string
		says           bool
	}{
		{names: names, want: "gpt-6.1-terra"},
		{names: append([]string{"gpt-6.4-terra"}, names...), want: "gpt-6.4-terra"},
		{names: append([]string{"gpt-6.4-terra"}, names...), refused: []string{"gpt-6.4-terra"}, want: "gpt-6.1-terra"},
		{names: names, refused: []string{"gpt-6.1-terra"}, want: "gpt-6.2-sol", says: true},
		{want: DefaultModel},
	} {
		got, note := choose(c.names, c.refused)
		if got != c.want || strings.Contains(note, c.want) != c.says {
			t.Errorf("%q without %q: %q, %q", c.names, c.refused, got, note)
		}
	}
}

func TestAJobGetsCodexsListWithoutExtraTools(t *testing.T) {
	program, env := modelLister(t, currentModels)
	d := splitDriver(t, runtime.GOOS, &fakeRunner{})
	d.cfg.Getenv = func(string) string { return "" }
	plan := launchPlan{program: program, source: program, env: env, model: "gpt-6.2-sol", args: []string{"exec"}}
	d.addModelList(t.Context(), &plan)
	dir, last := t.TempDir(), time.Now().Add(-2*listsKept)
	unused := filepath.Join(dir, "codex-list-0.json")
	if err := errors.Join(os.WriteFile(unused, nil, 0o600), os.Chtimes(unused, last, last), plan.useModelList(dir)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(unused); err == nil {
		t.Error("a list that no job used for two months is still there")
	}
	if len(plan.off) != 2 || !slices.Equal(plan.args, append(slices.Clone(plan.off), "exec")) {
		t.Fatalf("job %q, check %q", plan.args, plan.off)
	}
	path := strings.Trim(strings.TrimPrefix(plan.off[1], "model_catalog_json="), `"`)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var list struct{ Models []map[string]any }
	if err := json.Unmarshal(raw, &list); err != nil || len(list.Models) != 5 {
		t.Fatalf("%v: %s", err, raw)
	}
	for _, m := range list.Models {
		if tools, ok := m["experimental_supported_tools"].([]any); !ok || len(tools) != 0 {
			t.Errorf("%v still brings %v", m["slug"], m["experimental_supported_tools"])
		}
	}
	if list.Models[0]["context_window"] != 500000.0 || plan.offered != nil {
		t.Errorf("the list lost something: %v, %q", list.Models[0], plan.offered)
	}
}

func TestAnUnlistedModelIsRefusedWithTheListedOnes(t *testing.T) {
	program, env := modelLister(t, currentModels)
	d := splitDriver(t, runtime.GOOS, &fakeRunner{})
	d.cfg.Getenv = func(string) string { return "" }
	refused := selfcheck.Report{Stopped: errUnknownTool}
	plan := launchPlan{program: program, source: program, env: env, model: "gpt-5.6-terra"}
	d.addModelList(t.Context(), &plan)
	if r := plan.advise(refused); !r.Settled || !strings.Contains(r.Fix, `no model "gpt-5.6-terra"`) || !strings.Contains(r.Fix, "gpt-6.1-terra") {
		t.Errorf("advice %q", r.Fix)
	}
	plan = launchPlan{program: program, source: program, env: env, model: "gpt-6.1-terra"}
	d.addModelList(t.Context(), &plan)
	source := d.modelSource(program, program, env)
	if plan.advise(selfcheck.Report{Stopped: errors.New("slow")}); len(source.Refused()) != 0 {
		t.Error("a slow check ruled the model out")
	}
	if plan.advise(refused); !slices.Equal(source.Refused(), []string{"gpt-6.1-terra"}) {
		t.Errorf("ruled out %q", source.Refused())
	}
}

func TestABuiltInListIsNotTakenForACurrentOne(t *testing.T) {
	program, env := modelLister(t, builtInModels)
	d := splitDriver(t, runtime.GOOS, &fakeRunner{})
	_, current, err := d.modelSource(program, program, env).Fetch(t.Context())
	if err != nil || current {
		t.Errorf("current %v, %v", current, err)
	}
	program, env = modelLister(t, currentModels)
	if _, current, err = d.modelSource(program, program, env).Fetch(t.Context()); err != nil || !current {
		t.Errorf("current %v, %v", current, err)
	}
}
