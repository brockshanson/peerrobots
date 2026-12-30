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
	{"ASK", []string{"ask", "nudge", "result", "ack"}},
	{"HIRE", []string{"hire", "reap", "promote"}},
	{"WATCH", []string{"status", "wait", "watch", "events", "receipt", "ledger"}},
	{"SETUP", []string{"doctor", "seat", "role", "install", "completion", "version"}},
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
		Summary: "ask a seat a question",
		Body: `usage: peer ask <seat> "<request>" [flags]
       peer ask <seat>,<seat> "<request>" [flags]
       peer ask --voice <seat>[:<persona>] --voice <seat>:@<role> "<request>"
       peer ask kill <id> [--json] [--confirm-stranded]

Seats: codex, gemini, claude, copilot.

A seat gets the request and the files you attach. It does not inherit your
conversation, shell, environment or open files, so write a self-contained
request with exact paths. What a seat can read by itself differs by seat:
peer help seats.

REQUEST
  "<request>"       the request, as one quoted argument
  -                 read it from stdin
  --brief-file <path>
                    read it from a UTF-8 file. For a name starting with -, use
                    --brief-file=<path>
  --                end of flags; needed before a request starting with -
  --context <path>  shared material for every seat, from any folder. UTF-8. The
                    whole request must fit in 112 KiB. The request itself may be
                    left out when this file holds the question
  --answer-format <path>
                    an outline every seat follows, at most 16 KiB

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

LIMITS
  --role <name>     give the seat a role: a persona, and limits peer checks
                    first. The ask is refused if the seat can do more than the
                    role allows. Applies to every seat; with --voice, name it on
                    each voice instead. See peer help role --long
  --at <commit-ish> run in a temporary checkout of this commit, removed
                    afterwards. One seat only
  --unfenced --confirm-unfenced
                    run a seat whose write limit is not enforced. Without both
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
                    $PEER_ASK_TIMEOUT_<SEAT> one for a single seat
  --idempotency-key <key>
                    with --json: repeating the same call with the same key
                    returns the first result and spends nothing. A different
                    call with that key is refused. 1 to 128 bytes. Not with --at
                    or --synthesize

PANEL
  --seats <list>    ask several seats, in this order
  --voice <seat>[:<persona>][@<model>]
  --voice <seat>:@<role>[@<model>]
                    one voice; repeat for 2 to 64. The same seat may appear
                    twice with different personas. :@ names a role
  --voice-file <path>[:<label>]
                    add an answer you already have, at most 1 MiB. Recorded as
                    external_file with its SHA-256
  --synthesize <seat>[@<model>]
                    one more ask that combines the answers and keeps minority
                    positions. Needs two answers from seats. Not with --detach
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
  A write-capable seat whose write limit is enforced writes its answer to a file
  there; if that file is missing or empty the ask fails with
  harvest_output_missing. For other seats the answer is the CLI's own output.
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
		Summary: "run a seat in its own worktree",
		Body: `usage: peer hire <seat> "<brief>" [--actor <name>] [--voices <n>] [--detach]
                 [--model <name>] [--effort <level>] [--base-ref <ref>]
                 [--role <name>]
                 [--parent <bead-id>] [--dev-build]
                 [--unfenced --confirm-unfenced]
       peer hire harvest <id> [--json]
                 [--diff-voice <id> [--max-bytes <n>] [--offset <n>]]
       peer hire land <id> [--voice <id>] [--keep-worktree] --preview [--json]
       peer hire land <id> --apply <preview-id> [--json]
       peer hire kill <id> [--remove-worktrees] [--json] [--dev-build]
       peer hire finish <id> [--dev-build]
       peer hire redispatch <id> [--json] [--dev-build]
       peer hire reap [--dry-run] [--force] [--json]
       peer hire --planned --json [flags] <seat> [--] "<brief>"

Seats: HIRE_SEATS. Claude is ask-only: it has no write-capable tool.

A hire is local: peer keeps its own record and needs no issue tracker. To record
it in Beads too, pass --actor or --parent. That needs bd on PATH, a reachable
Beads server and a tagged build of peer. peer version shows which build you have.

BRIEF
  "<brief>" | -     one quoted argument, or stdin
  --brief-file <path>
                    read it from a UTF-8 file
  --                end of flags; needed before a brief starting with -

RUN
  --role <name>     give the seat a role: a persona, and limits peer checks
                    first. Not with --unfenced. See peer help role --long
  --actor <name>    record this hire in Beads under this name, or set
                    $PEER_HIRE_ACTOR. Your own tracker name is refused; use
                    something like <you>/peer-hire
  --voices <n>      run n copies on the same brief. Claude picks the winner
                    from their final reports; it does not read the code, so
                    check the changes before you land
  --base-ref <ref>  start the worktree from this ref instead of HEAD
  --parent <bead-id>
                    record this hire in Beads, under this bead. Needs --actor
                    or $PEER_HIRE_ACTOR
  --model <name>    order: this flag, $PEER_MODEL_<SEAT>, the default
  --effort <level>  codex only. Order: this flag, $PEER_EFFORT_CODEX, xhigh
  --detach          print the id and return
  --dev-build       ignore $PEER_HIRE_ACTOR, so the hire gets no bead. For
                    untagged or modified builds; a release refuses it. Not with
                    --actor, --parent or --planned
  --planned         with --json: the hire that MCP peer_hire starts, 1 to 4
                    voices. Always recorded in Beads. $PEER_MCP_HIRE_BASE
                    names the base

NO LIMITS
  --unfenced --confirm-unfenced
                    hire a seat whose write limit is not enforced: it runs
                    outside peer's sandbox. A Gemini or Copilot version
                    that peer can't test here needs no flag: it runs with a
                    warning.
                    Where the limit IS enforced the hire is refused, because this
                    asks for write access the seat's ceiling does not permit.
                    Both flags are required

AFTERWARDS
  If the seat answered but peer couldn't save its files, the hire failed.
  Read the report with peer result <id> (exit 4). Check the worktree
  before removing it.

  peer hire harvest <id>
      Show every voice and its outcome. --diff-voice pages through one voice's
      diff. Changes nothing. Exits 0, 2 for usage, 5 on read error.

  peer hire land <id> --preview, then --apply <preview-id>
      Fast-forward the local base branch to the winner, or to --voice. The base
      must be checked out and clean. Closes the bead if there is one, archives the worktrees,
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
      Run the gate when every voice has ended but no winner was picked.

  peer hire redispatch <id>
      Run the same brief again for voices that produced nothing usable. Exits 0,
      2 for usage, 3 if already decided, 5 on transaction error.

  peer hire reap
      Remove finished worktrees. Same as peer reap.

  Follow up with a voice: peer nudge <voice-id> "<message>".

EXAMPLES
  peer hire codex "Add a --since flag to export" --detach
  peer hire harvest <id>
  peer hire land <id> --preview
`,
	},
	"promote": {
		Summary: "make a saved session resumable",
		Body: `usage: peer promote <id> [--parent <bead-id>]

Lets a later session resume this engagement. Refused when the seat did not save
a session that any process can resume. Changes the local record only; nothing is
written to beads.

  --parent <bead-id>  record this bead on the engagement
  -h, --help          show this message
`,
	},
	"nudge": {
		Summary: "reply in the same session",
		Body: `usage: peer nudge <id> "<message>" [--json]
       peer nudge <id> - | --brief-file <path> [--json]

Send one more message to a seat that has finished its turn, including a failed
one. The seat keeps its context. A seat that is still running is refused.

  "<message>" | -       one quoted argument, or stdin
  --brief-file <path>   read the message from a UTF-8 file
  --json                one JSON object, as peer result --json
  -h, --help            show this message
`,
	},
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
		Summary: "usage by seat or bead",
		Body: `usage: peer ledger seats [--since 24h] [--json]
       peer ledger bead <bead-id> [--json]

  seats             group engagements by seat
  bead <bead-id>    engagements filed under one bead
  --since <window>  seats: how far back to look
  --json            a JSON array, [] when there is nothing. Every figure comes
                    with the number of turns that reported it
  --dir <root>      deprecated; set PEERROBOTS_DIR
  -h, --help        show this message
`,
	},
	"role": {
		Summary: "name a persona and the limits it runs under",
		Body: `usage: peer role list [--json]
       peer role show <name>
       peer role check <name> [--json]

  list       the roles you can name
  show       print a role file
  check      which seats would run it. Calls no model

  --json      one JSON object; list and check only
  -h, --help  show this message

USE
  peer ask codex "<request>" --role critic
  peer ask --voice codex:@critic --voice claude:@critic "<request>"
  peer hire codex "<brief>" --role builder

A role never narrows a seat. peer compares what the seat can do with what the
role allows, and refuses before anything starts if the seat can do more, or if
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

  State every limit except read and secrets. A role that leaves those out follows
  policy.yaml, or the default when there is no policy; "peer role check <name>"
  shows which. A role with web: on or named sites must state them too. An
  unknown key or value stops the load.

  read: project opens the project an ask is about, apart from files that look
  like credentials. Asks start with it where the seat can hold it, and
  read: anything in a role does not widen that; in policy.yaml it does. For a
  hire it means worktree.

  read: worktree keeps a seat to the job's folder, on macOS, Linux and Windows. A
  hire can also open the repo's .git folder and this machine's programs. "peer role
  check <name>" shows which seats can hold it here.

  web: on gives a seat the vendor's web search and nothing else on the web. Its
  commands stay offline. It needs read: worktree and secrets: none, unless
  policy.yaml says web: on and anything for that limit. Only a role turns it on.
  GitHub's free plan has no search, so for Copilot peer asks Gemini to search,
  or else Codex, and the answer says which. On Linux, and on macOS with
  secrets: anything, a Copilot hire's commands can then reach peer's search
  address, but cannot use it, and nothing else.

  net: [go.dev, proxy.golang.org] lets the commands a seat runs connect only to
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

    read: worktree
    write: worktree
    web: off
    net: none
    services: none
    ledger: write

  secrets may be left out. On macOS, Codex and Copilot hires then run in peer's
  own sandbox, where commands cannot read your other programs' variables. A file
  that says only secrets: anything turns that off.

  peer hides credential files from the peers it was tested with (see
  peer help seats --why). To open one, or hide more, add:

    hidden:
      open: [~/.npmrc]
      also: [~/work/keys]

  With no file there is no cap. A file that does not load stops every launch.
  write: scratch turns off every hire. The policy binds what peer starts, not
  programs you run yourself.

Exits 0, 2 for usage or a file that does not load, 3 when no seat runs the
role.
`,
	},
	"seat": {
		Summary: "keep a fixed copy of a seat's CLI",
		Body: `usage: peer seat list [--json]
       peer seat add <seat> [--from <path>] [--accept-untested]
       peer seat upgrade <seat> [--from <path>] [--accept-untested]
       peer seat rollback <seat> [--to <id>]
       peer seat remove <seat>
       peer seat gc [--dry-run]

Seats: codex, gemini, claude, copilot.

  list       which seats run a stored copy, and whether it is intact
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

A seat with a stored copy runs that copy only. peer checks its contents before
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

  --long      every flag, limit and example
  --why       seats: what holds each limit
  --json      with --why: one JSON object
  -h, --help  show this message

Topics: seats, fences, envelopes, lifecycle, exit-codes.
`,
	},

	"seats": {
		Summary: "models and limits per seat",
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
  .peerrobots/scratch/<id>/               the seat's own folder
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

  idle, error and retired are terminal. Only idle means success. peer result
  exits non-zero for a failed one.

SLOW OR STUCK
  A running engagement holds a lease that its process renews. If the lease is
  current, the seat is slow: wait. If the lease has expired, it is stuck: the
  process is gone. Run peer reap, or peer ask kill <id>.

WAITING
  peer wait <id> --timeout 10m       exits 6 if it is still running
  peer ask <seat> "..." --timeout 10m
  Neither stops the seat.

Scripts that poll peer status --json: wait until next_check_after.
`,
	},
	"fences": {
		Summary: "what a seat can reach",
		Body: `Each seat runs with five limits:

  fs          readonly | worktree | live
  ledger      none | read | write
  net         deny | allow
  services    deny | allow
  secrets     deny | inherit

HOW A LIMIT IS HELD
  enforced      the operating system or a sandbox stops the seat
  brokered      the seat has no access; peer acts for it
  not enforced  the seat is asked to comply. "honor" in JSON

WHAT A SEAT CAN READ
  fs limits writes. On macOS and Linux, an ask reads your project and nothing
  else of yours, on every seat. On Windows, a codex ask does the same, and a
  claude or copilot ask reads only its own folder. Hires, and gemini asks on
  Windows, start with no read limit:
  claude and gemini stay out of your other files anyway, but
  codex and copilot can read any file your account can read, apart from the
  credential files that the secrets line says are hidden. "read: worktree" in a
  role or policy.yaml keeps a seat to its own folder (peer help role). What a
  seat reads is sent to its provider.

WHAT A COMMAND ASKS FOR
  peer ask   fs=worktree (its own folder, not your repository), ledger=none,
             net=deny, services=deny, secrets=deny. Only a role turns on web search
             or lets commands reach named sites (peer help role).
             Codex and Gemini can write in that folder.
             Claude receives the same fs=worktree ask request, but it and
             Copilot have no write-capable tool.
  peer hire  fs=worktree, a Git worktree of your repository.
  --unfenced --confirm-unfenced is for a seat that cannot be write-limited.
  A Claude, Gemini or Copilot version that peer can't test here runs without
  it, and warns.
  Where the write limit is enforced, it is refused rather than lifted.

BLOCKING SEATS IN A FOLDER
  A .peerrobots.deny file blocks every seat in its folder and below. Attached
  files are checked too. For a whole machine, list absolute globs, one per line,
  in /etc/peerrobots/deny.conf or %ProgramData%\peerrobots\deny.conf. A list
  that cannot be read or trusted blocks every seat. peer doctor shows whether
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

const mcpServeUsage = `usage: peer mcp-serve [--allow-workdir <dir>]...

Your host starts this. Run by hand, it waits for an MCP client on stdin. Print
the setup for a host with peer install mcp.

  --allow-workdir <dir>  a project folder calls may use; repeatable, absolute.
                         peer_ask, peer_status, peer_result and peer_steer then
                         take a workdir argument, and records are saved in that
                         folder's Git root. A host that shares MCP Roots can
                         choose only among these. Without the flag, the server
                         uses the folder it was started in
  -h, --help             show this message
`

func firstRun(w io.Writer) {
	for _, row := range [][2]string{
		{`peer ask <seat> "<request>"`, "ask a seat a question"},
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
			fmt.Fprintln(stderr, "peer help: --why works only with seats: peer help seats --why")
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
		fmt.Fprintf(stderr, "peer help: --why works only with seats, not %s\n", name)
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
		if why {
			if note := seatVersionDriftNote(seat, runtime.GOOS); note != "" {
				fmt.Fprintf(w, "  version   %s\n", note)
			}
			printSlatWhy(w, profile, reads)
		}
		fmt.Fprintln(w)
	}

	fmt.Fprintln(w, "These are the limits of an ask. A hire starts with no read limit: peer help role")
	fmt.Fprintln(w, `"not enforced" means the seat is asked to comply and nothing stops it.`)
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
			fmt.Fprintln(w, "peer refuses a seat that cannot hold a limit set there.")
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
		{exitRefused, "refused: a seat limit, a blocked folder or an untagged build"},
		{exitProviderFailed, "the seat failed or timed out (ask, result, nudge, hire)"},
		{exitTransactionError, "read or write failed, unknown engagement, or no answer yet"},
		{exitWaitTimeout, "wait or ask --timeout ran out; the engagement keeps running"},
		{exitPartialKill, "peer hire kill retired only part of the requested tree"},
		{exitDoctorNotReady, "doctor found no installed seat, or a seat that is not ready"},
	} {
		fmt.Fprintf(w, "%d  %s\n", entry.code, entry.meaning)
	}
	fmt.Fprint(w, `
1 is not used.

An unknown id exits 5 everywhere. Nothing to list is not an error: status, watch
and ack --all exit 0, and so does events when no line matches. events exits 5
when the log is missing. receipt exits 0 for a failed or refused run. For doctor,
a different seat version alone does not exit 8.

harness pretooluse and workflow-pretooluse follow the host: 2 blocks the tool
call.

Errors read "peer <verb>: <message>". PEER_DEBUG=1 adds the cause.
`)
	return nil
}
