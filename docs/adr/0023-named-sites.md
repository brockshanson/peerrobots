# ADR 0023: A role can name the sites its commands reach

- **Status:** Accepted
- **Date:** 2026-12-24
- **Deciders:** maintainer

## Context

Commands were always offline. `--net allow` asked for an open network, and every
seat refused it. Many jobs need one or two sites, such as a package index. Codex has its own list of allowed
domains. Gemini on macOS runs inside peer's fence, which has a proxy for `agy`
itself (ADR 0020). On Linux `agy` runs commands in a sandbox with no network, and
its `sandboxProxy` setting passes one proxy into it.

## Decision

**A site means the same on every seat:** a connection to the
servers of that exact name, on port 443, at a public address. Codex's own list ignores ports and allows plain HTTP, so it
is not enough alone. Codex's proxy sends on through the proxy that peer already
has, which holds all three rules.

- Codex gets a permission profile with the list, no SOCKS, no local binding, and
  peer's proxy as the one upstream. Codex's own model traffic skips that proxy, so
  `openai.com` and `chatgpt.com` cannot be named.
- Gemini on macOS gets a second proxy for its commands. peer's fence lets only
  `agy` reach the first one and lets commands reach only the second.
- `agy` uses any proxy variable it finds, so on macOS it must not see the second
  proxy. The shell that starts each command gets it from a file, which `BASH_ENV`
  names for bash and `ZDOTDIR` for zsh. Commands can read it and not change it. The fence, not the variable, is the limit.

- Gemini on Linux gets peer's proxy as `sandboxProxy`. `agy` wants one certificate
  for it and shows commands that certificate in place of the machine's own list,
  which breaks `npm` and `pip`. So peer hands over a certificate whose key it has
  dropped, and points commands back at a copy of the machine's list through `BASH_ENV`.

- Copilot gets the list in its own sandbox settings, with peer's proxy as the one
  upstream, because its list does not hold ports. On Linux its sandbox makes a
  private network with `slirp4netns`, which needs `/dev/net/tun` inside peer's wall.
  peer passes that device only to a job that names sites. The sandbox also needs
  `iptables`, `iproute2` and `util-linux`. It refuses commands without them, but
  only after the model was called, so peer checks first.

- On Windows the seat's own sandbox stays offline, and peer sets a hook for the job.
  Codex and `agy` run it before each command, and it adds one line in front. The line
  starts `peer.exe`, under its own name, inside the sandbox. It opens a local port,
  carries connections to peer's proxy over a named pipe, and ends with the command's
  shell. The command itself is unchanged and stays on its own lines. The pipe admits
  only programs that descend from the seat that peer started.
  - Codex gets the hook as a run setting with the hash that trusts that hook. peer
    never passes the flag that skips the trust check, because that would trust a
    repository's hooks as well.
  - `agy` gets it as `hooks.json` in the job's own home folder. A command that asks
    to leave `agy`'s sandbox gets no sites.
  - Sandboxed programs may not open the user's own folders, so peer keeps one copy of
    `peer.exe` for each version in `%LOCALAPPDATA%\PeerRobots\site-helpers`, which
    app containers may read. No permission on an existing folder changes.
  - The line goes after any `using` lines and `param(...)` block, which PowerShell
    wants first. A script with a top-level `begin`, `process` or `end` block is
    refused, and the seat is told how to write it instead.
  - Codex lets the model pick another shell, and does not tell the hook which. The
    line is bad syntax in `cmd` and `bash`, so nothing in such a command runs.
  - If the hook or the helper fails, the command runs without sites. If the hook
    never ran at all, the job's result has a warning that says so.
  - The pipe asks for no password, because Windows tells peer which program is at the
    other end, and peer refuses one from outside the job.
  - `curl` and Git on Windows refuse a site when they cannot learn whether its
    certificate was revoked, and a sandboxed program cannot ask. So before the first
    use of a site, peer makes one empty `HEAD` request to it, and Windows shares what
    it learned.
  - `npm` is a PowerShell script there. In an app container PowerShell cannot check
    the user's script policy, so peer turns that check off for the job when the
    user's own policy already lets such scripts run.

**No seat gets an open network.** `net: open` is refused, and `peer ask --net` is
gone. Every seat already refused `--net allow`, so it only suggested a choice that
did not exist.

**A site is a way out**, so it needs `read: worktree` and `secrets: none`, like
web search (ADR 0022), unless `policy.yaml` accepts more. A list in `policy.yaml`
is only a cap. `net: anything` opens nothing: it accepts a seat whose network
peer cannot hold.

**The record holds the list.** A detached worker, a redispatch and a nudge apply
it again, and a worker checks it against the policy as it is then.

**There is no `net: open` in a role.** With an open network a job can send
anything it reads to anyone.

## Consequences

- MEASURED 2026-12-24 on macOS (Codex 0.175.0) and Linux (0.154.0), Codex's own
  sandbox, no model: a listed site answered. Plain HTTP, ports 22 and 8443, an
  unlisted name, a listed name that resolves to this machine, a redirect to an
  unlisted site, a direct connection and SOCKS all failed. A command could not
  read the proxy's password.
- MEASURED 2026-12-24 on macOS inside peer's fence, no model: the same for
  Gemini's commands, and they could not reach the proxy that `agy` uses.
- MEASURED 2026-12-24 on Linux, `agy` 1.6.4, two live hires: the same attempts
  failed, SOCKS aside, and so did raw sockets, DNS over UDP, IPv6 and an
  emptied environment. Commands had a loopback interface and no other. `curl`,
  `git`, `pip` and Python reached listed sites.
- MEASURED 2026-12-24, one live hire each, under every limit peer sets: Codex on
  macOS (0.175.0) and Linux (0.154.0) and Gemini on macOS (`agy` 1.6.4). The
  results match. The Codex hire on macOS had `secrets: anything` in its role and in
  `policy.yaml`, because Codex cannot hold `none` there. Codex also stops a whole command as soon as it asks for a site
  that is not listed.
- MEASURED 2026-12-24, Copilot 1.0.121 on macOS and Linux, its real sandbox under
  every limit peer sets and a stand-in model: the same results. On Linux the
  private network's gateway answered on the proxy's port and no other, out of 1,207
  tried. Commands had no capabilities, could not change the packet rules, and did
  not see the tunnel device.
- MEASURED 2026-12-24, Copilot 1.0.121 on Linux, with every packet at the edge of
  the machine recorded: lookups of made-up names to its DNS forwarder, its gateway,
  the network's resolver and a public one never left. The same lookups outside the
  job did. With `nsenter`, `slirp4netns`, an `iptables` tool or `/dev/net/tun`
  missing or failing partway, a command was refused or still reached only the list.
- MEASURED 2026-12-24, the same setup: a command could not read another program's
  environment through `/proc`, `ptrace`, namespaces, `tmux`, systemd or a socket,
  so a Copilot hire on Linux holds `secrets: none`.
- The proxy checks the name when a connection opens, not what goes through it. A
  server that several sites share can serve the others. Checking the name inside
  TLS would not settle it, because the request after it names a site again.
- A job can hold at most 128 connections to its proxy. Unfinished ones count, so a
  job can hold only a limited number of peer's file handles.
- The proxy refuses addresses on any network this machine has an interface on. It
  cannot see the far end of a point-to-point link, such as some VPNs, an interface
  with a /0 mask, a network that translates IPv6 through a prefix of its own, or a
  router's public address that leads back inside.
- MEASURED 2026-12-24, one live ask each for Codex and Gemini on macOS and Linux,
  leaving a program running. On macOS it outlived the job, and once the proxy
  closed it reached nothing. On Linux it ended with the job.
- MEASURED 2026-12-24 on Windows, no model: Codex 0.177.3 and `agy` 1.6.4 keep
  commands offline, but cannot open peer's proxy alone. Codex refuses a site list
  unless local binding is allowed. With that, and with `agy`'s `sandboxProxy`, a
  command reached every other local port tried, on IPv4 and IPv6, and Codex let a
  DNS lookup out. Both sandboxes did let a command open a named pipe that admits app
  containers, with the network still off.
- MEASURED 2026-12-24 on Windows 11 with Codex 0.177.3 and `agy` 1.6.4, by one ask and
  one hire each and by scripted runs without a model: `curl`, Git and npm reached the
  listed sites. An unlisted site, plain HTTP, another port, a direct address, DNS, UDP,
  the local network, loopback and SOCKS were refused. Commands could not change peer's
  helper, background programs lost the sites with their shell, and Codex's `cmd` ran no
  part of a command. Defender found nothing in the build or its copy.
- Those runs had `secrets: anything` in the role and the policy, because a command there
  can read the variables Windows has saved for the account. `peer-setup windows` moves
  those out of `HKEY_CURRENT_USER\Environment` into a key of peer's own, and at each
  sign-in copies them into `Volatile Environment`, Windows' list for the session. Before
  each turn peer refuses `secrets: none` if a variable that should move is still there,
  or if it cannot tell. `Path`, the temporary folders and what they refer to stay.
- MEASURED 2026-12-24 on Windows 11, no model, with a planted variable in the session's
  list: a program opened from Explorer got it, and so did the environment that Windows
  builds for new programs. Commands under Codex 0.177.3 and `agy` 1.6.4 could not read
  that list, by PowerShell, `reg.exe` or WMI. A program that starts at sign-in before
  the copy, or while the person is signed out, does not get the variables.
- MEASURED on the same PC with its real saved variables: `peer-setup windows` moved
  them and `--undo` put them back, with the same types and permissions as before.
  Normal programs had all of them throughout. The two sandboxes could read all of them
  before the move and none after, and PowerShell started in both.
- `peer-setup.exe` carries a manifest that `tools/winmanifest` writes, so that Windows 11
  24H2 and later opens no console window for the copy at sign-in.
- Rejected: closing `HKEY_CURRENT_USER\Environment` to app containers. MEASURED on the
  same day: both seats lost the read, but no command ran, because Windows PowerShell
  could not start. It always reads `PSModulePath` there, and stops when it is refused. A
  "no read up" integrity label did not stop the reads.
- Rejected: guessing from its name or text whether a saved variable is a credential,
  because one with an ordinary name passes.
- Not chosen: running the whole tool under a second Windows account. It is the stronger
  wall, but needs an administrator, access to each project folder, and probably another
  sign-in for each tool.
- Variables saved for the whole PC stay readable, as they are for every account on it.
- Both tools put their own line before a command, so a leading `using` or `param` fails
  there with or without the hook.
- MEASURED 2026-12-24 on macOS: Codex 0.175.0 with a stand-in model and `agy` 1.6.4
  in one live hire ran the command as the hook changed it, and `agy`'s sandbox still
  held it. A repository could not trust its own Codex hook or turn peer's off.
- Google turns `agy`'s hooks on with a flag its server sends,
  `enable-customization-kind-hooks`. Without the flag `agy` loads a hook and never
  runs it, so commands have no sites and the result warns. `agy` has no documented
  setting for this, and none is visible in the names of its settings and variables.
  peer does not override the flag in a real job.
- A site where anyone can post is a way to send out anything the job can read.
