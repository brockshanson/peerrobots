# 0009. Bridge currency is judged by payload digest

## Context

An installed bridge carries a contract version, which is a
protocol-compatibility claim. A release can change the bridge's files (its
command text, for example) without changing the contract, and detection
that keys only on the contract calls a stale install current.

## Decision

Install stamps a content digest of the emitted payload, and detection
compares it against the payload the running binary would install. Contract
version and digest are reported separately. Detection also reports "a
capability document is on disk" separately from "the host has registered
the plugin", because the two disagree when an install was written but never
registered.

## Consequences

`peer-setup` can tell an operator their bridge is stale even when the
protocol has not moved. Detection reads and never writes.

## Bridge recovery and removal

Uninstall previews by default. The receipt identifies hosts and supplies
the installed checksum. The deletion target comes from the current host
layout and must end at the bridge's directory. Checksum drift blocks
removal unless the operator forces it. MCP removal has a manual remedy
because the installer exposes no inverse. The runtime and provider
credentials are outside every reset scope.

Reverse host registration before deleting the tree. On 2026-08-23,
Claude Code 2.1.241 and Codex CLI 0.149.0 each required a separate
marketplace removal. Missing registrations could produce nonzero exits.
Codex could also report successful removal while the plugin was already
absent. Its list command fails if a configured marketplace root is
missing, so removal verbs remain useful when the initial list is
inconclusive. Confirm through a fresh list and preserve a tree whose
plugin remains registered. An unavailable or unmeasured host listing
remains an explicit unknown in the receipt.

Rehash after deletion to report the observed result. A rerun against
absent files and registration reports unchanged. A registration removed
after the tree had already vanished still counts as a change.

## Apply and rollback

Apply checks the frozen plan and resolves its bridge payload source before
mutating targets. The local journal stages prior content and modes and
restores in reverse order. A rollback failure is reported, and receipt
checksums describe what is on disk after the attempt.

Check whether a frozen step is manual before dispatching by step kind.
Recognizing an action in code cannot replace the operator decision.

A host can keep loading an enabled cached copy after the installed tree
changes. Refresh the host registration and compare the copy the host
will use. If reinstall fails after taking down the old registration,
disclose that loss explicitly. A local tree rollback alone cannot certify
host registration.

The interactive journey changes the plan choices, then uses the same
read-only planner. Probe the controlling terminal directly before
showing the form. The form opens `/dev/tty`, and character-device
stdin is insufficient evidence because `/dev/null` also qualifies.
The direct probe opens the terminal nonblocking so the check itself
cannot hang.

## Frozen plan transfer

Read-only setup verbs reject mutation-only flags. Apply requires a frozen
plan so an install preset cannot supply implicit permission to recompute
the request. Publish plan bytes atomically so concurrent readers cannot
observe part of a plan. Persist an available receipt even after refusal
or partial apply because it records the effects that did occur.

Equivalent selections from the form and flag paths produce the same
plan and digest. A plan can therefore cross those surfaces. The form
requires a controlling terminal.

A manual MCP registration notice uses the absolute runtime command
from its frozen plan. Read-only verification can offer a snippet after
resolving the current runtime. If resolution fails, prompt for a fresh
plan without a registration command.

Apply writes the frozen absolute peer command into host registration.
A later PATH change cannot substitute a different executable.

Portable bridge templates and legacy validation can accept bare peer.
New installation writes the executable from the frozen plan.

## Receipt permissions and digest scope

Hash regular files in lexical path order, with a NUL after each relative
path and file digest. Exclude the capability document that records the
payload digest. Emission assigns modes by path, so source modes do not
enter the digest.

On Windows, restrict the staged receipt to its owner before writing
because its inherited ACL can expose local paths and versions during
the write. Failure to establish that restriction blocks publication.

Measure the selected source tree. Hash the checked-in marketplace
payload before substituting any machine-local MCP command so a local
path does not register as a release payload change.

## Registration and receipt evidence

A parsed capability document can establish a broken component.
Presence alone supplies no functional witness, and a miss at an
unmeasured host location remains unknown. Verify distinguishes an
authentication refusal from a missing or broken executable.

Recognized credential or billing refusal establishes that the installed
process answered. Classify other nonzero version responses as unhealthy
and retain their diagnostic. Location evidence came from Claude Code
2.1.238 and Codex CLI 0.146.0 marketplace layouts. An empty scan at an
unmeasured agy location still leaves installation state unknown.

The capability scan reaches six directory levels. The deepest measured
layout needed five. A Desktop manifest with a matching settings entry
supplies registration evidence on disk. An absent marker alone cannot
establish which extensions the host can load.

Parse the registration payload even when the vendor mixes progress
banners with JSON. An absent enabled field supplies no registration
state. Deregister by marketplace identifier because the installed
path can already be gone when its inverse runs.

Compare invariant receipt fields only after independently validating
both receipts and their host-specific observations. Classify fields by
container because the comparator descends at that granularity. Artifact
identity follows digest and kind independently of order or local path.

Default uninstall preview leaves the apply receipt in place. A caller
can request a preview output path explicitly. Applying uninstall can
update its receipt at the default location.

Admit host-authored strings through typed checks before publishing them
to agent context. Count each rejection and replace the value with the
stable unadmitted marker. Check peer-authored fields against the receipt
contract at authoring time.

Host detection uses a configuration-root override independently of
credential state. Fresh CLAUDE_CONFIG_DIR and CODEX_HOME started logged
out in the 2026-08-19 and 2026-08-20 runs on Claude Code 2.1.238 and
Codex CLI 0.146.0. The agy 1.1.15 measurement supplied no verified
configuration-root override, so setup leaves it unset.

An uninstall with no tracked bridge still reports an explicit unchanged
entry. The entry identifies a receipt containing no bridge installed by
peer-setup.

Check the plan examples through the production loader as well as the
schema. Schema conformance checks shape. The loader checks the digest
that apply uses to establish plan custody.
