# 0030. A team lead requests work and peer starts it

## Context

A lead that can write only in scratch may need a builder that can edit a
worktree. Under [ADR 0029](0029-agents-define-roles-within-their-callers-limits.md)
the lead cannot give itself that permission.

## Decision

The operator defines a team with a lead, named members and a budget of 3 to
32 starts. The file fixes each seat, role and verb. The lead runs as an ask.
Check every member against the caller, seat and policy before starting the
lead. A member may have different permissions from the lead because the
operator assigned them. The outer caller still caps the entire team.

A lead responds with one fenced `peer-team` block of JSON. It can finish or
request named members. Refuse a second block, ambiguous fields or an unknown
member. A review identifies an earlier hire by its step label. Peer obtains
the commits itself and attaches the diff. Members run in order so each has
a record before another can request a review.

Count each lead turn and each attempted member start, including failures.
Keep the final start for the lead to close the run. A failed member is
reported to the lead even when it returned some text. A failed lead stops
the run.

## Consequences

The budget is per run and counts starts. Other runs have their own budgets.
The existing ask limit still applies to fresh asks. Each member keeps its
ordinary ask or hire record and identifies the lead as its caller.

The team runs in the foreground. After an interruption the records are
readable individually. There is no team resume. A lead can be mistaken or
persuaded by a member’s answer. The operator still decides whether to land
the change.
