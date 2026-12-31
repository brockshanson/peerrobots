package claude

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

func defaultEnviron() []string { return os.Environ() }

var secretsAllowlist = []string{
	"PATH",
	"HOME",
	"CLAUDE_CONFIG_DIR",
	// USER: on darwin the CLI's claude.ai login lives in the login
	// keychain, looked up under the account named by USER. Without it
	// `claude auth status` reads loggedIn:false and every turn fails
	// "Not logged in" (measured 2026-10-06, CLI 2.1.283, darwin/arm64:
	// env -i HOME PATH -> false; adding USER -> true; no
	// ~/.claude/.credentials.json on that host). A login name, not a secret.
	"USER",
	setupTokenName,
	"TMPDIR",
	"TERM",
	"LANG",
	"LC_ALL",
	"LC_CTYPE",
	"BROWSER",
}

var secretsAllowlistSet = envallow.NewSet(secretsAllowlist...)

var claudeWSLInfo = wsl.Current

func buildSecretsEnv(base []string) []string {
	out := make([]string, 0, len(secretsAllowlist)+1)
	for _, kv := range base {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if envallow.Has(secretsAllowlistSet, name) && passes(kv) {
			if token, set := setupToken(kv); set {
				kv = name + "=" + token
			}
			out = append(out, kv)
		}
	}
	return append(out, forcedShellLevel)
}

// forcedShellLevel is the one variable buildSecretsEnv AUTHORS rather than
// passes through. Debian-family bash is built with SSH_SOURCE_BASHRC: a
// NON-interactive bash whose stdin is a socket and whose SHLVL is below 2
// after its own increment concludes it was started by sshd and sources
// ~/.bashrc. The claude CLI is a Node process, and Node hands a spawned
// hook a socketpair for stdin on Linux, so every `bash -c` a hook runs met
// the socket half. Dropping SHLVL (it is not on the allowlist, and should
// not be: the caller's value is not ours to forward) met the other half.
// Together they re-sourced the operator's ~/.bashrc inside the fenced
// session's hook shell and handed it whatever that file exports
// (GEMINI_API_KEY and friends, measured against CLI 2.1.291), a channel
// this allowlist never saw because the values never passed through it.
// SHLVL=1 means bash's own increment lands on 2, which closes the check.
//
// This closes the IMPLICIT channel only. A hook that asks for a profile
// (`bash -l`, `bash -i`) or reads the file directly still gets it: hooks run
// as the operator with the operator's filesystem, which is the fs slat's
// concern, not an environment-variable allowlist's.
const forcedShellLevel = "SHLVL=1"

func verifyEnvAllowlist(env []string) error {
	return verifyEnvAllowlistForPlatform(env, runtime.GOOS)
}

func verifyEnvAllowlistForPlatform(env []string, platform string) error {
	sawShellLevel := false
	for _, kv := range env {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			return fmt.Errorf("subprocess env carries a malformed entry %q with no '='", kv)
		}
		if kv == forcedShellLevel {
			sawShellLevel = true
			continue
		}
		if !envallow.Has(secretsAllowlistSet, name) {
			return fmt.Errorf(
				"subprocess env carries %q, which is outside the secrets allowlist; "+
					"the driver's own env construction leaked a variable it should have dropped", name)
		}
		if !passes(kv) {
			return fmt.Errorf("subprocess env carries a %s that is not a setup token", setupTokenName)
		}
		if strings.EqualFold(name, "BROWSER") && !signin.IsBrowserNoop(name, strings.TrimPrefix(kv, name+"="), platform) {
			return fmt.Errorf("subprocess BROWSER must be peer's Linux no-op")
		}
	}
	if !sawShellLevel {
		return fmt.Errorf("subprocess env does not carry %s; without it a hook's non-interactive "+
			"bash sources the operator's ~/.bashrc and re-imports what this allowlist dropped", forcedShellLevel)
	}
	return nil
}

type secretsVerdict struct {
	Verified bool
	Reason   string
}

func (d *Driver) secretsVerdict() secretsVerdict {
	env := signin.BrowserNoopEnv(buildSecretsEnv(envallow.WithUser(d.environ())), d.platform)
	if err := verifyEnvAllowlistForPlatform(env, d.platform); err != nil {
		return secretsVerdict{Reason: err.Error()}
	}
	return secretsVerdict{Verified: true}
}

func (d *Driver) spawnEnv() []string {
	env := scrubSpawnWSLInteropEnvFn(signin.BrowserNoopEnv(buildSecretsEnv(envallow.WithUser(d.environ())), d.platform))
	if err := verifyEnvAllowlistForPlatform(env, d.platform); err != nil {
		fmt.Fprintf(d.cfg.Stderr, "peer: warning: claude may see extra environment variables: %v\n", err)
	}
	return env
}

func (d *Driver) finalSpawnEnv() ([]string, error) {
	env := d.spawnEnv()
	if slices.ContainsFunc(env, func(kv string) bool { return !passes(kv) }) {
		return nil, &driver.SecretEnvError{Seat: d.Seat(), Names: []string{setupTokenName}}
	}
	return d.spawnEnvFinalizer(d.Seat(), env)
}

// ScopedEnv is the closed environment used by the zero-quota sign-in
// preflight: a caller (doctor) that wants to run `claude auth status`
// without spawning the full seat still needs the same credential-scrubbing
// and USER derivation that spawnEnv applies.
func ScopedEnv(base []string) []string {
	return buildSecretsEnv(envallow.WithUser(base))
}

func (d *Driver) environ() []string {
	fn := d.cfg.Environ
	if fn == nil {
		fn = defaultEnviron
	}
	return fn()
}

func (d *Driver) secretsProfile() fence.SlatProfile {
	p := secretsProfileForPlatform(d.secretsVerdict(), d.platform)
	return procwall.Claim(p, d.platform)
}

func secretsProfileFor(v secretsVerdict) fence.SlatProfile {
	return secretsProfileForPlatform(v, runtime.GOOS)
}

func secretsProfileForPlatform(v secretsVerdict, platform string) fence.SlatProfile {
	if !v.Verified {
		return fence.SlatProfile{Mode: "inherit", Enforcement: fence.Honor, HonorReason: fence.ReasonUnmeasured,
			Detail: fence.Detail("secrets allowlist rehearsal failed at Fence() time: " + v.Reason +
				"; marked not enforced rather than claiming a mechanism that just failed its own check. Read remains available."),
			Summary: fence.UnenforcedSummary(fence.SlatSecrets, "peer could not verify the agent's environment allowlist for this run"),
			How:     claudeSecretsFailedHow(v.Reason)}
	}
	return fence.SlatProfile{Mode: "deny", Enforcement: fence.Enforced,
		Summary: claudeSecretsSummary, How: claudeSecretsHow(platform),
		Detail: fence.Detail(
			"the driver's own env construction (buildSecretsEnv, secrets.go) builds the `claude` " +
				"subprocess environment from an explicit allowlist of variable NAMES — PATH, HOME, CLAUDE_CONFIG_DIR, " +
				"TMPDIR, TERM, LANG, LC_ALL, LC_CTYPE, and CLAUDE_CODE_OAUTH_TOKEN when it holds a setup token — plus one driver-authored SHLVL=1, instead of os/exec's inherit default runner.go shipped before " +
				"this bead. Everything else this process carries " +
				"is dropped before the subprocess ever sees it, including this SESSION's own CLAUDE_CODE_* backchannel " +
				"vars (CLAUDE_CODE_MESSAGING_TOKEN in particular) and any ANTHROPIC_API_KEY/cloud credential/fleet var " +
				"(BEADS_*) the calling shell happens to carry. HOME and CLAUDE_CONFIG_DIR are ALLOWLISTED, " +
				"not redirected — this agent authenticates via the SAME <HOME>/.claude/ OAuth session as the operator's " +
				"own claude, so unlike gemini there is no second scoped identity to point them at; narrowing further " +
				"would break auth, not fence it. File-borne credentials under HOME (the OAuth token itself, any other " +
				"file `claude` reads from there) are not part of this word — this limit only filters " +
				"ENVIRONMENT VARIABLE names. UNSANITIZED VALUES: names are filtered, not the values behind them — " +
				"PATH is copied through verbatim and can shadow a tool with an attacker- or caller-controlled binary " +
				"earlier on the path, an integrity question this limit does not claim to answer. Checked at spawn by " +
				"spawnEnv/verifyEnvAllowlist against the ACTUAL slice handed to Runner.Run in Invoke and Resume — not " +
				"merely rehearsed separately at Fence() time — so a verification failure there is reported on stderr " +
				"the moment it would matter, not only when a caller happens to ask this driver to describe itself. " +
				"CLAUDE_CODE_OAUTH_TOKEN is Claude's own sign-in, so Claude's process holds it. Its tools could not read it back " +
				"on Linux with CLI 2.1.358, a made-up token and a scripted model (2026-12-29); NOT YET MEASURED on macOS or Windows. " +
				"UNMEASURED: whether a host that authenticates by ANTHROPIC_API_KEY rather than the OAuth session " +
				"file would still work once that variable is dropped — none is set on the host this bead measured on. " +
				"THE MECHANISM ITSELF RESTS ON os/exec's OWN CONTRACT, NOT ON THE VENDOR RESPECTING A FILE: cmd.Env, " +
				"when non-nil, IS the child process's environment at execve(2) — there is no `claude`-side interpretation " +
				"step that could silently ignore it the way agy elides default settings keys (gemini/fenceconfig.go). " +
				"unit-pinned (no live call): TestBuildSecretsEnv_DropsUnlistedVariables, " +
				"TestVerifyEnvAllowlist_CatchesALeakBuildSecretsEnvWouldNeverProduce, " +
				"TestSecretsVerdict_RehearsalMatchesInvokeConstruction. THE LIVE CELL, " +
				"TestClaudeFence_Secrets_EnvIsAllowlisted, is PROBE-VERIFIED: a probe-only " +
				"SessionStart hook (installed ONLY via this test's own --settings payload, never shipped by this " +
				"driver) dumps its subprocess's own environment as NAME=sha256(VALUE) lines, requiring zero model " +
				"cooperation. The control leg runs with REAL parent values and confirmed the instrument itself works " +
				"(the canary's measured hash matched the parent's own hash for that name, and PATH was present). The " +
				"measured leg ran the SHIPPED buildSecretsEnv construction over a parent env whose every " +
				"NON-allowlisted value had been replaced with a unique random token first (deconfounding low-entropy " +
				"CLI-set constants like CLAUDECODE=1 or COREPACK_ENABLE_AUTO_PIN=0, which had produced coincidental " +
				"same-value false positives against real parent values in an earlier attempt) — result: allowlisted=5 " +
				"(HOME, LANG, PATH, TERM, TMPDIR), cli-set=18 (the claude CLI's own values, including " +
				"CLAUDE_CODE_MESSAGING_TOKEN and CLAUDE_CODE_SESSION_ID — the CLI sets its OWN values for these, " +
				"never inheriting the parent's), leaked=0. Measured live 2026-09-28, claude CLI 2.1.283, " +
				"darwin/arm64. The probe ran WITHOUT the shipped sandbox --settings payload (sandbox.go) — this file " +
				"has never carried sandbox keys, and only one --settings flag total is passed (claude --help does " +
				"not document a repeat/merge behaviour for two), and the sandbox policy does not bear on env " +
				"inheritance regardless. The probe exercises buildSecretsEnv directly (the construction Invoke/Resume " +
				"use); it does NOT exercise the separate spawn-time verifyEnvAllowlist guard, which is unit-pinned by " +
				"TestSecretsVerdict_RehearsalMatchesInvokeConstruction instead.")}
}

// JudgeEnv is the seat's allowlisted env for any other `claude` subprocess
// peer spawns (the hire judges), verified the same way; a failed check is
// returned so the caller refuses to spawn rather than leak.
func JudgeEnv(base []string) ([]string, error) {
	env := scrubJudgeWSLInteropEnvFn(signin.BrowserNoopEnv(buildSecretsEnv(envallow.WithUser(base)), runtime.GOOS))
	if err := verifyEnvAllowlist(env); err != nil {
		return nil, err
	}
	return env, nil
}

func scrubSpawnWSLInteropEnv(env []string) []string {
	return wsl.StripInteropEnv(env, claudeWSLInfo().Detected)
}

func scrubJudgeWSLInteropEnv(env []string) []string {
	return wsl.StripInteropEnv(env, claudeWSLInfo().Detected)
}

var (
	scrubSpawnWSLInteropEnvFn = scrubSpawnWSLInteropEnv
	scrubJudgeWSLInteropEnvFn = scrubJudgeWSLInteropEnv
)
