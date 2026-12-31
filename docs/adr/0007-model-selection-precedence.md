# 0007. Model selection precedence

## Context

Each seat's model can be set from the CLI, the MCP tool, and several
environment variables, some of which predate the current naming. Silently
honouring two disagreeing sources hides which one is in effect.

## Decision

One resolver serves every seat. Precedence, highest first:

1. An explicit `--model` flag or MCP `model` argument. It short-circuits
   everything below, so it never fails over variables the caller did not
   ask to reconcile.
2. The `model` that the call's role names for this seat. peer passes it on as if the
   call had named it ([ADR 0034](0034-roles-choose-models-and-policy-takes-patterns.md)).
3. `PEER_MODEL_<SEAT>`, derived mechanically from the seat name
   (uppercase, `-` to `_`), so a new seat needs no code.
4. Legacy aliases per seat, most authoritative first. One that resolves the
   model prints a deprecation warning.
5. The driver's default.

A namespaced variable and a legacy alias that are both set and disagree is
a hard error, as are two disagreeing legacy aliases.

## Consequences

Legacy names keep working until they are removed deliberately, and a
conflicting configuration fails loudly instead of picking a winner.

## Legacy Codex continuation

The teammate wrapper sends the registered model on every resume. A
resume with no model flag selected the CLI default in a 2026-08-03
measurement on Codex CLI 0.146.0. A thread ID establishes conversation
continuity independently of model selection.
