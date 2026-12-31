# How the sandbox works

An agent's CLI runs as you, so without a sandbox its commands could open any file
you can. For every job, peer writes the rules first and then starts the agent under
them. Three things do the blocking:

- **Your operating system.** Seatbelt on macOS and `bubblewrap` on Linux and WSL2
  stop a command when it tries to open a file or a connection that the rules don't
  allow.
- **The agent's own permission rules.** An agent also has file tools that run inside
  its own program, not as commands. Where the system's sandbox doesn't cover those,
  peer gives the agent a list of files to refuse. This is the weaker of the two,
  because the agent's program has to apply it.
- **What peer leaves out.** The agent starts with a short list of environment
  variables, so a token you exported in your shell isn't passed on. The exception is
  Claude's own [sign-in token](../install.md#seat-notes), which only Claude gets. `claude` and
  `copilot` asks get no shell at all.

An **ask** answers a question. A **hire** writes code in its own Git worktree. Their
rules differ, so the tables below list both.

## Set it up

| System | What you do |
|---|---|
| macOS | Nothing. Seatbelt is built in. |
| Linux and WSL2 | Install the agents you want, then run `peer-setup ubuntu` as yourself, not with `sudo`. It works on other distributions too. |
| Windows | Install peer and the agents inside WSL2, and follow the row above. Native Windows isn't supported. |

If you said yes to the [guided setup](../install.md#guided-setup) when you installed peer,
it has already offered you this step. `peer-setup` starts that guide again.

`peer-setup ubuntu` shows each command and asks once before it runs them. On most
distributions it only installs packages: `bubblewrap`, and `socat` if you have `claude`. It
uses `apt-get`, `dnf`, `zypper`, `pacman` or `apk`. If you have none of those, install the
packages yourself.

On Ubuntu 23.10 and later, AppArmor also stops programs from creating the user namespaces
that `bubblewrap` needs. There it adds a permission for `bubblewrap`, and for `agy` if you
use `gemini`. Run it again after `agy` updates, and on Ubuntu 26.04 also after
`bubblewrap` updates.
[What it changes, and the risk on 26.04](../install.md#linux-set-up-the-sandboxes)

Then [check it](#check-it).

## What is blocked

These are the rules on macOS, Linux and WSL2 when everything is set up and you have
changed nothing. The [macOS](#macos) and [Linux](#linux-and-wsl2) sections say what
applies them for each agent.

| | Ask | Hire |
|---|---|---|
| **Write files** | only the ask's own folder | only its worktree |
| **Read files** | your project, the ask's folder and what you attach, installed programs and system files | its worktree, the repository's Git history, installed programs, package caches, your checkout's installed dependencies such as `node_modules`, and system files ([the full list](roles.md#the-worktree-and-what-builds-need-the-default-for-hires)) |
| **Open a connection from a command** | blocked, also to ports on your computer | the same |
| **Use web search** | off, unless a [role](roles.md#search-the-web) turns it on | the same |

**Credential files are closed to every agent.** peer has a
[built-in list](roles.md#hidden-credential-files), with places such as `~/.ssh`,
`~/.aws`, keychains and browser profiles. Before each ask it also looks through your
project for files such as `.env` and private keys, and closes those
([how it finds them](roles.md#the-project-the-default-for-asks)). It passes both lists
to whatever does the blocking for that agent.

**A hire can read every commit of its repository,** also a file with a password that
was committed once and deleted since.

**To let a hire read another folder,** name it in `policy.yaml`:

```yaml
hire_reads: [~/work/shared-lib]
```

**To close package caches and installed dependencies too,** put this line there instead. It
applies to every agent, and asks then see only what you attach:

```yaml
read: worktree
```

The file goes in `~/Library/Application Support/peerrobots/` on macOS, and in
`~/.config/peerrobots/` on Linux and WSL2. With `read: worktree`, a hire can still read its
repository's Git history and [a few other places](roles.md#only-the-jobs-folder).

## macOS

macOS doesn't let one Seatbelt sandbox start inside another. So for each job, either
peer's sandbox is on or the agent's own is, never both.

| Agent | What does the blocking | What to know |
|---|---|---|
| `codex` | peer's Seatbelt profile. Codex's commands and file edits run in a separate process inside it. The process that holds your sign-in runs under a second profile. | peer starts Codex with `danger-full-access`, which turns off Codex's own sandbox, because peer's takes its place. If a company policy forbids that mode, Codex's own sandbox is used and peer says so. With `secrets: none` or web search, the job stops instead. |
| `claude` ask | Claude's permission rules. peer gives it tools to read and search files, and no shell, write or web tool. | No Seatbelt profile covers its file tools ([Anthropic's description](https://code.claude.com/docs/en/sandboxing)). peer also turns on Claude's own sandbox, with no network, for any command it might still run. |
| `claude` hire | peer's Seatbelt profile around all of Claude, with Claude's own sandbox off. | Only Claude itself can use the network. The keychain is closed to the whole job. |
| `gemini` | peer's Seatbelt profile around all of `agy`, with `agy`'s own sandbox off. | Only `agy` itself can use the network and your keychain, not its commands. In an ask, `agy` reaches only a list of Google's servers. In a hire, that list applies once you set `read: worktree`. |
| `copilot` ask | [Copilot's own sandbox](https://docs.github.com/en/copilot/concepts/security-governance-and-network-settings/about-cloud-and-local-sandboxes), which also uses Seatbelt, with rules that peer writes. peer gives it tools to view and search files, and no shell. | Its tool for viewing a file runs inside Copilot, so Copilot's own checks limit that one, not Seatbelt. |
| `copilot` hire | peer's Seatbelt profile around all of Copilot, with Copilot's own sandbox off. | Only Copilot itself can use the network, on port 443. Its commands can't open its settings or your keychain. |

The names, sizes and dates of files outside the job can stay visible, but not what's
in them.

Under peer's profile, a command can look at the programs it started, but not at the ones
those start. Tools that measure a whole process tree fail or miss them.

Two lines in `policy.yaml` switch from peer's sandbox to the agent's own:
`secrets: anything` for `codex` jobs and `copilot` hires, and `read: anything` for
`gemini` asks. [What you lose](roles.md#keep-other-programs-secrets-out)

If you start peer from an agent that runs its commands in a macOS sandbox, peer can't
start another one inside it. Approve `peer` to run outside that sandbox, or run it
from a terminal.

## Linux and WSL2

`bubblewrap` starts a program with its own view of the file system: peer decides which
folders exist in it and which can be written to. On Linux one sandbox can start inside
another, so `gemini`, `copilot` and `claude` hires get two.

| Agent | What does the blocking | Without `bubblewrap` |
|---|---|---|
| `codex` | [Codex's own sandbox](https://developers.openai.com/codex/concepts/sandboxing), which uses `bubblewrap`, with a permission profile that peer writes. peer adds no sandbox of its own. | Codex brings a copy of its own, which doesn't start on every system. Install the package. |
| `claude` ask | Claude's permission rules, as on macOS. Claude's own sandbox, which needs `bubblewrap` and `socat`, covers any command it might still run. | It doesn't start. The same goes for `socat`. |
| `claude` hire | Claude's own sandbox for its commands, inside peer's `bubblewrap`, which also holds Claude's file tools. | It doesn't start. |
| `gemini` | `agy`'s [own sandbox](https://antigravity.google/docs/sandbox) for its commands, inside peer's `bubblewrap`. For an ask, peer's holds only system folders, installed programs, the project and the ask's folder. | A hire doesn't start. An ask can start with `agy`'s sandbox alone. peer then can't keep it to your project, and says so. |
| `copilot` | Copilot's own sandbox, inside peer's `bubblewrap`. peer's makes the whole disk read-only, except a hire's worktree and Copilot's own folder. | Neither an ask nor a hire starts. |

- **A `claude` hire needs [a sign-in token](../install.md#seat-notes),** on macOS too. Claude's
  saved sign-in and the conversations of your other projects are closed to the whole job.
  The job doesn't use your own Claude settings, `~/.claude/CLAUDE.md`, skills or hooks.
- **If `bubblewrap` is installed but can't start,** as on Ubuntu before the setup, `claude`,
  `gemini` and `copilot` don't start, and peer says why.
- **`gemini` hires:** until you set `read: worktree`, peer's outer sandbox leaves the
  disk in view. It covers credential files in system folders and sockets such as
  Docker's, and `agy`'s sandbox and rules do the rest.
- **Other programs' environment variables:** peer starts each agent so that it can't
  read them from `/proc`. This uses Landlock on kernel 5.19 or later, and otherwise
  `bubblewrap`.
- **Files you save during a job:** many editors save by replacing the file. If you
  save a closed file while a `codex` or `copilot` command is running, that command may
  be able to read the new one.

**On WSL2,** Linux programs can also start Windows programs, which a Linux sandbox
doesn't limit. peer removes the environment variables that this uses, for every agent.
In its own `bubblewrap` sandboxes, for `gemini`, `copilot` and `claude` hires, it also hides the folder
with the sockets, `/run/WSL`. It can't do that for `codex` or an ask on `claude`. Install the
agents inside WSL, because peer refuses to run the Windows copies.

## Check it

```sh
peer doctor
```

For each agent that is ready, this starts the real program under the rules for an ask
and for a hire, with a scripted stand-in for the model. The script orders what the rules
forbid, such as writing outside the job's folder, and the check passes only if that
fails. It makes no model call and can take two minutes. A Copilot hire under
`secrets: anything` has no such check, and doctor lists it as not covered.

- `FIX` lists what isn't ready, with the command that fixes it.
- `CHECKED JUST NOW` lists what held for each agent.
- `NOT ENFORCED` lists what peer can't enforce here.

To see more:

| Command | What it tells you |
|---|---|
| `peer help seats --why` | what is enforced for each agent on this computer, for an ask |
| `peer role check builder` | which agents can run a role here, and why the others can't |

**peer also checks before jobs.** It runs the full check again when the agent, your
system, your policy or peer changes, and after seven days. Where peer built the sandbox
itself, it also tries it out quickly before each job. If a new version of the agent
fails the full check or can't finish it, the job runs on the last version that passed, for up to 14 days,
and peer says so. Without one, it doesn't start. With `secrets: anything` for `codex` or `read: anything` for a
`gemini` ask on macOS, both checks are skipped.
[Which rules are checked when](../adr/0027-peer-checks-its-own-fences.md#jobs-without-a-quick-check-of-every-limit)

A pass covers what the check tried, on this computer. It can't show what a vendor's
servers do, or rule out a way around that nobody tried.

## What the sandbox doesn't stop

- **What an agent reads goes to its vendor.** The sandbox limits what the agent can
  read, not what happens to it afterwards
  ([what each vendor keeps](provider-data-retention.md)).
- **Secrets that don't look like secrets.** A password in ordinary code stays readable,
  and so does a credential kept somewhere that isn't on the list. You can
  [add places](roles.md#hidden-credential-files).
- **Committed files.** A hire can read every commit in the repository.
- **Hard links.** A file outside the job that has a hard link inside it can be read
  through that link.
- **Web search and sites you allow.** An agent can send out anything it has read, in a
  search or to a [site that a role names](roles.md#reach-named-sites).
- **A hire's code after you land it.** The sandbox covers the job. Read the diff before
  you run what it wrote.

[Roles and policy](roles.md) has every setting. The [threat model](threat-model.md)
lists each threat with the test that covers it.
