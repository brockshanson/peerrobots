// hire_harvest_cmd.go implements `peer hire harvest <parent-id>`:
// read-only — no registry write, no signal, no gate claim. Works whether
// the parent is live, stuck, or terminal. Output is
// stdout, `--json` or a human table, the existing `peer` convention — no
// side-channel report file.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
)

const defaultHarvestDiffMaxBytes = 64 << 10
const maxHarvestDiffMaxBytes = 1 << 20
const maxHarvestDiffOffset = 32 << 20

func runHireHarvest(args []string, stdout, stderr *os.File) int {
	harvestOpts, id, err := parseHireHarvestArgs(args)
	if err != nil {
		reportHireHarvestError(stdout, stderr, hasHireHarvestJSONFlag(args), "usage_error", err)
		return exitUsage
	}
	getenv := os.Getenv
	id, code, ok := resolveCLIDelegationID(stdout, stderr, "hire harvest", registryRootFromEnv(getenv), id, harvestOpts.JSON)
	if !ok {
		return code
	}
	if harvestOpts.DiffVoice != "" {
		if harvestOpts.DiffVoice, code, ok = resolveCLIDelegationID(stdout, stderr, "hire harvest", registryRootFromEnv(getenv), harvestOpts.DiffVoice, harvestOpts.JSON); !ok {
			return code
		}
	}
	if _, err := loadCLIEngagement(registryRootFromEnv(getenv), id); err != nil {
		reportIDCLIError(stdout, stderr, "hire harvest", "engagement unavailable", id, err, harvestOpts.JSON)
		return exitTransactionError
	}
	opts := engage.HireOptions{
		RegistryRoot: registryRootFromEnv(getenv),
		BlobRoot:     blobRootFromEnv(getenv),
		EnvelopeRoot: envelopeRootFromEnv(getenv),
		RepoRoot:     ".",
		Stderr:       stderr,
	}
	if repoRoot, err := gitToplevel(); err == nil {
		opts.RepoRoot = repoRoot
	}

	result, err := engage.HarvestParentHireWithOptions(context.Background(), opts, id, engage.HarvestOptions{
		DiffVoice: harvestOpts.DiffVoice,
		MaxBytes:  harvestOpts.MaxBytes,
		Offset:    harvestOpts.Offset,
	})
	if err != nil {
		reportHireHarvestError(stdout, stderr, harvestOpts.JSON, "transaction_failed", err)
		return exitTransactionError
	}

	if harvestOpts.JSON {
		enc := json.NewEncoder(stdout)
		if err := enc.Encode(result); err != nil {
			reportHireHarvestError(stdout, stderr, true, "transaction_failed", fmt.Errorf("encode: %w", err))
			return exitTransactionError
		}
		return exitOK
	}

	writeHarvestHuman(stdout, result)
	return exitOK
}

type hireHarvestArgs struct {
	JSON      bool
	DiffVoice string
	MaxBytes  int
	Offset    int
}

func parseHireHarvestArgs(args []string) (hireHarvestArgs, string, error) {
	parsed := hireHarvestArgs{MaxBytes: defaultHarvestDiffMaxBytes}
	positionals := make([]string, 0, 1)
	maxBytesSet := false
	offsetSet := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			if parsed.JSON {
				return hireHarvestArgs{}, "", fmt.Errorf("--json may be given only once")
			}
			parsed.JSON = true
		case "--diff-voice":
			if parsed.DiffVoice != "" {
				return hireHarvestArgs{}, "", fmt.Errorf("--diff-voice may be given only once")
			}
			i++
			if i == len(args) || args[i] == "" || strings.HasPrefix(args[i], "-") {
				return hireHarvestArgs{}, "", fmt.Errorf("--diff-voice requires an engagement id")
			}
			parsed.DiffVoice = args[i]
		case "--max-bytes":
			i++
			if i == len(args) {
				return hireHarvestArgs{}, "", fmt.Errorf("--max-bytes requires a positive integer")
			}
			maxBytes, err := strconv.Atoi(args[i])
			if err != nil || maxBytes <= 0 || maxBytes > maxHarvestDiffMaxBytes {
				return hireHarvestArgs{}, "", fmt.Errorf("--max-bytes requires an integer from 1 to %d", maxHarvestDiffMaxBytes)
			}
			parsed.MaxBytes = maxBytes
			maxBytesSet = true
		case "--offset":
			i++
			if i == len(args) {
				return hireHarvestArgs{}, "", fmt.Errorf("--offset requires a non-negative integer")
			}
			offset, err := strconv.Atoi(args[i])
			if err != nil || offset < 0 || offset > maxHarvestDiffOffset {
				return hireHarvestArgs{}, "", fmt.Errorf("--offset requires an integer from 0 to %d", maxHarvestDiffOffset)
			}
			parsed.Offset = offset
			offsetSet = true
		default:
			if strings.HasPrefix(args[i], "-") {
				return hireHarvestArgs{}, "", fmt.Errorf("unknown flag %s", args[i])
			}
			positionals = append(positionals, args[i])
		}
	}
	if parsed.DiffVoice == "" && (maxBytesSet || offsetSet) {
		return hireHarvestArgs{}, "", fmt.Errorf("--max-bytes and --offset require --diff-voice")
	}
	if parsed.DiffVoice != "" && parsed.Offset > maxHarvestDiffOffset-parsed.MaxBytes {
		return hireHarvestArgs{}, "", fmt.Errorf("--offset and --max-bytes exceed the maximum diff page range")
	}
	if len(positionals) != 1 {
		return hireHarvestArgs{}, "", fmt.Errorf("name one <id>")
	}
	return parsed, positionals[0], nil
}

func hasHireHarvestJSONFlag(args []string) bool {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--":
			return false
		case "--json":
			return true
		case "--diff-voice", "--max-bytes", "--offset":
			i++
		}
	}
	return false
}

func reportHireHarvestError(stdout, stderr *os.File, asJSON bool, code string, err error) {
	message := reportCLIError(stderr, "hire harvest", "command failed", err)
	if asJSON {
		writeAskCLIError(stdout, code, message, "")
	}
}

func printableString(value *string) string {
	if value == nil {
		return "null"
	}
	return *value
}

func extractJSONFlag(args []string) (asJSON bool, rest []string, err error) {
	rest = make([]string, 0, len(args))
	for _, arg := range args {
		switch arg {
		case "--json":
			if asJSON {
				return false, nil, fmt.Errorf("--json may be given only once")
			}
			asJSON = true
		default:
			rest = append(rest, arg)
		}
	}
	return asJSON, rest, nil
}
