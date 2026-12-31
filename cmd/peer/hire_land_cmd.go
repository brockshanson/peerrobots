// hire_land_cmd.go implements `peer hire land <id>`, which asks, and the
// --preview and --apply pair it is made of: the local-only, receipted
// transaction in engage/hire_land.go. It never pushes.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
)

var previewHireLand = engage.PreviewHireLand

var applyHireLand = engage.ApplyHireLand

type hireLandArgs struct {
	JSON    bool
	Preview bool
	Keep    bool
	Apply   string
	Voice   string
}

func parseHireLandArgs(args []string) (hireLandArgs, string, error) {
	var parsed hireLandArgs
	var positionals []string
	value := func(i *int, flag string) (string, error) {
		*i++
		if *i == len(args) || args[*i] == "" {
			return "", fmt.Errorf("%s requires a value", flag)
		}
		return args[*i], nil
	}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			if parsed.JSON {
				return hireLandArgs{}, "", fmt.Errorf("--json may be given only once")
			}
			parsed.JSON = true
		case "--preview":
			if parsed.Preview {
				return hireLandArgs{}, "", fmt.Errorf("--preview may be given only once")
			}
			parsed.Preview = true
		case "--keep-worktree":
			if parsed.Keep {
				return hireLandArgs{}, "", fmt.Errorf("--keep-worktree may be given only once")
			}
			parsed.Keep = true
		case "--apply", "--voice":
			flag := args[i]
			v, err := value(&i, flag)
			if err != nil {
				return hireLandArgs{}, "", err
			}
			target := &parsed.Apply
			if flag == "--voice" {
				target = &parsed.Voice
			}
			if *target != "" {
				return hireLandArgs{}, "", fmt.Errorf("%s may be given only once", flag)
			}
			*target = v
		default:
			if strings.HasPrefix(args[i], "--") {
				return hireLandArgs{}, "", fmt.Errorf("unknown flag %s", args[i])
			}
			positionals = append(positionals, args[i])
		}
	}
	if parsed.Preview && parsed.Apply != "" {
		return hireLandArgs{}, "", fmt.Errorf("pass exactly one of --preview or --apply <preview-id>")
	}
	if parsed.Apply != "" && parsed.Keep {
		return hireLandArgs{}, "", fmt.Errorf("--keep-worktree goes with --preview")
	}
	if parsed.Apply != "" && parsed.Voice != "" {
		return hireLandArgs{}, "", fmt.Errorf("--voice goes with --preview")
	}
	if len(positionals) != 1 {
		return hireLandArgs{}, "", fmt.Errorf("name one <id>")
	}
	return parsed, positionals[0], nil
}

func runHireLand(args []string, stdout, stderr *os.File) int {
	parsed, id, err := parseHireLandArgs(args)
	asks := !parsed.Preview && parsed.Apply == ""
	if err == nil && asks && (parsed.JSON || !canAsk(stdout)) {
		err = errLandNeedsTerminal
	}
	if err != nil {
		reportHireLandError(stdout, stderr, hasJSONFlag(args), "usage_error", err)
		return exitUsage
	}
	getenv := os.Getenv
	id, code, ok := resolveCLIDelegationID(stdout, stderr, "hire land", registryRootFromEnv(getenv), id, parsed.JSON)
	if !ok {
		return code
	}
	if parsed.Voice != "" {
		if parsed.Voice, code, ok = resolveCLIDelegationID(stdout, stderr, "hire land", registryRootFromEnv(getenv), parsed.Voice, parsed.JSON); !ok {
			return code
		}
	}
	row, err := loadCLIEngagementToChange(registryRootFromEnv(getenv), id)
	if err != nil {
		reportIDCLIError(stdout, stderr, "hire land", "engagement unavailable", id, err, parsed.JSON)
		return exitTransactionError
	}
	if code := storedLedgerGate("land", false, row, stdout, stderr, parsed.JSON); code != exitOK {
		return code
	}
	opts := engage.HireOptions{
		RegistryRoot: registryRootFromEnv(getenv),
		BlobRoot:     blobRootFromEnv(getenv),
		EnvelopeRoot: envelopeRootFromEnv(getenv),
		WorktreeRoot: worktreeRootFromEnv(getenv),
		ArchiveRoot:  archiveRootFromEnv(getenv),
		LogDir:       logDirFromEnv(getenv),
		SessionID:    sessionIDFromEnv(getenv),
		RunID:        runIDFromEnv(getenv),
		RepoRoot:     ".",
		Stderr:       stderr,
		BeadRunner:   bead.CLIRunner{},
	}
	if row.SkipsSharedLedger() {
		opts.BeadRunner = bead.NoopRunner{}
	}
	if repoRoot, err := gitToplevel(); err == nil {
		opts.RepoRoot = repoRoot
	}
	lo := engage.HireLandOptions{Voice: parsed.Voice, KeepWorktree: parsed.Keep}
	if asks {
		return runHireLandAsk(opts, id, lo, stdout, stderr)
	}
	var result interface{}
	if parsed.Preview {
		result, err = previewHireLand(context.Background(), opts, id, lo)
	} else {
		result, err = applyHireLand(context.Background(), opts, id, parsed.Apply, lo)
	}
	if err != nil {
		return reportLandFailure(stdout, stderr, parsed.JSON, err)
	}
	if parsed.JSON {
		if err := json.NewEncoder(stdout).Encode(result); err != nil {
			reportHireLandError(stdout, stderr, true, "transaction_failed", fmt.Errorf("encode: %w", err))
			return exitTransactionError
		}
		return exitOK
	}
	switch r := result.(type) {
	case *engage.HireLandPreview:
		if code := writeLandPage(stdout, stderr, opts, r, false); code != exitOK {
			return code
		}
		writeLandPreview(stdout, id, r)
	case *engage.HireLandReceipt:
		writeLandReceipt(stdout, r)
	}
	return exitOK
}

func reportHireLandError(stdout, stderr *os.File, asJSON bool, code string, err error) {
	message := reportCLIError(stderr, "hire land", "command failed", err)
	if asJSON {
		writeAskCLIError(stdout, code, message, "")
	}
}
