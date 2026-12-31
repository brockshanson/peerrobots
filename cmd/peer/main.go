// Command peer is the delegation CLI. This slice implements one verb:
//
//	peer ask codex "<request>"
//
// The binary owns stderr and exit codes; a calling skill relays them
// verbatim — this file is the one place that contract is discharged, so
// every failure path below writes to stderr and returns a distinct,
// documented exit code rather than a bare panic or a swallowed error.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/sitepipe"
	"github.com/peerrobots/peerrobots/internal/peer/standin"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"encoding/json"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/brewpath"
	"github.com/peerrobots/peerrobots/internal/peer/buildinfo"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	harnessdriver "github.com/peerrobots/peerrobots/internal/peer/driver/harness"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/findings"
	"github.com/peerrobots/peerrobots/internal/peer/gate"
	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
	"github.com/peerrobots/peerrobots/internal/peer/mcpinstall"
	"github.com/peerrobots/peerrobots/internal/peer/mcpserver"
	"github.com/peerrobots/peerrobots/internal/peer/procjob"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/reporoot"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

const (
	exitOK               = 0
	exitUsage            = 2
	exitRefused          = 3
	exitProviderFailed   = 4
	exitTransactionError = 5
	exitWaitTimeout      = 6
	exitPartialKill      = 7
)

var resolveAskLauncher = askseat.ResolveLauncher

var startAskWorkerProcess = func(cmd *exec.Cmd) error { return cmd.Start() }

var startHireWorkerProcess = func(cmd *exec.Cmd) error { return cmd.Start() }

// Resolve before worker cwd changes: argv[0] may be ./peer at the launch site.
var resolveDetachedWorkerExecutable = os.Executable

// detachedWorkerExitHook is nil in the production binary. The self-reexec
// tests install their receipt writer from a _test.go init instead, so no
// production environment variable can introduce a filesystem write path.
var detachedWorkerExitHook func(string)

func runDetachedWorkerExitHook(engagementID string) {
	if detachedWorkerExitHook != nil {
		detachedWorkerExitHook(engagementID)
	}
}

var resolveHireLauncher = askseat.ResolveHireLauncher

var finishParentHire = engage.FinishParent

func main() {
	if code, ran := sitepipe.RunHelper(os.Args[1:]); ran {
		os.Exit(code)
	}
	warnLegacyStateAliases(os.Args[1:], os.Stderr)
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

var trailingHelpValueFlags = map[string]bool{
	"--model": true, "--effort": true, "--brief-file": true, "--attach": true, "--context": true, "--answer-format": true,
	"--review": true, "--at": true, "--timeout": true, "--seats": true, "--voice": true,
	"--voices": true, "--parent": true, "--role": true, "--define-role": true, "--base-ref": true, "--actor": true, "--judge": true,
}

func run(args []string, stdout, stderr *os.File) (code int) {
	if len(args) == 0 {
		firstRun(stdout)
		return exitOK
	}

	if len(args) >= 2 && (args[0] == "ask" || args[0] == "hire" || args[0] == "nudge") {
		delimited := false
		for _, arg := range args[1:] {
			if arg == "--" {
				delimited = true
				break
			}
		}
		last, prev := args[len(args)-1], args[len(args)-2]
		if !delimited && (last == "--help" || last == "-h") && !trailingHelpValueFlags[prev] {
			return runHelp([]string{args[0]}, stdout, stderr)
		}
	}
	if len(args) == 2 && args[0] != "help" && (args[1] == "--help" || args[1] == "-h") {
		if _, known := helpTopics[args[0]]; known {
			return runHelp([]string{args[0]}, stdout, stderr)
		}
	}
	defer func() {
		if code == exitUsage && !strings.HasPrefix(args[0], "__") {
			if _, known := helpTopics[args[0]]; known {
				usageHint(stderr, args[0])
			}
		}
	}()

	if folderRefused(args[0], args[1:], stdout, stderr) {
		return exitRefused
	}
	switch args[0] {
	case "__state-root":
		return runStateRoot(args[1:], stdout, stderr)
	case "doctor":
		return withJSONErrorGuard("doctor", args[1:], stdout, stderr, func(a []string, o, e *os.File) int { return runDoctor(a, o, e) })
	case "ask":
		return runAsk(args[1:], stdout, stderr)
	case "__ask-worker":
		return runAskWorker(args[1:], stdout, stderr)
	case "__hire-worker":
		return runHireWorker(args[1:], stdout, stderr)
	case "hire":
		return runHire(args[1:], stdout, stderr)
	case "trust":
		return runTrust(args[1:], stdout, stderr)
	case "promote":
		return runPromote(args[1:], stdout, stderr)
	case "nudge":
		return withJSONErrorGuard("nudge", args[1:], stdout, stderr, func(a []string, o, e *os.File) int { return runNudge(a, o, e) })
	case "judge":
		return withJSONErrorGuard("judge", args[1:], stdout, stderr, func(a []string, o, e *os.File) int { return runJudge(a, o, e) })
	case "mcp-serve":
		return runMCPServe(args[1:], stdout, stderr)
	case "install":
		return runInstall(args[1:], stdout, stderr)
	case "harness":
		return runHarness(args[1:], stdout, stderr)
	case "ledger":
		return runLedger(args[1:], stdout, stderr)
	case "status":
		return withJSONErrorGuard("status", args[1:], stdout, stderr, func(a []string, o, e *os.File) int { return runStatus(a, o, e) })
	case "events":
		return runEvents(args[1:], stdout, stderr)
	case "watch":
		return runWatch(args[1:], stdout, stderr)
	case "ack":
		return runAck(args[1:], stdout, stderr)
	case "reap":
		return runReap("reap", args[1:], stdout, stderr)
	case "role":
		return runRole(args[1:], stdout, stderr)
	case "access":
		return withJSONErrorGuard("access", args[1:], stdout, stderr, func(a []string, o, e *os.File) int { return runAccess(a, o, e) })
	case "team":
		return runTeam(args[1:], stdout, stderr)
	case "seat":
		return runSeat(args[1:], stdout, stderr)
	case "result":
		return withJSONErrorGuard("result", args[1:], stdout, stderr, func(a []string, o, e *os.File) int { return runResult(a, o, e) })
	case "receipt":
		return withJSONErrorGuard("receipt", args[1:], stdout, stderr, func(a []string, o, e *os.File) int { return runReceipt(a, o, e) })
	case "wait":
		return runWait(args[1:], stdout, stderr)
	case "version", "--version":
		return runVersion(args[1:], stdout, stderr)
	case "bridge":
		return runBridge(args[1:], stdout, stderr)
	case "plugin":
		return runPlugin(args[1:], stdout, stderr)
	case "completion":
		return runCompletion(args[1:], stdout, stderr)
	case "help", "--help", "-h":
		return runHelp(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "peer: unknown verb %q", args[0])
		if s := suggest(args[0], helpVerbNames()); s != "" {
			fmt.Fprintf(stderr, "; did you mean %q?", s)
		}
		fmt.Fprintln(stderr, "\nusage: peer <verb> [args]; see peer help")
		return exitUsage
	}
}

func extractModelFlag(args []string) (model string, rest []string, err error) {
	rest = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		switch {
		case arg == "--model":
			i++
			if i >= len(args) || strings.HasPrefix(args[i], "--") {
				return "", nil, fmt.Errorf("--model requires a value")
			}
			model = args[i]
		case strings.HasPrefix(arg, "--model="):
			model = strings.TrimPrefix(arg, "--model=")
			if model == "" {
				return "", nil, fmt.Errorf("--model requires a value")
			}
		default:
			rest = append(rest, arg)
		}
	}
	return model, rest, nil
}

func extractEffortFlag(args []string) (effort string, rest []string, err error) {
	rest = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		switch {
		case arg == "--effort":
			i++
			if i >= len(args) || strings.HasPrefix(args[i], "--") {
				return "", nil, fmt.Errorf("--effort requires a value")
			}
			effort = args[i]
		case strings.HasPrefix(arg, "--effort="):
			effort = strings.TrimPrefix(arg, "--effort=")
			if effort == "" {
				return "", nil, fmt.Errorf("--effort requires a value")
			}
		default:
			rest = append(rest, arg)
		}
	}
	return effort, rest, nil
}

func refuseNetFlag(args []string) error {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "--net" || strings.HasPrefix(arg, "--net=") {
			return errors.New("--net is not a flag: no agent gets an open network; to let commands reach a site, use a role that lists it, such as net: [go.dev]")
		}
	}
	return nil
}

func extractBaseRefFlag(args []string) (baseRef string, rest []string, err error) {
	rest = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		switch {
		case arg == "--base-ref":
			i++
			if i >= len(args) || strings.HasPrefix(args[i], "--") {
				return "", nil, fmt.Errorf("--base-ref requires a value")
			}
			baseRef = args[i]
		case strings.HasPrefix(arg, "--base-ref="):
			baseRef = strings.TrimPrefix(arg, "--base-ref=")
			if baseRef == "" {
				return "", nil, fmt.Errorf("--base-ref requires a value")
			}
		default:
			rest = append(rest, arg)
		}
	}
	return baseRef, rest, nil
}

func extractAtFlag(args []string) (ref string, rest []string, err error) {
	rest = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		switch {
		case arg == "--at":
			i++
			if i >= len(args) || strings.HasPrefix(args[i], "--") {
				return "", nil, fmt.Errorf("--at requires a commit-ish")
			}
			if ref != "" {
				return "", nil, fmt.Errorf("--at may be given only once")
			}
			ref = args[i]
		case strings.HasPrefix(arg, "--at="):
			if ref != "" {
				return "", nil, fmt.Errorf("--at may be given only once")
			}
			ref = strings.TrimPrefix(arg, "--at=")
			if ref == "" {
				return "", nil, fmt.Errorf("--at requires a commit-ish")
			}
		default:
			rest = append(rest, arg)
		}
	}
	return ref, rest, nil
}

func runVersion(args []string, stdout, stderr *os.File) int {
	jsonOut := false
	components := false
	for _, a := range args {
		switch a {
		case "--json":
			jsonOut = true
		case "--components":
			components = true
		case "--help", "-h":
			body := defaultHelpBody("version")
			fmt.Fprint(stdout, body)
			return exitOK
		default:
			fmt.Fprintf(stderr, "peer version: unrecognized argument %q\n", a)
			return exitUsage
		}
	}
	r := buildinfo.NewReport()
	if jsonOut {
		var (
			data []byte
			err  error
		)
		if components {
			data, err = json.Marshal(newComponentReport())
		} else {
			data, err = json.Marshal(r)
		}
		if err != nil {
			reportCLIError(stderr, "version", "encode", err)
			return exitTransactionError
		}
		fmt.Fprintln(stdout, string(data))
		return exitOK
	}
	if components {
		defer printComponents(stdout, newComponentReport())
	}
	if !r.Stamped {
		fmt.Fprintf(stdout, "peer development build (unstamped, no tracked hires) %s/%s %s\n",
			r.GOOS, r.GOARCH, r.GoVersion)
		return exitOK
	}
	state := "clean"
	switch {
	case r.Dirty:
		state = "modified, no tracked hires"
	case !r.Release:
		state = "untagged, no tracked hires"
	}
	fmt.Fprintf(stdout, "peer %s (%s, %s) %s/%s %s\n",
		r.Version, r.Commit, state, r.GOOS, r.GOARCH, r.GoVersion)
	return exitOK
}

func hireLedgerGate(stderr *os.File, local bool) int {
	if local {
		return exitOK
	}
	exe, lookErr := standin.Find("bd")
	if lookErr != nil {
		exe = ""
	} else {
		exe, _ = filepath.Abs(exe)
	}
	capabilityErr := hireauth.CheckLedgerCapability(context.Background(), buildinfo.CleanRelease(), exe)
	var refusal *hireauth.Refusal
	if errors.As(capabilityErr, &refusal) && refusal.Code == "hire_release_unavailable" {
		r := buildinfo.NewReport()
		state := "modified"
		switch {
		case !r.Stamped:
			state = "unstamped"
		case !r.Dirty && !r.Release:
			state = "untagged"
		}
		fmt.Fprintf(stderr, "peer hire: recording in Beads needs a tagged release; this build is %s\n\n", state)
		writeLabelled(stderr,
			labelled{label: "install", text: "make install, from a release tag", command: true},
			labelled{label: "local only", text: "leave out --actor, --parent and PEER_HIRE_ACTOR"})
		return exitRefused
	}
	if capabilityErr != nil {
		fmt.Fprint(stderr, "peer hire: --actor, --parent and PEER_HIRE_ACTOR record the hire in Beads, and bd is not on PATH\nInstall bd, or leave them out for a local hire. See docs/guides/tracked-work.md.\n")
		return exitRefused
	}
	return beadsTrustGate("hire", nil, stderr, false, "")
}

func runAsk(args []string, stdout, stderr *os.File) int {
	leadingJSON := false
	if len(args) > 0 && args[0] == "--json" {
		leadingJSON = true
		args = args[1:]
	}
	if len(args) > 0 && args[0] == "kill" {
		args = args[1:]
		if leadingJSON {
			args = append(args, "--json")
		}
		return runAskKill(args, stdout, stderr)
	}
	if leadingJSON {
		args = append([]string{"--json"}, args...)
	}
	jsonOut, args, err := classifyAskTokens(args)
	if err != nil {
		reportCLIError(stderr, "ask", "command failed", err)
		if jsonOut {
			writeAskCLIError(stdout, "usage_error", cliErrorMessage("command failed", err), "")
		}
		return exitUsage
	}
	return runAskOutput(args, stdout, stderr, jsonOut)
}

func runAskOutput(args []string, stdout, stderr *os.File, jsonOut bool) int {
	fail := func(code int, kind, message, id string) int {
		if jsonOut {
			writeAskCLIError(stdout, kind, message, id)
		}
		return code
	}

	seatsFlag, args, err := extractSeatsFlag(args)
	if err != nil {
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", err.Error(), "")
	}
	panel, args, err := extractPanelFlags(args)
	if err != nil {
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", err.Error(), "")
	}
	attachmentPaths, args, err := extractAttachFlags(args)
	if err != nil {
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", err.Error(), "")
	}
	review, args, err := extractReviewFlags(args)
	if err != nil {
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", err.Error(), "")
	}
	if err := refuseUntrustedFolder("ask", stderr); err != nil {
		return fail(exitRefused, "folder_untrusted", err.Error(), "")
	}
	if refusal := startDenyRefusal("ask", stderr, attachmentPaths); refusal != nil {
		return fail(exitRefused, refusal.Code, refusal.Error(), "")
	}
	briefFile, args, err := extractBriefFileFlag(args)
	if err != nil {
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", cliErrorMessage("command failed", err), "")
	}
	detach, args, err := extractDetachFlag(args)
	if err != nil {
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", cliErrorMessage("command failed", err), "")
	}
	atRef, args, err := extractAtFlag(args)
	if err != nil {
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", cliErrorMessage("command failed", err), "")
	}
	idemKey, args, err := extractIdempotencyKeyFlag(args)
	if err != nil {
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", cliErrorMessage("command failed", err), "")
	}
	if idemKey != "" {
		if err := validIdempotencyKey(idemKey); err != nil {
			reportCLIError(stderr, "ask", "command failed", err)
			return fail(exitUsage, "usage_error", err.Error(), "")
		}
		if !jsonOut {
			err := errors.New("--idempotency-key requires --json")
			reportCLIError(stderr, "ask", "command failed", err)
			return fail(exitUsage, "usage_error", err.Error(), "")
		}
		if atRef != "" {
			err := errors.New("--idempotency-key cannot combine with --at")
			reportCLIError(stderr, "ask", "command failed", err)
			return fail(exitUsage, "usage_error", err.Error(), "")
		}
	}
	timeout, args, err := extractAskTimeoutFlag(args)
	if err == nil && detach && timeout > 0 {
		err = errors.New("--timeout and --detach cannot be combined; use peer wait <id> --timeout")
	}
	if err != nil {
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", cliErrorMessage("command failed", err), "")
	}
	explicitModel, args, err := extractModelFlag(args)
	if err != nil {
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", cliErrorMessage("command failed", err), "")
	}
	explicitEffort, args, err := extractEffortFlag(args)
	if err != nil {
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", cliErrorMessage("command failed", err), "")
	}
	roleNames, args, err := extractRoleFlags(args)
	if err != nil {
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", cliErrorMessage("command failed", err), "")
	}
	if err := refuseNetFlag(args); err != nil {
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", cliErrorMessage("command failed", err), "")
	}
	askFindings, positional := extractFindingsFlag(args)
	askPrintsFindings = askFindings
	askUnfenced, positional, err := extractAskUnfencedFlags(positional)
	if err != nil {
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", err.Error(), "")
	}
	positional = briefPositionals(positional)
	panelContext, err := readPanelInput("--context", panel.Context, maxPanelContextBytes)
	var panelFormat *panelInput
	if err == nil {
		panelFormat, err = readPanelInput("--answer-format", panel.AnswerFormat, maxPanelAnswerFormatBytes)
	}
	var target askTarget
	if err == nil {
		target, err = resolveAskTarget(positional, seatsFlag, panel.Voices, panel.VoiceFiles, briefFile, panelContext != nil)
	}
	if err == nil {
		err = target.loadRoles(roleNames, os.Getenv)
	}
	if err == nil && target.hasRole() && askUnfenced {
		err = errors.New("a role cannot be combined with --unfenced")
	}
	if err != nil {
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", err.Error(), "")
	}
	if atRef != "" && (target.Panel || len(target.Voices) != 1) {
		err := errors.New("--at works with one agent only, not --seats or --voice")
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", err.Error(), "")
	}
	if target.Panel && len(target.Voices)+len(target.ExternalVoices) < 2 {
		err := errors.New("a panel needs at least two voices across --voice and --voice-file")
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", err.Error(), "")
	}
	if len(target.Voices) == 0 {
		err := errors.New("a panel needs at least one --voice besides --voice-file")
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", err.Error(), "")
	}
	var synthSpec *askSynthesisSpec
	if panel.Synthesize != "" {
		spec, e := parseSynthesisSpec(panel.Synthesize)
		if e != nil {
			reportCLIError(stderr, "ask", "command failed", e)
			return fail(exitUsage, "usage_error", e.Error(), "")
		}
		synthSpec = &spec
	} else if panel.SynthesisBrief != "" {
		err := errors.New("--synthesis-brief requires --synthesize")
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", err.Error(), "")
	}
	if synthSpec != nil && (detach || timeout > 0) {
		err := errors.New("--synthesize cannot be combined with --detach or --timeout")
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", err.Error(), "")
	}
	if idemKey != "" && synthSpec != nil {
		err := errors.New("--idempotency-key cannot combine with --synthesize")
		reportCLIError(stderr, "ask", "command failed", err)
		return fail(exitUsage, "usage_error", err.Error(), "")
	}

	getenv := os.Getenv
	var launchers []driver.Launcher
	var models []string
	var efforts []string
	seen := map[string]bool{}
	for _, voice := range target.Voices {
		voiceModel := explicitModel
		if voice.Model != "" {
			voiceModel = voice.Model
		}
		l, m, ef, e := resolveRoleLauncher(resolveAskLauncher, voice.Role, voice.Seat, voiceModel, explicitEffort, getenv, stderr)
		if e != nil {
			reportCLIError(stderr, "ask", "command failed", e)
			return fail(exitUsage, "usage_error", e.Error(), "")
		}
		canonical := string(l.Seat())
		key, what := canonical, "duplicate ask agent "+canonical
		if target.Panel {
			key = canonical + "\x00" + voice.Persona
			what = fmt.Sprintf("duplicate voice %s:%q; give each voice on one agent its own persona", canonical, voice.Persona)
		}
		if seen[key] {
			return fail(exitUsage, "usage_error", what, "")
		}
		seen[key] = true
		launchers = append(launchers, l)
		models = append(models, m)
		efforts = append(efforts, ef)
	}
	launcher, model, effort := launchers[0], models[0], efforts[0]
	var synthesisLauncher driver.Launcher
	var synthesisModel string
	var synthesisTimeout time.Duration
	if synthSpec != nil {
		synthesisLauncher, synthesisModel, _, err = resolveAskLauncher(synthSpec.Seat, synthSpec.Model, "", getenv, stderr)
		if err != nil {
			reportCLIError(stderr, "ask", "command failed", err)
			return fail(exitUsage, "usage_error", err.Error(), "")
		}
		synthesisTimeout, err = defaultAskTimeout(string(synthesisLauncher.Seat()), getenv)
		if err != nil {
			reportCLIError(stderr, "ask", "command failed", err)
			return fail(exitUsage, "usage_error", err.Error(), "")
		}
		if synthesisTimeout == 0 {
			synthesisTimeout = 10 * time.Minute
		}
	}
	if timeout == 0 && !detach && len(launchers) == 1 && !target.Panel {
		if timeout, err = defaultAskTimeout(string(launcher.Seat()), getenv); err != nil {
			reportCLIError(stderr, "ask", "command failed", err)
			return fail(exitUsage, "usage_error", cliErrorMessage("command failed", err), "")
		}
	}

	request, code, inputErr := "", exitOK, error(nil)
	if !target.RequestOmitted {
		request, code, inputErr = readBrief(target.RequestArg, briefFile, os.Stdin)
	}
	if code != exitOK {
		kind := "usage_error"
		if code == exitTransactionError {
			kind = "input_read_failed"
		}
		message := reportCLIError(stderr, "ask", "could not read brief", inputErr)
		return fail(code, kind, message, "")
	}
	externalVoices := make([]askExternalVoice, 0, len(target.ExternalVoices))
	for _, spec := range target.ExternalVoices {
		voice, e := readExternalVoice(spec)
		if e != nil {
			reportCLIError(stderr, "ask", "could not read external voice", e)
			return fail(exitUsage, "usage_error", e.Error(), "")
		}
		externalVoices = append(externalVoices, voice)
	}
	var synthesisBrief *panelInput
	if panel.SynthesisBrief != "" {
		synthesisBrief, err = readPanelInput("--synthesis-brief", panel.SynthesisBrief, maxPanelContextBytes)
		if err != nil {
			reportCLIError(stderr, "ask", "could not read synthesis brief", err)
			return fail(exitUsage, "usage_error", err.Error(), "")
		}
	}

	if askFindings {
		request += findings.Instruction
	}
	cwd, cwdErr := os.Getwd()
	if cwdErr != nil {
		return fail(exitTransactionError, "input_read_failed", cwdErr.Error(), "")
	}
	attachments, err := engage.FreezeAttachments(attachmentPaths, cwd, reporoot.Resolve())
	if err != nil {
		reportCLIError(stderr, "ask", "attachment refused", err)
		return fail(exitUsage, "attachment_refused", err.Error(), "")
	}
	reviewSet := reviewAttachmentSet{Attachments: attachments}
	if review.Range != "" {
		reviewSet, err = addReviewAttachments(reporoot.Resolve(), attachments, review)
		if err != nil {
			reportCLIError(stderr, "ask", "review refused", err)
			return fail(exitUsage, "review_refused", err.Error(), "")
		}
		attachments = reviewSet.Attachments
		request = reviewSet.Preamble + request
		if !jsonOut {
			for _, notice := range reviewSet.Notices {
				fmt.Fprintf(stderr, "peer ask: %s\n", notice)
			}
		}
	}
	atWorkdir, atCommit := "", ""
	retainAtWorkdir := false
	if atRef != "" {
		if err := engage.CheckAsk(engage.AskOptions{ModelRequested: model, EffortRequested: effort, FenceRequest: engage.DefaultAskRequest(), Role: target.Voices[0].Role}, launcher); err != nil {
			return reportAskTransaction(stdout, stderr, jsonOut, err)
		}
		atWorkdir, atCommit, err = createAskAtWorktree(cwd, askAtWorktreeRootFromEnv(getenv), atRef)
		if err != nil {
			reportCLIError(stderr, "ask", "command failed", err)
			return fail(exitUsage, "usage_error", err.Error(), "")
		}
		defer func() {
			if retainAtWorkdir {
				return
			}
			if err := removeAskAtWorktree(atWorkdir); err != nil {
				fmt.Fprintf(stderr, "peer: warning: could not remove the --at worktree %s: %v\n", atWorkdir, err)
			}
		}()
	}
	var source *registry.Source
	if atCommit != "" {
		source = &registry.Source{Head: &atCommit}
	} else {
		captured := registry.CaptureSource(cwd)
		source = &captured
	}
	opts := engage.AskOptions{
		Unfenced:        askUnfenced,
		Attachments:     attachments,
		Source:          source,
		Request:         request,
		Seat:            string(launcher.Seat()),
		ModelRequested:  model,
		EffortRequested: effort,
		FenceRequest:    engage.DefaultAskRequest(),
		RegistryRoot:    registryRootFromEnv(getenv),
		BlobRoot:        blobRootFromEnv(getenv),
		EnvelopeRoot:    envelopeRootFromEnv(getenv),
		ScratchRoot:     askScratchRoot(string(launcher.Seat()), getenv),
		Workdir:         atWorkdir,
		LogDir:          logDirFromEnv(getenv),
		SessionID:       sessionIDFromEnv(getenv),
		RunID:           runIDFromEnv(getenv),
		Stderr:          stderr,
	}
	if !target.Panel && len(target.Voices) == 1 {
		opts.Role = target.Voices[0].Role
	}

	var mintedID string
	recordID := func(string) {}

	runAdmission := func() int {
		if target.Panel || len(launchers) > 1 {
			personas := make([]string, len(target.Voices))
			roles := make([]*role.Role, len(target.Voices))
			for i, v := range target.Voices {
				personas[i], roles[i] = v.Persona, v.Role
			}
			inputs := askPanelInputs{Personas: personas, Roles: roles, Context: panelContext, AnswerFormat: panelFormat, External: externalVoices, Synthesis: synthSpec, SynthesisLauncher: synthesisLauncher, SynthesisModel: synthesisModel, SynthesisTimeout: synthesisTimeout, SynthesisBrief: synthesisBrief, ReviewSkipped: reviewSet.Skipped}
			return runMultiAsk(stdout, stderr, jsonOut, opts, launchers, models, efforts, timeout, detach, inputs, recordID)
		}
		if opts.Request, err = composeVoiceRequest("", panelContext, panelFormat, request); err != nil {
			reportCLIError(stderr, "ask", "command failed", err)
			return fail(exitUsage, "usage_error", err.Error(), "")
		}
		if err := checkComposedRole(opts.Role, opts.Request); err != nil {
			reportCLIError(stderr, "ask", "command failed", err)
			return fail(exitUsage, "usage_error", err.Error(), "")
		}
		if detach || timeout > 0 {
			opts = detachedAskOptions(opts)
			result, err := engage.MintAskContext(context.Background(), opts, launcher)
			if err != nil {
				return reportAskTransaction(stdout, stderr, jsonOut, err)
			}
			if result.Refused {
				if jsonOut {
					return writeAskCompletedWithReviewSkipped(stdout, stderr, result, reviewSet.Skipped)
				}
				return finishAsk(stdout, stderr, jsonOut, result, reviewSet.Skipped...)
			}
			recordID(result.EngagementID)
			if err := spawnDetachedAskWorker(opts, result.EngagementID); err != nil {
				_ = engage.FailAskStart(opts.RegistryRoot, result.EngagementID)
				reportCLIError(stderr, "ask", "detached engagement could not start", err)
				message := cliErrorMessage("detached engagement could not start", err)
				if jsonOut {
					writeAskCLIError(stdout, "worker_spawn_failed", message, result.EngagementID, result.Budget)
				} else {
					writeAskBudgetDisclosure(stderr, result.Budget)
				}
				return exitTransactionError
			}
			retainAtWorkdir = atWorkdir != ""
			if timeout > 0 {
				return awaitTimedAskWithReviewSkipped(stdout, stderr, jsonOut, opts, result.EngagementID, timeout, reviewSet.Skipped, result.Budget)
			}
			if jsonOut {
				json.NewEncoder(stdout).Encode(askDetachedOutput{EngagementID: result.EngagementID, Budget: result.Budget, Hint: detachedHint(result.EngagementID), ReviewSkipped: reviewSet.Skipped})
			} else {
				fmt.Fprintln(stdout, result.EngagementID)
				writeAskBudgetDisclosure(stderr, result.Budget)
			}
			fmt.Fprintf(stderr, "peer: started %s; peer status %s\n", result.EngagementID, result.EngagementID)
			return exitOK
		}

		result, err := engage.Ask(context.Background(), opts, launcher)
		if err != nil {
			return reportAskTransaction(stdout, stderr, jsonOut, err)
		}
		if !result.Refused {
			recordID(result.EngagementID)
		}

		return finishAsk(stdout, stderr, jsonOut, result, reviewSet.Skipped...)
	}

	if idemKey == "" {
		return runAdmission()
	}
	digest := askIdempotencyDigest(opts, launchers, target, review.Range, panelContext, panelFormat, externalVoices)
	outcome, cerr := claimAskKey(askKeyRootFromEnv(getenv), idemKey, digest)
	if cerr != nil {
		reportCLIError(stderr, "ask", "command failed", cerr)
		return fail(exitUsage, "idempotency_key_refused", cliErrorMessage("command failed", cerr), "")
	}
	if outcome.Replay != nil {
		if _, werr := stdout.Write(outcome.Replay.Stdout); werr != nil {
			reportCLIError(stderr, "ask", "command failed", werr)
			return exitTransactionError
		}
		return outcome.Replay.ExitCode
	}
	if outcome.Refusal != nil {
		refErr := errors.New(outcome.Refusal.Message)
		reportCLIError(stderr, "ask", "command failed", refErr)
		return fail(exitUsage, "idempotency_key_refused", cliErrorMessage("command failed", refErr), outcome.Refusal.EngagementID)
	}
	claim := outcome.Claim
	recordID = func(id string) {
		mintedID = id
		claim.RecordEngagementID(id)
	}
	realStdout := stdout
	pr, pw, perr := os.Pipe()
	if perr != nil {
		reportCLIError(stderr, "ask", "command failed", perr)
		return fail(exitTransactionError, "transaction_failed", cliErrorMessage("command failed", perr), "")
	}
	var captured bytes.Buffer
	copied := make(chan struct{})
	go func() {
		io.Copy(&captured, pr)
		close(copied)
	}()
	stdout = pw
	code = runAdmission()
	stdout = realStdout
	pw.Close()
	<-copied
	realStdout.Write(captured.Bytes())
	if mintedID == "" {
		claim.Release()
	} else {
		claim.Admitted(mintedID, code, captured.Bytes())
	}
	return code
}

func createAskAtWorktree(cwd, root, ref string) (string, string, error) {
	resolve := worktree.CallerGit(context.Background(), cwd, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	head, err := resolve.Output()
	if err != nil {
		return "", "", fmt.Errorf("--at %q does not resolve to a commit", ref)
	}
	commit := strings.TrimSpace(string(head))
	if len(commit) != 40 {
		return "", "", fmt.Errorf("--at %q did not resolve to a full commit", ref)
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", "", fmt.Errorf("resolve --at worktree root: %w", err)
	}
	if err := stateroot.MkdirAll(absRoot, 0o755); err != nil {
		return "", "", fmt.Errorf("create --at worktree root: %w", err)
	}
	path, err := os.MkdirTemp(absRoot, "ask-")
	if err != nil {
		return "", "", fmt.Errorf("reserve --at worktree: %w", err)
	}
	if err := os.Remove(path); err != nil {
		return "", "", fmt.Errorf("release --at worktree reservation: %w", err)
	}
	add := worktree.CallerGit(context.Background(), cwd, "worktree", "add", "--detach", path, commit)
	if output, err := add.CombinedOutput(); err != nil {
		return "", "", fmt.Errorf("create --at worktree: %w: %s", err, strings.TrimSpace(string(output)))
	}
	worktree.Remember(path)
	return path, commit, nil
}

func removeAskAtWorktree(path string) error {
	if path == "" {
		return nil
	}
	defer worktree.Forget(path)
	parent := filepath.Dir(path)
	if !seatfile.StillPointsHome(path) {
		return fmt.Errorf("its .git file no longer names the repository that made it, so peer ran no Git there; check the folder, delete it, then run git worktree prune in your project")
	}
	return worktree.WithoutJunctions(path, func() error {
		remove := seatfile.GitAt(context.Background(), filepath.Dir(filepath.Dir(seatfile.AdminDir(path))), "worktree", "remove", "--force", path)
		remove.Dir = parent
		if output, err := remove.CombinedOutput(); err != nil {
			return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(output)))
		}
		return nil
	})
}

func detachedAskOptions(opts engage.AskOptions) engage.AskOptions {
	if opts.RegistryRoot == "" {
		opts.RegistryRoot = registryRootFromEnv(os.Getenv)
	}
	if opts.EnvelopeRoot == "" {
		opts.EnvelopeRoot = envelopeRootFromEnv(os.Getenv)
	}
	return opts
}

func extractDetachFlag(args []string) (detach bool, rest []string, err error) {
	rest = make([]string, 0, len(args))
	for i, arg := range args {
		if arg == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		switch arg {
		case "--detach":
			if detach {
				return false, nil, fmt.Errorf("--detach may be given only once")
			}
			detach = true
		default:
			rest = append(rest, arg)
		}
	}
	return detach, rest, nil
}

// askAtGitEnv tells a worker which repository made its --at worktree, so that it needn't ask the worktree.
const askAtGitEnv = "PEER_ASK_AT_GIT_DIR"

func refuseRelativeBwrap() error {
	if _, err := exec.LookPath("bwrap"); errors.Is(err, exec.ErrDot) {
		return errors.New("bubblewrap is in a relative folder on PATH, which means another place to a background job. Make that folder absolute")
	}
	return nil
}

func spawnDetachedAskWorker(opts engage.AskOptions, engagementID string) error {
	if err := refuseRelativeBwrap(); err != nil {
		return err
	}
	executable, err := resolveDetachedWorkerExecutable()
	if err != nil {
		return fmt.Errorf("resolve detached worker executable: %w", err)
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return fmt.Errorf("resolve absolute detached worker executable: %w", err)
	}
	if err := stateroot.MkdirAll(opts.EnvelopeRoot, 0o755); err != nil {
		return fmt.Errorf("create envelope root: %w", err)
	}
	logPath := filepath.Join(opts.EnvelopeRoot, engagementID+".stderr.log")
	if err := stateroot.RefuseLinks(logPath); err != nil {
		return err
	}
	stderr, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open detached stderr log %s: %w", logPath, err)
	}
	defer stderr.Close()

	cmd := exec.Command(executable, "__ask-worker", engagementID)
	row, err := registry.Load(opts.RegistryRoot, engagementID)
	if err != nil {
		return fmt.Errorf("load worker directory: %w", err)
	}
	cmd.Env = workerStateEnv(os.Environ(), opts.RegistryRoot, opts.BlobRoot, opts.EnvelopeRoot, opts.LogDir)
	if row.Workdir != nil {
		cmd.Dir = *row.Workdir
		cmd.Env = append(cmd.Env, askAtGitEnv+"="+seatfile.AdminDir(*row.Workdir))
	}

	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = stderr
	cmd.SysProcAttr = detachAttrs()
	if err := startAskWorkerProcess(cmd); err != nil {
		return fmt.Errorf("start detached worker: %w", err)
	}
	releaseDetachedWorkerProcess(cmd)
	return nil
}

func releaseDetachedWorkerProcess(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}
}

func runAskWorker(args []string, _ *os.File, stderr *os.File) int {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(stderr, "peer: __ask-worker requires exactly one engagement id")
		return exitUsage
	}
	engagementID := args[0]
	defer runDetachedWorkerExitHook(engagementID)
	if startDenyRefusal("ask", stderr, nil) != nil {
		return exitRefused
	}
	joinEngagementJob(engagementID, stderr)
	getenv := os.Getenv
	registryRoot := registryRootFromEnv(getenv)
	if registryRoot == "" {
		registryRoot = registry.DefaultRoot
	}
	row, err := registry.Load(registryRoot, engagementID)
	if err != nil {
		fmt.Fprintln(stderr, "peer: detached worker could not load engagement:", err)
		return exitTransactionError
	}
	if row.Verb != "ask" {
		fmt.Fprintf(stderr, "peer: detached worker refuses to resolve a non-ask row (verb %q) as an ask agent\n", row.Verb)
		return exitTransactionError
	}
	if row.Workdir != nil && isAskAtWorktree(askAtWorktreeRootFromEnv(getenv), *row.Workdir) {
		seatfile.KnowGit(*row.Workdir, getenv(askAtGitEnv))
		if row.State == registry.StateMinting {
			seatfile.TrustGit(*row.Workdir)
		}
		defer func() {
			if err := removeAskAtWorktree(*row.Workdir); err != nil {
				fmt.Fprintf(stderr, "peer: warning: could not remove the --at worktree %s: %v\n", *row.Workdir, err)
			}
		}()
	}
	launcher, model, effort, err := resolveAskLauncher(row.Seat, row.ModelRequested, row.EffortRequested, getenv, stderr)
	if err != nil {
		_ = engage.FailAskStart(registryRoot, engagementID)
		fmt.Fprintln(stderr, "peer: detached worker could not resolve agent:", err)
		return exitTransactionError
	}
	opts := engage.AskOptions{
		RegistryRoot:    registryRoot,
		BlobRoot:        blobRootFromEnv(getenv),
		EnvelopeRoot:    envelopeRootFromEnv(getenv),
		ScratchRoot:     askScratchRoot(row.Seat, getenv),
		LogDir:          logDirFromEnv(getenv),
		SessionID:       sessionIDFromEnv(getenv),
		RunID:           runIDFromEnv(getenv),
		ModelRequested:  model,
		EffortRequested: effort,
		Stderr:          stderr,
	}
	if _, err := engage.ResumeAsk(context.Background(), engagementID, opts, launcher); err != nil {
		_ = engage.FailAskStart(opts.RegistryRoot, engagementID)
		fmt.Fprintln(stderr, "peer: detached engagement transaction failed:", err)
		return exitTransactionError
	}
	return exitOK
}

func spawnDetachedHireWorker(opts engage.HireOptions, engagementID string, started ...func(*exec.Cmd)) error {
	if err := refuseRelativeBwrap(); err != nil {
		return err
	}
	executable, err := resolveDetachedWorkerExecutable()
	if err != nil {
		return fmt.Errorf("resolve detached worker executable: %w", err)
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return fmt.Errorf("resolve absolute detached worker executable: %w", err)
	}
	if err := stateroot.MkdirAll(opts.EnvelopeRoot, 0o755); err != nil {
		return fmt.Errorf("create envelope root: %w", err)
	}
	logPath := filepath.Join(opts.EnvelopeRoot, engagementID+".stderr.log")
	if err := stateroot.RefuseLinks(logPath); err != nil {
		return err
	}
	stderr, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open detached stderr log %s: %w", logPath, err)
	}
	defer stderr.Close()

	cmd := exec.Command(executable, "__hire-worker", engagementID)
	row, err := registry.Load(opts.RegistryRoot, engagementID)
	if err != nil {
		return fmt.Errorf("load worker directory: %w", err)
	}
	cmd.Dir = opts.RepoRoot
	cmd.Env = workerStateEnv(os.Environ(), opts.RegistryRoot, opts.BlobRoot, opts.EnvelopeRoot, opts.LogDir)
	cmd.Env = inheritedWorkerEnv(cmd.Env, nil, "PEER_HIRE_NO_BEAD")
	if row.SkipsSharedLedger() {
		cmd.Env = append(cmd.Env, "PEER_HIRE_NO_BEAD=1")
	}

	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = stderr
	cmd.SysProcAttr = detachAttrs()
	if err := startHireWorkerProcess(cmd); err != nil {
		return fmt.Errorf("start detached worker: %w", err)
	}
	if len(started) == 0 {
		releaseDetachedWorkerProcess(cmd)
	}
	for _, watch := range started {
		watch(cmd)
	}
	return nil
}

func terminalizeDetachedHireSpawnFailure(opts engage.HireOptions, engagementID string, spawnErr error, stderr *os.File) {
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		reportCLIError(stderr, "hire", fmt.Sprintf("voice %s did not start and could not be closed", engagementID), err)
		return
	}
	if err := engage.TerminalizeVoiceForSpawnFailure(opts, events, engagementID, spawnErr); err != nil {
		reportCLIError(stderr, "hire", fmt.Sprintf("voice %s did not start and could not be closed", engagementID), err)
	}
}

func terminalizeDetachedHireWorkerFailure(opts engage.HireOptions, engagementID string, workerErr error, stderr *os.File) {
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		reportCLIError(stderr, "hire", fmt.Sprintf("voice %s failed and could not be closed", engagementID), err)
		return
	}
	if err := engage.TerminalizeVoiceForWorkerFailure(opts, events, engagementID, workerErr); err != nil {
		reportCLIError(stderr, "hire", fmt.Sprintf("voice %s failed and could not be closed", engagementID), err)
	}
}

const detachedHireFailed = "peer: detached hire transaction failed:"

func runHireWorker(args []string, _ *os.File, stderr *os.File) int {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(stderr, "peer: __hire-worker requires exactly one engagement id")
		return exitUsage
	}
	engagementID := args[0]
	defer runDetachedWorkerExitHook(engagementID)
	getenv := os.Getenv
	registryRoot := registryRootFromEnv(getenv)
	if registryRoot == "" {
		registryRoot = registry.DefaultRoot
	}
	workerOpts := engage.HireOptions{
		RegistryRoot: registryRoot,
		BlobRoot:     blobRootFromEnv(getenv),
		EnvelopeRoot: envelopeRootFromEnv(getenv),
		WorktreeRoot: worktreeRootFromEnv(getenv),
		ArchiveRoot:  archiveRootFromEnv(getenv),
		LogDir:       logDirFromEnv(getenv),
		SessionID:    sessionIDFromEnv(getenv),
		RunID:        runIDFromEnv(getenv),
		Stderr:       stderr,
	}
	if startDenyRefusal("hire", stderr, nil) != nil {
		terminalizeDetachedHireWorkerFailure(workerOpts, engagementID, errors.New("start deny gate refused the hire worker"), stderr)
		return exitRefused
	}
	joinEngagementJob(engagementID, stderr)
	row, err := registry.Load(registryRoot, engagementID)
	if err != nil {
		terminalizeDetachedHireWorkerFailure(workerOpts, engagementID, fmt.Errorf("load engagement: %w", err), stderr)
		fmt.Fprintln(stderr, "peer: detached hire worker could not load engagement:", err)
		return exitTransactionError
	}
	recoveredOpts, err := prepareRecoveredHireOptions(context.Background(), row, workerOpts)
	if err != nil {
		terminalizeDetachedHireWorkerFailure(workerOpts, engagementID, fmt.Errorf("recover hire authority: %w", err), stderr)
		reportCLIError(stderr, "hire worker", "authority unavailable", err)
		return exitTransactionError
	}
	launcher, model, effort, err := resolveHireLauncher(row.Seat, row.ModelRequested, row.EffortRequested, getenv, stderr)
	if err != nil {
		terminalizeDetachedHireWorkerFailure(workerOpts, engagementID, fmt.Errorf("resolve agent: %w", err), stderr)
		fmt.Fprintln(stderr, "peer: detached hire worker could not resolve agent:", err)
		return exitTransactionError
	}
	repoRoot := recoveredOpts.RepoRoot
	if recoveredOpts.MCPConfig == nil {
		repoRoot, err = reporoot.ResolveStrict()
	}
	if err != nil {
		terminalizeDetachedHireWorkerFailure(workerOpts, engagementID, fmt.Errorf("resolve repository root: %w", err), stderr)
		fmt.Fprintln(stderr, "peer: detached hire worker could not resolve repo root:", err)
		return exitTransactionError
	}
	opts := engage.HireOptions{
		Seat:            row.Seat,
		ModelRequested:  model,
		EffortRequested: effort,
		Voices:          1,
		RepoRoot:        repoRoot,
		RegistryRoot:    registryRoot,
		BlobRoot:        blobRootFromEnv(getenv),
		EnvelopeRoot:    envelopeRootFromEnv(getenv),
		LogDir:          logDirFromEnv(getenv),
		SessionID:       sessionIDFromEnv(getenv),
		RunID:           runIDFromEnv(getenv),
		Stderr:          stderr,
		BeadActor:       row.BeadActor,
	}
	opts.Judge = savedHireJudge(row, opts, getenv)
	if recoveredOpts.MCPConfig != nil {
		opts = recoveredOpts
		opts.Seat = row.Seat
		opts.ModelRequested = model
		opts.EffortRequested = effort
	}
	if row.SkipsSharedLedger() {
		opts.BeadRunner = bead.NoopRunner{}
		opts.BeadActor = ""
	}
	if _, err := engage.ResumeHire(context.Background(), engagementID, opts, launcher); err != nil {
		terminalizeDetachedHireWorkerFailure(opts, engagementID, fmt.Errorf("resume hire: %w", err), stderr)
		fmt.Fprintln(stderr, detachedHireFailed, err)
		return exitTransactionError
	}
	return exitOK
}

func printResult(stdout, stderr *os.File, result *engage.AskResult, verb string) {
	env := result.Envelope
	writeReceiptLines(stderr, result)

	if env.Status == envelope.StatusSuccess || (resultread.CaptureFailed(env) && env.Response != nil) {
		data, readErr := blob.ReadResponse(blobRootFromEnv(os.Getenv), env.Response.SHA256, env.Response.BlobPath)
		if readErr != nil {
			reportCLIError(stderr, verb, "saved answer unreadable", readErr)
			return
		}
		writeAnswer(stdout, data)
	}
	if env.Status != envelope.StatusSuccess && env.Error != nil {
		reportCLIError(stderr, verb, env.Error.Code, errors.New(env.Error.Message))
	}
}

func runHire(args []string, stdout, stderr *os.File) int {
	if len(args) > 0 && args[0] == "reap" {
		return runHireReap(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "finish" {
		return runHireFinish(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "kill" {
		return runHireKill(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "harvest" {
		return runHireHarvest(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "redispatch" {
		return runHireRedispatch(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "land" {
		return runHireLand(args[1:], stdout, stderr)
	}
	devBuild, args, err := extractDevBuildFlag(args)
	if err != nil {
		reportCLIError(stderr, "hire", "command failed", err)
		return exitUsage
	}
	for i, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "--planned" {
			if devBuild {
				fmt.Fprintln(stderr, "peer hire: --planned and --dev-build cannot be combined")
				return exitUsage
			}
			if hireNoBead(os.Getenv, false) {
				fmt.Fprintln(stderr, "peer hire: --planned records the hire in Beads; unset PEER_HIRE_NO_BEAD to use it")
				return exitUsage
			}
			return runPlannedHire(append(append([]string(nil), args[:i]...), args[i+1:]...), stdout, stderr)
		}
	}

	_, args, err = classifyCLITokens(args, "hire")
	if err != nil {
		reportCLIError(stderr, "hire", "command failed", err)
		return exitUsage
	}

	briefFile, args, err := extractBriefFileFlag(args)
	if err != nil {
		reportCLIError(stderr, "hire", "command failed", err)
		return exitUsage
	}
	detach, args, err := extractDetachFlag(args)
	if err != nil {
		reportCLIError(stderr, "hire", "command failed", err)
		return exitUsage
	}
	explicitModel, args, err := extractModelFlag(args)
	if err != nil {
		reportCLIError(stderr, "hire", "command failed", err)
		return exitUsage
	}
	explicitEffort, args, err := extractEffortFlag(args)
	if err != nil {
		reportCLIError(stderr, "hire", "command failed", err)
		return exitUsage
	}

	roleNames, args, err := extractRoleFlags(args)
	if err != nil {
		reportCLIError(stderr, "hire", "command failed", err)
		return exitUsage
	}
	baseRef, args, err := extractBaseRefFlag(args)
	if err != nil {
		reportCLIError(stderr, "hire", "command failed", err)
		return exitUsage
	}
	actorFlag, args, err := extractActorFlag(args)
	if err != nil {
		reportCLIError(stderr, "hire", "command failed", err)
		return exitUsage
	}
	judgeFlag, args, err := extractJudgeFlag(args)
	if err != nil {
		reportCLIError(stderr, "hire", "command failed", err)
		return exitUsage
	}

	var seat, parentBead string
	voices := 1
	unfenced, confirmUnfenced := false, false
	var positional []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		switch args[i] {
		case "--voices":
			i++
			if i >= len(args) {
				fmt.Fprintln(stderr, "peer hire: --voices requires a value")
				return exitUsage
			}
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 1 {
				fmt.Fprintf(stderr, "peer hire: --voices must be a positive integer, got %q\n", args[i])
				return exitUsage
			}
			voices = n
		case "--parent":
			i++
			if i >= len(args) || strings.TrimSpace(args[i]) == "" {
				fmt.Fprintln(stderr, "peer hire: --parent requires a value")
				return exitUsage
			}
			parentBead = args[i]
		case "--unfenced":
			unfenced = true
		case "--confirm-unfenced":
			confirmUnfenced = true
		default:
			positional = append(positional, args[i])
		}
	}
	if !validBriefSources(positional, briefFile) {
		fmt.Fprintln(stderr, "peer hire: missing brief: peer hire <agent> \"<brief>\", - or --brief-file <path>")
		return exitUsage
	}
	if parentBead != "" || actorFlag != "" {
		switch {
		case devBuild:
			fmt.Fprintln(stderr, "peer hire: --dev-build cannot be combined with --actor or --parent")
			return exitUsage
		case os.Getenv("PEER_HIRE_NO_BEAD") == "1":
			fmt.Fprintln(stderr, "peer hire: --parent and --actor record in Beads, and PEER_HIRE_NO_BEAD=1 turns that off; remove one")
			return exitUsage
		}
	}
	if startDenyRefusal("hire", stderr, nil) != nil {
		return exitRefused
	}
	who, err := parseHireAgents(positional[0], voices, explicitModel, explicitEffort)
	if err != nil {
		reportCLIError(stderr, "hire", "command failed", err)
		return exitUsage
	}
	seat = who[0].Seat

	getenv := os.Getenv
	repoRoot, repoErr := reporoot.ResolveStrict()
	if errors.Is(repoErr, reporoot.ErrNoRepository) {
		reportCLIError(stderr, "hire", "a hire needs a Git repository", repoErr)
		return exitTransactionError
	}
	hireRole, err := loadOneRole(roleNames, getenv)
	if err == nil && hireRole != nil && unfenced {
		err = errors.New("--role and --unfenced cannot be combined")
	}
	if err != nil {
		reportCLIError(stderr, "hire", "command failed", err)
		return exitUsage
	}
	agents, err := resolveHireAgents(who, hireRole, getenv, stderr)
	if err != nil {
		reportCLIError(stderr, "hire", "command failed", err)
		var refusal *seats.HireRefusal
		if errors.As(err, &refusal) {
			return exitRefused
		}
		return exitUsage
	}
	if code := devBuildGate(devBuild, stderr); code != exitOK {
		return code
	}
	local := hireIsLocal(getenv, devBuild, actorFlag, parentBead)
	if code := hireLedgerGate(stderr, local); code != exitOK {
		return code
	}
	if repoErr != nil {
		reportCLIError(stderr, "hire", "a hire needs a Git repository", repoErr)
		return exitTransactionError
	}
	brief, code, inputErr := readBriefInput(positional, briefFile, os.Stdin)
	if code != exitOK {
		reportCLIError(stderr, "hire", "could not read brief", inputErr)
		return code
	}
	if err := checkComposedRole(hireRole, brief); err != nil {
		reportCLIError(stderr, "hire", "command failed", err)
		return exitUsage
	}
	actor := ""
	if !local {
		if actor, err = resolveHireActor(actorFlag, nil, getenv); err != nil {
			reportCLIError(stderr, "hire", "refusing hire", err)
			return exitRefused
		}
	}

	launcher, model, effort := agents[0].Launcher, agents[0].ModelRequested, agents[0].EffortRequested
	if len(agents) == 1 {
		agents = nil
	} else {
		voices, seat = len(agents), hireAgentNames(agents)
	}

	judge, err := chooseHireJudge(judgeFlag, voices, getenv, stderr)
	if err != nil {
		reportCLIError(stderr, "hire", "command failed", err)
		return exitUsage
	}

	opts := engage.HireOptions{
		Brief:             brief,
		Seat:              seat,
		ModelRequested:    model,
		EffortRequested:   effort,
		Voices:            voices,
		Agents:            agents,
		Unfenced:          unfenced,
		UnfencedConfirmed: confirmUnfenced,
		ParentBeadID:      parentBead,
		BaseRef:           baseRef,
		RepoRoot:          repoRoot,
		RegistryRoot:      registryRootFromEnv(getenv),
		BlobRoot:          blobRootFromEnv(getenv),
		EnvelopeRoot:      envelopeRootFromEnv(getenv),
		LogDir:            logDirFromEnv(getenv),
		SessionID:         sessionIDFromEnv(getenv),
		RunID:             runIDFromEnv(getenv),
		JudgeChoice:       judge,
		Stderr:            stderr,
		BeadActor:         actor,
		Build:             hireBuildRecord(devBuild, local),
		Role:              hireRole,
		Getenv:            getenv,
	}
	if local {
		opts.BeadRunner = bead.NoopRunner{}
	}
	if devBuild {
		devBuildReceipt(stderr)
	}

	if detach {
		mint, err := engage.MintHire(context.Background(), opts, launcher)
		if err != nil {
			return reportHireError(stdout, stderr, err)
		}
		if mint.Refused {
			fmt.Fprintf(stderr, "peer hire: %s was refused\n", seat)
			writeLabelled(stderr, beadRow(hireDisplayBeadID(local, mint.BeadID), "")...)
			return exitRefused
		}
		if len(mint.Voices) == 0 {
			if err := spawnDetachedHireWorker(opts, mint.EngagementID); err != nil {
				reportCLIError(stderr, "hire", "detached hire could not start", err)
				terminalizeDetachedHireSpawnFailure(opts, mint.EngagementID, err, stderr)
				return exitTransactionError
			}
		} else {
			if spawnHireVoices(opts, mint, stderr, nil) == 0 {
				fmt.Fprintln(stderr, "peer hire: no voice could start")
				return exitTransactionError
			}
		}
		fmt.Fprintln(stdout, mint.EngagementID)
		writeHireStarted(stderr, mint.EngagementID, hireDisplayBeadID(local, mint.BeadID), len(mint.Voices))
		return exitOK
	}

	var result *engage.HireResult
	if voices > 1 {
		result, err = hireVoicesAndWait(opts, launcher, stderr)
	} else {
		result, err = engage.Hire(context.Background(), opts, launcher)
	}
	if err != nil {
		return reportHireError(stdout, stderr, err)
	}

	if isTerminal(stdout) && isTerminal(stderr) {
		parentID := result.ParentID
		if parentID == "" {
			parentID = result.Voices[0].EngagementID
		}
		writeHireHuman(stdout, stderr, result, opts.BlobRoot, hireDisplayBeadID(local, result.BeadID), parentID)
		return hireExitCode(result.Voices)
	}

	engagementIDs := make([]string, len(result.Voices))
	for i, v := range result.Voices {
		engagementIDs[i] = v.EngagementID
	}
	if result.ParentID != "" {
		fmt.Fprintf(stderr, "peer: hire %s\n", result.ParentID)
	}
	fmt.Fprintf(stderr, "peer: delegation %s engagement %s seat=%s voices=%d\n", result.DelegationID, strings.Join(engagementIDs, ","), seat, len(result.Voices))

	for _, v := range result.Voices {
		code := ""
		if v.Envelope != nil && v.Envelope.Error != nil && v.Envelope.Error.Code != "" {
			code = fmt.Sprintf(" code=%s", v.Envelope.Error.Code)
		}
		reason := ""
		if v.Envelope != nil && v.Envelope.Error != nil && v.Envelope.Error.Message != "" {
			reason = fmt.Sprintf(" reason=%q", v.Envelope.Error.Message)
		}
		fmt.Fprintf(stderr, "peer: hire voice %s workdir=%s refused=%v failed=%v%s%s\n", v.EngagementID, v.Workdir, v.Refused, v.Failed, code, reason)
		reportCaptureFailure(stderr, v.Envelope)
		writePeerNotes(stderr, v.Envelope)
	}
	if noneFinished(result) {
		fmt.Fprintf(stderr, "peer: hire gate: %v\n", gate.ErrNoneFinished)
	}
	if result.GateDecision != nil {
		winner := result.Voices[result.GateDecision.WinnerIndex]
		fmt.Fprintf(stderr, "peer: hire gate winner=%s source=%s reasoning=%q\n", winner.EngagementID, result.GateDecision.Source, result.GateDecision.Reasoning)
		for id, archived := range result.ArchivedLosers {
			fmt.Fprintf(stderr, "peer: hire loser %s archived: bundle=%s tar=%s\n", id, archived.Bundle.BundlePath, archived.Bundle.TarPath)
		}
	}
	if !local {
		fmt.Fprintln(stdout, result.BeadID)
	}
	for _, v := range result.Voices {
		uncaptured := resultread.CaptureFailed(v.Envelope)
		if v.Envelope != nil && v.Envelope.Response != nil && (v.Envelope.Status == envelope.StatusSuccess || uncaptured) {
			data, rerr := blob.ReadResponse(opts.BlobRoot, v.Envelope.Response.SHA256, v.Envelope.Response.BlobPath)
			if rerr == nil {
				label := v.EngagementID
				if uncaptured {
					label += " (uncaptured)"
				}
				fmt.Fprintf(stdout, "--- %s ---\n", label)
				writeAnswer(stdout, data)
			}
		}
	}

	return hireExitCode(result.Voices)
}

func noneFinished(result *engage.HireResult) bool {
	return len(result.Voices) > 1 && result.GateDecision == nil
}

// Refusal is also marked Failed by harvest. Count only non-refusal failures
// for precedence: an actual provider failure still wins in a mixed hire.
func hireExitCode(voices []*engage.HireVoice) int {
	anyRefused, anyFailed := false, false
	for _, voice := range voices {
		anyRefused = anyRefused || voice.Refused
		anyFailed = anyFailed || (voice.Failed && !voice.Refused)
	}
	switch {
	case anyRefused && !anyFailed:
		return exitRefused
	case anyFailed:
		return exitProviderFailed
	default:
		return exitOK
	}
}

func runHireReap(args []string, stdout, stderr *os.File) int {
	return runReap("hire reap", args, stdout, stderr)
}

func runHireFinish(args []string, stdout, stderr *os.File) int {
	devBuild, args, err := extractDevBuildFlag(args)
	if err != nil {
		reportCLIError(stderr, "hire finish", "command failed", err)
		return exitUsage
	}
	if code := devBuildGate(devBuild, stderr); code != exitOK {
		return code
	}
	if len(args) != 1 {
		fmt.Fprintln(stderr, "peer hire finish: name one <id>")
		return exitUsage
	}
	getenv := os.Getenv
	id, code, ok := resolveCLIDelegationID(stdout, stderr, "hire finish", registryRootFromEnv(getenv), args[0], false)
	if !ok {
		return code
	}
	args = []string{id}
	row, err := loadCLIEngagementToChange(registryRootFromEnv(getenv), args[0])
	if err != nil {
		reportIDCLIError(stdout, stderr, "hire finish", "engagement unavailable", args[0], err, false)
		return exitTransactionError
	}
	if code := storedLedgerGate("finish", hireNoBead(getenv, devBuild), row, stdout, stderr, false); code != exitOK {
		return code
	}
	opts := engage.HireOptions{
		RegistryRoot: registryRootFromEnv(getenv),
		BlobRoot:     blobRootFromEnv(getenv),
		EnvelopeRoot: envelopeRootFromEnv(getenv),
		RepoRoot:     ".",
		ArchiveRoot:  archiveRootFromEnv(getenv),
		LogDir:       logDirFromEnv(getenv),
		SessionID:    sessionIDFromEnv(getenv),
		RunID:        runIDFromEnv(getenv),
		Stderr:       stderr,
		Build:        hireBuildRecordForRow(row, devBuild),
	}
	if repoRoot, err := gitToplevel(); err == nil {
		opts.RepoRoot = repoRoot
	}
	if row.SkipsSharedLedger() {
		opts.BeadRunner = bead.NoopRunner{}
	} else {
		opts.BeadRunner = bead.CLIRunner{}
	}
	if opts.BeadActor, err = resolveHireActorMode("", row, getenv, devBuild); err != nil {
		reportCLIError(stderr, "hire finish", "refusing", err)
		return exitRefused
	}
	opts, err = prepareRecoveredHireOptions(context.Background(), row, opts)
	if err != nil {
		reportCLIError(stderr, "hire finish", "authority unavailable", err)
		return exitTransactionError
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		reportCLIError(stderr, "hire finish", "open event writer", err)
		return exitTransactionError
	}
	opts.Judge = savedHireJudge(row, opts, getenv)
	result, err := finishParentHire(context.Background(), opts, events, args[0])
	if err != nil {
		reportCLIError(stderr, "hire finish", "command failed", err)
		return exitTransactionError
	}
	fmt.Fprintf(stdout, "%s\n", args[0])
	for id, archived := range result.ArchivedLosers {
		fmt.Fprintf(stderr, "peer hire finish: archived %s: bundle=%s tar=%s\n", id, archived.Bundle.BundlePath, archived.Bundle.TarPath)
	}
	return exitOK
}

func runPromote(args []string, stdout, stderr *os.File) int {
	var parentBead string
	var positional []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--parent":
			i++
			if i >= len(args) {
				fmt.Fprintln(stderr, "peer promote: --parent requires a value")
				return exitUsage
			}
			parentBead = args[i]
		default:
			positional = append(positional, args[i])
		}
	}
	if len(positional) != 1 {
		fmt.Fprintln(stderr, "peer promote: name one <id>")
		return exitUsage
	}

	getenv := os.Getenv
	id, code, ok := resolveCLIDelegationID(stdout, stderr, "promote", registryRootFromEnv(getenv), positional[0], false)
	if !ok {
		return code
	}
	positional[0] = id
	if _, err := loadCLIEngagementToChange(registryRootFromEnv(getenv), positional[0]); err != nil {
		reportIDCLIError(stdout, stderr, "promote", "engagement unavailable", positional[0], err, false)
		return exitTransactionError
	}
	row, err := engage.Promote(positional[0], engage.PromoteOptions{
		RegistryRoot: registryRootFromEnv(getenv),
		BeadID:       parentBead,
	})
	if err != nil {
		reportCLIError(stderr, "promote", "could not promote engagement", err)
		return exitTransactionError
	}
	fmt.Fprintf(stdout, "%s can now be resumed\n", row.EngagementID)
	return exitOK
}

var runNudgeEngagement = engage.Nudge

func runNudge(args []string, stdout, stderr *os.File) int {
	briefFile, args, err := extractBriefFileFlag(args)
	if err != nil {
		reportCLIError(stderr, "nudge", "command failed", err)
		return exitUsage
	}
	jsonOut := false
	positional := make([]string, 0, len(args))
	for i, arg := range args {
		// "--" ends flag parsing so a message like "--json" or "--help"
		// stays literal.
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if arg == "--json" {
			jsonOut = true
			continue
		}
		if arg == "--help" || arg == "-h" {
			verbUsage(stdout, "nudge")
			return exitOK
		}
		positional = append(positional, arg)
	}
	valid := (briefFile == "" && len(positional) == 2) || (briefFile != "" && len(positional) == 1)
	if !valid {
		fmt.Fprintln(stderr, "peer nudge: missing message: peer nudge <id> \"<message>\", - or --brief-file <path>")
		if jsonOut {
			writeAskCLIError(stdout, "usage_error", "requires exactly two arguments: <engagement-id> \"<message>\"", "")
		}
		return exitUsage
	}
	id := positional[0]
	briefArg := ""
	if briefFile == "" {
		briefArg = positional[1]
	}
	if refusal := startDenyRefusal("nudge", stderr, nil); refusal != nil {
		if jsonOut {
			writeAskCLIError(stdout, refusal.Code, refusal.Error(), id)
		}
		return exitRefused
	}
	message, readCode, err := readBrief(briefArg, briefFile, os.Stdin)
	if err != nil {
		reportCLIError(stderr, "nudge", "could not read message", err)
		if jsonOut {
			kind := "usage_error"
			if readCode == exitTransactionError {
				kind = "input_read_failed"
			}
			writeAskCLIError(stdout, kind, cliErrorMessage("could not read message", err), "")
		}
		return readCode
	}

	getenv := os.Getenv
	if resolved, code, ok := resolveCLIDelegationID(stdout, stderr, "nudge", registryRootFromEnv(getenv), id, jsonOut); !ok {
		return code
	} else {
		id = resolved
	}
	row, err := loadCLIEngagementToChange(registryRootFromEnv(getenv), id)
	if err != nil {
		reportIDCLIError(stdout, stderr, "nudge", "engagement unavailable", id, err, jsonOut)
		return exitTransactionError
	}
	if err := panelVoicesHint(registryRootFromEnv(getenv), row, "nudge"); err != nil {
		reportIDCLIError(stdout, stderr, "nudge", "this is a panel", id, err, jsonOut)
		return exitUsage
	}
	repoRoot := ""
	if row.Verb == "hire" && row.Workdir != nil && *row.Workdir != "" {
		repoRoot, err = reporoot.ResolveStrict()
		if err != nil {
			reportCLIError(stderr, "nudge", "resolve repo root", err)
			if jsonOut {
				writeAskCLIError(stdout, "transaction_failed", cliErrorMessage("resolve repo root", err), id)
			}
			return exitTransactionError
		}
	}
	result, err := runNudgeEngagement(context.Background(), id, message, engage.NudgeOptions{
		RegistryRoot: registryRootFromEnv(getenv),
		BlobRoot:     blobRootFromEnv(getenv),
		EnvelopeRoot: envelopeRootFromEnv(getenv),
		LogDir:       logDirFromEnv(getenv),
		SessionID:    sessionIDFromEnv(getenv),
		RunID:        runIDFromEnv(getenv),
		RepoRoot:     repoRoot,
		Getenv:       getenv,
		Stderr:       stderr,
	})
	if err != nil {
		if code, ok := reportRoleError(stdout, stderr, "nudge", jsonOut, id, err); ok {
			return code
		}
		var notStarted *engage.NudgeNotStartedError
		if errors.As(err, &notStarted) && notStarted.Code != "" {
			reportCLIError(stderr, "nudge", notStarted.Code, errors.New(notStarted.Message))
			if jsonOut {
				writeAskCLIError(stdout, notStarted.Code, notStarted.Message, id)
			}
			return exitRefused
		}
		reportCLIError(stderr, "nudge", "could not resume engagement", err)
		if jsonOut {
			writeAskCLIError(stdout, "transaction_failed", cliErrorMessage("could not resume engagement", err), id)
		}
		return exitTransactionError
	}

	reportCaptureFailure(stderr, result.Envelope)
	if jsonOut {
		return writeCompletedTurn(stdout, stderr, result, false)
	}
	if askHumanView(stdout, stderr, result) {
		return writeAskHuman(stdout, stderr, result, "nudge")
	}
	printResult(stdout, stderr, result, "nudge")
	return askExitCode(result)
}

const exitHookBlock = 2

const peerFloorFile = ".peer-floor"

func harnessDeployCheck(stderr *os.File) int {
	data, err := os.ReadFile(peerFloorFile)
	if err != nil {
		return exitOK
	}
	floor := ""
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			floor = line
			break
		}
	}
	if floor == "" {
		return exitOK
	}
	if _, _, _, ok := buildinfo.ParseRelease(floor); !ok {
		fmt.Fprintf(stderr, "peer harness: ignoring %s: %q is not vMAJOR.MINOR.PATCH\n", peerFloorFile, floor)
		return exitOK
	}
	cmp, ok := buildinfo.CompareReleases(buildinfo.Version, floor)
	if !ok {
		fmt.Fprintf(stderr, "peer harness: this repo needs peer %s or later; this build has no version. Rebuild with make build\n", floor)
		return exitOK
	}
	if cmp < 0 {
		fmt.Fprintf(stderr, "peer harness: this peer is %s; the repo needs %s or later (%s)\nInstall it with make install from the release tag.\n", buildinfo.Version, floor, peerFloorFile)
		return exitHookBlock
	}
	return exitOK
}

func runHarness(args []string, stdout, stderr *os.File) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "peer harness: name a hook: pretooluse, subagentstop, workflow-pretooluse, workflow-posttooluse, workflow-notification or workflow-reap")
		return exitUsage
	}
	if code := harnessDeployCheck(stderr); code != exitOK {
		return code
	}
	switch args[0] {
	case "pretooluse":
		return runHarnessPreToolUse(stdout, stderr)
	case "subagentstop":
		return runHarnessSubagentStop(stdout, stderr)
	case "workflow-pretooluse":
		return runHarnessWorkflowPreToolUse(stderr)
	case "workflow-posttooluse":
		return runHarnessWorkflowPostToolUse(stderr)
	case "workflow-notification":
		return runHarnessWorkflowNotification(stderr)
	case "workflow-reap":
		return runHarnessWorkflowReap(stderr)
	default:
		fmt.Fprintf(stderr, "peer harness: unknown hook %q; use pretooluse, subagentstop, workflow-pretooluse, workflow-posttooluse, workflow-notification or workflow-reap\n", args[0])
		return exitUsage
	}
}

func runHarnessPreToolUse(stdout, stderr *os.File) int {
	var payload harnessdriver.PreToolUsePayload
	if err := json.NewDecoder(os.Stdin).Decode(&payload); err != nil {
		reportCLIError(stderr, "harness", "pretooluse: tool call blocked: decode stdin", err)
		return exitHookBlock
	}

	getenv := os.Getenv
	opts := harnessdriver.MintOptions{
		Payload:      payload,
		RegistryRoot: registryRootFromEnv(getenv),
		BlobRoot:     blobRootFromEnv(getenv),
		EnvelopeRoot: envelopeRootFromEnv(getenv),
		LogDir:       logDirFromEnv(getenv),
		RunID:        runIDFromEnv(getenv),
		Stderr:       stderr,
	}
	if policyJSON := getenv("PEER_HARNESS_POLICY"); policyJSON != "" {
		var policy fence.Request
		if err := json.Unmarshal([]byte(policyJSON), &policy); err != nil {
			reportCLIError(stderr, "harness", "pretooluse: tool call blocked: PEER_HARNESS_POLICY is not valid fence-request JSON", err)
			return exitHookBlock
		}
		opts.Policy = &policy
	}

	result, err := harnessdriver.MintOnPreToolUse(opts)
	if err != nil {
		reportCLIError(stderr, "harness", "pretooluse: tool call blocked: mint failed", err)
		return exitHookBlock
	}

	if !result.Allowed {
		fmt.Fprintf(stderr, "peer harness: engagement %s refused: %s\n", result.EngagementID, result.DenyReason)
		return exitHookBlock
	}

	out := map[string]interface{}{
		"hookSpecificOutput": map[string]interface{}{
			"hookEventName": "PreToolUse",
			"updatedInput":  result.UpdatedInput,
		},
	}
	enc := json.NewEncoder(stdout)
	if err := enc.Encode(out); err != nil {
		reportCLIError(stderr, "harness", "pretooluse: tool call blocked: encode hook output", err)
		return exitHookBlock
	}
	fmt.Fprintf(stderr, "peer: harness engagement %s started, answer expected at %s\n", result.EngagementID, result.HarvestPath)
	return exitOK
}

func runHarnessWorkflowPreToolUse(stderr *os.File) int {
	var payload harnessdriver.WorkflowPreToolUsePayload
	if err := json.NewDecoder(os.Stdin).Decode(&payload); err != nil {
		reportCLIError(stderr, "harness", "workflow-pretooluse: tool call blocked: decode stdin", err)
		return exitHookBlock
	}

	getenv := os.Getenv
	opts := harnessdriver.MintWorkflowOptions{
		Payload:             payload,
		RegistryRoot:        registryRootFromEnv(getenv),
		BlobRoot:            blobRootFromEnv(getenv),
		EnvelopeRoot:        envelopeRootFromEnv(getenv),
		LogDir:              logDirFromEnv(getenv),
		WorkflowPendingRoot: workflowPendingRootFromEnv(getenv),
		RunID:               runIDFromEnv(getenv),
		Stderr:              stderr,
	}
	if policyJSON := getenv("PEER_HARNESS_POLICY"); policyJSON != "" {
		var policy fence.Request
		if err := json.Unmarshal([]byte(policyJSON), &policy); err != nil {
			reportCLIError(stderr, "harness", "workflow-pretooluse: tool call blocked: PEER_HARNESS_POLICY is not valid fence-request JSON", err)
			return exitHookBlock
		}
		opts.Policy = &policy
	}

	result, err := harnessdriver.MintOnWorkflowPreToolUse(opts)
	if err != nil {
		reportCLIError(stderr, "harness", "workflow-pretooluse: tool call blocked: mint failed", err)
		return exitHookBlock
	}
	if !result.Allowed {
		fmt.Fprintf(stderr, "peer harness: workflow %s refused: %s\n", result.EngagementID, result.DenyReason)
		return exitHookBlock
	}
	fmt.Fprintf(stderr, "peer: harness workflow %s started\n", result.EngagementID)
	return exitOK
}

func runHarnessWorkflowPostToolUse(stderr *os.File) int {
	var payload harnessdriver.WorkflowPostToolUsePayload
	if err := json.NewDecoder(os.Stdin).Decode(&payload); err != nil {
		reportCLIError(stderr, "harness", "workflow-posttooluse: decode stdin", err)
		return exitTransactionError
	}

	getenv := os.Getenv
	result, err := harnessdriver.EnrichWorkflowPostToolUse(harnessdriver.WorkflowEnrichmentOptions{
		Payload:             payload,
		RegistryRoot:        registryRootFromEnv(getenv),
		LogDir:              logDirFromEnv(getenv),
		WorkflowPendingRoot: workflowPendingRootFromEnv(getenv),
		RunID:               runIDFromEnv(getenv),
		Stderr:              stderr,
	})
	if err != nil {
		reportCLIError(stderr, "harness", "workflow-posttooluse: enrichment failed", err)
		return exitTransactionError
	}
	if !result.Matched {
		return exitOK
	}
	fmt.Fprintf(stderr, "peer: harness workflow %s matched tool_use_id=%s; still running\n", result.EngagementID, payload.ToolUseID)
	return exitOK
}

func runHarnessWorkflowNotification(stderr *os.File) int {
	var payload harnessdriver.WorkflowNotificationPayload
	if err := json.NewDecoder(os.Stdin).Decode(&payload); err != nil {
		reportCLIError(stderr, "harness", "workflow-notification: ignored: decode stdin", err)
		return exitOK
	}
	getenv := os.Getenv
	result, err := harnessdriver.HandleWorkflowNotification(harnessdriver.WorkflowNotificationOptions{
		Payload:             payload,
		RegistryRoot:        registryRootFromEnv(getenv),
		BlobRoot:            blobRootFromEnv(getenv),
		EnvelopeRoot:        envelopeRootFromEnv(getenv),
		LogDir:              logDirFromEnv(getenv),
		WorkflowPendingRoot: workflowPendingRootFromEnv(getenv),
		RunID:               runIDFromEnv(getenv),
		Stderr:              stderr,
	})
	if err != nil {
		reportCLIError(stderr, "harness", "workflow-notification: ignored: terminus diagnostic", err)
		return exitOK
	}
	if !result.Matched {
		return exitOK
	}
	if result.Captured {
		fmt.Fprintf(stderr, "peer: harness workflow %s finished\n", result.EngagementID)
	}
	return exitOK
}

func runHarnessWorkflowReap(stderr *os.File) int {
	getenv := os.Getenv
	deadAfter, err := workflowDurationFromEnv(getenv, "PEER_WORKFLOW_DEAD_AFTER_MINUTES", reaper.DefaultWorkflowDeadAfter)
	if err != nil {
		reportCLIError(stderr, "harness", "harness workflow-reap", err)
		return exitTransactionError
	}
	unenrichedFloor, err := workflowDurationFromEnv(getenv, "PEER_WORKFLOW_UNENRICHED_AGE_MINUTES", reaper.DefaultUnenrichedWorkflowAgeFloor)
	if err != nil {
		reportCLIError(stderr, "harness", "harness workflow-reap", err)
		return exitTransactionError
	}
	result, err := reaper.SweepWorkflowBoundaries(reaper.WorkflowSweepOptions{
		RegistryRoot:        registryRootFromEnv(getenv),
		BlobRoot:            blobRootFromEnv(getenv),
		EnvelopeRoot:        envelopeRootFromEnv(getenv),
		LogDir:              logDirFromEnv(getenv),
		WorkflowPendingRoot: workflowPendingRootFromEnv(getenv),
		RunID:               runIDFromEnv(getenv),
		DeadAfter:           deadAfter,
		UnenrichedAgeFloor:  unenrichedFloor,
	})
	if err != nil {
		reportCLIError(stderr, "harness", "harness workflow-reap", err)
		return exitTransactionError
	}
	fmt.Fprintf(stderr, "peer: harness workflow-reap visited=%d captured=%d failed_fast=%d failed_orphaned=%d left_open=%d already_terminal=%d errors=%d\n", result.Visited, result.Captured, result.FailedFast, result.FailedOrphaned, result.LeftOpen, result.AlreadyTerminal, len(result.Errors))
	for _, e := range result.Errors {
		fmt.Fprintf(stderr, "peer: harness workflow-reap: %s: %s\n", e.EngagementID, e.Err)
	}
	if len(result.Errors) > 0 {
		return exitTransactionError
	}
	return exitOK
}

func runHarnessSubagentStop(stdout, stderr *os.File) int {
	var payload harnessdriver.SubagentStopPayload
	if err := json.NewDecoder(os.Stdin).Decode(&payload); err != nil {
		reportCLIError(stderr, "harness", "subagentstop: decode stdin", err)
		return exitTransactionError
	}

	getenv := os.Getenv
	opts := harnessdriver.HarvestOptions{
		Payload:             payload,
		RegistryRoot:        registryRootFromEnv(getenv),
		EnvelopeRoot:        envelopeRootFromEnv(getenv),
		BlobRoot:            blobRootFromEnv(getenv),
		LogDir:              logDirFromEnv(getenv),
		WorkflowPendingRoot: workflowPendingRootFromEnv(getenv),
		RunID:               runIDFromEnv(getenv),
	}

	result, err := harnessdriver.HarvestOnSubagentStop(opts)
	if err != nil {
		reportCLIError(stderr, "harness", "subagentstop: harvest failed", err)
		return exitTransactionError
	}
	if !result.Matched {
		fmt.Fprintf(stderr, "peer: harness subagentstop: no matching start for session=%s agent_type=%s; usage not recorded\n", payload.SessionID, payload.AgentType)
		return exitOK
	}
	if result.InteriorRecorded {
		fmt.Fprintf(stderr, "peer: harness workflow step %s recorded\n", result.EngagementID)
		return exitOK
	}
	fmt.Fprintf(stderr, "peer: harness engagement %s finished: captured=%v status=%s\n", result.EngagementID, result.Captured, result.Envelope.Status)
	return exitOK
}

func registryRootFromEnv(getenv func(string) string) string {
	return stateroot.Legacy(getenv, "PEER_REGISTRY_ROOT", "registry", nil)
}

func blobRootFromEnv(getenv func(string) string) string {
	return stateroot.Legacy(getenv, "PEER_BLOB_ROOT", "blobs", nil)
}

func envelopeRootFromEnv(getenv func(string) string) string {
	return stateroot.Legacy(getenv, "PEER_ENVELOPE_ROOT", "envelopes", nil)
}

func askScratchRoot(seat string, getenv func(string) string) string {
	root := scratchRootFromEnv(getenv)
	if seat == "gemini" {
		root = gemini.OutsideTemp(root, getenv)
	}
	return root
}

func scratchRootFromEnv(getenv func(string) string) string {
	return stateroot.Legacy(getenv, "PEER_SCRATCH_ROOT", "scratch", nil)
}

func askAtWorktreeRootFromEnv(getenv func(string) string) string {
	return stateroot.Legacy(getenv, "PEER_ASK_AT_WORKTREE_ROOT", "ask-at", nil)
}

func isAskAtWorktree(root, path string) bool {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absPath)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func workflowPendingRootFromEnv(getenv func(string) string) string {
	return stateroot.Legacy(getenv, "PEER_WORKFLOW_PENDING_ROOT", "harness-workflow-boundaries", nil)
}

func worktreeRootFromEnv(getenv func(string) string) string {
	return stateroot.Legacy(getenv, "PEER_WORKTREE_ROOT", "worktrees", nil)
}

func archiveRootFromEnv(getenv func(string) string) string {
	return stateroot.Legacy(getenv, "PEER_ARCHIVE_ROOT", "archive", nil)
}

func workflowDurationFromEnv(getenv func(string) string, name string, fallback time.Duration) (time.Duration, error) {
	raw := getenv(name)
	if raw == "" {
		return fallback, nil
	}
	minutes, err := strconv.Atoi(raw)
	if err != nil || minutes <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer number of minutes, got %q", name, raw)
	}
	return time.Duration(minutes) * time.Minute, nil
}

func sessionIDFromEnv(getenv func(string) string) string {
	if v := getenv("CLAUDE_SESSION_ID"); v != "" {
		return v
	}
	return fmt.Sprintf("session-%d", os.Getpid())
}

func gitToplevel() (string, error) {
	return reporoot.Resolve(), nil
}

func runIDFromEnv(getenv func(string) string) string {
	if v := getenv("PEERROBOTS_RUN_ID"); v != "" {
		return v
	}
	return fmt.Sprintf("run-%d", os.Getpid())
}

func runMCPServe(args []string, stdout, stderr *os.File) int {
	allow, limitsFile, err := parseMCPServeArgs(args)
	var limits role.Limits
	if err == nil {
		limits, err = setServerLimits(limitsFile)
	}
	if err != nil {
		fmt.Fprintf(stderr, "peer mcp-serve: %v\n", err)
		return exitUsage
	}
	srv := mcpserver.New(mcpserver.Config{
		AllowWorkdirs:   allow,
		Limits:          limits,
		Stdin:           os.Stdin,
		Stdout:          stdout,
		Stderr:          stderr,
		Getenv:          os.Getenv,
		RunCLI:          runMCPCLI,
		HireAvailable:   func() bool { return plannedHireAvailable(os.Getenv) },
		AttentionFooter: true,
	})
	if err := srv.Run(context.Background()); err != nil {
		reportCLIError(stderr, "mcp-serve", "mcp-serve", err)
		return exitTransactionError
	}
	return exitOK
}

func runInstall(args []string, stdout, stderr *os.File) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: peer install mcp [--runtime <name>] --dry-run")
		return exitUsage
	}
	switch args[0] {
	case "mcp":
		return runInstallMCP(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "peer install: unknown target %q; use mcp\n", args[0])
		return exitUsage
	}
}

var installMCPExecutable = os.Executable

func runInstallMCP(args []string, stdout, stderr *os.File) int {
	dryRun := false
	runtime := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--dry-run":
			dryRun = true
		case "--runtime":
			i++
			if i >= len(args) {
				fmt.Fprintln(stderr, "peer install mcp: --runtime requires a value")
				return exitUsage
			}
			runtime = args[i]
		default:
			fmt.Fprintf(stderr, "peer install mcp: unrecognized argument %q\n", args[i])
			return exitUsage
		}
	}

	command, err := installMCPExecutable()
	if err != nil {
		reportCLIError(stderr, "install mcp", "could not resolve this peer executable", err)
		return exitTransactionError
	}
	command = brewpath.Stable(command)
	result, err := mcpinstall.Install(mcpinstall.Options{
		Getenv:      os.Getenv,
		PeerCommand: command,
		Runtime:     runtime,
		DryRun:      dryRun,
	})
	var unknown mcpinstall.UnknownRuntimeError
	if errors.As(err, &unknown) {
		fmt.Fprintf(stderr, "peer install mcp: %v\n", err)
		return exitUsage
	}
	if err != nil {
		reportCLIError(stderr, "install mcp", "could not prepare MCP instructions", err)
		return exitTransactionError
	}

	switch result.Outcome {
	case mcpinstall.OutcomeWritten:
		fmt.Fprintf(stdout, "peer: registered MCP server %q in %s\n", result.ServerName, result.ConfigPath)
		return exitOK
	case mcpinstall.OutcomeUnchanged:
		fmt.Fprintf(stdout, "peer: MCP server %q already registered in %s (no change)\n", result.ServerName, result.ConfigPath)
		return exitOK
	case mcpinstall.OutcomeDryRun:
		fmt.Fprintf(stdout, "peer: dry-run: would register MCP server %q in %s\n", result.ServerName, result.ConfigPath)
		fmt.Fprintln(stdout, result.PreviewJSON)
		return exitOK
	case mcpinstall.OutcomeNoConfig:
		fmt.Fprintln(stderr, result.Message)
		if dryRun {
			return exitOK
		}
		fmt.Fprint(stderr, "\npeer install mcp: this command only prints the setup; pass --dry-run\n")
		return exitRefused
	default:
		fmt.Fprintln(stderr, "peer install mcp: unrecognized outcome")
		return exitTransactionError
	}
}

// engagementJob holds the handle that keeps a detached worker's named Job
// Object alive. It is never closed: the OS closes it when the worker exits,
// and the job's KILL_ON_JOB_CLOSE then reaps anything the worker left
// running. Closing it while the worker still runs would kill the worker.
var engagementJob *procjob.Job

func joinEngagementJob(engagementID string, stderr *os.File) {
	job, err := procjob.JoinNamed(procjob.EngagementJobName(engagementID))
	if err != nil {
		fmt.Fprintf(stderr, "peer: warning: kill may miss child processes of %s: %v\n", engagementID, err)
		return
	}
	engagementJob = job
}

func logDirFromEnv(getenv func(string) string) string { return stateroot.EventLogDir(getenv) }

func workerStateEnv(env []string, registryRoot, blobRoot, envelopeRoot, logDir string) []string {
	values := map[string]string{
		"PEERROBOTS_DIR": stateroot.Resolve(), "PEER_REGISTRY_ROOT": registryRoot, "PEER_BLOB_ROOT": blobRoot, "PEER_ENVELOPE_ROOT": envelopeRoot, "PEERROBOTS_LOG_DIR": logDir,
		"PEER_SCRATCH_ROOT": scratchRootFromEnv(os.Getenv), "PEER_WORKFLOW_PENDING_ROOT": workflowPendingRootFromEnv(os.Getenv), "PEER_WORKTREE_ROOT": worktreeRootFromEnv(os.Getenv), "PEER_ARCHIVE_ROOT": archiveRootFromEnv(os.Getenv),
		"PEER_ASK_AT_WORKTREE_ROOT": askAtWorktreeRootFromEnv(os.Getenv),
	}
	// Legacy split-store configurations keep their selected stores. All paths are
	// absolute so changing worker cwd cannot reinterpret any supervisor location.
	if os.Getenv("PEERROBOTS_DIR") == "" {
		for _, key := range []string{"PEER_REGISTRY_ROOT", "PEER_BLOB_ROOT", "PEER_ENVELOPE_ROOT", "PEER_SCRATCH_ROOT", "PEER_WORKTREE_ROOT", "PEER_ARCHIVE_ROOT", "PEER_WORKFLOW_PENDING_ROOT", "PEER_ASK_AT_WORKTREE_ROOT", "PEERROBOTS_LOG_DIR"} {
			if os.Getenv(key) != "" {
				values["PEERROBOTS_DIR"] = ""
				break
			}
		}
	}
	if values["PEERROBOTS_LOG_DIR"] == "" {
		values["PEERROBOTS_LOG_DIR"] = filepath.Join(stateroot.Resolve(), "events")
	}
	for key, value := range values {
		if value != "" {
			if abs, err := filepath.Abs(value); err == nil {
				value = abs
			}
		}
		values[key] = value
	}
	values[stateroot.WorkerDir] = ""
	if !stateroot.Chosen(os.Getenv) {
		values[stateroot.WorkerDir] = values["PEERROBOTS_DIR"]
	}
	out := inheritedWorkerEnv(env, values)
	for key, value := range values {
		out = append(out, key+"="+value)
	}
	return out
}

// inheritedWorkerEnv carries ambient state a detached worker needs while
// dropping parent-only fixture seams. PEER_ENGAGEMENT_ID makes every mint in
// a child collide with its parent's row; PEER_NOW would make an unrelated
// child status read inherit the parent's deterministic fixture clock.
func inheritedWorkerEnv(env []string, replacements map[string]string, extraExcluded ...string) []string {
	excluded := map[string]bool{
		"PEER_ENGAGEMENT_ID": true,
		"PEER_DELEGATION_ID": true,
		"PEER_NOW":           true,
	}
	for _, key := range extraExcluded {
		excluded[key] = true
	}
	out := make([]string, 0, len(env)+len(replacements))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if _, replace := replacements[key]; !replace && !excluded[key] {
			out = append(out, entry)
		}
	}
	return out
}

func runStateRoot(args []string, stdout, stderr *os.File) int {
	if len(args) != 0 {
		return exitUsage
	}
	fmt.Fprintln(stdout, stateroot.Resolve())
	return exitOK
}

func warnLegacyStateAliases(args []string, stderr io.Writer) {
	for _, arg := range args {
		if arg == "--session-hook" || arg == "--notify-hook" || arg == "--pretool-hook" || arg == "--posttool-hook" {
			return
		}
	}
	if len(args) > 0 && (args[0] == "harness" || strings.HasPrefix(args[0], "__")) {
		return
	}
	for _, key := range []string{"PEER_REGISTRY_ROOT", "PEER_BLOB_ROOT", "PEER_ENVELOPE_ROOT", "PEER_SCRATCH_ROOT", "PEER_WORKTREE_ROOT", "PEER_ARCHIVE_ROOT", "PEER_WORKFLOW_PENDING_ROOT", "PEERROBOTS_LOG_DIR"} {
		if os.Getenv(key) != "" {
			fmt.Fprintf(stderr, "peer: warning: %s is deprecated; use PEERROBOTS_DIR instead\n", key)
		}
	}
}

func writePeerNotes(w io.Writer, env *envelope.Envelope) {
	if env == nil {
		return
	}
	shown := []string{envelope.WarningCodeSearchedThroughPeer, envelope.WarningCodeNoGitIdentity, envelope.WarningCodeReadsClosed, envelope.WarningCodeEditsRefused}
	for _, warning := range env.Warnings {
		if slices.Contains(shown, warning.Code) {
			writeWrapped(w, "peer: ", warning.Message, outputWidth())
		}
	}
}

func writeReceiptLines(stderr *os.File, result *engage.AskResult) {
	env := result.Envelope
	width := outputWidth()
	id := result.DelegationID
	if id == "" {
		id = result.EngagementID
	}
	writeWrapped(stderr, "peer: ", fmt.Sprintf("%s %s, turn %d, delegation %s", env.Seat, env.Status, env.Turn, id), width)
	if result.EngagementID != "" && result.EngagementID != id {
		writeWrapped(stderr, "peer: ", "engagement "+result.EngagementID, width)
	}
	if env.Model.Observed != nil {
		writeWrapped(stderr, "peer: ", fmt.Sprintf("model requested=%s observed=%s verification=%s", env.Model.Requested, *env.Model.Observed, env.Model.Verification), width)
		writeModelProvenance(stderr, "peer: ", env.Model)
	} else {
		writeWrapped(stderr, "peer: ", fmt.Sprintf("model requested=%s observed=unverified", env.Model.Requested), width)
	}
	if result.EffortRequested != "" {
		writeWrapped(stderr, "peer: ", fmt.Sprintf("effort requested=%s", result.EffortRequested), width)
	}
	writePeerNotes(stderr, env)
	if fence.OnlyKnownSecretsGap(env.Fence) {
		writeWrapped(stderr, "peer: ", "not enforced: secrets", width)
	}
}
