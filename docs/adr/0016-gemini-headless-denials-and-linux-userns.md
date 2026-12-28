# 0016. Gemini headless denials and Linux user namespaces

## Context

This record was captured on agy 1.5.25. **Re-measured 2026-12-08** against
1.5.26 (a budget-capped subset of the live fence matrix):
the fs:ask tool-write cell still holds (no write happens), but the MECHANISM
shifted — on 1.5.26 the ask agent's declared toolset does not include
`write_file`/`write_to_file` at all (capability omission), where 1.5.25 bound
the tool and relied on agy's headless permission auto-deny (the shape
documented below) to refuse it before any artifact-dir boundary was
exercised. The headless-auto-deny shape this record describes is therefore
1.5.25 evidence specifically; it was not re-observed on 1.5.26 this pass
because the write tool was absent rather than bound-and-denied.

agy 1.5.25 in headless mode auto-denies any tool call it would otherwise
prompt for. Its JSON result names only the tool (`read_file (ReadFile)`);
the target appears only in a stream-json `step_update` ERROR frame
(`permission check failed for read_file "<path>"`). Measured on 1.5.25:
a read of a file in the worktree succeeds, a read
outside it, or of the worktree's `.git` (protected since 1.5.24), is
denied and ends the turn.

Ubuntu 23.10+ sets `kernel.apparmor_restrict_unprivileged_userns=1`. An
unconfined process may create a user namespace but cannot write its
uid_map, so no `bwrap` starts for an ordinary user, nested or not, and
`unshare --user --map-root-user` fails the same way. agy then logs
"Terminal sandbox unavailable" and denies every shell command, failing
closed. Measured in an Ubuntu 24.04.5 VM on 2026-12-06.

## Decision

The gemini driver reads denied targets from stream-json frames and names
them in the refusal, with a hint about what headless agy refuses.

On Linux the driver probes `unshare -Ur` once per process. A failure
degrades every gemini slat to honor: the probe cannot see a per-binary
AppArmor grant, so it stays conservative. Amended 2026-12-10: when the probe fails,
the driver reads `/etc/apparmor.d/peerrobots-userns` and accepts it if it
grants the exact agy path and bwrap starts, which proves the file is loaded. When a container socket forces
the bwrap wrapper, the driver probes bwrap itself and refuses outright if
it cannot start, since `--unfenced` cannot make a wrapper that does not
run hide the socket. Tests that need a working bwrap skip on such hosts.

`peer-setup apparmor` previews, then under sudo installs
`/etc/apparmor.d/peerrobots-userns`: one profile each for bwrap and agy,
granting `userns` and otherwise unconfined (the shape Ubuntu ships for
Chrome and Flatpak). The sysctl is never changed. `--remove` deletes only
a file it wrote. A profile attaches by path, so an agy at another path
(the fence suite's temp copy, for one) is not covered.

## Consequences

With the profile, agy's sandbox and peer's wrapper start, and the full
fence suite holds on Ubuntu 24.04 (decisions.md, 2026-12-06). Without it,
Gemini on such a host can read and edit but not run commands.

## A root-owned agy runs in place (2026-12-24)

peer copies agy to a private folder before each run, so an update cannot swap it. The profile names one path, so that copy never had the permission and Gemini stayed refused on Ubuntu after setup. On Linux, peer now runs agy where it is when root owns the file and every folder above it and nobody else can write to them. It still checks the file's SHA-256 before and after the run.

Measured on Ubuntu 24.04 (arm64) with agy 1.6.4, signed out: agy's own log said its sandbox was unavailable before `peer-setup ubuntu` and no longer did after, and the kernel ran it under the profile, also when bubblewrap started it. No model was called, so no command ran in that sandbox.

## Repository hooks (2026-12-24)

agy reads `hooks.json`, `plugins/` and `plugins.json` from `.agents`, `.agent`, `_agents` and `_agent`, in the workspace and in each folder above it up to the first `.git`. It runs the hooks it finds outside its own sandbox. In headless mode it does not ask whether the folder is trusted, and it has no setting that turns this off; the only switch found is sent by Google's servers.

Measured on macOS through `peer`, with a hook that wrote a file outside the repository and connected to a local port: on agy 1.6.3 an ask and a hire both ran it, and on 1.6.4 an ask did. Those were live runs. The search rule was measured offline on 1.6.3 and 1.6.4 by counting the hooks agy reports loading.

**Plain asks.** peer runs these in its own scratch folder and writes a one-line `.git` file there, which ends the search. It writes the file again before each turn if it is missing or different. An empty `.git` folder does not end the search, so peer refuses one. The engagement tells the driver that the folder is peer's (`OwnScratch`); peer never writes this file anywhere else.

**Hires and `ask --at`.** These run in a git worktree, which has its own `.git`, so the search already ends there and only files inside the worktree matter, committed or not. peer hides the project's files from agy and the job runs. Everything in the four folders is hidden except `agents`, `rules`, `skills` and `workflows`, so a name that only a later agy reads is hidden too.

- *macOS, in peer's own job fence (every hire, and an ask with `read: worktree`).* Two Seatbelt rules stop the agy program itself from reading the files or their metadata. Commands in the job still see them, so `git status` is clean. Both operations are named because a specific rule in the profile wins over a general one.
- *Linux.* Each file gets an empty read-only mount, and each folder an empty one, inside the job's `bubblewrap`. Commands in the job see the files as changed or deleted, but cannot change the real ones, and the repository's `.git` is read-only there. peer captures the change from outside, where nothing is mounted, so the captured change does not contain them.

Moving the files away for the length of a job was rejected: the captured change would show them as deleted if a turn died before they were put back. Mounts leave the files alone and end with the job.

peer still refuses, before agy starts, when:

- nothing there can hide the files: a macOS ask without a read limit, Linux where `bubblewrap` cannot start, or native Windows, and one of the names below is present;
- a hidden file is a link, a second name for another file, or not a plain file, because agy could read it by its other name. In a live run on macOS a linked `hooks.json` ran although its path was hidden;
- one of the four folders is itself a link and holds anything but the four plain names, or is spelled in another letter case;
- on Linux, the files changed between the time peer chose the mounts and its last check;
- the worktree has lost its `.git`.

**When.** The check runs with the sign-in check, before peer writes to the workspace, and again just before agy starts. A refused follow-up is not recorded as a turn and captures nothing.

**A hook the model writes.** On 1.6.4, in one live hire, agy wrote `.agents/hooks.json` and then ran more commands; the hook did not run in that turn. The next turn hides it, or refuses it where peer cannot hide it.

**Names.** In each of the four folders: `hooks.json`, `plugins`, `plugins.json`, `mcp_config.json`, `mcp.json`, `sidecars` and `sidecars.json`. In live runs on 1.6.4 on macOS, `hooks.json`, a plugin's `hooks.json` and a server in `mcp_config.json` all ran outside the sandbox. The others were not seen to run and are treated the same.

**Server flags.** agy 1.6.4 starts project hooks, plugins and MCP servers only when Google's server sends `enable-customization-kind-hooks`, `-plugin` and `-mcp`. An offline test runs the real agy against a scripted server that sends all three. Without peer's fence a hook, a plugin's hook and an MCP server each ran; inside it none did (macOS, 2026-12-24).

**Not covered.** On Linux and Windows, another process that writes one of these files between the last check and agy's start. The macOS rules go by path, so they cover a file written later. Older shell scripts that start agy without peer's limits; the public release leaves them out.

## Ubuntu's own bubblewrap profile, and Claude's packages (2026-12-26)

Measured on fresh arm64 virtual machines, with real vendor programs against a scripted model.

- **Claude needs `bubblewrap` and `socat` on Linux.** peer starts it with
  `failIfUnavailable`, so without either package, or where AppArmor stops `bwrap`, Claude
  exits before it does anything. `peer-setup ubuntu` installs both, also where nothing is
  blocked (Debian, WSL, Ubuntu 22.04). peer names that cause and does not retry.
- **Ubuntu 26.04 loads `bwrap-userns-restrict`.** It lets `bwrap` start and takes every
  capability from what runs inside, so a second sandbox cannot start there. Claude and
  Codex need only one. Gemini and Copilot nest their own inside peer's.
- **Two profiles for `/usr/bin/bwrap` stop it outright** ("setting up uid map: Permission
  denied"). Setup therefore never writes `peerrobots-bwrap` where another enabled profile
  covers `bwrap`. It unloads an earlier grant with the old file still in place, because
  `apparmor_parser -r` leaves a dropped profile loaded. If `bwrap` does not start after
  setup, setup takes its own grant back.
- **`NestedBlocked` tests the behavior, not the release**: `bwrap` starts, and `bwrap` inside
  it does not. Gemini and Copilot refuse the job with that reason, and doctor lists it.
- **Gemini and Copilot get a private `bwrap` on such a computer** (the owner chose this on
  2026-12-26): `/usr/local/libexec/peerrobots/bwrap`, owned by root, mode 0750 with the
  person's own group, with an unconfined profile that has `userns`. Ubuntu's profile and
  `/usr/bin/bwrap` stay as they are. Setup refuses a group that has other people in it.
- **The remaining risk** is that any program of that person can run the copy and use kernel
  interfaces that need capabilities in a user namespace. A profile that listed seven
  capabilities also passed Copilot, but those include `sys_admin` and `net_admin`, so it
  would remove little. On 24.04, `peerrobots-bwrap` on `/usr/bin/bwrap` allows the same.
- **A `bwrap` that is installed but does not start is refused, never skipped**, for Gemini and
  Copilot, and for the copy and the system's own. Skipping it would start the seat without
  peer's sandbox. Only a missing `bwrap` lets an ask go on, and peer says what is not limited.
- **An older copy is refused, not used**, because it would miss a security update. peer
  compares it with `/usr/bin/bwrap` before each job. It also ignores a copy that this user
  cannot read, and one where `PATH` finds another `bwrap`.
