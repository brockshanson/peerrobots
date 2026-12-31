package gemini

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentGeminiHomes(t *testing.T) {
	const count = 3
	files := func(dir string) []string {
		list, err := filepath.Glob(filepath.Join(filepath.Dir(dir), "peerrobots-agy-log-*.log"))
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	proctest.Run(t, count, func(dir string) {
		if err := os.WriteFile(filepath.Join(dir, "input"), []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}, func(p *proctest.Process) {
		oldLists, oldRoots := certLists, movedRoots
		certLists = []string{filepath.Join(p.Dir, "input")}
		movedRoots = []string{p.Dir}
		defer func() { certLists, movedRoots = oldLists, oldRoots }()
		home := func(i int) *scopedHome {
			dir := filepath.Join(p.Dir, fmt.Sprint(i))
			return &scopedHome{Root: dir, Mode: fenceWorkspaceWrite, addDir: dir}
		}
		s := home(p.Index)
		if err := os.MkdirAll(filepath.Dir(filepath.Join(s.Root, settingsRelPath)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := s.writeSettings(); err != nil {
			t.Fatal(err)
		}
		if err := s.keepMachineCerts(); err != nil {
			t.Fatal(err)
		}
		if err := writeUnusedCert(filepath.Join(s.Root, "site-proxy.pem")); err != nil {
			t.Fatal(err)
		}
		open := opened{git: p.Dir, admin: s.Root}
		if err := moveJobPlaces(&outerfence.LinuxView{}, s, s.Root, open); err != nil {
			t.Fatal(err)
		}
		d := &Driver{cfg: Config{CreateTemp: os.CreateTemp}}
		path, cleanup, err := d.newLogFile()
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()
		if err := os.WriteFile(path, []byte(s.Root), 0o600); err != nil {
			t.Fatal(err)
		}
		p.Barrier()
		logs := map[string]bool{}
		for _, file := range files(p.Dir) {
			b, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			logs[string(b)] = true
		}
		for i := range count {
			h := home(i)
			if !logs[h.Root] {
				t.Fatalf("missing log for home %d", i)
			}
			read := func(name string) []byte {
				b, err := os.ReadFile(filepath.Join(h.Root, name))
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			expected, err := json.MarshalIndent(h.settings(h.addDir), "", "  ")
			if err != nil || !bytes.Equal(read(settingsRelPath), expected) {
				t.Fatalf("settings for home %d: %v", i, err)
			}
			if string(read("machine-certs.pem")) != "fixture" || !bytes.Contains(read("shell-start/.zshenv"), []byte(filepath.Join(h.Root, "machine-certs.pem"))) {
				t.Fatalf("cert paths for home %d", i)
			}
			if block, _ := pem.Decode(read("site-proxy.pem")); block == nil || block.Type != "CERTIFICATE" {
				t.Fatalf("certificate for home %d", i)
			}
			if string(read("moved-git")) != "gitdir: "+filepath.Join(p.Dir, "git", fmt.Sprint(i))+"\n" {
				t.Fatalf("git pointer for home %d", i)
			}
		}
		p.Barrier()
	}, func(dir string) {
		if left := files(dir); len(left) != 0 {
			t.Fatalf("logs left: %v", left)
		}
	})
}
