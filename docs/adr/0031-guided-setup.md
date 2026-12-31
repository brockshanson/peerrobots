# 0031. Setup is one guided command

## Context

After an install, a person had to know about `peer doctor`, `peer-setup ubuntu` and a
plan and apply pair for each agent, and in which order. All of it was optional, and
nothing said so in one place.

## Decision

**`peer-setup` alone, in a terminal, walks through it.** `install.sh` offers the same guide.
It stays out of `peer`, which does no installing.

**The guide owns no change.** Each one goes through the plan, apply and Ubuntu code that
the separate verbs use, so checks, rollback and receipts are the same. Its receipts have
the names docs/uninstall.md gives.

**Every question defaults to no, and no terminal means no change.** In a script,
`peer-setup` alone still prints its usage and exits 2.

**The installer doesn't ask while input is waiting.** People paste an install block whose
next line sets `PATH`. A shell without bracketed paste leaves that line in the terminal,
where a question would take it as the answer.

**Under sudo it stops.** macOS keeps the user's home folder there, so the plugins would
become files that only root can change.

**peer keeps no list of install commands.** doctor links to each vendor's page. The
exception is Copilot on native Windows, where peer's limits hold only on the version it
measured.

## Consequences

A new agent plugin has to be added to the guide as well as to the presets. `agy` and
Copilot have no step, because peer has no plugin that they load.
