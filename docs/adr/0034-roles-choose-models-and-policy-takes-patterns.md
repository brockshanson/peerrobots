# 0034. Roles choose models, and policy takes patterns

## Context

A role said who an agent is and what it may touch, but every call had to name the
model again. An operator could hide a file only by its full path, so a new `.pem`
file stayed open until someone listed it.

## Decision

**A role names a model for each agent, as a map.** Any agent can run a role, so one
word would mean different things on each. A plain word is refused with the form to use.
Only Codex takes an effort, and naming one for another agent is an error, because peer
would otherwise ignore it.

**A role's model is a choice, not a limit.** The call wins over the role, and the role
wins over the environment, which is about the machine and not about this job
([ADR 0007](0007-model-selection-precedence.md)). peer passes the role's model to the
resolver as an explicit one, so nothing replaces it. The role's hash covers model and
effort only when the role names one, so the hashes of roles saved earlier stay the same.

**Policy lists the models and efforts each agent may use, and peer checks the result.**
The check runs on the name peer is about to pass on, whoever chose it, on every launch,
background start and follow-up. A role from an agent can therefore never go past the
operator's list. The list is exact names. peer has no order of models or efforts to
compare against, and a name it does not know, or no name, is refused. The seven limits of
`peer mcp-serve --limits` stay seven: nested launches read the same `policy.yaml`.

**peer expands patterns itself and closes the files by path.** The agents' sandboxes read
wildcards differently or not at all, and bubblewrap mounts over files that exist. So a
pattern becomes a list of files at the start of each turn, and those go through the paths
measured in [ADR 0019](0019-hidden-credential-files.md). Rejected: Seatbelt's own
regular expressions, which would also cover files made during a turn, but only on macOS and
only for the agents that peer wraps itself. One rule with one known gap is easier to rely on.

**A pattern that would not hold is refused.** It must never look active when it isn't.

- A name without a folder is looked up in the project. Where a job can read anything outside
  it, peer would miss files, so it refuses the job. The installed programs, package caches
  and downloaded Go modules that a hire opens by default are not covered, and the hire runs. Looking through a whole home folder
  before every turn is slow, and closing every `.pem` on the system breaks TLS.
- Native Windows refuses patterns. Short names, streams and other spellings of one file
  were not tested there.
- Only `*`, `?` and `**` are special. Other characters that some tools read as wildcards are
  errors, as are letters outside ASCII beside a wildcard, which macOS can spell two ways.
- Letter case never matters. macOS opens one file under two spellings, and elsewhere closing
  too much is the safe mistake.
- Git history counts: every commit on a branch or tag, staged files in every worktree, and
  submodules. Rename detection is off, because it could leave a file out. A submodule's
  history does not say where it is checked out, so only names without a folder apply there.
- A file that matches in the job's own folder stops the follow-up, as a listed path does.

An ask that would lose its history gets a copy without the matching files. The copy uses the
same patterns, so the two cannot disagree. A hire reads the real repository and is refused.

**What the operator hides is not sent either.** An attachment or a `--review` change that
`hidden.also` covers is refused. Before this, `also` stopped an agent from opening a file but
not a caller from attaching it.

## Consequences

- A file made during a turn is open until the next one. The documentation says so.
- With a model list, a call that names no model runs only if the model that peer picks is on
  it. The pick follows what the vendor offers, so it can leave the list on its own.
- An older peer refuses a role file with `model` or `effort`, and a `policy.yaml` with a
  model list. It reads a pattern as a literal path, so it hides nothing by it. Update every
  peer that shares the config folder.
- Roles have no list of hidden files. If they get one, it has to add to the policy's.
