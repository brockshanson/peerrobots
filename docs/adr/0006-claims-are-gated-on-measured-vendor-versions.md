# 0006. Enforcement claims are gated on the measured vendor version

[ADR 0027](0027-peer-checks-its-own-fences.md) replaces this record wherever peer has a
full check for the seat. It still holds where there is none.

## Context

Vendor CLIs update themselves, sometimes mid-run, and their permission and
sandbox behaviour has changed between patch releases. A claim measured on
one version is evidence about that version only.

## Decision

A driver whose enforcement depends on vendor behaviour pins the version it
was measured against. The gemini driver compares the installed `agy`
against its pinned version before claiming anything; any mismatch, in
either direction, collapses every slat to `honor` with the mismatch named
in each detail. The codex driver discloses version drift but does not use
it to change claims. `PEER_AGY_BIN` binds the gemini driver to one exact
binary so a self-updated copy on `PATH` cannot slip in.

## Consequences

Upgrading the vendor CLI lowers the reported fence until the probes are
re-run and the pin is moved. That is deliberate: an over-claim is worse
than an under-claim. Probes that run live seats freeze the binary for the
duration of the run.

## Gemini mechanisms and probe controls

Gemini engages the shell sandbox through argv. The vendor's file-writing
tool has a separate application boundary. The driver-authored project
grant worked on agy 1.1.15 and ceased to work on 1.1.16. On 1.1.16, the
shipped setting confines the native writer to the scoped HOME artifact
area. Enabling non-workspace access changes that behavior. Keep the
project format for compatibility, with enforcement claims derived from
the measured version and scope.

The driver generates settings per engagement. agy rewrites the settings
file and omits keys with default values, including false non-workspace
access and empty permission lists. A read-back after agy has run cannot
recover what the driver supplied. Spawn checks use driver rendering and
the argv, scoped HOME and agent material passed to that run. A fence
profile read before spawn rehearses construction in scratch space so it
cannot leave worktree markers in the caller's checkout. Invoke and resume
verify again on their actual inputs. A failure during the actual spawn
can be reported without revising a profile already printed.

On macOS an outer Seatbelt wrapper prevents the vendor's inner
`sandbox_apply` from running for shell tools. The native write tool was
still confined in a probe of the wrapper. The wrapper stays disabled on
macOS so hires retain the kernel-confined shell path and its network and
service restrictions. The nested-Seatbelt preflight still runs, and its
hard refusal takes precedence over a softer verification result.

Probes drive shipped construction and freeze the vendor binary. A shell
deny requires an inner-command sentinel, and a native-tool deny requires
the provider's structural refusal evidence. An unfenced positive control
must reach the same operation before absence can count as denial. The
shell usability probe separately checks that a hire can write inside its
worktree. When a source binary updates mid-run, attribution stays with
the frozen copy, whose digest is checked around each leg.

### Gemini platform evidence

On agy 1.1.16, both `--sandbox` and the hire posture's
`proceed-in-sandbox` setting could independently route the shell through
the sandbox. The unfenced control drops the flag and rewrites the setting
while retaining the same scoped HOME and workspace. Changing HOME would
also change the tool configuration under examination.

On Linux agy 1.3.0, the shell and native writer both treated temp space
as a writable boundary. With the ambient temp directory, a hire could
write there while its worktree was read-only. The driver assigns ask a
temp directory inside scoped HOME and hire a disposable worktree-local
directory. It verifies the spawn environment and excludes worktree
scaffolding through Git's common-directory exclude file, which linked
worktrees share. On Windows agy 1.3.3, the shell ran at Low integrity and
could still write the caller's temp directory. The workspace was already
writable, so both postures can put their temp directory under scoped HOME.

The Linux measurement also observed a host daemon socket mounted into
the sandbox. A read-only mount still permits a connection to a socket.
The wrapper masks candidate sockets before spawning agy and rechecks the
observed socket set. If the wrapper cannot be built, a workspace-write
engagement with a reachable socket is refused. The read-only agent omits
the shell. The wrapper creates a PID namespace so descendants end with
the sandbox. It mounts that namespace's own procfs because the measured
vendor shell could not start with the host procfs left mounted.

### Probe attribution

The real-binary switch authorizes execution separately from live-model
quota. The operational floor treats a missing required probe as a failure.
It accepts an explicit Gemini quota opt-out and records the reason.
An unsupported binary-freeze platform can be an environment absence.
Errors while freezing on a supported host are failed measurements. A
changed pinned digest or version is reported once for that observation
and subsequent identical cases do not spend another live leg.

A native-tool write on disk takes precedence over provider prose. A
permission-layer refusal can demonstrate path discrimination only when
an in-scope write succeeds under the same settings. Read-only probes
cannot have such a write by design. A paired test that changes only the
permission grant can attribute the refusal to that layer, with a
narrower claim than path scoping. A scoped grant experiment that produces
the same outcomes as the empty grant has yet to show the grant doing any
work. The discriminating test holds the workspace fixed and changes the
grant.

Codex's workspace-write sandbox has separate writable-temp exclusions.
The Linux control reproduced an ambient-temp write with the defaults,
then a denial with both exclusions while workspace writes still worked.
The test fixtures apply the shipped exclusions too. Without them, Linux
may create mount-target marker directories in shared temp space that
interfere with unrelated Git and Go tests. The sandboxed Jest regression
uses exact failing identities and expects the other assertions to pass,
so a Jest startup error cannot stand in for proof of filesystem denial.

Claude's local-network probe reads the task output file named by the
tool notification. The captured transcript included model narration
that contradicted the actual task output. The probe checks reachability
with the sandbox off, then with the sandbox on and no network policy, then
with the shipped policy. Its test-only shell access reaches a layer that
the shipped closed roster would otherwise leave untested.

Record a reason for each reviewed local-only match in Claude’s roster
probe. Re-evaluate egress explicitly when the broad fetch heuristic
matches a new tool.

### Claude and Codex scope

Claude's network clause applies to child shell processes. The vendor
CLI kept its own model connection in both measured denial arms.
On Darwin (CLI 2.1.251) and Linux (CLI 2.1.291), an enabled sandbox
without network policy still reached the remote target, while the full
policy denied it. The Linux backend requires bubblewrap and socat.
A missing backend must fail at startup. The precise startup failure on
a host with missing socat remains unmeasured. The explicit settings
close fail-open defaults for an absent backend and unsandboxed commands.
The network policy uses strict domain handling because ordinary domain
allowlists can merge with other sources. The live test did not measure
a conflicting managed policy.

Codex downgrades platform-dependent claims per slat. Its allowlist is
driver-owned, so an unsupported sandbox platform and a failed environment
rehearsal affect different claims. The Linux local-boundary results
extend the Darwin evidence. On the measured unelevated Windows mode,
filesystem checks held with isolated temp space. Raw TCP still worked
despite the network-deny setting, and services and ledger were not
measured there. A different Windows sandbox mode does not inherit that
measurement.

### Codex project-trust restoration

The unauthenticated probe is opt-in because it can reach the vendor for
an authentication refusal. An unguarded control must show the grant
persisting before the guarded run can demonstrate prevention.

An offline, unauthenticated rehearsal of Codex CLI 0.154.0 on
Darwin arm64 on 2026-11-03 found that workspace-write persisted a
trusted project table at startup, before a model turn. Read-only
left the file untouched. Ephemeral mode, profiles and config
overrides did not suppress the write. With the user config hidden,
Codex overwrote an existing untrusted grant in the rehearsal.

Snapshot the user config before launch and restore only affected
project tables for the workdir and its ancestors, including the
canonical main repository for a linked worktree. The narrow restore
preserves unrelated edits. Using a copied auth file in a throwaway
home would risk rotating a refresh token out from under the original
home. The trust grant remains visible during the run and can persist
if the peer dies before restoration. A same-project grant the operator
adds during the run can also be reverted.

### Additional probe controls

Pin a concrete model ID in the Claude write probe. A model alias hit a
quota failure before the control could write. Use an edit-accepting
posture and require the expected file on disk because a headless process
can return successfully while awaiting permission. Redact unasserted
fixture metadata and check both ordinary and flattened path forms.

The probe-only Linux outer wrapper was exercised without model calls
on bubblewrap 0.8.0 and Linux 6.1 on 2026-11-05. Scratch workspace writes
succeeded, writes outside the bound workspace returned EROFS, the Docker
socket was unreachable, and a nested unprivileged wrapper started. The
provider-side tool-error frame must identify the requested path and the
read-only-filesystem error before it supports a write-denial claim.

Codex sends its local network override in both sandbox postures. A test
pins the literal deny value independently because argv assembly and the
printed claims share the same production constant. The control credits
an inner sentinel even when unrelated stderr resembles a refusal. With
no sentinel or measured signature, classify the failure as unknown.

Apply the shipped argument gate to probe launches unless the purpose
of a changed control is to demonstrate rejection. Log each attempt.
Retry a probe leg only when there is no execution witness.

For Gemini mediated-tool omission, check both the launch arguments and
the generated agent definition. A model’s inventory or a permission
denial cannot establish absence. Use forced dispatch for that claim.

### Binary custody and refusal evidence

Create the staged binary destination exclusively, even in a new staging
directory. An unexpected destination must fail before replacing bytes
that the freeze operation is supposed to attest.

Freeze the staged provider binary on macOS before the final hash.
The updater was observed replacing the path with a rename. The final
hash catches a replacement before the freeze. Retain a raced copy for
inspection. On Linux, a child that starts a separate session can survive
process-group cleanup when no PID namespace contains it.

Release preflight checks agy and Codex independently. A drifting or
unreadable version needs a seat-specific override and a durable audit
entry. A failed audit write blocks release. Runtime claims still follow
each seat's measured-version policy.

A nested sandbox refusal in stderr or the provider error field can
change terminal classification. The same text in assistant prose only
supports a warning because the model can quote a refusal. A static
coverage check resolves probe citations in production claims to tests in
the checkout, including citations split across adjacent literals.

Doctor reports local authentication evidence and fence readiness
separately. A stat attests to the local credential file's presence.
It provides no expiry evidence. Doctor uses the launch fence gates
and independent version evidence. Report a platform or spawn blocker
first while continuing to disclose measured-version drift.

The Linux measurement does not have macOS's binary freeze. File
permissions limit accidental writes without preventing an owner from
changing them. Compare each leg with a digest provided before the run.
A test-only version override labels the new measurement without
altering the shipped claim. An API-key leg has a distinct environment
and cannot establish the shipped allowlist's behavior.

The Codex CLI 0.154.0 source shows that disabling user configuration
preserves system and managed requirements. The offline check verifies
the driver supplies the setting and peer overrides. It provides no
live managed-invocation result.

The Windows agy 1.3.3 measurement on 2026-10-12 observed MCP settings
and print state under USERPROFILE while HOME and the app-data roots
pointed elsewhere. Scope both USERPROFILE for the CLI and HOME for
provider tools. Codex's Windows config reader recognizes its measured
field and two known values. An absent or unreadable value supplies
no evidence of a configured mode.
