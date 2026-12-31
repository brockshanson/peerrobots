package agyfreeze

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentStaging(t *testing.T) {
	const prefix = "peer-fixture-"
	const count = 3
	stages := func(dir string) []string {
		paths, err := filepath.Glob(filepath.Join(filepath.Dir(dir), prefix+"*"))
		if err != nil {
			t.Fatal(err)
		}
		return paths
	}
	proctest.Run(t, count, func(dir string) {
		if err := os.WriteFile(filepath.Join(dir, "fixture"), []byte("sample"), 0600); err != nil {
			t.Fatal(err)
		}
	}, func(p *proctest.Process) {
		temp, err := os.Stat(os.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		scratch, err := os.Stat(filepath.Dir(p.Dir))
		if err != nil || !os.SameFile(temp, scratch) {
			t.Fatalf("unexpected temporary directory %q", os.TempDir())
		}
		pin, err := StageAndFreeze(filepath.Join(p.Dir, "fixture"), prefix, "")
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := Teardown(pin); err != nil {
				t.Error(err)
			}
		}()
		SweepStale(os.TempDir(), prefix, func(int) bool { return true })
		tree, err := StageTreeAndFreeze(p.Dir, prefix)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := TeardownTree(tree); err != nil {
				t.Error(err)
			}
		}()
		bundle, err := StageAppBundleAndFreeze(p.Dir, prefix)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := TeardownTree(bundle); err != nil {
				t.Error(err)
			}
		}()
		p.Barrier()
		SweepStale(os.TempDir(), prefix, func(int) bool { return true })
		owners := map[int]int{}
		for _, dir := range stages(p.Dir) {
			blob, err := os.ReadFile(filepath.Join(dir, OwnerFile))
			if err != nil {
				t.Fatal(err)
			}
			id, err := strconv.Atoi(string(blob))
			if err != nil || id <= 0 {
				t.Fatalf("invalid owner %q", blob)
			}
			owners[id]++
			b, err := os.ReadFile(filepath.Join(dir, "fixture"))
			if os.IsNotExist(err) {
				b, err = os.ReadFile(filepath.Join(dir, filepath.Base(p.Dir), "fixture"))
			}
			if err != nil || string(b) != "sample" {
				t.Fatalf("%q: %v", b, err)
			}
		}
		if len(owners) != count || owners[os.Getpid()] != 3 {
			t.Fatalf("staged owners: %v", owners)
		}
		for _, n := range owners {
			if n != 3 {
				t.Fatalf("copies per owner: %v", owners)
			}
		}
		if ok, _, err := pin.Verify(); err != nil || !ok {
			t.Fatalf("verify file: %t %v", ok, err)
		}
		for _, v := range []TreePin{tree, bundle} {
			if err := v.Verify(); err != nil {
				t.Fatal(err)
			}
		}
		p.Barrier()
	}, func(dir string) {
		if left := stages(dir); len(left) > 0 {
			t.Fatalf("stale copies: %v", left)
		}
	})
}
