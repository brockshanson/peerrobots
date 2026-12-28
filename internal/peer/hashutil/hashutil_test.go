package hashutil

import "testing"

func TestValidSHA256Hex(t *testing.T) {
	good := SHA256Hex([]byte("anything"))
	for _, tc := range []struct {
		name  string
		input string
		want  bool
	}{
		{"good", good, true},
		{"too_short", good[:63], false},
		{"too_long", good + "a", false},
		{"uppercase", good[:63] + "A", false},
		{"non_hex", good[:63] + "g", false},
		{"empty", "", false},
	} {
		if got := ValidSHA256Hex(tc.input); got != tc.want {
			t.Errorf("%s: ValidSHA256Hex(%q) = %t, want %t", tc.name, tc.input, got, tc.want)
		}
	}
}
