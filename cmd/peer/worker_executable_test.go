package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestRelativePeerDetachedAskLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("detached worker signal assertion has separate Windows coverage")
	}
	root := t.TempDir()
	bin := filepath.Join(root, "peer")
	build := exec.Command("go", "build", "-tags", "standins", "-o", bin, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fixture CLI: %v %s", err, output)
	}
	seats := filepath.Join(root, "seats")
	if err := os.MkdirAll(seats, 0700); err != nil {
		t.Fatal(err)
	}
	buildNativeSeat(t, filepath.Join(seats, "codex"), nativeSeatConfig{
		ArtifactText: "relative invocation answer\n",
		ResponseText: "relative invocation answer",
	})
	state := filepath.Join(root, "state")
	tmp := filepath.Join(root, "tmp")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	useVendorSandbox(t, filepath.Join(root, "config"))
	env := []string{
		"PEERROBOTS_DIR=" + state,
		"XDG_CONFIG_HOME=" + filepath.Join(root, "config"),
		"HOME=" + filepath.Join(root, "home"),
		"CODEX_HOME=" + filepath.Join(root, "codex-home"),
		"TMPDIR=" + tmp,
		"PATH=" + seats + string(os.PathListSeparator) + "/usr/bin" + string(os.PathListSeparator) + "/bin",
	}
	run := func(args ...string) []byte {
		t.Helper()
		cmd := exec.Command("./peer", args...)
		cmd.Dir = root
		cmd.Env = env
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		output, err := cmd.Output()
		if err != nil {
			t.Fatalf("relative peer %v failed: %v stdout=%s stderr=%s", args, err, output, stderr.String())
		}
		return output
	}
	output := run("ask", "codex", "--detach", "--json", "offline relative launch")
	var minted struct {
		EngagementID string `json:"engagement_id"`
	}
	if err := json.Unmarshal(output, &minted); err != nil || minted.EngagementID == "" {
		t.Fatalf("missing durable engagement id: %s %v", output, err)
	}
	run("wait", minted.EngagementID, "--timeout", "10s", "--json")
	if got := string(run("result", minted.EngagementID, "--raw")); got != "relative invocation answer\n" {
		t.Fatalf("detached result unavailable after parent exit: %q", got)
	}
	row, err := registry.LoadForReading(filepath.Join(state, "registry"), minted.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if row.State != registry.StateIdle || row.Workdir == nil || !strings.HasPrefix(*row.Workdir, filepath.Join(state, "scratch")) {
		t.Fatalf("worker lost state or directory custody: %+v", row)
	}
}

func TestHireWorkerExecutableIsAbsolute(t *testing.T) {
	clearStateAliases(t)
	root := t.TempDir()
	t.Setenv("PEERROBOTS_DIR", root)
	dir := t.TempDir()
	reg := filepath.Join(root, "registry")
	row := statusTestRow("eng_absolute_hire_worker", registry.StateMinting)
	row.Workdir = &dir
	if err := registry.Create(reg, row); err != nil {
		t.Fatal(err)
	}
	oldArgs := os.Args
	os.Args = append([]string{"./peer"}, oldArgs[1:]...)
	t.Cleanup(func() { os.Args = oldArgs })
	old := startHireWorkerProcess
	t.Cleanup(func() { startHireWorkerProcess = old })
	expected, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	called := false
	startHireWorkerProcess = func(cmd *exec.Cmd) error {
		called = true
		if !filepath.IsAbs(cmd.Path) || cmd.Path != expected || cmd.Args[0] != expected {
			t.Fatalf("hire worker executable depends on argv[0]: path=%q argv=%v want=%q", cmd.Path, cmd.Args, expected)
		}
		if cmd.Dir != dir {
			t.Fatalf("hire worker directory changed: %q", cmd.Dir)
		}
		return nil
	}
	if err := spawnDetachedHireWorker(engage.HireOptions{RepoRoot: dir, RegistryRoot: reg, BlobRoot: filepath.Join(root, "blobs"), EnvelopeRoot: filepath.Join(root, "envelopes")}, row.EngagementID); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("hire worker did not reach spawn seam")
	}
}

func TestDetachedHireWorkerLedgerEnvironmentComesFromStoredRow(t *testing.T) {
	clearStateAliases(t)
	root := t.TempDir()
	t.Setenv("PEERROBOTS_DIR", root)
	t.Setenv("PEER_HIRE_NO_BEAD", "")
	registryRoot := filepath.Join(root, "registry")
	workdir := t.TempDir()
	for _, tc := range []struct {
		id     string
		ledger registry.LedgerMode
		want   bool
	}{
		{id: "eng_worker_local_ledger", ledger: registry.LedgerSkippedDevBuild, want: true},
		{id: "eng_worker_shared_ledger", ledger: registry.LedgerSharedBeads, want: false},
	} {
		t.Run(tc.id, func(t *testing.T) {
			row := statusTestRow(tc.id, registry.StateMinting)
			row.Workdir = &workdir
			row.Ledger = tc.ledger
			if err := registry.Create(registryRoot, row); err != nil {
				t.Fatal(err)
			}
			old := startHireWorkerProcess
			t.Cleanup(func() { startHireWorkerProcess = old })
			startHireWorkerProcess = func(cmd *exec.Cmd) error {
				hasNoBead := false
				for _, entry := range cmd.Env {
					if entry == "PEER_HIRE_NO_BEAD=1" {
						hasNoBead = true
					}
				}
				if hasNoBead != tc.want {
					t.Fatalf("worker PEER_HIRE_NO_BEAD=%t, want %t for %s", hasNoBead, tc.want, tc.ledger)
				}
				return nil
			}
			if err := spawnDetachedHireWorker(engage.HireOptions{RegistryRoot: registryRoot, BlobRoot: filepath.Join(root, "blobs"), EnvelopeRoot: filepath.Join(root, "envelopes")}, row.EngagementID); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWorkerExecutableFailurePrecedesSideEffects(t *testing.T) {
	old := resolveDetachedWorkerExecutable
	t.Cleanup(func() { resolveDetachedWorkerExecutable = old })
	resolveDetachedWorkerExecutable = func() (string, error) { return "", errors.New("executable lookup denied") }
	for _, verb := range []string{"ask", "hire"} {
		t.Run(verb, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "must-not-exist")
			var err error
			if verb == "ask" {
				err = spawnDetachedAskWorker(engage.AskOptions{EnvelopeRoot: root}, "eng_lookup_failed")
			} else {
				err = spawnDetachedHireWorker(engage.HireOptions{EnvelopeRoot: root}, "eng_lookup_failed")
			}
			if err == nil || !strings.Contains(err.Error(), "executable lookup denied") {
				t.Fatalf("worker failed for wrong reason: %v", err)
			}
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Fatalf("worker made side effects before executable resolution: %v", err)
			}
		})
	}
}

func TestABackgroundJobDoesNotStartWhenBubblewrapIsInARelativeFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bubblewrap is a Linux program")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bwrap"), nil, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Dir(dir))
	t.Setenv("PATH", filepath.Base(dir))
	for name, err := range map[string]error{
		"ask":  spawnDetachedAskWorker(engage.AskOptions{}, "eng_x"),
		"hire": spawnDetachedHireWorker(engage.HireOptions{}, "eng_x"),
	} {
		if err == nil || !strings.Contains(err.Error(), "relative folder") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
