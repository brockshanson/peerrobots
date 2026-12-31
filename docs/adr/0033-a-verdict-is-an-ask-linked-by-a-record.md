# 0033. A verdict is an ask, linked to its answer by a record

## Context

`peer judge` has one model check another model's saved answer. It needs a
seat, a fence, a budget slot, a detached worker and a saved reply, which is
everything an ask already has. It also needs two facts an ask does not
carry: which answer was reviewed, and what the verdict was. The registry row
has a parent link, but `parent_kind: "ask"` means "this is a panel", resuming
an ask requires that field to be empty, and row bindings are
checked against pinned storage schemas.

Second opinions raise false alarms, and judges often disagree about which
findings are false. A verdict must therefore be readable as evidence and
must never pass for an approval by accident.

## Decision

A judge is an ordinary ask. Its link to the answer is a small record in
`judges/<judge-id>.json` under the registry root, written before the seat
starts. Row listings skip the folder, and the row schema does not change.

The record holds ids, the turn and digests, never the verdict. Every reader
derives the verdict from the judge's own digest-checked reply, so the two
cannot disagree. A reply without exactly one valid verdict block is
`unparseable`, carries a null verdict and exits 5.

The judge's request carries no part of the first seat's own setup, except
the role it answered in, quoted as the author's and not the judge's. Peer's
preamble names that seat's scratch folder, and the findings instruction asks
for a second json block that would compete with the verdict. The answer sits
between marks that carry its digest; an answer cannot contain its own digest,
so it cannot close its own quote. The ask's effort is passed on only to a
`codex` judge, because no other seat takes one.

The judge reads the project the answer was about, wherever it is started, and
is told which commit the author saw. The files may have changed since, and a
judge that isn't told so disputes claims that were true.

The MCP tool starts the judge detached and does not let a cancel interrupt
the start: a cancel that arrives meanwhile stops the judge by id once there
is one.

The default judge comes from another vendor. A seat from the same vendor is
allowed when named, with a warning and `same_family: true` in the record a
reader sees. A verdict cannot itself be judged.

`revise` and `reject` stay under NEEDS YOU until the judged answer is
acknowledged or answered again. Acknowledging the verdict alone does not
settle it, unless the answer had already been acknowledged when the verdict came.
A later review without a usable verdict does not take back an earlier verdict.

A hire has its own judge (`peer hire --judge`), and `peer judge` refuses
hires. That judge picks one of several attempts from their code changes. This
one grades one saved answer. Both take `<agent>[@<model>]` and both prefer
`claude`; this one moves on to another vendor when `claude` wrote the answer or
is not ready.

## Consequences

An older `peer` shows a judge as a plain ask and ignores the record. Status
reads one record per ask row and, for judges, one saved reply. Deleting a
judge's reply loses the verdict, and peer then says so instead of guessing.
