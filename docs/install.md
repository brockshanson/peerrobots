# Installing peer

Start with the short version in the [README](../README.md#quick-start). This page has every install path, manual verification, and install recovery.

## Requirements

**Platforms:** macOS and Linux. On Windows, use **WSL2**, which builds and behaves
like Linux. Native Windows isn't supported in v1.0.1. If you try it anyway,
[this page](windows/support.md) lists what works and what is enforced there.

A release package needs nothing else. For a source build you need **Go 1.26**:
`go.mod` also selects toolchain **go1.26.12**. Debian and Ubuntu stock Go can be 1.19--1.22, which is too old;
install the matching official archive from <https://go.dev/dl/> instead. Its
standard Linux install path is `/usr/local/go`; put `/usr/local/go/bin` before
any distro Go on `PATH`. The first build downloads every Go module dependency,
so it needs network access and a working CA certificate bundle (on a minimal
container, install `ca-certificates` first). A tagged checkout needs **git**.

## From release packages

Release packages contain `peer` and `peer-setup` for macOS arm64/amd64, Linux
amd64/arm64, and Windows amd64/arm64 (WSL2 uses the Linux package), plus the
Claude Desktop extension `peer.mcpb`. The Windows arm64 package is built but
untested, and you [extract it by hand](windows/support.md).

On macOS and Linux, a release's `install.sh` downloads that release's package and
checksums itself: `bash ./install.sh`. To install from files you already have, save
the package for your platform, `SHA256SUMS`, and `install.sh` (macOS and Linux) or
`install.ps1` (native Windows) from the same release in one directory. Open a shell
there and replace `vX.Y.Z` with the version in the package filename.

```sh
bash ./install.sh vX.Y.Z "$PWD"
export PATH="$HOME/.local/bin:$PATH"
peer version --json
peer-setup version --json
```

Native Windows PowerShell:

```powershell
& .\install.ps1 -Version vX.Y.Z -Base $PWD.Path
# Optional: -Destination C:\Users\you\AppData\Local\PeerRobots\bin
```

Both installers accept the release's HTTPS base URL in place of a directory. They
verify the archive against `SHA256SUMS` before extracting it, and need no
administrator rights. The default target is `$HOME/.local/bin`; Windows uses
`%LOCALAPPDATA%\PeerRobots\bin`. Each prints the **absolute path** of the installed
`peer`; keep it, because GUI apps such as Claude Desktop need it. Add the directory to your shell `PATH`, then run
`peer version --json`.

To verify by hand instead, compare the archive's hash with its `SHA256SUMS`
line, then extract the two binaries into a directory you control:

```sh
# Linux: sha256sum <exact-archive-name>
# macOS: shasum -a 256 <exact-archive-name>
```

```powershell
Get-FileHash -Algorithm SHA256 C:\release-files\peer_vX.Y.Z_windows_amd64.zip
```

A checksum detects a corrupted download but does not prove who published it. The
signature on `SHA256SUMS` does. `install.sh` checks it when it downloads a release
and `ssh-keygen` is installed, and says so when it can't. `install.ps1` doesn't, so
on Windows [check it by hand](verify-a-download.md#1-check-the-signature).

The programs themselves carry no Apple or Microsoft signature. macOS may block a
quarantined binary: after checking its source and checksum, use System Settings
→ Privacy & Security → Open Anyway for that binary. Windows SmartScreen may need
More info → Run anyway. Managed devices may forbid both. Do not disable
Gatekeeper, SmartScreen, or antivirus globally, and do not strip quarantine
recursively.

## Build from source

For a source install, clone the public repository and install `v1.0.1`
(or the latest release tag). The installer targets `$HOME/.local/bin` by
default; put it on `PATH` first so the installer's own resolution check
passes. If you set `BINDIR`, use that directory instead.

```sh
git clone https://github.com/brockshanson/peerrobots.git peer
cd peer
git checkout v1.0.1
export PATH="$HOME/.local/bin:$PATH"
make install                  # -> ~/.local/bin/peer   (BINDIR=… to override)
peer version
```

Persist the `PATH` line in your shell profile (`~/.zshrc`, `~/.bashrc`).

Expected receipt shape (the release commit, platform, and Go version vary):

```
peer install: installed /home/you/.local/bin/peer and /home/you/.local/bin/peer-setup (v1.0.1, <release commit>)
peer v1.0.1 (<release commit>, clean) <os>/<arch> go<version>
```

`make install` checks the Go version, **refuses dirty or untagged trees**,
builds to a staging path, checks the staged binary's own
`peer version --json`, atomically replaces `$BINDIR/peer` (keeping the previous
binary as `peer.prev`), and verifies that `command -v peer` resolves to what it
installed, naming the PATH fix if it does not.

## Try a pre-release source export

A source export is a `.tar.gz` of the tracked tree with no `.git` directory —
what you get from a maintainer-shared archive rather than a clone. Download
it and its `SHA256SUMS` line from wherever it was shared, verify the archive
before trusting it, then extract it. GNU `tar` only decompresses a `.gz`
stream on stdin when told to; the `z` flag below is required, not optional.

```sh
sha256sum -c <<< "$(grep peer-source.tar.gz SHA256SUMS)"   # Linux
shasum -a 256 -c <<< "$(grep peer-source.tar.gz SHA256SUMS)"  # macOS
mkdir peer-src && tar -xzf peer-source.tar.gz -C peer-src
cd peer-src
```

An existing source checkout works too; open a shell in the directory
containing `go.mod` either way. With Go 1.26 or newer on `PATH` (see
[Requirements](#requirements) for how to get it if it isn't), install both
development binaries to a separate directory under your home. This first
build downloads every Go module dependency (and the pinned toolchain, if your
installed Go is older than it), so it needs network access.

```sh
command -v peer   # check for an existing peer on PATH before shadowing it
GOBIN="$HOME/.local/peer-dev/bin" go install -trimpath -buildvcs=false ./cmd/peer ./cmd/peer-setup
export PATH="$HOME/.local/peer-dev/bin:$PATH"   # persist this line in your shell profile too
peer version --json
peer-setup version --json
```

Both version receipts show `"stamped":false`, `"dirty":true`, and an empty
commit. That is not a report of local edits — it is `go build`'s own
`-buildvcs` detection correctly finding no `.git` directory to read a commit
from, which this install disables anyway (`-buildvcs=false`) since a source
export has no VCS metadata to stamp. A `make install` build from a real,
clean, tagged checkout reports `"dirty":false` and a real commit instead; see
[Build from source](#build-from-source) above.

## Check readiness

After installing, run `peer doctor` before your first ask:

```sh
peer doctor                  # installs, sign-ins and limits; no model call
peer doctor --json           # schemas/doctor.v1.json
```

It prints one line per seat and a fix command for each seat that isn't ready. On
macOS and Linux it also tests each ready seat's limits, and `CHECKED JUST NOW` names
the ones that held. That can take up to two minutes. Exit `0` means at least one seat is
installed and every installed seat is ready; absent seats are fine. Exit `8` means an
installed seat is not ready, or none is installed. doctor finds your sign-in but
doesn't try it with the vendor, so an expired one still reads as ready.

**Recovery**

| Symptom | Do this |
|---|---|
| `refusing: HEAD is not an exact release tag` | `git checkout <tag>` — an untagged build must never become the installed binary |
| `refusing: the working tree has tracked modifications` | commit or stash; a dirty tree cannot produce a build that may write shared state |
| `INSTALLED BUT NOT RESOLVED` | add `$BINDIR` to PATH in your shell profile, open a new shell, re-check `command -v peer` |
| the new binary misbehaves | Restore the previous pair using [Removing it](uninstall.md). |
| remove it entirely | Remove the pair using [Removing it](uninstall.md). |

A dev build (`make build` → `./bin/peer`) works and identifies itself as
dirty or untagged, but it is refused for shared-state writes. See
[build stamps and the release gate](reference/build-and-release.md).

## Seat notes

peer itself needs nothing beyond its binary. Each **seat** is a separate
vendor CLI that you install and sign in to yourself. Install only the seats
you want; a missing seat fails with a named error and `peer doctor` prints
the fix.

| Seat name | What it runs | Install | Sign in |
|---|---|---|---|
| `codex` | OpenAI's Codex CLI | `npm install -g @openai/codex` (needs Node.js) | `codex login` (a ChatGPT account) |
| `claude` | Anthropic's Claude Code CLI | `npm install -g @anthropic-ai/claude-code` (needs Node.js) | `claude auth login` (a Claude account) |
| `gemini` | Google's Antigravity CLI, `agy`, which serves Gemini models | the official installer at <https://antigravity.google/cli> | run `agy` once and complete its browser sign-in |
| `copilot` | GitHub Copilot CLI | `npm install -g @github/copilot` (needs Node.js), or `brew install copilot-cli`. On native Windows, `npm install -g @github/copilot@1.0.121`, the version peer measured | `copilot login` (Copilot Free plan) |

Notes that save a round trip:

- peer uses each CLI's own **OAuth login**. It never reads or asks for an
  API key, and its seat subprocesses run with a short allowlisted environment,
  so a key exported in your shell is not passed through.
- **Installed another way?** peer also finds an agent behind mise, Volta, asdf or pnpm and
  runs the program they start: your default version, never one that a project picks.
  Codex's single-file download, and Copilot on a Node that keeps its library in its own
  folder (conda's does), are refused with the command to run.
- **Updates:** on macOS and Linux, any version of these CLIs can run once it passes
  peer's test of its limits
  ([what happens when it doesn't](guides/standalone.md)). On native Windows, `codex`
  runs only on the version peer measured, and the others warn on another version that
  no limit is enforced.
- `gemini` refuses to work in a temp directory.
- `copilot` hires can run only these programs directly: `git`, `go`, `gofmt`,
  `make`, `npm`, `node`, `python3`, `bash`, `sh`, `rg`, `mkdir`, `rm`, `mv`, `cp`,
  `touch`, `chmod` and `printf`, plus `curl` and `wget` when the role names sites.
  Pushing and `gh` are refused. On native Windows, `copilot` can be asked but [not hired](windows/support.md#why-peer-hire-copilot-is-refused).
- On a headless Linux box with no keyring, `copilot login` keeps its token in
  `~/.copilot/config.json` (mode 0600). peer does not fall back to a `gh` token.
- `peer doctor` ([above](#check-readiness)) shows which seats are ready.

### Linux: set up the sandboxes

On Linux, every seat works inside a sandbox that needs the `bubblewrap` package.
`claude` also needs `socat`, and doesn't start without both. Ubuntu 23.10 and later
also block these sandboxes until you allow them.

On Ubuntu, Debian, or either of them in WSL, install the seats you want. Then run this
as yourself, not with `sudo`:

```sh
peer-setup ubuntu
```

It checks what is missing, shows each command that fixes it, and asks once before
it runs them. `--dry-run` only shows them. Without a terminal it changes nothing.
What it can do:

- install the `bubblewrap` package, and `socat` if you use Claude
- on Ubuntu 23.10 or later, load an AppArmor profile that lets `bubblewrap`, and `agy`
  if you use Gemini, start a sandbox. Nothing else gets that permission
- for Gemini, copy `agy` to `/usr/local/libexec/peerrobots/agy`, where only root
  can change it, and have peer run that copy

**Run it again after each `agy` update.** The copy can't update itself, and this
offers to replace it. If you set `PEER_AGY_BIN` before, unset it: it overrides the
copy that peer runs. `peer-setup apparmor` shows the profile on its own. To undo
all of this, see [Undo the Ubuntu setup](uninstall.md#2-undo-the-ubuntu-setup).

On other Linux systems, install the packages yourself, such as with
`sudo dnf install bubblewrap socat`.

If you ran `peer-setup ubuntu` before you upgraded to Ubuntu 26.04, run it again. The older
permission and the one that Ubuntu now has together stop `bubblewrap` for every seat.

#### Ubuntu 26.04: the second sandbox

Ubuntu 26.04 has its own AppArmor profile for `bubblewrap`. `claude` and `codex` work with
it. `gemini` and `copilot` each start a second sandbox inside `bubblewrap`, and that profile
stops it. If you use either, `peer-setup ubuntu` also offers to:

- copy `bubblewrap` to `/usr/local/libexec/peerrobots/bwrap`, where only root can change it
  and only you can run it
- give that copy, and not Ubuntu's own, permission to have sandboxes inside it

**What that risks:** every program you run can use the copy too, not only peer. Inside it, a
program can reach parts of the Linux kernel that Ubuntu's profile keeps closed. It gets no
administrator rights on your computer, but a malicious program has more of the kernel to
attack. Where Ubuntu has no such profile, as on 24.04, the permission for `bubblewrap` allows
the same, for every user. If you don't want this, answer no. Install the packages with
`sudo apt-get install bubblewrap socat`, and use `claude` and `codex`.

**Run it again after Ubuntu updates `bubblewrap`.** Until you do, `gemini` and `copilot`
refuse to start and say why. One person on a computer can have the copy, and not if other
people are in their main group.

### Native Windows

If you use `codex` or `gemini`, run `peer-setup windows` once.
It moves the environment variables saved for your account to where sandboxed
programs cannot read them, and asks first
([what it changes](windows/support.md#saved-environment-variables)).

### Keep a fixed copy

Vendor CLIs update themselves. To run the same version until you decide otherwise,
store a copy:

```sh
peer seat add codex        # copy the installed CLI and run that copy
peer seat upgrade codex    # copy it again after you update it
peer seat rollback codex   # go back to the copy before
peer seat remove codex     # run the installed CLI again
```

peer downloads nothing: it copies the CLI you installed. To store a version other
than the one peer measured, add `--accept-untested`.

peer checks a stored copy against its recorded contents before each run and
refuses if they differ. On macOS the files are also locked against the CLI's
own updater. On Linux and Windows a change is caught at the next run, not
prevented. Neither stops a program that runs as you and sets out to change the
copy and its record together.

Copies are kept in `~/Library/Application Support/peerrobots/seats` on macOS,
`~/.local/share/peerrobots/seats` on Linux and
`%LOCALAPPDATA%\peerrobots\seats` on Windows. If `XDG_DATA_HOME` is set, they are in
`peerrobots/seats` inside that folder instead. `peer seat gc` deletes the ones
not in use, except the last one you replaced and any used in the last 24 hours.
