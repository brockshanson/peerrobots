// version_cmd_test.go — the build stamp and the fail-closed semantics.
// The stamp variables are package-level in
// buildinfo and set via -ldflags in real builds; tests set them directly
// and restore, which is the same seam.
package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/buildinfo"
)

func setStamp(t *testing.T, version, commit, dirty string) {
	t.Helper()
	v, c, d := buildinfo.Version, buildinfo.Commit, buildinfo.Dirty
	buildinfo.Version, buildinfo.Commit, buildinfo.Dirty = version, commit, dirty
	t.Cleanup(func() { buildinfo.Version, buildinfo.Commit, buildinfo.Dirty = v, c, d })
}

func runVersionJSON(t *testing.T) buildinfo.Report {
	t.Helper()
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runVersion([]string{"--json"}, stdout, stderr); got != exitOK {
		t.Fatalf("exit = %d, want %d; stderr: %s", got, exitOK, readFile(t, stderr.Name()))
	}
	var r buildinfo.Report
	if err := json.Unmarshal([]byte(readFile(t, stdout.Name())), &r); err != nil {
		t.Fatalf("version --json did not emit valid JSON: %v", err)
	}
	return r
}

func TestVersionJSON_UnstampedBuildIdentifiesItself(t *testing.T) {
	setStamp(t, "", "", "")
	r := runVersionJSON(t)
	if r.Stamped || r.Version != "development" || !r.Dirty || r.Release {
		t.Fatalf("unstamped report = %+v, want stamped=false version=development dirty=true release=false", r)
	}
}

func TestVersionJSON_SelfCheckLiterals(t *testing.T) {
	setStamp(t, "v1.0.0", "abc123def", "false")
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runVersion([]string{"--json"}, stdout, stderr); got != exitOK {
		t.Fatalf("exit = %d, want %d", got, exitOK)
	}
	out := readFile(t, stdout.Name())
	if !strings.Contains(out, `"stamped":true`) || !strings.Contains(out, `"dirty":false`) {
		t.Fatalf("clean release JSON %q must contain the self-check literals %q and %q", out, `"stamped":true`, `"dirty":false`)
	}
}

func TestVersionJSON_FailsClosedOnMissingDirtyStamp(t *testing.T) {
	for _, dirty := range []string{"", "0", "FALSE", "no", "clean"} {
		setStamp(t, "v1.0.0", "abc123def", dirty)
		if r := runVersionJSON(t); !r.Dirty {
			t.Fatalf("Dirty stamp %q reported dirty=false; must fail closed", dirty)
		}
		if buildinfo.CleanRelease() {
			t.Fatalf("Dirty stamp %q passed CleanRelease; must fail closed", dirty)
		}
	}
	setStamp(t, "v1.0.0", "abc123def", "false")
	if r := runVersionJSON(t); r.Dirty || !buildinfo.CleanRelease() {
		t.Fatal("explicit \"false\" must be the one clean value")
	}
}

func TestVersionJSON_ReleaseShape(t *testing.T) {
	for version, want := range map[string]bool{
		"v1.0.0":            true,
		"v0.9.0":            true,
		"v0.9.0-12-gabc123": false,
		"v0.9.0-dirty":      false,
		"v1.0.0-rc.1":       true,
		"v1.0.0-rc.12":      true,
		"v1.0.0-rc.1-3-gab": false,
		"v1.0.0-rc.0":       false,
		"v1.0.0-rc1":        false,
		"v1.0.0-beta.1":     false,
		"1.0.0":             false,
		"development":       false,
	} {
		setStamp(t, version, "abc123def", "false")
		if r := runVersionJSON(t); r.Release != want {
			t.Fatalf("version %q: release = %v, want %v", version, r.Release, want)
		}
	}
}

func TestVersionHuman_StampedLineNamesVersionAndCommit(t *testing.T) {
	setStamp(t, "v1.0.0", "abc123def", "false")
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runVersion(nil, stdout, stderr); got != exitOK {
		t.Fatalf("exit = %d, want %d", got, exitOK)
	}
	out := readFile(t, stdout.Name())
	if !strings.Contains(out, "v1.0.0") || !strings.Contains(out, "abc123def") || !strings.Contains(out, "clean") {
		t.Fatalf("human line %q must name version, commit, and clean state", out)
	}
}
