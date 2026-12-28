package setup

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
	"github.com/peerrobots/peerrobots/internal/peer/savedvars"
)

const savedVarsStep = "windows.saved-variables"

func savedVarsSteps(env Env, d Detection) []Step {
	if !slices.ContainsFunc(d.Hosts, func(h HostDetection) bool {
		return h.State == StatePresent && (h.ID == "codex" || h.ID == "agy")
	}) {
		return nil
	}
	exposed, err := env.Saved.Exposed()
	if err == nil && len(exposed) == 0 {
		return nil
	}
	s := Step{
		ID: savedVarsStep, Kind: "saved_variables", Capability: CapRuntime, Effect: EffectNone, Manual: true, Reversible: true,
		Targets: exposed,
		Summary: "to use secrets: none with Codex or Gemini, run " + savedvars.Command + "; it asks before it moves the environment variables saved for your account to where sandboxed programs cannot read them",
		Because: "Windows lets every sandboxed program read those variables",
	}
	if err != nil {
		s.Because = err.Error()
	}
	return []Step{s}
}

func stillInUse(env Env, r Receipt, own string) string {
	if first, err := DefaultReceiptPath(env); err == nil {
		others, _ := filepath.Glob(filepath.Join(filepath.Dir(first), "*receipt*.json"))
		mine, _ := os.Stat(own)
		for _, path := range others {
			if info, err := os.Stat(path); err == nil && mine != nil && os.SameFile(info, mine) {
				continue
			}
			if other, err := ReadReceipt(path); err != nil || other.Verb == "apply" {
				return path
			}
		}
	}
	for _, host := range slices.Sorted(maps.Keys(pluginpkg.Surfaces)) {
		dir, err := bridgeInstallDir(env, host)
		if err != nil || slices.Contains(bridgeHostsIn(r), host) {
			continue
		}
		if _, err := os.Lstat(dir); err == nil {
			return dir
		}
	}
	return ""
}

func undoSavedVars(env Env, r Receipt, opts UninstallOptions, incomplete bool) []Entry {
	moved, err := env.Saved.Moved()
	if err == nil && len(moved) == 0 {
		return nil
	}
	e := Entry{Capability: CapRuntime, StepID: savedVarsStep, State: StatePresent, Outcome: OutcomeUnchanged,
		Provenance: Provenance{Method: MethodPresence, At: env.Now().UTC().Format(time.RFC3339)}}
	for _, name := range moved {
		e.Message = appendEntryMessage(e.Message, name)
	}
	user := stillInUse(env, r, opts.Receipt)
	if incomplete {
		user = "the setup above, which was not all removed"
	}
	if err == nil && user != "" {
		e.Provenance.Detail = "kept, because peer is still set up here: " + user + ". peer still keeps these saved variables of yours away from sandboxed programs, and hands them to Windows at each sign-in. To put them back: " + savedvars.Undo
		return []Entry{e}
	}
	if err == nil && opts.Apply {
		err = env.Saved.Restore()
	}
	switch {
	case err != nil:
		e.State, e.Outcome, e.Message = StateUnknown, OutcomeFailed, err.Error()
	case opts.Apply:
		e.State, e.Outcome = StateAbsent, OutcomeApplied
		e.Provenance.Detail = "these saved variables are back where Windows keeps them, and sandboxed programs can read them there"
	default:
		e.Provenance.Detail = "PREVIEW: --apply puts these saved variables back where Windows keeps them, and sandboxed programs can read them there"
	}
	return []Entry{e}
}
