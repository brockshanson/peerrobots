package setup

import (
	"os"
	"strings"
	"testing"
)

func TestGoFloorMatchesGoMod(t *testing.T) {
	raw, err := os.ReadFile("../../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	var want string
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "go" {
			want = fields[1]
			break
		}
	}
	if want == "" {
		t.Fatal("go.mod has no `go` directive")
	}
	if GoFloor != want {
		t.Fatalf("setup.GoFloor = %q but go.mod requires %q; update the constant", GoFloor, want)
	}
}

func TestCompareGoVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.24.6", "1.24", 1},
		{"1.24", "1.24", 0},
		{"1.21.5", "1.24", -1},
		{"go1.24.6", "1.24", 1},
		{"", "1.24", 0},
		{"not-a-version", "1.24", 0},
	}
	for _, tc := range cases {
		if got := compareGoVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("compareGoVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestCompareSemverUndeterminedIsNotEqual(t *testing.T) {
	if _, ok := compareSemver("garbage", "1.0.0"); ok {
		t.Error("compareSemver reported ok for an unparseable version")
	}
	if got := compareContract("garbage"); got != SkewUndetermined {
		t.Errorf("compareContract(garbage) = %q, want undetermined", got)
	}
}
