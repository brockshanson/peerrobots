# peer

`peer` gets you a second opinion from another vendor's coding agent, or from
several at once. Run it yourself, or let the agent you're working in run it. It works
with Codex, Claude, Gemini and GitHub Copilot.

- **Ask one agent, or a panel.** Each answers without seeing the others, so you
  can see where they agree and where they don't.
- **Hire one to write code.** It works in its own Git worktree, and nothing
  reaches your branch until you approve a preview.
- **Check what happened.** Every run is saved with the model that answered, the
  tokens it used and the limits it ran under.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="demos/out/hero-dark.gif">
  <source media="(prefers-color-scheme: light)" srcset="demos/out/hero-light.gif">
  <img src="demos/out/hero-light.gif" width="960" alt="A Claude Code session asks Codex to review cart.go through peer ask. Codex finds two bugs. Later, peer status lists the review and peer result shows it again.">
</picture>

## Quick start

peer uses the agents you already have installed and signed in. You need at least one of
Codex (`codex`), Claude Code (`claude`), Google Antigravity (`agy`, called `gemini` in
peer) or GitHub Copilot (`copilot`).

1. **Install peer** on macOS, Linux or WSL2:

   ```sh
   curl -fsSLO https://github.com/brockshanson/peerrobots/releases/download/v1.1.0/install.sh
   bash install.sh
   export PATH="$HOME/.local/bin:$PATH"
   ```

   Add the last line to your shell profile to keep `peer` on your `PATH`.

2. **Set up the sandbox.** peer uses your system's sandbox to limit what an agent can
   read and change.

   - **macOS:** peer uses Seatbelt, which is built in. There's nothing to install.
   - **Linux and WSL2:** peer uses `bubblewrap`, and `claude` also needs `socat`. On
     Ubuntu and Debian, run `peer-setup ubuntu`. It installs both and adds the AppArmor
     permission that newer Ubuntu versions require, and it asks first. On other
     distributions, install the two packages yourself.
   - **Windows:** use WSL2. Native Windows isn't supported in v1.1.0.

3. **Check that you're ready.** `peer doctor` finds your agents, looks for their sign-ins,
   and checks that the sandbox blocks what it should. It prints the fix for anything
   that isn't ready. It makes no model call and can take two minutes.

   ```sh
   peer doctor
   ```

4. **Ask for a code review.** You choose the agent, the question and the commits.
   `--review` takes a Git revision and sends the agent everything committed since then,
   as a diff and the full changed files. The agent can also open the rest of your
   project to see how that code is used. It can't change your files.

   What an agent reads goes to its vendor and counts toward your usage there. peer
   saves an unredacted record of each run in `.peerrobots/`, inside your project.

   For example, this asks Codex to review your last commit:

   ```sh
   peer ask codex "Review this change for bugs. Two findings maximum." --review HEAD~1
   ```

   Replace `codex` with any agent you have.

   List several agents to ask them all at once. Here, Codex and Claude each review your
   last commit without seeing the other's answer:

   ```sh
   peer ask codex,claude "List the two worst bugs in this change with their line numbers. Plain text, under ten words each." --review HEAD~1
   ```

   ```
   panel  2 voices                                             done  7gh4bw

   codex  gpt-6.1-terra  45s                                   done  rw94sw
   ────────────────────────────────────────────────────────────────────────
   Lines 12–13: Failed calls return success without retrying.
   Lines 12–19: Successful calls repeat, then report failure.
   ────────────────────────────────────────────────────────────────────────

   claude  claude-opus-5-5, asked opus  33s                    done  natg0y
   ────────────────────────────────────────────────────────────────────────
   1. retry.go:12–13: returns nil on error, retries on success.
   2. retry.go:11: `<=` makes attempts+1 calls (off-by-one).
   ────────────────────────────────────────────────────────────────────────

   total  123,667 tokens  $0.0523 list
   again  peer result 7gh4bw
   ```

   Both agents found the bug on line 12. Claude also found one on line 11 that Codex
   didn't list. To continue with one of them, use the id beside its name:

   ```sh
   peer nudge natg0y "Show me the fix for line 11."
   ```

   `list` is what the tokens would cost at the public price, not a charge.

## Ask

`peer ask` starts an agent with your question as its prompt and
[limits on what it can touch](#what-a-seat-can-touch). The agent reads the code it
needs, answers and exits. peer prints the answer and saves it.

```sh
peer ask codex "Is the lock in cache.go held across the callback?"
```

The agent gets your question and what you attach, not your current conversation. To
send more than the question:

| Add | To send |
|---|---|
| `--attach cache.go` | a copy of one file |
| `--review main` | the diff of your branch since `main`, and the files it changed |
| `--context design.md` | notes or a spec, as part of the question |

**To ask a panel,** list several agents. With `--synthesize`, one more agent combines the
answers and keeps the points they disagree on:

```sh
peer ask codex,gemini "Which of these designs fails first?" --context design.md --synthesize claude
```

**To choose a model** when you ask one agent, add `--model`, such as
`--model gpt-5.6-luna` for `codex`. `peer help seats` lists the defaults.

Every answer has an id, which you can use to continue the session or read the answer
again:

```sh
peer nudge <id> "What if the callback panics?"
peer result <id>
peer status --all    # list every run, with its id
```

Not sure about an answer? `peer judge <id>` asks another agent to check it. You get a
verdict (accept, revise or reject) and the reasons.

After a panel, use the id beside one agent's name to continue with that agent.
`peer result <id> --overview` shows which agents answered without opening the answers.
[More you can do from a terminal](docs/guides/standalone.md)

## Hire

`peer hire` gives an agent a coding task to finish on its own. peer creates a branch
and a Git worktree from your last commit. The agent edits files and runs commands
there, and peer commits the result to that branch. Your own checkout stays as it is
until you land the work.

```sh
peer hire codex "Fix the failing retry test. Change nothing else."
peer hire land <id>  # read the changes, then answer y to add them to your branch
```

Nothing is pushed. `peer hire land` needs a terminal; a script uses `--preview`, then
`--apply <preview-id>`.

To compare attempts, add `--voices 3`. Three copies do the same task at the same time in
separate worktrees, under one id. To compare agents instead, name them:
`peer hire codex,gemini "<brief>"` gives each of them the same task. A judge then reads
their code changes and suggests one. The judge is Claude unless you choose another agent
with `--judge codex`, `--judge gemini` or `--judge copilot`. The judge's provider receives
the code changes. It can be wrong, so read the changes before you land one.
`peer hire land <id>` shows the suggested attempt and lists the others; add
`--voice <attempt>` to see and land another.

Hires need Git 2.40 or newer. A `claude` hire needs a [sign-in token](docs/install.md#seat-notes).

A [team](docs/reference/roles.md#run-a-team) can assign the build, review and
judgment to different roles. Check the team with `peer team check <name>`
before spending any starts. You still decide whether to land the change.

## Use it from your agent

Any agent that can run shell commands can run `peer` for you. peer also has an
integration for each of these apps. Their setup steps can change in any release:

| App | What it adds | How you ask |
|---|---|---|
| [Claude Code](docs/guides/claude-code.md) | slash commands and MCP tools | `/peer:ask codex "Is this retry loop safe?"` |
| [Codex](docs/guides/codex.md) | a skill | "Ask Claude for a second opinion on `retry.go`." |
| [Claude Desktop](docs/guides/claude-desktop.md) | MCP tools | "Ask Codex for a second opinion on this plan." |

If your agent runs commands in its own sandbox, it may need your approval to run
`peer`. For scripts, `--json` prints a [stable format](docs/reference/json-output.md).

## Seats

A seat is an agent that peer can run. peer starts the vendor's own CLI, as you
installed it, with the account you signed in to there. It never reads an API key.

| Seat | Agent | Ask | Hire |
|---|---|---|---|
| `codex` | OpenAI Codex | yes | yes |
| `claude` | Anthropic Claude Code | yes | macOS and Linux |
| `gemini` | Google Antigravity (`agy`) | yes | yes |
| `copilot` | GitHub Copilot | yes | yes |

[Notes on each agent](docs/install.md#seat-notes)

## What a seat can touch

| Job | Can read | Can write | Can connect to |
|---|---|---|---|
| Ask | your project | a scratch folder | its vendor |
| Hire: `gemini` | its worktree and Git history | its worktree | its vendor |
| Hire: `codex`, `claude`, `copilot` | its worktree, Git history, installed programs and [package caches](docs/reference/roles.md#the-worktree-and-what-builds-need-the-default-for-hires) | its worktree | its vendor |

peer writes these limits as sandbox and permission rules before the agent starts.
Commands that an agent runs are held by Seatbelt on macOS and `bubblewrap` on Linux.
In an ask, `claude` gets tools for reading files and no shell. `peer help seats --why`
shows what is enforced for each agent on your computer.

- **Credentials in your home folder:** the rules deny a built-in list of paths,
  including `~/.ssh`, `~/.aws`, `~/.netrc`, keychains and browser profiles. You can
  change [the list](docs/reference/roles.md#hidden-credential-files) in `policy.yaml`.
- **Credentials in your project:** before each ask, peer looks for files such as
  `.env`, private keys and an `.npmrc` with a token, and denies those too. It can't
  spot a password in ordinary code. A hire can read any file you have committed.
- **Environment variables:** the agent starts with a short allowlist, so tokens you
  exported in your shell aren't passed on. Claude can get its own
  [sign-in token](docs/install.md#seat-notes), and no other agent's jobs do.
- **Nothing is redacted:** the local record of every run in `.peerrobots/` can hold
  prompts, code and credentials. peer adds a `.gitignore` there. Never commit
  `.peerrobots/` or attach it to an issue.

**By default, a hire can read its worktree, the Git history, your installed programs, package caches and the project's installed dependencies.**
[Which folders that is](docs/reference/roles.md#the-worktree-and-what-builds-need-the-default-for-hires).
To keep every seat to its own folder, save this as `policy.yaml`:

```yaml
read: worktree
```

It goes in `~/Library/Application Support/peerrobots/` on macOS, or
`~/.config/peerrobots/` on Linux and WSL2. Asks then see only what you attach.

To let a seat search the web, add `--role researcher`. Because a search can send out
anything the agent has read, that role also sees only what you attach.

[Roles and policy](docs/reference/roles.md) covers writing your own roles, reaching
sites you name, and how each limit works on each system.
[Provider data retention](docs/reference/provider-data-retention.md) covers what each
vendor keeps.

## Install options

`install.sh` puts `peer` and `peer-setup` in `~/.local/bin`. It checks the download
against the release's checksums, and their signature if you have `ssh-keygen`.

- [Install from downloaded files](docs/install.md)
- [Verify a download yourself](docs/verify-a-download.md)
- [Remove peer](docs/uninstall.md)

<details>
<summary>Build from source</summary>

You need Go 1.26 or newer and git.

```sh
git clone https://github.com/brockshanson/peerrobots.git peer
cd peer
git checkout v1.1.0
export PATH="$HOME/.local/bin:$PATH"
make install
peer version
```

Expected receipt (the commit, platform and Go version vary):

```
peer install: installed /home/you/.local/bin/peer and /home/you/.local/bin/peer-setup (v1.1.0, <release commit>)
peer v1.1.0 (<release commit>, clean) <os>/<arch> go<version>
```

</details>

## More

- [Track hires in a shared Beads issue ledger](docs/guides/tracked-work.md)
- [What is stable and what is experimental](docs/reference/capabilities.md)
- [What peer defends against, what it doesn't, and the test for each](docs/reference/threat-model.md)
- [Report a security problem](SECURITY.md)
- [Development and tests](TESTING.md) and
  [release builds](docs/reference/build-and-release.md)

## License

Copyright (c) 2026 Brock Hanson. Released under the MIT license; see [LICENSE](LICENSE).
