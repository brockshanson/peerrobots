# Local state backup and read-only restore

For an operator who needs to preserve one local Peer workspace's state across an upgrade, a disk replacement, or a mistake, and recover exact retained output afterward without re-running old work. The offline rehearsal (`tests/state_backup_rehearsal.py`) uses synthetic fixtures only; no operator state is read or copied to produce this reference. This is a manual procedure, not a backup service: there is no `peer backup`/`peer restore` command.

## Where local state actually lives

Everything below resolves under one root: `$PEERROBOTS_DIR` when set, else `<git-toplevel>/.peerrobots`, else an XDG-config fallback (`internal/peer/stateroot/root.go:21-57`). `peer __state-root` prints the resolved path for the current directory/environment.

An operator who points `PEERROBOTS_DIR` outside the repo, as the README's "Read-only target repos" note advises for a read-only checkout, moves every class below with it: back up that directory, not the repo's `.peerrobots/`.

| Class | Location under the resolved root | Source |
|---|---|---|
| Registry (engagement rows) | `registry/<engagement-id>.json`, `.lock`, `.reap.lock` | `internal/peer/registry/registry.go:217,225` |
| This user's mark on each job | `registry/<engagement-id>.own`. The key is outside the root, in peer's folder in your home (`job-key`). Restored on another computer, jobs can be read, and `peer trust jobs` lets peer act on them | `internal/peer/registry/own.go` |
| Admission/budget accounting | `registry/.ask-admissions.state`, `registry/.ask-admissions.lock` — **dotfiles nested under `registry/`, not globbed by `*.json`** | `internal/peer/askbudget/store.go:19-20`; `internal/peer/engage/ask.go:250,297` (passes `opts.RegistryRoot` to `askbudget.Service.Admit`/`AdmitAskPlan`) |
| Content-addressed blobs | `blobs/sha256/<sha256>.raw` | `internal/peer/blob/blob.go:41,46` |
| Envelopes (per-turn metadata) | `envelopes/<engagement-id>/<turn>.json` | `internal/peer/envelope/envelope.go:325,329`; `internal/peer/registry/registry.go:349` |
| Events | `events/events.jsonl` | `internal/peer/event/event.go:106,385-391` |
| Gemini conversations, so `peer nudge` can continue one | `gemini-sessions/<engagement-id>/<conversation-id>.db` | `internal/peer/driver/gemini/session.go` |
| Scratch, and during a turn a copy of the Git history without credential files (`<engagement-id>/history.git`) | `scratch/`; for Gemini in a macOS temporary folder, `~/.peerrobots/temporary/` | `cmd/peer/main.go:1728` |
| Harness workflow boundaries | `harness-workflow-boundaries/` | `cmd/peer/main.go:1732` |
| Worktrees | `worktrees/` | `cmd/peer/main.go:1736` |
| `peer ask --at` temporary worktrees (removed when the turn ends; `PEER_ASK_AT_WORKTREE_ROOT` moves them while `PEERROBOTS_DIR` is unset) | `ask-at/` | `cmd/peer/main.go` (`askAtWorktreeRootFromEnv`) |
| Archive (preserved worktree bundles/tarballs) | `archive/<engagement-id>-<timestamp>.bundle`, `.tar.gz` | `cmd/peer/main.go:1739-1740`; `internal/peer/worktree/worktree.go:46,90,95,304-354` |

**A copy that only globs `registry/*.json` misses the admission dotfiles entirely** — they sit inside `registry/` alongside the engagement rows, but a glob scoped to `*.json` skips them silently. Any backup procedure must copy the resolved root (and each of its subdirectories) as a whole, not a hand-picked file pattern.

The rehearsal creates a two-seat ask plan (`codex,gemini`) specifically to prove this class is live: it requires `registry/.ask-admissions.state` before the copy, then preserves the same narrow admission object through `peer status` (parent and both children) and `peer result` (each child) after same-path restore. A singleton ask cannot provide that control because it has no ask-plan admission.

**Git/worktree backing objects are distinct from copied state, but already covered.** An engagement's own `.git` objects are not something this procedure separately enumerates: `internal/peer/worktree/worktree.go`'s bundle+tarball mechanism is the existing primitive for preserving a Git-linked worktree's committed and uncommitted content, and its own output lands under `archive/` inside `$PEERROBOTS_DIR` — already part of the state root this procedure backs up. This tree has no other external root reachable from the rehearsal's singleton or multi-seat asks: no cross-machine archive, no multi-host evidence root.

## The procedure

1. **Establish quiescence first.** Stop every process that might write to the root, then confirm with `peer status --json`: no row should carry a live `lease` object or nonzero `pid`. (`lease_state` alone is not sufficient — it is an informational classification populated even for terminal rows; check `lease`/`pid` directly.) If you cannot confirm this, stop — do not certify a backup taken under uncertain quiescence.
2. **Copy the complete resolved root**, preserving metadata (e.g. `cp -a`, or any tool that preserves mtimes/permissions). Record a manifest: source/binary identity (`peer` binary path, sha256, `go version`, the repo commit it was built from), the canonical root binding, every logical engagement ID present, and a sha256 + byte count per file. Do not include secrets in the manifest; keep raw fixture data access-restricted.
3. **Before restoring over any live store, diff engagement IDs.** If the live store now holds an engagement ID the backup does not have, STOP. Do not overwrite. A pre-upgrade snapshot restored over post-upgrade admissions silently discards real work; the safe response is to preserve the newer state and investigate, never to force the rollback.
4. **Restore at the identical original path.** Recreate `$PEERROBOTS_DIR` (or the implicit git-toplevel `.peerrobots`) at the exact same absolute path the backup was taken from, and copy the backup's contents into it. This is the only restoration shape this procedure can certify — see the limitation below.
5. **Read back through the supported CLI/MCP surfaces only** — `peer status <id> --json`, `peer result <id> --json`, and the same two calls over raw `peer mcp-serve` JSON-RPC (`peer_status`/`peer_result`). None of these starts a provider/worker process; confirm this for yourself if in doubt (no new engagement, no new lease). Compare the retrieved engagement ID, turn, response digest, state, and, for a multi-seat ask, the narrow admission object (`plan_id`, role, member index, charged units, grant version) against your manifest.
6. **Verify byte-identity, not just a plausible-looking read.** Hash the restored store before and after your read-only checks — it must be unchanged (reads must never mutate the store). The backup itself must also be unchanged after the restore.

## What "ack" does, and does not, authorize

An operator acknowledgement (`peer status`/`peer result` having been read) is not a deletion permit. Nothing in this procedure runs an automatic TTL, cleanup daemon, or cloud archive. Retention beyond "the files are still on disk" is the operator's own responsibility; this reference does not establish one.

## Stranded in-flight rows: the v1 clearing promise

v1 promises that a stranded row can be cleared. It does **not** promise that
every crash point converges automatically, that an uncertain provider call is
replayed, or that an error state describes a provider outcome.

Run `peer reap` first. Its stranded-invocation collector terminalizes only a
standalone `invoking` row whose same-host lease has expired and whose worker
and recorded provider process both probe dead. It reports its `error`
terminalization with a reason that names the stranded invocation. Parent hires and ask plans retain their
own family collectors so a leaf sweep cannot select a winner or discard a
family result.

When the collector cannot prove death — an absent, foreign, unreadable, or
otherwise unjudgeable lease — the operator can still make the terminal call:

```sh
peer ask kill <id> --confirm-stranded
peer status <id> --json
```

That flag is the confirmation boundary. It never signals a PID, never calls a
provider, and marks the in-flight ask `error`, not `retired`: it clears an
uncertain row rather than claiming a cancellation it could not verify. A
tracked hire uses its corresponding explicit operator lever, `peer hire kill
<id>`. Existing envelopes, blobs, assigned result artifacts, and worktrees
are retained; no recovery path overwrites or deletes a durable result. When a
complete temporary receipt or assigned result artifact survived before the
crash, recovery publishes it as an error-classified receipt so `peer result`
can read its bytes without asserting the provider completed successfully.

### Validation

The offline failpoint sweep covers each registry, envelope, and event crash
point under strict mode. Every nonterminal case must reach `error` through the
proved-dead reaper or the confirmed escape hatch, with no second provider
entry.

### Sanity-check

An `error` after either route means only that the row is no longer live. Read
`peer result <id>` before acting on any retained output; clearing the control
row is intentionally not an inference that the provider succeeded or failed.

## What missing or corrupt evidence looks like

- **A missing registry row** for one engagement ID fails that specific `peer result`/`peer status` call closed (nonzero exit); it does not affect other engagements in the same store — the failure is scoped to the record that is actually missing.
- **A truncated or corrupted response blob** is caught by content-addressing: the blob's filename is its own sha256, and `peer result` re-hashes the bytes against the envelope's recorded digest before returning anything. A mismatch is refused outright (nonzero exit, or `digest_verified: false` on the JSON path) — never silently handed back as if it were correct.
- **Metadata can remain readable while the blob itself is missing or wrong.** The CLI/MCP output says so explicitly (`digest_verified: false`, a "DIGEST MISMATCH" message naming the blob path and the expected digest) rather than papering over it.

## Limitation: restoring to a different path does not work for response content

**Relocation.** An envelope still records `response.blob_path` as the absolute path that existed when the ask ran (`internal/peer/envelope/envelope.go:156`), but `peer result` resolves the response by its content hash under the active state root and verifies the digest; it reads the recorded path only when that path lies inside the active root. Rehearsed 2026-10-18: with the original root deleted, a complete backup restored to a different absolute path returns the original response through `peer result`. Relocation is still not a promised recovery shape in general: worktree paths, scratch paths and other recorded absolute paths are not remapped, so restore at the original path when you can.

## Validation

`tests/state_backup_rehearsal.py` is stdlib-only Python (`python3 -I`) that builds a real `peer` binary and places filesystem-only fake `codex` and `gemini` shims ahead of any real seat (no real codex/agy/claude and no network). It produces one completed singleton, one terminal-error singleton, and one completed two-seat ask plan; confirms quiescence; requires `.ask-admissions.state` and the exact status/result admission objects before hashing and copying the complete root; adds a third post-snapshot engagement to prove rollback refusal; proves a relocated restore still retrieves response content; then restores at the identical original path. It reads singleton and ask-plan records via CLI and raw JSON-RPC, requires every restored admission object to equal its pre-backup counterpart, proves zero seat starts during all restore reads, and proves both stores byte-identical before/after. Missing-file, truncated-blob, and corrupt-blob controls remain failure-closed. The earlier singleton-only dotfile gap is now a required pass, not a limitation.

## Sanity-check

A copied directory can look healthy while lacking the admission dotfiles — the inventory-by-class table and the byte-identity checks above are what actually demonstrate the backup is complete and the restore is real, not a directory listing that merely looks plausible.
