// harness_floor_test.go — the deploy handshake. The repo commits a
// minimum peer release in .peer-floor; every harness invocation
// self-checks against it so a stale deployed binary produces a named
// diagnosis at the moment of use, not silent hook denials. Tests drive
// harnessDeployCheck through runHarness with a chdir'd temp cwd, exactly
// as Claude Code invokes it.
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runHarnessInDir(t *testing.T, dir string) (int, string) {
	t.Helper()
	t.Chdir(dir)
	t.Setenv("PEERROBOTS_DIR", filepath.Join(dir, ".peerrobots"))
	stdout, stderr := withFakeStdio(t, dir, "")
	code := runHarness([]string{"workflow-reap"}, stdout, stderr)
	return code, readFile(t, stderr.Name())
}

func writeFloor(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, peerFloorFile), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHarnessFloor_StaleStampedBinaryBlocksWithDiagnosis(t *testing.T) {
	setStamp(t, "v0.27.0", "abc123def", "false")
	dir := t.TempDir()
	writeFloor(t, dir, "# floor\nv0.28.0\n")
	code, msg := runHarnessInDir(t, dir)
	if code != exitHookBlock {
		t.Fatalf("exit = %d, want hook-block %d; stderr: %s", code, exitHookBlock, msg)
	}
	for _, want := range []string{"v0.27.0", "v0.28.0", peerFloorFile, "make install"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("diagnosis %q must name %q (both versions, the file, the remedy)", msg, want)
		}
	}
}

func TestHarnessFloor_DescribeStampsOrderByReleasePrefix(t *testing.T) {
	dir := t.TempDir()
	writeFloor(t, dir, "v0.28.0\n")
	setStamp(t, "v0.28.0-5-gdeadbee", "deadbee00", "true")
	if code, msg := runHarnessInDir(t, dir); code != exitOK {
		t.Fatalf("post-floor dev stamp blocked: exit %d, stderr %s", code, msg)
	}
	setStamp(t, "v0.27.0-236-gabc123", "abc123def", "true")
	if code, _ := runHarnessInDir(t, dir); code != exitHookBlock {
		t.Fatalf("pre-floor dev stamp passed: exit %d, want %d", code, exitHookBlock)
	}
}

func TestHarnessFloor_UnstampedWarnsButProceeds(t *testing.T) {
	setStamp(t, "", "", "")
	dir := t.TempDir()
	writeFloor(t, dir, "v0.28.0\n")
	code, msg := runHarnessInDir(t, dir)
	if code != exitOK {
		t.Fatalf("unstamped binary blocked: exit %d, stderr %s", code, msg)
	}
	if !strings.Contains(msg, "this build has no version") || !strings.Contains(msg, "v0.28.0") {
		t.Fatalf("stderr %q must warn about the unstamped state and name the floor", msg)
	}
}

func TestHarnessFloor_NoFloorFileMeansNoCheck(t *testing.T) {
	setStamp(t, "v0.1.0", "abc123def", "false")
	code, msg := runHarnessInDir(t, t.TempDir())
	if code != exitOK || strings.Contains(msg, "floor") {
		t.Fatalf("no-floor repo: exit %d stderr %q, want exitOK with no floor talk", code, msg)
	}
}

func TestHarnessFloor_MalformedFloorIsNamedAndIgnored(t *testing.T) {
	setStamp(t, "v0.1.0", "abc123def", "false")
	dir := t.TempDir()
	writeFloor(t, dir, "latest-and-greatest\n")
	code, msg := runHarnessInDir(t, dir)
	if code != exitOK {
		t.Fatalf("malformed floor blocked: exit %d", code)
	}
	if !strings.Contains(msg, "ignoring .peer-floor") || !strings.Contains(msg, "latest-and-greatest") {
		t.Fatalf("stderr %q must name the malformed floor value", msg)
	}
}
