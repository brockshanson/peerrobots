package pluginpkg

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentPluginEmission(t *testing.T) {
	for _, host := range []string{"agy", "claude"} {
		t.Run(host, func(t *testing.T) {
			payload := repoPayloadDir(t)
			emit := func(dir string) {
				if _, err := Emit(payload, host, dir); err != nil {
					t.Fatal(err)
				}
			}
			proctest.Run(t, 3, emit, func(p *proctest.Process) {
				want := map[string][]byte{}
				err := filepath.WalkDir(p.Dir, func(path string, entry os.DirEntry, err error) error {
					if err != nil || entry.IsDir() {
						return err
					}
					want[path], err = os.ReadFile(path)
					return err
				})
				if err != nil || len(want) == 0 {
					t.Fatalf("baseline: %d files, %v", len(want), err)
				}
				p.Barrier()
				for i := range 40 {
					if p.Index > 0 && i < 8 {
						emit(p.Dir)
					}
					for path, data := range want {
						if got, err := fsutil.ReadFile(path); err != nil || !bytes.Equal(data, got) {
							t.Fatalf("%s: %d bytes, want %d: %v", filepath.Base(path), len(got), len(data), err)
						}
					}
				}
			}, nil)
		})
	}
}

func TestConcurrentMarketplace(t *testing.T) {
	plugin := func(dir string) string { return filepath.Join(dir, "plugins", "peer") }
	emit := func(dir string) {
		if err := WriteClaudeMarketplaceFor(dir, plugin(dir), "fixture", "owner"); err != nil {
			t.Fatal(err)
		}
	}
	proctest.Run(t, 3, func(dir string) {
		if _, err := Emit(repoPayloadDir(t), "claude", plugin(dir)); err != nil {
			t.Fatal(err)
		}
		emit(dir)
	}, func(p *proctest.Process) {
		path := filepath.Join(p.Dir, ".claude-plugin", "marketplace.json")
		want, err := os.ReadFile(path)
		if err != nil || len(want) == 0 {
			t.Fatalf("marketplace baseline: %v", err)
		}
		p.Barrier()
		for i := range 20 {
			if p.Index != 0 {
				emit(p.Dir)
			}
			for range 20 {
				if got, err := fsutil.ReadFile(path); err != nil || !bytes.Equal(got, want) {
					t.Fatalf("round %d: %d bytes, want %d: %v", i, len(got), len(want), err)
				}
			}
		}
	}, nil)
}
