// Command preflight is the repo-local release gate.
//
// The actual `release` binary (changelog + tag + commit) is a global tool
// (~/.local/bin/release, from the operator's dotfiles) and is not this
// repo's to change. What this repo owns is the measured CLI pins and the
// checklist step that runs before `release`: this binary. release REFUSES
// outright on a checked seat's pin drift; a seat-specific override FLAG is
// the only escape, and using it must be loud and recorded.
//
// This file holds three points, kept here because they are easy to
// silently regress:
//   - NO env-var override. An env var in a shell rc is a silent, permanent
//     override — the opposite of "explicit flag" — so each
//     `--allow-<seat>-drift` flag is the ONLY way to proceed for that seat.
//   - An audit-log write failure REFUSES (exit 1), never warns-and-proceeds:
//     the record IS the condition of the override, not a nice-to-have.
//   - Each installed-version probe is the driver's own bounded call, not a
//     second ad hoc exec path with a different executable resolution rule.
//
// Usage:
//
//	go run ./tools/release/preflight              # refuses on drift/absence
//	go run ./tools/release/preflight --allow-agy-drift   # loud, recorded override
//	go run ./tools/release/preflight --allow-copilot-drift # loud, recorded override
//
// --check-demos runs `make demos-verify` and reports the result; with --live
// it adds --require-fresh-gifs, so stale GIF provenance refuses too. It is
// deliberately NOT part of the agy-drift gate above, and it is advisory
// (never changes the exit code) unless --live is also given. That split
// is not a cop-out: demos/verify.sh's fixture builds from the LAST
// release tag, so at preflight time — before the new tag exists — the
// demo goldens are *expected* to show drift for whatever shipped since
// the last tag. Blocking the cut on that would be circular: the drift can
// only be resolved by regenerating goldens AFTER the tag is cut, so a
// hard gate here could never pass. --live marks the OTHER use of this
// flag — re-running preflight --check-demos --live against the
// already-cut candidate, once the fixture has been rebuilt from the new
// tag (`bash demos/build-fixture.sh && go run
// ./tools/release/preflight --check-demos --live`) — where a drifted
// result really does mean "do not declare this release done yet."
// Goldens are regenerated only under the documented procedure
// (`bash demos/verify.sh --update`, diff read first); this flag never
// does that and never should.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
)

const overrideFlagName = "--allow-agy-drift"

const codexOverrideFlagName = "--allow-codex-drift"

const copilotOverrideFlagName = "--allow-copilot-drift"

var probeCodex = codex.DetectCodexVersion

var probeCopilot = copilot.DetectCopilotVersion

type logEntry struct {
	Time string `json:"time"`
	// Seat is "codex" for the codex check; omitted for agy entries so the
	// existing log lines keep their shape.
	Seat      string `json:"seat,omitempty"`
	Pin       string `json:"pin"`
	Installed string `json:"installed,omitempty"`
	Absent    bool   `json:"absent"`
	Drifted   bool   `json:"drifted"`
	Override  bool   `json:"override_used"`
}

func auditLogPath(repoRoot string) string {
	return filepath.Join(repoRoot, ".agents", "release-preflight-log.jsonl")
}

func auditLog(repoRoot string, entry logEntry) error {
	path := auditLogPath(repoRoot)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "%s\n", line)
	return err
}

func repoRoot() string {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		wd, _ := os.Getwd()
		return wd
	}
	root := string(out)
	for len(root) > 0 && (root[len(root)-1] == '\n' || root[len(root)-1] == '\r') {
		root = root[:len(root)-1]
	}
	return root
}

// These stay unset in a source export, which omits the files that set them.
var (
	checkCIRehearsal   func(allow bool, root string) int
	checkReleaseChecks func(allowed []string, root string) int
	releaseCheckNames  []string
)

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func run(args []string, probeInstalled func() string, root string) int {
	return runWith(args, probeInstalled, root, runDemosVerify)
}

func runWith(args []string, probeInstalled func() string, root string, checkDemos func(live bool) error) int {
	fs := flag.NewFlagSet("preflight", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var allowDrift bool
	var allowCodexDrift bool
	var allowCopilotDrift bool
	var doCheckDemos bool
	var live bool
	var allowNoCIRehearsal bool
	fs.BoolVar(&allowDrift, "allow-agy-drift", false, "the ONLY override for an agy pin-drift refusal (loud; recorded)")
	fs.BoolVar(&allowCodexDrift, "allow-codex-drift", false, "the ONLY override for a codex measured-version refusal (loud; recorded)")
	fs.BoolVar(&allowCopilotDrift, "allow-copilot-drift", false, "the ONLY override for a copilot measured-version refusal (loud; recorded)")
	fs.BoolVar(&doCheckDemos, "check-demos", false, "run `make demos-verify` and report the result")
	if checkCIRehearsal != nil {
		fs.BoolVar(&allowNoCIRehearsal, "allow-no-ci-rehearsal", false, "the ONLY override for a missing or red CI rehearsal of HEAD (loud; recorded)")
	}
	var allowMissing []string
	if checkReleaseChecks != nil {
		fs.Func("allow-missing-check", "the ONLY override for one missing or failed pre-tag check of HEAD; repeat it per check (loud; recorded)", func(name string) error {
			if !contains(releaseCheckNames, name) {
				return fmt.Errorf("unknown check, want one of %v", releaseCheckNames)
			}
			allowMissing = append(allowMissing, name)
			return nil
		})
	}
	fs.BoolVar(&live, "live", false, "with --check-demos, a demos-verify failure REFUSES instead of only warning — use post-tag, against the candidate, never pre-tag")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	rc := runAgyCheck(allowDrift, probeInstalled, root)
	if crc := runCodexCheck(allowCodexDrift, probeCodex, root); crc != 0 {
		rc = crc
	}
	if crc := runCopilotCheck(allowCopilotDrift, probeCopilot, root); crc != 0 {
		rc = crc
	}
	if checkCIRehearsal != nil {
		if crc := checkCIRehearsal(allowNoCIRehearsal, root); crc != 0 {
			rc = crc
		}
	}

	if checkReleaseChecks != nil {
		if crc := checkReleaseChecks(allowMissing, root); crc != 0 {
			rc = crc
		}
	}

	if doCheckDemos {
		if err := checkDemos(live); err != nil {
			if live {
				fmt.Fprintf(os.Stderr,
					"preflight: REFUSED — make demos-verify failed on the candidate: %v. "+
						"Goldens are regenerated only under a documented procedure "+
						"(bash demos/verify.sh --update, diff read first) — never to make this pass.\n", err)
				rc = 1
			} else {
				fmt.Fprintf(os.Stderr,
					"preflight: WARNING: make demos-verify failed: %v. Not blocking here — pre-tag drift "+
						"against the LAST release is expected; re-run with --check-demos "+
						"--live against the candidate after the tag is cut to make this refuse.\n", err)
			}
		} else {
			fmt.Fprintln(os.Stderr, "preflight: make demos-verify passed.")
		}
	}

	return rc
}

func runAgyCheck(allowDrift bool, probeInstalled func() string, root string) int {
	installedRaw := probeInstalled()
	drift := gemini.CheckAgyVersion(installedRaw)

	if !drift.Drifted && !drift.Absent {
		fmt.Fprintf(os.Stderr, "preflight: %s\n", drift.DriftMessage())
		return 0
	}

	entry := logEntry{
		Time:      time.Now().UTC().Format(time.RFC3339),
		Pin:       drift.Pin,
		Installed: drift.Installed,
		Absent:    drift.Absent,
		Drifted:   drift.Drifted,
		Override:  allowDrift,
	}
	if err := auditLog(root, entry); err != nil {
		fmt.Fprintf(os.Stderr,
			"preflight: REFUSED — could not write the required audit log entry to %s: %v\n", auditLogPath(root), err)
		return 1
	}

	if !allowDrift {
		fmt.Fprintf(os.Stderr,
			"preflight: REFUSED — %s. Override with %s to proceed anyway (no environment-variable escape exists).\n",
			drift.DriftMessage(), overrideFlagName)
		return 1
	}

	fmt.Fprintf(os.Stderr,
		"preflight: WARNING: agy pin drift OVERRIDDEN — %s. This release was cut with a KNOWN drifted "+
			"agy pin; the gemini fence ceiling is collapsed to honor-everything for the drifted version. "+
			"Recorded in %s — name this override in the release notes.\n",
		drift.DriftMessage(), auditLogPath(root))
	return 0
}

func runCodexCheck(allowDrift bool, probe func() string, root string) int {
	drift := codex.CheckCodexVersion(probe())
	if !drift.Drifted && !drift.Absent {
		fmt.Fprintf(os.Stderr, "preflight: %s\n", drift.DriftMessage())
		return 0
	}
	entry := logEntry{
		Time:      time.Now().UTC().Format(time.RFC3339),
		Seat:      "codex",
		Pin:       drift.Measured,
		Installed: drift.Installed,
		Absent:    drift.Absent,
		Drifted:   drift.Drifted,
		Override:  allowDrift,
	}
	if err := auditLog(root, entry); err != nil {
		fmt.Fprintf(os.Stderr,
			"preflight: REFUSED — could not write the required audit log entry to %s: %v\n", auditLogPath(root), err)
		return 1
	}
	if !allowDrift {
		fmt.Fprintf(os.Stderr,
			"preflight: REFUSED — %s. Re-measure the codex cells and bump codexVersionMeasured "+
				"(internal/peer/driver/codex/versioncheck.go), or override with %s.\n",
			drift.DriftMessage(), codexOverrideFlagName)
		return 1
	}
	fmt.Fprintf(os.Stderr,
		"preflight: WARNING: codex version drift OVERRIDDEN — %s. Codex claims stand with a version note "+
			"in every Detail. Recorded in %s — name this override in the release notes.\n",
		drift.DriftMessage(), auditLogPath(root))
	return 0
}

func runCopilotCheck(allowDrift bool, probe func() string, root string) int {
	drift := copilot.CheckCopilotVersion(probe())
	if !drift.Drifted && !drift.Absent {
		fmt.Fprintf(os.Stderr, "preflight: %s\n", drift.DriftMessage())
		return 0
	}
	entry := logEntry{
		Time:      time.Now().UTC().Format(time.RFC3339),
		Seat:      "copilot",
		Pin:       drift.Measured,
		Installed: drift.Installed,
		Absent:    drift.Absent,
		Drifted:   drift.Drifted,
		Override:  allowDrift,
	}
	if err := auditLog(root, entry); err != nil {
		fmt.Fprintf(os.Stderr,
			"preflight: REFUSED — could not write the required audit log entry to %s: %v\n", auditLogPath(root), err)
		return 1
	}
	if !allowDrift {
		fmt.Fprintf(os.Stderr,
			"preflight: REFUSED — %s. Re-measure the copilot cells and bump copilotVersionMeasured "+
				"(internal/peer/driver/copilot/versioncheck.go), or override with %s.\n",
			drift.DriftMessage(), copilotOverrideFlagName)
		return 1
	}
	fmt.Fprintf(os.Stderr,
		"preflight: WARNING: copilot version drift OVERRIDDEN — %s. This release was cut with a KNOWN drifted "+
			"copilot pin. Recorded in %s — name this override in the release notes.\n",
		drift.DriftMessage(), auditLogPath(root))
	return 0
}

// runDemosVerify runs make demos-verify; under --live it also requires GIF provenance to match the candidate's goldens/tag, since post-tag a GIF from an earlier release is stale, not drift.
func runDemosVerify(live bool) error {
	args := []string{"demos-verify"}
	if live {
		args = append(args, "DEMOS_VERIFY_FLAGS=--require-fresh-gifs")
	}
	cmd := exec.Command("make", args...)
	cmd.Dir = repoRoot()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w\n%s", err, out)
	}
	return nil
}

func main() {
	os.Exit(run(os.Args[1:], gemini.DetectAgyVersion, repoRoot()))
}
