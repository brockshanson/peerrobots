# 0019. Credential files are hidden by each seat's own settings

## Context

A seat could open any file its account can open, and what it opens goes to its
provider. The files that matter most are few and in known places: SSH and
cloud keys, tokens, keychains, browser profiles and the seats' own sign-ins.

peer cannot put one fence around every seat. On macOS a program already inside
Seatbelt cannot start a second one, so an outer fence stops Codex, Copilot and
Gemini from starting the sandbox that holds their other limits.

## Decision

**peer tells each seat's own sandbox to refuse a built-in list of places**, on
every ask, hire and nudge. `hidden:` in `policy.yaml` adds places or opens one. It also takes patterns
([ADR 0034](0034-roles-choose-models-and-policy-takes-patterns.md)).

| Seat | Setting | Measured |
|---|---|---|
| Codex | `deny` in a permission profile | macOS, Linux and Windows |
| Claude | `Read(...)` deny rules | macOS, Linux and Windows |
| Copilot | `deniedPaths` in its sandbox policy | macOS, Linux and Windows asks |
| Gemini | `read_file(...)` deny rules | macOS, Linux and Windows |

Each measurement read planted files and had a control where the same read
worked. Where nothing was measured, peer says that nothing tested keeps the
files closed. Some of those launches still pass the setting. `tools/redteam/hidden-cases.tsv` has one case per kind of place.

Two seats already refused most outside files. Claude's file tools stay in the
job's folder, and agy 1.6.3's shell cannot open files elsewhere in the home
folder, so for those two the list was measured on a folder inside the job. It
still matters there when a job runs in a folder that holds a listed place.

- **Codex uses a permission profile instead of `--sandbox`.** The profile is
  the only setting that refuses reads, and Codex ignores it when `--sandbox` is
  also given. On 2026-12-24 both were run side by side on Codex 0.175.0 (macOS)
  and 0.154.0 (Linux): writes outside the worktree, in `/tmp`, `.git`, `.codex`
  and `.agents`, loopback TCP and unix sockets gave the same answer, and the
  same probes succeeded without a fence. The workspace profile lets commands
  write to `$TMPDIR`; peer already moves that into the worktree. On
  Windows the same probes gave the same answers on 0.177.3, so `--sandbox` is
  gone there too.
- **Claude reads a Windows rule only in the form `//c/work/...`.** A rule that
  names `C:\` is accepted and does nothing.
- **Copilot asks now run in Copilot's sandbox.** Before this only hires did. On
  Linux the Landlock wall refuses the mounts that sandbox needs, so an ask runs
  inside peer's own bubblewrap instead, as a hire does.
- **npm and pip can keep a sign-in beside the program.** `etc/npmrc` in Node's
  install folder can hold a registry token, and `pip.conf` in Python's can hold
  an index URL with a password. `read: worktree` opens those folders, so peer
  hides the file for each match on PATH. npm 11 and pip 26 ran without them on
  macOS. agy's sandbox on Linux shows commands all of `/usr` and `/etc`, whatever
  its file rules say, so there peer empties a listed file before agy starts. Go's
  `go.env` and Git's system config hold no sign-in and stay readable.
- **Cargo's, PyPI's and pip's files in the home folder are listed too.** With
  them closed, `cargo build` and a pip install or download still worked on macOS
  and Linux. pip then uses the public index. pip's machine-wide files, such as
  `/etc/pip.conf`, are listed for the same reason: a company can keep an index
  URL with a password there. npm's shared file is the one beside `node`, and
  Cargo has no machine-wide one. Conda's `.condarc` is not listed,
  because nobody has tested conda without it.
- **A place is hidden whole.** No seat can reopen part of a folder it refuses,
  so a policy that opens a file inside a hidden folder is an error. Seat
  sign-ins are listed as files, because other tools keep worktrees beside them.
- **On Linux only places that exist are listed**, by their real path. One
  missing path makes Copilot's searches fail.
- **Copies of a sign-in are listed too.** peer gives each Copilot session a copy of
  `config.json`. When the sign-in is in that file and not in a keychain, the folder
  of sessions is hidden, and peer takes the token out of the copy after each turn. If
  peer itself is stopped during a turn, the next Copilot job or a cancel does it. On
  Linux, agy replaces the link to its sign-in with a file when it renews one, so its
  temporary homes sit in one private folder, `peer-<uid>` in the temp folder, which
  exists before a job starts. A Copilot or Gemini job has its own home inside the
  closed folder, so for it peer lists the other sign-ins there one by one. On
  2026-12-25 (UTC), before this, a real Codex hire read all the planted copies on
  macOS and Linux, and so did a Copilot ask with its own path checks off. After it,
  neither read any. Codex keeps links and no copy, and Claude uses the real file.
- **On Linux a sign-in that is replaced is hidden with its whole folder.** The
  sandboxes of Codex and Copilot cover a file with a mount, and Linux takes the mount
  off when another program renames a new file over that one. A command that is still
  running can then read the new file. MEASURED 2026-12-25 (UTC) with made-up sign-ins:
  Claude 2.1.339, Copilot 1.0.121 and agy 1.6.4 save theirs that way, and a running
  command of a real Codex 0.154.0 hire read all three. So for these two seats peer covers
  `~/.claude`, `~/.copilot` and `~/.gemini/antigravity-cli` whole, and the folders
  `CLAUDE_CONFIG_DIR` and `COPILOT_HOME` name. After that the same hire read none. The
  sign-in inside is then left off the list (`Outermost`), because bwrap cannot mount over
  a file in a folder that it covered. Both seats refuse a job in one of these folders. Codex 0.154.0 writes into its own file, so
  `~/.codex` stays open around it. Seatbelt, and the rules of Claude and agy, go by path.
- **On Linux a Gemini job with a read limit gets a copy of the sign-in**, in its
  temporary home, which its commands cannot see. Before, its sandbox held the user's own
  file. A running command could read that one after another program replaced it, and
  peer's own check stopped the job when the user was signed in. If peer is killed, the
  copy stays in the private folder until the next Gemini job or a cancel deletes it.
- **peer does not save a sign-in that agy renews during a Linux job.** agy replaces the
  file in its temporary home, which is deleted with the job. Google's
  documentation says that a renewal returns a new access token and names no new refresh
  token, so the user's own sign-in should keep working. To save the renewed one, peer would have to trust a file from a job. agy refused to write there, from its
  file tool and from commands (2026-12-25 UTC).
- **The list is read again for each turn**, so a nudge follows today's policy.
- A job whose folder is inside a hidden place is refused, because the seat
  could not read its own work. Adding places with `also` is a stated limit, so
  a seat that was not measured refuses it, and so does a seat on an untested
  version. The built-in list is not, so those launches still run.
- **A name such as `keys (old)` is hidden too.** agy 1.6.4 reads a rule as a plain
  path, so it gets the name as it is. Claude reads some characters as wildcards, and
  escaping them left one of ten test folders open, so for Claude each becomes `?`,
  which matches any one character. A neighbour such as `keys [old]` is then hidden as
  well. With the real programs on 2026-12-25 (UTC), all ten folders stayed closed to
  Claude 2.1.357 and agy on macOS. On Linux agy's own sandbox let commands read the
  one with `*` in its name, so Gemini refuses to start over such a name there. The
  other nine stayed closed. Codex and Copilot take plain paths. Claude and Gemini
  still refuse to start over a name with a line break, a Windows network path, or on
  Windows any of these characters, which nobody has tested there.
- If Gemini's settings file loses one of these rules before launch, agy does not
  start.
- **The judge that picks between `--voices` copies needs no list.** peer starts
  it in an empty folder with no tools. Claude also attaches files that a prompt
  names with `@`, and a copy's answer is part of the judge's prompt, so that was
  tested on 2026-12-24 with 2.1.357 on macOS and 2.1.339 on Linux. Plain
  `claude --print` sent every planted file. The judge's `--restricted` flag kept
  it to its own folder, and links there leading out were not followed.

- On WSL2 with WSLg, the whole disk is mounted a second time at `/mnt/wslg/distro`, so peer
  hides that folder. Another mount that shows a hidden file under a second path is not
  covered.

## Consequences

- The secrets limit keeps its meaning, which is environment variables. Its
  description says whether the files are hidden.
- A job that needs a listed file, such as a private npm registry token, fails
  until the operator opens that place. peer then says so at every launch.
- A Copilot job can read a copy that another Copilot job makes after it starts, and a
  Gemini job on Linux one that another Gemini job makes. Both hold the same sign-in.
- On Linux a running Codex or Copilot command can read a hidden file that some program
  replaces meanwhile, if that file is hidden alone: `~/.netrc`, `~/.npmrc` or a `.env` in
  the project that an editor saves, or `~/.codex/auth.json` after a sign-out and a new
  sign-in. The next command cannot.
- This does not stop a seat from reading a credential kept anywhere else, a
  hard link to one outside the listed places, or on Linux a place created after
  the launch. Stores with no file, such as a keychain service that answers over
  a socket, are not covered by this list.
