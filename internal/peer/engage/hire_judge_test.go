package engage

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/gate"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

// hireAttempts runs a family the way the CLI's workers do, one after another.
func hireAttempts(opts HireOptions, launcher driver.Launcher) (*HireResult, error) {
	ctx := context.Background()
	mint, err := MintHire(ctx, opts, launcher)
	if err != nil {
		return nil, err
	}
	for _, v := range mint.Voices {
		if v.Refused {
			continue
		}
		if _, err := ResumeHire(ctx, v.EngagementID, opts, launcher); err != nil {
			break
		}
	}
	return LoadParentHire(opts, mint.EngagementID)
}

type watchingJudge struct {
	seen   []gate.Candidate
	source string
}

func (j *watchingJudge) Judge(_ context.Context, cs []gate.Candidate) (int, string, error) {
	j.seen = cs
	return 1, "it handles the empty case", nil
}
func (j *watchingJudge) Source() string { return j.source }
func (j *watchingJudge) Read(cs []gate.Candidate) string {
	_, read := gate.Prompt(cs, 100<<10)
	return read
}

func TestTheJudgeSeesTheBriefAndEveryFinishedAttemptsChanges(t *testing.T) {
	repo := gitTestRepo(t)
	opts := testHireOpts(t, repo)
	opts.Voices, opts.JudgeChoice = 2, &HireJudge{Seat: "codex", Model: "m1"}
	judge := &watchingJudge{source: gate.SourceAgent}
	opts.Judge = judge
	result, err := hireAttempts(opts, freshLauncher{editingLauncher{&fakeLauncher{seat: "codex"}}, t})
	if err != nil {
		t.Fatal(err)
	}
	if len(judge.seen) != 2 {
		t.Fatalf("judge saw %+v", judge.seen)
	}
	for _, c := range judge.seen {
		if c.Brief != "do the thing" || !c.ChangesRead || c.ChangesCut || !strings.Contains(c.Changes, "diff --git") {
			t.Errorf("the judge got %+v", c)
		}
	}
	if d := result.GateDecision; d == nil || d.WinnerIndex != 1 || d.Source != gate.SourceAgent || d.Read != gate.ReadCode || d.Reasoning != "it handles the empty case" {
		t.Fatalf("decision = %+v", d)
	}
	parent, err := registry.Load(opts.RegistryRoot, result.ParentID)
	if err != nil || parent.EngagementSchemaVersion != registry.SchemaVersion {
		t.Fatalf("a row with the new judge word kept version %q: %v", parent.EngagementSchemaVersion, err)
	}
	saved, err := LoadHireJudge(opts.RegistryRoot, result.ParentID)
	if err != nil || saved.Seat != "codex" || saved.Model != "m1" {
		t.Fatalf("saved judge = %+v, %v", saved, err)
	}
	for _, v := range result.Voices {
		if _, err := os.Stat(v.Workdir); err != nil {
			t.Errorf("a folder was removed before landing: %v", err)
		}
	}
}

func TestAStoredJudgeThatCannotBeReadIsNeverReplacedByTheDefault(t *testing.T) {
	root := filepath.Join(t.TempDir(), "registry")
	if j, err := LoadHireJudge(root, "eng_x"); err != nil || j.Seat != DefaultHireJudge {
		t.Fatalf("no saved judge = %+v, %v", j, err)
	}
	if err := saveHireJudge(root, "eng_x", HireJudge{Seat: "gemini"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hireJudgePath(root, "eng_x"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if j, err := LoadHireJudge(root, "eng_x"); err == nil {
		t.Fatalf("a damaged choice became %+v", j)
	}
}

func TestAJudgesFailureIsKeptForWhoeverReadsTheResult(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	opts.Voices = 2
	opts.Judge = brokenJudge{}
	if _, err := hireAttempts(opts, freshLauncher{editingLauncher{&fakeLauncher{seat: "codex"}}, t}); err == nil || !strings.Contains(err.Error(), "claude is not installed") {
		t.Fatalf("err = %v", err)
	}
}

func TestTheCommitTitleIsTheBriefsFirstLine(t *testing.T) {
	long := strings.Repeat("word ", 30)
	for task, want := range map[string]string{
		"\n\n## Fix the parser\nmore": "Fix the parser",
		"Fix\x1b[31m it\u202e now":    "Fix[31m it now",
		long:                          strings.TrimSpace(strings.Repeat("word ", 13)) + "...",
		"  \n\t\n":                    "",
	} {
		if got := taskTitle(task); got != want {
			t.Errorf("%q gave %q, want %q", task, got, want)
		}
	}
}

func TestACapturedHireIsNamedAfterItsTask(t *testing.T) {
	repo := gitTestRepo(t)
	for _, voices := range []int{1, 2} {
		opts := testHireOpts(t, repo)
		opts.Voices, opts.Brief = voices, "Handle empty input\n\nDetails."
		launcher := freshLauncher{editingLauncher{&fakeLauncher{seat: "codex"}}, t}
		run := hireAttempts
		if voices == 1 {
			run = func(o HireOptions, l driver.Launcher) (*HireResult, error) { return Hire(context.Background(), o, l) }
		}
		result, err := run(opts, launcher)
		if err != nil {
			t.Fatal(err)
		}
		message, err := landGit(context.Background(), repo, "log", "-1", "--format=%B", result.Voices[0].Envelope.WorktreeCaptureSHA)
		if err != nil || !strings.HasPrefix(message, "Handle empty input\n\n") || !strings.Contains(message, result.Voices[0].EngagementID) {
			t.Fatalf("%d attempts: message %q, %v", voices, message, err)
		}
	}
}

func TestAHiresDiffShowsAMovedSubmodule(t *testing.T) {
	repo, ctx := gitTestRepo(t), context.Background()
	git := func(args ...string) string {
		out, err := landGit(ctx, repo, append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	from := git("rev-parse", "HEAD")
	git("config", "diff.ignoreSubmodules", "all")
	git("update-index", "--add", "--cacheinfo", "160000,"+from+",library")
	to := git("commit-tree", "-p", from, "-m", "move the submodule", git("write-tree"))
	if diff, _, err := readDiff(ctx, repo, from, to, 1<<20); err != nil || !strings.Contains(string(diff), "Subproject commit") {
		t.Fatalf("diff = %q, %v", diff, err)
	}
}
