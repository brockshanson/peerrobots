# 0022. A role turns on web search, and only search

## Context

A researcher needs the web. Every seat ran with its vendor's web tools left
out, and `web: on` in a role meant only that peer did not check. A page reader
is a second way out of the fence: it opens an address the peer chose, and that
address can carry whatever the peer has read.

## Decision

**`web: on` means search that the vendor runs, and nothing else.** Commands keep
no network.

- Codex gets `web_search="cached"`, which OpenAI documents as answered from its
  index. The apps server stays off, because it is a second way to the web.
- Claude gets `WebSearch` in its closed tool list and in the allowed
  permissions. `WebFetch` stays out. Claude's reported tool list must match
  before peer reads its answer.
- Gemini gets `search_web` in the custom agent's tool list. `read_url_content`
  stays out: agy also opens a granted site to commands in its shell sandbox.
- Copilot asks peer, which asks another seat. Its own page reader connects from
  this computer, and its search is a tool of GitHub's server, which offered none
  (see below).

**Copilot searches through Gemini, or else Codex.** peer adds one tool,
`web_search`, which takes a question. The seat that answers runs the
`researcher` role in an empty folder and gets nothing but the question. It is
recorded as an ask of its own, marked as read. Claude is left out for now. A
turn has five searches of up to four minutes each. The result names the seat and
the company that got the questions, and the answer reaches Copilot marked as
text from the web that is not to be obeyed.

Copilot's sandbox refuses every tool server while its network is off, so peer
serves the tool inside its own proxy under a made-up name, the only one the
sandbox lets through. A hire's commands can reach that name too. They get
nothing from it without a password that only Copilot's own process can read. A
macOS hire with `secrets: none` runs inside peer's fence instead, which opens
the search port to Copilot's own process and to no command. Peer deletes the
file that holds the password as soon as Copilot has read it. A local program
over stdio was tried and rejected: it runs in the same sandbox as the commands,
so it has no way to peer that they lack.

**On Windows, a Copilot ask connects to peer's search port directly.** Copilot's
sandbox there needs the local network open to use any proxy, or it starts no
command at all, and its file search is one. So the network stays off for commands,
and `sandboxMcpServers: false` exempts tool servers. Peer's is the only one, since
Copilot ignores the servers a folder names until the folder is trusted. An ask has
no shell that could try the port, and hires stay refused.

MEASURED 2026-12-24 on Windows 11, Copilot 1.0.121. With a scripted model, an ask
searched through peer and could not read a file outside its folder. It started
neither of the servers its project named, even when the user's own settings trust
the folder; Copilot's `--trust-folder` flag, which peer never passes, started
both. A signed-in ask then searched through Gemini and answered with a source. On
macOS, with tool servers left in the sandbox, Copilot did not offer the tool.

**Only a role turns it on.** `web: on` in `policy.yaml` is a cap, like every
other word there. A role that says `web: on` is refused on a seat that cannot
search, so a researcher never quietly answers from memory.

**Search with `read: anything` or `secrets: anything` is refused** unless
`policy.yaml` states both words. A query leaves the model call, and a peer that
can open any file, or read another program's environment, can put it in one.

**On macOS, a Codex search runs inside peer's own fence** (ADR 0024). Codex's
own sandbox there lets a command read other programs' environments, so it could
not hold `secrets: none`. Behind peer's fence it can, and Codex keeps its shell,
its files and its hires.

**On Windows, Codex searches with `features.shell_tool=false`.** A command under
its sandbox there can read the variables saved for the account, which Windows
keeps in the registry, until `peer-setup windows` has moved them (ADR 0023). A
search does not wait for that: it takes the shell away. Without one Codex cannot open
text files either, so attachments and hires are refused.

peer can put the text of attached files in the prompt for a seat like that. Each
file ends at a line with its own hash, which its text cannot contain, so it
cannot pretend to end early. An image stays a file for the image viewer. No seat
uses this yet: it waits for a run on Windows.

**On Windows, Gemini searches without `run_command`,** for the same reason. It
keeps its file tools, so attached files still work.

The row records that search was on. A detached worker, a redispatch and a nudge
set it again, and stop if they cannot. Every launch first clears what an
earlier one turned on, so a driver that is used twice carries nothing over.

## Consequences

- MEASURED 2026-12-24 on macOS, one ask per seat with the built-in `researcher`
  role: Codex 0.175.0, agy 1.6.4 and Claude Code 2.1.357 each found the newest
  Go release with its address. A direct `curl` from the shell failed on Codex
  and Gemini. Claude has no shell. Codex still had its shell in that run.
- MEASURED 2026-12-24 on macOS, Codex 0.175.0, against a scripted local model:
  the same call ran a command with the shell on. With it off the command tool
  did not exist, and an agent that Codex spawned was not offered it.
- MEASURED 2026-12-24 the same way, with a writable folder and the shell off:
  `apply_patch` made a file, and no tool on offer opened a text file.
- MEASURED 2026-12-24 on macOS, Codex 0.175.0, against a scripted local model,
  with the shell off and reads limited: a prompt of 900,000 characters arrived
  whole through stdin, and one of 1,200,000 was refused with a limit of
  1,048,576. The image viewer opened an image in the job's folder. It refused
  one outside the folder, by path and through a link.
- MEASURED 2026-12-24 on macOS, Codex 0.175.0, against a scripted local model,
  behind peer's fence with reads limited, for an ask and a hire: Codex was
  offered search, and a command read a file in the job's folder. It was refused a
  file outside, the sign-in, the process list and the network. The image viewer
  opened an image inside and refused one outside
  (`TestASearchingAskKeepsItsShellInsideTheFence`).
- MEASURED 2026-12-24 on macOS with a signed-in Codex 0.175.0: an ask read an
  attached file with a command, failed to open a site with `curl`, and found the
  newest Go release. A hire searched, then edited two files in its worktree.
- MEASURED 2026-12-24 on Linux, one ask per seat: Codex 0.154.0, Claude Code
  2.1.339 and agy 1.6.4 found the same release, and `curl` failed on Codex and
  Gemini.
- MEASURED 2026-12-24 on macOS, a signed-in Copilot 1.0.121 with its model
  requests blocked: asked for `web_search` alone, GitHub's server returned no
  tools. Asked for everything it returned 158, and no web search.
- MEASURED 2026-12-24 on macOS and Linux, Copilot 1.0.121 with a scripted model,
  one ask and one hire each: both were offered the tool and got its answer. The
  hire's commands could not read the password, reach a port on this computer or
  open a site, and the made-up name answered 401. No GitHub model was called.
- MEASURED 2026-12-24 on Windows 11, one ask per seat with `researcher`: Codex
  0.177.3 and agy 1.6.4 found the newest Go release and its date on go.dev.
  Claude found the release in news articles only. None had a tool that runs
  commands. Codex and Claude were refused a file outside their folder. Gemini
  did not try. agy refused that read from a scripted model.
- MEASURED 2026-12-24 on Windows 11, against a scripted local model: with search
  on, forced calls to the command tools of Codex and agy came back as unknown,
  and Codex's script tool offered no way to run one. A command run with the shell
  on read a planted variable from `HKCU\Environment` under both.
- MEASURED 2026-12-24 on Windows 11, one Gemini hire with `web: on`: without
  `run_command` it still searched, read a file in its worktree, made a new one
  and changed the first. It could not run tests.
- That a cached search cannot be steered to an address was not measured. It
  rests on OpenAI's documentation.
- What a peer reads in its own folder can still go into a query.
