package main

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func runAck(args []string, stdout, stderr *os.File) int {
	parsed, err := ackFlags(args)
	if err != nil {
		reportCLIError(stderr, "ack", "command failed", err)
		return exitUsage
	}
	if parsed.help {
		verbUsage(stdout, "ack")
		return exitOK
	}
	switch {
	case parsed.all && len(parsed.positional) > 0:
		fmt.Fprintln(stderr, "peer ack: --all takes no <id>")
		return exitUsage
	case !parsed.all && len(parsed.positional) == 0:
		fmt.Fprintln(stderr, "peer ack: name an <id>, or use --all")
		return exitUsage
	}

	root := registryRootFromEnv(os.Getenv)

	ids := parsed.positional
	if parsed.all {
		listed, err := ackListRegistry(root)
		if err != nil {
			reportCLIError(stderr, "ack", "registry unreadable", err)
			return exitTransactionError
		}
		ids = listed
	}

	now := time.Now().UTC().Format(time.RFC3339)
	var changed, already, skipped, failed int
	for _, id := range ids {
		resolved, _, ok := resolveCLIDelegationID(stdout, stderr, "ack", root, id, false)
		if !ok {
			failed++
			continue
		}
		id = resolved
		if _, err := loadCLIEngagement(root, id); err != nil {
			reportIDCLIError(stdout, stderr, "ack", "engagement unavailable", id, err, false)
			failed++
			continue
		}
		outcome, err := ackOne(root, id, now, parsed.undo, parsed.all)
		if err != nil {
			reportCLIError(stderr, "ack", "could not acknowledge engagement", err)
			failed++
			continue
		}
		switch outcome {
		case ackChanged:
			changed++
			if parsed.undo {
				fmt.Fprintf(stdout, "%s back on the list\n", id)
			} else {
				fmt.Fprintf(stdout, "%s marked as seen\n", id)
			}
		case ackNoop:
			already++
		case ackSkipped:
			skipped++
		}
	}

	if already > 0 {
		fmt.Fprintf(stderr, "peer ack: %d unchanged\n", already)
	}
	if skipped > 0 {
		fmt.Fprintf(stderr, "peer ack: %d still running, skipped\n", skipped)
	}
	if changed == 0 && failed == 0 {
		fmt.Fprintln(stderr, "peer ack: nothing changed")
	}
	if failed > 0 {
		return exitTransactionError
	}
	return exitOK
}

type ackOutcome int

const (
	ackChanged ackOutcome = iota
	ackNoop
	ackSkipped
)

func ackOne(root, id, now string, undo, bulk bool) (ackOutcome, error) {
	outcome := ackChanged
	_, err := registry.Update(root, id, func(r *registry.Row) error {
		acked := r.HarvestedAt != nil && *r.HarvestedAt != ""
		if undo {
			if !acked {
				outcome = ackNoop
				return errAckNoWrite
			}
			r.HarvestedAt = nil
			return nil
		}
		if acked {
			outcome = ackNoop
			return errAckNoWrite
		}
		if !r.State.Terminal() {
			if bulk {
				outcome = ackSkipped
				return errAckNoWrite
			}
			return fmt.Errorf("still running; wait for it with peer wait, or stop it with peer %s kill", r.Verb)
		}
		stamp := now
		r.HarvestedAt = &stamp
		return nil
	})
	if err != nil && err != errAckNoWrite {
		return ackChanged, err
	}
	return outcome, nil
}

var errAckNoWrite = fmt.Errorf("ack: no change")

func ackListRegistry(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !registry.IsRowFileName(name) {
			continue
		}
		ids = append(ids, strings.TrimSuffix(name, ".json"))
	}
	sort.Strings(ids)
	return ids, nil
}

type ackArgs struct {
	help       bool
	all        bool
	undo       bool
	positional []string
}

const ackUsage = `usage: peer ack <id>... [--undo]
       peer ack --all [--undo]

Mark finished work as seen. It leaves peer status, peer watch and the session
start line. peer status --all still lists it.

  <id>...     one or more engagements. A running one is refused
  --all       every finished engagement; running ones are skipped
  --undo      put it back on the list; --unack does the same
  -h, --help  show this message

Repeating it is harmless and keeps the first time.
`

func ackFlags(args []string) (ackArgs, error) {
	var out ackArgs
	for _, arg := range args {
		switch arg {
		case "--all":
			out.all = true
		case "--undo", "--unack":
			out.undo = true
		case "--help", "-h":
			out.help = true
		default:
			if strings.HasPrefix(arg, "-") && len(arg) > 1 {
				return ackArgs{}, fmt.Errorf("unknown flag %q", arg)
			}
			out.positional = append(out.positional, arg)
		}
	}
	return out, nil
}
