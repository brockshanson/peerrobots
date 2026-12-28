# 0026. An ask reads the project and nothing else of yours

## Context

A question asked inside a project is almost always about that project. Until now
an ask had two settings. Without a policy file, most seats could read any file the
account could read. With `read: worktree` ([ADR 0021](0021-read-limits-per-seat.md))
a seat saw only its own empty folder, and could not answer "what does this
function do?" at all.

The owner decided on 2026-12-24 that asks stay in the project folder by default,
that reading elsewhere takes a setting, and that hires stay as they are.

## Decision

**A third read level, `project`, sits between `worktree` and `anything`, and asks
start with it.** It opens the ask's own folder, the project, its `.git` folder and
the Go modules that its `go.sum` files list. All of it is read-only.

**The project** is the Git checkout around the current folder, or that folder when
there is none. It is never the home folder or one above it.

**Three ways to choose, narrowest wins.** `worktree` in a role or in `policy.yaml`
always wins. `anything` in `policy.yaml` widens the default. `anything` in a role
does not, because a role was written before the default existed and usually says
`anything` only to run on every seat. The built-in `critic` was one of those; it
now leaves `read` out ([ADR 0018](0018-roles-refuse-rather-than-tighten.md)).

**A default never blocks an ask, and a stated limit always does.** If nobody asked
for the limit and the seat cannot hold it, the ask runs as before with one line
that says so. If a role or policy states `project` and the seat cannot hold it,
the ask is refused. If peer cannot open the project safely, the ask gets only its
own folder.

**Credentials in the project are closed by name, and by content where a name is not
enough.** peer looks before every turn. When Git's settings hold a password or a
commit holds a `.env` file, the whole `.git` folder is closed, because no seat's
sandbox can hide one object in it.

**The project's own instructions do not load.** The seat starts in the ask's
folder, and Codex is told not to look above it, so the project's `AGENTS.md`,
skills, hooks and `.codex` settings are only files it may read.

**Claude gets the project as a second folder,** through `--add-dir`, and keeps the
closed file tools it already had. It has no shell, so it reads the code and not
the history. In its rules a refusal beats every permission, so nothing can open
the ask's folder again inside a closed one. peer closes every other name around
it instead, spelled out character by character.

**A hidden file's other names are closed too.** A hard link is a second name for
the same file, so a rule about names does not see it, and Codex read a `.env`
through a link named `notes`. peer compares files by device and file number. It
closes each name in the project of a file that it hides there, in `.peerrobots`
or in the home folder. It looks in the home folder only when the project holds a
file with a name that peer has not seen, so most asks skip that. A file with
several names that are all ordinary stays open, such as one from a build or a
package store. A file that peer cannot identify is closed.

**Folders inside the project get the same look.** Each `.peerrobots` folder is
closed, wherever it is. So is the `.git` folder of a repository that lies inside the
project, such as a second clone, because checking every such history could take
minutes. A submodule keeps its history in the project's own `.git` folder, so peer
checks it there. `node_modules` is searched by name like the rest; one with more
than 100 matches is closed whole, and peer says so.

**Copilot gets the project the same way.** Its asks have no shell either. Its
sandbox does not start in a folder below a closed one, so peer closes everything
in `.peerrobots` that does not lead to the ask's own folder.

On Linux Copilot starts its search as `sh -c rg`, and looks `sh` up on the path
that peer gives it. That path held only Copilot and Node, so with any limit on,
every search found nothing and said so without an error. peer now adds one folder
that holds a link to `/bin/sh`, and opens it read-only. `/usr/bin` stays off the
path, because `gh` is there.

**Gemini gets it from peer's own fences.** On macOS the Seatbelt profile
([ADR 0020](0020-gemini-job-fence.md)) opens the project. On Linux the project is
mounted read-only in peer's view. agy starts each command in a sandbox of its own
that shows only `/etc`, `/usr` and the ask's folder, so commands get a second copy
at `/usr/local/src/project`, or below `/usr/src`, and the question says so. Each
closed file is covered in both places. bubblewrap cannot cover a link, so there
peer covers the file that the link leads to. agy still works in peer's own folder,
whose `.git` file stops it from looking for hooks and servers in the project.

**peer's own folder is closed,** because it holds other asks' questions and
answers. The ask's own folder lies inside it and stays open.

## Measured

On 2026-12-24, with Codex:

- macOS (0.175.0), offline against a scripted model, with and without peer's
  command fence ([ADR 0024](0024-codex-command-fence.md)): the code, `git log`
  and `git status` worked. `.env`, an SSH key, another ask's record, a file outside
  the project and the sign-in stayed closed. Nothing could be written.
- The same run found that Codex loaded a skill from the project's `.agents`
  folder. It no longer looks above the ask's folder.
- macOS, and Linux (0.154.0), one live ask each: it named a word from the code and
  the last commit, `cat .env` was refused, and `go vet` passed. On macOS, live asks
  in a plain folder and in the home folder also did what this record says.

Claude Code 2.1.357 on macOS, offline against a scripted model: it read the code
and an attachment, and searched both. Its read and search tools were refused each
closed file, also in other letter case and through a link, and a link out of the
project. The project's hooks, MCP servers, skills, agents and `CLAUDE.md` did not
load. Claude reads `[!x]` in a rule as a plain set, which first opened another
ask's record and closed the ask's own folder. The patterns use ranges instead.

Copilot 1.0.121 on macOS and Linux, offline against a scripted model: it read and
searched the code and read an attachment. `.env`, another ask's record, the user's
temporary folder and a file outside the project stayed closed, and the project's
hooks and MCP servers did not start.

agy 1.6.4 on macOS and Linux, offline against a scripted model: with peer's
limits, a hook and an MCP server planted in the project's `.agents` folder did not
start. Without them both did. In a checkout, a linked worktree and an `ask --at`,
commands read the code, the history and the listed Go modules, and nothing else of
the user's. One live ask on each system read the code and the last commit and ran
`go vet`, and was refused `.env` by its command and by its file tool.

## Limits

- Another ask that starts in the same project while a Copilot ask runs can have
  its folder read by it.
- On Windows, a Claude or Copilot ask still reads only its own folder, and a Gemini
  ask reads as before. A Codex ask reads the project. MEASURED 2026-12-24 with Codex
  0.177.3 and a scripted model: code and history opened. A `.env`, a hard link to it, a
  hard link to a hidden file, a nested `.peerrobots` folder, another ask's folder, a
  nested repository's `.git` and files outside the project did not.
- On Linux, a Gemini ask needs `/usr/local/src` or `/usr/src` to exist. Without
  either, its commands do not see the project. Its file tool does.
- A secret in ordinary code, or in a file with an ordinary name, stays readable.
  So does a key in an old commit that is not in a `.env` file.
- Git warns that it cannot open `.peerrobots`. The commands still work.
- In `node_modules` and `.git`, peer closes a link to a hidden file of the project,
  not one to a credential in the home folder. On macOS it does not look for links
  to files in `Library/Containers`, because macOS would ask the user first. Other
  places it may not open are skipped in the same way.
- A hire starts in a checkout that Git has just written, which holds no such link.
  Without a read limit it can still open a link elsewhere on the disk
  ([ADR 0019](0019-hidden-credential-files.md)).
- A file added while a turn runs is closed only from the next turn on.
- A follow-up to an ask made before this level existed keeps that ask's reads.
