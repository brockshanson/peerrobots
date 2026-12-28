package engage

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type borrowingLauncher struct {
	*readLimitLauncher
	find   func() (driver.SearchHelper, error)
	helper driver.SearchHelper
	answer string
	id     string
	err    error
}

func (l *borrowingLauncher) BorrowSearch(find func() (driver.SearchHelper, error)) { l.find = find }

func (l *borrowingLauncher) CanSearchWeb() bool { return l.SearchWeb() }

func (l *borrowingLauncher) SearchWeb() bool {
	helper, err := l.find()
	l.helper, l.web = helper, err == nil
	return l.web
}

func (l *borrowingLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	l.answer, l.id, l.err = l.helper.Search(ctx, "newest Go?")
	return l.readLimitLauncher.Invoke(ctx, e, brief)
}

func searchSeatsFor(t *testing.T, gemini, codex func() (driver.Launcher, error)) {
	t.Helper()
	home, prev := t.TempDir(), openSearchSeat
	for _, name := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "APPDATA"} {
		t.Setenv(name, home)
	}
	t.Cleanup(func() { openSearchSeat = prev })
	openSearchSeat = func(name string) (driver.Launcher, string, string, error) {
		open := codex
		if name == "gemini" {
			open = gemini
		}
		l, err := open()
		return l, "", "", err
	}
}

func TestGeminiSearchesFirstThenCodex(t *testing.T) {
	works := func() (driver.Launcher, error) { return webLauncher(t, true), nil }
	missing := func() (driver.Launcher, error) { return nil, errors.New("not installed") }
	signedOut := func() (driver.Launcher, error) {
		l := webLauncher(t, true)
		l.preflightErr = errors.New("signed out")
		return l, nil
	}
	noSearch := func() (driver.Launcher, error) { return webLauncher(t, false), nil }
	for _, tc := range []struct {
		name          string
		gemini, codex func() (driver.Launcher, error)
		want          string
		reasons       []string
	}{
		{"both", works, works, "gemini", nil}, {"gemini missing", missing, works, "codex", nil},
		{"gemini signed out", signedOut, works, "codex", nil}, {"gemini cannot search", noSearch, works, "codex", nil},
		{"neither", missing, signedOut, "", []string{"gemini: not installed", "codex: signed out"}},
	} {
		searchSeatsFor(t, tc.gemini, tc.codex)
		helper, err := findSearcher()
		if helper.Seat != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("%s: %q %v", tc.name, helper.Seat, err)
		}
		for _, reason := range tc.reasons {
			if err == nil || !strings.Contains(err.Error(), reason) {
				t.Errorf("%s: %v does not say %q", tc.name, err, reason)
			}
		}
	}
}

func TestABorrowedSearchIsAnAskOfItsOwn(t *testing.T) {
	opts := testOpts(t, "private brief")
	opts.Seat = "copilot"
	opts.Role = testRole(t, webLimits, "")
	var last *readLimitLauncher
	searchSeatsFor(t, func() (driver.Launcher, error) {
		last = webLauncher(t, true)
		last.seat = "gemini"
		last.artifactContent = []byte("Go 1.99")
		return last, nil
	}, func() (driver.Launcher, error) { return nil, errors.New("not needed") })
	asker := &borrowingLauncher{readLimitLauncher: webLauncher(t, true)}
	asker.seat = "copilot"
	result, err := Ask(context.Background(), opts, asker)
	if err != nil || asker.err != nil || asker.answer != "Go 1.99" {
		t.Fatalf("answer %q: %v, %v", asker.answer, asker.err, err)
	}
	if strings.Contains(last.capturedBrief, "private brief") || !strings.Contains(last.capturedBrief, "newest Go?") {
		t.Errorf("the searching seat was sent %q", last.capturedBrief)
	}
	files, err := filepath.Glob(filepath.Join(opts.RegistryRoot, "eng_*.json"))
	files = slices.DeleteFunc(files, func(f string) bool { return strings.Contains(f, result.EngagementID) })
	if err != nil || len(files) != 1 {
		t.Fatalf("%v: %v", files, err)
	}
	row, err := registry.Load(opts.RegistryRoot, strings.TrimSuffix(filepath.Base(files[0]), ".json"))
	if err != nil {
		t.Fatal(err)
	}
	if row.Seat != "gemini" || row.Role == nil || row.Role.Name != searchRole || row.ReadLimit != "worktree" || row.SecretsLimit != "none" || !row.WebSearch || row.HarvestedAt == nil {
		t.Errorf("the search was recorded as %+v", row)
	}
}
