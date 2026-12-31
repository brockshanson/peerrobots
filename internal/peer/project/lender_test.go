package project

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func lend(t *testing.T) (home, lender, clone string) {
	home, lender = world(t)
	git(t, lender, "checkout", "-q", "-b", "side")
	put(t, lender, "keys/k.crt", "k")
	git(t, lender, "add", "-f", ".")
	git(t, lender, "commit", "-qm", "side")
	git(t, lender, "checkout", "-q", "-")
	clone = filepath.Join(home, "clone")
	git(t, lender, "clone", "-q", "--shared", "--single-branch", lender, clone)
	return home, lender, clone
}

func TestHiddenFilesOfALenderCount(t *testing.T) {
	home, lender, clone := lend(t)
	if log := runGit(t, clone, "log", "--all", "--name-only"); strings.Contains(log, "k.crt") {
		t.Fatalf("the control failed: the clone's own refs lead to the file: %s", log)
	}
	third := filepath.Join(home, "third")
	git(t, home, "clone", "-q", "--shared", clone, third)
	for _, repo := range []string{clone, third} {
		folder := filepath.Join(repo, ".git")
		if path, err := CommittedMatch(folder, patterns(t, "*.crt")); err != nil || path != "keys/k.crt" {
			t.Errorf("%s: a pattern found %q, %v", repo, path, err)
		}
		if path, err := CommittedMatch(folder, patterns(t, "*.none")); err != nil || path != "" {
			t.Errorf("%s: another pattern found %q, %v", repo, path, err)
		}
		for _, hidden := range []string{filepath.Join(repo, "keys", "k.crt"), filepath.Join(lender, "keys")} {
			if path, err := Committed(folder, []string{hidden}); err != nil || path != hidden {
				t.Errorf("%s: hiding %s found %q, %v", repo, hidden, path, err)
			}
		}
	}
	put(t, lender, "new.pem", "k")
	git(t, lender, "add", ".")
	if path, err := CommittedMatch(filepath.Join(clone, ".git"), patterns(t, "*.pem")); err != nil || path != "new.pem" {
		t.Errorf("a file staged in the lender: %q, %v", path, err)
	}
}

func TestALenderThatCannotBeReadIsNotPassed(t *testing.T) {
	for _, gone := range []string{"HEAD", "refs", "refs/heads"} {
		_, lender, clone := lend(t)
		if err := os.Rename(filepath.Join(lender, ".git", gone), filepath.Join(lender, ".git", "away")); err != nil {
			t.Fatal(err)
		}
		folder := filepath.Join(clone, ".git")
		if path, err := CommittedMatch(folder, patterns(t, "*.none")); err == nil {
			t.Errorf("without %s a pattern gave %q", gone, path)
		}
		if path, err := Committed(folder, []string{filepath.Join(clone, "none")}); err == nil {
			t.Errorf("without %s a path gave %q", gone, path)
		}
	}
}

func TestTheLenderCheckRunsNoCommandFromTheRepository(t *testing.T) {
	_, _, clone := lend(t)
	ran := filepath.Join(t.TempDir(), "ran")
	git(t, clone, "config", "core.alternateRefsCommand", "touch '"+ran+"'; :")
	if path, err := CommittedMatch(filepath.Join(clone, ".git"), patterns(t, "*.crt")); err != nil || path == "" {
		t.Errorf("found %q, %v", path, err)
	}
	if _, err := os.Stat(ran); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the repository's command ran: %v", err)
	}
}

func TestTheCopyForAnAskHoldsNothingOfALendersOtherBranches(t *testing.T) {
	home, lender, clone := lend(t)
	p, err := Find(clone, home)
	if err != nil {
		t.Fatal(err)
	}
	v, err := LookUnder(*p, filepath.Join(clone, ".peerrobots"), Rules{Patterns: patterns(t, "*.crt"), Lenders: []string{lender}})
	if err != nil || !v.HistoryClosed() {
		t.Fatalf("the history is open: %+v, %v", v, err)
	}
	dst := filepath.Join(home, "history.git")
	if err := v.CopyHistory(context.Background(), dst); err != nil {
		t.Fatal(err)
	}
	if got, want := inCopy(t, dst, "rev-list", "--all"), runGit(t, clone, "rev-list", "--all"); got != want {
		t.Errorf("the copy holds %q, want %q", got, want)
	}
	if text := everything(t, dst); strings.Contains(text, "k.crt") {
		t.Errorf("the copy names the file: %s", text)
	}
}

func TestAHiddenFileInTheHistoryOfAFolderIsFound(t *testing.T) {
	home, lender, _ := lend(t)
	bare := filepath.Join(home, "stores", "deep", "bare.git")
	git(t, home, "clone", "-q", "--bare", lender, bare)
	plain := filepath.Join(home, "plain")
	put(t, plain, "x/HEAD", "")
	for dir, want := range map[string]string{lender: "keys/k.crt", filepath.Join(home, "stores"): "keys/k.crt", filepath.Join(bare, "objects"): "keys/k.crt", plain: ""} {
		if path, err := CommittedUnder(dir, nil, patterns(t, "*.crt")); err != nil || path != want {
			t.Errorf("%s: %q, %v, want %q", dir, path, err, want)
		}
	}
	if path, err := CommittedUnder(lender, []string{filepath.Join(lender, "keys")}, nil); err != nil || path == "" {
		t.Errorf("a path gave %q, %v", path, err)
	}
}
