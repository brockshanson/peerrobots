// Package buildinfo carries the build stamp:
// release version, full commit, and clean/dirty status, compiled in via
// -ldflags -X at build time (the Makefile's install target is the only
// supported stamper). A binary built by plain `go build` or `go test` has
// no stamp and must identify itself as a development build.
//
// The stamp gates shared-state writes: a dirty or
// untagged build may exist for local development but is refused for
// shared-state writes (today: `peer hire`, the one verb that writes the
// shared beads ledger — see hireLedgerGate in cmd/peer). Every predicate
// here therefore fails CLOSED: a missing or malformed stamp reads as
// dirty/unreleased, never as clean.
package buildinfo

import (
	"regexp"
	"runtime"
	"strconv"
)

// Set via:
//
//	-ldflags "-X <module>/internal/peer/buildinfo.Version=v1.2.3 ..."
//
// All three default to empty in unstamped builds.
var (
	// Version is the exact release tag the binary was built from
	// (release builds), or a describe-style string for dev builds.
	Version = ""
	// Commit is the full source commit SHA.
	Commit = ""
	// Dirty is "false" for a build from a clean tree (tracked files
	// unmodified). Any other value — including absent — reads as dirty.
	Dirty = ""
)

var releaseTag = regexp.MustCompile(`^v\d+\.\d+\.\d+(-rc\.[1-9]\d*)?$`)

// Stamped reports whether the binary carries a build stamp at all.
func Stamped() bool { return Version != "" && Commit != "" }

// DirtyBuild fails closed: only an explicit "false" counts as clean.
func DirtyBuild() bool { return Dirty != "false" }

// ReleaseVersion reports whether Version is an exact release tag,
// vMAJOR.MINOR.PATCH with an optional -rc.N.
func ReleaseVersion() bool { return releaseTag.MatchString(Version) }

// CleanRelease requires a stamp at an exact release
// tag, from a clean tree. Only such a build may write shared state.
func CleanRelease() bool { return Stamped() && ReleaseVersion() && !DirtyBuild() }

// Report is the `peer version --json` payload. Field order is the JSON
// key order; the Makefile's install self-check greps this output, so the
// keys and their compact encoding are contract, not presentation.
type Report struct {
	Stamped   bool   `json:"stamped"`
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	Dirty     bool   `json:"dirty"`
	Release   bool   `json:"release"`
	GOOS      string `json:"goos"`
	GOARCH    string `json:"goarch"`
	GoVersion string `json:"go_version"`
}

// NewReport snapshots the stamp plus the runtime facts.
func NewReport() Report {
	v := Version
	if v == "" {
		v = "development"
	}
	return Report{
		Stamped:   Stamped(),
		Version:   v,
		Commit:    Commit,
		Dirty:     DirtyBuild(),
		Release:   ReleaseVersion(),
		GOOS:      runtime.GOOS,
		GOARCH:    runtime.GOARCH,
		GoVersion: runtime.Version(),
	}
}

var releasePrefix = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)`)

// ParseRelease extracts the leading vMAJOR.MINOR.PATCH from a version
// string. ok is false when s carries no such prefix (unstamped builds,
// "development", garbage) — callers must treat that as indeterminate, not
// as any particular ordering.
func ParseRelease(s string) (major, minor, patch int, ok bool) {
	m := releasePrefix.FindStringSubmatch(s)
	if m == nil {
		return 0, 0, 0, false
	}
	major, _ = strconv.Atoi(m[1])
	minor, _ = strconv.Atoi(m[2])
	patch, _ = strconv.Atoi(m[3])
	return major, minor, patch, true
}

// CompareReleases orders two version strings by their release prefixes:
// -1, 0, +1 as in bytes.Compare. ok is false if either side has no
// release prefix; the comparison result is then meaningless.
func CompareReleases(a, b string) (cmp int, ok bool) {
	aj, an, ap, aok := ParseRelease(a)
	bj, bn, bp, bok := ParseRelease(b)
	if !aok || !bok {
		return 0, false
	}
	for _, d := range [3]int{aj - bj, an - bn, ap - bp} {
		if d < 0 {
			return -1, true
		}
		if d > 0 {
			return 1, true
		}
	}
	return 0, true
}
