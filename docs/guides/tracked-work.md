# Tracked work: hire, Beads and host hooks

*Optional. Beads-backed hire dispatch, local engagement controls, and host hooks.*

[Beads](https://github.com/gastownhall/beads) (`bd`) is an issue tracker that
agents can read and write. You don't need it to hire: a hire is local by
default, and peer keeps its own record in `.peerrobots/`.

To record a hire in Beads as well, name an **actor** with `--actor <name>` or
`PEER_HIRE_ACTOR`. `--parent <bead-id>` files it under an existing bead and needs
an actor too. Once you ask for tracking, peer never falls back to a local hire.
If something is missing, it says what and starts nothing. Tracking needs:

1. `bd` (Beads) on PATH,
2. a reachable Beads server,
3. a **clean, tagged** build of `peer` itself. Any build can run a local hire,
4. your yes for this project: run `peer trust beads` in it once. `bd` can run scripts
   that a project brings along, outside every sandbox, so peer never starts it in a
   project that you haven't named. `peer trust beads --remove` takes the yes back.

About the actor:

- `bd` records it on the bead's creation, claim and release. Comments and closes
  use your own tracker identity. The engagement records it, and `peer receipt`
  prints it.
- A bare name equal to your own tracker identity (`BD_ACTOR`, git `user.name`,
  `USER`) is refused, so the ledger can tell the hire's writes from yours. Use
  something like `you/peer-hire`.
- `PEER_HIRE_NO_BEAD=1` keeps hires local even when `PEER_HIRE_ACTOR` is set.
  While it is set, peer refuses to finish, stop or repeat a tracked hire, because
  each of those writes to Beads.

A hire stays the way it started. Landing, stopping or repeating it later follows
its saved record, not the actor set in your shell by then. The experimental MCP hire
tools always record in Beads.

Check Beads before you start a tracked hire:

```sh
bd context                        # backend, database, reachability
```

## Managed-host start denial

An operator can stop new agent starts without changing a project: put
`.peerrobots.deny` in a working directory (or any ancestor), or configure one
absolute glob per line in `/etc/peerrobots/deny.conf` on Unix or
`%ProgramData%\peerrobots\deny.conf` on Windows. `**` crosses directories.
Attachment paths and their ancestors are checked as well. A present deny list
that is unreadable, malformed, non-regular, or (on Unix) not root-owned and
owner-only refuses every start. `peer doctor` reports its path, validity, rule
count, and whether the current directory is denied.

The `all-hosts` preset sets up the runtime, MCP guidance, and bridges for each
host it detects. It neither installs Beads nor checks any shared server:

```sh
peer-setup plan --preset all-hosts --out "$HOME/.peerrobots/plan.json" &&
  peer-setup apply --plan "$HOME/.peerrobots/plan.json" --receipt "$HOME/.peerrobots/all-hosts-receipt.json" &&
  peer-setup verify --preset all-hosts --receipt "$HOME/.peerrobots/all-hosts-verify.json"
```

```sh
export PEER_HIRE_ACTOR=you/peer-hire       # or --actor on each call
peer hire codex "Port the event writer's rotation logic to the new schema."
peer hire codex "…" --parent <issue-id>     # the flag is --parent, NOT --bead-id
peer hire codex "…" --voices 3 --base-ref main  # one id for all three; Claude reads the changes and suggests one
peer hire codex "…" --voices 3 --judge gemini   # or another agent, or set PEER_HIRE_JUDGE
peer watch <engagement-id>                  # advisory control lines
peer promote <engagement-id> --parent <issue-id>
peer nudge <engagement-id> "narrow to the retry path"
peer hire reap                              # archive + remove harvested worktrees
```

The judge gets the attempts' code changes, and long ones are cut. If peer can't read
any attempt's changes, the judge reads the written reports alone.

Host hooks are optional. MCP registration uses a host bridge ([Claude Code](claude-code.md), [Codex](codex.md)) or
manual instructions:

```sh
peer harness pretooluse      # reads a Claude Code PreToolUse payload on stdin
peer harness subagentstop    # reads a SubagentStop payload on stdin
peer install mcp --dry-run   # prints manual registration guidance; writes nothing
```

If you wire `peer harness` into your own Claude Code hook settings, commit a
`.peer-floor` file next to them naming the minimum peer release those hooks
were written against. Every `peer harness` call compares its own build to that
floor and refuses, naming both versions, if the installed binary is older.
Raise the floor whenever you change what the hooks invoke.

**Recovery**

| Symptom | Do this |
|---|---|
| `no beads database found` | set `BEADS_DIR`, or run from a repo with `.beads/` |
| `hire_actor_required` / `hire_actor_is_operator` | pass `--actor you/peer-hire` or set `PEER_HIRE_ACTOR`; for a local hire, leave out `--parent` too |
| hire refuses with `fence_unenforced` | peer can't limit this agent's writes here, and the refusal says why. Fix that, or pass `--unfenced --confirm-unfenced`. An untested CLI version alone doesn't cause this |
| a tracked hire refuses on the build stamp | `git checkout <tag> && make install`, or leave out the actor for a local hire |
| `peer harness` refuses on the floor | reinstall `peer` at or above the version `.peer-floor` names |
| worktrees piling up | `peer hire reap`; it keeps the ones with uncommitted or unmerged work |
