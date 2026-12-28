# 0002. A fence is five resource slats, each enforced or honor

## Context

Every seat (`codex`, `gemini`, `claude`) runs a vendor CLI that can read
files, open sockets, call services, write the shared ledger and see
environment secrets. Callers need to know which of those limits a
mechanism actually holds and which the model was merely asked to respect.

## Decision

A fence has five slats, each naming a resource: `fs`, `net`, `services`,
`ledger`, `secrets`. Each slat is either `enforced` (a mechanism stops the
action) or `honor` (the model was asked). A slat that only borrows its
enforcement from another slat is not a slat: an earlier `git-remote` slat
was removed for that reason, and its residual concern lives in `net`'s
detail text.

Every `honor` cell carries a machine-checked reason class: `unset` (a
lever exists and is not pulled), `unbuilt` (no mechanism exists for that
seat yet), `unmeasured` (a probe exists and has not reached the path), or
`underived` (the value is a function of other slats). `structural`, meaning
no lever of any kind exists, is reserved and currently unused.

## Consequences

`peer help seats --why` prints each slat's class, and per-driver tally
tests pin the counts. An honor cell is a question ("which lever has nobody
pulled?"), not a ceiling: at least one cell that read as permanently
honor became enforced by adding argv the vendor CLI had shipped all along.
Claims must be backed by a probe or a measured version, never by prose.

## Write capability and enforcement

An enforced filesystem ceiling bounds whatever writes the seat can make.
A seat may meet that ceiling by withholding all write tools. Delivery
therefore requires a separate write-capability check before the
orchestrator assigns an on-disk answer. Claude's closed tool roster is an
example of an enforced filesystem ceiling with no write capability.
