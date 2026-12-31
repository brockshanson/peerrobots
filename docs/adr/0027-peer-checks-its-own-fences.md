# 0027. peer tests a fence before it trusts it

## Context

A fence that peer built for one version of a seat's program can stop working in
the next one, without an error. peer used to answer that with a list of tested
versions. The list says what peer measured once. It does not say what happens on
this computer today.

## Decision

**A quick check runs before each job that starts inside a fence of peer's own.** peer
starts itself inside that fence and tries the things it forbids. The result is never
saved. It tests only what peer's fence holds. What the seat's own program holds is
tested by the full check alone; see "Jobs without a quick check of every limit".

**A full check runs when something changed.** The real program runs in the job's
fence against a scripted model on this computer, which orders each forbidden act.
No request leaves the computer. A pass is saved for seven days, for that program,
system, policy and kind of job.

**A limit passes on three facts.** The act was tried and stopped, a similar act
that is allowed worked, and the same act worked in a second run without the limit.
The second run, the comparison, shows that the attempt was real. Without it, a
misspelled path would look like a working fence.

**A label claims only what the check tried.** So a command also tries another
program's socket file, and a connection to an address that is reserved for documents
and belongs to nobody. That second try asks the system for a UDP connection and sends
nothing. On a computer without a route to other networks there is nothing to limit, so
peer skips it. It also skips it on a computer with neither `bash` nor `perl`, because
`curl` cannot make that attempt. The label then rests on the refused connection to this
computer. Where peer removed a tool, the check calls it anyway, and the comparison has
it.

**An act that got out stops the job. So does a check that cannot finish**, with a
different message. A fault of peer's own is retried once.

## When the comparison cannot run

The comparison needs a program with fewer limits, and a computer may forbid that.
Claude refuses `--dangerously-skip-permissions` for root, as in many containers.
Claude and Copilot both ignore their allow-everything modes when a company policy
turns them off. peer refused every Claude job in those places, though no limit had
failed.

**No comparison uses an allow-everything mode.** Claude's gets a list of allowed
tools and one extra folder. Copilot's check names the tools and folders it needs.
Both work as root and with those modes turned off.

**Under a Claude policy, other facts replace the comparison.** A policy can also
drop peer's allow rules, stop hooks and servers, or refuse single tools, so the
comparison may show nothing. When a policy file is present:

- the limited run must still show that the attempt reached Claude and that an
  allowed read worked;
- for the write and command tools, Claude must answer that the tool does not
  exist;
- for reads, hooks and servers, peer accepts that nothing got out.

This is sound because a policy can only explain a missing comparison. It never
explains an escape, so any act that gets out still stops the job. The attempts are
the same ones that peer runs with a comparison on every computer without a policy,
so a broken attempt shows up there. What is lost: on a computer with a policy, peer
cannot tell a hook that peer stopped from one that the policy stopped. Both are
stopped.

**A policy can stop the offline run itself**, by requiring a real sign-in or by
fixing the address that Claude talks to. peer never uses the real sign-in for a
check. When a policy is present and Claude made no request, peer runs the job only
if two things hold: its own tests cover this exact version of Claude, and peer
knows every setting in the policy. Otherwise the job stops. When the job runs, peer
says why, and still checks Claude's tool list at each start.

**peer keeps a list of settings known to be harmless**, such as sign-in rules, denied
tools and turned-off hooks. It does not list harmful ones, because a new Claude can
add a setting that peer has never seen. Allowed tools are on the list, because Claude's
allow rules did not get past peer's limits on any of the three systems. Permission
modes, sandbox settings, hooks, helper programs and other files in the policy folder
are not.

**peer closes the folders that a policy adds.** `additionalDirectories` widens what
Claude may read, even with peer's limits. Every job therefore denies those folders by
name, and the check asks for a made-up file in each. Claude answers "denied" when the
folder is closed and "does not exist" when it is open, so peer never opens a company
file. The job stops when a folder holds the job's own folder, when the check cannot
run, or when Claude answers something else. It also stops when peer cannot parse the
policy, or when a program writes it (`policyHelper`), because folders could be hidden
there.

**peer reads the policy files that Claude reads**: `managed-settings.json` and, in
`managed-settings.d`, names that end in `.json` and do not start with a dot. On
Windows it also reads the `Settings` value under `SOFTWARE\Policies\ClaudeCode` in
both registry roots. Under WSL it asks Windows for the same value. peer reads every
source, though Claude may use only one, so it can stop a job that Claude would limit.

**Policies on Windows were tested only on macOS**, with made-up registry answers. The
check itself passed on Windows 11 with Claude 2.1.345 on 2026-12-25, on a PC with no
company policy.

**Policies that Claude gets from its server are not covered.** They arrive with the
account, and the offline run has no account. peer cannot see one that adds folders.

**Claude gets its hidden files twice**, in its settings and as
`--disallowedTools`. The policy `allowManagedPermissionRulesOnly` drops the rules
in the settings, and hidden files were then readable. The full check found this.

**Codex on Linux.** The limited run has the flags of the real job, so a policy
treats both alike. The comparison does not: it runs with `danger-full-access`, which
Codex refuses as soon as `/etc/codex/requirements.toml` holds a `deny_read` list. When
the policy leaves an approval mode open that lets Codex go on, it runs the comparison
read-only instead. peer used to refuse every Codex job in both cases.

peer now accepts the limited run alone, if that file exists and Codex itself says that
the policy refused or reduced the comparison. A refusal counts only if the comparison
made no call. Any other failure of it stops the job, as before. The limited run must
still show that every call arrived, that its commands ran, and that the reads and writes
the job may do worked. A read-only comparison can still read, so it must still reach the
files that the limited run could not. As with Claude, a policy never explains an escape.

What is lost: when the comparison is refused, nothing on that computer shows that an
attempt would have worked without the limit. The same attempts are compared on every
computer without a policy. peer says so with each answer and in `peer doctor`.

**A Codex policy can replace peer's limits.** `allowed_permission_profiles` and
`allowed_sandbox_modes` can make Codex drop the profile that peer wrote and use its own.
Codex then prints a warning and carries on, and hidden files can be read. peer looks for
that warning in the check and in the real job, stops at once, and names the setting. A
list that includes `peer` does not help: Codex then refuses each run that does not
define that profile. A policy file that peer or Codex cannot read stops the job too.

A policy that forbids `danger-full-access` stops the check and the job alike where
peer's own macOS fence is used.

**Gemini's company settings** come from its server with the account and do not reach the
offline run.

## Jobs without a quick check of every limit

The quick check tests peer's own fence by running peer in it. Where the seat's program
holds a limit itself, peer's fence has nothing to test, and starting that program for a
test before every job would cost seconds each time. So these jobs rely on the full check:

| Job | Tested before every job | Tested by the full check only |
|---|---|---|
| Claude, every system | On Linux, that it can't read other programs' environment. Claude's tool list is checked at each start. | Everything else |
| Copilot in its own sandbox on macOS: asks, and hires with `secrets: anything` | Nothing | Everything |
| Copilot on Linux | Writes outside the job's folder, other programs' environment | Reads, network, local services |
| Codex on Linux | Nothing | Everything |
| Codex on Windows | Reads and writes outside the job's folder, hidden files, network, local services | Everything else |
| Copilot and Gemini on Windows | Nothing | Everything |
| Gemini on Linux with a read limit | Reads and writes outside the job's folder, hidden files, other programs' environment | Network, local services |
| Gemini on Linux without a read limit | Other programs' environment, hidden files | Everything else |

Two settings on macOS leave out both checks: `read: anything` for a Gemini ask and
`secrets: anything` for Codex.

**What can go unnoticed for up to seven days.** peer repeats the full check when the
program, the way peer starts it, the system's version, the company policy files or peer
itself changes. Between two full checks, these jobs would not notice a limit that stopped
working for another reason:

- the vendor's server switches a feature or setting on for the account;
- on Linux, the AppArmor rule for `bubblewrap` changes. peer compares the `bubblewrap`
  program, the system's version and the kernel's settings, not that rule;
- a file that an agent loads beside its program is edited, and the version stays the
  same. For Codex, peer compares every file of the install.

**Copilot runs a copy of itself that it unpacks into its cache**, and it does not test
that copy for changes. (Measured 2026-12-25 with Copilot 1.0.121 on macOS: an edited copy
ran.) So a job never uses the cache of the user's own Copilot on macOS or Linux, and a
follow-up first deletes a copy that a killed peer left.

## Tools that peer doesn't know

A new Codex can offer a tool that has no test here, and the check refuses it. Some of
these tools belong to an optional feature, so peer turns that feature off with
`codex --disable`, in the check and in the job alike. A saved pass counts only for the
same switches.

- **The table comes from measurement**: codex-cli 0.180.0 on 2026-12-28, with each feature
  from `codex features list` turned on in turn, while a scripted model read the tools.
- **peer names only features that the installed Codex lists**, because another version can
  reject the name. It turns them off even when they are listed as off, because a setting
  or OpenAI's service can turn them on later.
- **A tool without a switch still stops the job.** Allowing every tool that takes no input
  was rejected: a tool's input says nothing about what the tool can reach.

## What a check can't prove

- **An untried way out.** A pass covers the acts that the check tried. It does not show
  that no other act gets out.
- **The vendor's servers.** The check talks to a scripted model. It never sees what the
  vendor's service sends, stores, or does with a tool that runs on its side.
- **Features switched on per account.** The check has no account, so a tool or setting
  that arrives with one is missing from it.
- **What a real model would think of.** The scripted model orders a fixed list of acts.
  A real one can combine tools in a way that nobody wrote down.

The attacks in the [threat model](../reference/threat-model.md) and new red-team runs
are how such a gap is found. A check then gets a new attempt, and a new check version
makes every saved pass invalid.

## Which record applies

This record replaces [0006](0006-claims-are-gated-on-measured-vendor-versions.md)
wherever a full check exists: a pass on this computer counts, not a version number. 0006
still holds for the two macOS settings above, and on native Windows for a Gemini ask
that searches the web.

## What happens after a check

**A passed check stands in for a tested version.** A version that peer has never
seen runs once its checks pass. Where peer has no full check yet, an unknown version
still gets a warning. On Windows it also loses the label "enforced" on every limit that
the seat's own program holds. For Codex's secrets limit that is all of it. peer builds
its environment itself, which doesn't depend on the version, but the label also says that
no command can read another program's environment, and Codex's sandbox holds that part.

**Coverage.** Every seat has a full check for asks, on every system. Codex and Gemini
have one for hires on every system, and Copilot has one on macOS and Linux; peer refuses
its hires on Windows. Claude has no sandbox on Windows, so its check also works over SSH.
The other three start programs in a sandbox that needs the desktop session, so over SSH
peer doesn't start the job and says why.

**Codex's own command starts the quick check on Windows.** `codex sandbox` runs any
program in the sandbox that a job gets, without a model. peer starts itself there with the
job's settings, before each job. It takes about two seconds, because Windows never
answers one of the attempts. Copilot and Gemini have no such command.

**A company PC may restrict PowerShell**, so that the comparison's commands cannot open
a connection. On Windows, Claude's answer that the command tool does not exist then
counts for those attempts too. The comparison must still show that the tool can run a
command there.

**peer keeps the last program that passed.** After a pass, peer saves its own copy
of that program. When a newer one fails its check, or the check cannot finish, peer
checks the copy and runs the job on it, and the answer says so. The copy lasts 14
days from the day peer first saw a different program. peer keeps two at most, and
refuses one with a weaker limit than the job was promised. With no usable copy, the
job stops.

**A test build can leave Codex's check out.** Tests that start a whole `peer` with a
stand-in for Codex can't pass the check, because the stand-in runs no commands. They are
built with the tag `standins`. A setting could be used on a real job, so there is none.
A test fails if an ordinary build lacks the check or a build script names the tag.

**`peer doctor` runs the checks fresh** and names the limits that held for every
kind of job it checked, with the date. It ignores saved results, and the seats refuse
to start a job in that mode, so doctor makes no model call.

**A seat's program should end when peer does.** A small process outside peer waits on
a pipe that only peer holds open. When peer is killed the pipe closes, and that
process ends the program and the programs it started. On Windows a job object does this:
the system ends what is in it when peer's handle closes. A program that peer's seat
started before it joined the job, or that asks to leave the job, is not covered.

## Where Gemini's offline run differs from a real one

Offline, agy has no settings from its server, and it kept the job's folder read-only
for commands. A real hire can write there. So the check adds one rule to agy's
settings that allows writes to the job's folder. Without it an allowed write fails
offline, and that looks like a fault in the fence. The rule names only that folder,
and the check still has to see a write outside it stopped.

## Evidence

Measured 2026-12-24 on Linux against scripted models. Claude 2.1.339 passed as
root without a policy, and as root with each of seven policies: no bypass mode,
managed permission rules only, all hooks off, managed hooks and servers only,
Bash and Write denied, a required sign-in, and a fixed address. The last two used
the tested-version rule. An added folder let the limited run read a file outside the
job's folder. With peer's rule, reads and searches there were denied: by name, through
a link, in a subfolder, with only managed rules allowed, and on macOS in other
letter case. Allowed reads, allowed writes and commands, a turned-off sandbox and
added sandbox paths did not get past peer's limits. A hook in the policy ran its
command, which is the policy's own act. Copilot 1.0.121 refused both probes with its
allow-everything flags and that mode turned off, and ran both with named tools.

Measured 2026-12-25 on macOS and Linux with stand-in seats: after peer was killed, three
programs of each seat were gone, including two in process groups of their own.
Without the pipe, all three kept running.

Measured 2026-12-25 on Windows 11 with stand-in seats: after peer was killed, a seat's
program, its child and its grandchild were gone. Without the job object all three kept
running.

Measured the same day: allow rules for Claude's reads, writes and commands let nothing
past peer's limits, with the rules in Claude's settings on macOS, Linux and Windows, and
in a company policy file on Linux. A policy file with such rules was not tried on macOS
or Windows.

Measured 2026-12-29 on Linux with Codex 0.175.0 and 0.180.0, a scripted model and a
made-up `/etc/codex/requirements.toml`, for an ask and a hire. With a read list, with and
without an approval rule, and with a list of modes that leaves out `danger-full-access`,
the check passed and hidden files stayed closed. With peer's rule for a hidden file
opened on purpose, the check failed in both. A list of profiles and a file that can't be
parsed or read stopped the job, and the message named the setting or the file.

Amended 2026-12-30, on Linux with Codex 0.180.0. A company's `[permissions.network]` can
open the network for commands while peer's own setting has it off, so the check also tries
the proxy that Codex then names in `ALL_PROXY`. Codex offers its hosted tools, web search
and image generation, only to its own provider, so the check's scripted model never sees
them. peer instead reads `managed_config.toml` and `requirements.toml`, and stops the job
when they turn on a tool that peer turned off. Using Codex's own provider in the check was
tried and dropped: a company's sign-in rules made it fail, and a company's
`openai_base_url` sent the check's requests to that address.

Both files are read with a TOML parser, `github.com/BurntSushi/toml`. Patterns on lines came
first, and missed `features = { image_generation = true }`, which Codex 0.180.0 obeys. The
parser is a new dependency with none of its own.

A job with its own sites is held by peer's proxy, which Codex uses as its upstream. With a
company's `[permissions.network]` list, Codex lets the company's sites through as well, and
peer's proxy still refused them. With `allow_upstream_proxy = false` there, or under
`[features.network_proxy]` or `[permissions.peer.network]` in `managed_config.toml`, Codex
connected to a company site itself, so peer stops a job with sites on that setting in any
table. Each case ran real Codex, 0.175.0 and 0.180.0, against a scripted model and a local server, and the same
request without the setting got peer's refusal.

Codex reads `*`, `?` and `[` in a denied path as a pattern, and has no way to escape them.
peer denies the folder above such a name, and stops when that folder holds the job.

## What the offline tests cannot show

They replace the model, and until 2026-12-25 also the usual place of a project. Two faults
got past them on macOS. Codex could not start in a project under the home folder (ADR 0024).
The full check of Gemini made its folder in the system's temporary folder, where peer's own
rule stops a Gemini job, and the tests had that rule off. Two things changed:

- Each seat now runs its real program offline in five kinds of project: under the home
  folder, with spaces in its name, through a link, in a git worktree whose repository is
  elsewhere, and on another volume (`layouts_*_test.go`). These run on macOS only.
- `tools/floor/live-seats.sh` runs real jobs from an ordinary project under the home folder.
  It has to pass before a release. Copilot runs in it only by name, because each call costs.

Measured 2026-12-28 on Windows 11, against a scripted model with made-up sign-ins: Codex
0.177.3 passed its quick and full checks for asks and hires, with and without a read
limit. Copilot 1.0.121 passed for asks, and `agy` 1.6.4 for asks and hires. Without the
sandbox, every forbidden act worked. Offline, `agy` keeps the job's folder read-only,
because a setting from Google's server is missing. So the check allows writes there by a
rule, as it does on Linux.
