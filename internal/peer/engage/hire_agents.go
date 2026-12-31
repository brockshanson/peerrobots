package engage

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

// MaxHireAgents is as many attempts as harvest and the judge can compare.
const MaxHireAgents = maxHarvestVoices

// HireAgent is who makes one attempt. When HireOptions.Agents is set, it decides
// Voices, Seat, the model and the effort.
type HireAgent struct {
	Seat            string
	ModelRequested  string
	EffortRequested string
	Launcher        driver.Launcher
	rules           launchRules
}

// HireAgentUnavailableError says which agent kept a hire of several from starting.
type HireAgentUnavailableError struct {
	Seat string
	Err  error
}

func (e *HireAgentUnavailableError) Error() string {
	return "nothing was started, because one agent can't be hired here: " + e.Err.Error()
}

func (e *HireAgentUnavailableError) Unwrap() error { return e.Err }

func (opts HireOptions) forAgent(i int, launcher driver.Launcher) (HireOptions, driver.Launcher) {
	if len(opts.Agents) == 0 {
		return opts, launcher
	}
	a := opts.Agents[i]
	opts.Seat, opts.ModelRequested, opts.EffortRequested, opts.rules = a.Seat, a.ModelRequested, a.EffortRequested, a.rules
	return opts, a.Launcher
}

func withAgents(opts HireOptions, launcher driver.Launcher) (HireOptions, driver.Launcher, error) {
	if len(opts.Agents) == 0 {
		return opts, launcher, nil
	}
	if opts.planned != nil {
		return opts, nil, errors.New("a planned hire takes one agent")
	}
	first := opts.Agents[0]
	names := []string{}
	model, effort := first.ModelRequested, first.EffortRequested
	for _, a := range opts.Agents {
		if a.Launcher == nil {
			return opts, nil, fmt.Errorf("no launcher for %s", a.Seat)
		}
		if !slices.Contains(names, a.Seat) {
			names = append(names, a.Seat)
		}
		if a.ModelRequested != model {
			model = ""
		}
		if a.EffortRequested != effort {
			effort = ""
		}
	}
	opts.Voices, opts.Seat = len(opts.Agents), strings.Join(names, ",")
	opts.ModelRequested, opts.EffortRequested = model, effort
	return opts, first.Launcher, nil
}

func checkAgents(opts HireOptions, launcher driver.Launcher) (HireOptions, error) {
	if len(opts.Agents) == 0 {
		var err error
		opts.rules, err = checkHireLaunch(opts, launcher)
		return opts, err
	}
	agents := slices.Clone(opts.Agents)
	request := defaultHireRequest()
	if ledger := (registry.Row{Ledger: recordedLedgerMode(opts)}); ledger.SkipsSharedLedger() {
		request[fence.SlatLedger] = "none"
	}
	var told []string
	for i := range agents {
		var notes bytes.Buffer
		one, launcher := opts.forAgent(i, agents[i].Launcher)
		one.Stderr = &notes
		rules, err := checkHireLaunch(one, launcher)
		for line := range strings.Lines(notes.String()) {
			if opts.Stderr != nil && !slices.Contains(told, line) {
				told = append(told, line)
				_, _ = io.WriteString(opts.Stderr, line)
			}
		}
		if err != nil {
			return opts, err
		}
		if !opts.Unfenced && strings.Contains(opts.Seat, ",") {
			if _, err := grantWriteLimited(agents[i].Launcher, agents[i].Seat, request, false); err != nil {
				return opts, &HireAgentUnavailableError{Seat: agents[i].Seat, Err: err}
			}
		}
		agents[i].rules = rules
	}
	opts.Agents, opts.rules = agents, agents[0].rules
	if slices.ContainsFunc(agents, func(a HireAgent) bool { return a.rules.fence != opts.rules.fence }) {
		opts.rules.fence = ""
	}
	return opts, nil
}

// UnresolvedHireAgents names who made each attempt of a hire that ended with
// nothing usable, for the caller to resolve again and pass as Agents.
func UnresolvedHireAgents(registryRoot string, parent *registry.Row) ([]HireAgent, error) {
	rows, err := unresolvedVoices(registryRoot, parent.VoiceEngagementIDs)
	if err != nil {
		return nil, err
	}
	agents := make([]HireAgent, 0, len(rows))
	for _, row := range rows {
		agents = append(agents, HireAgent{Seat: row.Seat, ModelRequested: row.ModelRequested, EffortRequested: row.EffortRequested})
	}
	return agents, nil
}
