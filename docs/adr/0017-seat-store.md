# 0017. Stored seat CLIs are addressed by their content

## Context

[ADR 0006](0006-claims-are-gated-on-measured-vendor-versions.md) ties a fence
claim to one vendor version, but the vendor's updater decides which version is
installed. `PEER_AGY_BIN` bound one seat to one path, and a path does not say
what is in the file.

## Decision

`peer seat add` copies an installed CLI into a per-user store and selects it.

- An entry's directory name is a hash of every file in it, and
  `seat-paths.json` records the path through that directory. The path alone
  therefore says what must run, the file format does not change, and an older
  peer that knows nothing about the store still runs the copy.
- peer checks the content at every spawn and refuses on a difference. A
  selected copy that is missing is also a refusal. Falling back to `PATH` would
  run a different program from the one the user chose.
- Each run still gets the private frozen copy it had before, taken from the
  store and compared with the entry. The fence measurements were made on that
  arrangement. On Linux, npm's Copilot cannot move, because it loads files
  relative to itself, so it runs from the store and every file is hashed first.
- On macOS, peer pins, stores and starts the program behind npm's Copilot script,
  without Node.js. A private copy of Homebrew's Node.js cannot start, because it
  keeps its libraries in files beside it. Homebrew's `agy` is a script too, and
  peer treats it the same way.
- Claude Code ships on macOS as a signed app, and macOS kills its program when
  copied alone. The store keeps the whole app and checks every file.
- A script seat stores its interpreter too. Pinning the package while taking
  `node` from `PATH` would leave half of the program unpinned.
- A package with a symbolic link is refused, because the link could leave the
  copy. npm's `.bin` directories hold only links that nothing in the package
  loads, so they are left out. OpenAI's installer adds one link, `codex` to
  `bin/codex`, at the top of the package; peer runs `bin/codex` and leaves that
  link out as well.
- peer copies an install and never downloads one. Fetching vendor software
  would make peer answer for where it came from.

## Consequences

Freezing prevents a self-update on macOS only. On Linux and Windows the check
detects a change at the next run. A program running as the same user can
rewrite an entry, its record and the selection together; the store does not
defend against that.

An untested version needs an explicit flag, because storing it makes the drift
permanent rather than incidental. `gc` keeps the selected copy, the one before
it, and anything used in the last day, since a Copilot run may still be
executing from a copy that was just replaced.
