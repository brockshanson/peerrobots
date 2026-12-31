package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/status"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func runWatch(args []string, stdout, stderr *os.File) int {
	parsed, err := watchFlags(args)
	if err != nil {
		reportCLIError(stderr, "watch", "command failed", err)
		return exitUsage
	}
	if parsed.help {
		verbUsage(stdout, "watch")
		return exitOK
	}
	if len(parsed.positional) > 1 {
		fmt.Fprintln(stderr, "peer watch: name at most one <id>")
		return exitUsage
	}

	getenv := os.Getenv
	opts := status.Options{
		RegistryRoot:    registryRootFromEnv(getenv),
		LogDir:          logDirFromEnv(getenv),
		EnvelopeRoot:    envelopeRootFromEnv(getenv),
		BlobRoot:        blobRootFromEnv(getenv),
		IncludeTerminal: true,
	}
	if len(parsed.positional) == 1 {
		id, code, ok := resolveCLIDelegationID(stdout, stderr, "watch", opts.RegistryRoot, parsed.positional[0], false)
		if !ok {
			return code
		}
		opts.EngagementID = id
	}

	baseline := opts.EngagementID == "" && !parsed.replay

	emitted := map[string]bool{}
	for poll := 0; parsed.maxPolls == 0 || poll < parsed.maxPolls; poll++ {
		report, err := status.Query(opts)
		if err != nil {
			var nf *status.ErrNotFound
			if errors.As(err, &nf) {
				reportIDCLIError(stdout, stderr, "watch", "registry unreadable", opts.EngagementID, err, false)
				return exitTransactionError
			}
			reportCLIError(stderr, "watch", "registry unreadable", err)
			return exitTransactionError
		}

		if poll == 0 {
			fmt.Fprintln(stderr, "peer watch: check peer status before acting on a line")
		}
		done := false
		seeding := baseline && poll == 0
		seeded := 0
		for i := range report.Snapshots {
			snap := &report.Snapshots[i]
			if opts.EngagementID == "" && snap.Harvested {
				continue
			}
			reason := watchReason(snap)
			if reason == "" {
				continue
			}
			key := snap.EngagementID + "\x00" + reason
			if emitted[key] {
				continue
			}
			emitted[key] = true
			if seeding {
				seeded++
				continue
			}
			line, ok := controlLine(snap.EngagementID, reason, status.VersionOf(*snap), snap.AttentionElapsedSeconds)
			if !ok {
				fmt.Fprintln(stderr, "peer watch: skipped a change with an unprintable id")
				continue
			}
			fmt.Fprintln(stdout, line)
			if opts.EngagementID != "" && watchTerminalReason(reason) {
				done = true
			}
		}
		if seeding && seeded > 0 {
			fmt.Fprintf(stderr, "peer watch: %d already finished or failed; --replay shows them\n", seeded)
		}
		if done || parsed.once {
			return exitOK
		}

		wait := parsed.interval
		if wait <= 0 {
			wait = report.Freshness.NextCheckAfterSeconds
		}
		if wait <= 0 {
			wait = 5
		}
		watchSleep(time.Duration(wait) * time.Second)
	}
	return exitOK
}

var watchSleep = time.Sleep

const (
	reasonTerminal     = "terminal"
	reasonFailed       = "failed"
	reasonCancelled    = "cancelled"
	reasonLost         = "lost"
	reasonNoSeatOutput = status.AttentionNoSeatOutput
)

var watchReasons = []string{reasonTerminal, reasonFailed, reasonCancelled, reasonLost, reasonNoSeatOutput}

func watchTerminalReason(reason string) bool {
	return reason == reasonTerminal || reason == reasonFailed || reason == reasonCancelled
}

func watchReason(s *status.Snapshot) string {
	switch s.State {
	case registry.StateError:
		return reasonFailed
	case registry.StateRetired:
		return reasonCancelled
	case registry.StateIdle:
		return reasonTerminal
	}
	if s.LeaseState == supervisor.StateAbandoned {
		return reasonLost
	}
	if s.AttentionReason == status.AttentionNoSeatOutput {
		return reasonNoSeatOutput
	}
	return ""
}

// controlToken is the charset a job id must fit to appear in a control line.
// It is deliberately narrower than "what the registry will store": the
// grammar is space-delimited and newline-delimited, so anything that could
// introduce either — or that could be mistaken for a second field — cannot
// cross. It also excludes '=' so a value can never look like a key.
var controlToken = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)

var controlVersion = regexp.MustCompile(`^v[12]:[0-9a-f]{1,64}$`)

func controlLine(id, reason, version string, elapsed ...int) (string, bool) {
	if !controlToken.MatchString(id) {
		return "", false
	}
	known := false
	for _, r := range watchReasons {
		if r == reason {
			known = true
			break
		}
	}
	if !known {
		return "", false
	}
	var b strings.Builder
	b.WriteString("PEER_ATTENTION job=")
	b.WriteString(id)
	b.WriteString(" reason=")
	b.WriteString(reason)
	if reason == reasonNoSeatOutput {
		if len(elapsed) == 0 || elapsed[0] < 0 {
			return "", false
		}
		b.WriteString(" elapsed=")
		b.WriteString(strconv.Itoa(elapsed[0]))
		b.WriteByte('s')
	}
	if controlVersion.MatchString(version) {
		b.WriteString(" version=")
		b.WriteString(version)
	}
	return b.String(), true
}

type watchArgs struct {
	help       bool
	once       bool
	replay     bool
	interval   int
	maxPolls   int
	positional []string
}

const watchUsage = `usage: peer watch [<id>] [--replay] [--once] [--interval <seconds>]
                  [--max-polls <n>] [--control-only]

  <id>                  watch one engagement: print its state now, exit when it
                        ends. Without an id, print changes from now on
  --replay              without an id: start with what is already true
  --once                check once and exit
  --interval <seconds>  time between checks; by default peer status decides
  --max-polls <n>       stop after n checks
  --control-only        accepted; this is the only mode
  -h, --help            show this message

OUTPUT
  PEER_ATTENTION job=<id> reason=<reason> [version=<token>] [elapsed=<n>s]

  reason is terminal, failed, cancelled, lost or no_seat_output. no_seat_output
  means nothing was heard for $PEER_FIRST_OUTPUT_DEADLINE (default 5m, 0 turns it
  off); the agent keeps running.

A line can repeat, arrive late or be missed. Run peer status before acting on it.
Acknowledged engagements are left out unless you name one. Lines never contain
agent output.
`

func watchFlags(args []string) (watchArgs, error) {
	var out watchArgs
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--control-only":
		case "--once":
			out.once = true
		case "--replay":
			out.replay = true
		case "--help", "-h":
			out.help = true
		case "--interval":
			if i+1 >= len(args) {
				return watchArgs{}, fmt.Errorf("--interval requires a value in seconds")
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 0 {
				return watchArgs{}, fmt.Errorf("--interval requires a non-negative whole number of seconds, got %q", args[i])
			}
			out.interval = n
		case "--max-polls":
			if i+1 >= len(args) {
				return watchArgs{}, fmt.Errorf("--max-polls requires a value")
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 0 {
				return watchArgs{}, fmt.Errorf("--max-polls requires a non-negative whole number, got %q", args[i])
			}
			out.maxPolls = n
		default:
			if strings.HasPrefix(arg, "-") && len(arg) > 1 {
				return watchArgs{}, fmt.Errorf("unknown flag %q", arg)
			}
			out.positional = append(out.positional, arg)
		}
	}
	return out, nil
}
