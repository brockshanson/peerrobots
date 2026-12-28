# 0008. One host-neutral plugin payload, per-host layout tables

## Context

The same bridge plugin ships to several agent hosts. Hosts differ in file
layout and also in vocabulary: hook event names are host-specific. A hook
emitted under an event name the host does not have validates, installs,
and never fires.

## Decision

`internal/peer/pluginpkg` holds one host-neutral payload plus data tables
keyed by host: where the host lives on this machine, where files go inside
the emitted plugin, and what the emitted plugin claims it can do. Each
host's hook event mapping has three states: translate, deliberately omit
(reported as an omitted hook), or undeclared, which is a refusal. File
modes are decided by path inside the plugin, not copied from the source,
because files read from an embedded filesystem all report `0444`.

## Consequences

Adding a host is a table entry, not a fork, and tests fail if the tables
drift apart. A host without a declared capability document or event
mapping cannot be emitted at all, which is the intended failure.

## agy hook omission

agy's PreInvocation event fires each turn. The reconcile hook belongs at
session start, so the agy layout declares an explicit omission and its
capabilities report no hooks. Emission returns the omitted hook to the
caller. This preserves the distinction between a known semantic mismatch
and a host mapping that nobody has reviewed.

The agy layout uses `.` for the plugin-root substitution because the
vendor's shipped hook reference for 1.1.15 places the hook cwd alongside
its configuration. That path has documentation support. The bridge's
omitted hook provides no live exercise of the path.

## Desktop launch and hook representation

The Desktop launcher resolves explicit configuration and known install
locations because GUI PATH can differ from the login shell. It expands
home-relative paths because settings reach it without shell expansion.
MCPB supplies project folders as separate arguments and can leave an
unset placeholder literal. If a supported binary or allowed folder
cannot be resolved, expose setup help. Warn when a development bundle
has no minimum version stamp and allow it to run.

The short default help keeps its public flag inventory visible in a
constrained display. The long help carries command explanations.

Omit the hooks file when the host cannot express any of the hooks. An
empty hook configuration would lose the distinction between omitted
hooks and an intentionally empty payload. Windows reconciliation uses
binary execution so it can run without Bash.

The payload can supply a Windows executable and arguments for hosts
that accept exec-form hooks. A shell-form hook can select PowerShell
when Git Bash is absent, leaving the shipped shell script unusable.
Strip the payload-only `windowsExec` key on every host.

Shell hooks use the installed CLI to resolve the common state root.
Bootstrap hooks have a fallback when that resolver is unavailable.
Honor the legacy log-directory override when no unified state
directory is set.

Outside a worktree, prefer per-user configuration storage to a cache
because MCP clients can retain durable engagement and receipt IDs
after cache eviction.

## Source selection and Desktop stream forwarding

Bridge installation selects an explicit source flag, then the environment,
the enclosing checkout, and the embedded copy. An unreadable explicit
source fails. The receipt attributes the selected bytes. The binary embeds
the common payload and the hand-maintained Codex marketplace layout.

The Codex bridge places its capability document where normal setup probes
look. The marketplace manifest belongs to the parent layout and must
name a supported plugin directory. This establishes the structural
prerequisite for loading. A real host load needs its own rehearsal.

Desktop's utility process can provide stdin as a JavaScript stream
independently of file descriptor zero. The launcher forwards the process
streams. A configured project folder remains an allowed folder when its
path cannot serve as the launch cwd. With no configured folder the
launcher provides setup help.

## Payload admission and compiled inventory

Validate plugin path references and entry types before writing. Reject
symlink entries before reading through the source filesystem because an
open could follow them outside that tree. Validate the emitted layout
after placeholder substitution as well.

The optional component report adds compiled host inventory to version
output and preserves the top-level build stamp used by the installer.
It describes material shipped in the binary independently of what
is configured on this host.

The embedded Codex marketplace test checks an exact manifest inventory.
Admit dot-directory manifests and the capability document. Refuse extra
paths because a broad checkout embed could include local transcripts.

## Desktop package stamping and shipped capabilities

Stamp the paired CLI version into both the bundle version and minimum
compatible runtime. The install self-check reads the plain version
command's compact build-stamp fields. Additional component reporting
must preserve that encoding and field shape. The rehearsal exception
substitutes an inert URL in staging because the package validator rejects
the unresolved marker. The source manifest remains unchanged.

Describe capabilities that the emitted plugin ships. A command the
operator can invoke supplies no evidence of automatic activation or
background execution. Omit an alias for a host grammar without a
measured mapping.

The emitted bridge-version document and the CLI contract-version
command use the same compiled constant. Installation currency still
depends on the payload digest. Validate hook wiring in both directions.
An embedded script can lack an invoking hook, and a hook can reference
a missing script. Static wiring alone supplies no live dispatch evidence.
