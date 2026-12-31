// Package askseat resolves an `ask` seat name (codex, gemini,
// claude, copilot) to its tier-1 driver.Launcher and default model. It is
// pure CLI/front-end glue — no engage or driver-internal logic lives here —
// factored out of cmd/peer so both fronts (the argv CLI and the MCP typed
// surface) share exactly one seat-resolution table instead
// of maintaining two that can drift.
package askseat

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	claudedriver "github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	codexdriver "github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	copilotdriver "github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
	geminidriver "github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

// Seats lists the seat names ResolveLauncher accepts, in the order the CLI
// and the MCP tool schema both advertise them.
var Seats = seats.Default().Names()

// ResolveLauncher builds the tier-1 Launcher for an ask seat and its
// resolved model, or reports why it can't (unknown seat, disagreeing env
// vars). Shared by cmd/peer's `ask`/`hire` verbs and the MCP server's
// peer_ask tool so a fourth seat is one case here, not a fork.
//
// explicitModel is a caller-supplied override (the CLI's --model flag or
// the MCP tool's optional "model" argument). When non-empty it is passed
// straight through to ResolveModel, which short-circuits all env reading —
// without that, an explicit model could still trip a hard error over env
// vars the caller never asked to reconcile.
// AskSeats is the roster `peer ask` resolves, exported so a diverging verb
// can name the difference rather than leaving the caller to infer that peer
// supports one seat in total. The rosters differ BY VERB, and an error that
// says "in this build" invites exactly the wrong conclusion.
var AskSeats = seats.Default().AskNames()

// HireSeats is the roster `peer hire` resolves. It is SHORTER than AskSeats
// on purpose and the difference is not arbitrary: `peer hire` is the only
// verb that writes the shared beads ledger and the only one that hands a
// seat a writable worktree, so a seat may sit here only once its fence has
// been MEASURED rather than declared.
//
// What admits gemini: an engagement-scoped agy config the driver authors
// itself, `--dangerously-skip-permissions` dropped from Invoke and Resume,
// `--sandbox` passed and hard-gated at spawn, and nine behavioural cells
// (internal/peer/driver/gemini/fence_probe_test.go) measuring the result
// against the real binary — including the one that asks whether the fence
// leaves a seat able to do any work at all.
//
// claude is on it because peer checks its sandbox with the installed Claude before
// each kind of job (docs/adr/0038-claude-hire.md).
var HireSeats = seats.Default().HireNames()

// ResolveHireLauncher builds the Launcher for a hire seat and its resolved
// model. It exists rather than a WorkspaceWrite flag on ResolveLauncher
// because the two verbs have different ROSTERS, and folding them into one
// function would make the shorter roster a runtime condition inside a
// switch instead of a list anyone can read.
//
// The worktree is deliberately NOT configured here: engage.Hire creates it
// and hands it to the driver on each Engagement, so a driver built for hire
// binds to the worktree at Invoke, not at construction.
func ResolveHireLauncher(seat string, explicitModel string, explicitEffort string, getenv func(string) string, stderr io.Writer) (driver.Launcher, string, string, error) {
	return resolveHireLauncherForPlatform(runtime.GOOS, seat, explicitModel, explicitEffort, getenv, stderr)
}

func resolveHireLauncherForPlatform(platform string, seat string, explicitModel string, explicitEffort string, getenv func(string) string, stderr io.Writer) (driver.Launcher, string, string, error) {
	warn := func(w string) { fmt.Fprintln(stderr, w) }
	if seat == "claude-consult" {
		return nil, "", "", fmt.Errorf("agent %q was removed; use %q instead", seat, "claude")
	}
	if refusal := seats.HireRefusalFor(seat, platform); refusal != nil {
		return nil, "", "", refusal
	}
	if seat != "codex" && explicitEffort != "" {
		return nil, "", "", fmt.Errorf("peer: --effort is not supported for agent %q (codex only)", seat)
	}
	switch seat {
	case "codex":
		effort, err := ResolveEffort(explicitEffort, getenv, codexdriver.DefaultEffort)
		if err != nil {
			return nil, "", "", err
		}
		d := codexdriver.New(codexdriver.Config{Hidden: hiddenFiles(getenv, stderr), Getenv: getenv, Stderr: stderr, WorkspaceWrite: true})
		model, err := ResolveModel(ModelOptions{Seat: seat, Explicit: explicitModel, Getenv: getenv, Warn: warn, Pick: picked(d, warn)})
		if err != nil {
			return nil, "", "", err
		}
		return d, model, effort, nil
	case "gemini":
		d := geminidriver.New(geminidriver.Config{
			Hidden: hiddenFiles(getenv, stderr),
			Getenv: getenv, Stderr: stderr, WorkspaceWrite: true, OwnFence: true,
			// Explicit hire resolver custody; nil driver defaults are separate.
			NestProber: geminidriver.DefaultNestProber,
		})
		model, err := ResolveModel(ModelOptions{Seat: seat, Explicit: explicitModel, Getenv: getenv, Warn: warn, Pick: picked(d, warn)})
		if err != nil {
			return nil, "", "", err
		}
		return d, model, "", nil
	case "copilot":
		model, err := ResolveModel(ModelOptions{Seat: seat, Explicit: explicitModel, Getenv: getenv, Warn: warn, Default: copilotdriver.DefaultModel})
		if err != nil {
			return nil, "", "", err
		}
		return copilotdriver.NewHire(copilotdriver.Config{Hidden: hiddenFiles(getenv, stderr), Stderr: stderr}), model, "", nil
	case "claude":
		if err := claudedriver.HireNeeds(getenv); err != nil {
			return nil, "", "", err
		}
		model, err := ResolveModel(ModelOptions{Seat: seat, Explicit: explicitModel, Getenv: getenv, Warn: warn, Default: claudedriver.DefaultModel})
		if err != nil {
			return nil, "", "", err
		}
		return claudedriver.NewHire(claudedriver.Config{Hidden: hiddenFiles(getenv, stderr), Getenv: getenv, Stderr: stderr}), model, "", nil
	default:
		return nil, "", "", fmt.Errorf("peer can't hire %q. Hire: %s. Ask: %s",
			seat, strings.Join(HireSeats, ", "), strings.Join(AskSeats, ", "))
	}
}

// ResolveLauncher builds the `ask` posture for codex/gemini with
// WorkspaceWrite: true. ask's fence request is always fs=worktree, pointed
// at engage's per-engagement scratch directory; there is no fs flag to ask
// for anything narrower. The ceiling is derived when the driver is
// constructed, while the fence grant happens per call in engage.Ask, so the
// two could disagree if fs were caller-shapeable. Because every ask requests
// fs=worktree, baking WorkspaceWrite in here keeps them equal. Adding an fs
// flag would require choosing the ceiling per call, from the request.
func ResolveLauncher(seat string, explicitModel string, explicitEffort string, getenv func(string) string, stderr io.Writer) (driver.Launcher, string, string, error) {
	warn := func(w string) { fmt.Fprintln(stderr, w) }
	if seat == "claude-consult" {
		return nil, "", "", fmt.Errorf("agent %q was removed; use %q instead", seat, "claude")
	}
	if seat != "codex" && explicitEffort != "" {
		return nil, "", "", fmt.Errorf("peer: --effort is not supported for agent %q (codex only)", seat)
	}
	switch seat {
	case "codex":
		effort, err := ResolveEffort(explicitEffort, getenv, codexdriver.DefaultEffort)
		if err != nil {
			return nil, "", "", err
		}
		d := codexdriver.New(codexdriver.Config{Hidden: hiddenFiles(getenv, stderr), Getenv: getenv, Stderr: stderr, WorkspaceWrite: true})
		model, err := ResolveModel(ModelOptions{Seat: seat, Explicit: explicitModel, Getenv: getenv, Warn: warn, Pick: picked(d, warn)})
		if err != nil {
			return nil, "", "", err
		}
		return d, model, effort, nil
	case "gemini":
		d := geminidriver.New(geminidriver.Config{
			Hidden: hiddenFiles(getenv, stderr),
			Getenv: getenv, Stderr: stderr, WorkspaceWrite: true, Ask: true,
			// Explicit ask resolver custody; nil driver defaults are separate.
			NestProber: geminidriver.DefaultNestProber,
		})
		model, err := ResolveModel(ModelOptions{Seat: seat, Explicit: explicitModel, Getenv: getenv, Warn: warn, Pick: picked(d, warn)})
		if err != nil {
			return nil, "", "", err
		}
		return d, model, "", nil
	case "claude":
		model, err := ResolveModel(ModelOptions{Seat: seat, Explicit: explicitModel, Getenv: getenv, Warn: warn, Default: claudedriver.DefaultModel})
		if err != nil {
			return nil, "", "", err
		}
		return claudedriver.New(claudedriver.Config{Hidden: hiddenFiles(getenv, stderr), Getenv: getenv, Stderr: stderr}), model, "", nil
	case "copilot":
		model, err := ResolveModel(ModelOptions{Seat: seat, Explicit: explicitModel, Getenv: getenv, Warn: warn, Default: copilotdriver.DefaultModel})
		if err != nil {
			return nil, "", "", err
		}
		return copilotdriver.New(copilotdriver.Config{Hidden: hiddenFiles(getenv, stderr), Stderr: stderr}), model, "", nil
	default:
		return nil, "", "", fmt.Errorf("agent %q not implemented for ask (supported: %s)", seat, strings.Join(AskSeats, ", "))
	}
}

func picked(d interface {
	PickModel(context.Context) (model, note string)
}, warn func(string)) func() string {
	return func() string {
		model, note := d.PickModel(context.Background())
		if note != "" {
			warn("peer: " + note)
		}
		return model
	}
}

func hiddenFiles(getenv func(string) string, stderr io.Writer) hidden.Source {
	source := hidden.From(getenv)
	if files, err := source(); err == nil && len(files.Opened) > 0 {
		fmt.Fprintf(stderr, "peer: policy.yaml lets this peer read %s\n", strings.Join(files.Opened, ", "))
	}
	return source
}
