package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/testutil/beadtest"
)

func trustedProject(t *testing.T, dir string) {
	t.Helper()
	beadtest.Trust(t, bead.SetTrust, dir)
	t.Chdir(dir)
}

func TestTrustJobsLetsPeerActOnJobsFromElsewhere(t *testing.T) {
	root, home := filepath.Join(t.TempDir(), "registry"), t.TempDir()
	t.Setenv("PEER_REGISTRY_ROOT", root)
	const id = "eng_01hzy8v2q3r4s5t6v7w8x9y0za"
	row, folder := statusTestRow(id, registry.StateIdle), "/work/theirs"
	row.Workdir, row.Seat = &folder, "codex"
	if err := registry.Create(root, row); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	run := func(args ...string) (int, string, string) {
		out, errout := withFakeStdio(t, t.TempDir(), "")
		code := run(args, out, errout)
		return code, readFile(t, out.Name()), readFile(t, errout.Name())
	}
	if code, _, text := run("ack", id); code == exitOK || !strings.Contains(text, registry.TrustCommand) {
		t.Fatalf("ack of a job from elsewhere = %d %s", code, text)
	}
	if code, out, text := run("status", id); code != exitOK || !strings.Contains(out, id) {
		t.Fatalf("a job from elsewhere can't be shown: %d %s%s", code, out, text)
	}
	if _, _, text := run("ack", "--all"); !strings.Contains(text, "1 not saved by this peer") || !strings.Contains(text, registry.TrustCommand) || strings.Contains(text, "newer") {
		t.Fatalf("ack --all doesn't say why it skipped the job: %s", text)
	}
	for _, want := range []string{id + "  codex  /work/theirs\npeer can now act on 1 job", "Nothing to do"} {
		if code, out, text := run("trust", "jobs"); code != exitOK || !strings.Contains(out, want) {
			t.Fatalf("trust jobs = %d %s%s", code, out, text)
		}
	}
	if _, _, text := run("ack", id); strings.Contains(text, registry.TrustCommand) {
		t.Fatalf("ack is still refused: %s", text)
	}
}

func TestTrustBeadsIsPerProject(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	t.Chdir(dir)
	for _, step := range []struct {
		args string
		code int
		says string
	}{
		{"beads", exitOK, "Beads is on"}, {"beads", exitOK, "already on"}, {"beads --remove", exitOK, "Beads is off"},
		{"", exitUsage, ""}, {"jobs --remove", exitUsage, ""}, {"everything", exitUsage, ""},
	} {
		out, errout := withFakeStdio(t, t.TempDir(), "")
		if code := runTrust(strings.Fields(step.args), out, errout); code != step.code || !strings.Contains(readFile(t, out.Name()), step.says) {
			t.Errorf("trust %s = %d %s%s", step.args, code, readFile(t, out.Name()), readFile(t, errout.Name()))
		}
	}
	if err := bead.CheckTrust(t.Context(), "."); err == nil || os.Getenv("XDG_CONFIG_HOME") == "" {
		t.Fatal("Beads is still on")
	}
}
