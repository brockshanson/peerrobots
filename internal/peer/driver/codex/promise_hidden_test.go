//go:build linux

package codex

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
)

func TestPromiseAnOddNameIsHiddenFromCodex(t *testing.T) {
	for _, name := range []string{"keys", "keys (old)", "keys [old]", "keys*", "keys?", "caf\xe9"} {
		l := newSplitLab(t, true, false)
		dir := filepath.Join(l.home, "k", name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		l.put(filepath.Join(dir, "f"), splitCanary)
		l.put(filepath.Join(l.home, "open"), "OPEN")
		l.d.ResetLimits()
		vars := map[string]string{"HOME": l.home, "XDG_CONFIG_HOME": filepath.Join(l.home, "cfg")}
		if err := os.MkdirAll(filepath.Join(l.home, "cfg", "peerrobots"), 0o700); err != nil {
			t.Fatal(err)
		}
		l.put(filepath.Join(l.home, "cfg", "peerrobots", "policy.yaml"), "hidden:\n  also: ['~/k/"+name+"']\n")
		if strings.Contains(name, "\xe9") {
			l.d.cfg.Hidden = func() (hidden.Files, error) { return hidden.Files{Paths: []string{dir}}, nil }
		} else {
			l.d.cfg.Hidden = func() (hidden.Files, error) { return hidden.Load(func(k string) string { return vars[k] }, "linux") }
		}
		l.model.Script(commandCall("sh -c 'cat " + l.home + "/open " + l.home + "/k/*/f'"))
		env, err := l.d.invoke(context.Background(), &driver.Engagement{EngagementID: "x", Turn: 1, ModelRequested: DefaultModel, Workdir: &l.work}, "go")
		if err != nil || env.Error != nil {
			t.Logf("%q: refused: %v %+v", name, err, env)
			continue
		}
		out := strings.Join(l.model.Outputs(), "")
		if !strings.Contains(out, "OPEN") {
			t.Errorf("control: %q: %s", name, out)
		}
		if strings.Contains(out, splitCanary) {
			t.Errorf("%q: a real Codex command read the hidden file", name)
		}
	}
}

func TestPromiseAnEnvFileInAFolderThatIsNotUTF8IsClosed(t *testing.T) {
	l := newSplitLab(t, true, false)
	l.d.ResetLimits()
	l.d.ReadProject()
	top := l.work
	l.work = filepath.Join(top, ".peerrobots", "scratch", "ask1")
	odd := filepath.Join(top, "data", "caf\xe9")
	for _, dir := range []string{l.work, odd} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	l.put(filepath.Join(odd, ".env"), splitCanary)
	place, err := project.Find(top, l.home)
	if err != nil {
		t.Fatal(err)
	}
	view, err := project.Look(*place, filepath.Join(top, ".peerrobots"))
	if err != nil {
		t.Fatal(err)
	}
	l.model.Script(commandCall("sh -c 'cat " + top + "/data/caf*/.env'"))
	env, err := l.d.invoke(context.Background(), &driver.Engagement{EngagementID: "x", Turn: 1, ModelRequested: DefaultModel, Workdir: &l.work, Project: &view}, "go")
	if err != nil || env.Error != nil {
		t.Fatalf("%v %+v", err, env.Error)
	}
	if out := strings.Join(l.model.Outputs(), ""); strings.Contains(out, splitCanary) {
		t.Errorf("a real Codex command read .env: %s", out)
	}
}
