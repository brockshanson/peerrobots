//go:build !windows

package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/gate"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type askedJudge struct {
	finishingLauncher
	answer, model, request string
}

func (j *askedJudge) Invoke(ctx context.Context, e *driver.Engagement, request string) (*envelope.Envelope, error) {
	j.request = request
	env, err := j.finishingLauncher.Invoke(ctx, e, request)
	if err == nil {
		err = os.WriteFile(filepath.Join(*e.Workdir, e.EngagementID+".result"), []byte(j.answer), 0o600)
	}
	return env, err
}

// judgedHire fails the test if anything starts claude.
func judgedHire(t *testing.T) (worker *finishingLauncher, judge *askedJudge, run func(args ...string) (int, string, string)) {
	t.Helper()
	briefHarness(t, true, "local change")
	worker, judge = &finishingLauncher{}, &askedJudge{answer: `Attempt one is right. {"winner_index": 1, "reasoning": "it handles empty input"}`}
	resolveHireLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return worker, model, effort, nil
	}
	fallback := resolveAskLauncher
	resolveAskLauncher = func(seat, model, effort string, getenv func(string) string, w io.Writer) (driver.Launcher, string, string, error) {
		if seat != "codex" {
			return fallback(seat, model, effort, getenv, w)
		}
		judge.model = model
		return judge, model, effort, nil
	}
	bin := t.TempDir()
	started := filepath.Join(bin, "started")
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\ntouch '"+started+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(hireJudgeEnv, "")
	hireWorkersHere(t)
	t.Cleanup(func() {
		if _, err := os.Stat(started); err == nil {
			t.Error("claude was started, and nobody chose it")
		}
	})
	return worker, judge, func(args ...string) (int, string, string) {
		t.Helper()
		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		code := runHire(append([]string{"codex", "local change"}, args...), stdout, stderr)
		return code, readFile(t, stdout.Name()), readFile(t, stderr.Name())
	}
}

func hireParents(t *testing.T) []*registry.Row {
	t.Helper()
	root := os.Getenv("PEER_REGISTRY_ROOT")
	files, err := filepath.Glob(filepath.Join(root, "eng_*.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parents []*registry.Row
	for _, file := range files {
		row, err := registry.Load(root, strings.TrimSuffix(filepath.Base(file), ".json"))
		if err == nil && row.Verb == "hire" && len(row.VoiceEngagementIDs) > 0 {
			parents = append(parents, row)
		}
	}
	return parents
}

func TestHireJudge_TheChosenAgentReadsTheCodeAndPicks(t *testing.T) {
	for name, choose := range map[string]func(*testing.T) []string{
		"flag":     func(*testing.T) []string { return []string{"--judge", "codex@judge-model"} },
		"variable": func(t *testing.T) []string { t.Setenv(hireJudgeEnv, "codex@judge-model"); return nil },
		"flag over setting": func(t *testing.T) []string {
			t.Setenv(hireJudgeEnv, "claude")
			return []string{"--judge=codex@judge-model"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			worker, judge, run := judgedHire(t)
			code, _, diag := run(append([]string{"--voices", "2"}, choose(t)...)...)
			if code != exitOK || len(worker.ids) != 2 || judge.model != "judge-model" {
				t.Fatalf("exit=%d attempts=%v judge model=%q\n%s", code, worker.ids, judge.model, diag)
			}
			parents := hireParents(t)
			if len(parents) != 1 || parents[0].WinnerEngagementID == nil || parents[0].GateSource == nil {
				t.Fatalf("want one decided hire, got %+v", parents)
			}
			parent := parents[0]
			if *parent.WinnerEngagementID != worker.ids[1] || *parent.GateSource != gate.SourceAgent {
				t.Fatalf("winner=%s source=%s", *parent.WinnerEngagementID, *parent.GateSource)
			}
			if !strings.Contains(judge.request, "local change") || strings.Count(judge.request, "code changes ---") != 2 {
				t.Fatalf("the judge was not shown the brief and both changes:\n%s", judge.request)
			}
			if !strings.Contains(diag, "peer: hire "+parent.EngagementID+"\n") || !strings.Contains(diag, "it handles empty input") {
				t.Fatalf("no single id, or no reason, in:\n%s", diag)
			}
			saved, err := engage.LoadHireJudge(os.Getenv("PEER_REGISTRY_ROOT"), parent.EngagementID)
			if err != nil {
				t.Fatal(err)
			}
			source := gate.SourceAgent
			by := pickedBy(engage.HireOptions{RegistryRoot: os.Getenv("PEER_REGISTRY_ROOT")}, parent.EngagementID, &source)
			if saved.Seat != "codex" || by != "Codex (judge-model), which read the code changes: it handles empty input" {
				t.Fatalf("saved=%+v shown=%q", saved, by)
			}
		})
	}
}

func TestHireJudge_AnUnusableChoiceStartsNothing(t *testing.T) {
	for name, args := range map[string][]string{
		"one attempt":   {"--judge", "codex"},
		"unknown agent": {"--voices", "2", "--judge", "nobody"},
		"no value":      {"--voices", "2", "--judge"},
		"empty value":   {"--voices", "2", "--judge="},
		"empty model":   {"--voices", "2", "--judge", "codex@"},
	} {
		t.Run(name, func(t *testing.T) {
			worker, _, run := judgedHire(t)
			if code, _, diag := run(args...); code != exitUsage || !strings.Contains(diag, "judge") {
				t.Fatalf("exit=%d\n%s", code, diag)
			}
			if len(worker.ids) != 0 || len(hireParents(t)) != 0 {
				t.Fatal("a hire started")
			}
		})
	}
}

func TestHireJudge_AFailedChoiceIsNotReplacedByClaude(t *testing.T) {
	_, judge, run := judgedHire(t)
	judge.answer = "I can't decide."
	code, _, diag := run("--voices", "2", "--judge", "codex")
	if code != exitTransactionError || !strings.Contains(diag, "codex judge") {
		t.Fatalf("exit=%d\n%s", code, diag)
	}
	if parents := hireParents(t); len(parents) != 1 || parents[0].WinnerEngagementID != nil {
		t.Fatalf("a winner was recorded without a verdict: %+v", parents)
	}
}

func TestResultSaysWhyAJudgeWithoutALogFailed(t *testing.T) {
	_, judge, run := judgedHire(t)
	judge.answer = "I can't decide."
	run("--voices", "2", "--judge", "codex")
	parents := hireParents(t)
	if len(parents) != 1 {
		t.Fatalf("%d hires", len(parents))
	}
	logs, err := filepath.Glob(filepath.Join(os.Getenv("PEER_ENVELOPE_ROOT"), "*.stderr.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, log := range logs {
		if err := os.Remove(log); err != nil {
			t.Fatal(err)
		}
	}
	if code, _, diag := resultRun(t, parents[0].EngagementID); code != exitTransactionError || !strings.Contains(diag, "codex judge") {
		t.Errorf("exit=%d\n%s", code, diag)
	}
}

func TestHireVoices_ALostWorkerDoesNotHoldTheOthers(t *testing.T) {
	worker, _, run := judgedHire(t)
	here, grace, starts := startHireWorkerProcess, hireElectionGrace, 0
	hireElectionGrace = 0
	t.Cleanup(func() { hireElectionGrace = grace })
	startHireWorkerProcess = func(cmd *exec.Cmd) error {
		if starts++; starts == 2 {
			return exec.ErrNotFound
		}
		return here(cmd)
	}
	code, _, diag := run("--voices", "2", "--judge", "codex")
	parents := hireParents(t)
	if len(worker.ids) != 1 || len(parents) != 1 || parents[0].WinnerEngagementID == nil || *parents[0].WinnerEngagementID != worker.ids[0] {
		t.Fatalf("exit=%d attempts=%v parents=%+v\n%s", code, worker.ids, parents, diag)
	}
}

func TestHireVoices_AWorkerThatDiesAtOnceIsNotWaitedFor(t *testing.T) {
	worker, _, run := judgedHire(t)
	here, starts := startHireWorkerProcess, 0
	startHireWorkerProcess = func(cmd *exec.Cmd) error {
		if starts++; starts == 1 {
			cmd.Path, cmd.Args = "/bin/sh", []string{"sh", "-c", "exit 1"}
			return cmd.Start()
		}
		return here(cmd)
	}
	ended := make(chan string, 1)
	go func() {
		_, _, diag := run("--voices", "2", "--judge", "codex")
		ended <- diag
	}()
	var diag string
	select {
	case diag = <-ended:
	case <-time.After(20 * time.Second):
		t.Fatal("still waiting for a worker that is gone")
	}
	parents := hireParents(t)
	if len(worker.ids) != 1 || len(parents) != 1 || parents[0].WinnerEngagementID == nil || *parents[0].WinnerEngagementID != worker.ids[0] {
		t.Fatalf("attempts=%v parents=%+v\n%s", worker.ids, parents, diag)
	}
}

func TestPlannedHire_RefusesAnotherJudgeInsteadOfUsingClaude(t *testing.T) {
	getenv := func(key string) string { return map[string]string{hireJudgeEnv: "codex"}[key] }
	if refusal := plannedJudgeRefusal("eng_x", 2, getenv); refusal == nil || !strings.Contains(refusal.Warnings[0], "PEER_HIRE_JUDGE asks for codex") {
		t.Fatalf("refusal=%+v", refusal)
	}
	if plannedJudgeRefusal("eng_x", 1, getenv) != nil || plannedJudgeRefusal("eng_x", 2, func(string) string { return "claude" }) != nil {
		t.Fatal("refused a hire that no other agent would judge")
	}
}

func TestPickHere_AsksTheChosenJudge(t *testing.T) {
	briefHarness(t, true, "local change")
	opts := engage.HireOptions{RegistryRoot: os.Getenv("PEER_REGISTRY_ROOT"), LogDir: t.TempDir()}
	row := statusTestRow("eng_01m30pickherefamily00001", registry.StateIdle)
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(filepath.Dir(opts.RegistryRoot), "hire-judge")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, row.EngagementID+".json"), []byte(`{"seat":"codex","model":"m"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	finish := finishParentHire
	t.Cleanup(func() { finishParentHire = finish })
	var got gate.Judge
	finishParentHire = func(_ context.Context, opts engage.HireOptions, _ *pevent.Writer, _ string) (*engage.HireResult, error) {
		got = opts.Judge
		return nil, nil
	}
	if err := pickHere(opts, row.EngagementID); err != nil {
		t.Fatal(err)
	}
	if judge, ok := got.(agentJudge); !ok || judge.seat != "codex" || judge.model != "m" {
		t.Fatalf("judge = %#v", got)
	}
}
