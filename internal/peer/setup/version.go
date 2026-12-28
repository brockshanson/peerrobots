package setup

import (
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/buildinfo"
)

func compareSemver(a, b string) (int, bool) {
	return buildinfo.CompareReleases(normalizeVersion(a), normalizeVersion(b))
}

// compareGoVersions compares Go version strings, which differ from
// releases in two ways buildinfo does not have to handle: no "v" prefix,
// and a legitimate two-component form ("1.24" from go.mod's own go
// directive, versus "1.24.6" from `go env GOVERSION`). Comparing those two
// spellings is the entire reason this is separate.
//
// A version that does not parse compares as 0 — neither above nor below
// the floor — so an unrecognized toolchain is never reported as stale on
// the strength of a failed parse.
func compareGoVersions(a, b string) int {
	cmp, ok := compareSemver(padGoVersion(a), padGoVersion(b))
	if !ok {
		return 0
	}
	return cmp
}

func normalizeVersion(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "v") {
		return "v" + s
	}
	return s
}

func padGoVersion(s string) string {
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "go"))
	if s == "" {
		return ""
	}
	switch strings.Count(s, ".") {
	case 0:
		return s + ".0.0"
	case 1:
		return s + ".0"
	default:
		return s
	}
}

// GoFloor is the minimum Go toolchain an install-from-source path
// requires. It duplicates go.mod's own `go` directive, which is
// unavoidable — a compiled binary has no go.mod to read — so
// TestGoFloorMatchesGoMod pins the two together and fails the build if the
// directive moves without this constant following it.
const GoFloor = "1.26.0"
