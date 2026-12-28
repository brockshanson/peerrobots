package fakecli

import (
	"os"
	"os/exec"
	"runtime"
	"testing"
)

func TestBuildingTheFixtureLeavesNoFolderBehind(t *testing.T) {
	temp := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, temp)
	}
	built, err := buildFixture()
	if err != nil || len(built) == 0 {
		t.Fatalf("built %d bytes, %v", len(built), err)
	}
	if left, err := os.ReadDir(temp); err != nil || len(left) != 0 {
		t.Fatalf("left %v, %v", left, err)
	}
}

func TestInstallPublishesANewImageInsteadOfRewritingTheOldOne(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows refuses to replace a running image at all; this is the Unix rename contract")
	}
	dir := t.TempDir()
	path := Install(t, dir, "seat", Config{Sleep: true})
	running := exec.Command(path)
	if err := running.Start(); err != nil {
		t.Fatalf("start the first fixture: %v", err)
	}
	t.Cleanup(func() {
		_ = running.Process.Kill()
		_ = running.Wait()
	})

	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	Install(t, dir, "seat", Config{Stdout: "second\n"})
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(before, after) {
		t.Fatal("Install reused the same file: it rewrote the image in place")
	}

	out, err := exec.Command(path).Output()
	if err != nil || string(out) != "second\n" {
		t.Fatalf("the reinstalled fixture = %q, %v", out, err)
	}
	if running.ProcessState != nil {
		t.Fatalf("the process running from the old image did not survive: %v", running.ProcessState)
	}
}
