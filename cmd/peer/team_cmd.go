package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/team"
)

type teamCheckOutput struct {
	Kind string     `json:"kind"`
	Team *team.Team `json:"team"`
	Fits []teamFit  `json:"fits"`
	Runs bool       `json:"runs"`
}

type teamFit struct {
	Member string `json:"member"`
	Role   string `json:"role"`
	roleFit
}

func runTeam(args []string, stdout, stderr *os.File) int {
	fail := func(err error) int {
		reportCLIError(stderr, "team", "", err)
		return exitUsage
	}
	jsonOut, devBuild := false, false
	var words []string
	for i, arg := range args {
		switch {
		case arg == "--":
			words = append(words, args[i+1:]...)
		case arg == "-h" || arg == "--help":
			verbUsage(stdout, "team")
			return exitOK
		case arg == "--json":
			jsonOut = true
		case arg == "--dev-build":
			devBuild = true
		case strings.HasPrefix(arg, "-"):
			return fail(fmt.Errorf("unknown flag %s", arg))
		default:
			words = append(words, arg)
		}
		if arg == "--" {
			break
		}
	}
	if len(words) == 0 || (words[0] != "run" && words[0] != "check") {
		return fail(errors.New("use check or run"))
	}
	verb, words := words[0], words[1:]
	if verb == "check" && len(words) != 1 {
		return fail(errors.New("peer team check takes one name"))
	}
	if verb == "run" && (len(words) != 2 || strings.TrimSpace(words[1]) == "") {
		return fail(errors.New(`peer team run takes a name and a goal: peer team run <name> "<goal>"`))
	}
	dir, err := role.Dir(os.Getenv)
	if err != nil {
		return fail(err)
	}
	t, err := team.Load(dir, words[0])
	if err != nil {
		return fail(err)
	}
	policy, err := role.LoadPolicy(dir)
	if err != nil {
		return fail(err)
	}
	allowed, err := role.LoadAllowed(dir)
	if err != nil {
		return fail(err)
	}
	caller, err := role.CallerFrom(os.Getenv)
	if err != nil {
		return fail(err)
	}
	fits, runs, err := teamFits(dir, t, policy, caller.Limits, allowed)
	if err != nil {
		return fail(err)
	}
	if verb == "check" || !runs {
		if jsonOut {
			json.NewEncoder(stdout).Encode(teamCheckOutput{Kind: "team_check", Team: t, Fits: fits, Runs: runs})
		} else {
			w := io.Writer(stdout)
			if verb == "run" {
				w = stderr
				fmt.Fprintf(w, "peer team run: %s cannot run here; nothing was started\n", t.Name)
			}
			writeTeamFits(w, fits)
		}
		if !runs {
			return exitRefused
		}
		return exitOK
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	runner := &teamRunner{devBuild: devBuild, limits: caller.Limits, exec: runTeamCLI}
	report := team.Execute(ctx, t, words[1], runner, func(s team.Step) { writeTeamStep(stderr, t.Starts, s) })
	if jsonOut {
		json.NewEncoder(stdout).Encode(report)
	} else {
		fmt.Fprintln(stdout, seatText(stdout, report.Summary))
		fmt.Fprintf(stderr, "peer team: %s, %d of %d starts used\n", strings.ReplaceAll(report.Outcome, "_", " "), report.Used, report.Starts)
	}
	if report.Outcome != team.Done {
		return exitProviderFailed
	}
	return exitOK
}

func teamFits(dir string, t *team.Team, policy, caller role.Limits, allowed role.Allowed) (fits []teamFit, runs bool, err error) {
	runs = true
	for _, m := range t.All() {
		r, err := role.Load(dir, m.Role)
		if err != nil {
			return nil, false, fmt.Errorf("%s: %w", m.Name, err)
		}
		fit := teamFit{Member: m.Name, Role: m.Role, roleFit: fitRole(r, policy, caller, allowed, m.Run, m.Seat)}
		runs = runs && fit.Runs
		fits = append(fits, fit)
	}
	return fits, runs, nil
}

func writeTeamFits(w io.Writer, fits []teamFit) {
	for _, f := range fits {
		outcome := "runs"
		if !f.Runs {
			outcome = "refused: " + f.Reason
		}
		fmt.Fprintf(w, "%-12s %-5s %-8s %-12s %s\n", f.Member, f.Verb, f.Seat, f.Role, outcome)
	}
}

func writeTeamStep(w io.Writer, starts int, s team.Step) {
	switch {
	case s.Refused != "":
		fmt.Fprintf(w, "peer team: %s not started: %s\n", fileName(s.Label), fileName(s.Refused))
	case s.Problem != "":
		fmt.Fprintf(w, "peer team: %d/%d %s failed %s: %s\n", s.Start, starts, fileName(s.Label), s.ID, fileName(s.Problem))
	default:
		fmt.Fprintf(w, "peer team: %d/%d %s finished %s\n", s.Start, starts, fileName(s.Label), s.ID)
	}
}

type teamRunner struct {
	devBuild bool
	limits   role.Limits
	lead     string
	exec     func(ctx context.Context, env []string, stdin string, args ...string) (stdout, stderr string, err error)
}

func (r *teamRunner) Start(ctx context.Context, m team.Member, request, review string) team.Run {
	if m.Run == "hire" {
		return r.hire(ctx, m, request)
	}
	args := []string{"ask", m.Seat, "--role", m.Role, "--json"}
	if review != "" {
		args = append(args, "--review", review)
	}
	run := r.read(ctx, request, append(args, "-")...)
	if m.Name == team.LeadName {
		r.lead = run.ID
	}
	return run
}

func (r *teamRunner) Continue(ctx context.Context, _ team.Member, id, message string) team.Run {
	run := r.read(ctx, message, "nudge", id, "--json", "-")
	if run.ID == "" {
		run.ID = id
	}
	return run
}

func (r *teamRunner) hire(ctx context.Context, m team.Member, request string) team.Run {
	args := []string{"hire", m.Seat, "--role", m.Role, "--detach"}
	if r.devBuild {
		args = append(args, "--dev-build")
	}
	out, diag, err := r.exec(ctx, r.env(), request, append(args, "-")...)
	id := strings.TrimSpace(out)
	if err != nil || !strings.HasPrefix(id, "eng_") {
		return team.Run{Problem: firstLine(diag, err)}
	}
	if _, diag, err := r.exec(ctx, r.env(), "", "wait", id); err != nil {
		return team.Run{ID: id, Problem: firstLine(diag, err)}
	}
	run := r.read(ctx, "", "result", id, "--json")
	run.ID = id
	if row, err := registry.Load(registryRootFromEnv(os.Getenv), id); err != nil || run.Head == row.BaseCommit {
		run.Head = ""
	} else {
		run.Base = row.BaseCommit
	}
	return run
}

func (r *teamRunner) env() []string {
	env := os.Environ()
	if r.lead == "" {
		return env
	}
	limits := r.limits
	if limits == nil {
		limits = role.Limits{}
		for _, name := range role.LimitNames() {
			words := role.LimitWords(name)
			limits[name] = words[len(words)-1]
		}
	}
	return append(env, role.Caller{ID: r.lead, Limits: limits}.Env()...)
}

func (r *teamRunner) read(ctx context.Context, stdin string, args ...string) team.Run {
	out, diag, err := r.exec(ctx, r.env(), stdin, args...)
	var got struct {
		ID      string `json:"engagement_id"`
		Text    string `json:"response_text"`
		Status  string `json:"status"`
		Capture string `json:"worktree_capture_sha"`
		Error   *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(out), &got) != nil {
		return team.Run{Problem: firstLine(diag, err)}
	}
	run := team.Run{ID: got.ID, Text: got.Text, Head: got.Capture}
	switch {
	case got.Error != nil && got.Error.Message != "":
		run.Problem = got.Error.Message
	case err != nil:
		run.Problem = firstLine(diag, err)
	case got.Status != string(envelope.StatusSuccess):
		run.Problem = "turn did not succeed (" + got.Status + ")"
	case strings.TrimSpace(got.Text) == "":
		run.Problem = "it ended with no answer (" + got.Status + ")"
	}
	return run
}

func firstLine(diag string, err error) string {
	line, _, _ := strings.Cut(strings.TrimSpace(diag), "\n")
	if line == "" && err != nil {
		line = err.Error()
	}
	if line == "" {
		line = "peer gave no answer"
	}
	return line
}

func runTeamCLI(ctx context.Context, env []string, stdin string, args ...string) (string, string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", "", err
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Env, cmd.Stdin = env, strings.NewReader(stdin)
	var out, diag bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &diag
	cmd.WaitDelay = 5 * time.Second
	err = cmd.Run()
	return out.String(), diag.String(), err
}
