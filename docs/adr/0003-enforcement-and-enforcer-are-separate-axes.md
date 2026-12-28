# 0003. Enforcement and enforcer are separate axes; split slats carry sub-claims

## Context

"Nothing stops this" and "the provider stops this, by a mechanism we
neither own nor can audit" are different facts about a seat, and they
change independently. Some slats also split: `net` has a local half
(sockets opened by tools on this host) and a mediated half (web tools that
fetch through the provider's own infrastructure). One seat can hold one
half strongly and the other not at all.

## Decision

A slat records `Enforcement` (what kind of claim) and `Enforcer` (who holds
the mechanism: none, peer, or provider) as separate fields. Slats with
halves that move independently carry `SubClaims` on the ceiling and
profile, each with its own enforcement and enforcer; the parent word is
derived from them and checked for over-claiming.

## Consequences

Averaging the halves into one word would hide the strongest mechanism on a
seat or claim one that does not exist. The cost is a larger schema:
consumers that only want the parent word can read it, and the sub-claims
are there for anyone auditing a claim.

## Schema version signal

Schema filenames and identities are stable reference namespaces.
Document schemas pin their content version through the instance version
field, or through the version element of a tagged encoding where used.
Embedded fragments use a root `$comment` with `schema-version: X.Y.Z`.
An instance field on a fragment would change its embedding documents,
and a custom keyword would require validator vocabulary support.

## Narrowing claims

A grant can narrow a sub-claim's mode while its mechanism, enforcer and
scope remain the same. The parent reports the weakest enforcement in
its sub-claims. When honor reasons differ, it reports the reason
farthest from enforced.

Disclose honor downgrades in the structured ask and result objects.
A caller that reads JSON gets the same fence information when it
replays the result as when the ask ran.

## Decomposition compatibility

The parent can report a weaker claim than its weakest sub-claim.
The rollup ranks brokered between honor and enforced and requires
all declared halves. Clamp a copy of the ceiling so concurrent
engagements can narrow their grants independently.

Honor reason stays optional in the wire schema for compatibility.
Derivation checks the pairing in code. The whole-profile unknown
placeholder can omit a reason. A primitive sub-claim still needs
its own reason. A degraded Gemini ceiling drops the old network
sub-claims because the verification gate rejected their evidence.

A help summary derives its lead from the enforcement level. Published
help includes facts supported by the shipped code and omits maintainer
provenance. Report an unavailable seat separately from an evaluable
seat that offers honor.

The schema constrains the version field's shape and gives the active
version in its examples. Check the Go writer's single version constant
against that example.
