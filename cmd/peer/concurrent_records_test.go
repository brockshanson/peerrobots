package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentRequestKeyRecovery(t *testing.T) {
	const rounds = 8
	proctest.Run(t, 4, func(dir string) {
		stale, err := json.Marshal(askKeyRecord{Version: 1, ArgsSHA256: "same", ClaimantPID: deadPID(t)})
		if err != nil {
			t.Fatal(err)
		}
		stale = append([]byte(strings.Repeat(" ", 128<<10)), stale...)
		for i := range rounds {
			key := fmt.Sprint(i)
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(key)))), stale, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}, func(p *proctest.Process) {
		for i := range rounds {
			key := fmt.Sprint(i)
			p.Barrier()
			out, err := claimAskKey(p.Dir, key, "same")
			if err != nil {
				t.Fatal(err)
			}
			if out.Claim != nil {
				if err := os.Mkdir(filepath.Join(p.Dir, "winner-"+key), 0o700); err != nil {
					t.Fatalf("key %s granted twice: %v", key, err)
				}
				id := fmt.Sprintf("eng_%d", p.Index)
				out.Claim.RecordEngagementID(id)
				out.Claim.Admitted(id, 0, []byte(id))
			} else if out.Refusal == nil && out.Replay == nil {
				t.Fatal("no decision for duplicate")
			}
			p.Barrier()
			got, err := claimAskKey(p.Dir, key, "same")
			if err != nil || got.Replay == nil || got.Replay.EngagementID == "" || string(got.Replay.Stdout) != got.Replay.EngagementID {
				t.Fatalf("lost replay for key %s: %+v, %v", key, got, err)
			}
		}
	}, nil)
}

func TestConcurrentPanelSynthesis(t *testing.T) {
	const parent = "eng_panel"
	proctest.Run(t, 3, nil, func(p *proctest.Process) {
		for i := range 12 {
			key := fmt.Sprintf("voice_%d_%d", p.Index, i)
			row := &registry.PanelSynthesis{PanelEngagementID: parent, EngagementID: "eng_" + key, ObservedModel: key}
			if err := storePanelSynthesis(p.Dir, row); err != nil {
				t.Fatal(err)
			}
			if registry.PanelSynthesisSkipped(p.Dir, parent) {
				t.Fatal("misread a completed synthesis as skipped")
			}
			got, err := findPanelSynthesis(p.Dir, parent)
			if err != nil || got == nil || got.EngagementID != "eng_"+got.ObservedModel {
				t.Fatalf("synthesis: %+v, %v", got, err)
			}
		}
		p.Barrier()
		if err := storePanelSynthesis(p.Dir, &registry.PanelSynthesis{PanelEngagementID: parent, Status: "skipped"}); err != nil {
			t.Fatal(err)
		}
		if !registry.PanelSynthesisSkipped(p.Dir, parent) {
			t.Fatal("lost skipped synthesis")
		}
	}, nil)
}

func TestConcurrentWorkerLogs(t *testing.T) {
	const rounds, workers = 8, 3
	ids := []string{"eng_ask", "eng_hire"}
	proctest.Run(t, workers, func(dir string) {
		for _, id := range ids {
			shortIDRow(t, dir, id)
		}
	}, func(p *proctest.Process) {
		for i := range rounds {
			line := fmt.Sprintf("worker-%d-%d", p.Index, i)
			logOnly := func(cmd *exec.Cmd) error {
				_, err := fmt.Fprintln(cmd.Stderr, detachedHireFailed, line)
				return err
			}
			startAskWorkerProcess, startHireWorkerProcess = logOnly, logOnly
			if err := spawnDetachedAskWorker(engage.AskOptions{RegistryRoot: p.Dir, EnvelopeRoot: p.Dir}, ids[0]); err != nil {
				t.Fatal(err)
			}
			if err := spawnDetachedHireWorker(engage.HireOptions{RegistryRoot: p.Dir, EnvelopeRoot: p.Dir}, ids[1]); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(judgeFailure(p.Dir, &ids[1]), "worker-") {
				t.Fatal("missing judge failure")
			}
			if data, err := os.ReadFile(filepath.Join(p.Dir, ids[0]+".stderr.log")); err != nil || !strings.Contains(string(data), line+"\n") {
				t.Fatalf("missing ask write %q: %v", line, err)
			}
		}
	}, func(dir string) {
		for _, id := range ids {
			data, err := os.ReadFile(filepath.Join(dir, id+".stderr.log"))
			if err != nil || strings.Count(string(data), "\n") != workers*rounds {
				t.Fatalf("log for %s: %q %v", id, data, err)
			}
			for w := range workers {
				for i := range rounds {
					want := fmt.Sprintf("%s worker-%d-%d\n", detachedHireFailed, w, i)
					if strings.Count(string(data), want) != 1 {
						t.Errorf("%s: expected %q once", id, want)
					}
				}
			}
		}
	})
}

func TestConcurrentPluginPayloads(t *testing.T) {
	proctest.Run(t, 3, nil, func(p *proctest.Process) {
		payload := filepath.Join(t.TempDir(), "payload")
		if err := os.CopyFS(payload, os.DirFS(repoPluginPayloadDir(t))); err != nil {
			t.Fatal(err)
		}
		version := fmt.Sprintf("1.0.%d", p.Index)
		manifest := fmt.Sprintf("{\"name\":\"peer\",\"version\":%q,\"author\":{\"name\":\"fixture\"}}", version)
		for name, text := range map[string]string{"manifest.json": manifest, "commands/ask.md": version, "commands/status.md": version} {
			if err := os.WriteFile(filepath.Join(payload, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		out := filepath.Join(p.Dir, "plugins", "peer")
		for i := range 6 {
			p.Barrier()
			if code := runPlugin([]string{"emit", "--host", "claude", "--payload", payload, "--out", out, "--marketplace", p.Dir}, stdout, stderr); code != exitOK {
				t.Fatalf("emit exited %d: %s", code, readFile(t, stderr.Name()))
			}
			p.Barrier()
			ask := readFile(t, filepath.Join(out, "commands", "ask.md"))
			status := readFile(t, filepath.Join(out, "commands", "status.md"))
			plugin := readFile(t, filepath.Join(out, ".claude-plugin", "plugin.json"))
			market := readFile(t, filepath.Join(p.Dir, ".claude-plugin", "marketplace.json"))
			if ask == "" || ask != status || !strings.Contains(plugin, ask) || !strings.Contains(market, ask) {
				t.Fatalf("round %d mixed payloads: ask %q, status %q, manifest %q, marketplace %q", i, ask, status, plugin, market)
			}
		}
	}, nil)
}

func TestManagedPluginOutputLock(t *testing.T) {
	root := filepath.Join(t.TempDir(), "plugins", "peerrobots")
	if err := os.MkdirAll(root+".peer-emit.lock", 0o700); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, "plugins", "peer")
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	args := []string{"emit", "--host", "claude", "--payload", repoPluginPayloadDir(t), "--out", out, "--marketplace", root}
	if code := runPlugin(args, stdout, stderr); code != exitTransactionError || !strings.Contains(readFile(t, stderr.Name()), "lock output") {
		t.Fatalf("expected refusal on inaccessible setup lock, got %d", code)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("created part of the marketplace: %v", err)
	}
}

func TestPluginEmitWithReadOnlyParent(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions that apply to this user")
	}
	parent := t.TempDir()
	out := filepath.Join(parent, "out")
	if err := os.Mkdir(out, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if code := runPlugin([]string{"emit", "--host", "claude", "--payload", repoPluginPayloadDir(t), "--out", out}, stdout, stderr); code != exitOK {
		t.Fatalf("exit %d: %s", code, readFile(t, stderr.Name()))
	}
}
