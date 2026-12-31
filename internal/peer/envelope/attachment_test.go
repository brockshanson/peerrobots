package envelope

import (
	"strings"
	"testing"
)

func TestAttachmentNamesAndDigestsAreChecked(t *testing.T) {
	good := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name, digest string
		ok           bool
	}{
		{"notes-1_A.txt", good, true}, {strings.Repeat("a", 96), good, true},
		{"", good, false}, {".", good, false}, {"..", good, false}, {"a/b", good, false}, {strings.Repeat("a", 97), good, false},
		{"a", strings.Repeat("g", 64), false}, {"a", good[1:], false},
	} {
		if err := ValidateAttachment(Attachment{Name: tc.name, Size: 1, SHA256: tc.digest}); (err == nil) != tc.ok {
			t.Errorf("name %q, digest %.4s…: error %v, want ok=%v", tc.name, tc.digest, err, tc.ok)
		}
	}
}
