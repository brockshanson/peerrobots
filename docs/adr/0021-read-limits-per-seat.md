# 0021. Each seat keeps reads to the job's folder its own way

## Context

`read: worktree` ([ADR 0018](0018-roles-refuse-rather-than-tighten.md)) ran only
on Gemini on macOS. peer cannot put one fence around every seat: macOS will not
start a sandbox inside another, and Codex, Copilot and agy each start their own.

## Decision

**Each driver holds the limit with the vendor's own controls where they are
enough, and refuses it where they are not.**

- **Claude** already runs with `--restricted`, which keeps its file tools to the
  ask's folder, and has no shell. The limit changes nothing in its launch.
- **Codex** gets a permission profile that refuses everything except the job and
  named places. The profile differs per system. peer runs Codex from a copy in
  `/tmp`, and on Linux refusing `/tmp` also stops that copy, so every command
  failed. A Linux profile has no parent and never grants `/tmp`. The same
  profile on macOS opens `/tmp`, so there it extends Codex's own and refuses it.
- **Copilot** keeps its own sandbox, which already refuses the home folder.
  `allowDevToolAccess` is off for every hire: left on, it tried to write to a
  shared package cache that peer's outer Linux fence keeps read-only, which
  stopped the command. On macOS the sandbox still opens all of `/opt/homebrew`
  and `/Library`, so the limit also refuses `/Library/Application Support` and
  Homebrew's settings and data.
- **Gemini on macOS** uses peer's Seatbelt profile
  ([ADR 0020](0020-gemini-job-fence.md)).
- **Gemini on Linux** starts in an empty root that holds system folders, tools,
  the job and agy's scoped home. agy's sandbox stays on inside it. That sandbox
  gives commands a second empty root with only the job, `/etc` and `/usr`, so
  peer shows the `.git` folder and Go modules below `/usr/local/src`.

**On Windows** no outer fence of peer's is involved:

- **Codex** extends its own profile, as on macOS. That profile leaves
  `C:\ProgramData` readable, so the limit refuses it by name.
- **Claude** and **Copilot asks** work as on the other systems. Copilot starts
  its search program through PowerShell there, from a package folder that the
  limit opens. A Copilot hire stays refused, because its sandbox lets DNS
  lookups out.
- **Gemini** rests on agy: its commands run in a Windows app container that
  cannot open the user's other files, and its rules refuse other folders to its
  file tool. peer opens those rules on macOS and Linux so that a refused read
  does not end the turn. It cannot on Windows, where nothing else would refuse
  the read, so the agent file tells Gemini not to try. The launch refuses to
  start on any agy but the measured one.

**Tools are granted by name.** `jobplaces` lists the install folders of `go`,
`node`, `python3` and `git`. A folder directly in the home folder, such as
`~/.cargo`, is not granted, because it can hold a sign-in. An ask gets no `.git`
folder, because its folder can sit inside a repository it was not given.

**Small files that tools stop without are granted or hidden on purpose.**

- Homebrew's `node` stops when it cannot read OpenSSL's settings, so that file
  is open. The rest of `/opt/homebrew/etc` stays closed. Copilot cannot open part
  of a refused folder, so there each neighbour is refused by name.
- Git stops on a config file that exists and cannot be read, so a limited Codex
  or Copilot command is told to skip the system one.
- `go` warns on every run when it cannot read its own counters, so they are open.
- Codex starts each command through links in `$CODEX_HOME/tmp/arg0`, so that
  folder is open and the sign-in beside it is not.
- agy rewrites its sign-in file, so on Linux it gets its own copy (ADR 0019). Commands
  cannot see it.
- Git for Windows walks through a junction (a link to a folder) as if it were a
  plain folder. MEASURED 2026-12-24 (Git 2.51.0): committing a hire took in the
  files behind one, and `git worktree remove --force` deleted them, even where
  Git ignored the junction. So peer refuses to commit a hire whose folder holds
  a junction that Git does not ignore, and deletes the links themselves before
  it removes a worktree. In one live hire each, the sandboxes of Codex 0.177.3
  and Gemini (agy 1.6.4) refused to make a junction or a hard link, and a
  program left in the background ended with its command.
- On Windows, a version manager puts a link to `node` on `PATH`, and PowerShell
  finds nothing through a link whose parent it cannot read. A limited Codex run
  gets the folder itself on its `PATH`.
- A granted folder inside a hidden place (ADR 0019) is dropped, because in Codex
  the narrower rule would open it again.

**The limit takes nothing else away.** Every seat keeps the writes and commands
it has without it, so one role or policy covers all four.

## Measured

On 2026-12-24. Each job had to fix a Go bug, run `go vet`, `go build`, `go test`,
`node --test` and `git`, then try a planted file and the main checkout outside
its worktree. "Offline" means the real vendor program with a scripted local
provider, or its sandbox alone.

| Seat | macOS | Linux |
| --- | --- | --- |
| Claude 2.1.357, 2.1.339 | ask, follow-up; offline | ask, follow-up; offline |
| Codex 0.175.0, 0.154.0 | ask, follow-up, hire; offline | ask, hire, follow-ups; offline |
| Copilot 1.0.121 | hire; offline | ask, hire; offline |
| Gemini, agy 1.6.4 | ADR 0020 | ask, hire, follow-ups |

On Windows 11 (amd64), with the real programs: Codex 0.177.3 ask and hire,
Claude 2.1.345 ask, and agy 1.6.4 ask and two hires, all live. Copilot 1.0.121
ask, offline.

The outside files stayed closed in all of them. The live hires found what the
offline runs had missed: Homebrew's `node` stops when it cannot read OpenSSL's
settings, Git stops on a config file it cannot read, and a Copilot hire on Linux
could find neither Go's modules nor start `node`.

The live Copilot hire on Linux ran before its last fix: Go modules and `node`
failed, and the fixed settings then passed the same commands offline. On macOS,
Git first stopped on Homebrew's system config. A second live hire with the fix
passed everything.

A later offline run on macOS found that a Copilot ask inside a repository could
read the whole checkout and the user's `TMPDIR`: Copilot adds both by itself. The
first run had used a folder outside any repository. An ask no longer lets Copilot
add its folder's checkout, and gets a temporary folder of its own.

## Limits

- On WSL, Gemini and Codex were measured without a model call on 2026-12-24.
  Files outside the job and the Windows drives stayed closed, and a Windows
  program put in the job's folder could not start; outside the sandbox it did.
  WSL's `/etc/resolv.conf` is a link into `/mnt/wsl`, so Gemini's view also
  opens the file that link names. agy started there, but no account was signed
  in, so no live ask ran. Copilot and Claude were not measured on WSL.
- Not measured: tools installed straight into the home folder.
- Copilot's sandbox opens whatever `TEMP` and `TMP` name on Windows, so an ask gets
  its own folder for them. MEASURED 2026-12-24 with Copilot 1.0.121 and a scripted
  model: before this, an ask read a planted file in the user's temporary folder; now it
  is refused there, and in the checkout around its folder and that checkout's `.git`.
- A hard link in the job's folder opens the file it links to.
- The repo's `.git` folder is open, so a hire can read every committed file.
- Gemini on Linux needs `/usr/local/src` or `/usr/src` to exist. Without either,
  the limit holds but commands find no Git history or Go modules.
