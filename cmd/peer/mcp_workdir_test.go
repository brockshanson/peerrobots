package main

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseMCPServeArgs(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "proj")
	other := filepath.Join(t.TempDir(), "other")
	got, err := parseMCPServeArgs([]string{"--allow-workdir", abs, "--allow-workdir=" + other + string(filepath.Separator)})
	if err != nil || !reflect.DeepEqual(got, []string{abs, other}) {
		t.Fatalf("got %q, %v", got, err)
	}
	if got, err := parseMCPServeArgs(nil); err != nil || len(got) != 0 {
		t.Fatalf("no args: %q, %v", got, err)
	}
	for _, bad := range [][]string{{"--allow-workdir"}, {"--allow-workdir", "relative"}, {"--allow-workdir="}, {"--bogus"}, {abs}} {
		if _, err := parseMCPServeArgs(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
