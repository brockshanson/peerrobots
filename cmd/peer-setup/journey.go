package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"

	"github.com/charmbracelet/huh"

	"github.com/peerrobots/peerrobots/internal/peer/setup"
)

type journeyChoice struct {
	Preset setup.Preset
}

func selectPreset(recommended setup.Preset, reason string) (journeyChoice, error) {
	options := make([]huh.Option[string], 0, len(setup.KnownPresets()))
	for _, p := range setup.KnownPresets() {
		label := string(p)
		if p == recommended {
			label += "  (recommended here: " + reason + ")"
		}
		options = append(options, huh.NewOption(label, string(p)))
	}

	selected := string(recommended)
	form := huh.NewForm(
		huh.NewGroup(
			huh.NewSelect[string]().
				Title("Which preset?").
				Description("all-hosts covers every host CLI found here.").
				Options(options...).
				Value(&selected),
		),
	)
	if err := form.Run(); err != nil {
		return journeyChoice{}, err
	}

	p, err := setup.ParsePreset(selected)
	if err != nil {
		return journeyChoice{}, err
	}
	return journeyChoice{Preset: p}, nil
}

func (c journeyChoice) plan(env setup.Env, d setup.Detection) (setup.Plan, error) {
	return setup.BuildPlan(env, d, c.Preset)
}

// ErrNoTTY is the refusal, exported as a value so the test asserts on the
// condition rather than on a message someone will reword.
var ErrNoTTY = errors.New("peer-setup: journey: needs a terminal")

func runJourney(args []string, stdout, stderr *os.File) int {
	f, ok := parseLifecycleFlags("journey", args, stderr)
	if !ok {
		return exitUsage
	}
	if f.preset != "" {
		fmt.Fprintf(stderr, "peer-setup: journey: takes no --preset: peer-setup plan --preset %s\n", f.preset)
		return exitUsage
	}

	if !haveTTY() {
		fmt.Fprintln(stderr, ErrNoTTY.Error())
		for _, line := range planThenApply("<name>") {
			fmt.Fprintln(stderr, line)
		}
		return exitUsage
	}

	fmt.Fprintln(stderr, "peer-setup: journey: checking installed host CLIs")
	env := newEnv()
	env.Probe = true
	d, err := setup.Detect(env)
	if err != nil {
		fmt.Fprintln(stderr, "peer-setup: journey: detect:", err)
		return exitTransactionError
	}

	printDetection(stdout, d)
	fmt.Fprintln(stdout)

	recommended, reason := setup.Recommend(d)
	choice, err := selectPreset(recommended, reason)
	if err != nil {
		if errors.Is(err, huh.ErrUserAborted) {
			fmt.Fprintln(stdout, "cancelled; nothing changed")
			return exitOK
		}
		fmt.Fprintln(stderr, "peer-setup: journey:", err)
		return exitTransactionError
	}

	pl, err := choice.plan(env, d)
	if err != nil {
		fmt.Fprintln(stderr, "peer-setup: journey: plan:", err)
		return exitTransactionError
	}

	fmt.Fprintln(stdout)
	printPlan(stdout, pl, "")
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "nothing changed; to apply this plan:")
	for _, line := range planThenApply(string(choice.Preset)) {
		fmt.Fprintln(stdout, "  "+line)
	}
	return exitOK
}

func planThenApply(preset string) []string {
	and := " &&"
	if runtime.GOOS == "windows" {
		and = ""
	}
	return []string{
		"peer-setup plan --preset " + preset + " --out \"$HOME/.peerrobots/plan.json\"" + and,
		"peer-setup apply --plan \"$HOME/.peerrobots/plan.json\"",
	}
}

var haveTTY = func() bool { return canPrompt(runtime.GOOS) }

func canPrompt(goos string) bool {
	if goos == "windows" {
		return windowsCanAsk()
	}
	f, err := os.OpenFile("/dev/tty", os.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}
