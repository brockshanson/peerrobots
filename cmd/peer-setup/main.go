// Command peer-setup is peer's lifecycle companion: it discovers what
// this machine already has, previews a change, applies it and verifies it.
//
// It is a SEPARATE binary from peer on purpose: the peer runtime must not
// accumulate lifecycle verbs, and the separate-binary split (rustup/cargo,
// proto/moon, volta/node) is the strongest precedent for exactly this
// shape.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/buildinfo"
	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
	"github.com/peerrobots/peerrobots/internal/peer/setup"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

const (
	exitOK               = 0
	exitUsage            = 2
	exitTransactionError = 5
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr *os.File) int {
	if len(args) == 0 {
		if guideCanAsk() {
			return runGuide(nil, stdout, stderr)
		}
		usage(stderr)
		return exitUsage
	}
	helpVerb := args[0]
	if helpVerb == "--version" {
		helpVerb = "version"
	}
	if _, known := setupHelpPages[helpVerb]; known && hasHelpFlag(args[1:]) {
		return runHelp([]string{helpVerb}, stdout, stderr)
	}
	switch args[0] {
	case "guide":
		return runGuide(args[1:], stdout, stderr)
	case "detect":
		return runDetect(args[1:], stdout, stderr)
	case "plan":
		return runPlan(args[1:], stdout, stderr)
	case "apply":
		return runApply(args[1:], stdout, stderr)
	case "verify":
		return runVerify(args[1:], stdout, stderr)
	case "uninstall":
		return runUninstall(args[1:], stdout, stderr)
	case "ubuntu":
		return runUbuntu(args[1:], stdout, stderr)
	case "windows":
		return runWindows(args[1:], stdout, stderr)
	case "apparmor":
		return runAppArmor(args[1:], stdout, stderr)
	case "journey":
		return runJourney(args[1:], stdout, stderr)
	case "version", "--version":
		return runVersion(args[1:], stdout, stderr)
	case "help", "--help", "-h":
		return runHelp(args[1:], stdout, stderr)
	default:
		return unknownVerb(args[0], stderr)
	}
}

func runVersion(args []string, stdout, stderr *os.File) int {
	asJSON := false
	for _, a := range args {
		if a == "--json" {
			asJSON = true
			continue
		}
		fmt.Fprintf(stderr, "peer-setup: version: unrecognized argument %q\n", a)
		return exitUsage
	}
	r := buildinfo.NewReport()
	if asJSON {
		data, err := json.Marshal(r)
		if err != nil {
			fmt.Fprintln(stderr, "peer-setup: version: encode:", err)
			return exitTransactionError
		}
		fmt.Fprintln(stdout, string(data))
		return exitOK
	}
	if !r.Stamped {
		fmt.Fprintf(stdout, "peer-setup: development build (unstamped) %s/%s %s\n", r.GOOS, r.GOARCH, r.GoVersion)
		return exitOK
	}
	state := "clean"
	switch {
	case r.Dirty:
		state = "dirty"
	case !r.Release:
		state = "untagged"
	}
	fmt.Fprintf(stdout, "peer-setup %s (%s, %s) %s/%s %s\n",
		r.Version, r.Commit, state, r.GOOS, r.GOARCH, r.GoVersion)
	return exitOK
}

type commonFlags struct {
	preset          string
	asJSON          bool
	out             string
	includeHostWide bool
	probe           bool
}

func parseFlags(verb string, args []string, allowOut, allowProbe bool, stderr *os.File) (commonFlags, bool) {
	var f commonFlags
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			f.asJSON = true
		case arg == "--preset", strings.HasPrefix(arg, "--preset="):
			v, ok := flagValue(args, &i, "--preset")
			if !ok {
				fmt.Fprintln(stderr, "peer-setup: --preset requires a value")
				return f, false
			}
			f.preset = v
		case allowOut && (arg == "--out" || strings.HasPrefix(arg, "--out=")):
			v, ok := flagValue(args, &i, "--out")
			if !ok {
				fmt.Fprintln(stderr, "peer-setup: --out requires a value")
				return f, false
			}
			f.out = v
		case allowOut && arg == "--include-host-wide":
			f.includeHostWide = true
		case allowProbe && arg == "--probe":
			f.probe = true
		case arg == "--help" || arg == "-h":
			usage(stderr)
			return f, false
		default:
			fmt.Fprintf(stderr, "peer-setup: %s: unrecognized argument %q\n", verb, arg)
			return f, false
		}
	}
	return f, true
}

func flagValue(args []string, i *int, name string) (string, bool) {
	if strings.HasPrefix(args[*i], name+"=") {
		return strings.TrimPrefix(args[*i], name+"="), true
	}
	*i++
	if *i >= len(args) {
		return "", false
	}
	return args[*i], true
}

func runDetect(args []string, stdout, stderr *os.File) int {
	f, ok := parseFlags("detect", args, false, true, stderr)
	if !ok {
		return exitUsage
	}
	if f.preset != "" {
		fmt.Fprintln(stderr, "peer-setup: detect: takes no --preset")
		return exitUsage
	}

	env := newEnv()
	env.Probe = f.probe
	d, err := setup.Detect(env)
	if err != nil {
		fmt.Fprintln(stderr, "peer-setup: detect:", err)
		return exitTransactionError
	}
	if f.asJSON {
		return emitJSON(stdout, stderr, d)
	}
	printDetection(stdout, d)
	return exitOK
}

func runPlan(args []string, stdout, stderr *os.File) int {
	f, ok := parseFlags("plan", args, true, false, stderr)
	if !ok {
		return exitUsage
	}

	fmt.Fprintln(stderr, "peer-setup: plan: checking installed host CLIs")
	env := newEnv()
	env.Probe = true
	d, err := setup.Detect(env)
	if err != nil {
		fmt.Fprintln(stderr, "peer-setup: plan:", err)
		return exitTransactionError
	}

	preset, _ := setup.Recommend(d)
	if f.preset != "" {
		p, err := setup.ParsePreset(f.preset)
		if err != nil {
			fmt.Fprintln(stderr, "peer-setup: plan:", err)
			return exitUsage
		}
		preset = p
	}

	planEnv := newEnv()
	planEnv.Probe = true
	planEnv.IncludeHostWide = f.includeHostWide
	pl, err := setup.BuildPlan(planEnv, d, preset)
	if err != nil {
		fmt.Fprintln(stderr, "peer-setup: plan:", err)
		return exitTransactionError
	}

	if f.out != "" {
		if err := setup.WritePlanFile(planEnv, f.out, pl); err != nil {
			fmt.Fprintln(stderr, "peer-setup: plan:", err)
			return exitTransactionError
		}
	}
	if f.asJSON {
		return emitJSON(stdout, stderr, pl)
	}
	printPlan(stdout, pl, f.out)
	return exitOK
}

var newEnv = func() setup.Env {
	e := setup.DefaultEnv()
	e.GoFloor = setup.GoFloor
	return e
}

func emitJSON(stdout, stderr *os.File, v any) int {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintln(stderr, "peer-setup:", err)
		return exitTransactionError
	}
	fmt.Fprintln(stdout, string(raw))
	return exitOK
}

func printDetection(w *os.File, d setup.Detection) {
	fmt.Fprintf(w, "platform    %s/%s", d.Platform.OS, d.Platform.Arch)
	if d.Platform.Shell != "" {
		fmt.Fprintf(w, "  shell %s", d.Platform.Shell)
	}
	fmt.Fprintln(w)
	printComponent(w, d.Runtime)
	printComponent(w, d.GoToolchain)

	fmt.Fprintln(w)
	for _, h := range d.Hosts {
		fmt.Fprintf(w, "%-8s %-11s %s", h.ID, h.State, h.Display)
		if h.Version != "" {
			fmt.Fprintf(w, " (%s)", h.Version)
		}
		fmt.Fprintln(w)
		fmt.Fprintf(w, "         config    %s", h.ConfigDir)
		if !h.ConfigDirExists {
			fmt.Fprint(w, " (does not exist)")
		}
		fmt.Fprintln(w)
		fmt.Fprintf(w, "         bridge    %s", h.BridgeState)
		if h.Bridge != nil {
			fmt.Fprintf(w, "  contract %s  skew %s  floor %v", h.Bridge.ContractVersion, h.Bridge.Skew, h.Bridge.MeetsFloor)
		}
		fmt.Fprintln(w)
		for _, n := range h.Notes {
			fmt.Fprintf(w, "         note      %s\n", n)
		}
	}
	if d.ClaudeDesktop != nil {
		fmt.Fprintf(w, "claude-desktop %-11s Claude Desktop\n", d.ClaudeDesktop.State)
		e := d.ClaudeDesktop.Extension
		fmt.Fprintf(w, "         extension %s", e.State)
		if e.Version != "" {
			fmt.Fprintf(w, " (%s)", e.Version)
		}
		if e.IsEnabled == nil {
			fmt.Fprint(w, "  enabled unknown")
		} else {
			fmt.Fprintf(w, "  enabled %t", *e.IsEnabled)
		}
		fmt.Fprintln(w)
		for _, n := range d.ClaudeDesktop.Notes {
			fmt.Fprintf(w, "         note      %s\n", n)
		}
	}
}

func printComponent(w *os.File, c setup.Component) {
	fmt.Fprintf(w, "%-11s %s", c.Name, c.State)
	if c.Version != "" {
		fmt.Fprintf(w, " %s", c.Version)
	}
	if c.Path != "" {
		fmt.Fprintf(w, " at %s", c.Path)
	}
	fmt.Fprintln(w)
	for _, x := range c.Conflicts {
		fmt.Fprintf(w, "            shadowed: %s\n", x)
	}
	for _, n := range c.Notes {
		fmt.Fprintf(w, "            note: %s\n", n)
	}
}

func printPlan(w *os.File, pl setup.Plan, out string) {
	fmt.Fprintf(w, "preset      %s", pl.Preset)
	if pl.Preset != pl.Recommended {
		fmt.Fprintf(w, "  (detect recommends %s: %s)", pl.Recommended, pl.RecommendedReason)
	} else {
		fmt.Fprintf(w, "  (%s)", pl.RecommendedReason)
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "digest      %s\n", pl.Digest)
	fmt.Fprintf(w, "peer        %s (%s)\n", pl.PeerCommand, pl.PeerCommandSource)
	for _, h := range pl.Detection.Hosts {
		if warning := setup.HostIsolationWarning(h); warning != "" {
			fmt.Fprintf(w, "%-11s %s\n", h.ID, warning)
			for _, note := range h.Notes {
				fmt.Fprintf(w, "%-11s %s\n", h.ID, note)
			}
		}
	}
	fmt.Fprintln(w)

	for _, s := range pl.Steps {
		marks := ""
		if s.Manual {
			marks += " [manual]"
		}
		if !s.Reversible {
			marks += " [irreversible]"
		}
		fmt.Fprintf(w, "%-6s %-20s %s%s\n", s.Effect, s.ID, s.Summary, marks)
		for _, t := range s.Targets {
			fmt.Fprintf(w, "       target: %s\n", t)
		}
	}

	changes := 0
	manual := 0
	for _, s := range pl.Steps {
		if s.Effect != setup.EffectNone {
			changes++
		}
		if s.Manual {
			manual++
		}
	}
	fmt.Fprintf(w, "\n%d step(s): %d change this machine, %d manual\n", len(pl.Steps), changes, manual)
	if out != "" {
		fmt.Fprintf(w, "plan written to %s\n", out)
	}
}

type lifecycleFlags struct {
	planPath   string
	receipt    string
	preset     string
	payload    string
	codexTree  string
	allowDrift bool
	asJSON     bool
}

func parseLifecycleFlags(verb string, args []string, stderr *os.File) (lifecycleFlags, bool) {
	var f lifecycleFlags
	str := func(args []string, i *int, name string, dst *string) bool {
		v, ok := flagValue(args, i, name)
		if !ok {
			fmt.Fprintf(stderr, "peer-setup: %s requires a value\n", name)
			return false
		}
		*dst = v
		return true
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			f.asJSON = true
		case arg == "--allow-drift":
			f.allowDrift = true
		case arg == "--plan" || strings.HasPrefix(arg, "--plan="):
			if !str(args, &i, "--plan", &f.planPath) {
				return f, false
			}
		case arg == "--receipt" || strings.HasPrefix(arg, "--receipt="):
			if !str(args, &i, "--receipt", &f.receipt) {
				return f, false
			}
		case arg == "--preset" || strings.HasPrefix(arg, "--preset="):
			if !str(args, &i, "--preset", &f.preset) {
				return f, false
			}
		case arg == "--payload" || strings.HasPrefix(arg, "--payload="):
			if !str(args, &i, "--payload", &f.payload) {
				return f, false
			}
		case arg == "--codex-tree" || strings.HasPrefix(arg, "--codex-tree="):
			if !str(args, &i, "--codex-tree", &f.codexTree) {
				return f, false
			}
		case arg == "--help" || arg == "-h":
			usage(stderr)
			return f, false
		default:
			fmt.Fprintf(stderr, "peer-setup: %s: unrecognized argument %q\n", verb, arg)
			return f, false
		}
	}
	return f, true
}

func resolveReceiptPath(explicit string, stderr *os.File) (string, bool) {
	if explicit != "" {
		return explicit, true
	}
	p, err := setup.DefaultReceiptPath(newEnv())
	if err != nil {
		fmt.Fprintln(stderr, "peer-setup:", err)
		return "", false
	}
	return p, true
}

func lockReceipts(paths ...string) (func(), error) {
	var names []string
	for _, path := range paths {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		if err := stateroot.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return nil, err
		}
		names = append(names, abs+".lock")
	}
	slices.Sort(names)
	var locks []func()
	release := func() {
		for _, unlock := range locks {
			unlock()
		}
	}
	for _, name := range slices.Compact(names) {
		unlock, err := lockfile.Acquire(name, 2*time.Minute)
		if err != nil {
			release()
			return nil, err
		}
		locks = append(locks, unlock)
	}
	return release, nil
}

func runApply(args []string, stdout, stderr *os.File) int {
	f, ok := parseLifecycleFlags("apply", args, stderr)
	if !ok {
		return exitUsage
	}
	if f.preset != "" {
		fmt.Fprintln(stderr, "peer-setup: apply: takes no --preset: peer-setup plan --preset <name> --out <path>, then peer-setup apply --plan <path>")
		return exitUsage
	}
	if f.planPath == "" {
		fmt.Fprintln(stderr, "peer-setup: apply: needs --plan <path>: peer-setup plan --out <path> writes one")
		return exitUsage
	}

	pl, err := setup.ReadPlanFile(f.planPath)
	if err != nil {
		fmt.Fprintln(stderr, "peer-setup: apply:", err)
		return exitTransactionError
	}

	receiptPath, ok := resolveReceiptPath(f.receipt, stderr)
	if !ok {
		return exitTransactionError
	}

	r, label, applyErr := applyPlan(newEnv(), pl, receiptPath, setup.ApplyOptions{
		PayloadDir:   f.payload,
		CodexTreeDir: f.codexTree,
		AllowDrift:   f.allowDrift,
	}, stderr)
	if errors.Is(applyErr, errReceiptLock) {
		fmt.Fprintln(stderr, "peer-setup: apply:", applyErr)
		return exitTransactionError
	}

	if applyErr != nil {
		if f.asJSON {
			emitJSON(stdout, stderr, r)
		} else {
			printReceipt(stdout, r, label)
		}
		fmt.Fprintln(stderr, "peer-setup: apply:", applyErr)
		return exitTransactionError
	}

	if f.asJSON {
		return emitJSON(stdout, stderr, r)
	}
	printReceipt(stdout, r, label)
	return exitOK
}

var errReceiptLock = errors.New("lock receipt")

func applyPlan(env setup.Env, pl setup.Plan, receiptPath string, opts setup.ApplyOptions, stderr *os.File) (r setup.Receipt, label string, err error) {
	unlock, err := lockReceipts(receiptPath)
	if err != nil {
		return r, receiptPath, fmt.Errorf("%w: %w", errReceiptLock, err)
	}
	defer unlock()
	installed := false
	if p, err := setup.ReadReceipt(receiptPath); err == nil {
		opts.Prior = &p
		installed = p.Verb == "apply" && slices.ContainsFunc(p.Entries, func(e setup.Entry) bool {
			return e.Outcome == setup.OutcomeApplied || e.Outcome == setup.OutcomeUnchanged
		})
	}
	r, applyErr := setup.Apply(env, pl, opts)
	if applyErr != nil && installed {
		return r, keptReceiptLabel(receiptPath), applyErr
	}
	if r.SetupReceiptVersion != "" {
		if werr := setup.WriteReceipt(receiptPath, r); werr != nil {
			fmt.Fprintln(stderr, "peer-setup: apply: writing receipt:", werr)
		}
	}
	return r, receiptPath, applyErr
}

func runVerify(args []string, stdout, stderr *os.File) int {
	f, ok := parseLifecycleFlags("verify", args, stderr)
	if !ok {
		return exitUsage
	}
	if f.planPath != "" {
		fmt.Fprintln(stderr, "peer-setup: verify: takes no --plan")
		return exitUsage
	}

	var opts setup.VerifyOptions
	if f.preset != "" {
		p, err := setup.ParsePreset(f.preset)
		if err != nil {
			fmt.Fprintln(stderr, "peer-setup: verify:", err)
			return exitUsage
		}
		opts.Preset = p
	}

	receiptPath, ok := resolveReceiptPath(f.receipt, stderr)
	if !ok {
		return exitTransactionError
	}

	r, err := setup.Verify(newEnv(), opts)
	if err != nil {
		fmt.Fprintln(stderr, "peer-setup: verify:", err)
		return exitTransactionError
	}
	unlock, lockErr := lockReceipts(receiptPath)
	if prior, err := setup.ReadReceipt(receiptPath); err == nil && prior.Verb == "apply" {
		receiptPath = keptReceiptLabel(receiptPath)
	} else if lockErr != nil {
		fmt.Fprintln(stderr, "peer-setup: verify: writing receipt:", lockErr)
	} else if werr := setup.WriteReceipt(receiptPath, r); werr != nil {
		fmt.Fprintln(stderr, "peer-setup: verify: writing receipt:", werr)
	}
	if lockErr == nil {
		unlock()
	}

	if f.asJSON {
		emitJSON(stdout, stderr, r)
	} else {
		printReceipt(stdout, r, receiptPath)
	}
	if setup.ReceiptHealthy(r) {
		return exitOK
	}
	return exitTransactionError
}

func printReceipt(w *os.File, r setup.Receipt, path string) {
	if len(r.Drift) > 0 {
		fmt.Fprintf(w, "drift       %d difference(s) since this plan was frozen:\n", len(r.Drift))
		for _, d := range r.Drift {
			fmt.Fprintf(w, "            %-28s planned %-14s observed %s\n", d.Field, d.Planned, d.Observed)
		}
		fmt.Fprintln(w)
	}
	for _, e := range r.Entries {
		fmt.Fprintf(w, "%-14s %-14s %-15s %s\n", e.Capability, e.State, e.Outcome, e.Provenance.Method)
		if e.Provenance.Detail != "" {
			fmt.Fprintf(w, "               %s\n", e.Provenance.Detail)
		}
		if len(e.Provenance.Command) > 0 {
			code := "?"
			if e.Provenance.ExitCode != nil {
				code = fmt.Sprintf("%d", *e.Provenance.ExitCode)
			}
			fmt.Fprintf(w, "               probe: %s (exit %s)\n", strings.Join(e.Provenance.Command, " "), code)
		}
		for _, t := range e.Targets {
			if t.Missing {
				fmt.Fprintf(w, "               target: %s (missing)\n", t.Path)
				continue
			}
			fmt.Fprintf(w, "               target: %s  sha256:%s\n", t.Path, short(t.SHA256))
		}
		if e.Message != "" {
			fmt.Fprintf(w, "               %s\n", e.Message)
		}
	}
	fmt.Fprintf(w, "\nreceipt written to %s\n", path)
}

func short(sum string) string {
	if len(sum) <= 12 {
		return sum
	}
	return sum[:12]
}
