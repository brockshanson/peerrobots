# 0020. A Gemini run on macOS can go inside peer's own fence

## Context

agy 1.6.3 has a shell sandbox that limits writes and the network, but not what
a command reads. macOS will not start one sandbox inside another, so peer
cannot add a read limit around agy and keep agy's sandbox. agy also needs the
network and the keychain to sign in, and its commands should have neither.

## Decision

**Every Gemini hire on macOS, and an ask when a role or policy says
`read: worktree`, starts inside one Seatbelt profile that peer wrote, and agy's
shell sandbox is off.** Every other Gemini launch still requires `--sandbox`. An
ask gets no `.git` folder and no Go modules.

A hire without a read limit gets the same profile with three differences, so
that it keeps what agy's own sandbox allowed: commands can also read all of
`/Applications`, `/Library`, `/opt/homebrew` and `/usr/local`; they can listen on
a localhost port, though not connect to one; and agy's own network is not
limited. Such a hire was not open before: agy's sandbox already refused
the home folder. It also refused the main `.git` folder and the Go module cache,
so `git status` and any Go build with a module failed.

An older profile, `gemini_outer_fs.sb`, stays switched off. It wrapped agy while
agy still started its own sandbox for each command, which macOS refuses, so every
command failed. This profile replaces agy's sandbox, so that does not apply.

- **The profile tells agy from its commands by program path.** Only agy may
  reach the proxy, the keychain and its own settings. A command that starts agy
  is refused, because it would get agy's rules.
- **agy's network goes through a local proxy** when reads are limited.
  It allows the hosts that Google lists for agy, business accounts included
  (https://antigravity.google/docs/business/networking, read 2026-12-24), on port
  443. Left out are the update servers and the hosts for client certificates. It needs a
  password made for that job, and refuses private addresses. Commands inherit the address and cannot connect to it.
- **agy can save a renewed sign-in.** It does so with `/usr/bin/security`, which
  writes the keychain file itself. Only that program may write there, and only agy
  may start it.
- **peer checks the profile before every launch.** Apple does not document the
  program-path rule. The check runs the real profile with system programs in
  agy's place, with cases that must work and cases that must fail. If one is
  wrong, agy does not start.
- **A command reads only the Go modules the job started with.** The module cache
  can hold private code from other projects. peer allows what `go.sum` lists in
  the starting commit, because a job can edit the `go.sum` in its folder.
- **The profile also refuses hidden places (ADR 0019)**, and refuses to rename a
  folder that holds one. agy's own rules cover only its file tools here.
- **agy may try any read.** Its own rule for files outside the workspace ends the
  whole turn, so inside the fence the settings allow `read_file(/)` and the read
  fails instead. `allowNonWorkspaceAccess` does the same, but on Linux agy's
  sandbox then mounts every parent folder read-only over the job, and commands
  could not write there. Two live hires on 2026-12-24 failed that way.
  agy's file tool is still refused its own sign-in files by name.
- **peer finds the `.git` folder from the repository, not from the job.** A job
  can rewrite its `.git` file, and can build a second repository that points
  back at the job. So peer records the real one before each turn and uses only
  that. Its Git calls there also fetch nothing, because a repository's settings
  can name a program to fetch with.
- **A background worker applies the recorded limit again**, or does not start.
- **agy's Auto mode stays off**, because it forces agy's own sandbox back on.
  One allow rule, `command(*)`, lets commands run. The profile is what limits
  them.

## Measured

On 2026-12-24, with agy 1.6.3 on macOS 27.3. A live hire found a bug in a Go module,
fixed it, and ran `go vet`, `go build` and `go test`. Reading a planted file
outside the worktree and connecting to a site both failed, also in a follow-up
turn. A planted `.agents/hooks.json` ran, and could not read or write outside
the worktree or reach the network. peer has since started refusing a hire into a
repository with such files, so the profile is the second defence against them.

The same day it was repeated through `peer` on agy 1.6.4, with a background hire
and two follow-ups: the job built and tested its fix, and the outside file, saved
preferences and the network were refused. A folder in the worktree that
`hidden: also` names could not be read, written to or renamed, while a file
beside it opened.

Later that day asks moved into the same fence. A live ask read its attachment,
wrote and printed a file, and was refused the outside file by its file tool and
by a command. A follow-up gave the same result.

The same evening a plain hire ran about 60 checks in this profile, and the same
checks in agy's own sandbox. Git's history and Go builds with modules worked only
in this profile, a command could query the keychain only in agy's, and nothing
else changed. A project's `.agents/hooks.json` was present and did not run. A
hire that started after the Google sign-in had lapsed renewed it and finished,
but could not save it, where a hire in agy's sandbox did. The profile now allows
that save.

Attacks on the profile found three gaps that are now closed and tested: reading
another program's environment, reading saved preferences, and stopping other
programs. `(target others)` leaves out programs in the same process group, so
the profile denies `process-info*` and re-allows a command only itself and the programs
it started. Programs that those start stay closed to it, so a tool that measures a whole
process tree misses them. The agent may also look at its job's programs. Until v1.0.1 a command could look at the agent too.
Reading the environment is refused only when `process-info*` and the
`kern.procargs` sysctl are both denied.

`pgrep` and `pkill` got past both. They ask a system service outside the sandbox,
`com.apple.sysmond`, and `pgrep -fl` printed another program's whole command
line, though not its environment. The profile now refuses that service.

A review by Codex then found that a hire started with `--detach` ran without
this fence, that commands could open hidden places in the worktree and the whole
module cache, and that they could write to another terminal. All are fixed and
tested. A command can use only a terminal it opened itself.

## Limits

- What agy reads goes to Google, and an allowed site can carry data out.
- File names, sizes and dates outside the worktree stay visible.
- Commands can read the repo's `.git` folder, including its config. `go build`
  needs it to record the commit.
- A build cannot download a missing Go module, and `go list -m all` can fail,
  because it asks for modules a build does not need. Other toolchains that keep
  packages in the home folder were not tried.
- `secrets: none` holds here. For Codex and Copilot on macOS, ADRs 0024 and 0025
  add it. It rests on an offline test in which a command tried to read another
  program's environment, with a control outside the fence that could.
- Not measured: a business account, a sign-in that expires in the middle of a
  turn, and macOS versions other than 27.3, which the check before each launch is
  there for.
