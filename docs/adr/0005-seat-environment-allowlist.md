# 0005. Seat subprocesses get an allowlisted environment

## Context

Passing `os.Environ()` to a seat hands the model every credential in the
caller's environment, including the calling session's own backchannel
tokens. Redirecting `HOME` does not help for a seat that authenticates with
the operator's existing login: it breaks authentication without removing
anything.

## Decision

Each driver builds the subprocess environment from an explicit, additive
allowlist of variable names and verifies it at spawn. A verification
failure is handled differently at the two points it can occur: when
deriving the fence, the `secrets` slat degrades to `honor` (nothing has
spawned yet, so the honest move is to claim less); when invoking, the
driver refuses to spawn (a leak is one `exec` away).

## Consequences

A variable a vendor CLI genuinely needs must be added to the allowlist by
name. One of them is a credential: Claude's own sign-in token, which
[0032](0032-one-credential-for-one-agent.md) allows for Claude alone. The live probe that backs the claim randomizes every
non-allowlisted parent value before measuring, so a match in the child can
only mean that exact value travelled.

## Claude measurement

The probe measures from a test-owned SessionStart hook so the model's
choice to invoke a tool cannot decide the result. It writes hashes of
values, with an unfiltered control leg proving that the hook can observe
the parent environment. Name matches can come from variables the CLI or
hook shell creates itself. Even value hashes can coincide when both
processes set the same low-entropy constant. The random canary leg
distinguishes inherited values from those collisions.

The hook reads NUL-delimited entries in Bash. A replacement-argument
`xargs` loop on macOS could not assemble a long environment value. The
original zero-leak observation on 2026-09-28 used plan mode and a
tool denylist argument alongside the closed tool roster. Treat that result
as evidence for the measured invocation. The shipped roster later
removed the extra arguments.

Claude's hook can acquire a value through an independent startup channel,
such as a shell profile. A name absent from the randomized parent, or
present with a different value, needs explicit attribution before it
counts as CLI-generated. An unexplained entry fails the probe. The
initial list of known names came from a Darwin capture on CLI 2.1.283.
The per-name explanations are inferences, so review unfamiliar names
before widening the list.

The Gemini probe keeps the shell sandbox in both arms and changes only
environment construction. The control must observe its canary and PATH.
The filtered arm must retain PATH and report the canary absent. A live
run reported a successful numeric status for a grep with no matching
line. The probe now reads its explicit canary and PATH tokens, with the
shell sentinel used to establish that the command ran at all.

## Environment evidence scope

Codex retains the caller's HOME and CODEX_HOME because authentication
and rollout lookup both depend on that context. The whole allowlist was
measured as a set. Whether each inherited variable is necessary remains
unmeasured.

A missing Claude hook dump establishes that the probe captured nothing.
An empty dump establishes that the output path opened, but provides no
environment observation. Both outcomes fail the measurement.

The Codex probe gives a real local sandbox subprocess the same settings
in both legs. The unfiltered control must see the injected canary. The
allowlisted leg must retain PATH and hide the canary. This observes the
driver's environment handoff locally without making a model turn.

## Startup files and scoped credential custody

An allowlist controls inherited values. A socket-fed noninteractive Bash
built with SSH_SOURCE_BASHRC can load startup files and add values after
inheritance. The Claude environment supplies an explicit shell level to
avoid that branch. The probe must observe the canary through the
unfiltered startup path before its filtered result supports the claim.

Codex keeps the real HOME, and by default it runs commands in a login
shell and from a snapshot of the user's shell. Both load exports the
allowlist had dropped. peer turns both off. It also points ZDOTDIR at
/dev/null, because zsh reads .zshenv in every mode, and sets a shell
level, because Codex starts commands on a socket and Debian's Bash then
loads .bashrc as described above. Commands then use the
PATH peer was started with, not one that a startup file builds. A command
that reads a startup file on purpose still sees its contents.
TestCodexStartupFilesDoNotReachCommands checks this with the real client
and a scripted local server, so it needs no sign-in or model call.
Its CODEX_HOME sits outside /tmp, where Codex on Linux cannot start commands.

Codex also loads `.env` in its own folder into its environment, after peer has started
it. So peer gives Codex the list of variables that a command may see, in
`shell_environment_policy.include_only`. Codex applies that list last, so each variable that
peer sets for commands must be on it. `commandArgs` builds the list for each job from what
peer sets for it, and TestCommandsGetEveryVariablePeerSets fails when one is missing. A job's
own limits go to its commands as fixed values, because Codex's file can replace a variable of
the same name. On Linux Codex adds its proxy variables afterwards. On macOS commands get
peer's proxy from the process that runs them, which doesn't read that file.
TestPromiseCommandsGetPeersValuesNotThoseOfCodexsOwnFile checks this with the real client.

A Gemini scoped home can fall back from a symlink to a hardlink or a
private copy. Cleanup removes the staged file and sweeps abandoned
homes. Verify each home selector used by the CLI points into scope.

A symlink follows a source path replaced by rename. A hardlink sees
in-place updates but retains the old file after replacement. A private
copy is a point-in-time fallback and must be removed with the scoped home.
