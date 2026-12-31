package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/role"
)

func TestParseMCPServeArgs(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "proj")
	other := filepath.Join(t.TempDir(), "other")
	got, limits, err := parseMCPServeArgs([]string{"--allow-workdir", abs, "--allow-workdir=" + other + string(filepath.Separator)})
	if err != nil || !reflect.DeepEqual(got, []string{abs, other}) || limits != "" {
		t.Fatalf("folders without limits: %q, %q, %v", got, limits, err)
	}
	got, limits, err = parseMCPServeArgs([]string{"--allow-workdir", abs, "--limits", abs, "--allow-workdir=" + other + string(filepath.Separator)})
	if err != nil || !reflect.DeepEqual(got, []string{abs, other}) || limits != abs {
		t.Fatalf("got %q, %q, %v", got, limits, err)
	}
	if got, limits, err := parseMCPServeArgs(nil); err != nil || len(got) != 0 || limits != "" {
		t.Fatalf("no args: %q, %q, %v", got, limits, err)
	}
	for _, bad := range [][]string{{"--allow-workdir"}, {"--allow-workdir", "relative"}, {"--allow-workdir="}, {"--bogus"}, {abs}, {"--limits"}, {"--limits", "relative"}, {"--limits", abs, "--limits", other}} {
		if _, _, err := parseMCPServeArgs(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func limitsFile(t *testing.T, limits role.Limits) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "limits.yaml")
	text := strings.ReplaceAll(strings.ReplaceAll(limits.Summary(), "=", ": "), " ", "\n")
	text = strings.ReplaceAll(text, ":\n", ": ") + "\n"
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestServerLimitsNarrowWhatTheServerInherited(t *testing.T) {
	inherited, stated := role.UnstatedLimits(), role.UnstatedLimits()
	inherited["write"], stated["write"] = "scratch", "anything"
	stated["ledger"] = "none"
	t.Setenv(role.EnvCallerID, "")
	t.Setenv(role.EnvCallerLimits, inherited.Summary())
	got, err := setServerLimits(limitsFile(t, stated))
	if err != nil {
		t.Fatal(err)
	}
	want := role.UnstatedLimits()
	want["write"], want["ledger"] = "scratch", "none"
	if !reflect.DeepEqual(got, want) || os.Getenv(role.EnvCallerLimits) != want.Summary() {
		t.Fatalf("limits = %v, environment %q; want %v", got, os.Getenv(role.EnvCallerLimits), want)
	}
}

func TestServerWithoutLimitsLeavesTheEnvironmentAlone(t *testing.T) {
	t.Setenv(role.EnvCallerID, "")
	t.Setenv(role.EnvCallerLimits, "")
	if got, err := setServerLimits(""); err != nil || got != nil || os.Getenv(role.EnvCallerLimits) != "" {
		t.Fatalf("limits = %v, %v, environment %q", got, err, os.Getenv(role.EnvCallerLimits))
	}
}

func TestServerRefusesToStartOnBadLimits(t *testing.T) {
	short := role.UnstatedLimits()
	delete(short, "web")
	for name, path := range map[string]string{"missing file": filepath.Join(t.TempDir(), "none"), "limit left out": limitsFile(t, short)} {
		t.Setenv(role.EnvCallerID, "")
		t.Setenv(role.EnvCallerLimits, "")
		if _, err := setServerLimits(path); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
