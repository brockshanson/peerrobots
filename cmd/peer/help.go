// Short verb help is in default_help.go; "peer help seats" is computed.
package main

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"sort"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

type helpGroup struct {
	Title string
	Names []string
}

const (
	topicsTitle = "TOPICS"
	hiddenTitle = ""
)

var helpGroups = []helpGroup{
	{"ASK", []string{"ask", "nudge", "judge", "result", "ack"}},
	{"HIRE", []string{"hire", "reap", "promote"}},
	{"WATCH", []string{"status", "wait", "watch", "events", "receipt", "ledger"}},
	{"SETUP", []string{"doctor", "seat", "role", accessVerb, "team", "trust", "install", "completion", "version"}},
	{"INTERNAL", []string{"mcp-serve", "bridge", "plugin", "harness"}},
	{topicsTitle, []string{"seats", "fences", "envelopes", "lifecycle", "exit-codes"}},
	{hiddenTitle, []string{"help"}},
}

type helpTopic struct {
	Summary string
	Body    string
	Compute func(w io.Writer, why bool) error
}

var helpTopics = map[string]helpTopic{
	"doctor":     {Summary: "check installed CLIs and sign-in", Body: doctorUsage},
	"exit-codes": {Summary: "what each exit code means", Compute: helpExitCodes},
	"ask": {
		Summary: "ask an agent a question",
		Body: `usage: peer ask <agent> "<request>" [flags]
       peer ask <agent>,<agent> "<request>" [flags]
       peer ask --voice <agent>[:<persona>] --voice <agent>:@<role> "<request>"
       peer ask kill <id> [--json] [--confirm-stranded]

Agents: codex, gemini, claude, copilot. gemini runs Antigravity, so agy works too.

An agent gets the request and the files you attach. It does not inherit your
conversation, shell, environment or open files, so write a self-contained
request with exact paths. What an agent can read by itself differs by agent:
peer help seats.

REQUEST
  "<request>"       the request, as one quoted argument
  -                 read it from stdin
  --brief-file <path>
                    read it from a UTF-8 file. For a name starting with -, use
                    --brief-file=<path>
  --                end of flags; needed before a request starting with -
  --context <path>  shared material for every agent, from any folder. UTF-8. The
                    whole request must fit in 112 KiB. The request itself may be
                    left out when this file holds the question
  --answer-format <path>
                    an outline every agent follows, at most 16 KiB

ATTACHMENTS
  --attach <path>   copy in a file from this project; repeatable. At most 64
                    files, 1 MiB each, 8 MiB in total. Folders and links that
                    leave the project are refused
  --review <rev>    attach the diff for A..B or A...B, and the changed files. A
                    single ref means <ref>...HEAD. Shares the limits above.
                    Deleted and binary files appear only in the diff
  --review-diff-only
                    with --review: attach only the diff

MODEL
  --model <name>    order: this flag, $PEER_MODEL_<SEAT>, the default
  --effort <level>  codex only. Order: this flag, $PEER_EFFORT_CODEX, xhigh.
                    Accepted levels depend on the model

WHAT IT MAY DO
  --role <name>     give the agent a role: a persona, and what it may read,
                    write and reach. The ask is refused if the agent can do
                    more than the role allows. Applies to every agent; with
                    --voice, name it on each voice instead. See
                    peer help role --long
  --define-role="<role file text>"
                    a role for this ask only, named by --role or --voice
  --at <commit-ish> run in a temporary checkout of this commit, removed
                    afterwards. One agent only
  --unfenced --confirm-unfenced
                    run an agent whose write limit is not enforced. Without both
                    flags the ask is refused with fence_unenforced. A Claude,
                    Gemini or Copilot version that peer can't test here
                    needs no flag: it runs with a warning.
                    MCP calls never pass them

WAITING
  --detach          print the id and return. Wait with "peer wait <id>", then
                    read with "peer result <id>". A panel returns the parent id
  --timeout <duration>
                    stop waiting after this long, such as 90s or 10m. Exits 6,
                    and the ask keeps running. $PEER_ASK_TIMEOUT sets a default,
                    $PEER_ASK_TIMEOUT_<SEAT> one for a single agent
  --idempotency-key <key>
                    with --json: repeating the same call with the same key
                    returns the first result and spends nothing. A different
                    call with that key is refused. 1 to 128 bytes. Not with --at
                    or --synthesize

PANEL
  --seats <list>    ask several agents, in this order
  --voice <agent>[:<persona>][@<model>]
  --voice <agent>:@<role>[@<model>]
                    one voice; repeat for 2 to 64. The same agent may appear
                    twice with different personas. :@ names a role
  --voice-file <path>[:<label>]
                    add an answer you already have, at most 1 MiB. Recorded as
                    external_file with its SHA-256
  --synthesize <agent>[@<model>]
                    one more ask that combines the answers and keeps minority
                    positions. Needs two answers from agents. Not with --detach
                    or --timeout
  --synthesis-brief <path>
                    replace the default instruction for --synthesize

  Exits 0 when any voice answered, 6 while one is running, 4 when all failed,
  3 when all were refused.

OUTPUT
  --findings        ask for a findings list; read it with
                    "peer result <id> --findings"
  --json            one JSON object. A panel has voices[], each with its result,
                    and a total. list_equivalent_micros is a list price, not a
                    charge
  -h, --help        show this message

FILES
  Every ask gets its own folder, .peerrobots/scratch/<id>/. It is never deleted.
  For Gemini in a project inside a macOS temporary folder, it is under
  ~/.peerrobots/temporary/ instead.
  A write-capable agent whose write limit is enforced writes its answer to a file
  there; if that file is missing or empty the ask fails with
  harvest_output_missing. For other agents the answer is the CLI's own output.
  Answers are saved under .peerrobots/envelopes/<id>/.

STOPPING A DETACHED ASK
  Run "peer ask kill <id>" on the worker's host. A stale lease prevents
  signalling. Check the outcome with "peer status <id> --json". If the process
  cannot be found, "peer ask kill <id> --confirm-stranded" closes the record
  without signalling anything.

EXAMPLES
  peer ask codex "Is the lock in cache.go held across the callback?"
  peer ask codex "Review this change for regressions." --review HEAD~1
  peer ask codex,gemini "Which of these two designs fails first?" --context d.md
  id=$(peer ask codex "..." --detach) && peer wait "$id" --timeout 10m
`,
	},
	"hire": {
		Summary: "have an agent work in its own worktree",
		Body: `usage: peer hire <agent> "<brief>" [--voices <n>] [--judge <agent>[@<model>]]
       peer hire <agent>[@<model>],<agent>[@<model>] "<brief>" [--judge ...]
                 [--detach] [--model <name>] [--effort <level>]
                 [--base-ref <ref>] [--role <name>] [--actor <name>]
                 [--parent <bead-id>] [--dev-build]
                 [--unfenced --confirm-unfenced]
       peer hire harvest <id> [--json]
                 [--diff-voice <id> [--max-bytes <n>] [--offset <n>]]
       peer hire land <id> [--voice <id>] [--keep-worktree]
       peer hire land <id> [--voice <id>] [--keep-worktree] --preview [--json]
       peer hire land <id> --apply <preview-id> [--json]
       peer hire kill <id> [--remove-worktrees] [--json] [--dev-build]
       peer hire finish <id> [--dev-build]
       peer hire redispatch <id> [--json] [--dev-build]
       peer hire reap [--dry-run] [--force] [--json]
       peer hire --planned --json [flags] <agent> [--] "<brief>"

Agents: HIRE_SEATS. gemini runs Antigravity, so agy works too.
A Claude hire needs a token: run claude setup-token, then set
CLAUDE_CODE_OAUTH_TOKEN to what it prints. On Windows, use codex or gemini.

The agent works on a copy of your repository in its own folder and branch. Two
commands do the whole job: this one starts it, and peer hire land <id> shows you
the changes and asks before it puts them on your branch.

A hire is local: peer keeps its own record and needs no issue tracker. To record
it in Beads too, pass --actor or --parent. That needs bd on PATH, a reachable
Beads server and a tagged build of peer. peer version shows which build you have.

BRIEF
  "<brief>" | -     one quoted argument, or stdin. The first line becomes the
                    title of the commit you land
  --brief-file <path>
                    read it from a UTF-8 file
  --                end of flags; needed before a brief starting with -

RUN
  --role <name>     give the agent a role: a persona, and limits peer checks
                    first. Not with --unfenced. See peer help role --long
  --define-role="<role file text>"
                    a role for this hire only, named by --role
  --actor <name>    record this hire in Beads under this name, or set
                    $PEER_HIRE_ACTOR. Your own tracker name is refused; use
                    something like <you>/peer-hire
  --voices <n>      make n attempts at the same brief, at the same time, under
                    one id. They keep running if you press Ctrl-C. When two or
                    more finish, a judge reads the brief, the reports and the
                    code changes and suggests one. Read it before you land it
                    To compare different agents, join them with commas instead:
                    codex,gemini. Each name makes one attempt, 4 at most, and a
                    name can come twice. If one can't be hired here, none starts
  --judge <agent>[@<model>]
                    who judges: claude, codex, gemini or copilot. Order: this
                    flag, $PEER_HIRE_JUDGE, claude. That agent's provider gets
                    the brief and the code changes. A judge other than claude
                    counts as one ask toward your hourly limit
  --base-ref <ref>  start the worktree from this ref instead of HEAD
  --parent <bead-id>
                    record this hire in Beads, under this bead. Needs --actor
                    or $PEER_HIRE_ACTOR
  --model <name>    order: this flag, $PEER_MODEL_<SEAT>, the default. With
                    several agents, put it on the name: codex@<model>,gemini
  --effort <level>  codex only. Order: this flag, $PEER_EFFORT_CODEX, xhigh
  --detach          print the id and return
  --dev-build       ignore $PEER_HIRE_ACTOR, so the hire gets no bead. For
                    untagged or modified builds; a release refuses it. Not with
                    --actor, --parent or --planned
  --planned         with --json: the hire that MCP peer_hire starts, 1 to 4
                    voices of one agent, judged by claude. Always recorded in Beads.
                    $PEER_MCP_HIRE_BASE names the base

NO LIMITS
  --unfenced --confirm-unfenced
                    hire an agent whose write limit is not enforced: it runs
                    outside peer's sandbox. A Gemini or Copilot version
                    that peer can't test here needs no flag: it runs with a
                    warning.
                    Where the limit IS enforced the hire is refused, because this
                    asks for write access that the sandbox would block.
                    Both flags are required

AFTERWARDS
  If the agent answered but peer couldn't save its files, the hire failed.
  Read the report with peer result <id> (exit 4). Check the worktree
  before removing it.

  peer hire harvest <id>
      Show every voice and its outcome. --diff-voice pages through one voice's
      diff. Changes nothing. Exits 0, 2 for usage, 5 on read error.

  peer hire land <id>
      In a terminal: show the diff and what would change, then ask. Landing it
      applies exactly what was shown. Any answer but y changes nothing (exit 3).
      Without a terminal, use --preview, then --apply <preview-id>.

  peer hire land <id> --preview, then --apply <preview-id>
      The same in two steps, for scripts and agents. Fast-forward the local
      base branch to the picked attempt, or to --voice. The base must be checked
      out and clean. Closes the bead if there is one, archives the worktrees,
      then removes the landed worktree and its branch; ignored files go with it.
      --keep-worktree keeps it. A preview expires in 10 minutes. Apply can be
      repeated after a crash. Never fetches or pushes. Do not switch branches in
      that checkout during apply. Exits 0, 2 for usage, 3 on refusal, 5 on
      transaction error.

  peer hire kill <id>
      Stop every voice and release any bead. --remove-worktrees archives and
      removes clean worktrees; ones with changes are kept. Exits 0, 2 for usage,
      5 on transaction error, 7 when only part of the tree was retired.

  peer hire finish <id>
      Ask the judge when every voice has ended but no winner was picked.

  peer hire redispatch <id>
      Run the same brief again for voices that produced nothing usable. Exits 0,
      2 for usage, 3 if already decided, 5 on transaction error.

  peer hire reap
      Remove finished worktrees. Same as peer reap.

  Follow up with a voice: peer nudge <voice-id> "<message>".

EXAMPLES
  peer hire codex "Add a --since flag to export" --detach
  peer hire harvest <id>
  peer hire land <id>
  peer hire codex "Speed up the parser" --voices 3 --judge gemini
  peer hire codex,gemini "Speed up the parser"
`,
	},
	"promote": {
		Summary: "make a saved session resumable",
		Body: `usage: peer promote <id> [--parent <bead-id>]

Lets a later session resume this engagement. Refused when the agent did not save
a session that any process can resume. Changes the local record only; nothing is
written to beads.

  --parent <bead-id>  record this bead on the engagement
  -h, --help          show this message
`,
	},
	"trust": {
		Summary: "say that a project's jobs or Beads are yours",
		Body: `usage: peer trust jobs | beads [--remove]

A project can come with files that peer would act on outside every sandbox.
Until you say here that they are yours, peer refuses to.

  peer trust jobs
      Let peer act on every job saved in this project so far. peer already does
      for a job that you started on this computer. It shows any other job but
      won't continue, land or remove it: one that came with the project, one that
      something else changed, or one that peer 1.0 saved. New jobs need no command.
      It lists each job it accepts: its id, agent and folder.

  peer trust beads
      Let peer use Beads in this project. bd can run the project's own scripts
      outside the sandbox, so peer doesn't start it before this. Hires without
      Beads don't need it. --remove turns it off again.

  -h, --help          show this message
`,
	},
	"nudge": {
		Summary: "reply in the same session",
		Body: `usage: peer nudge <id> "<message>" [--json]
       peer nudge <id> - | --brief-file <path> [--json]

Send one more message to an agent that has finished its turn, including a failed
one. The agent keeps its context. An agent that is still running is refused.

  "<message>" | -       one quoted argument, or stdin
  --brief-file <path>   read the message from a UTF-8 file
  --json                one JSON object, as peer result --json
  -h, --help            show this message
`,
	},
	"judge":  {Summary: "have another agent check an answer", Body: judgeUsage},
	"status": {Summary: "list engagements"},
	"watch":  {Summary: "stream state changes"},
	"events": {Summary: "print the raw event log"},
	"wait": {
		Summary: "block until one finishes",
		Body: `usage: peer wait <id> [--timeout <duration>] [--json]

Exits 0 when the engagement is idle, error, retired or abandoned. That means it
ended, not that it succeeded: check peer status or peer result.

  --timeout <duration>  stop waiting after this long, such as 30s or 10m. Exits
                        6, and the engagement keeps running
  --json                one JSON object: the status at the end, or at timeout
  -h, --help            show this message
`,
	},
	"ledger": {
		Summary: "usage by agent or bead",
		Body: `usage: peer ledger seats [--since 24h] [--json]
       peer ledger bead <bead-id> [--json]

  seats             group engagements by agent
  bead <bead-id>    engagements filed under one bead
  --since <window>  seats: how far back to look
  --json            a JSON array, [] when there is nothing. Every figure comes
                    with the number of turns that reported it
  --dir <root>      deprecated; set PEERROBOTS_DIR
  -h, --help        show this message
`,
	},
	"role": {
		Summary: "name a persona and what it may read and reach",
		Body: `usage: peer role list [--json]
       peer role show <name>
       peer role check <name> [--json]
       peer role import <agent-file> [--name <name>] [--save]

  list       the roles you can name
  show       print a role file
  check      which agents would run it. Calls no model
  import     print the role a Claude Code or Copilot agent file would make.
             --save keeps it, and never replaces a role

  --json      one JSON object; list and check only
  -h, --help  show this message

USE
  peer ask codex "<request>" --role critic
  peer ask --voice codex:@critic --voice claude:@critic "<request>"
  peer hire codex "<brief>" --role builder

A role never narrows an agent. peer compares what the agent can do with what the
role allows, and refuses before anything starts if the agent can do more, or if
peer cannot enforce a limit on this system.

FILE
  Write roles/<name>.md in the config folder, next to seat-paths.json: on macOS
  ~/Library/Application Support/peerrobots, on Linux ~/.config/peerrobots, on
  Windows %APPDATA%\peerrobots. $XDG_CONFIG_HOME replaces the parent folder.

  ---
  name: my-critic
  description: Finds what is wrong with a proposal.
  needs: []
  limits:
    write: scratch
    web: off
    net: none
    services: none
    ledger: none
  ---
  You look for the ways this fails.

  needs      commands, scratch, worktree, or [] for nothing
  read       worktree | project | anything
  write      none | scratch | worktree | anything
  web        off | on                  search through the vendor
  net        none | [go.dev, ...] | anything    connections from this machine
  services   none | anything           local ports and sockets
  ledger     none | read | write       the beads tracker
  secrets    none | anything           environment variables. On macOS, none
                                       refuses Gemini without read: worktree

  A role can also name a model for each agent, and an effort for codex:

    model: {codex: gpt-6.1-terra, claude: opus}
    effort: {codex: high}

  The call's own model or effort wins over the role's, and the role's wins over
  PEER_MODEL_<AGENT> and PEER_EFFORT_CODEX. An agent that isn't named uses its
  usual model. peer never swaps a model for another.

  State every limit except read and secrets. A role that leaves those out follows
  policy.yaml, or the default when there is no policy; "peer role check <name>"
  shows which. A role with web: on or named sites must state them too. An
  unknown key or value stops the load.

  read: project opens the project an ask is about, apart from files that look
  like credentials. Asks start with it where the agent can hold it, and
  read: anything in a role does not widen that. In policy.yaml it opens the whole
  project where peer can, files such as .env included, and to codex everything
  your account can read except hidden files. For a hire, read: project means worktree.

  A hire with no read limit can open its worktree, the Git history, installed
  programs, package caches and this checkout's node_modules, .venv, venv and
  vendor/bundle. "hire_reads: [~/work/lib]" in policy.yaml adds folders.
  read: anything there, or in a role you saved, opens the rest.

  read: worktree keeps an agent to the job's folder, on macOS, Linux and Windows. A
  hire can also open the repo's .git folder and this machine's programs. "peer role
  check <name>" shows which agents can hold it here.

  web: on gives an agent the vendor's web search and nothing else on the web. Its
  commands stay offline. It needs read: worktree and secrets: none, unless
  policy.yaml says web: on and anything for that limit. Only a role turns it on.
  GitHub's free plan has no search, so for Copilot peer asks Gemini to search,
  or else Codex, and the answer says which. On Linux, and on macOS with
  secrets: anything, a Copilot hire's commands can then reach peer's search
  address, but cannot use it, and nothing else.

  net: [go.dev, proxy.golang.org] lets the commands an agent runs connect only to
  those sites' servers, on port 443, with the same two limits. Codex and Gemini
  can do it on macOS, Linux and Windows, and a Copilot hire on macOS and Linux.
  On Windows, run peer-setup windows once first.
  A server that several sites share can serve the others too.

  A role with web access can send anything it can read, including attachments, to
  the web. One that names sites can send it to those sites.

  The run keeps its own copy of the role. Editing the file later does not
  change a run or its follow-ups.

POLICY
  policy.yaml in the config folder, not in roles/, caps every ask, hire and
  nudge, with or without a role, from the command line or MCP. It lists the
  limits at the top level:

    write: worktree
    web: off
    net: none
    services: none
    ledger: write

  read and secrets may be left out. Asks and hires then read what they do by
  default. On macOS, Codex and Copilot hires then run in peer's
  own sandbox, where commands cannot read your other programs' variables. A file
  that says only secrets: anything turns that off.

  peer hides credential files from the agents it was tested with (see
  peer help seats --why). To open one, or hide more, add:

    hidden:
      open: [~/.npmrc]
      also: [~/work/keys]

  also takes patterns too, on macOS, Linux and WSL2: "*.pem" for a name anywhere
  in the project, "~/work/**/*.pem" for one inside a folder. Keep the quotes.
  peer closes the files that match when a turn starts. A name without a folder
  is refused where the job can read outside the project.

  To allow only some models or efforts, list them. Every launch is checked:

    model: {codex: [gpt-6.1-terra, gpt-6.2-sol], claude: opus}
    effort: {codex: [medium, high]}

  With no file there is no cap. A file that does not load stops every launch.
  write: scratch turns off every hire. The policy binds what peer starts, not
  programs you run yourself.

ROLES AN AGENT WRITES
  Pass define_roles to peer_ask or peer_hire for one call. The CLI takes
  --define-role="<text of a role file>" and selects it with --role or
  --voice <agent>:@<name>. Give all seven limits and use a fresh name.

  Without a caller cap, a one-call role can allow at most read anything,
  write worktree, ledger write and secrets anything. Web, network and local
  services stay off. The policy and agent checks still apply.

  peer mcp-serve --limits <absolute-path> caps every launch on that server.
  Use the seven top-level limits from policy.yaml. A nested call also has
  to fit within its caller's limits.

Exits 0, 2 for usage or a file that does not load, 3 when no agent runs the
role.
`,
	},
	accessVerb: {
		Summary: "what a job may read, change and reach, before and after it runs",
		Body: `usage: peer access explain ask|hire <agent> [--role <name>] [--json]
       peer access check <file> | - | --text=<draft> [--json]
       peer access audit [<id>] [--wider-than policy|<role>] [--json]
       peer access settings [--json]

  explain    what this job could read, change and reach if it started now in this
             folder, who decided each value, and whether this computer blocks
             anything beyond it. A refused job says why and what to do
  check      check a role file or a policy.yaml before anyone saves it: every
             mistake with its fix, what differs from the saved one, and which
             jobs would start or stop running
  audit      the most that past jobs in this project were allowed in any turn, and
             who started them. "unknown" means peer didn't save that record here
  settings   every setting: its meaning, values, default and what your policy has

No command here calls a model, starts a job or changes a role or policy.yaml.
check uses temporary folders and removes them. On Linux, explain and check can
leave an empty copilot-sessions folder in peer's own state folder.

  --role <name>        explain: the role the job would run under
  --define-role=<text> explain: the text of a role file that isn't saved. Unlike a
                       saved role, it must state read and secrets
  --model, --effort    explain: as you would pass them to peer ask or peer hire
  --wider-than <what>  audit: only jobs that could do more than policy.yaml, or
                       than this role, allows. In JSON "not_held" means the job
                       was allowed no more, but nothing enforced it
  --limit <n>, --all   audit: how many jobs to list, newest first. 20 at first
  --json               one JSON object (schemas/peer-access.v1.json)
  -h, --help           show this message

READING explain
  allowed   the value peer starts the job with. web off means no web search;
            net none means its commands can't connect to any site
  from      who decided it: policy (policy.yaml, the most any job may have), role,
            caller (the job that started this one), or default. policy.yaml turns
            nothing on: web: on there only lets a role ask for it
  enforced  "NO" means peer asks the agent to stay inside but nothing on this
            computer stops it. In JSON: "held": false
  unknown   peer can't tell for this agent here. Don't count on a limit
  hidden    inside a job that peer started, entries of policy.yaml are only counted

FILES
  A role: a --- line, name, description, needs and limits, a --- line, then text.
  policy.yaml: the same limits, each at the left edge, with no limits: above them.
  Start from the saved values, which settings shows; a line left out changes them.
  read and secrets may be left out, which keeps peer's own narrower defaults:

  write: worktree
  web: off
  net: none
  services: none
  ledger: write

IF YOU ARE AN AGENT
  A refusal gives "fix", which you can do, and "ask_person", which only the
  person who runs peer can do. Don't widen a limit yourself. Write the draft to a
  file, run check on it, and when "apply.by" is "person", show them "changes" and
  "apply". Roles and policy.yaml: peer help role --long

Exits 0, 2 for usage, 3 when explain finds that the job would be refused or check
finds that the draft would not load.
`,
	},
	"team": {
		Summary: "let a lead agent ask for others, under one budget",
		Body: `usage: peer team check <name> [--json]
       peer team run <name> "<goal>" [--dev-build] [--json]

  check        who is on the team and whether each can run here. Calls no model
  run          start the lead, then the members it asks for, until it says it is
               done or the starts run out. It stays in the foreground

  --dev-build  pass --dev-build to the team's hires
  --json       one JSON object
  -h, --help   show this message

The lead never starts anyone. It answers with a request, peer checks it against
the team file, starts that member and gives the lead the answer. A member that
runs as a hire works in its own worktree; nothing is landed for you.

FILE
  Write teams/<name>.yaml in the config folder, next to roles/:

  name: ship-it
  description: Builds a change and has it checked.
  starts: 8
  lead: {seat: claude, role: planner}
  members:
    builder: {run: hire, seat: codex, role: builder}
    reviewer: {run: ask, seat: gemini, role: critic}
    judge: {run: ask, seat: claude, role: critic}

  starts     3 to 32: every member started and every turn the lead takes
  run        ask | hire. The lead is always an ask
  role       one of yours, or a built-in one; see peer role list

  Before anything starts, every member's role is checked on its agent, and one
  that cannot run stops the team. policy.yaml still applies.

  starts covers one run; two runs have two budgets. PEER_ASK_LIMIT counts the
  asks a team starts, but not its hires or the lead's later turns.

Exits 0 when the lead is done, 2 for usage or a file that does not load, 3 when
a member cannot run here, 4 when the lead failed or the starts ran out.
`,
	},
	"seat": {
		Summary: "keep a fixed copy of an agent's CLI",
		Body: `usage: peer seat list [--json]
       peer seat add <agent> [--from <path>] [--accept-untested]
       peer seat upgrade <agent> [--from <path>] [--accept-untested]
       peer seat rollback <agent> [--to <id>]
       peer seat remove <agent>
       peer seat gc [--dry-run]

A seat is an agent that peer can run: codex, gemini, claude or copilot. gemini
runs Antigravity, so agy works too.

  list       which agents run a stored copy, and whether it is intact
  add        copy the installed CLI and run that copy from now on
  upgrade    copy the installed CLI again after you update it
  rollback   go back to the copy used before this one, or to --to
  remove     run the installed CLI again. The copies stay until gc
  gc         delete copies that are not in use, except the one rollback
             would pick and any used in the last 24 hours

  --from <path>       copy this CLI instead of the one on PATH
  --accept-untested   store a version peer has not tested
  --to <id>           a stored copy, by the start of its id
  --dry-run           list what gc would delete
  --json              one JSON object
  -h, --help          show this message

peer never downloads a CLI. Install or update it the way its vendor says, then
store it.

An agent with a stored copy runs that copy only. peer checks its contents before
every run and refuses if they changed. On macOS the files are also locked
against the CLI's own updater. On Linux and Windows a change is caught at the
next run, not prevented.

PEER_AGY_BIN still overrides the stored gemini CLI.

Exits 0, 2 for usage, 3 when refused, 5 on failure.
`,
	},
	"reap": {
		Summary: "remove finished worktrees",
		Body: `usage: peer reap [--dry-run] [--force] [--json]
       peer hire reap [--dry-run] [--force] [--json]   (the same command)

  removed      the hire has ended, the worktree has no uncommitted changes, and
               its commits are on another local branch or there are none. The
               branch and any ignored files go with it
  kept         uncommitted changes, always; unmerged commits, unless --force
  skipped      still running, resumable, or unreadable

  --dry-run    list each worktree, its size and the total. Changes nothing
  --force      also remove unmerged worktrees, after bundling the branch
  --json       one JSON object (schemas/peer-reap.v1.json)
  -h, --help   show this message

An archive is kept of everything removed. Restore a bundled branch into this
repository with git fetch <bundle> <ref>:<ref>.

Reap also closes records whose process has died. If it cannot prove that, close
one by hand with "peer ask kill <id> --confirm-stranded".

Exits 0, 2 for usage, 5 on transaction error.
`,
	},
	"ack":     {Summary: "mark finished work as seen", Body: ackUsage},
	"result":  {Summary: "print a saved answer", Body: resultUsage},
	"receipt": {Summary: "print the record without the answer", Body: receiptUsage},
	"install": {
		Summary: "print MCP setup for a host",
		Body: `usage: peer install mcp [--runtime <name>] --dry-run

  --runtime <name>  json            an mcpServers entry (default)
                    claude-code     a claude mcp add command
                    claude-desktop  the Desktop Extension, or a config entry
                    codex           a TOML table
  --dry-run         print the setup; nothing is changed
  -h, --help        show this message

Add the setup to the host yourself. Without --dry-run the command exits 3.

For Claude and Codex, peer-setup can install the whole plugin instead:
  peer-setup detect
  peer-setup plan --preset claude --out "$HOME/.peerrobots/plan.json"
  peer-setup apply --plan "$HOME/.peerrobots/plan.json"
Use --preset codex for Codex.
`,
	},
	"bridge": {
		Summary: "print the bridge contract version",
		Body: `usage: peer bridge contract-version

Print the bridge contract version this build implements. For the version
installed on a host, run peer-setup detect.
`,
	},
	"plugin":     {Summary: "build a host plugin"},
	"mcp-serve":  {Summary: "serve MCP over stdio"},
	"completion": {Summary: "print a shell completion script", Body: completionUsage},
	"version": {
		Summary: "print version and components",
		Body: `usage: peer version [--json] [--components]

  --json        one JSON object
  --components  versions of every part of this build
  -h, --help    show this message

COMPONENTS
  source, runtime, cockpit, bridge_contract, bridge_capability, host_bridges,
  host_bridge_notes (optional), schemas, adapters

  schemas       event, engagement, lease
  adapters      events

  These are the versions in this build. For what is installed on a host, run
  peer-setup detect.

Untagged and modified builds cannot write shared state, so peer hire refuses
them. See docs/reference/build-and-release.md.
`,
	},
	"harness": {
		Summary: "host hook entry points",
		Body: `usage: peer harness pretooluse
       peer harness subagentstop
       peer harness workflow-pretooluse
       peer harness workflow-posttooluse
       peer harness workflow-notification
       peer harness workflow-reap

Called by the installed plugin. Each reads the host's hook payload on stdin and
writes the hook response on stdout.
`,
	},
	"help": {
		Summary: "list commands, or explain one",
		Body: `usage: peer help [<verb> | <topic>] [--long]
       peer help seats --why [--json]

  --long      every flag, with examples
  --why       seats: what stops an agent, and how
  --json      with --why: one JSON object
  -h, --help  show this message

Topics: seats, fences, envelopes, lifecycle, exit-codes.
`,
	},

	"seats": {
		Summary: "model and sandbox per agent",
		Compute: helpSeats,
	},
	"envelopes": {
		Summary: "where records are stored",
		Body: `Every turn is saved. Print an answer again with peer result <id>. To find an
id: peer status --all.

FILES
  .peerrobots/envelopes/<id>/<turn>.json  request, limits, model, token usage
  .peerrobots/blobs/sha256/<digest>.raw   the answer; the envelope's
                                          response.blob_path names it
  .peerrobots/registry/                   current state of each engagement
  .peerrobots/events/events.jsonl         event log
  .peerrobots/scratch/<id>/               the agent's own folder
  .peerrobots/ask-at/                     temporary checkouts for ask --at

LOCATION
  $PEERROBOTS_DIR, else .peerrobots in the Git root, else .peerrobots in the
  current folder. In a read-only repository, set PEERROBOTS_DIR to a folder you
  can write to; hire still needs a writable repository.

Older variables (PEER_*_ROOT) and ledger --dir still work and print a warning.
$PEER_ASK_AT_WORKTREE_ROOT moves ask --at when PEERROBOTS_DIR is not set.
`,
	},
	"lifecycle": {
		Summary: "engagement states",
		Body: `STATES
  peer status  --json    meaning
  starting     minting   being created
  working      invoking  running
  quiet        invoking  running, with no recent output
  lost         invoking  its process is gone
  done, seen   idle      ended with an answer; can be resumed
  failed       error     failed, sometimes with a saved report
  removed      retired   closed
  not picked   retired   another attempt at the same hire was picked

  idle, error and retired are terminal. Only idle means success. peer result
  exits non-zero for a failed one.

SLOW OR STUCK
  A running engagement holds a lease that its process renews. If the lease is
  current, the agent is slow: wait. If the lease has expired, it is stuck: the
  process is gone. Run peer reap, or peer ask kill <id>.

WAITING
  peer wait <id> --timeout 10m       exits 6 if it is still running
  peer ask <agent> "..." --timeout 10m
  Neither stops the agent.

For peer status --json, wait freshness.next_check_after_seconds between reads.
`,
	},
	"fences": {
		Summary: "what an agent can reach",
		Body: `Each agent runs with five limits:

  fs          readonly | worktree | live
  ledger      none | read | write
  net         deny | allow
  services    deny | allow
  secrets     deny | inherit

HOW A LIMIT IS HELD
  enforced      the operating system or a sandbox stops the agent
  brokered      the agent has no access; peer acts for it
  not enforced  the agent is asked to comply. "honor" in JSON

WHAT AN AGENT CAN READ
  fs limits writes. On macOS and Linux, an ask reads your project and nothing
  else of yours, on every agent. On Windows, a codex ask does the same, and a
  claude or copilot ask reads only its own folder. A hire reads its worktree, the
  Git history, installed programs, package caches and the project's installed
  dependencies. "hire_reads: [~/work/lib]" in policy.yaml opens more to it, and
  "read: worktree" in a role or policy.yaml keeps any agent to its own folder
  (peer help role). What an agent reads is sent to its provider.

WHAT A COMMAND ASKS FOR
  peer ask   fs=worktree (its own folder, not your repository), ledger=none,
             net=deny, services=deny, secrets=deny. Only a role turns on web search
             or lets commands reach named sites (peer help role).
             Codex and Gemini can write in that folder.
             Claude receives the same fs=worktree ask request, but it and
             Copilot have no write-capable tool.
  peer hire  fs=worktree, a Git worktree of your repository.
  --unfenced --confirm-unfenced is for an agent that cannot be write-limited.
  A Claude, Gemini or Copilot version that peer can't test here runs without
  it, and warns.
  Where the write limit is enforced, it is refused rather than lifted.

BLOCKING AGENTS IN A FOLDER
  A .peerrobots.deny file blocks every agent in its folder and below. Attached
  files are checked too. For a whole machine, list absolute globs, one per line,
  in /etc/peerrobots/deny.conf or %ProgramData%\peerrobots\deny.conf. A list
  that cannot be read or trusted blocks every agent. peer doctor shows whether
  the current folder is blocked.
`,
	},
}

func helpBody(name string) (string, bool) {
	t, ok := helpTopics[name]
	if !ok {
		return "", false
	}
	body := t.Body
	switch name {
	case "status":
		body = statusUsage
	case "events":
		body = eventsUsage
	case "watch":
		body = watchUsage
	case "plugin":
		body = pluginUsage
	case "mcp-serve":
		body = mcpServeUsage
	case "hire":
		body = strings.Replace(body, "HIRE_SEATS", strings.Join(askseat.HireSeats, ", "), 1)
	}
	if slices.Contains(helpVerbNames(), name) {
		body = strings.TrimRight(body, "\n") + "\n\n" + exitHelpLine
	}
	return body, true
}

const mcpServeUsage = `usage: peer mcp-serve [--allow-workdir <dir>]... [--limits <file>]

Your host starts this. Run by hand, it waits for an MCP client on stdin. Print
the setup for a host with peer install mcp.

  --allow-workdir <dir>  a project folder calls may use; repeatable, absolute.
                         peer_ask, peer_status, peer_result, peer_ack and
                         peer_steer then accept workdir. Use the same folder
                         when you read a job and mark it seen. A host can
                         choose only among allowed folders. Without this flag
                         the server uses its starting folder
  --limits <file>        the most any peer this server starts may touch; an
                         absolute path to the seven limits, written as in
                         policy.yaml. No tool argument can raise it. A file
                         that does not load stops the server
  -h, --help             show this message
`

func firstRun(w io.Writer) {
	for _, row := range [][2]string{
		{`peer ask <agent> "<request>"`, "ask an agent a question"},
		{"peer result <id>", "print a saved answer"},
		{"peer status", "list engagements"},
		{"peer doctor", "check installed CLIs and sign-in"},
		{"peer help", "list every command"},
	} {
		fmt.Fprintf(w, "%-29s%s\n", row[0], row[1])
	}
}

func usage(w io.Writer) {
	for _, g := range helpGroups {
		if g.Title == hiddenTitle {
			continue
		}
		title := g.Title
		for _, name := range g.Names {
			topic := helpTopics[name]
			summary := topic.Summary
			fmt.Fprintf(w, "%s  %-10s  %s\n", paint(w, toneBold, fmt.Sprintf("%-8s", title)), name, summary)
			title = ""
		}
		fmt.Fprintln(w)
	}
	fmt.Fprintln(w, "peer help <verb>")
}

func runHelp(args []string, stdout, stderr *os.File) int {
	why, asJSON, long := false, false, false
	topics := make([]string, 0, len(args))
	for _, a := range args {
		switch a {
		case "--long":
			long = true
			continue
		case "--why":
			why = true
			continue
		case "--json":
			asJSON = true
			continue
		}
		topics = append(topics, a)
	}
	if asJSON && !why {
		fmt.Fprintln(stderr, "peer help: --json works only with peer help seats --why")
		return exitUsage
	}
	if len(topics) == 0 {
		if long {
			fmt.Fprintln(stderr, "peer help: --long needs a verb or topic: peer help ask --long")
			return exitUsage
		}
		if why {
			fmt.Fprintln(stderr, "peer help: --why works only with the seats topic: peer help seats --why")
			return exitUsage
		}
		usage(stdout)
		return exitOK
	}
	if len(topics) > 1 {
		fmt.Fprintln(stderr, "peer help: one topic at a time")
		return exitUsage
	}
	name := strings.TrimLeft(topics[0], "-")
	topic, ok := helpTopics[name]
	if !ok {
		fmt.Fprintf(stderr, "peer help: no topic %q", topics[0])
		if s := suggest(name, helpTopicNames()); s != "" {
			fmt.Fprintf(stderr, "; did you mean %q?\n", s)
		} else {
			fmt.Fprintf(stderr, "\ntopics: %s\n", strings.Join(helpTopicNames(), ", "))
		}
		return exitUsage
	}
	if why && name != "seats" {
		fmt.Fprintf(stderr, "peer help: --why works only with the seats topic, not %s\n", name)
		return exitUsage
	}
	if asJSON {
		if err := helpSeatsJSON(stdout); err != nil {
			reportCLIError(stderr, "help", "command failed", err)
			return exitTransactionError
		}
		return exitOK
	}
	if topic.Compute != nil {
		if err := topic.Compute(stdout, why); err != nil {
			reportCLIError(stderr, "help", "command failed", err)
			return exitTransactionError
		}
		return exitOK
	}
	body, _ := helpBody(name)
	if !long {
		body = defaultHelpBody(name)
	}
	fmt.Fprint(stdout, body)
	return exitOK
}

func verbUsage(w io.Writer, verb string) {
	fmt.Fprint(w, defaultHelpBody(verb))
}

func usageHint(w io.Writer, verb string) {
	body := defaultHelpBody(verb)
	synopsis, _, _ := strings.Cut(body, "\n")
	if synopsis == "" {
		synopsis = "usage: peer <verb> [args]"
	}
	fmt.Fprintf(w, "%s\npeer help %s\n", synopsis, verb)
}

func helpTopicNames() []string {
	names := make([]string, 0, len(helpTopics))
	for n := range helpTopics {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func helpVerbNames() []string {
	var names []string
	for _, g := range helpGroups {
		if g.Title == topicsTitle {
			continue
		}
		names = append(names, g.Names...)
	}
	sort.Strings(names)
	return names
}

func suggest(typed string, candidates []string) string {
	typed = strings.ToLower(typed)
	best, bestDist := "", 1<<30
	limit := len(typed)/3 + 1
	for _, c := range candidates {
		if len(typed) >= 2 && strings.HasPrefix(c, typed) {
			return c
		}
		if d := editDistance(typed, c); d < bestDist {
			best, bestDist = c, d
		}
	}
	if bestDist > limit {
		return ""
	}
	return best
}

func editDistance(a, b string) int {
	ar, br := []rune(a), []rune(b)
	prev := make([]int, len(br)+1)
	cur := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		cur[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, min(cur[j-1]+1, prev[j-1]+cost))
		}
		prev, cur = cur, prev
	}
	return prev[len(br)]
}

func helpSeats(w io.Writer, why bool) error {
	getenv := os.Getenv
	for _, seat := range askseat.AskSeats {
		verbs := "ask"
		if slices.Contains(askseat.HireSeats, seat) {
			verbs = "ask, hire"
		}
		fmt.Fprintf(w, "%s\n", seat)
		fmt.Fprintf(w, "  verbs     %s\n", verbs)

		launcher, model, effort, err := resolveAskLauncher(seat, "", "", getenv, io.Discard)
		if err != nil {
			fmt.Fprintf(w, "  model     unavailable: %v\n", err)
		} else {
			if seat == "codex" && effort != "" {
				model += ", " + effort + " effort"
			}
			fmt.Fprintf(w, "  model     %s\n", model)
		}
		override := "--model or $PEER_MODEL_" + strings.ToUpper(strings.ReplaceAll(seat, "-", "_"))
		if seat == "codex" {
			override += ", --effort or $" + askseat.CodexEffortEnvVar
		}
		fmt.Fprintf(w, "  override  %s\n", override)
		if _, ok := launcher.(interface{ EnableTelemetry(provstream.Emitter) }); ok {
			fmt.Fprintln(w, "  progress  live")
		} else {
			fmt.Fprintln(w, "  progress  none until it finishes")
		}

		reads, profile, lerr, ferr := seatAskProfile(seat, getenv)
		if lerr != nil {
			fmt.Fprintln(w)
			continue
		}
		if ferr != nil {
			fmt.Fprintf(w, "  limits    unavailable: %v\n\n", ferr)
			continue
		}
		for i, line := range wrapList(fence.LimitsLine(profile, reads), pageWidth()-12) {
			label := "limits"
			if i > 0 {
				label = ""
			}
			fmt.Fprintf(w, "  %-8s  %s\n", label, line)
		}
		if hire, _, _, err := resolveHireLauncher(seat, "", "", getenv, io.Discard); err == nil && slices.Contains(askseat.HireSeats, seat) {
			word, _ := fence.ReadWords(engage.HireReads(getenv, hire))
			fmt.Fprintf(w, "  a hire    reads: %s\n", word)
		} else if slices.Contains(askseat.HireSeats, seat) {
			fmt.Fprintf(w, "  a hire    can't start: %v\n", err)
		}
		if why {
			if note := seatVersionDriftNote(seat, runtime.GOOS); note != "" {
				fmt.Fprintf(w, "  version   %s\n", note)
			}
			printSlatWhy(w, profile, reads)
		}
		fmt.Fprintln(w)
	}

	fmt.Fprintln(w, "These are the limits of an ask. For a hire: peer help role")
	fmt.Fprintln(w, `"not enforced" means the agent is asked to comply and nothing stops it.`)
	if dir, err := role.Dir(getenv); err == nil {
		if warning := role.StrayPolicy(dir); warning != "" {
			fmt.Fprintln(w, warning)
		}
		if policy, err := role.LoadPolicy(dir); err != nil {
			fmt.Fprintf(w, "Nothing starts until policy.yaml is fixed: %v\n", err)
		} else if policy != nil {
			for _, line := range wrapList("Your policy.yaml also sets: "+policy.Summary(), pageWidth()) {
				fmt.Fprintln(w, line)
			}
			fmt.Fprintln(w, "peer refuses an agent that cannot hold a limit set there.")
		}
		if text := allowedModels().String(); text != "" {
			for _, line := range wrapList("Your policy.yaml allows only: "+text, pageWidth()) {
				fmt.Fprintln(w, line)
			}
		}
	}
	if why {
		fmt.Fprintln(w, "How each limit is held: peer help seats --why --json")
	} else {
		fmt.Fprintln(w, "What each limit does: peer help seats --why")
	}
	return nil
}

func seatAskProfile(seat string, getenv func(string) string) (string, fence.Profile, error, error) {
	launcher, _, _, lerr := resolveAskLauncher(seat, "", "", getenv, io.Discard)
	if lerr != nil {
		return "", nil, lerr, nil
	}
	reads, profile, ferr := engage.AskLimits(getenv, launcher)
	return reads, profile, nil, ferr
}

func printSlatWhy(w io.Writer, p fence.Profile, readLimit string) {
	fmt.Fprintln(w, "  why")
	_, reads := fence.ReadWords(readLimit)
	for _, slat := range fence.AllSlats {
		sp, ok := p[slat]
		if !ok {
			continue
		}
		class := ""
		if sp.Enforcement == fence.Honor && sp.HonorReason != "" {
			class = fmt.Sprintf("[%s] ", sp.HonorReason)
		}
		fmt.Fprintf(w, "    %-11s %s%s\n", fence.Label(slat), class, fence.PlainSummary(slat, sp))
		if slat == fence.SlatFS {
			fmt.Fprintf(w, "    %-11s %s\n", fence.ReadsLabel, reads)
		}
	}
}

const exitHelpLine = "Exit codes: peer help exit-codes\n"

func helpExitCodes(w io.Writer, _ bool) error {
	for _, entry := range []struct {
		code    int
		meaning string
	}{
		{exitOK, "done. status, watch and wait also exit 0 for a failed engagement"},
		{exitUsage, "invalid arguments, or unknown verb or topic"},
		{exitRefused, "refused: not sandboxed as asked, a blocked folder or an untagged build"},
		{exitProviderFailed, "the agent failed or timed out (ask, result, nudge, hire)"},
		{exitTransactionError, "read or write failed, unknown engagement, or no answer yet"},
		{exitWaitTimeout, "wait or ask --timeout ran out; the engagement keeps running"},
		{exitPartialKill, "peer hire kill retired only part of the requested tree"},
		{exitDoctorNotReady, "doctor found no installed agent, or an agent that is not ready"},
	} {
		fmt.Fprintf(w, "%d  %s\n", entry.code, entry.meaning)
	}
	fmt.Fprint(w, `
1 is not used.

An unknown id exits 5 everywhere. Nothing to list is not an error: status, watch
and ack --all exit 0, and so does events when no line matches. events exits 5
when the log is missing. receipt exits 0 for a failed or refused run. For doctor,
a different agent version alone does not exit 8.

harness pretooluse and workflow-pretooluse follow the host: 2 blocks the tool
call.

Errors read "peer <verb>: <message>". PEER_DEBUG=1 adds the cause.
`)
	return nil
}
