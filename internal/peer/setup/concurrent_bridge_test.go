package setup

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots"
	"github.com/peerrobots/peerrobots/internal/peer/bridge"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentCheckedInBridge(t *testing.T) {
	src := peerrobots.CodexTreeFS()
	want := map[string][]byte{}
	if err := fs.WalkDir(src, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		want[path], err = fs.ReadFile(src, path)
		return err
	}); err != nil || len(want) == 0 {
		t.Fatalf("checked-in files: %d, %v", len(want), err)
	}
	write := func(dir string) {
		if err := copyTreeFrom(src, dir); err != nil {
			t.Fatal(err)
		}
	}
	proctest.Run(t, 3, write, func(p *proctest.Process) {
		for i := range 60 {
			if p.Index != 0 && i < 12 {
				write(p.Dir)
			}
			for rel, data := range want {
				got, err := fsutil.ReadFile(filepath.Join(p.Dir, filepath.FromSlash(rel)))
				if err != nil || !bytes.Equal(data, got) {
					t.Fatalf("round %d, %s: %d bytes, want %d: %v", i, rel, len(got), len(data), err)
				}
			}
		}
	}, nil)
}

func TestConcurrentBridgeStamp(t *testing.T) {
	src := peerrobots.CodexTreeFS()
	digest, err := checkedInTreeDigest(src, "codex")
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{".mcp.json", bridge.CapabilityDocumentPath} {
		t.Run(filepath.Base(rel), func(t *testing.T) {
			plugin := func(dir string) string { return filepath.Join(dir, "marketplace", "peer") }
			path := func(dir string) string { return filepath.Join(plugin(dir), filepath.FromSlash(rel)) }
			write := func(dir string) {
				if rel == ".mcp.json" {
					if err := rewritePeerMCP(path(dir), filepath.Join(dir, "peer")); err != nil {
						t.Fatal(err)
					}
				} else if err := stampPayloadDigest(plugin(dir), digest); err != nil {
					t.Fatal(err)
				}
			}
			proctest.Run(t, 3, func(dir string) {
				if err := copyTreeFrom(src, dir); err != nil {
					t.Fatal(err)
				}
				write(dir)
			}, func(p *proctest.Process) {
				file := path(p.Dir)
				want, err := fsutil.ReadFile(file)
				if err != nil || len(want) == 0 {
					t.Fatalf("stamped baseline: %v", err)
				}
				p.Barrier()
				for i := range 32 {
					if p.Index != 0 {
						write(p.Dir)
					}
					for range 12 {
						got, err := fsutil.ReadFile(file)
						if err != nil || !bytes.Equal(got, want) {
							t.Fatalf("round %d: %d bytes, want %d: %v", i, len(got), len(want), err)
						}
					}
				}
			}, nil)
		})
	}
}

func bridgeFixture(dir string) (Env, ApplyOptions) {
	return Env{
			Getenv:  func(string) string { return "" },
			HomeDir: func() (string, error) { return dir, nil },
			Now:     func() time.Time { return time.Unix(123456, 0) },
		}, ApplyOptions{
			codexSource: &TreeSource{FS: peerrobots.CodexTreeFS()},
			peerCommand: filepath.Join(dir, "fixture-command"),
		}
}

func TestConcurrentBridgeRollback(t *testing.T) {
	proctest.Run(t, 2, nil, func(p *proctest.Process) {
		env, opts := bridgeFixture(p.Dir)
		target, err := bridgeInstallDir(env, "codex")
		rel, relErr := filepath.Rel(p.Dir, target)
		if err != nil || relErr != nil || !filepath.IsLocal(rel) {
			t.Fatalf("fixture directory %s: %v", target, err)
		}
		want, err := bridgeTreeSum(env, "codex", opts, Detection{})
		if err != nil || want == "" {
			t.Fatalf("fixture checksum: %v", err)
		}
		if p.Index == 0 {
			opts.peerCommand = filepath.Join(p.Dir, "rolled-back")
		}
		for i := range 4 {
			p.Barrier()
			j := &journal{}
			entry := applyPluginTree(env, Step{Host: "codex"}, Entry{}, j, opts, Detection{})
			var restore error
			if p.Index == 0 {
				restore = j.rollback()
			}
			j.cleanup()
			if restore != nil || entry.Outcome != OutcomeApplied && entry.Outcome != OutcomeUnchanged {
				t.Fatalf("round %d: %s %s, rollback %v", i, entry.Outcome, entry.Message, restore)
			}
			p.Barrier()
			if got := hashTarget(target); got.SHA256 != want {
				t.Fatalf("round %d: lost successful bridge, got %+v, want %s", i, got, want)
			}
		}
	}, nil)
}

func TestConcurrentBridgeRemoval(t *testing.T) {
	proctest.Run(t, 2, func(dir string) {
		env, opts := bridgeFixture(dir)
		out, err := bridgeInstallDir(env, "codex")
		if err != nil {
			t.Fatal(err)
		}
		if err := writeCheckedInBridge(*opts.codexSource, "codex", out, opts); err != nil {
			t.Fatal(err)
		}
	}, func(p *proctest.Process) {
		env, opts := bridgeFixture(p.Dir)
		env.LookPath = func(string) (string, error) { return "", os.ErrNotExist }
		out, err := bridgeInstallDir(env, "codex")
		if err != nil {
			t.Fatal(err)
		}
		before := hashTarget(out)
		prior := Receipt{Verb: "apply", Entries: []Entry{{Host: "codex", Outcome: OutcomeApplied, Targets: []Target{before}}}}
		j := &journal{}
		defer j.cleanup()
		p.Barrier()
		if p.Index == 0 {
			opts.peerCommand = filepath.Join(p.Dir, "transient")
			opts.Prior = &prior
			entry := applyPluginTree(env, Step{Host: "codex"}, Entry{}, j, opts, Detection{})
			if entry.Outcome != OutcomeApplied {
				t.Fatal(entry)
			}
		}
		p.Barrier()
		if p.Index == 0 {
			if err := j.rollback(); err != nil {
				t.Fatal(err)
			}
		} else if e := uninstallBridge(env, prior, "codex", UninstallOptions{Apply: true}); e.Outcome != OutcomeApplied {
			t.Fatalf("removal saw an uncommitted replacement: %v", e)
		}
	}, func(dir string) {
		env, _ := bridgeFixture(dir)
		out, err := bridgeInstallDir(env, "codex")
		if err != nil || !hashTarget(out).Missing {
			t.Fatalf("rolled back over a completed removal at %s: %v", out, err)
		}
	})
}

func TestConcurrentReplacedCopies(t *testing.T) {
	target := func(dir string) string { return filepath.Join(dir, BridgePluginName) }
	proctest.Run(t, 3, func(dir string) {
		writeMine(t, target(dir))
		markAsBridge(t, target(dir))
	}, func(p *proctest.Process) {
		env, _ := bridgeFixture(p.Dir)
		src := target(p.Dir)
		want := hashTarget(src)
		j := &journal{}
		defer j.cleanup()
		if err := j.backup(src); err != nil {
			t.Fatal(err)
		}
		saved, err := keepReplaced(env, "codex", src)
		if err != nil {
			t.Fatal(err)
		}
		p.Barrier()
		for _, path := range []string{j.entries[0].saved, saved} {
			assertKept(t, filepath.Join(path, "mine.txt"))
			if got := hashTarget(path); want.SHA256 == "" || got.SHA256 != want.SHA256 {
				t.Fatalf("%s: %v, want %v", path, got, want)
			}
		}
		p.Barrier()
	}, func(dir string) {
		copies, err := filepath.Glob(filepath.Join(dir, ReplacedRelPath, "codex-*", BridgePluginName))
		if err != nil || len(copies) != 3 {
			t.Fatalf("retained %d copies: %v", len(copies), err)
		}
		for _, copy := range copies {
			assertKept(t, filepath.Join(copy, "mine.txt"))
		}
		journals, err := filepath.Glob(filepath.Join(filepath.Dir(dir), "peer-setup-rollback-*"))
		if err != nil || len(journals) != 0 {
			t.Fatalf("rollback directories: %v, %v", journals, err)
		}
	})
}

func TestConcurrentNestedBridge(t *testing.T) {
	root := func(dir string) string {
		env, _ := bridgeFixture(dir)
		target, err := bridgeInstallDir(env, "claude")
		if err != nil {
			t.Fatal(err)
		}
		return target
	}
	proctest.Run(t, 2, nil, func(p *proctest.Process) {
		env, opts := bridgeFixture(p.Dir)
		target := root(p.Dir)
		wrote := filepath.Join(p.Dir, "completed")
		if p.Index == 0 {
			j := &journal{}
			defer j.cleanup()
			opts.payloadSource = &TreeSource{FS: peerrobots.PayloadFS()}
			if e := applyPluginEmit(env, Step{Host: "claude"}, Entry{}, j, opts, Detection{}); e.Outcome != OutcomeApplied {
				t.Fatal(e)
			}
			p.Barrier()
			for deadline := time.Now().Add(250 * time.Millisecond); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
				if _, err := os.Stat(wrote); err == nil {
					break
				}
			}
			if err := j.rollback(); err != nil {
				t.Fatal(err)
			}
			return
		}
		out := filepath.Join(target, filepath.FromSlash(pluginpkg.Installers["claude"].PluginDirRel))
		p.Barrier()
		unlock, err := LockBridgeOutput(out)
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		if _, err := pluginpkg.EmitFS(peerrobots.PayloadFS(), "claude", out); err != nil {
			t.Fatal(err)
		}
		if err := pluginpkg.WriteClaudeMarketplaceFor(target, out, "kept", "owner"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(wrote, 0o700); err != nil {
			t.Fatal(err)
		}
	}, func(dir string) {
		target := root(dir)
		market, err := os.ReadFile(filepath.Join(target, ".claude-plugin", "marketplace.json"))
		if err != nil || !bytes.Contains(market, []byte(`"kept"`)) {
			t.Fatalf("lost the successful nested emission: %v", err)
		}
		if _, err := os.Stat(filepath.Join(target, "plugins", "peer", ".claude-plugin", "plugin.json")); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(target, "plugins", "peer.peer-emit.lock")); !os.IsNotExist(err) {
			t.Fatal("lock inside the checked tree")
		}
	})
}
