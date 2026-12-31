package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type landAsk struct {
	id, repo, base, tip string
	applied             []string
	refuse              error
}

func newLandAsk(t *testing.T, terminal bool, answer string) *landAsk {
	t.Helper()
	repo := t.TempDir()
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(text string) {
		if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", ".")
		git("commit", "-qm", "change")
	}
	git("init", "-qb", "main")
	trustedProject(t, repo)
	write("old line\n")
	l := &landAsk{id: "eng_01m30landaskfamilyrow0001", repo: repo, base: git("rev-parse", "HEAD")}
	write("new line\u202e\n")
	l.tip = git("rev-parse", "HEAD")

	root := filepath.Join(t.TempDir(), "registry")
	t.Setenv("PEER_REGISTRY_ROOT", root)
	row := statusTestRow(l.id, registry.StateIdle)
	row.Verb = "hire"
	if err := registry.Create(root, row); err != nil {
		t.Fatal(err)
	}
	stdin := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(stdin, []byte(answer), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(stdin)
	if err != nil {
		t.Fatal(err)
	}
	oldIn, oldTerminal, oldPreview, oldApply, oldLoad := landStdin, isTerminal, previewHireLand, applyHireLand, loadHireLandPreview
	t.Cleanup(func() {
		in.Close()
		landStdin, isTerminal, previewHireLand, applyHireLand, loadHireLandPreview = oldIn, oldTerminal, oldPreview, oldApply, oldLoad
	})
	landStdin, isTerminal = in, func(*os.File) bool { return terminal }
	previewHireLand = func(context.Context, engage.HireOptions, string, engage.HireLandOptions) (*engage.HireLandPreview, error) {
		if l.refuse != nil {
			return nil, l.refuse
		}
		return &engage.HireLandPreview{PreviewID: "lnd_shown", FamilyEngagementID: l.id, VoiceEngagementID: l.id, RepositoryRoot: repo, BaseRef: "refs/heads/main", BaseOID: l.base, VoiceOID: l.tip, Diffstat: engage.HarvestDiffstat{Files: 1, Insertions: 1, Deletions: 1}}, nil
	}
	loadHireLandPreview = func(opts engage.HireOptions, id string) (*engage.HireLandPreview, error) {
		preview, err := previewHireLand(context.Background(), opts, id, engage.HireLandOptions{})
		return preview, err
	}
	applyHireLand = func(_ context.Context, _ engage.HireOptions, _, preview string, _ engage.HireLandOptions) (*engage.HireLandReceipt, error) {
		l.applied = append(l.applied, preview)
		return &engage.HireLandReceipt{PreviewID: preview, VoiceEngagementID: l.id, BaseRef: "refs/heads/main", BaseOIDBefore: l.base, BaseOIDAfter: l.tip, Bead: engage.HireLandBead{Status: "none"}}, nil
	}
	return l
}

func (l *landAsk) run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	code := runHireLand(append([]string{l.id}, args...), stdout, stderr)
	return code, readFile(t, stdout.Name()), readFile(t, stderr.Name())
}

func TestHireLandAsk_AppliesOnlyThePreviewItShowed(t *testing.T) {
	for answer, want := range map[string]int{"y\n": exitOK, "YES\n": exitOK, "n\n": exitRefused, "\n": exitRefused, "yep\n": exitRefused, "y": exitRefused, "": exitRefused} {
		l := newLandAsk(t, true, answer)
		code, out, diag := l.run(t)
		if code != want || (len(l.applied) == 1) != (want == exitOK) {
			t.Fatalf("answer %q: exit=%d applied=%v\n%s%s", answer, code, l.applied, out, diag)
		}
		if want == exitOK && l.applied[0] != "lnd_shown" {
			t.Fatalf("applied %v, not the preview it showed", l.applied)
		}
		diff, question := strings.Index(out, "+new line"), strings.Index(out, "Land this on main? [y/N]")
		if diff < 0 || question < diff {
			t.Fatalf("answer %q: asked before it showed the diff:\n%s", answer, out)
		}
		if strings.Contains(out, "\u202e") || !strings.Contains(out, "hidden") {
			t.Fatalf("a text-direction character reached the terminal, or nothing said so:\n%q", out)
		}
	}
}

func TestHireLandAsk_NeverAsksAPipeOrAJSONCaller(t *testing.T) {
	l := newLandAsk(t, false, "y\n")
	if code, _, diag := l.run(t); code != exitUsage || !strings.Contains(diag, "--preview") {
		t.Fatalf("pipe: exit=%d %s", code, diag)
	}
	l2 := newLandAsk(t, true, "y\n")
	if code, out, _ := l2.run(t, "--json"); code != exitUsage || !strings.Contains(out, "usage_error") {
		t.Fatalf("json: exit=%d %s", code, out)
	}
	if len(l.applied)+len(l2.applied) != 0 {
		t.Fatal("landed without asking")
	}
}

func TestHireLandAsk_AMovedBranchGetsAMergeCommand(t *testing.T) {
	l := newLandAsk(t, true, "y\n")
	l.refuse = &engage.HireLandRefusal{Code: engage.LandBaseMoved, Message: "moved", MergeBranch: "hire/codex-x"}
	code, _, diag := l.run(t)
	if code != exitRefused || len(l.applied) != 0 || !strings.Contains(diag, "git merge hire/codex-x") {
		t.Fatalf("exit=%d applied=%v %s", code, l.applied, diag)
	}
}

func TestHireLandAsk_AnEarlierLand(t *testing.T) {
	const earlier = "lnd_earlier"
	for _, tc := range []struct {
		name, answer string
		finished     bool
		exit, runs   int
		args         []string
	}{
		{"finished", "", true, exitOK, 1, nil},
		{"stopped partway, no", "n\n", false, exitRefused, 0, nil},
		{"stopped partway, yes", "y\n", false, exitOK, 1, nil},
		{"stopped partway, for another attempt", "y\n", false, exitRefused, 0, []string{"--voice", "eng_01m30landaskotherrow0001"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLandAsk(t, true, tc.answer)
			dir := filepath.Join(filepath.Dir(os.Getenv("PEER_REGISTRY_ROOT")), "hire-land")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "family-"+l.id+".claim"), []byte(earlier), 0o600); err != nil {
				t.Fatal(err)
			}
			other := statusTestRow("eng_01m30landaskotherrow0001", registry.StateIdle)
			other.Verb = "hire"
			if err := registry.Create(os.Getenv("PEER_REGISTRY_ROOT"), other); err != nil {
				t.Fatal(err)
			}
			if tc.finished {
				if err := os.WriteFile(filepath.Join(dir, earlier+".receipt.json"), []byte("{}"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			code, out, diag := l.run(t, tc.args...)
			if code != tc.exit || len(l.applied) != tc.runs || (tc.runs == 1 && l.applied[0] != earlier) {
				t.Fatalf("exit=%d applied=%v\n%s%s", code, l.applied, out, diag)
			}
			if strings.Contains(out, "Finish it?") != (strings.Contains(out, "+new line")) {
				t.Fatalf("asked to finish a land without showing its work:\n%s", out)
			}
			if tc.finished && (strings.Contains(out, "undo") || !strings.Contains(out, "already landed")) {
				t.Fatalf("a repeat offered an undo that could drop later commits:\n%s", out)
			}
		})
	}
}

func TestFirstLines(t *testing.T) {
	for _, tc := range []struct {
		in, shown string
		left      int
	}{{"", "", 0}, {"a\nb\n", "a\nb\n", 0}, {"a\nb\nc\n", "a\nb\n", 1}, {"a\nb\nc\nd", "a\nb\n", 2}, {"a\nb", "a\nb", 0}} {
		if shown, left := firstLines([]byte(tc.in), 2); string(shown) != tc.shown || left != tc.left {
			t.Errorf("firstLines(%q) = %q, %d", tc.in, shown, left)
		}
	}
}
