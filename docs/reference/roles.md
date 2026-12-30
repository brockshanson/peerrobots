# Roles and policy

A role is a persona plus the most a peer may touch. peer runs a role only on a
seat that is held inside every limit, and refuses it anywhere else.

```bash
peer role list
peer role check critic
peer ask codex "Is this migration safe?" --role critic
peer ask --voice codex:@critic --voice "claude:Database engineer" "Is this safe?"
peer hire codex "Fix the flaky test" --role builder
```

`peer role check` shows which seats run a role on this machine, and why the
others refuse. It calls no model.

## Write a role

Put `<name>.md` in the `roles` folder inside peer's config folder, beside
`seat-paths.json`. If `XDG_CONFIG_HOME` is set, the config folder is
`peerrobots` inside it. Otherwise:

| System | Roles folder |
|---|---|
| macOS | `~/Library/Application Support/peerrobots/roles/` |
| Linux | `~/.config/peerrobots/roles/` |
| Windows | `%APPDATA%\peerrobots\roles\` |

`peer role show critic` prints a built-in role to start from.

Change `name:` to match the file. Every setting is required, except the limits
`read` and `secrets`. A role that leaves those out follows
[`policy.yaml`](#set-a-policy), or the default when there is no policy.
`peer role check <name>` shows the value that applies and where it came from. A
role with `web: on` or named sites must state both, because it can send out what
it reads.

If you state `read: anything` or `secrets: anything` and your policy allows less,
peer refuses the role.

| Limit | Values, narrowest first |
|---|---|
| `read` | `worktree`, `project`, `anything` |
| `write` | `none`, `scratch`, `worktree`, `anything` |
| `web` | `off`, `on` |
| `net` | `none`, a list such as `[go.dev]`, `anything` |
| `services` | `none`, `anything` |
| `ledger` | `none`, `read`, `write` |
| `secrets` | `none`, `anything` |

`needs` lists what the job requires: `commands`, `scratch`, `worktree`, or
`[]` for nothing.

### Limit reads

`read` has three values, from narrow to wide: `worktree`, `project` and
`anything`.

#### The project, the default for asks

An ask starts with `read: project` where the seat can hold it. You set nothing.
The seat can read the Git checkout that holds the current folder, with its
history, or the current folder itself when it is not in a Git checkout. It can
also read its own folder, what you attach, installed programs, and the
downloaded Go modules that the project's `go.sum` files list. It cannot change
the project or open other files of yours.

| Seat | Reads the project by default on |
| --- | --- |
| `codex` | macOS, Linux, Windows |
| `gemini` | macOS, Linux |
| `claude`, `copilot` | macOS, Linux, without Git history, because their asks have no shell |

On Windows the other asks read less: `claude` and `copilot` only their own folder
and what you attach, and `gemini` its own folder, installed programs and system
folders.

Claude and Copilot read the code and not its history. To ask one about a change, add
`--review HEAD~1` or another commit, and peer attaches the diff.

**Files that look like credentials stay closed inside the project.** peer looks
for them before every turn:

- by name: `.env` and `.env.*` (not `.env.example` and the like), `.envrc`,
  `.netrc`, `.git-credentials`, `.pypirc`, SSH keys, Terraform state and
  variables, key stores such as `.p12` and `.jks`, and the folders `.ssh`,
  `.aws`, `.gnupg`, `.kube` and `.azure`
- by name and content: `.npmrc`, `.yarnrc.yml`, `pip.conf`, `nuget.config`,
  `.pem` and `.key` files, and JSON files named like a credential or a service
  account, when they hold a key, password or token

Another name for one of these files, made with a hard link, is closed as well. So
is a hard link to one of the [hidden files](#hidden-credential-files) in your home
folder.

**Git history is closed too when it holds one.** peer closes the `.git` folder
for an ask, and says so, when Git's settings hold a password or token, or when any
commit on a branch or tag holds a `.env` file. The history of a separate repository
inside the project, such as a second clone, is always closed, and peer says so.

peer cannot tell:

- when a secret sits in ordinary code or in a file with an ordinary name
- when an old commit holds a key or password that is not in a `.env` file
- when a file in `node_modules` is a hard link to a credential in your home folder
- when a file is added while the seat is working. The next turn closes it
- on Linux, when you save a closed file while a Codex or Copilot command is running.
  Many editors save by replacing the file, and that command can then read the new one.
  Commands that start later cannot

To close more, list it under `hidden:` ([hidden files](#hidden-credential-files)).

**When peer cannot open the project, the ask still runs** with only its own folder
and what you attach, and one line says why. This happens in your home folder or a
folder above it, inside a hidden place, and in a project with too many files to
check.

**To change it,** set `read: anything` in `policy.yaml` to open everything your
account can read, or `read: worktree` for only the job's folder. `policy.yaml` can
hold that one line. A role can narrow the default, but `read: anything` in a role
does not widen it, and peer says so when a role of yours has that line. A role that says `read: project` is refused where the seat
cannot hold it.

**Where peer cannot limit the reads,** such as a Copilot ask on Linux without
`bubblewrap`, the ask can read files outside the project. It is still not shown the
project, and one line says both, so attach the files it needs. With `--at`, the ask
starts in a checkout of the project instead.

A hire works in its own worktree, so for a hire `project` means `worktree`, and
without a limit its reads stay open.

#### Only the job's folder

`read: worktree` keeps a seat to the job's own folder. File contents anywhere
else in your home folder, including the main checkout, cannot be opened.
Claude and Gemini stay out of your other files without it too; Codex and Copilot
can open them.

| Seat | Ask | Hire |
| --- | --- | --- |
| `claude` | macOS, Linux, Windows | cannot be hired |
| `codex` | macOS, Linux, Windows | macOS, Linux, Windows |
| `gemini` | macOS, Linux, Windows | macOS, Linux, Windows |
| `copilot` | macOS, Linux, Windows | macOS, Linux |

Copilot cannot be hired on Windows. There, every seat except Claude refuses the limit
when its version is not the one peer measured. The refusal says which version you have
and what to do. peer tests Claude's limits on your computer instead.
`peer role check <name>` shows what runs on this machine.

**An ask** can open files in its own folder, including attachments, plus
installed programs and system files.

**A hire** can write in its worktree, run commands, and build and test. Its
commands can also open system files, the install folders of `go`, `node`,
`python3` and `git`, Homebrew programs, the selected Xcode, the repo's `.git` folder,
and the downloaded Go modules that `go.sum` lists in the commit the hire starts from.
They cannot reach the network, so a build cannot use a module that is not listed
or not downloaded.

- For each module that `go.sum` lists, every downloaded version can be read,
  not only the listed one.
- The `.git` folder holds every committed file and the repo's Git config.
- Each vendor's program can open its own settings and sign-in.
- A file with a hard link in the folder can be read through that link.
- On macOS, `pgrep` and `pkill` do not work in a Gemini run with this limit.
- On Windows, a Gemini hire's commands cannot open the `.git` folder, with or
  without this limit, so `git` does not work in them. If Gemini opens a file
  outside its folder with its own file tool, `agy` ends the turn without an
  answer; peer tells it not to.
- On macOS, file names, sizes and dates elsewhere can stay visible.
- What a seat reads still goes to its provider.

### Search the web

`web: on` gives a seat its vendor's web search. `peer ask gemini "Which Go
version is newest?" --role researcher` uses the built-in role for it.

| Seat | Ask | Hire |
| --- | --- | --- |
| `claude` | macOS, Linux, Windows | cannot be hired |
| `codex` | macOS, Linux, Windows | macOS, Linux |
| `gemini` | macOS, Linux, Windows | macOS, Linux, Windows |
| `copilot` | macOS, Linux, Windows | macOS, Linux |

- The vendor runs the search. The seat cannot open an address itself, and its
  commands stay offline.
- GitHub's free plan has no web search, so peer asks another seat to search for
  Copilot: Gemini if it is signed in and can search here, or else Codex. That
  seat gets only the question, in an empty folder, with the `researcher` role's
  limits. Copilot can search 5 times in a turn. Each search is an ask of its own:
  `peer result` shows it, and it counts toward your hourly limit. The answer says
  which seat searched and where the questions went. If neither seat can search,
  peer refuses `web: on` for Copilot and says why. On Linux, Copilot's sandbox
  needs the same tools for this as it does for named sites.
- With `web: on`, a Copilot hire's commands on Linux, and on macOS with
  `secrets: anything`, can reach peer's search address, and nothing else. They
  cannot use it: it asks for a password that they cannot read. Otherwise, on
  macOS, they cannot reach it.
- The words it searches for leave with the search, so `web: on` needs
  `read: worktree` and `secrets: none`. To allow `anything` for either one, set
  it and `web: on` in `policy.yaml`.
- On macOS, a Codex job with `web: on` always runs inside peer's own sandbox, also
  with `secrets: anything`.
- On Windows, Codex searches without its shell, so it cannot run commands or open
  files. peer refuses attachments there, so put the text in the brief. It refuses
  a hire too.
- On Windows, Gemini also searches without its shell. It can still open files in
  its folder.
- Only a role turns search on. `web: on` in `policy.yaml` allows it and does not
  start it.

**A role with web access can send anything it can read, including attachments, to the web.**
`read: worktree` and `secrets: none` limit what that can be. Nothing checks what
a query says.

### Reach named sites

`net` with a list lets the commands that a seat runs connect only to those
sites' servers, on port 443:

```yaml
net: [go.dev, proxy.golang.org]
```

| Seat | Ask | Hire |
| --- | --- | --- |
| `claude` | runs no commands | cannot be hired |
| `codex` | macOS, Linux, Windows | macOS, Linux, Windows |
| `gemini` | macOS, Linux, Windows | macOS, Linux, Windows |
| `copilot` | runs no commands | macOS, Linux |

A list needs `read: worktree` and `secrets: none`. To allow
`anything` for either one, set it in `policy.yaml` too, and put the sites in the
policy's `net` list.

On Windows, a command can read the variables saved for your Windows account, such as
with `setx`, and could send them to a site on the list. With `secrets: none`, peer
refuses until [`peer-setup windows`](../windows/support.md#saved-environment-variables)
has moved them.

- A site is one exact name. `go.dev` does not cover `pkg.go.dev`, and there are
  no wildcards, addresses or ports.
- Only port 443 gets through. Plain HTTP, SSH, a site at a private address or on
  this computer's own network, and every other name are refused, and peer prints
  what it refused.
- `curl`, `git` and `npm` work without setup. A tool that ignores `HTTPS_PROXY`,
  such as Node's own `fetch`, stays offline. In a Gemini hire, Go cannot download
  modules.
- Codex stops a command as soon as it asks for a site that is not listed. Gemini
  lets the command go on, and that one request fails.
- Codex refuses a list with its own sites, `openai.com` and `chatgpt.com`. On Windows
  Codex and Gemini also refuse a list together with `web: on`, because they run no
  commands while they search.
- On Windows, commands reach the sites only from PowerShell, which both seats use
  unless told otherwise. Codex can pick another shell, and such a command fails with
  an error. The first job on a PC, and the first after an update, checks this once
  before it starts.
- On Windows, `Invoke-WebRequest` reaches the sites in the command itself, but not in
  a script that starts its own Windows PowerShell. `curl`, `git` and `npm` work in both.
- On Windows, before the first use of a site, peer asks the site for its headers.
  Windows then knows whether the site's certificate is still good, which `curl` and
  `git` want to know and a sandboxed command cannot ask. The request carries nothing
  from the job.
- On Windows, Gemini gets its sites through hooks, which Google can turn off from its
  server. If that happens, commands have no network and the result says so.
- On Linux, Copilot's sandbox needs `slirp4netns`, `iptables`, `iproute2`,
  `util-linux` 2.35 or newer and `/dev/net/tun` for a list. peer checks before the
  job starts and names what is missing.
- In `policy.yaml` a list is a cap: a role may name only sites on it. It opens
  nothing by itself.
- `net: anything` opens nothing either. Commands stay offline as with `none`; it
  only lets the role run on a seat where peer cannot enforce that.

**A role that names a site can send anything it can read to that site.** That
includes sites where anyone can post, such as `github.com`.

**peer checks the name a command connects to, not what it sends inside the
connection.** A server that several sites share, such as a content network's, can
serve the others to a command too. List a site only if you would accept that.

A role cannot be combined with `--unfenced`.

## Set a policy

`policy.yaml` in the config folder caps every ask, hire and nudge, with or
without a role:

```yaml
read: anything
write: worktree
web: off
net: none
services: none
ledger: write
```

It leaves out `secrets`, which [has its own default](#keep-other-programs-secrets-out).
A file can also state only `read`, only `secrets`, or those two.

The built-in `critic` and `builder` run under this policy. To use `researcher`,
set `web: on`. That lets a role search the web and turns nothing on by itself.

`write: scratch` or `write: none` turns off every hire. If the file does not
load, peer starts nothing until it is fixed or removed. A `policy.yaml` saved in
`roles/` limits nothing; peer warns about it and goes on. Don't make `policy.yaml`
or a role file a link to a file that a seat can edit.

### Keep other programs' secrets out

peer never passes your environment variables to a seat, except a short list of
ordinary ones. With `secrets: none`, a seat runs only where its commands also cannot
read the variables of your other running programs. `peer role check <name>` shows
which seats hold it on this machine.

**On macOS, every Codex job, and every Copilot hire, starts with it.** peer runs
them in its own sandbox instead of the vendor's. To turn that off, save this in
`policy.yaml`:

```yaml
secrets: anything
```

Their commands can then read the environment variables of your other running
programs. `secrets: anything` in a role does not turn it off.

If your company's policy for Codex forbids the `danger-full-access` mode, peer's sandbox
cannot be used. A Codex job on macOS then runs in Codex's own sandbox, and peer says
that the secrets limit is not enforced. With `secrets: none` or `web: on` in the role or
in `policy.yaml`, the job stops instead.

| Seat | macOS | Linux | Windows |
| --- | --- | --- | --- |
| `claude` | yes | yes | yes |
| `codex` | yes | yes | yes, once your saved variables are moved |
| `gemini` | yes, but not an ask with `read: anything` | yes | yes, once your saved variables are moved |
| `copilot` | yes | yes | asks only |

- A seat that cannot hold it is refused. Linux needs kernel 5.19 or later, or a
  working `bubblewrap`. The built-in `critic` and `builder` leave this limit to your
  policy.
- On macOS, `lsof` and `security` stop working in their commands. A Copilot hire's commands
  also cannot open Unix sockets. If the Codex or Copilot you have installed cannot
  be held, the job does not start and peer says why.
- On Windows, a command cannot read your other running programs, but Windows lets it
  read the variables saved for your account. If you have any, run
  [`peer-setup windows`](../windows/support.md#saved-environment-variables) once to
  move them out of reach. peer checks before each turn, and refuses with that command
  if it finds one. With `web: on` there are no commands, and nothing is checked.
- **On Windows, `secrets: none` does not cover variables saved for the whole PC** or for
  its services. Every account on the PC can read those, and so can a command.
- What a seat reads still goes to its provider.

## Hidden credential files

peer hides credential files, with or without a role. The table below shows which
seats and systems were tested:

- SSH, AWS, Google Cloud, Azure, GitHub, Kubernetes, Docker and GnuPG folders
- `.netrc`, `.npmrc` and git's saved passwords
- npm's and pip's shared settings files beside the `node`, `python3` and `python`
  on your PATH, such as `etc/npmrc`, and `npm\etc\npmrc` under `%APPDATA%`
- Cargo's saved tokens, `.pypirc`, and pip's own settings files, for you and for
  the whole machine, such as `/etc/pip.conf`
- Keychains, keyrings and browser profiles
- The files Codex, Claude, Copilot and Gemini sign in with, and the copies that a
  Copilot job, or a Gemini job on Linux, makes while it runs

On Linux, Codex and Copilot can't open anything in `~/.claude`, `~/.copilot` or
`~/.gemini/antigravity-cli`, and they refuse a job in one of those folders.

If a variable such as `CODEX_HOME`, `KUBECONFIG` or `NPM_CONFIG_GLOBALCONFIG` moves one of these, peer
hides the place it names. Everything inside a hidden folder is hidden too.

Conda's `.condarc` files aren't on the list, and one can hold a channel token.
If yours does, add it under `also`.

If a job needs one of them, open it in `policy.yaml`. You can also hide more:

```yaml
hidden:
  open: [~/.npmrc]
  also: [~/work/keys]
```

- `open` takes one listed place, whole. peer prints a line at each launch while
  it is open.
- `also` takes any path that starts with `~/` or `/`, or on Windows with a drive such as
  `C:\`.
- A folder hidden inside the project can stop commands that read every folder,
  such as `go vet ./...`.
- Not every seat can keep a file hidden in a folder where the job may write. If `also`
  names something in a job's own folder, peer refuses the follow-up on every seat. Keep
  that file somewhere else.
- A hire can read every commit of its repository. If a commit on a branch or tag holds
  something `also` names, peer refuses the hire. For an ask that reads the project, it
  closes Git history instead.
- `hidden` can stand alone in the file or follow the seven limits.

| Seat | macOS | Linux | Windows |
|---|---|---|---|
| Codex | hidden | hidden | hidden |
| Claude | hidden | hidden | hidden |
| Copilot | hidden | hidden where `bwrap` works | hidden (asks only) |
| Gemini | hidden | hidden | hidden |

On Linux without `bubblewrap`, a Copilot ask runs with no sandbox. The files are then not
hidden from it, and peer says so on the screen and with the saved answer.

A seat that is not marked hidden refuses to start if you use `also`. So does, on
Windows, any seat except Claude whose version peer has not measured. There, Claude and
Gemini also refuse to start if a hidden path has a character their rules could misread,
such as `(`. On Linux, Gemini refuses one with a `*`. `peer help seats --why` shows what
holds on this machine.

This does not cover a credential kept somewhere else, a hard link to one, Git history
in an ask that may read `anything`, or on
Linux a file created after the peer started, or replaced while a Codex or Copilot
command is running. What a peer can read still goes to
its provider.

## Company settings for Codex on Linux

An administrator can limit Codex in `/etc/codex/requirements.toml`. peer's limits still
apply, and Codex adds the administrator's. These settings were tested with Codex 0.175.0
and 0.180.0:

| Setting | With peer |
|---|---|
| `deny_read` under `[permissions.filesystem]` | Works, with or without `allowed_approval_policies = ["never"]` |
| `allowed_sandbox_modes` with `read-only` and `workspace-write` | Works |
| `allowed_sandbox_modes` with `read-only` alone | Asks work, hires stop |
| `[allowed_permission_profiles]` | Every Codex job stops, because Codex drops peer's limits. Adding `peer` to the list doesn't help |

- A read list must leave `~/.local/share/peerrobots` open. peer puts the test files for
  its check there. It must also leave open the system's temporary folder and the job's
  own project, or Codex refuses to start.
- Patterns such as `**/.env` work in a read list.
- With the first two rows, Codex refuses the run without limits that peer compares with.
  peer then checks the limits without it, and says so with each answer and in `peer doctor`.
- If peer or Codex can't read the file, the job stops and names it.
- peer's limits don't cover MCP servers that an administrator adds in
  `/etc/codex/config.toml`. Codex starts them outside its sandbox, and peer doesn't warn.

## Refusals

A refusal happens before any issue, folder, worktree or model call.

| Code | Exit | Meaning |
|---|---|---|
| `role_over_policy` | 3 | The role allows more than `policy.yaml` does. |
| `role_limit_not_held` | 3 | The seat can go past a limit in the role. |
| `role_need_unmet` | 3 | The seat cannot do something the role needs. |
| `policy_limit_not_held` | 3 | The seat can go past a limit in `policy.yaml`, or cannot hide a file it lists. |
| `folder_hidden` | 3 | The job's folder is inside a hidden place. |
| `role_config_invalid` | 2 | A role or `policy.yaml` could not be read. |

A run keeps the role it started with. Editing the file does not change a peer
that is already working, and `peer nudge` checks the current policy again.
