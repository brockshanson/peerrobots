package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
)

func TestAskAttachOutsideWorkspaceNamesRootInHumanAndJSONOutput(t *testing.T) {
	repo := t.TempDir()
	if output, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, output)
	}
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	launcher := &askJSONTestLauncher{}
	old := resolveAskLauncher
	t.Cleanup(func() { resolveAskLauncher = old })
	resolveAskLauncher = func(_ string, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return launcher, model, effort, nil
	}
	resolvedRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("attachment 1 (%s) is outside %s: run peer from a folder that contains the file, or copy it in.", outside, resolvedRepo)

	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if code := runAsk([]string{"codex", "review", "--attach", outside}, stdout, stderr); code != exitUsage {
		t.Fatalf("human exit=%d stderr=%s", code, readFile(t, stderr.Name()))
	}
	if got := readFile(t, stderr.Name()); got != "peer ask: attachment refused: "+want+"\n" {
		t.Fatalf("human refusal = %q\nwant %q", got, "peer ask: attachment refused: "+want+"\n")
	}

	jsonOut, jsonErr := withFakeStdio(t, t.TempDir(), "")
	if code := runAsk([]string{"codex", "review", "--attach", outside, "--json"}, jsonOut, jsonErr); code != exitUsage {
		t.Fatalf("JSON exit=%d stderr=%s", code, readFile(t, jsonErr.Name()))
	}
	var output askCLIError
	if err := json.Unmarshal([]byte(readFile(t, jsonOut.Name())), &output); err != nil {
		t.Fatal(err)
	}
	if output.Error.Code != "attachment_refused" || output.Error.Message != want {
		t.Fatalf("JSON refusal = %s", readFile(t, jsonOut.Name()))
	}
	if launcher.calls != 0 {
		t.Fatalf("outside attachment invoked provider %d times", launcher.calls)
	}
}
