# Native Windows: not supported in v1.0.1

On Windows, use **WSL2**, which builds and behaves like Linux. The release also has
native Windows packages. They run, but with fewer checks than on macOS and Linux. This
page lists what works if you try them. Everything here was measured on one PC (Windows
11 Pro 26H2, without administrator rights or Developer Mode), between 2026-10-12 and
2026-12-25.

The main difference: on macOS and Linux, peer tests a new version of a seat's program
before it runs a job. Here it does that only for `claude`. For the other seats, the
limits below hold only for the versions listed under
[the fence](#the-fence-on-native-windows). On another version, `codex` is refused, and
`gemini` and `copilot` run with a warning that no limit is enforced.

## What works

| Area | State |
|---|---|
| `peer ask` | works with all four seats, with attachments and follow-ups |
| `peer hire` | works with `codex` and `gemini`. `copilot` is [refused](#why-peer-hire-copilot-is-refused) |
| Stopping work | a kill ends the seat's whole process tree, and killing `peer` ends its seats |
| Files | renames survive open readers and Defender scans; hire worktrees can hold paths past 260 characters; `.gitattributes` forces LF |
| `peer-setup` | sets up and removes the Claude Code bridge |
| Session hook | the Claude Code plugin's hook runs without bash |

## The fence on native Windows

`peer help seats --why` shows what holds on your machine.

| Seat | fs (writes) | net | services | ledger | secrets |
|---|---|---|---|---|---|
| claude | enforced | enforced | enforced | enforced | enforced |
| codex | enforced | enforced | enforced | brokered | enforced |
| gemini (agy) | enforced | enforced | enforced | brokered | enforced |
| copilot (asks only) | enforced | enforced | enforced | enforced | enforced |

`brokered` means the seat can only propose ledger changes, and peer applies them. For
`codex` and `gemini`, `secrets` is enforced only while your account has no variables
left to [move out of reach](#saved-environment-variables). `claude` and `copilot` asks
run no commands here.

What holds each limit:

- **claude** (measured with 2.1.345): Claude Code has no sandbox on native Windows. The
  limits come from the tools peer leaves it: none can run a command, write a file or
  reach the network, except web search when a role has `web: on`. peer tests that with
  the installed `claude`, offline, before a job, and saves a pass for up to 7 days.
- **codex** (measured with 0.177.3): Codex's `mxc` Windows sandbox, which peer selects
  whatever your `config.toml` says. It needs no administrator setup. Writes outside the
  worktree, TCP, DNS, HTTPS, loopback, named pipes and AF_UNIX sockets were refused. On
  another version, `peer ask` and `peer hire` run only without a role, and only with
  `--unfenced --confirm-unfenced`.
- **gemini** (measured with `agy` 1.6.4): agy's own sandbox. A hire's commands and write
  tool changed files only in the worktree, and the same connections were refused.
- **copilot** (measured with 1.0.121): an ask gets three read tools and nothing else, and
  runs in Copilot's Windows sandbox, which refused files outside the ask's folder.

peer finds the `gemini` and `copilot` sign-ins by name in Windows Credential Manager,
and never reads them.

## Saved environment variables

peer never passes your variables to a seat. But Windows keeps the ones saved for
your account, such as with `setx`, in the registry, and lets every sandboxed
program read them there. A command that `codex` or `gemini` runs is one. To move
them out of reach, run this once in a terminal:

```powershell
peer-setup windows
```

It lists the variables it moves, never their values, and asks first. It needs no
administrator rights. If you have none to move, you don't need it.

- **Your normal programs still get them.** `peer-setup` hands them to Windows at
  each sign-in. A program that starts at sign-in before that, or runs while you
  are signed out, does not. Before Windows 11 24H2, a window may flash for a
  moment at sign-in.
- Windows' Environment Variables window no longer lists the moved ones. A program
  that looks for them in the registry does not find them either.
- To change one, save it again with `setx` and run `peer-setup windows` again.
- `Path`, `TEMP`, `TMP`, `PSModulePath` and the OneDrive folders stay, and so do
  the variables they use, such as `GOPATH` in `%GOPATH%\bin`. Keep secrets out of
  those.
- peer checks before each turn. While a variable is left to move, a role or policy
  with `secrets: none` refuses a seat that runs commands, and names this command.
- **Variables saved for the whole PC, or for its services, stay readable.** Every
  account on the PC can read them. Keep secrets out of those too.
- `peer-setup windows --undo` puts them back. Uninstalling the last app you set up
  does it too. Do this before you delete `peer-setup`, or your programs lose the
  variables at the next sign-in. If you move `peer-setup`, run
  `peer-setup windows` again.

A variable you set only in an open terminal is not saved, and both sandboxes
refused to open other programs to look (measured 2026-12-24).

## Files a seat can read

peer hides credential files from every seat here, and `read: worktree` keeps a
seat to its own folder. See [Roles and policy](../reference/roles.md#limit-reads).
Both were checked on 2026-12-24 with planted files on the versions above.

## Why `peer hire copilot` is refused

A hire can run commands, so its limits rest on Copilot's own Windows sandbox. With
the network off, that sandbox (copilot 1.0.121) refused every other connection, but a
command could still look up DNS names. A lookup carries whatever the command puts in
the name, so it is enough to send code out. No Copilot setting we tried closed it.
Codex's sandbox refused the same lookups, so use `peer hire codex`.

## Known gaps

- Nobody has checked whether detached work survives closing its terminal window, only
  that it survives its parent process exiting.
- Stopping a detached worker is always a kill. It gets no chance to finish cleanly.
- `peer hire kill` can't end the whole process tree of work that runs inside the MCP
  server or a foreground `peer ask`.
- `install.ps1` installs amd64 only. For arm64, which is built but untested, extract
  `peer_vX.Y.Z_windows_arm64.zip` by hand into a directory on `PATH`.
- The programs carry no Microsoft signature, so SmartScreen may stop them the first time
  ([what to do](../install.md#from-release-packages)).

## Requirements

- For source builds: Go 1.26 or newer, git for Windows. The release zips do
  not require Go.
- Seat CLIs: `claude` (native installer), `agy` (`irm https://antigravity.google/cli/install.ps1 | iex`),
  `codex` (npm). `peer` runs the npm shim through node directly.
- Symlinks are not required: without Developer Mode the gemini driver falls
  back to hardlinks or private copies.
- A junction (a link to another folder) in a hire's worktree stays a link:
  removing the worktree keeps the folder it leads to. `peer` won't commit a hire
  while its worktree holds a junction that Git does not ignore. Delete the link
  with `rmdir`, which keeps the other folder. Then `peer nudge <id> "Reply with
  done."` commits the work.
