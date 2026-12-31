package main

import (
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/status"
)

var queryStatus = status.Query

func runStatus(args []string, stdout, stderr *os.File) int {
	parsed, err := statusFlags(args)
	if err != nil {
		reportCLIError(stderr, "status", "command failed", err)
		return exitUsage
	}
	if parsed.help {
		verbUsage(stdout, "status")
		return exitOK
	}
	if parsed.sessionHook {
		return runStatusSessionHook(parsed, stdout)
	}
	return runStatusParsed(parsed, stdout, stderr)
}

func runStatusSessionHook(parsed statusArgs, stdout *os.File) int {
	parsed.reconcileLine = true
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return exitOK
	}
	defer devnull.Close()
	_ = runStatusParsed(parsed, stdout, devnull)
	return exitOK
}

func runStatusParsed(parsed statusArgs, stdout, stderr *os.File) int {
	all, jsonOut, positional := parsed.all, parsed.jsonOut, parsed.positional
	if len(positional) > 1 {
		fmt.Fprintln(stderr, "peer status: takes one engagement id at most")
		return exitUsage
	}
	if (parsed.limit > 0 || parsed.cursor != "") && (!jsonOut || parsed.ifVersion != "" || parsed.since != "") {
		fmt.Fprintln(stderr, "peer status: --limit and --cursor need --json and do not combine with --if-version or --since")
		return exitUsage
	}
	if parsed.reconcileLine {
		switch {
		case jsonOut:
			fmt.Fprintln(stderr, "peer status: pass --reconcile-line or --json, not both")
			return exitUsage
		case all:
			fmt.Fprintln(stderr, "peer status: --reconcile-line does not combine with --all")
			return exitUsage
		case len(positional) == 1:
			fmt.Fprintln(stderr, "peer status: --reconcile-line takes no engagement id")
			return exitUsage
		}
	}
	if parsed.verbose && jsonOut {
		fmt.Fprintln(stderr, "peer status: --verbose does not combine with --json")
		return exitUsage
	}
	if parsed.verbose && parsed.reconcileLine {
		fmt.Fprintln(stderr, "peer status: --verbose does not combine with --reconcile-line")
		return exitUsage
	}

	getenv := os.Getenv
	now, err := statusNow(parsed, getenv)
	if err != nil {
		reportCLIError(stderr, "status", "command failed", err)
		return exitUsage
	}
	opts := status.Options{
		RegistryRoot:     registryRootFromEnv(getenv),
		LogDir:           logDirFromEnv(getenv),
		EnvelopeRoot:     envelopeRootFromEnv(getenv),
		BlobRoot:         blobRootFromEnv(getenv),
		IncludeTerminal:  all,
		SinceCursor:      parsed.since,
		IfVersion:        parsed.ifVersion,
		SkipChangedPaths: parsed.reconcileLine,
	}
	if now != nil {
		opts.Now = now
	}
	if len(positional) == 1 {
		resolved, code, ok := resolveCLIDelegationID(stdout, stderr, "status", opts.RegistryRoot, positional[0], jsonOut)
		if !ok {
			return code
		}
		opts.EngagementID = resolved
		opts.IncludeTerminal = true
	}

	listing := !jsonOut && !parsed.verbose && !parsed.reconcileLine
	if listing && parsed.ifVersion == "" {
		clock := time.Now
		if now != nil {
			clock = now
		}
		opts.FinishedSince = clock().Add(-finishedWindow)
	}

	report, err := queryStatus(opts)
	if err != nil {
		var nf *status.ErrNotFound
		if errors.As(err, &nf) {
			reportIDCLIError(stdout, stderr, "status", "registry unreadable", opts.EngagementID, err, parsed.jsonOut)
			return exitTransactionError
		}
		reportIDCLIError(stdout, stderr, "status", "registry unreadable", opts.EngagementID, err, jsonOut)
		return exitTransactionError
	}

	if parsed.reconcileLine {
		if line, ok := status.FormatReconcileLine(report); ok {
			fmt.Fprintln(stdout, line)
		}
		return exitOK
	}

	if jsonOut && (parsed.limit > 0 || parsed.cursor != "") {
		if err := status.Page(report, status.PageView{EngagementID: opts.EngagementID, All: all}, parsed.limit, parsed.cursor); err != nil {
			reportIDCLIError(stdout, stderr, "status", "status page unavailable", opts.EngagementID, err, true)
			if errors.Is(err, status.ErrStaleCursor) {
				return exitTransactionError
			}
			return exitUsage
		}
	}
	if jsonOut {
		out, err := status.FormatJSON(report)
		if err != nil {
			reportCLIError(stderr, "status", "format json", err)
			return exitTransactionError
		}
		fmt.Fprint(stdout, out)
		return exitOK
	}

	if listing {
		if len(positional) == 1 {
			writeStatusDetail(stdout, report, resultEnvelopeRoot(getenv))
			return exitOK
		}
		writeStatusList(stdout, report, resultEnvelopeRoot(getenv))
	} else if len(positional) == 1 {
		fmt.Fprint(stdout, status.FormatDetail(report, true))
		if !report.Unchanged && len(report.Snapshots) == 1 && report.Snapshots[0].Panel != nil {
			writeLabelled(stdout, statusVoices(stdout, &report.Snapshots[0])...)
		}
		fmt.Fprintf(stdout, "state_root: %s\n", stateroot.Resolve())
		return exitOK
	} else {
		fmt.Fprint(stdout, status.FormatTable(report, true))
		fmt.Fprintf(stdout, "state_root: %s\n", stateroot.Resolve())
	}
	footerNow := statusFooterNow()
	if now != nil {
		footerNow = now()
	}
	writeOldFailureFooter(stdout, report, opts.RegistryRoot, footerNow)
	return exitOK
}

type statusArgs struct {
	all           bool
	jsonOut       bool
	verbose       bool
	help          bool
	reconcileLine bool
	sessionHook   bool
	since         string
	ifVersion     string
	now           string
	nowSet        bool
	positional    []string

	limit  int
	cursor string
}

const statusUsage = `usage: peer status [<id>] [--all] [--verbose] [--json]
       peer status --json [--limit <n> [--cursor <token>]]
       peer status --reconcile-line | --session-hook

NEEDS YOU puts failures and lost jobs first, then recent answers you haven't
marked as seen. RUNNING and FINISHED follow. Finished work is newest first
within each group. JSON keeps engagement id order for paging.

  <id>                  show one engagement
  --all                 include older and acknowledged engagements
  --verbose             add ids, timestamps and cursors
  --json                one JSON object, with full ids. status_version,
                        checked_at and next_check_after are always present
  --limit <n>           with --json: at most n rows, 1 to 100. next_cursor is set
                        when there are more
  --cursor <token>      with --json: the next page, same flags. Refused when the
                        list has changed; start again without it
  --since <cursor>      count events since an earlier snapshot
  --if-version <token>  return "unchanged" and no rows when nothing has changed.
                        An unknown token returns the full list
  --reconcile-line      one line naming open engagements, or nothing. For session
                        start hooks. Not with an id, --all or --json
  --session-hook        as --reconcile-line, never writes stderr, always exits 0
  --now <RFC3339>       clock override for tests; also $PEER_NOW
  -h, --help            show this message

Read-only. Exits 0 when it could read the records, whatever they say.

A running agent with no output after $PEER_FIRST_OUTPUT_DEADLINE (default 5m, 0
turns it off) is marked no_seat_output. It keeps running.

Raw events: peer events <id>.
`

func statusFlags(args []string) (statusArgs, error) {
	var out statusArgs
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--all":
			out.all = true
		case "--json":
			out.jsonOut = true
		case "--verbose":
			out.verbose = true
		case "--reconcile-line":
			out.reconcileLine = true
		case "--session-hook":
			out.sessionHook = true
		case "--help", "-h":
			out.help = true
		case "--since":
			if i+1 >= len(args) {
				return statusArgs{}, fmt.Errorf("--since requires a cursor value")
			}
			i++
			out.since = args[i]
		case "--limit":
			if i+1 >= len(args) {
				return statusArgs{}, fmt.Errorf("--limit requires a row count")
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 1 || n > status.MaxPageLimit {
				return statusArgs{}, fmt.Errorf("--limit takes 1..%d, got %q", status.MaxPageLimit, args[i])
			}
			out.limit = n
		case "--cursor":
			if i+1 >= len(args) {
				return statusArgs{}, fmt.Errorf("--cursor requires a next_cursor token")
			}
			i++
			out.cursor = args[i]
		case "--if-version":
			if i+1 >= len(args) {
				return statusArgs{}, fmt.Errorf("--if-version requires a status_version token")
			}
			i++
			out.ifVersion = args[i]
		case "--now":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") || args[i+1] == "" {
				return statusArgs{}, fmt.Errorf("--now requires an RFC3339 timestamp")
			}
			i++
			out.now = args[i]
			out.nowSet = true
		default:
			if strings.HasPrefix(arg, "--") {
				return statusArgs{}, fmt.Errorf("unknown flag %q", arg)
			}
			if strings.HasPrefix(arg, "-") && len(arg) > 1 {
				return statusArgs{}, fmt.Errorf("unknown flag %q", arg)
			}
			out.positional = append(out.positional, arg)
		}
	}
	return out, nil
}

func statusNow(parsed statusArgs, getenv func(string) string) (func() time.Time, error) {
	source, raw := "PEER_NOW", getenv("PEER_NOW")
	if parsed.nowSet {
		source, raw = "--now", parsed.now
	}
	if raw == "" {
		return nil, nil
	}
	now, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, fmt.Errorf("%s must be an RFC3339 timestamp", source)
	}
	now = now.UTC()
	return func() time.Time { return now }, nil
}
