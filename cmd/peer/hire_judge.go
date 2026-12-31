package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/gate"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

const hireJudgeEnv = "PEER_HIRE_JUDGE"

const agentJudgeBytes = maxComposedRequestBytes - 8<<10

var errNoJudge = errors.New("--judge requires an agent, such as codex or claude@opus")

func extractJudgeFlag(args []string) (judge string, rest []string, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			return judge, append(rest, args[i:]...), nil
		case arg == "--judge":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return "", nil, errNoJudge
			}
			i++
			judge = args[i]
		case strings.HasPrefix(arg, "--judge="):
			judge = strings.TrimPrefix(arg, "--judge=")
			if strings.TrimSpace(judge) == "" {
				return "", nil, errNoJudge
			}
		default:
			rest = append(rest, arg)
		}
	}
	return judge, rest, nil
}

func chooseHireJudge(flag string, voices int, getenv func(string) string, stderr io.Writer) (*engage.HireJudge, error) {
	if voices < 2 {
		if flag != "" {
			return nil, errors.New("--judge picks between attempts, so it needs --voices 2 or more")
		}
		return nil, nil
	}
	raw, from := flag, "--judge"
	if raw == "" {
		raw, from = strings.TrimSpace(getenv(hireJudgeEnv)), hireJudgeEnv
	}
	if raw == "" {
		return &engage.HireJudge{Seat: engage.DefaultHireJudge}, nil
	}
	spec, err := parseSeatModel(from, raw)
	if err != nil {
		return nil, err
	}
	if spec.Seat == engage.DefaultHireJudge {
		return &engage.HireJudge{Seat: spec.Seat, Model: spec.Model}, nil
	}
	launcher, model, effort, err := resolveAskLauncher(spec.Seat, spec.Model, "", getenv, stderr)
	if err == nil {
		err = engage.CheckAsk(agentJudgeAsk(engage.HireOptions{}, model, effort, "judge"), launcher)
	}
	if err != nil {
		return nil, fmt.Errorf("%s %s can't be used: %s", from, raw, cliErrorMessage("", err))
	}
	return &engage.HireJudge{Seat: string(launcher.Seat()), Model: model}, nil
}

// savedHireJudge is the judge the hire was started with, whichever process
// ends up asking it. One that can't be read must not turn into the default,
// because that would send the code to a provider nobody chose.
func savedHireJudge(row *registry.Row, opts engage.HireOptions, getenv func(string) string) gate.Judge {
	id := row.EngagementID
	if row.ParentEngagementID != nil {
		id = *row.ParentEngagementID
	}
	saved, err := engage.LoadHireJudge(opts.RegistryRoot, id)
	if err != nil {
		return noJudge{err}
	}
	if saved.Seat == engage.DefaultHireJudge {
		return gate.ClaudeJudge{Model: saved.Model}
	}
	return agentJudge{seat: saved.Seat, model: saved.Model, opts: opts, getenv: getenv}
}

type noJudge struct{ err error }

func (j noJudge) Judge(context.Context, []gate.Candidate) (int, string, error) { return 0, "", j.err }

type agentJudge struct {
	seat, model string
	opts        engage.HireOptions
	getenv      func(string) string
}

func (agentJudge) Source() string { return gate.SourceAgent }

func (agentJudge) Read(cs []gate.Candidate) string {
	_, read := gate.Prompt(cs, agentJudgeBytes)
	return read
}

func agentJudgeAsk(opts engage.HireOptions, model, effort, prompt string) engage.AskOptions {
	return engage.AskOptions{
		Source:          opts.Source,
		Request:         prompt,
		ModelRequested:  model,
		EffortRequested: effort,
		FenceRequest:    engage.DefaultAskRequest(),
		RegistryRoot:    opts.RegistryRoot,
		BlobRoot:        opts.BlobRoot,
		EnvelopeRoot:    opts.EnvelopeRoot,
		LogDir:          opts.LogDir,
		SessionID:       opts.SessionID,
		RunID:           opts.RunID,
		Stderr:          opts.Stderr,
	}
}

func (j agentJudge) Judge(ctx context.Context, cs []gate.Candidate) (int, string, error) {
	launcher, model, effort, err := resolveAskLauncher(j.seat, j.model, "", j.getenv, j.opts.Stderr)
	if err != nil {
		return 0, "", fmt.Errorf("%s judge: %w", j.seat, err)
	}
	prompt, _ := gate.Prompt(cs, agentJudgeBytes)
	ask := agentJudgeAsk(j.opts, model, effort, prompt)
	ask.Seat, ask.ScratchRoot = string(launcher.Seat()), askScratchRoot(string(launcher.Seat()), j.getenv)
	ctx, cancel := context.WithTimeout(ctx, gate.JudgeTimeout)
	defer cancel()
	result, err := engage.Ask(ctx, ask, launcher)
	if err != nil {
		return 0, "", fmt.Errorf("%s judge: %w", j.seat, err)
	}
	env := result.Envelope
	if env == nil || env.Status != envelope.StatusSuccess || env.Response == nil {
		why := "it gave no answer"
		if env != nil && env.Error != nil {
			why = env.Error.Code + ": " + env.Error.Message
		}
		return 0, "", fmt.Errorf("%s judge %s: %s", j.seat, result.EngagementID, why)
	}
	answer, err := blob.ReadResponse(j.opts.BlobRoot, env.Response.SHA256, env.Response.BlobPath)
	if err != nil {
		return 0, "", fmt.Errorf("%s judge %s: %w", j.seat, result.EngagementID, err)
	}
	winner, reasoning, err := gate.ParseAnswer(string(answer))
	if err != nil {
		return 0, "", fmt.Errorf("%s judge %s: %w", j.seat, result.EngagementID, err)
	}
	if _, err := ackOne(j.opts.RegistryRoot, result.EngagementID, nowUTC(), env.Turn, false, true); err != nil {
		fmt.Fprintf(j.opts.Stderr, "peer: warning: could not mark the judge's answer %s as seen: %v\n", result.EngagementID, err)
	}
	return winner, reasoning, nil
}
