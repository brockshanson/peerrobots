package main

import (
	"bytes"
	"errors"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func requirePeerSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skipf("creating a symlink requires Windows Developer Mode or SeCreateSymbolicLinkPrivilege: %v", err)
		}
		t.Fatal(err)
	}
}

func clearStateAliases(t *testing.T) {
	t.Helper()
	for _, key := range []string{"PEERROBOTS_DIR", "PEER_REGISTRY_ROOT", "PEER_BLOB_ROOT", "PEER_ENVELOPE_ROOT", "PEER_SCRATCH_ROOT", "PEERROBOTS_LOG_DIR"} {
		t.Setenv(key, "")
	}
}

func TestUnifiedState_SubdirectoryAskReaders(t *testing.T) {
	sub := newTempGitRepoSubdir(t)
	chdirT(t, sub)
	clearStateAliases(t)
	repo := filepath.Dir(filepath.Dir(sub))
	repo, _ = filepath.EvalSymlinks(repo)
	old := resolveAskLauncher
	resolveAskLauncher = resolveDetachTestLauncher
	t.Cleanup(func() { resolveAskLauncher = old })
	release := filepath.Join(t.TempDir(), "release")
	os.WriteFile(release, []byte("ok"), 0600)
	t.Setenv("PEER_TEST_DETACH_RELEASE", release)
	t.Setenv("PEER_TEST_DETACH_SENTINEL", filepath.Join(t.TempDir(), "called"))
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := runAsk([]string{"codex", "offline root contract"}, out, errout); code != exitOK {
		t.Fatalf("fake ask failed: %d %s", code, readFile(t, errout.Name()))
	}
	rows, err := os.ReadDir(filepath.Join(repo, ".peerrobots", "registry"))
	var engagementRows []os.DirEntry
	for _, r := range rows {
		if strings.HasPrefix(r.Name(), "eng_") && strings.HasSuffix(r.Name(), ".json") && !strings.HasSuffix(r.Name(), ".lease.json") {
			engagementRows = append(engagementRows, r)
		}
	}
	rows = engagementRows
	if err != nil || len(rows) != 1 {
		t.Fatalf("shared registry absent: %v %v", rows, err)
	}
	status := exec.Command("git", "-C", repo, "status", "--porcelain")
	if output, err := status.CombinedOutput(); err != nil || len(output) != 0 {
		t.Fatalf("fresh repo has unignored state after fake ask: status %q err=%v", output, err)
	}
	checkIgnore := exec.Command("git", "-C", repo, "check-ignore", "-v", ".peerrobots/registry")
	if output, err := checkIgnore.CombinedOutput(); err != nil || !strings.Contains(string(output), ".peerrobots/.gitignore:1:") {
		t.Fatalf("state root ignore rule absent: %q err=%v", output, err)
	}
	id := strings.TrimSuffix(rows[0].Name(), ".json")
	for _, dir := range []string{sub, repo} {
		if err := os.Chdir(dir); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"status", "--all"}, {"result", "--latest"}, {"ledger", "seats"}} {
			out, errout := withFakeStdio(t, t.TempDir(), "")
			code := run(args, out, errout)
			body := readFile(t, out.Name())
			if code != exitOK {
				t.Fatalf("reader failed cwd=%s %v: %d %s", dir, args, code, readFile(t, errout.Name()))
			}
			switch args[0] {
			case "status":
				if !strings.Contains(body, id[len(id)-6:]) {
					t.Fatalf("status root consistency: %s", body)
				}
			case "result":
				if body != "detached response\n" {
					t.Fatalf("result root consistency: %q", body)
				}
			case "ledger":
				if !strings.Contains(body, "codex") {
					t.Fatalf("ledger root consistency: %s", body)
				}
			}
		}
	}
	for _, p := range []string{filepath.Join(repo, ".agents"), filepath.Join(sub, ".peerrobots")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("unexpected split state at %s: %v", p, err)
		}
	}
	out, _ = withFakeStdio(t, t.TempDir(), "")
	run([]string{"help", "envelopes"}, out, errout)
	help := readFile(t, out.Name())
	if !strings.Contains(help, "PEERROBOTS_DIR") || !strings.Contains(help, ".peerrobots in the Git root") {
		t.Fatalf("envelopes missing root contract: %s", help)
	}
}

func TestUnifiedState_OverrideAndLegacyWarnings(t *testing.T) {
	clearStateAliases(t)
	root := t.TempDir()
	t.Setenv("PEERROBOTS_DIR", root)
	t.Setenv("PEER_ENVELOPE_ROOT", filepath.Join(t.TempDir(), "old"))
	if got := envelopeRootFromEnv(os.Getenv); got != filepath.Join(root, "envelopes") {
		t.Fatalf("unified override lost: %q", got)
	}
	out, errout := withFakeStdio(t, t.TempDir(), "")
	runLedger([]string{"seats", "--dir", root}, out, errout)
	if !strings.Contains(readFile(t, errout.Name()), "--dir is deprecated") {
		t.Fatal("ledger alias warning absent")
	}
}

func TestUnifiedState_HireWorkerDirectoryAndCustody(t *testing.T) {
	clearStateAliases(t)
	root := t.TempDir()
	t.Setenv("PEERROBOTS_DIR", root)
	dir := t.TempDir()
	jobFolder := t.TempDir()
	reg := filepath.Join(root, "registry")
	row := statusTestRow("eng_f1_worker", registry.StateMinting)
	row.Workdir = &jobFolder
	if err := registry.Create(reg, row); err != nil {
		t.Fatal(err)
	}
	old := startHireWorkerProcess
	t.Cleanup(func() { startHireWorkerProcess = old })
	called := false
	startHireWorkerProcess = func(cmd *exec.Cmd) error {
		called = true
		if cmd.Dir != dir {
			t.Fatalf("the worker starts in %q, want the repository %q: from the job's folder, peer cannot find the job's Git folder", cmd.Dir, dir)
		}
		env := map[string]string{}
		for _, v := range cmd.Env {
			k, v, _ := strings.Cut(v, "=")
			env[k] = v
		}
		if env["PEERROBOTS_DIR"] != root {
			t.Fatalf("worker unified root lost: %q", env["PEERROBOTS_DIR"])
		}
		for key, sub := range map[string]string{"PEER_REGISTRY_ROOT": "registry", "PEER_BLOB_ROOT": "blobs", "PEER_ENVELOPE_ROOT": "envelopes", "PEERROBOTS_LOG_DIR": "events"} {
			if env[key] != filepath.Join(root, sub) {
				t.Fatalf("worker state custody lost %s=%q", key, env[key])
			}
		}
		t.Logf("worker cwd=%s registry=%s envelopes=%s events=%s", cmd.Dir, env["PEER_REGISTRY_ROOT"], env["PEER_ENVELOPE_ROOT"], env["PEERROBOTS_LOG_DIR"])
		return nil
	}
	opts := engage.HireOptions{RepoRoot: dir, RegistryRoot: reg, BlobRoot: filepath.Join(root, "blobs"), EnvelopeRoot: filepath.Join(root, "envelopes")}
	if err := spawnDetachedHireWorker(opts, row.EngagementID); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("worker launcher skipped")
	}
}

func TestUnifiedState_ShellAdapter(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("state-root shell adapter is a POSIX /bin/bash integration")
	}
	clearStateAliases(t)
	source, err := filepath.Abs("../../lib/state-root.sh")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(source); os.IsNotExist(err) {
		t.Skip("the public copy has no shell adapter")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	peer := filepath.Join(bin, "peer")
	if err := os.Symlink(exe, peer); err != nil {
		t.Fatal(err)
	}
	sub := newTempGitRepoSubdir(t)
	repo := filepath.Dir(filepath.Dir(sub))
	repo, _ = filepath.EvalSymlinks(repo)
	for _, mode := range []string{"built resolver", "legacy binary", "missing binary"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "legacy binary" {
				os.Remove(peer)
				if err := os.WriteFile(peer, []byte("#!/bin/sh\nexit 2\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "missing binary" {
				os.Remove(peer)
			}
			// A curated PATH makes absence real even when peer is installed on the host.
			for _, name := range []string{"git", "mktemp", "rm", "uname", "dirname"} {
				real, e := exec.LookPath(name)
				if e != nil {
					t.Fatal(e)
				}
				os.Symlink(real, filepath.Join(bin, name))
			}
			runShell := func(cwd, override, ceiling, want string) {
				t.Helper()
				cmd := exec.Command("/bin/bash", "-c", "source \"$1\"; peer_state_root", "bash", source)
				cmd.Dir = cwd
				cmd.Env = append(os.Environ(), detachHelperEnv+"=1", "PATH="+bin, "PEERROBOTS_DIR="+override, "GIT_CEILING_DIRECTORIES="+ceiling)
				out, e := cmd.CombinedOutput()
				if e != nil || strings.TrimSpace(string(out)) != want {
					t.Fatalf("shell adapter %s: got %q err=%v want=%q", mode, out, e, want)
				}
			}
			runShell(sub, "", "", filepath.Join(repo, ".peerrobots"))
			outside := t.TempDir()
			outside, _ = filepath.EvalSymlinks(outside)
			runShell(outside, "", filepath.Dir(outside), filepath.Join(outside, ".peerrobots"))
			physicalSub, _ := filepath.EvalSymlinks(sub)
			runShell(sub, "custom", "", filepath.Join(physicalSub, "custom"))
		})
	}
}

func TestUnifiedState_LegacyWarningsRespectHooks(t *testing.T) {
	clearStateAliases(t)
	t.Setenv("PEER_ENVELOPE_ROOT", t.TempDir())
	t.Setenv("PEERROBOTS_LOG_DIR", t.TempDir())
	var warning bytes.Buffer
	warnLegacyStateAliases([]string{"status"}, &warning)
	for _, key := range []string{"PEER_ENVELOPE_ROOT", "PEERROBOTS_LOG_DIR"} {
		if strings.Count(warning.String(), key+" is deprecated") != 1 {
			t.Fatalf("legacy CLI warning missing or duplicated for %s: %s", key, warning.String())
		}
	}
	for _, args := range [][]string{{"status", "--session-hook"}, {"harness", "pretool"}, {"__ask-worker", "eng_fixture"}} {
		warning.Reset()
		warnLegacyStateAliases(args, &warning)
		if warning.Len() != 0 {
			t.Fatalf("silent hook/internal command %v wrote warning: %s", args, warning.String())
		}
	}
}
