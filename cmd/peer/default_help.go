package main

import (
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
)

var defaultVerbHelp = map[string]string{
	"ask": `usage: peer ask <seat> "<request>" [flags]
       peer ask kill <id>

  <seat>                      codex, gemini, claude or copilot; a,b asks several
  - | --brief-file <path>     request from stdin or a UTF-8 file; -- ends flags
  --attach <path>             copy in a file; repeatable (1 MiB each, 8 MiB total)
  --review <rev> [--review-diff-only]  attach a diff and the files it changed
  --context | --answer-format <path>   shared material, or an outline to follow
  --model <name>              model for this call
  --effort <level>            codex only: reasoning effort
  --role <name>               a persona with limits peer checks first
  --at <commit-ish>           run from a temporary checkout of a commit
  --timeout <duration>        stop waiting after this long; the ask keeps running
  --detach                    print the id and return
  --seats a,b | --voice <seat>[:<persona>|:@<role>][@<model>]            panel
  --voice-file <path>         add an answer you already have to the panel
  --synthesize <seat>[@<model>] [--synthesis-brief <path>]  combine the answers
  --findings                  ask for a findings list
  --idempotency-key <key>     with --json: a retry replays the first call
  --json                      one JSON object
  --unfenced --confirm-unfenced  run a seat whose write limit is not enforced
  -h, --help                  show this message

Seats do not inherit your chat, shell or open files: put paths and context in
the request. What a seat can read: peer help seats. The answer is saved; print
it again with peer result <id>.
`,
	"hire": `usage: peer hire <seat> "<brief>" [flags]
       peer hire harvest <id> [--diff-voice <id>] [--max-bytes <n>] [--offset <n>]
       peer hire land <id> [--voice <id>] [--keep-worktree] --preview
       peer hire land <id> --apply <preview-id>
       peer hire kill <id> [--remove-worktrees]
       peer hire finish <id> | redispatch <id> | reap [--dry-run] [--force]

  <seat>                      HIRE_SEATS
  - | --brief-file <path>     brief from stdin or a UTF-8 file; -- ends flags
  --actor <name>              also record it in Beads, or set PEER_HIRE_ACTOR
  --voices <n>                run n copies on the same brief
  --model <name>              model for this call
  --effort <level>            codex only: reasoning effort
  --role <name>               a persona with limits peer checks first
  --base-ref <ref>            start from this ref instead of HEAD
  --parent <bead-id>          record it in Beads under this bead
  --detach                    print the id and return
  --dev-build                 no bead, even with PEER_HIRE_ACTOR; untagged builds
  --planned                   with --json: the hire that MCP peer_hire starts
  --json                      one JSON object, for the subcommands above
  --unfenced --confirm-unfenced  run with your full file and network access
  -h, --help                  show this message

Local unless you pass --actor or --parent. Land fast-forwards the local base
branch and never pushes. Follow up with peer nudge <id>.
`,
	"promote": `usage: peer promote <id> [--parent <bead-id>]

  --parent <bead-id>  record this bead on the engagement
  -h, --help          show this message

Make a saved session resumable. Changes the local record only.
`,
	"nudge": `usage: peer nudge <id> "<message>" [--json]
       peer nudge <id> - | --brief-file <path> [--json]

  - | --brief-file <path>  message from stdin or a UTF-8 file
  --json                   one JSON object, as peer result --json
  -h, --help               show this message

Reply in the same session. The seat keeps its context.
`,
	"status": `usage: peer status [<id>] [flags]

  <id>                  show one engagement
  --all                 include older and acknowledged engagements
  --json                one JSON object, with full ids
  --verbose             add ids, timestamps and cursors
  --since <cursor>      count events since an earlier snapshot
  --if-version <token>  return no rows when nothing has changed
  --limit <n>           with --json: at most n rows
  --cursor <token>      with --json: the next page
  --reconcile-line      one line naming open engagements, or nothing
  --session-hook        as --reconcile-line, always exits 0
  --now <RFC3339>       clock override for tests
  -h, --help            show this message

Read-only. An engagement with no output after $PEER_FIRST_OUTPUT_DEADLINE
(default 5m, 0 turns it off) is marked and keeps running.
`,
	"result": `usage: peer result <id> [flags]
       peer result --latest [flags]

  --latest               newest saved answer; it may not be the run you mean
  --turn <n>             read turn n (default: the last)
  --wait <duration>      wait for the answer first
  --raw                  the saved bytes only, for pipes
  --json                 one JSON object
  --ack                  also mark it as seen
  --findings             print the findings list as JSON
  --metadata-only        with --json: leave the answer out
  --max-bytes <n>        with --json: at most n bytes of the answer
  --offset <b>           with --json: start at byte b
  --expected-sha256 <h>  with --json: refuse if the answer changed
  -h, --help             show this message

To find an id: peer status --all.
`,
	"receipt": `usage: peer receipt <id> [--json]

  --json      one JSON object
  -h, --help  show this message

Print what was recorded about a run: model, usage, source and attachments. The
answer is not opened.
`,
	"ack": `usage: peer ack <id>... [--undo]
       peer ack <id> --turn <n>
       peer ack --all [--undo]

  --turn <n>  mark only the turn you reviewed. A newer turn stays unseen
  --all       every finished engagement; running ones are skipped
  --undo      put it back on the list; --unack does the same
  -h, --help  show this message

Mark finished work as seen. It leaves peer status and peer watch.
`,
	"role": `usage: peer role list | show <name> | check <name>

  list [--json]            the roles you can name
  show <name>              print a role file
  check <name> [--json]    which seats would run it; calls no model
  -h, --help               show this message

A role is a persona and the limits it runs under. Use it with --role. The long
help has the file format and policy.yaml.
`,
	"seat": `usage: peer seat list | add | upgrade | rollback | remove | gc

  list [--json]            which seats run a stored copy
  add <seat>               copy the installed CLI and run that copy
  upgrade <seat>           copy it again after you update it
  rollback <seat>          go back to the copy before this one
  remove <seat>            run the installed CLI again
  gc [--dry-run]           delete copies that are not in use
  --from <path>            add, upgrade: copy this CLI instead
  --accept-untested        add, upgrade: store an untested version
  --to <id>                rollback: pick a stored copy
  -h, --help               show this message

Keep a fixed copy of a seat's CLI, so an update cannot change it under you.
`,
	"reap": `usage: peer reap [--dry-run] [--force] [--json]

  --dry-run   list what would be removed, with sizes
  --force     also remove unmerged worktrees, after bundling the branch
  --json      one JSON object (schemas/peer-reap.v1.json)
  -h, --help  show this message

Remove finished hire worktrees and their branches. Worktrees with uncommitted
changes are never removed. Ignored files go with the worktree. Same as
peer hire reap.
`,
	"watch": `usage: peer watch [<id>] [flags]

  --replay              start with what is already true
  --once                check once and exit
  --interval <seconds>  time between checks
  --max-polls <n>       stop after n checks
  --control-only        accepted; this is the only mode
  -h, --help            show this message

Print one PEER_ATTENTION line when an engagement finishes, fails or goes quiet.
Read peer status before acting on it.
`,
	"wait": `usage: peer wait <id> [--timeout <duration>] [--json]

  --timeout <duration>  stop waiting after this long, such as 30s or 10m
  --json                one JSON object
  -h, --help            show this message

Exits 0 when the engagement ends, even if it failed. Exits 6 on timeout, and
the engagement keeps running.
`,
	"events": `usage: peer events <id> [--since <cursor>] [--limit <n>] [--json]

  --since <cursor>  only events after this cursor
  --limit <n>       at most n events, newest kept (default 20)
  --json            one JSON object
  -h, --help        show this message

Print the raw event log. It contains unreviewed seat and tool output.
`,
	"ledger": `usage: peer ledger seats [--since 24h] [--json]
       peer ledger bead <bead-id> [--json]

  --since <window>  seats: how far back to look
  --json            a JSON array
  --dir <root>      deprecated; set PEERROBOTS_DIR
  -h, --help        show this message

Usage by seat or by bead, with how many turns reported it.
`,
	"install": `usage: peer install mcp [--runtime <name>] --dry-run

  --runtime <name>  json (default), claude-code, claude-desktop or codex
  --dry-run         print the setup; nothing is changed
  -h, --help        show this message

Print the MCP setup for a host. Add it to the host yourself; without --dry-run
the command exits 3.
`,
	"bridge": `usage: peer bridge contract-version

  -h, --help  show this message

Print the bridge contract version this build implements. For the version
installed on a host, run peer-setup detect.
`,
	"plugin": `usage: peer plugin emit --host <id> --payload <dir> --out <dir> [flags]

  --host <id>                 claude or agy
  --payload <dir>             plugin payload to read
  --out <dir>                 directory to write
  --host-version <version>    host version to record
  --marketplace <dir>         also write marketplace.json (claude only)
  --marketplace-name <name>   marketplace name
  --marketplace-owner <name>  marketplace owner
  -h, --help                  show this message

Build the plugin for one host.
`,
	"mcp-serve": `usage: peer mcp-serve [--allow-workdir <dir>]...

  --allow-workdir <dir>  a project folder calls may use; repeatable, absolute
  -h, --help             show this message

Serve MCP over stdio. Your host starts this; run by hand, it waits for a client
on stdin.
`,
	"completion": `usage: peer completion <bash|zsh|fish|powershell>

  -h, --help  show this message

Print a completion script for one shell.
`,
	"version": `usage: peer version [--json] [--components]

  --json        one JSON object
  --components  versions of every part of this build
  -h, --help    show this message

Untagged and modified builds cannot write shared state.
`,
	"doctor": `usage: peer doctor [--json]

  --json      one JSON object (schemas/doctor.v1.json)
  -h, --help  show this message

Check which seats are installed and signed in, and test each ready seat's
limits with a scripted model on this computer. Makes no model call. Exits 0
when every installed seat is ready, 8 otherwise.
`,
	"harness": `usage: peer harness <hook>

  pretooluse | subagentstop
  workflow-pretooluse | workflow-posttooluse | workflow-notification
  workflow-reap
  -h, --help  show this message

Host hook entry points. They read the hook payload on stdin.
`,
	"help": `usage: peer help [<verb> | <topic>] [--long]
       peer help seats --why [--json]

  --long      every flag, limit and example
  --why       seats: what holds each limit
  --json      with --why: one JSON object
  -h, --help  show this message
`,
}

func defaultHelpBody(name string) string {
	if body, ok := defaultVerbHelp[name]; ok {
		if name == "hire" {
			body = strings.Replace(body, "HIRE_SEATS", strings.Join(askseat.HireSeats, " or "), 1)
		}
		return strings.TrimRight(body, "\n") + "\n\nMore: peer help " + name + " --long\n" + exitHelpLine
	}
	body, _ := helpBody(name)
	return body
}
