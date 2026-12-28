package savedvars

import (
	"slices"
	"testing"
)

func TestThisAccountsOwnKeysCanBeRead(t *testing.T) {
	if _, err := System.Exposed(); err != nil {
		t.Error(err)
	}
	if _, err := list(sessionKey); err != nil {
		t.Error(err)
	}
	if err := System.closed(sessionKey); err != nil {
		t.Error(err)
	}
}

func TestAKeyOfOurOwnIsWrittenReadAndClosedToSandboxes(t *testing.T) {
	const key = `Software\PeerRobotsTestKey`
	t.Cleanup(func() { drop(key) })
	want := []Value{{Name: "A", Text: "é plain"}, {Name: "B", Text: `%A%\b`, Expand: true}, {Name: "C"}}
	for _, v := range want {
		if err := set(key, v); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := list(key); err != nil || !slices.Equal(got, want) {
		t.Fatalf("%v %v", got, err)
	}
	if err := System.closed(key); err != nil {
		t.Error(err)
	}
	for range 2 {
		if err := remove(key, "A"); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := list(key); err != nil || !slices.Equal(got, want[1:]) {
		t.Fatalf("%v %v", got, err)
	}
	for range 2 {
		if err := drop(key); err != nil {
			t.Fatal(err)
		}
	}
	if _, exists, err := access(key); exists || err != nil {
		t.Errorf("after the deletion: %v %v", exists, err)
	}
}
