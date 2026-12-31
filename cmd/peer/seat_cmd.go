package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/doctor"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	"github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
	"github.com/peerrobots/peerrobots/internal/peer/seatstore"
)

const seatVersionWait = 20 * time.Second

type seatArgs struct {
	verb, seat, from, to         string
	acceptUntested, dryRun, json bool
}

var seatVerbFlags = map[string][]string{
	"list":     {"--json"},
	"add":      {"--from", "--accept-untested"},
	"upgrade":  {"--from", "--accept-untested"},
	"rollback": {"--to"},
	"remove":   nil,
	"gc":       {"--dry-run"},
}

func parseSeatArgs(args []string) (seatArgs, error) {
	if len(args) == 0 {
		return seatArgs{}, errors.New("say what to do: list, add, upgrade, rollback, remove or gc")
	}
	p := seatArgs{verb: args[0]}
	allowed, ok := seatVerbFlags[p.verb]
	if !ok {
		return p, fmt.Errorf("unknown command %q", p.verb)
	}
	seen := map[string]bool{}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		name, value, inline := strings.Cut(arg, "=")
		if !strings.HasPrefix(arg, "-") {
			if p.seat != "" || p.verb == "list" || p.verb == "gc" {
				return p, fmt.Errorf("unexpected argument %q", arg)
			}
			p.seat = seats.Canonical(arg)
			continue
		}
		if !slices.Contains(allowed, name) {
			return p, fmt.Errorf("peer seat %s does not take %s", p.verb, name)
		}
		if seen[name] {
			return p, fmt.Errorf("%s may be given only once", name)
		}
		seen[name] = true
		if name == "--from" || name == "--to" {
			if !inline {
				if i++; i < len(args) {
					value = args[i]
				}
			}
			if value == "" || strings.HasPrefix(value, "-") {
				return p, fmt.Errorf("%s requires a value", name)
			}
			if name == "--from" {
				p.from = value
			} else {
				p.to = value
			}
			continue
		}
		if inline {
			return p, fmt.Errorf("%s does not take a value", name)
		}
		switch name {
		case "--accept-untested":
			p.acceptUntested = true
		case "--dry-run":
			p.dryRun = true
		case "--json":
			p.json = true
		}
	}
	if p.verb != "list" && p.verb != "gc" && !slices.Contains(seatstore.Seats, p.seat) {
		if p.seat == "" {
			return p, fmt.Errorf("name an agent: %s", strings.Join(seatstore.Seats, ", "))
		}
		return p, fmt.Errorf("unknown agent %q; the agents are %s", p.seat, strings.Join(seatstore.Seats, ", "))
	}
	return p, nil
}

var readSeatVersion = func(e seatstore.Entry) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), seatVersionWait)
	defer cancel()
	name, args := e.CommandPath(), []string{"--version"}
	if node := e.NodePath(); node != "" {
		name, args = node, []string{e.CommandPath(), "--version"}
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "AGY_CLI_DISABLE_AUTO_UPDATE=1")
	out, err := cmd.Output()
	return string(out), err
}

func checkSeatVersion(seat, raw string) (installed, tested string, ok bool) {
	switch seat {
	case "codex":
		d := codex.CheckCodexVersionFor(raw, runtime.GOOS)
		return d.Installed, d.Measured, !d.Drifted
	case "claude":
		d := claude.CheckClaudeVersionFor(raw, runtime.GOOS)
		return d.Installed, d.Measured, !d.Drifted
	case "gemini":
		d := gemini.CheckAgyVersionFor(raw, runtime.GOOS)
		return d.Installed, d.Pin, !d.Drifted
	default:
		d := copilot.CheckCopilotVersion(raw)
		return d.Installed, d.Measured, !d.Drifted
	}
}

func runSeat(args []string, stdout, stderr *os.File) int {
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			verbUsage(stdout, "seat")
			return exitOK
		}
	}
	p, err := parseSeatArgs(args)
	if err != nil {
		message := reportCLIError(stderr, "seat", "usage", err)
		if hasJSONFlag(args) {
			writeAskCLIError(stdout, "usage_error", message, "")
		}
		return exitUsage
	}
	store, err := seatstore.Open(os.Getenv)
	if err != nil {
		return seatFail(p, stdout, stderr, err)
	}
	switch p.verb {
	case "list":
		return runSeatList(store, p, stdout, stderr)
	case "add", "upgrade":
		return runSeatStore(store, p, stdout, stderr)
	case "rollback":
		return runSeatRollback(store, p, stdout, stderr)
	case "remove":
		released, err := store.Release(p.seat)
		if err != nil {
			return seatFail(p, stdout, stderr, err)
		}
		if !released {
			return seatRefuse(p, stderr, "not_stored", p.seat+" does not run a stored copy.")
		}
		fmt.Fprintf(stdout, "%s runs the installed CLI again\n", p.seat)
		return exitOK
	}
	return runSeatGC(store, p, stdout, stderr)
}

func seatFail(p seatArgs, stdout, stderr *os.File, err error) int {
	message := reportCLIError(stderr, "seat "+p.verb, "", err)
	if p.json {
		writeAskCLIError(stdout, "transaction_failed", message, "")
	}
	return exitTransactionError
}

func seatRefuse(p seatArgs, stderr *os.File, code, message string, next ...labelled) int {
	writeCodedError(stderr, "seat "+p.verb, code, message, next...)
	return exitRefused
}

func runSeatStore(store *seatstore.Store, p seatArgs, stdout, stderr *os.File) int {
	paths, err := seatpaths.Read(store.PathsFile)
	if err != nil {
		return seatFail(p, stdout, stderr, err)
	}
	was, stored := seatpaths.ParseStorePath(paths[seatstore.PathName(p.seat)])
	if p.verb == "add" && stored {
		return seatRefuse(p, stderr, "already_stored", p.seat+" already runs a stored copy.",
			labelled{label: "replace it", text: "peer seat upgrade " + p.seat, command: true})
	}
	if p.verb == "upgrade" && !stored {
		return seatRefuse(p, stderr, "not_stored", p.seat+" does not run a stored copy.",
			labelled{label: "store one", text: "peer seat add " + p.seat, command: true})
	}
	command, err := installedSeatCommand(store, p)
	if err != nil {
		return seatFail(p, stdout, stderr, err)
	}
	src, err := driver.StoreSource(p.seat, command, "node")
	if err != nil {
		var refusal *driver.SeatBinaryError
		if errors.As(err, &refusal) {
			return seatRefuse(p, stderr, string(refusal.Reason), refusal.Error())
		}
		return seatFail(p, stdout, stderr, err)
	}
	staged, err := store.Stage(p.seat, src)
	if err != nil {
		return seatFail(p, stdout, stderr, err)
	}
	defer func() {
		if err := staged.Discard(); err != nil {
			fmt.Fprintf(stderr, "peer seat %s: warning: %v\n", p.verb, err)
		}
	}()
	raw, err := readSeatVersion(staged.Entry)
	version, tested, ok := checkSeatVersion(p.seat, raw)
	if err != nil || version == "" {
		return seatRefuse(p, stderr, "version_unreadable",
			fmt.Sprintf("The copy of %s did not report a version, so it was not stored.", staged.Source))
	}
	if !ok && !p.acceptUntested {
		retry := []string{"seat", p.verb, p.seat, "--accept-untested"}
		if p.from != "" {
			retry = append(retry, "--from", p.from)
		}
		return seatRefuse(p, stderr, "untested_version",
			fmt.Sprintf("%s is version %s. peer was tested with %s on this system. Nothing was stored.", p.seat, version, tested),
			labelled{label: "store it anyway", text: doctor.ShellCommand(runtime.GOOS, "peer", retry...), command: true})
	}
	e, err := staged.Keep(version)
	if err != nil {
		return seatFail(p, stdout, stderr, err)
	}
	if stored && was.ID == e.ID {
		fmt.Fprintf(stdout, "%s %s is already stored  %s\n", p.seat, e.Version, e.ID[:8])
	} else {
		fmt.Fprintf(stdout, "%s now runs %s  %s\n", p.seat, e.Version, e.ID[:8])
	}
	if !ok {
		fmt.Fprintf(stderr, "peer was tested with %s %s, not %s; see peer doctor\n", p.seat, tested, version)
	}
	warnSeatOverride(p.seat, stderr)
	return exitOK
}

func warnSeatOverride(seat string, stderr *os.File) {
	if seat == "gemini" && os.Getenv("PEER_AGY_BIN") != "" {
		fmt.Fprintln(stderr, "PEER_AGY_BIN is set, so gemini runs that instead of the stored copy")
	}
}

func installedSeatCommand(store *seatstore.Store, p seatArgs) (string, error) {
	if p.from != "" {
		return filepath.Abs(p.from)
	}
	name := seatstore.PathName(p.seat)
	if path, err := exec.LookPath(name); err == nil {
		return filepath.Abs(path)
	}
	paths, err := seatpaths.Read(store.PathsFile)
	if err != nil {
		return "", err
	}
	recorded := paths[name]
	if _, stored := seatpaths.ParseStorePath(recorded); stored {
		if recorded, err = store.Outside(p.seat); err != nil {
			return "", err
		}
	}
	if recorded == "" {
		return "", fmt.Errorf("%s is not on PATH; install it or use --from <path>", name)
	}
	return recorded, nil
}

func runSeatRollback(store *seatstore.Store, p seatArgs, stdout, stderr *os.File) int {
	from, to, err := store.Rollback(p.seat, p.to)
	if errors.Is(err, seatstore.ErrNoPrevious) {
		return seatRefuse(p, stderr, "no_previous_copy", "There is no earlier stored copy of "+p.seat+" to go back to.")
	}
	if errors.Is(err, seatstore.ErrChanged) {
		return seatRefuse(p, stderr, "stored_copy_changed", err.Error())
	}
	if err != nil {
		return seatFail(p, stdout, stderr, err)
	}
	was := from.Version
	if was == "" {
		was = from.ID[:8]
	}
	fmt.Fprintf(stdout, "%s now runs %s  %s, was %s\n", p.seat, to.Version, to.ID[:8], was)
	warnSeatOverride(p.seat, stderr)
	return exitOK
}

func runSeatGC(store *seatstore.Store, p seatArgs, stdout, stderr *os.File) int {
	removed, err := store.GC(p.dryRun)
	var total int64
	verb := "removed"
	if p.dryRun {
		verb = "would remove"
	}
	for _, g := range removed {
		total += g.Bytes
		what := g.Version
		if what == "" {
			what = "incomplete copy"
		}
		fmt.Fprintf(stdout, "%s %s %s  %s\n", verb, g.Seat, what, humanBytes(g.Bytes))
	}
	if err != nil {
		return seatFail(p, stdout, stderr, err)
	}
	if len(removed) == 0 {
		fmt.Fprintln(stdout, "nothing to remove")
		return exitOK
	}
	fmt.Fprintf(stdout, "%s in total\n", humanBytes(total))
	return exitOK
}

type seatListEntry struct {
	ID       string `json:"id"`
	Version  string `json:"version"`
	Source   string `json:"source"`
	AddedAt  string `json:"added_at"`
	Selected bool   `json:"selected"`
}

type seatListRow struct {
	Seat       string          `json:"seat"`
	State      string          `json:"state"`
	Problem    string          `json:"problem,omitempty"`
	OverrideBy string          `json:"override_by,omitempty"`
	Entries    []seatListEntry `json:"entries"`
}

type seatListJSON struct {
	Kind  string        `json:"kind"`
	Root  string        `json:"root"`
	Seats []seatListRow `json:"seats"`
}

func runSeatList(store *seatstore.Store, p seatArgs, stdout, stderr *os.File) int {
	paths, err := seatpaths.Read(store.PathsFile)
	if err != nil {
		return seatFail(p, stdout, stderr, err)
	}
	out := seatListJSON{Kind: "seat_list", Root: store.Root}
	for _, seat := range seatstore.Seats {
		row := seatListRow{Seat: seat, State: "installed", Entries: []seatListEntry{}}
		selected := paths[seatstore.PathName(seat)]
		ref, stored := seatpaths.ParseStorePath(selected)
		if stored {
			row.State = "stored"
			if _, _, err := seatstore.CheckSelected(selected); err != nil {
				row.State, row.Problem = "damaged", err.Error()
			}
		}
		if seat == "gemini" && os.Getenv("PEER_AGY_BIN") != "" {
			row.OverrideBy = "PEER_AGY_BIN"
		}
		entries, _, err := store.List(seat)
		if err != nil {
			return seatFail(p, stdout, stderr, err)
		}
		for _, e := range entries {
			row.Entries = append(row.Entries, seatListEntry{ID: e.ID, Version: e.Version, Source: e.Source,
				AddedAt: e.AddedAt.Format(time.RFC3339), Selected: stored && e.ID == ref.ID})
		}
		out.Seats = append(out.Seats, row)
	}
	if p.json {
		if err := json.NewEncoder(stdout).Encode(out); err != nil {
			return seatFail(p, stdout, stderr, err)
		}
		return exitOK
	}
	for _, row := range out.Seats {
		writeSeatRow(stdout, row)
	}
	return exitOK
}

func writeSeatRow(stdout *os.File, row seatListRow) {
	tone := toneNone
	if row.State == "damaged" {
		tone = toneFailed
	}
	fmt.Fprintf(stdout, "%-8s %s\n", row.Seat, paint(stdout, tone, row.State))
	for _, e := range row.Entries {
		mark := " "
		if e.Selected {
			mark = "*"
		}
		fmt.Fprintf(stdout, "       %s %s  %s\n", mark, e.ID[:8], seatText(stdout, e.Version))
	}
	if row.Problem != "" {
		writeWrapped(stdout, "         ", row.Problem, pageWidth())
		fmt.Fprintf(stdout, "         peer seat upgrade %s\n", row.Seat)
	}
	if row.OverrideBy != "" {
		fmt.Fprintf(stdout, "         %s is set and runs instead\n", row.OverrideBy)
	}
}
