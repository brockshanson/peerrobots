package denygate

import "testing"

func TestDenyRulesMatchWholePaths(t *testing.T) {
	for _, tc := range []struct {
		rule, path string
		want       bool
	}{
		{"/work/secret", "/work/secret", true},
		{"/work/secret", "/other/work/secret", false},
		{"/work/secret", "/work/secrets", false},
		{`/work/a\*b`, "/work/a*b", true},
		{`/work/a\*b`, "/work/axb", false},
		{"/work/[ab]", "/work/a", true},
		{"/work/[ab]", "/work/c", false},
		{"/work/[!ab]", "/work/c", true},
		{"/work/[!ab]", "/work/a", false},
	} {
		re, err := compile(tc.rule)
		if err != nil {
			t.Errorf("%s: %v", tc.rule, err)
			continue
		}
		if got := re.MatchString(tc.path); got != tc.want {
			t.Errorf("rule %s on %s: denied=%v, want %v", tc.rule, tc.path, got, tc.want)
		}
	}
}
