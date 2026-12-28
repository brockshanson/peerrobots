package resultread

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenResponseBlobAcrossSymlinkedRoot(t *testing.T) {
	real := t.TempDir()
	if err := os.MkdirAll(filepath.Join(real, "blobs", "sha256"), 0o700); err != nil {
		t.Fatal(err)
	}
	blob := filepath.Join(real, "blobs", "sha256", "x.raw")
	if err := os.WriteFile(blob, []byte("exact"), 0o600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	requireResultreadSymlink(t, real, alias)
	cases := map[string][2]string{
		"aliased root, physical path": {filepath.Join(alias, "blobs"), blob},
		"physical root, aliased path": {filepath.Join(real, "blobs"), filepath.Join(alias, "blobs", "sha256", "x.raw")},
	}
	for name, c := range cases {
		f, err := openResponseBlob(c[0], c[1])
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		b, _ := io.ReadAll(f)
		f.Close()
		if string(b) != "exact" {
			t.Fatalf("%s: read %q", name, b)
		}
	}
	outside := filepath.Join(t.TempDir(), "outside.raw")
	if err := os.WriteFile(outside, []byte("no"), 0o600); err != nil {
		t.Fatal(err)
	}
	if f, err := openResponseBlob(filepath.Join(alias, "blobs"), outside); err == nil {
		f.Close()
		t.Fatal("a blob outside the root was opened")
	}
}
