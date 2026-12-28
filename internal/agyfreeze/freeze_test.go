package agyfreeze

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
)

func requireAgyfreezeSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skipf("creating a symlink requires Windows Developer Mode or SeCreateSymbolicLinkPrivilege: %v", err)
		}
		t.Fatal(err)
	}
}

func dummyBinary(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write dummy binary: %v", err)
	}
	return path
}

func requireFreeze(t *testing.T) {
	t.Helper()
}

func TestFreeze_RejectsRenameOver(t *testing.T) {
	requireFreeze(t)
	target := dummyBinary(t, "agy", "real-binary-bytes")
	if err := Freeze(target); err != nil {
		t.Fatalf("Freeze: %v", err)
	}
	t.Cleanup(func() { _ = Unfreeze(target) })

	fake := dummyBinary(t, "agy.new", "fake-updated-bytes")
	err := os.Rename(fake, target)
	if err == nil {
		t.Fatalf("rename-over a frozen (uchg) copy succeeded; want it to fail (this is the exact write shape agy's self-updater is observed to use)")
	}
	blob, readErr := os.ReadFile(target)
	if readErr != nil {
		t.Fatalf("re-read target after failed rename: %v", readErr)
	}
	if string(blob) != "real-binary-bytes" {
		t.Fatalf("target content changed despite rename-over failing: got %q", blob)
	}
}

func TestFreeze_RejectsTruncateWrite(t *testing.T) {
	requireFreeze(t)
	target := dummyBinary(t, "agy", "real-binary-bytes")
	if err := Freeze(target); err != nil {
		t.Fatalf("Freeze: %v", err)
	}
	t.Cleanup(func() { _ = Unfreeze(target) })

	err := os.WriteFile(target, []byte("truncated-and-overwritten"), 0o755)
	if err == nil {
		t.Fatalf("truncate-write to a frozen (uchg) copy succeeded; want it to fail")
	}
	blob, readErr := os.ReadFile(target)
	if readErr != nil {
		t.Fatalf("re-read target after failed write: %v", readErr)
	}
	if string(blob) != "real-binary-bytes" {
		t.Fatalf("target content changed despite truncate-write failing: got %q", blob)
	}
}

func TestFreeze_RejectsUnlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no user-immutable equivalent: the read-only attribute does not prevent unlink")
	}
	requireFreeze(t)
	target := dummyBinary(t, "agy", "real-binary-bytes")
	if err := Freeze(target); err != nil {
		t.Fatalf("Freeze: %v", err)
	}
	t.Cleanup(func() { _ = Unfreeze(target) })

	if err := os.Remove(target); err == nil {
		t.Fatalf("unlink of a frozen (uchg) copy succeeded; want it to fail")
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("target missing after unlink was supposed to fail: %v", err)
	}
}

func TestChmodOnly_DoesNotRejectRenameOver(t *testing.T) {
	if runtime.GOOS == "windows" {
		// The finding is about rename(2). On windows chmod a-w sets the
		// read-only attribute, and a replace onto a read-only file IS refused
		// ("Access is denied"), so the premise does not hold there.
		// agyfreeze itself is darwin-only.
		t.Skip("POSIX rename semantics; windows refuses a replace onto a read-only file")
	}
	target := dummyBinary(t, "agy", "real-binary-bytes")
	if err := os.Chmod(target, 0o444); err != nil {
		t.Fatalf("chmod a-w: %v", err)
	}

	fake := dummyBinary(t, "agy.new", "fake-updated-bytes")
	if err := os.Rename(fake, target); err != nil {
		t.Fatalf("rename-over a chmod-only (read-only) file failed (%v); the scout's finding is that this SUCCEEDS — "+
			"chmod alone does not protect against the observed self-update write shape", err)
	}
	blob, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("re-read target after rename-over: %v", err)
	}
	if string(blob) != "fake-updated-bytes" {
		t.Fatalf("rename-over reported success but target content is %q, want the replacement bytes — chmod-only freeze may be more effective than measured, re-check the scout's finding", blob)
	}
}

func TestStageAndFreeze_ShaMismatchRefusesToFreeze(t *testing.T) {
	requireFreeze(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	src := dummyBinary(t, "agy", "real-binary-bytes")

	pin, err := StageAndFreeze(src, "agyfreeze-test-*", "0000000000000000000000000000000000000000000000000000000000000000")
	if err == nil {
		t.Cleanup(func() { _ = Teardown(pin) })
		t.Fatalf("StageAndFreeze succeeded despite a wrong wantSHA; want ErrSHAMismatch")
	}
	if !errors.Is(err, ErrSHAMismatch) {
		t.Fatalf("StageAndFreeze error = %v, want it to wrap ErrSHAMismatch", err)
	}
	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatalf("read failed staging root: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("SHA mismatch left staging directories behind: %v", entries)
	}
}

func TestStageAndFreeze_ShaMatchFreezesAndVerifies(t *testing.T) {
	requireFreeze(t)
	src := dummyBinary(t, "agy", "real-binary-bytes")
	want, err := SHA256File(src)
	if err != nil {
		t.Fatalf("SHA256File(src): %v", err)
	}

	pin, err := StageAndFreeze(src, "agyfreeze-test-*", want)
	if err != nil {
		t.Fatalf("StageAndFreeze: %v", err)
	}
	if pin.SHA != want {
		t.Fatalf("pin.SHA = %q, want %q", pin.SHA, want)
	}

	ok, actual, err := pin.Verify()
	if err != nil {
		t.Fatalf("pin.Verify: %v", err)
	}
	if !ok {
		t.Fatalf("pin.Verify() ok=false, actual=%q, want=%q", actual, pin.SHA)
	}

	fake := dummyBinary(t, "agy.new", "fake-updated-bytes")
	if err := os.Rename(fake, pin.Path); err == nil {
		t.Fatalf("rename-over the StageAndFreeze-produced pin succeeded; want it frozen")
	}

	if err := Teardown(pin); err != nil {
		t.Fatalf("Teardown: %v", err)
	}
	if _, err := os.Stat(pin.Path); !os.IsNotExist(err) {
		t.Fatalf("pin.Path still exists after Teardown: stat err=%v", err)
	}
}

func TestTeardown_RestoresMutabilityAndRemoves(t *testing.T) {
	requireFreeze(t)
	src := dummyBinary(t, "agy", "real-binary-bytes")
	pin, err := StageAndFreeze(src, "agyfreeze-test-*", "")
	if err != nil {
		t.Fatalf("StageAndFreeze: %v", err)
	}

	if err := Teardown(pin); err != nil {
		t.Fatalf("Teardown: %v", err)
	}

	if _, err := os.Stat(pin.Path); !os.IsNotExist(err) {
		t.Fatalf("pin.Path still exists after Teardown (stat err=%v) — uchg blocks the harness's own cleanup unless Teardown unfreezes first", err)
	}
	if _, err := os.Stat(filepath.Dir(pin.Path)); !os.IsNotExist(err) {
		t.Fatalf("pin staging dir still exists after Teardown")
	}
}

func TestShaMatchesPreFreeze_MutationTable(t *testing.T) {
	cases := []struct {
		name           string
		pre, post      string
		wantNoMismatch bool
	}{
		{"identical: no race", "aaaa", "aaaa", true},
		{"post differs from pre: something wrote to the copy during the freeze window", "aaaa", "bbbb", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shaMatchesPreFreeze(tc.pre, tc.post); got != tc.wantNoMismatch {
				t.Errorf("shaMatchesPreFreeze(%q, %q) = %v, want %v", tc.pre, tc.post, got, tc.wantNoMismatch)
			}
		})
	}
}

func TestStageAndFreeze_ReportsFreezeRace(t *testing.T) {
	requireFreeze(t)
	src := dummyBinary(t, "agy", "real-binary-bytes")

	dst, err := Stage(src, "agyfreeze-race-test-*")
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	preSHA, err := SHA256File(dst)
	if err != nil {
		t.Fatalf("SHA256File (pre): %v", err)
	}

	if err := os.WriteFile(dst, []byte("raced-in-bytes"), 0o755); err != nil {
		t.Fatalf("simulate race mutation: %v", err)
	}

	if err := Freeze(dst); err != nil {
		t.Fatalf("Freeze: %v", err)
	}
	t.Cleanup(func() { _ = Teardown(Pin{Path: dst}) })

	postSHA, err := SHA256File(dst)
	if err != nil {
		t.Fatalf("SHA256File (post): %v", err)
	}

	if shaMatchesPreFreeze(preSHA, postSHA) {
		t.Fatalf("shaMatchesPreFreeze(%q, %q) = true, want false — the simulated race mutation should have changed the digest", preSHA, postSHA)
	}

	cleanSrc := dummyBinary(t, "agy2", "unrelated-clean-bytes")
	pin, err := StageAndFreeze(cleanSrc, "agyfreeze-race-control-*", "")
	if err != nil {
		t.Fatalf("StageAndFreeze on an unraced copy: %v", err)
	}
	t.Cleanup(func() { _ = Teardown(pin) })
}

func TestStageAndFreeze_RealCallReturnsErrFreezeRace(t *testing.T) {
	requireFreeze(t)
	src := dummyBinary(t, "agy", "real-binary-bytes")

	var stagedPath string
	prev := afterStageHook
	t.Cleanup(func() { afterStageHook = prev })
	afterStageHook = func(dst string) {
		stagedPath = dst
		if err := os.WriteFile(dst, []byte("raced-in-by-hook"), 0o755); err != nil {
			t.Fatalf("afterStageHook: overwrite staged copy: %v", err)
		}
	}
	pin, err := StageAndFreeze(src, "agyfreeze-real-race-*", "")
	if err == nil {
		t.Cleanup(func() {
			if err := Teardown(pin); err != nil {
				t.Errorf("teardown: %v", err)
			}
		})
		t.Fatalf("StageAndFreeze succeeded despite the afterStageHook race mutation; want ErrFreezeRace")
	}
	if !errors.Is(err, ErrFreezeRace) {
		t.Fatalf("StageAndFreeze error = %v, want it to wrap ErrFreezeRace", err)
	}
	if _, err := os.Stat(filepath.Dir(stagedPath)); !os.IsNotExist(err) {
		t.Fatalf("freeze-race error left a frozen staging directory behind: %v", err)
	}
}

func TestFreeze_PortableCopyIsReadOnlyInReadOnlyDirectory(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("darwin uses the stronger uchg mechanism")
	}
	target := dummyBinary(t, "agy", "real-binary-bytes")
	if err := Freeze(target); err != nil {
		t.Fatalf("Freeze on GOOS=%s: %v", runtime.GOOS, err)
	}
	t.Cleanup(func() { _ = Unfreeze(target) })
	if info, err := os.Stat(target); err != nil || (runtime.GOOS == "windows" && info.Mode().Perm()&0o222 != 0) || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o555) {
		t.Fatalf("frozen program mode = %v, %v; want %s", info.Mode(), err, map[bool]string{true: "no write bits", false: "0555"}[runtime.GOOS == "windows"])
	}
	if info, err := os.Stat(filepath.Dir(target)); err != nil || (runtime.GOOS == "windows" && info.Mode().Perm()&0o222 != 0) || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o555) {
		t.Fatalf("frozen program directory mode = %v, %v; want %s", info.Mode(), err, map[bool]string{true: "no write bits", false: "0555"}[runtime.GOOS == "windows"])
	}
	fake := dummyBinary(t, "agy.new", "fake-updated-bytes")
	if err := os.Rename(fake, target); err == nil {
		t.Fatal("rename-over a portable frozen copy succeeded; 0555 on both file and directory must reject agy's updater shape")
	}
}

func writeTreeFixture(t *testing.T) (root, executable, sibling string) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "codex-layout")
	executable = filepath.Join(root, "bin", "codex")
	sibling = filepath.Join(root, "codex-resources", "bwrap")
	for path, body := range map[string]string{
		executable:                              "\x7fELFtree executable",
		sibling:                                 "bundled sibling",
		filepath.Join(root, "codex-path", "rg"): "bundled rg",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root, executable, sibling
}

func TestTreeFreezePathsStayInsideStagingRoot(t *testing.T) {
	root, _, _ := writeTreeFixture(t)
	targets, err := treeFreezePaths(root)
	if err != nil {
		t.Fatalf("treeFreezePaths: %v", err)
	}
	if len(targets) == 0 {
		t.Fatal("treeFreezePaths returned no staging targets")
	}
	for _, target := range targets {
		rel, err := filepath.Rel(root, target.path)
		if err != nil || rel == ".." || len(rel) > 3 && rel[:3] == ".."+string(filepath.Separator) {
			t.Fatalf("freeze target %q escapes staging root %q", target.path, root)
		}
	}
}

func TestStageTreeAndFreezeLeavesTempDirModeUnchanged(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	before, err := os.Stat(os.TempDir())
	if err != nil {
		t.Fatalf("stat TempDir before tree freeze: %v", err)
	}
	src, _, _ := writeTreeFixture(t)
	pin, err := StageTreeAndFreeze(src, "agyfreeze-tree-*")
	if err != nil {
		t.Fatalf("StageTreeAndFreeze: %v", err)
	}
	if err := TeardownTree(pin); err != nil {
		t.Fatalf("TeardownTree: %v", err)
	}
	after, err := os.Stat(os.TempDir())
	if err != nil {
		t.Fatalf("stat TempDir after tree teardown: %v", err)
	}
	if before.Mode().Perm() != after.Mode().Perm() {
		t.Fatalf("TempDir mode changed from %04o to %04o; tree freeze must not touch the staging parent", before.Mode().Perm(), after.Mode().Perm())
	}
}

func TestTreePinVerifyDetectsChangedAndAddedSibling(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(t *testing.T, pin TreePin)
	}{
		{
			name: "changed sibling",
			mutate: func(t *testing.T, pin TreePin) {
				t.Helper()
				path := filepath.Join(pin.Root, "codex-resources", "bwrap")
				if err := unfreezeTreePath(filepath.Join(pin.Root, "codex-resources"), true); err != nil {
					t.Fatal(err)
				}
				if err := unfreezeTreePath(path, false); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("changed sibling"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "added sibling",
			mutate: func(t *testing.T, pin TreePin) {
				t.Helper()
				if err := unfreezeTreePath(pin.Root, true); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(pin.Root, "unexpected-sibling"), []byte("new"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, _, _ := writeTreeFixture(t)
			pin, err := StageTreeAndFreeze(src, "agyfreeze-tree-*")
			if err != nil {
				t.Fatalf("StageTreeAndFreeze: %v", err)
			}
			t.Cleanup(func() { _ = TeardownTree(pin) })
			tc.mutate(t, pin)
			if err := pin.Verify(); err == nil {
				t.Fatal("TreePin.Verify succeeded after a sibling changed; want SHA-256 set mismatch")
			}
		})
	}
}

func TestStageTreeAndFreezeRefusesSymlinkAndStagesReadOnlySourceDirectories(t *testing.T) {
	t.Run("symlink", func(t *testing.T) {
		src, executable, _ := writeTreeFixture(t)
		requireAgyfreezeSymlink(t, executable, filepath.Join(src, "linked-codex"))
		if _, err := StageTreeAndFreeze(src, "agyfreeze-tree-*"); err == nil {
			t.Fatal("StageTreeAndFreeze accepted a source symlink")
		}
	})
	t.Run("read-only source directory", func(t *testing.T) {
		src, _, _ := writeTreeFixture(t)
		resources := filepath.Join(src, "codex-resources")
		if err := os.Chmod(resources, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(resources, 0o700) })
		pin, err := StageTreeAndFreeze(src, "agyfreeze-tree-*")
		if err != nil {
			t.Fatalf("StageTreeAndFreeze read-only source: %v", err)
		}
		if err := TeardownTree(pin); err != nil {
			t.Fatalf("TeardownTree: %v", err)
		}
	})
}

func TestSweepStaleRemovesDeadFrozenTreePin(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	if runtime.GOOS == "windows" {
		t.Setenv("TMP", tmp)
		t.Setenv("TEMP", tmp)
	}
	src, _, _ := writeTreeFixture(t)
	pin, err := StageTreeAndFreeze(src, "peer-seat-frozen-*")
	if err != nil {
		t.Fatalf("StageTreeAndFreeze: %v", err)
	}
	owner := filepath.Join(pin.Root, ownerPIDFile)
	if err := unfreezeTreePath(pin.Root, true); err != nil {
		t.Fatal(err)
	}
	if err := unfreezeTreePath(owner, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(owner, []byte("4242"), 0o600); err != nil {
		t.Fatal(err)
	}
	SweepStale(tmp, "peer-seat-frozen-", func(int) bool { return false })
	if _, err := os.Stat(pin.Root); !os.IsNotExist(err) {
		t.Fatalf("dead tree pin survived SweepStale: %v", err)
	}
}

func TestSweepStaleLeavesACopyWhoseOwnerIsNotWrittenYet(t *testing.T) {
	tmp := t.TempDir()
	dir := filepath.Join(tmp, "peer-seat-frozen-1")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ownerPIDFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	SweepStale(tmp, "peer-seat-frozen-", func(int) bool { return false })
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("a copy that was still being made was removed: %v", err)
	}
	old := time.Now().Add(-2 * unownedStaleAfter)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	SweepStale(tmp, "peer-seat-frozen-", func(int) bool { return false })
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("an abandoned copy survived: %v", err)
	}
}
