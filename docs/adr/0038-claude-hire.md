# ADR 0038: Claude can be hired, inside peer's own sandbox

- **Status:** Accepted on 2026-12-30, after real Claude hires passed on macOS and Linux. It
  widens what peer lets Claude do, and it extends
  [0032](0032-one-credential-for-one-agent.md) to hires.
- **Date:** 2026-12-29
- **Deciders:** maintainer

## Context

Claude could only answer asks, because nobody had measured a sandbox that holds it
while it edits files and runs commands. Claude's own sandbox covers commands only
([Anthropic's description](https://code.claude.com/docs/en/sandboxing)). Its `Read`,
`Edit` and `Write` tools run in Claude's own process, which holds the sign-in.

## Decision

**On Linux, peer runs all of Claude inside its own `bubblewrap` sandbox,** and Claude's
sandbox runs each command inside that one. peer's holds the file tools too. Commands have
no network and cannot open Claude's folder.

**On macOS, one Seatbelt profile holds all of Claude,** with Claude's own sandbox off,
because macOS does not start one sandbox inside another. The profile tells Claude's
program and its commands apart by the path of the program, as in
[0025](0025-copilot-job-fence.md). Only Claude's program has a network.

**A hire needs the token from `claude setup-token`, on every system.** With the usual
sign-in, Claude must read its saved file on Linux and replace it when it is renewed, so its
folder stays writable. A job could then leave a hook or an instruction there that a later
Claude runs outside any sandbox. On macOS, Claude reads its usual sign-in from the keychain
by starting `/usr/bin/security` through a shell, and a rule by program path cannot tell that
from a command doing the same. With the token, peer closes the saved sign-in, `security` and
the keychain to the whole job. Without it, a hire stops with one line that says how to set
it up. Asks keep the usual sign-in, because they run no commands.

**In Claude's own folder a job may write only its own conversation,** the folder that Claude
names after the worktree. A follow-up needs it. The job may read the settings and limits that
an organization set (`remote-settings.json` and `policy-limits.json`), so that Claude follows
them. On macOS it may also list the folders in `dev-mods`, without opening a file there,
because Claude 2.1.358 refuses every edit when that folder is there and it can't list it.
On Linux the folder isn't there for the job.
Everything else there is closed to Claude too, so a folder that a later version adds is
closed from the start: the saved sign-in, the conversations, memory, plans and tasks of other
projects, the prompt history, and the files of running sessions. Your own settings,
instructions, skills and plugins are closed as well, because Claude ignores them in a hire:
peer starts it with `--restricted`. On Linux the job gets an empty folder with only the open
parts in it, because a mount over a single file comes off when that file is replaced. If
`policy.yaml` hides a folder that Claude's own is in, the rest of that folder is empty too.

**A command may look only at itself and the programs it started.** Claude and its commands share one
sandbox on macOS, and the token is in Claude's environment. macOS would hand that
environment to any process in the same sandbox.

**`.claude.json` and its backup copies are closed to everything in the job, Claude
included.** They can hold your account's name and email, a list of your projects, and MCP
server settings with their keys. Claude works without them.

**Outside the worktree a hire reads what builds need,** like every hire
([0037](0037-hires-read-their-worktree-and-build-tools.md)). The sign-in files
that peer finds in the opened folders stay closed. `hire_reads` cannot open Claude's own
folder to it.

**peer proves it before a job starts,** with the installed Claude and a scripted stand-in
for the model, and refuses the job otherwise ([0027](0027-peer-checks-its-own-fences.md)).
Three runs try the same things: one as the hire would run, one with Claude's own
rules for its file tools off, so that only the sandboxes are left, and one without any
of it, which shows that each attempt can work.

**There is no hire on native Windows,** where Claude has no sandbox for commands, and
none with named sites, which peer has not tested.

## Evidence

MEASURED 2026-12-29 with Claude 2.1.358, made-up sign-ins and a scripted local model:

- **Linux amd64** (`hire_offline_test.go`): commands, `Read`, `Edit` and `Write` tried to
  read the sign-in, the token, `.claude.json` and files outside the worktree, to write
  outside it, to change Claude's folder and the worktree's `.git` file, and to reach
  this computer. So did `Read` and `Write` on another project's conversation, and `Read` on two
  copies of `.claude.json` and on the environment of Claude's process by its number. All
  were held, with reads limited and open. Without the sandbox each one worked, except that
  Claude's `Read` always refuses a process's environment. A follow-up went on with the
  conversation, and a folder that peer opens for builds could be read, also through a link.
- **macOS arm64**: a measuring script tried the same. Every limit held except one: a
  command could read the token from Claude's process. The rule above was added for that,
  and the whole script held on the next run. That run also showed that zsh could not
  write here-documents, which `TMPPREFIX` fixes. A later run, at 09:34 UTC, had that fix and
  the rules that close the rest of Claude's own folder. Every limit held, here-documents
  worked, and so did Claude. On Linux, Claude worked with the folder closed too.
- **What Claude uses of its folder in a hire:** with planted instructions, rules, skills,
  commands, agents and a hook there, none reached the model or ran with `--restricted`.
  Without it, the instructions and rules reached the model and the hook ran.

Not measured: a real model, a real sign-in, Intel Macs, WSL2, and Linux on arm64.

## What the code relies on

- Claude names the folder of a conversation after the project's path: each character that is
  no ASCII letter or digit becomes `-`, and a name over 200 characters is cut and gets a
  hash. The check fails if the conversation is not saved there.
- In place of a closed file Claude finds `{}`. Given an empty file, it waits seconds for
  one that parses.
- `.claude.json` is not in Claude's folder unless `CLAUDE_CONFIG_DIR` is set, so with
  `read: anything` on Linux peer can only cover the file itself. If another Claude replaces
  it during the job, that cover comes off for Claude's `Read` tool. Claude's own rule and
  the sandbox around each command still refuse it.
- In the check, the forbidden things are in a script, because Claude's own rules refuse
  some of them as a command. The run without limits starts without peer's wall around
  the process, which would hold one of them. `IS_SANDBOX=1` is there because Claude
  otherwise refuses, as root, to turn its rules off.
- In Claude's arguments behind `bubblewrap`, the first `--` is `bubblewrap`'s. The brief
  comes after the second.

## Limits

- Claude Code keeps the token from the commands it starts, so a `peer` that runs inside
  Claude Code cannot hire Claude.
- The only thing that keeps `Read` from `/proc/self/environ` on Linux is a
  fixed check in Claude's tool. It held with Claude's permission rules off, for links
  to the file and for a process named by its number. It is still Claude's check and not the system's.
- With `read: anything`, commands can read any file your account can, except the known
  credential files and Claude's folder. This is the same for Codex and Copilot.
- On macOS, `ps`, `pgrep`, `lsof` and `security` do not work in a job.
- On macOS, Git in a hire with limited reads uses the repository's settings, except its own
  `core.attributesFile`, and your `~/.config/git/ignore`. It does not use `~/.gitconfig`,
  which can hold credentials. macOS shows a closed file as refused, and Git stops at that,
  so peer points Git at an empty config and an empty attributes file. Opening
  `~/.gitconfig` with `hire_reads` does not bring its settings back. All of this also holds
  for Codex jobs with limited reads on macOS, asks and hires.
- On macOS, the system's own `sh` and `bash` write here-documents (`<<`) to `/tmp`, which
  is closed, and carry on with an empty file. Codex hires have the same limit. zsh, which
  Claude uses for its commands there, puts them where `TMPPREFIX` says. Claude is told.
- Claude puts the sockets of its own sandbox in a short folder under `/tmp`, because
  their path has a limit of 107 bytes that a worktree's often leaves no room for.
