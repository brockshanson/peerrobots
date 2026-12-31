package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
	"github.com/peerrobots/peerrobots/internal/peer/setup"
)

func runPlugin(args []string, stdout, stderr *os.File) int {
	if len(args) == 0 || args[0] != "emit" {
		return exitUsage
	}
	parsed, err := pluginEmitFlags(args[1:])
	if err != nil {
		reportCLIError(stderr, "plugin", "plugin emit", err)
		return exitUsage
	}
	if parsed.help {
		verbUsage(stdout, "plugin")
		return exitOK
	}
	if parsed.host == "" || parsed.payload == "" || parsed.out == "" {
		fmt.Fprintln(stderr, "peer plugin: emit: --host, --payload, and --out are all required")
		return exitUsage
	}

	unlock, err := setup.LockBridgeOutput(parsed.out)
	if err == nil {
		defer unlock()
	} else if !errors.Is(err, os.ErrPermission) {
		reportCLIError(stderr, "plugin", "plugin emit: lock output", err)
		return exitTransactionError
	}

	omitted, err := pluginpkg.Emit(parsed.payload, parsed.host, parsed.out, pluginpkg.WithHostVersion(parsed.hostVersion))
	if err != nil {
		reportCLIError(stderr, "plugin", "plugin emit", err)
		return exitTransactionError
	}
	fmt.Fprintf(stdout, "peer: plugin emit: wrote %s plugin to %s\n", parsed.host, parsed.out)
	for _, o := range omitted {
		fmt.Fprintf(stderr, "peer plugin emit: warning: %s\n", o)
	}

	if parsed.marketplace != "" {
		if parsed.host != "claude" {
			fmt.Fprintf(stderr, "peer plugin: emit: --marketplace works only with --host claude, not %q\n", parsed.host)
			return exitUsage
		}
		if err := pluginpkg.WriteClaudeMarketplaceFor(parsed.marketplace, parsed.out, parsed.marketplaceName, parsed.marketplaceOwner); err != nil {
			reportCLIError(stderr, "plugin", "plugin emit: write marketplace", err)
			return exitTransactionError
		}
		fmt.Fprintf(stdout, "peer: plugin emit: wrote marketplace metadata to %s\n", parsed.marketplace)
	}

	return exitOK
}

type pluginEmitArgs struct {
	host             string
	payload          string
	out              string
	hostVersion      string
	marketplace      string
	marketplaceName  string
	marketplaceOwner string
	help             bool
}

const pluginUsage = `usage: peer plugin emit --host <id> --payload <dir> --out <dir>
                        [--host-version <version>] [--marketplace <dir>]
                        [--marketplace-name <name>] [--marketplace-owner <name>]

  --host <id>                 claude or agy
  --payload <dir>             plugin payload, such as plugin/payload
  --out <dir>                 directory to write
  --host-version <version>    host version to record (default: unknown)
  --marketplace <dir>         also write .claude-plugin/marketplace.json here.
                              claude only; --out must be inside this directory
  --marketplace-name <name>   marketplace name (default: peer-marketplace)
  --marketplace-owner <name>  marketplace owner (default: PeerRobots)
  -h, --help                  show this message
`

func pluginEmitFlags(args []string) (pluginEmitArgs, error) {
	out := pluginEmitArgs{
		marketplaceName:  "peer-marketplace",
		marketplaceOwner: "PeerRobots",
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		next := func(flag string) (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s requires a value", flag)
			}
			i++
			return args[i], nil
		}
		switch arg {
		case "--host":
			v, err := next(arg)
			if err != nil {
				return pluginEmitArgs{}, err
			}
			out.host = v
		case "--host-version":
			v, err := next(arg)
			if err != nil {
				return pluginEmitArgs{}, err
			}
			out.hostVersion = v
		case "--payload":
			v, err := next(arg)
			if err != nil {
				return pluginEmitArgs{}, err
			}
			out.payload = v
		case "--out":
			v, err := next(arg)
			if err != nil {
				return pluginEmitArgs{}, err
			}
			out.out = v
		case "--marketplace":
			v, err := next(arg)
			if err != nil {
				return pluginEmitArgs{}, err
			}
			out.marketplace = v
		case "--marketplace-name":
			v, err := next(arg)
			if err != nil {
				return pluginEmitArgs{}, err
			}
			out.marketplaceName = v
		case "--marketplace-owner":
			v, err := next(arg)
			if err != nil {
				return pluginEmitArgs{}, err
			}
			out.marketplaceOwner = v
		case "--help", "-h":
			out.help = true
		default:
			return pluginEmitArgs{}, fmt.Errorf("unknown flag %q", arg)
		}
	}
	return out, nil
}
