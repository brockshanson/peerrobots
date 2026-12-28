package engage

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func TestWaveJEffectProducerWiring(t *testing.T) {
	ws := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", ws}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
	}
	run("init", "-q")
	file := filepath.Join(ws, "tracked")
	if err := os.WriteFile(file, []byte("old\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("add", "tracked")
	run("-c", "user.name=Wave J fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "baseline")
	repo := ws
	lane := filepath.Join(t.TempDir(), "lane")
	run("worktree", "add", "-q", "-b", "lane", lane)
	ws, file = lane, filepath.Join(lane, "tracked")
	opts := testOpts(t, "effect observer")
	opts.RepoRoot = repo
	opts.Stderr = io.Discard
	opts.startLease = func(supervisor.Options) (*supervisor.Handle, *supervisor.Lease, error) {
		return nil, nil, errors.New("fixture lease unavailable")
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		t.Fatal(err)
	}
	id := "eng_0123456789ab"
	row := &registry.Row{EngagementID: id, Seat: "codex", Workdir: &ws, Fence: fence.Profile{fence.SlatFS: {Mode: "worktree"}}}
	lease := startProviderLease(opts, row, events, "consultant", &fakeLauncher{})
	defer lease.stop()
	if err := os.WriteFile(file, []byte("new\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := events.Append(id, pevent.EngagementCaptured, "codex", "consultant", nil); err != nil {
		t.Fatal(err)
	}
	lines := readEvents(t, opts.LogDir)
	data := lines[len(lines)-1]["data"].(map[string]interface{})
	observed, ok := data["effect_observation"].(map[string]interface{})
	if !ok || observed["availability"] != "available" || observed["last_effect_at"] == nil || observed["last_effect_at"] == "" || observed["added"] != float64(1) || observed["deleted"] != float64(1) {
		t.Fatalf("real completion lost observed residue: %#v", data)
	}
	lease.stop()
	if _, err := events.Append(id, pevent.EngagementCaptured, "codex", "consultant", nil); err != nil {
		t.Fatal(err)
	}
	lines = readEvents(t, opts.LogDir)
	data = lines[len(lines)-1]["data"].(map[string]interface{})
	if _, ok := data["effect_observation"]; ok {
		t.Fatal("observer retained after cleanup")
	}
}
