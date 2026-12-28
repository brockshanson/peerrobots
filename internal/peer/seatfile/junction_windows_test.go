package seatfile

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestNothingIsReadOrMadeThroughAJunctionOrAHardLink(t *testing.T) {
	top := t.TempDir()
	job := filepath.Join(top, "job")
	for rel, text := range map[string]string{`job\real\f`: "mine", `outside\f`: "decoy", `outside\h`: "decoy"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(top, rel)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(top, rel), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mklink := func(kind, at, to string) {
		if out, err := exec.Command("cmd", "/c", "mklink", kind, at, to).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v\n%s", err, out)
		}
	}
	outside := filepath.Join(top, "outside")
	mklink("/J", filepath.Join(job, "out"), outside)
	mklink("/J", filepath.Join(job, "in"), filepath.Join(job, "real"))
	mklink("/H", filepath.Join(job, "hard"), filepath.Join(outside, "h"))
	if got, err := Read(job, filepath.Join("real", "f")); err != nil || string(got) != "mine" {
		t.Fatalf("a plain file: %q, %v", got, err)
	}
	for _, rel := range []string{`out\f`, `in\f`, "hard"} {
		if got, err := Read(job, rel); err == nil {
			t.Errorf("read %q through %s", got, rel)
		}
	}
	for _, rel := range []string{`out\new`, `in\new`, "out"} {
		if err := MkdirAll(job, rel, 0o700); err == nil {
			t.Errorf("made %s", rel)
		}
	}
	if err := WriteNew(job, `out\new.txt`, nil, 0o600); err == nil {
		t.Error("wrote through a junction")
	}
	for _, p := range []string{filepath.Join(outside, "new"), filepath.Join(outside, "new.txt"), filepath.Join(job, "real", "new")} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s was made", p)
		}
	}
}
