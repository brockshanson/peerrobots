# 0037. A hire reads its worktree and what builds need

## Context

Without a stated limit, a Codex or Copilot hire could open any file the account can
read, apart from the hidden credential files ([ADR 0019](0019-hidden-credential-files.md)).
[ADR 0026](0026-asks-read-the-project.md) limited asks by default and left hires as they
were. `read: worktree` ([ADR 0021](0021-read-limits-per-seat.md)) limits a hire, but it also
closes the main checkout's `node_modules` and every package cache, so ordinary builds of
Node, Python, Rust, Java and Ruby projects stop.

## Decision

**A hire that nobody gave a read limit starts with a level of its own, `build`.** It is
`read: worktree` plus what builds read elsewhere: toolchains, package caches, folders on
`PATH`, the checkout's installed dependencies, and the object stores a shared clone borrows
from. The level is recorded and passed to child runs. It ranks between `project` and
`anything`. No role or policy can state it, because it means "nobody chose".

**The rest opens in `policy.yaml` only.** `hire_reads` adds folders. `read: anything` there
or in a saved role opens everything, as it always did. In a role that an agent wrote for one
call it does not widen the default, or an agent could undo this for the next one.
`read: worktree` and `read: project` keep their meaning, and refuse `hire_reads` beside them.

**A default never blocks a hire, and a stated limit always does,** as for asks. Where the
agent cannot hold the default, the hire runs as before and one line says so.

**The list names folders of published packages, never a folder that holds a sign-in.**
`~/.cargo`, `~/.m2` and `~/.gradle` hold both, so only parts of them are on it. A settings
file that tools read at every start opens only while peer can parse it and knows every
setting in it. A search for words such as `token` runs too, but isn't enough alone: Bundler
keeps a password under the name of a server, and conda keeps a token in a URL, so
`~/.bundle/config` and `~/.condarc` never open. On macOS a refused read is an error and not a missing file, and some tools stop there.

**Each installed Python and Node has its own settings file.** The hidden list
([ADR 0019](0019-hidden-credential-files.md)) covers only those beside the programs on `PATH`,
and this level opens the rest of `~/.pyenv`, `~/.nvm` and the checkout's `.venv`. So peer looks
through every opened folder at the start of a turn for `pip.conf`, `npmrc`, `.condarc` and the
like, and closes them for that turn. It passes over package folders and goes five folders down,
which took a quarter of a second on one Linux computer.

**The main checkout stays closed apart from its dependency folders.** It holds `.env` files
and uncommitted work, and the hire has its own copy of the code. A dependency folder opens
only when it is a real folder: a commit can hold a link named `node_modules` that leads
anywhere. A link inside an open folder is held by the sandbox, which looks at where it leads.
Build output is left out, because it can hold copies of the project's settings.

**A pattern under `hidden:` holds for a hire without a stated limit.** Before, a pattern
without a folder refused every such hire ([ADR 0034](0034-roles-choose-models-and-policy-takes-patterns.md)).
peer now looks through the checkout's dependency folders and those in `hire_reads` before each
turn, and keeps one with a match closed. Package caches count as installed programs, which
such a pattern never covered.

**A repository that yours borrows from counts as history too.** Its objects can be read
through yours, though your own refs don't lead to them. peer checks each such repository's
refs and staged files, and refuses the hire when it can't read them. It does not use
`git log --alternate-refs`: Git takes the command for that from the project's own settings,
and passes over a repository that it can't read.

Amended 2026-12-30. That repository now needs a line in `hire_reads`, and without one the
hire doesn't start ([ADR 0026](0026-asks-read-the-project.md)). Git doesn't work in the
worktree without those objects, so a refusal is clearer than a hire that fails later. The
same check covers a `.git` file that leads to a repository which doesn't list the folder as a
checkout. A hire that may read anything skips both.

**The result says what was closed.** Drivers hand over what commands printed. peer looks in
it for a refused path that exists and is closed, and names the path, the setting and the
command that continues. The path can be made up, so the message
says that the hire asked for it and doesn't advise opening it. The hire is told its limits at
the start, so it reports a missing
file and does not work around it.

**Gemini keeps the fence it had.** It already stayed in its worktree, and turning on
`read: worktree` also changes its network rules, so only its macOS profile gains the folders.

## Measured

On 2026-12-29 with Codex 0.180.0's own sandbox on Linux and no model call. These passed with
the default, and the Node, Python, Rust, Java and Ruby ones needed more than
`read: worktree`: `npm test`, `npm ci --offline`, `pnpm test`, pytest in the checkout's
`.venv`, a project on uv's Python, `cargo test`, `cargo clippy`, `go vet`, `go test`, Maven,
Bundler, `make` with a C compiler, and Git in a shared clone. A sibling project, the
checkout's `.env`, links to closed places, and the credentials of Cargo, Maven, Gradle and
uv stayed closed. `uv run`, `pnpm install` and Gradle failed as they did with open reads,
because they write to their caches.

Not measured: macOS, native Windows, and any real Copilot or Gemini hire.

## Limits

- The Git history holds every file that was ever committed, credentials too.
- peer does not search the opened folders for other secrets. A `.env` file in a `hire_reads`
  folder can be read.
- A Gemini hire that searches the web on native Windows gets no quick check, so on a version
  of agy that nobody measured it runs without this limit and one line says so.
- An npm workspace links from `node_modules` into the closed checkout. The hire has to
  install inside its worktree.
- A closed path is found only in what a command printed. A tool that swallows the error
  leaves no warning.
- On Linux and Windows `hire_reads` does not reach a Gemini hire.
