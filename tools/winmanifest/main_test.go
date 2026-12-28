package main

import (
	"bytes"
	"debug/pe"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestPeerSetupCarriesTheManifest(t *testing.T) {
	const pkg = "../../cmd/peer-setup"
	for arch, target := range targets {
		t.Run(arch, func(t *testing.T) {
			got, err := os.ReadFile(filepath.Join(pkg, fileName(arch)))
			if err != nil || !bytes.Equal(got, object(target)) {
				t.Fatalf("out of date, run: go run ./tools/winmanifest cmd/peer-setup (%v)", err)
			}
			exe := filepath.Join(t.TempDir(), "peer-setup.exe")
			build := exec.Command("go", "build", "-o", exe, pkg)
			build.Env = append(os.Environ(), "GOOS=windows", "GOARCH="+arch, "CGO_ENABLED=0")
			if out, err := build.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			f, err := pe.Open(exe)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			section := f.Section(".rsrc")
			if section == nil {
				t.Fatal("no resources in the program")
			}
			if data, err := section.Data(); err != nil || !bytes.Contains(data, []byte(manifest)) {
				t.Fatalf("no manifest in the program: %v", err)
			}
		})
	}
}
