package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"github.com/peerrobots/peerrobots/internal/peer/seatstore"
)

type seatCLI struct {
	t       *testing.T
	install string
	version string
}

func newSeatCLI(t *testing.T) *seatCLI {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "data"))
	t.Setenv("PATH", t.TempDir())
	t.Setenv("PEER_AGY_BIN", "")
	c := &seatCLI{t: t, install: filepath.Join(root, "codex"), version: testedCodexVersion()}
	c.update("one", c.version)
	real := readSeatVersion
	readSeatVersion = func(seatstore.Entry) (string, error) {
		if c.version == "" {
			return "", errors.New("exit status 1")
		}
		return "codex-cli " + c.version, nil
	}
	t.Cleanup(func() {
		readSeatVersion = real
		dirs, _ := filepath.Glob(filepath.Join(root, "data", "peerrobots", "seats", "*", "*"))
		for _, d := range dirs {
			_ = agyfreeze.TeardownTree(agyfreeze.TreePin{Root: d})
		}
	})
	return c
}

func testedCodexVersion() string {
	_, tested, _ := checkSeatVersion("codex", "codex-cli 0.0.1")
	return tested
}

func (c *seatCLI) update(body, version string) {
	c.t.Helper()
	c.version = version
	if err := os.WriteFile(c.install, []byte("\x7fELF"+body), 0o755); err != nil {
		c.t.Fatal(err)
	}
}

func (c *seatCLI) run(want int, args ...string) (stdout, stderr string) {
	c.t.Helper()
	out, errOut := withFakeStdio(c.t, c.t.TempDir(), "")
	got := runSeat(args, out, errOut)
	o, _ := os.ReadFile(out.Name())
	e, _ := os.ReadFile(errOut.Name())
	if got != want {
		c.t.Fatalf("peer seat %v exited %d, want %d\n%s%s", args, got, want, o, e)
	}
	return string(o), string(e)
}

func (c *seatCLI) list() seatListRow {
	c.t.Helper()
	out, _ := c.run(exitOK, "list", "--json")
	var parsed seatListJSON
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		c.t.Fatal(err)
	}
	return parsed.Seats[0]
}

func TestSeatStoreUpgradeRollbackRemove(t *testing.T) {
	c := newSeatCLI(t)
	if row := c.list(); row.Seat != "codex" || row.State != "installed" {
		t.Fatalf("list before add = %+v", row)
	}
	c.run(exitOK, "add", "codex", "--from", c.install)
	if _, stderr := c.run(exitRefused, "add", "codex", "--from", c.install); !strings.Contains(stderr, "peer seat upgrade codex") {
		t.Fatalf("add twice: %s", stderr)
	}
	if out, _ := c.run(exitOK, "upgrade", "codex", "--from", c.install); !strings.Contains(out, "already stored") {
		t.Fatalf("upgrade to the same bytes: %s", out)
	}

	c.update("two", "99.0.0")
	_, stderr := c.run(exitRefused, "upgrade", "codex", "--from", c.install)
	if !strings.Contains(stderr, "--accept-untested") || len(c.list().Entries) != 1 {
		t.Fatalf("an untested version was kept: %s", stderr)
	}
	c.run(exitOK, "upgrade", "codex", "--from", c.install, "--accept-untested")
	if row := c.list(); len(row.Entries) != 2 {
		t.Fatalf("list after upgrade = %+v", row)
	}
	if out, _ := c.run(exitOK, "rollback", "codex"); !strings.Contains(out, testedCodexVersion()) {
		t.Fatalf("rollback: %s", out)
	}
	c.run(exitOK, "remove", "codex")
	c.run(exitRefused, "remove", "codex")
	if row := c.list(); row.State != "installed" || len(row.Entries) != 2 {
		t.Fatalf("list after remove = %+v", row)
	}
	if out, _ := c.run(exitOK, "gc"); out != "nothing to remove\n" {
		t.Fatalf("gc deleted a copy used a moment ago: %s", out)
	}
}

func TestSeatAddRefusesACopyThatCannotSayItsVersion(t *testing.T) {
	c := newSeatCLI(t)
	c.version = ""
	c.run(exitRefused, "add", "codex", "--from", c.install, "--accept-untested")
	if row := c.list(); row.State != "installed" || len(row.Entries) != 0 {
		t.Fatalf("list = %+v", row)
	}
}

func TestSeatListReportsADamagedCopyAndUpgradeRepairsIt(t *testing.T) {
	c := newSeatCLI(t)
	c.run(exitOK, "add", "codex", "--from", c.install)
	command := seatpaths.Stored("codex", os.Getenv)
	if err := errors.Join(agyfreeze.Unfreeze(command), os.Chmod(command, 0o755), os.WriteFile(command, []byte("\x7fELFtwo"), 0o755)); err != nil {
		t.Fatal(err)
	}
	if row := c.list(); row.State != "damaged" || row.Problem == "" {
		t.Fatalf("list = %+v", row)
	}
	c.run(exitOK, "upgrade", "codex", "--from", c.install)
	if row := c.list(); row.State != "stored" {
		t.Fatalf("list after repair = %+v", row)
	}
}

func TestSeatUsageErrors(t *testing.T) {
	c := newSeatCLI(t)
	for _, args := range [][]string{
		{}, {"nope"}, {"add"}, {"add", "grok"}, {"add", "codex", "extra"}, {"add", "codex", "--from"},
		{"add", "codex", "--from", "--accept-untested"}, {"list", "codex"}, {"gc", "--json"},
		{"rollback", "codex", "--dry-run"}, {"add", "codex", "--accept-untested=no"},
	} {
		c.run(exitUsage, args...)
	}
}

func TestSeatVersionCheckCoversEverySeat(t *testing.T) {
	for _, seat := range seatstore.Seats {
		if _, tested, ok := checkSeatVersion(seat, ""); tested == "" || (ok && seat == "") {
			t.Errorf("%s has no tested version", seat)
		}
	}
	if measured := codex.CheckCodexVersion("").Measured; measured == "" {
		t.Fatal("codex has no measured version")
	}
}
