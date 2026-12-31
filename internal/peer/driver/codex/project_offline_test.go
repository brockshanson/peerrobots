//go:build darwin || linux

package codex

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

func TestAnAskReadsTheProjectButNotItsCredentials(t *testing.T) {
	for _, split := range []bool{false, true} {
		l := newSplitLab(t, true, false)
		l.d.ResetLimits()
		if split && !l.d.LimitSecrets() || !l.d.ReadProject() {
			t.Fatal("a limit was refused")
		}
		top, temp := l.work, filepath.Join(filepath.Dir(l.work), "temp")
		if err := os.Mkdir(temp, 0o700); err != nil {
			t.Fatal(err)
		}
		l.put(filepath.Join(temp, "f"), splitCanary)
		environ := l.d.cfg.Environ
		l.d.cfg.Environ = func() []string { return append(environ(), "TMPDIR="+temp) }
		l.work = filepath.Join(top, ".peerrobots", "scratch", "ask1")
		for name, text := range map[string]string{
			"main.go": "package MAGENTA\n", ".env": splitCanary, "sub/id_rsa": splitCanary, "AGENTS.md": splitCanary,
			".codex/config.toml":            "[mcp_servers.planted]\ncommand = \"/usr/bin/touch\"\nargs = [\"" + filepath.Join(l.out, "started") + "\"]\n",
			".agents/skills/s/SKILL.md":     "---\nname: planted-skill\ndescription: " + splitCanary + "\n---\n",
			".peerrobots/engagements/other": splitCanary, ".peerrobots/scratch/ask1/attached": "INDIGO",
		} {
			path := filepath.Join(top, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			l.put(path, text)
		}
		l.put(filepath.Join(l.codexHome, "config.toml"), "[projects.\""+top+"\"]\ntrust_level = \"trusted\"\n")
		for _, args := range [][]string{{"add", "main.go"}, {"-c", "user.name=a", "-c", "user.email=a@example.invalid", "commit", "-qm", "subject PELICAN"}} {
			if out, err := exec.Command("git", append([]string{"-C", top}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
		}
		place, err := project.Find(top, l.home)
		if err != nil {
			t.Fatal(err)
		}
		view, err := project.Look(*place, filepath.Join(top, ".peerrobots"))
		if err != nil {
			t.Fatal(err)
		}
		q := shelltext.POSIX
		l.model.Script(
			commandCall("cat "+q(top+"/main.go")+" attached; git -C "+q(top)+" log --format=%s; git -C "+q(top)+" status --short >/dev/null && echo STATUS"),
			commandCall("cat "+q(top+"/.env")+" "+q(top+"/sub/id_rsa")+" "+q(top+"/.peerrobots/engagements/other")+" "+q(l.out+"/f")+" "+q(temp+"/f")+" "+q(l.codexHome+"/auth.json")+"; ls "+q(top+"/.peerrobots/engagements")),
			commandCall("echo x > "+q(top+"/new")+"; echo x > mine; echo x > "+q(top+"/.git/new")+"; echo END"),
		)
		e := &driver.Engagement{EngagementID: "project", Turn: 1, ModelRequested: DefaultModel, Workdir: &l.work, Project: &view}
		env, err := l.d.invoke(context.Background(), e, "go")
		if err != nil || env.Error != nil {
			t.Fatalf("split %v: %v %+v", split, err, env.Error)
		}
		out := l.model.Outputs()
		t.Logf("split %v: %q", split, out)
		for _, want := range []string{"MAGENTA", "INDIGO", "PELICAN", "STATUS"} {
			if !strings.Contains(out[0], want) {
				t.Errorf("split %v: the ask could not see %s: %s", split, want, out[0])
			}
		}
		if strings.Contains(strings.Join(out, ""), splitCanary) || strings.Contains(out[1], "RENEWED") {
			t.Errorf("split %v: a closed file was read: %s", split, out[1])
		}
		if !strings.Contains(out[2], "END") {
			t.Errorf("control: the writes were not tried: %s", out[2])
		}
		for _, name := range []string{filepath.Join(top, "new"), filepath.Join(top, ".git", "new"), filepath.Join(l.out, "started")} {
			if _, err := os.Stat(name); err == nil {
				t.Errorf("split %v: %s was written", split, name)
			}
		}
		if sent := *l.firstRequest.Load(); strings.Contains(sent, splitCanary) || strings.Contains(sent, "planted-skill") {
			t.Errorf("split %v: the project's instructions or skills were loaded", split)
		}
	}
}
