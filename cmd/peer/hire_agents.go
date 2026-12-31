package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

func parseHireAgents(raw string, voices int, model, effort string) ([]engage.HireAgent, error) {
	parts := strings.Split(raw, ",")
	several := len(parts) > 1
	switch {
	case several && voices > 1:
		return nil, errors.New("with several agents, each name is one attempt; leave out --voices, and repeat a name for more: codex,codex,gemini")
	case several && model != "":
		return nil, errors.New("with several agents, name the model on each: codex@<model>,gemini")
	case len(parts) > engage.MaxHireAgents:
		return nil, fmt.Errorf("a hire compares at most %d attempts, got %d agents", engage.MaxHireAgents, len(parts))
	}
	agents := make([]engage.HireAgent, 0, len(parts))
	for _, part := range parts {
		spec, err := parseSeatModel("agent", part)
		if err != nil {
			return nil, err
		}
		if spec.Model != "" && model != "" {
			return nil, fmt.Errorf("agent %q already names a model; leave out --model", part)
		}
		agent := engage.HireAgent{Seat: spec.Seat, ModelRequested: spec.Model, EffortRequested: effort}
		if model != "" {
			agent.ModelRequested = model
		}
		if several && spec.Seat != "codex" {
			agent.EffortRequested = ""
		}
		agents = append(agents, agent)
	}
	if several && effort != "" && !slices.ContainsFunc(agents, func(a engage.HireAgent) bool { return a.Seat == "codex" }) {
		return nil, errors.New("--effort is for codex, and this hire has no codex")
	}
	return agents, nil
}

func resolveHireAgents(who []engage.HireAgent, r *role.Role, getenv func(string) string, stderr io.Writer) ([]engage.HireAgent, error) {
	agents := slices.Clone(who)
	for i, a := range agents {
		launcher, model, effort, err := resolveRoleLauncher(resolveHireLauncher, r, a.Seat, a.ModelRequested, a.EffortRequested, getenv, stderr)
		if err != nil {
			return nil, err
		}
		agents[i].Launcher, agents[i].ModelRequested, agents[i].EffortRequested = launcher, model, effort
	}
	return agents, nil
}

func hireAgentNames(agents []engage.HireAgent) string {
	names := make([]string, len(agents))
	for i, a := range agents {
		names[i] = a.Seat
	}
	return strings.Join(names, ",")
}

func reportHireError(stdout, stderr *os.File, err error) int {
	if code, ok := reportRoleError(stdout, stderr, "hire", false, "", err); ok {
		return code
	}
	var unavailable *engage.HireAgentUnavailableError
	if errors.As(err, &unavailable) {
		reportCLIError(stderr, "hire", "nothing was started, because one agent can't be hired here", unavailable.Err)
		return exitRefused
	}
	reportCLIError(stderr, "hire", "hire transaction failed", err)
	return exitTransactionError
}
