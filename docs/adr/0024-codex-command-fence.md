# ADR 0024: Codex's commands can run in peer's own fence on macOS

- **Status:** Accepted
- **Date:** 2026-12-24
- **Deciders:** maintainer

## Context

On macOS any program can ask the system for another program's arguments and
environment, through the `kern.procargs2` sysctl. Codex's own sandbox leaves that
call open, so a role with `secrets: none` refused Codex there. Codex has no setting
that closes it, and macOS refuses to start one sandbox inside another, so peer
could not wrap Codex and leave Codex's sandbox on.

Wrapping all of Codex with its sandbox off would put the Codex sign-in in the same
place as the commands. The sign-in has to stay out of their reach.

## Decision

Codex can send its commands to a second process, `codex exec-server`. On macOS,
peer uses that:

- **The command server** runs every command, file edit, image read and skill read.
  It sits in the fence that Gemini jobs use (ADR 0020), without network, keychain,
  Codex's home or the sign-in. It cannot write `.git`, `.agents` or `.codex`.
- **The main process** holds the sign-in and talks to OpenAI. It can start only its
  own JavaScript helper, and it cannot see inside the job's folder. In the user's home
  folder it can open Codex's own folder and the keychain, list the folders above the
  job's folder, and open the three files named below. It can open nothing else there.
- `CODEX_EXEC_SERVER_URL` points the main process at the server. With it set, Codex
  has no local place to run a command, so nothing falls back to the main process.

**It is the default.** Codex asks and hires run in peer's fence unless `policy.yaml` says
`secrets: anything`. A role cannot turn it off, as with the default for reads. If
the fence cannot start or the check fails, the job does not start, and the message
names that setting. Nothing falls back to the vendor's sandbox by itself, with one
exception.

**A company policy can rule it out.** Codex must run with `danger-full-access` here,
because peer's sandbox takes the place of its own. A company can forbid that mode with
`allowed_sandbox_modes`. Codex then stops before it calls the model, and names the rule.
If nobody stated `secrets: none` and the job does not search the web, peer starts it
again in Codex's own sandbox and prints one line. The answer's label, the record and the
JSON (`fence_downgrade.reason: company_policy`) say that the secrets limit is not
enforced, and follow-ups stay there. If a role or policy states `secrets: none`, or the
job searches the web, it stops and the message names the company policy. Any other
failure stops the job as before.

**peer proves it before a job starts.** A pass is saved and used again for up to seven
days, until Codex, macOS, peer or the way it is started changes. The proof runs the job's own Codex, fences and server
against a stand-in for the model on this machine. A command has to run, and the
same run must fail to read a planted sign-in, change it with a patch, open an image
outside the folder, or see another program's arguments. Codex's JavaScript tool
runs in the main process's helper, so the run also gives it a script that tries to
read the planted sign-in, start a program and open a connection. There is no list of
accepted versions. If the check fails, the job does not start.

**The server's address is a secret.** Codex cannot send the token that the server
asks for, so peer listens on a random path and adds the token itself. The path is
only in the main process's environment, which commands cannot read. The server
gets only a hash of the token. If the server ends, another program could
take its port, so peer sends the token on a new connection only after it has seen
that the server still runs.

**The repository's own Codex settings are not used.** The main process would refuse
to start if it found a `.codex/config.toml` that it could not open, so its fence
hides the names in the job's folder too. peer also marks the folder untrusted and
turns approvals off, because Codex asks for approval in an untrusted folder.

**The user's `environments.toml` is left out.** That file replaces the variable. If
there is one, peer gives Codex a folder of links to its real home without it. Codex
follows the link when it saves a renewed sign-in.

**Codex lists the folders above the job's folder when it starts.** It stops if it cannot,
so the main process may read the names in those folders, but not the files. Until
2026-12-25 the fence refused that, and no job started in a project under the home folder.
The tests kept their project in the system's temporary folder, so they passed.

**`AGENTS.md`, `AGENTS.override.md` and `hooks.json` may be links.** Dotfiles managers make
Codex's own files links into another folder. Codex stops if it cannot open one, so the main
process may read the file that such a link leads to. The command server may not. Codex
ignores a linked file in `rules`, with or without this fence.

**Codex's sign-in must be in `auth.json`.** peer starts Codex with
`--ignore-user-config`, and Codex 0.175.0 then looks only there, whatever
`cli_auth_credentials_store` says (source: `codex-rs/config/src/types.rs` and
`core/src/config/mod.rs`). So a sign-in kept in the keychain works for no job that
peer starts, with or without this fence. peer says so and names the setting.

## Rejected

- **Fencing all of Codex, with its sandbox off.** Its patch tool runs in the process
  that holds the sign-in, and offline a patch deleted `auth.json`.
- **A list of tested versions.** It would refuse a new Codex that works.

## Evidence

MEASURED 2026-12-24, macOS 27.3, codex-cli 0.175.0, against a scripted local model
with a made-up sign-in (`split_offline_test.go`):

- 24 attempts by command, patch, JavaScript tool and image tool to read, copy,
  change or delete the sign-in, or to reach a file, program or port outside.
- An expired sign-in, and one refused in the middle of a job, were each renewed once
  and saved, also through the folder of links.
- A follow-up kept the fence. MCP servers in the repository's settings, the user's
  settings or the arguments did not start.
- After a cancelled job, and after peer was killed, no process was left.
- Without the variable, the check failed.

MEASURED the same day with a real sign-in: a hire that fixed a bug and ran the
tests, a follow-up, and an ask. The hire was refused the sign-in. The ask was
refused another folder, `/tmp` and the process list.

## Limits

- A job that runs the full check starts about 0.7 seconds later. One that reuses a
  saved check starts at about the same time as without the fence. (Medians of five
  runs with a local model, codex 0.175.0, 2026-12-25 UTC.)
- `lsof` and `security` do not work in a job. `pgrep`, `ps` and `top` do not either,
  but they already fail in Codex's own sandbox.
- File names, sizes and dates outside the job's folder stay visible.
- A role with `web: on` always uses it on macOS, so Codex keeps its shell while it
  searches (ADR 0022).
- The company policy was MEASURED 2026-12-25 (UTC) on Linux only, with codex-cli 0.154.0
  and a made-up `/etc/codex/requirements.toml`: it refused `danger-full-access` with
  approvals off, and accepted the permission profiles that peer uses in Codex's own
  sandbox. The program for macOS (0.175.0) holds the same message. A run on a Mac needs
  a real managed file, which takes an administrator.
- Not measured: Intel Macs and macOS versions other than 27.3. The check before a
  job is there for them.
