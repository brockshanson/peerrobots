# Roles and policy

A role is a persona plus the most an agent may touch. peer runs a role only on an
agent that is held inside every limit, and refuses it anywhere else.
[How the sandbox works](sandbox.md) explains what holds each agent on each system.

```bash
peer role list
peer role check critic
peer ask codex "Is this migration safe?" --role critic
peer ask --voice codex:@critic --voice "claude:Database engineer" "Is this safe?"
peer hire codex "Fix the flaky test" --role builder
```

`peer role check` shows which agents run a role on this machine, and why the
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

Change `name:` to match the file. Saved roles require every setting except the limits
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

### Choose the model and effort

A role can name the model each agent uses, and the reasoning effort for Codex:

```yaml
model: {codex: gpt-6.1-terra, claude: opus}
effort: {codex: high}
```

Say which agent each one is for, because any agent can run the role. An agent that
isn't named uses its usual model. The first of these that names a model wins, and
the effort is chosen the same way:

1. The voice or the call: `--voice codex:@critic@<model>`, `--model`, `--effort`, or
   `model` and `effort` over MCP.
2. The role.
3. `PEER_MODEL_CODEX`, or the same name for another agent, and `PEER_EFFORT_CODEX`.
4. The model that peer picks.

- peer passes the name on as written and never swaps the model. If the agent doesn't have
  it, the job fails.
- Only Codex takes an effort. A role that names one for another agent does not load. A
  Gemini model's name includes its effort.
- peer prints a line when a role chose the model or effort.
- `policy.yaml` can [list the models and efforts allowed](#allow-only-some-models).
- An older peer refuses a role file with these keys.

### Limit reads

`read` has three values, from narrow to wide: `worktree`, `project` and
`anything`.

#### The project, the default for asks

An ask starts with `read: project` where the agent can hold it. You set nothing.
The agent can read the Git checkout that holds the current folder, with its
history, or the current folder itself when it is not in a Git checkout. It can
also read its own folder, what you attach, installed programs, and the
downloaded Go modules that the project's `go.sum` files list. It cannot change
the project or open other files of yours.

| Agent | Reads the project by default on |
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
  `.netrc`, `.git-credentials`, `.pypirc`, SSH keys with their usual names, Terraform
  state and variables (also as `.json`), key stores such as `.p12` and `.jks`, and the folders `.ssh`,
  `.aws`, `.gnupg`, `.kube` and `.azure`
- by name and content: `.npmrc`, `.yarnrc.yml`, `pip.conf`, `nuget.config`, `.pem`,
  `.der` and `.p8` files (as text or binary), and JSON files named like a credential, a secret
  or a service account, when they hold a key, password or token
- every `.key` file, unless it is a public key or a Keynote file

Another name for one of these files, made with a hard link, is closed as well. So
is a hard link to one of the [hidden files](#hidden-credential-files) in your home
folder.

**Git history that holds one is copied without it.** peer closes the `.git` folder
for an ask when Git's settings hold a password or token, when a file that looks like a
credential is staged or tracked, or when any commit on a branch or tag, or one that Git's
log of old positions still names, holds a `.env` file or a
[file that you hide](#hidden-credential-files). A Codex or Gemini ask then gets a copy of the history, and one line says so. The copy has every
commit, but no Git settings, and none of the contents of a file that ever had one of the
names above. For a staged file peer reads the staged text, so a key that you staged and then
deleted from the folder counts too. If Git LFS keeps the staged file, peer reads the copy in
its folder. In a partial clone, a file that Git hasn't downloaded closes the history as well,
and the line says how to download it. The copy goes by name alone, so it also leaves out a harmless `.pem` file. File
names and commit messages stay readable.

The copy is `history.git` in the ask's own folder, `.peerrobots/scratch/<id>/`. Only you
can open it, and peer deletes it when the turn ends. If peer is killed first, the next
ask that needs a copy deletes the old one, and you can delete it yourself at any time.
When peer can't make the copy, for example because the history is over 2 GB or takes more
than a minute, the ask runs without history and says why.

The history of a separate repository inside the project, such as a second clone or a
submodule with a `.env` file, stays closed, and peer says so.

**History that peer can't check stays closed.** That happens when `.git` holds over 64
MB of files that aren't Git's own objects, when Git refuses the folder, for example
because someone else owns it, when Git isn't installed, and when the `.git` file or
setting in the folder leads to a repository that doesn't list the folder as a checkout.
One line says so, and the ask runs without history. If it started in a subfolder of a
folder that Git refuses, it can read only that subfolder, and the line says that too. `git status` shows why Git refuses
a folder. If it works there, the link back is missing: run `git worktree repair` for a
linked worktree that you moved, or `git config core.worktree <folder>` for one made
with `--separate-git-dir` or a linked `.git`. A hire that is kept to its worktree doesn't
start in such a folder, for the same reason, until you run that command. An ask that starts inside a `.git` folder
or a bare repository gets no project.

**A repository that borrows from another needs your word.** `git clone --shared` and
`--reference` leave a checkout that reads some of its objects from another repository on
your computer. An unpacked archive can bring the same setting and name any repository of
yours, and Git records nothing that tells the two apart. So peer reads borrowed objects only
when they are inside the project, or when `hire_reads` in `policy.yaml` lists them:

```yaml
hire_reads: [~/work/main-repo/.git/objects]
```

Without that line, a hire that is kept to its worktree doesn't start, and an ask runs without
history. Both messages show the line to add. With it, a hire can use Git as usual, and a
Codex or Gemini ask gets a copy of the history. If the other repository borrows as well, list
that place too. A hire with `read: worktree` doesn't start there, because that limit keeps
borrowed objects closed. Nor does any hire whose borrowed objects are in a
[hidden folder](#hidden-credential-files). To stop borrowing instead, run `git repack -a`, then delete
`.git/objects/info/alternates`. Don't add `-d`: it can delete commits that no branch names.

Other unusual Git folders close the history and stop such a hire too, and `hire_reads` can't
open them: a link among Git's own files, such as `.git/objects`, or a borrowed path in
quotes. Links to shared hooks, and to the folders of Git LFS and git-annex, are fine.

peer cannot tell:

- when a secret sits in ordinary code or in a file with an ordinary name
- when a compressed key hides in a file that is built like a Keynote presentation
- when an old commit holds a key or password that is not in a `.env` file
- when Git still stores a file that was staged and never committed. `git gc --prune=now`
  removes such files
- when a password sits in `.git` in a file of over 8 MB, in the folder of Git LFS
  under a file that is no longer staged, in one of git-annex or an unfinished rebase, or in a
  file that isn't an address such as `https://user:password@example.com`
- when a checkout that a tool keeps inside `.git` holds a `.env` file
- when a file in `node_modules` is a hard link to a credential in your home folder
- when a file is added while the agent is working. The next turn closes it
- on Linux, when you save a closed file while a Codex or Copilot command is running
  ([why](sandbox.md#linux-and-wsl2)). Commands that start later cannot read it

To close more, list it under `hidden:`, by path or by a [pattern](#hide-files-by-a-pattern)
such as `"*.pem"`.

**When peer cannot open the project, the ask still runs** with only its own folder
and what you attach, and one line says why. This happens in your home folder or a
folder above it, inside a hidden place, and in a project with too many files to
check. On WSL, your Windows home folder and the folders above it count as a home folder too.

**To change it,** set `read: worktree` in `policy.yaml` for only the job's folder, or
`read: anything`. `policy.yaml` can hold that one line. With `read: anything`, peer tells
the ask where your project is and opens all of it:

- That includes files such as `.env`, and `.peerrobots`, which holds the questions and
  answers of other asks. The [hidden credential files](#hidden-credential-files) stay closed.
- `codex` can also open everything else that your account can read.
- `claude`, `copilot` and `gemini` have rules of their own, and peer adds only the project to
  them. This isn't a wall around the project: a link in it may lead `gemini` to a file
  outside, and a `gemini` command on macOS can open other files of yours.
- On Windows only `codex` can open the project. peer says so for the others.
- **A follow-up to such an ask still opens the whole project after you remove the line**,
  `.env` included. Set `read: project` to narrow it, or start a new ask.

A role can narrow the default, but `read: anything` in a role does not widen it, and
peer says so when a role of yours has that line. A role that says `read: project` is
refused where the agent cannot hold it.

**Where peer cannot limit the reads,** the ask can read files outside the project. It is still not shown the
project, and one line says both, so attach the files it needs. With `--at`, the ask
starts in a checkout of the project instead.

A hire works in its own worktree, so for a hire `project` means `worktree`.

#### The worktree and what builds need, the default for hires

You set nothing. A hire that nobody gave a `read` limit can open:

- its worktree and the repository's whole Git history
- installed programs, system files, and every folder on your `PATH`. For a Python
  environment on it, also its packages, but nothing else beside them. On Linux that
  includes all of `/opt` and `/usr/local`, so list anything private there under `hidden:`
- the toolchains and package caches of common build tools in your home folder, such as
  `~/.nvm`, `~/.rustup`, `~/.cargo/registry`, `~/.m2/repository` and `~/.cache/uv`
- `node_modules`, `.venv`, `venv` and `vendor/bundle` at the top of your checkout
- the objects that your repository [borrows from another](#the-project-the-default-for-asks),
  once `hire_reads` lists them
- some build tools' settings, such as `~/.m2/settings.xml` or `~/.cargo/config.toml`, only
  while peer knows every setting in the file and none looks like a sign-in

In these folders peer closes the files where pip, npm and conda keep a sign-in, such as
`pip.conf`, `npmrc` and `.condarc`, up to five folders down. It doesn't look inside
downloaded packages.

Everything else of yours is closed: other projects, documents, and the rest of your main
checkout, with its `.env` files and uncommitted work. A link in an open folder that leads
to a closed place stays closed. A command there sees "No such file" on Linux and
"Operation not permitted" on macOS.

**When a hire asks for a closed file,** its result names the path and the line that would
open it. The path comes from what the hire's commands printed, and a hire can print anything.
Open it only if the task needs it. Add the folder to `policy.yaml`, then continue the same
hire with `peer nudge <id>`:

```yaml
hire_reads: [~/work/shared-lib]
```

- `hire_reads` takes folders or files that start with `~/` or `/`, or on Windows with a
  drive such as `C:\`. The hire can read them and not change them.
- Inside them, peer closes only the [hidden credential files](#hidden-credential-files), the
  pip, npm and conda files above, and what you list under `hidden:`. **The hire can read
  anything else there, such as a `.env` file.** To close one, add its path under
  `hidden: also:`, such as `~/work/shared-lib/.env`.
- To open one of the pip, npm or conda files, name the file itself.
- peer says so when an entry opens nothing.
- It can stand alone in the file. `read: worktree` and `read: project` refuse it.
- To open everything your account can read, set `read: anything` in `policy.yaml` or in a
  role that you saved. In `policy.yaml` it also
  [opens more to asks](#the-project-the-default-for-asks).
  In a role that an agent wrote for one call it does not widen this, and peer says so.
- A follow-up reads what `policy.yaml` opens when it starts. A hire from before this limit
  existed keeps its open reads.
- `--unfenced` turns this off with the rest of the sandbox.

**What to know:**

- A credential that was committed once can still be read in the history, also when it was
  deleted since.
- peer does not search the package folders for secrets beyond the
  [hidden credential files](#hidden-credential-files).
- In an npm or yarn workspace, `node_modules` links to packages in your checkout, which is
  closed. Run `npm ci --offline` in the worktree, so that the links lead to its own copy.
  The hire's result says so when it happens.
- Build output such as `target`, `dist` or `build` in your checkout stays closed. The hire
  builds its own.
- Package caches can't be changed. `uv run`, `pnpm install` and Gradle write to theirs, so
  they need a cache inside the worktree. That was so before.
- On Linux and Windows, a `gemini` hire already ran in a sandbox that shows it less than
  this, and `hire_reads` opens nothing more for it.
- **One kind of hire can still read your other files:** a `gemini` hire on native Windows
  whose role has `web: on`, while `agy` is a version that peer wasn't measured on. The hire
  runs, and one line says so. A `read` limit that you set refuses it.

#### Only the job's folder

`read: worktree` keeps an agent to the job's own folder. File contents anywhere
else in your home folder, including the main checkout, cannot be opened.
For a hire it also closes the package caches and installed dependencies that are open by
default.

| Agent | Ask | Hire |
| --- | --- | --- |
| `claude` | macOS, Linux, Windows | macOS, Linux |
| `codex` | macOS, Linux, Windows | macOS, Linux, Windows |
| `gemini` | macOS, Linux, Windows | macOS, Linux, Windows |
| `copilot` | macOS, Linux, Windows | macOS, Linux |

Claude and Copilot cannot be hired on Windows. There, as on the other systems, peer tests
the limits on your computer, and a new version runs once it passes. One case is not
tested: Gemini with web search. It refuses the limit when its version is not the one peer
measured, and the refusal says which version you have and what to do.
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
- What an agent reads still goes to its provider.

### Search the web

`web: on` gives an agent its vendor's web search. `peer ask gemini "Which Go
version is newest?" --role researcher` uses the built-in role for it.

| Agent | Ask | Hire |
| --- | --- | --- |
| `claude` | macOS, Linux, Windows | macOS, Linux |
| `codex` | macOS, Linux, Windows | macOS, Linux |
| `gemini` | macOS, Linux, Windows | macOS, Linux, Windows |
| `copilot` | macOS, Linux, Windows | macOS, Linux |

- The vendor runs the search. The agent cannot open an address itself, and its
  commands stay offline.
- GitHub's free plan has no web search, so peer asks another agent to search for
  Copilot: Gemini if it is signed in and can search here, or else Codex. That
  agent gets only the question, in an empty folder, with the `researcher` role's
  limits. Copilot can search 5 times in a turn. Each search is an ask of its own:
  `peer result` shows it, and it counts toward your hourly limit. The answer says
  which agent searched and where the questions went. If neither agent can search,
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

`net` with a list lets the commands that an agent runs connect only to those
sites' servers, on port 443:

```yaml
net: [go.dev, proxy.golang.org]
```

| Agent | Ask | Hire |
| --- | --- | --- |
| `claude` | runs no commands | not tested, so refused |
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
- On Windows, commands reach the sites only from PowerShell, which both agents use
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
  only lets the role run on an agent where peer cannot enforce that.

**A role that names a site can send anything it can read to that site.** That
includes sites where anyone can post, such as `github.com`.

**peer checks the name a command connects to, not what it sends inside the
connection.** A server that several sites share, such as a content network's, can
serve the others to a command too. List a site only if you would accept that.

**A Codex job gets no tool servers (MCP).** Codex would run them outside its sandbox. peer
leaves out your own and turns off those that an administrator set up for the whole
computer. An administrator can force one to stay on. The job then runs, and a warning names
the server.

A role cannot be combined with `--unfenced`.

## Import an agent file

```bash
peer role import .claude/agents/code-fixer.md
peer role import .claude/agents/code-fixer.md --save
```

This reads a Claude Code or Copilot agent file and prints the role it would
make. Peer infers the limits from the agent’s tool list. Review the preview
before saving. An existing role or a built-in name cannot be replaced.

| The agent could | The role gets |
|---|---|
| edit files, or lists no tools | `write: worktree`, `ledger: write`, `needs: [worktree]` |
| not edit files | `write: scratch`, `ledger: none` |
| run commands | `needs: [commands]` as well |

Web access stays off. A note names whatever the role leaves out, such as the
model or an MCP tool. `--name` picks another name, and `--save` never replaces a
role. Codex agent files are not supported.

## Let an agent write a role

Pass up to eight definitions in `define_roles` to `peer_ask` or `peer_hire`.
Choose a role with `role`, or use a different one on each ask voice. In this
example the caller defines `tester` for one panel and also uses the built-in
`critic`. The caller must state all seven limits for each new role.

```json
{
  "voices": [{"seat": "codex", "role": "tester"}, {"seat": "claude", "role": "critic"}],
  "define_roles": [{
    "name": "tester",
    "description": "Tries to break a change.",
    "persona": "Look for the input nobody tried.",
    "needs": ["commands"],
    "limits": {"read": "anything", "write": "scratch", "web": "off", "net": "none",
               "services": "none", "ledger": "none", "secrets": "anything"}
  }],
  "request": "Is this parser safe?"
}
```

On the CLI, `--define-role` takes the contents of a role file. Use `--role`
or `--voice codex:@tester` to select it. A definition can also have `model` and `effort`,
[as in a file](#choose-the-model-and-effort). Choose a fresh name. Peer refuses a
definition that shadows a saved role or a built-in. A named site list goes
in a role file. MCP definitions take single words for each limit.

By default a one-call definition cannot turn on web search, the network or
local services. The [project](#limit-reads) and
[secrets](#keep-other-programs-secrets-out) rules for your agent still apply.
To set an explicit cap for every launch through a server, start it with an
absolute path to a file containing the seven limits.

```bash
peer mcp-serve --limits /path/to/limits.yaml
```

Use the seven top-level limit keys from `policy.yaml`. An incomplete file, or one with
`model`, `effort` or `hidden`, stops the server. Those three belong in `policy.yaml`,
which covers this server too. A caller’s limits also apply to a launch with no role. If
another peer started this server, the tighter limit applies for each key.
Two site lists allow the sites they have in common. Peer refuses a role that
exceeds the cap before starting an agent.

These limits travel in the environment. A process can clear those variables.
The operating system’s fence and the policy still apply. See
[ADR 0029](../adr/0029-agents-define-roles-within-their-callers-limits.md).

## Run a team

The lead asks for a named member. Peer checks the request against your team
file, starts the member and gives the lead the answer.

Put `<name>.yaml` in the `teams` folder, beside `roles`:

```yaml
name: ship-it
description: Builds a change and has it checked.
starts: 8
lead: {seat: claude, role: planner}
members:
  builder: {run: hire, seat: codex, role: builder}
  reviewer: {run: ask, seat: gemini, role: checker}
  judge: {run: ask, seat: claude, role: critic}
```

```bash
peer team check ship-it
peer team run ship-it "median() is wrong for even lists. Fix it, review it, judge it."
```

Write the `planner` and `checker` roles first. `builder` and `critic` are
built in. `peer team check` tests the roles for each agent without calling a
model. If any role cannot run, `team run` starts nobody.

Each lead turn and member attempt uses one of the 3 to 32 `starts`, including
failed turns. The final start is reserved for the lead. A second run has its
own budget. The lead can request a review by the label of a finished hire,
such as `builder#1`. Peer supplies the committed diff.

A member can have more permission than the lead because you assigned both
roles. The caller’s limits still cover every member. Review the result before
you use `peer hire land`. The team runs in the foreground. If interrupted, you
can read the individual records but cannot resume the team.

## Set a policy

`policy.yaml` in the config folder caps every ask, hire and nudge, with or
without a role:

```yaml
write: worktree
web: off
net: none
services: none
ledger: write
```

It leaves out `read` and `secrets`, so [asks](#the-project-the-default-for-asks),
[hires](#the-worktree-and-what-builds-need-the-default-for-hires) and
[other programs' secrets](#keep-other-programs-secrets-out) keep their defaults. Add either
to change it. A file can also state only those two, or one of them.

It can also hold [`hire_reads`](#the-worktree-and-what-builds-need-the-default-for-hires),
which adds folders to what a hire reads.

The built-in `critic` and `builder` run under this policy. To use `researcher`,
set `web: on`. That lets a role search the web and turns nothing on by itself.

`write: scratch` or `write: none` turns off every hire. If the file does not
load, peer starts nothing until it is fixed or removed. A `policy.yaml` saved in
`roles/` limits nothing; peer warns about it and goes on. Don't make `policy.yaml`
or a role file a link to a file that an agent can edit.

### Allow only some models

```yaml
model:
  codex: [gpt-6.1-terra, gpt-6.2-sol]
  claude: opus
effort:
  codex: [medium, high]
```

An agent with a list runs only with a model on it, whoever chose the model: the call, a
role, one an agent wrote, a variable or peer's default. That includes follow-ups,
`peer judge`, the judge of a hire's attempts, and the agent that searches for Copilot. peer
refuses anything else with `model_over_policy` and never picks another model for you. An
agent without a list may use any.

- Names must match exactly. `opus` doesn't allow a longer name for the same model,
  and `*` is not accepted.
- An effort list names each level it allows. `high` alone does not allow `medium`.
- When nobody names a model, Codex runs its newest Terra model, or its own first choice if
  there is none. Gemini runs the newest Hydrogen at medium effort, or else Helium. Claude runs
  `opus`, and Copilot chooses for itself. So the model can
  change. If the pick isn't on the list, peer refuses the job. Name a listed model in the role or in `PEER_MODEL_<AGENT>` to avoid that. `peer help seats` shows the lists.
- peer checks the name it passes to the agent. The provider decides what runs under that name.
- These lists can stand alone in the file.

### Keep other programs' secrets out

peer never passes your environment variables to an agent, except a short list of
ordinary ones, and Claude's own [sign-in token](../install.md#seat-notes) for Claude. With `secrets: none`, an agent runs only where its commands also cannot
read the variables of your other running programs. `peer role check <name>` shows
which agents hold it on this machine.

**On macOS, every Codex job, and every Copilot hire, starts with it,** because they
run in [peer's own sandbox](sandbox.md#macos). To turn that off, save this in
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

| Agent | macOS | Linux | Windows |
| --- | --- | --- | --- |
| `claude` | yes | yes | asks only |
| `codex` | yes | yes | yes, once your saved variables are moved |
| `gemini` | yes, but not an ask with `read: anything` | yes | yes, once your saved variables are moved |
| `copilot` | yes | yes | asks only |

- An agent that cannot hold it is refused. Linux needs kernel 5.19 or later, or a
  working `bubblewrap`. The built-in `critic` and `builder` leave this limit to your
  policy.
- On macOS, `lsof` and `security` stop working in their commands. A Copilot or Claude hire's
  commands also cannot open Unix sockets. If the Codex or Copilot you have installed cannot
  be held, the job does not start and peer says why.
- On Windows, a command cannot read your other running programs, but Windows lets it
  read the variables saved for your account. If you have any, run
  [`peer-setup windows`](../windows/support.md#saved-environment-variables) once to
  move them out of reach. peer checks before each turn, and refuses with that command
  if it finds one. With `web: on` there are no commands, and nothing is checked.
- **On Windows, `secrets: none` does not cover variables saved for the whole PC** or for
  its services. Every account on the PC can read those, and so can a command.
- What an agent reads still goes to its provider.

## Hidden credential files

peer hides credential files, with or without a role. The table below shows which
agents and systems were tested:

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

Conda's `.condarc` files aren't on the list, and one can hold a channel token. A hire can't
read yours by default. An ask on a system where peer can't limit reads can, so add it under
`also`.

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
- Not every agent can keep a file hidden in a folder where the job may write. If `also`
  names something in a job's own folder, peer refuses the follow-up on every agent. Keep
  that file somewhere else.
- A hire can read every commit of its repository. If a commit on a branch or tag holds
  something `also` names, peer refuses the hire. An ask that reads the project gets
  [a copy of the history without it](#the-project-the-default-for-asks), or no history.
- peer does not send what `also` names: it refuses it as an attachment, and refuses
  `--review` of a change to it.
- `hidden` can stand alone in the file or follow the seven limits.

### Hide files by a pattern

```yaml
read: project
hidden:
  also: ["*.pem", "~/work/**/secrets.*"]
```

`also` takes patterns on macOS, Linux and WSL2. They apply with every role; a role can't have
its own. Put quotes around them, because YAML reads a leading `*` in its own way.

| Pattern | Hides |
|---|---|
| `"*.pem"` | every file or folder with such a name, anywhere in the project |
| `"~/work/*/keys"` | `keys` in each folder directly inside `~/work` |
| `"~/work/**/*.pem"` | such a name at any depth inside `~/work` |

`*` stands for any text in a name, `?` for one character, and `**` alone between slashes
for folders at any depth. Letter case never matters, so `*.pem` also hides `KEY.PEM`. A
folder that matches is hidden with everything in it.

**peer looks for matching files before every turn.** No agent's sandbox can hold
a pattern itself, so a file that appears while the agent works stays open until the next
turn. A command that the agent runs can make such a file too.

peer refuses a pattern, or the job, where it would not hold:

| Where | What happens |
|---|---|
| Native Windows | `policy.yaml` does not load, so nothing starts. List whole paths, or use WSL2. |
| A name without a folder, in a job that can read outside the project | Refused. Add `read: project`, or start the pattern with a folder. |
| A matching file in `node_modules`, `.venv`, `venv` or `vendor/bundle` of your checkout, or in a `hire_reads` folder | That folder stays closed to a hire, and one line says so. The same goes for a Git repository there that holds one in its history. |
| A matching file in the job's own folder | The follow-up is refused, and names the file. |
| A matching file in Git: in any commit on a branch or tag, staged, in a submodule, or in a repository that yours borrows from (`git clone --shared` or `--reference`) | A hire is refused. An ask gets [a copy of the history without it](#the-project-the-default-for-asks), or no history. |
| `[ ]`, `{ }`, `!`, a backslash, or a letter outside plain ASCII beside a wildcard | `policy.yaml` does not load. Write one pattern for each ending. |
| `**` from your home folder or above, more than 200 matches, or more than 200,000 files to look through | `policy.yaml` does not load. Name a folder further down, or hide a whole folder. |

- A name without a folder covers the project. It doesn't cover installed programs, system
  folders, package caches or downloaded Go modules, which stay readable.
- A pattern with a folder also finds files through links to other folders.
- A second name for a matching file, made with a hard link inside the project, is closed too.
- A submodule's own history is checked only against names without a folder.
- If a file really has a name such as `notes [old]*.txt`, the entry means that file.

| Agent | macOS | Linux | Windows |
|---|---|---|---|
| Codex | hidden | hidden | hidden |
| Claude | hidden | hidden | hidden (asks only) |
| Copilot | hidden | hidden where `bwrap` works | hidden (asks only) |
| Gemini | hidden | hidden | hidden |

[Without `bubblewrap`](sandbox.md#linux-and-wsl2), a Copilot ask doesn't start.

An agent that is not marked hidden refuses to start if you use `also`. So does, on
Windows, Gemini with web search when peer has not measured its version. There, Claude and
Gemini also refuse to start if a hidden path has a character their rules could misread,
such as `(`. On Linux, Gemini refuses one with a `*`. `peer help seats --why` shows what
holds on this machine.

This does not cover a credential kept somewhere else, a hard link to one, Git history
in an ask that may read `anything`, or on
Linux a file created after the peer started, or replaced while a Codex or Copilot
command is running. What a peer can read still goes to
its provider.

## Check access before and after a job

`peer access` answers what a job may read, change and reach. It calls no model,
starts no job and changes no role or policy. Agents get the same answers from the MCP tool
`peer_access`, and scripts from `--json`
([`schemas/peer-access.v1.json`](../../schemas/peer-access.v1.json)).

```sh
peer access explain hire codex --role builder   # before: allowed values, who set them, what is enforced
peer access check my-role.md                    # every mistake with its fix, and what would change
peer access audit --wider-than policy           # past jobs that could do more than policy.yaml allows
peer access settings                            # every setting, its values and what it means
```

For a hire, `explain` also lists the folders outside its worktree that it could read, as
this computer has them now, with your `hire_reads`. It lists none for Gemini where agy's
own sandbox runs the hire, because peer opens none there.

`audit` gives the most that any turn of a job was allowed, follow-ups included. It says
`unknown` for a record that came with the project or that a newer peer saved.

Inside a job that peer started, `peer access` counts the entries of `hidden` instead of
naming them.

`explain` makes the checks that a real launch makes. It doesn't test sign-in, quota
or the sandbox itself.

`check` compares a draft with the saved file. If the draft lets agents do more, or
changes `policy.yaml` at all, `apply.by` is `person`: an agent should show you the
changes and leave the saving to you. peer can't stop an agent that runs outside a
sandbox from writing the file.

`audit` reads this project's saved jobs. "Allowed more" means a job could do more than the
policy or role you named. "Not enforced" means that it was given no more, but nothing on
that computer kept it there. Jobs from before peer saved these values are counted as too old
to tell. `started by` is a job, an app over MCP, or not recorded: peer can't tell you from
an agent that uses your terminal.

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
| `enabled = true` under `[permissions.network]` | Jobs without `sites` stop, because Codex would open the network to their commands |
| `allow_upstream_proxy = false` in any network table | Jobs with `sites` stop, because Codex would then connect past the proxy that holds them to their sites |
| `image_generation = true` under `[features]`, or in a table that peer doesn't know | Every Codex job stops, because that tool runs outside peer's limits |
| `allowed_web_search_modes` without the mode a job needs | That job stops |

- A read list must leave `~/.local/share/peerrobots` open. peer puts the test files for
  its check there. It must also leave open the system's temporary folder and the job's
  own project, or Codex refuses to start.
- Patterns such as `**/.env` work in a read list.
- With the first two rows, Codex refuses the run without limits that peer compares with.
  peer then checks the limits without it, and says so with each answer and in `peer doctor`.
- If peer or Codex can't read the file, the job stops and names it.
- `/etc/codex/managed_config.toml` counts too: a job with web search off stops when that
  file turns it on. peer reads both files as TOML, so it doesn't matter how a setting is
  written. A file that isn't valid TOML stops the job.
- peer checks these files before each job. It doesn't notice one that appears in the
  moment between its check and Codex's start.
- peer turns off the MCP servers that an administrator adds in `/etc/codex/config.toml`.
  If one stays on, Codex starts it outside its sandbox, and a warning names it.

## Refusals

A refusal happens before any issue, folder, worktree or model call. It says what whoever
asked can change (`fix`) and what only you can allow (`ask_person`). `peer ask --json` has
both as fields of `error`, with `setting` and, where the role would run elsewhere,
`runs_on`.

| Code | Exit | Meaning |
|---|---|---|
| `role_over_policy` | 3 | The role allows more than `policy.yaml` does. |
| `role_limit_not_held` | 3 | The agent can go past a limit in the role. |
| `role_need_unmet` | 3 | The agent cannot do something the role needs. |
| `role_over_caller` | 3 | The role allows more than whoever started this launch was held to. |
| `caller_limit_not_held` | 3 | The agent can go past a limit of whoever started this launch. |
| `policy_limit_not_held` | 3 | The agent can go past a limit in `policy.yaml`, or cannot hide a file it lists. |
| `folder_hidden` | 3 | The job's folder is inside a hidden place. |
| `model_over_policy` | 3 | `policy.yaml` does not list the model or effort. |
| `role_config_invalid` | 2 | A role or `policy.yaml` could not be read. |

A run keeps the role it started with. Editing the file does not change a peer
that is already working, and `peer nudge` checks the current policy again.
