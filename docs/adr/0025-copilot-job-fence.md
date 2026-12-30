# ADR 0025: A Copilot hire can run in peer's own fence on macOS

- **Status:** Accepted
- **Date:** 2026-12-24
- **Deciders:** maintainer

## Context

Copilot's own sandbox leaves open the macOS call that shows another program's
arguments and environment, as Codex's does (ADR 0024). A role with `secrets: none`
therefore refused a Copilot hire there. macOS refuses to start one sandbox inside
another, so peer cannot add its own around Copilot's.

Copilot 1.0.121 cannot send its commands to a second process as Codex can. Its
patch and view tools run in the process that holds the sign-in.

## Decision

On macOS, peer runs a hire's whole Copilot in the fence that Gemini jobs use (ADR 0020), with Copilot's own sandbox off. The
fence tells Copilot's program and the commands it starts apart by the path of the
program:

- **Commands** get the job's folder, installed tools, and the named sites if there
  are any. They have no other network, no keychain, and no access to Copilot's
  home. They cannot start Copilot.
- **Copilot's program** reads its sign-in from the macOS keychain and connects out
  on port 443, as it does without the fence. In its own home it may write only the
  conversation, logs, temporary files and its usage report. Its settings, hooks,
  MCP list, instructions, plugins, sign-in record and code are closed to it, so
  its patch tool cannot change them for this job or the next one.

peer writes the settings file itself. It gives the commands their temporary folder
and, with named sites, peer's proxy.

**It is the default.** Copilot hires run in peer's fence unless `policy.yaml` says
`secrets: anything`. A role cannot turn it off, as with the default for reads. If
the fence cannot start or the check fails, the job does not start, and the message
names that setting. Nothing falls back to the vendor's sandbox by itself.

**peer proves it before a job starts.** A pass is saved and used again for up to seven
days, until Copilot, macOS, peer or the way it is started changes. The proof runs the job's own Copilot in the job's
fence, with a made-up home and a stand-in for the model on this machine, and with
Copilot's own permission checks off. A command has to run. The same run must fail
to read a planted sign-in, see another program's arguments, change the settings or
add a hook, and, with `read: worktree`, open a file outside the folder. The check
also fails if Copilot offers a tool other than the five that peer allows, because
peer has not tested where another one would run. There is no list of accepted
versions. If the check fails, the job does not start.

**A sign-in kept in a plain file moves to Copilot's environment.** Copilot can save
its token in `config.json`, where its view tool could read it. peer leaves it out of
the job's copy and passes it in `COPILOT_GITHUB_TOKEN`, which Copilot does not hand
to the commands. The fence closes Copilot's environment to them, the user's own
`config.json`, and the homes of peer's other Copilot sessions. Copilot does hand it
to the `git` it starts itself, so peer puts a `git` first in its path that drops it.
The check before the job plants a token there and looks for it in a command, and in
what macOS tells a command about Copilot's process. In v1.0.0 that last way was open. A saved
sign-in that is not one plain token is refused.

## Rejected

- **A list of the servers Copilot may reach.** The names depend on the kind of
  subscription, and one that is missing would break a working job. Without the
  fence, Copilot's program has the same reach.
- **Passing variables to the commands through `BASH_ENV`.** They did not arrive.

## Evidence

MEASURED 2026-12-24, macOS 27.3, copilot 1.0.121, against a scripted local model
(`jobfence_offline_test.go`):

- 24 attempts by command, patch, view and search, with Copilot's own checks off, to
  read or change the sign-in, settings, hooks, MCP list, instructions, plugins or
  program, or to reach a file, program or port outside.
- Commands, patches, Go, Python and Git worked, and a follow-up kept the fence.
- With named sites, commands reached no other name and no address directly.
- With one rule broken at a time, the check before the job failed each time.
- With a made-up keychain and no network, Copilot found its sign-in under these
  rules and went on to call GitHub.

With a real sign-in and a real model (Copilot 1.0.121, macOS 27.3, 2026-12-25 UTC),
one hire and one follow-up ran a script in this fence with one named site:

- Refused: a read and a write outside the job's folder, a second site, and the
  named site without peer's proxy. The same script did all of these without the
  fence.
- A planted environment variable did not reach the script.
- Reads and writes in the folder worked, and so did the named site. The
  follow-up remembered the first turn.

These two calls used Copilot's shell only. Its patch, view and search tools were
tested offline.

## Limits

- A hire that runs the full check starts about 1.6 seconds later, and one that
  reuses a saved check about 0.5 seconds later. (Medians of five runs with a local
  model, 2026-12-25 UTC.) With `secrets: anything` in the policy, hires use Copilot's
  own sandbox.
- If Copilot's own path checks failed too, its patch tool could change the saved
  conversation of the same hire, and its view tool could read which account is
  signed in. Neither holds the token.
- `lsof`, `security` and Unix sockets in the job's folder do not work in a job.
  `pgrep`, `ps` and `top` do not either, but they already fail in Copilot's own
  sandbox.
- File names, sizes and dates outside the job's folder stay visible.
- Not measured: Intel Macs and macOS versions other than 27.3. The check before a
  job is there for them.
