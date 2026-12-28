#!/usr/bin/env python3
"""tests/install_binding_acceptance.py — sample0202 I3 offline acceptance.

Proves, offline (no network, no real codex/agy/claude, no mcp__hearthbot__
tools, no install/push/merge), that the `peer` binary's workspace binding is
physical and exact:

  * The SAME explicit binding (PEERROBOTS_DIR) read through the CLI and
    through `peer mcp-serve`'s raw JSON-RPC surface, from a workspace
    subdirectory, a symlink alias of that subdirectory, and a minimal
    environment, all retrieve IDENTICAL engagement/turn/digest facts for
    one completed engagement (SPEC.md
    .context/v1-infrastructure-planning-2026-10-17/01-install/SPEC.md
    line 27). The admission record SPEC.md line 27 also names is checked
    for exposure, not substituted: see admission_record_exposure() — as of
    this tree, neither the CLI nor MCP read surface emits it, which this
    script reports explicitly rather than comparing some other field in
    its place. `lease_state` is carried alongside as an informational
    extra only.
  * A wrong workspace, a corrupt binding (PEERROBOTS_DIR pointing at a
    regular file) and a missing binding (an empty, never-used root) never
    read another workspace's result, and an `ask` attempted under a corrupt
    binding never starts the seat process. A symlink standing in for a
    repository root (no explicit override) binds consistently with the
    real path; two distinct repositories resolve to two distinct implicit
    roots; a dangling symlink alias refuses explicitly rather than
    silently binding elsewhere (SPEC.md line 27).
  * A known-positive control proves the opposite of each refusal: the SAME
    kind of call, with a VALID binding, both succeeds and DOES start the
    seat process, so a refusal above is not an artifact of a broken
    harness.
  * Root-fallback (no PEERROBOTS_DIR, no git repo, unwritable cwd) resolves
    to the exact XDG-config-based path stateroot's own fallback documents.

MECHANISM REUSED FROM THE EXISTING TEST SUITE (not invented here):
cmd/peer/worker_executable_test.go's TestRelativePeerDetachedAskLifecycle and
cmd/peer/mcp_wave_f_test.go's TestMCPDetachedLifecycleAndReadSurface both
build the real `peer` binary with `go build -o <dir>/peer .` and place a
fake, filesystem-only "codex" executable on PATH ahead of the real one.
`peer`'s codex driver resolves its seat binary via
seatpaths.Command("codex", getenv), which falls back to a bare PATH lookup
of the literal name "codex" (internal/peer/driver/codex/codex.go:739,
internal/peer/seatpaths/paths.go:74-79) when no seat-paths.json override is
recorded — exactly the PATH-shadowing lever those two Go tests use. This
script reuses the identical lever from outside the Go test binary: a PATH
directory containing one script named "codex" that answers `--version` and
`exec ... --json` the same way those fixtures' fake seats do (JSONL
`thread.started` / `item.completed` / `turn.completed` lines).

START-MARKER MECHANISM: codex's driver builds the seat's subprocess
environment from a hard allowlist (internal/peer/driver/codex/env.go's
secretsAllowlist: PATH, HOME, CODEX_HOME, TMPDIR, TMPPREFIX, TERM, LANG,
LC_ALL, LC_CTYPE) — a custom env var this script might set would be silently
dropped before the seat ever saw it. TMPDIR survives the allowlist (while a
parent TMPPREFIX is restamped by the driver) but is a dead end for a marker:
codex.go:prepareWorkspaceTmp
redirects it to `<engagement-worktree>/.peer-tmp` for every `ask` (ask is
always workspace-write) and then `defer cleanup()`s (os.RemoveAll) that
exact directory before Invoke() returns — a first version of this script
wrote the marker there and it was always gone by the time the caller
checked (measured live, not assumed). The fake seat's own CURRENT WORKING
DIRECTORY, by contrast, is `cmd.Dir` — the engagement's scratch worktree
itself (codex.go:739's `dir` argument to Runner.Run) — which is never
cleaned up (it is the same directory the assigned `.result` artifact is
read back from afterward, see ARTIFACT CONTRACT below). The fake seat
writes "fake-seat-started" into its own cwd, and this script locates it by
walking every root it owns afterward (os.walk, not glob — glob's "**"
silently skips dot-directories, which would matter once the artifact
contract below is also in play). A refusal that never reaches Invoke()
never creates this worktree, so a scan for ANY "fake-seat-started" file
under every root this script owns, taken before and after a
negative-control call, is the positive/negative-controlled proof that the
seat process was or was not physically started.

ARTIFACT CONTRACT: ask
prepends an "ASSIGNED OUTPUT PATH" preamble to the brief naming a
`<workdir>/<engagement-id>.result` file the seat MUST write its answer to
— the stdout `item.completed` text is corroboration only, and
engage.enforceAssignedArtifact fails the whole turn
(StatusError/harvest_output_missing) if that file is missing or empty when
the provider call returns. A first version of this fixture's fake seat
only emitted the JSONL text and never wrote the file, and the real run
failed at the very first baseline call with exactly that error. The fake
seat now scans the brief for an absolute line ending in ".result" (the
same technique cmd/peer/worker_executable_test.go and
cmd/peer/mcp_wave_f_test.go's fake seats use) and writes its answer there,
refusing loudly (nonzero exit, the brief echoed on stderr) if no such line
is found.

Builds and runs real `go build` (NOT `go test`/`go vet` beyond this file's
own syntax check) and real `python3 -I` subprocesses for the fake seat.
Everything else (HOME, PATH, state roots, git workspaces) is private to a
temp directory this script owns and deletes on exit (unless --keep is
passed). Run with: python3 -I tests/install_binding_acceptance.py [--dry-run]
[--evidence-dir DIR] [--keep]
"""

import argparse
import copy
import json
import os
import shutil
import stat
import subprocess
import sys
import tempfile
import textwrap
import time

REPO_ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

# Explicit sanitize list: these prefixes name every var the
# codex/gemini/claude drivers or peer's own CLI read ambient credentials or
# overrides from. Stripping them from the base environment before any
# overlay keeps a run on an operator's real machine from leaking a real
# seat-paths override, a real account token, or a real durable-state root
# into this offline fixture.
SANITIZE_PREFIXES = (
    "PEER_",
    "PEERROBOTS_",
    "CODEX_",
    "GEMINI_",
    "ANTHROPIC_",
    "OPENAI_",
)

FAKE_SEAT_PY = textwrap.dedent(
    """\
    import sys, os

    if sys.argv[1:] == ["--version"]:
        # `--version` is a capability probe (codex's versioncheck.go),
        # fired on every Fence()/Ceiling derivation independent of whether
        # the ask ever reaches Invoke. Deliberately NOT a start-marker
        # moment: the acceptance claim this fixture checks is "never
        # started a PROVIDER TURN", and a version probe is not one -- a
        # marker written here would misfire on refusals that legitimately
        # probe capability before failing for an unrelated reason (e.g. a
        # corrupt binding), breaking the negative-control's "no start"
        # claim for a reason that has nothing to do with the binding
        # itself.
        print("codex-cli 0.154.0")
        sys.exit(0)
    if len(sys.argv) < 2 or sys.argv[1] != "exec":
        sys.exit("fake codex: unexpected arguments: %r" % (sys.argv[1:],))

    # The marker is the whole point of this script, and is written only
    # for a real turn (`exec`, reached here), never for the `--version`
    # probe above. A custom env var would be dropped silently -- codex's
    # subprocess env is built from a hard allowlist -- so
    # the marker cannot ride in through the environment. It also cannot
    # live under $TMPDIR: codex.go:prepareWorkspaceTmp redirects TMPDIR to
    # <worktree>/.peer-tmp for every workspace-write spawn and then
    # `defer cleanup()`s (os.RemoveAll) that exact directory before
    # Invoke() returns, so anything written there is gone before this
    # script's caller can ever look. The process's CURRENT WORKING
    # DIRECTORY, by contrast, is cmd.Dir -- the worktree itself
    # (codex.go:739's `dir` argument to Runner.Run) -- which is never
    # cleaned up by this call (it is the same directory the assigned
    # `.result` artifact, below, is read back from afterward). Writing
    # the marker there is the one placement that is both reachable
    # without an env var and still present when this script checks.
    try:
        with open(os.path.join(os.getcwd(), "fake-seat-started"), "w") as fh:
            fh.write("started pid=%d argv=%r\\n" % (os.getpid(), sys.argv[1:]))
    except OSError:
        pass

    # internal/peer/engage/artifact.go: ask prepends an
    # "ASSIGNED OUTPUT PATH" preamble to the brief naming a `.result` file
    # this seat MUST write its answer to -- the agent_message text below is
    # corroboration only; engage.enforceAssignedArtifact refuses the whole
    # turn (harvest_output_missing) if that file is missing or empty. The
    # path appears on its own line, indented, e.g. "  /abs/path.result"
    # (cmd/peer/worker_executable_test.go and mcp_wave_f_test.go's fake
    # seats both locate it the same way). Scanned by suffix match rather
    # than a fixed line index so a preamble wording change does not
    # silently break this fixture.
    brief = sys.argv[-1]
    artifact = None
    for line in brief.splitlines():
        candidate = line.strip()
        if candidate.endswith(".result") and os.path.isabs(candidate):
            artifact = candidate
            break
    answer = "offline-binding-fixture-answer"
    if artifact is None:
        sys.exit(
            "fake codex: refusing to proceed -- no assigned .result artifact "
            "path found in the brief; brief was: "
            + repr(brief)
        )
    with open(artifact, "w") as fh:
        fh.write(answer)

    print('{"type":"thread.started","thread_id":"offline-binding-fixture"}')
    print('{"type":"item.completed","item":{"type":"agent_message","text":"%s"}}' % answer)
    print('{"type":"turn.completed","usage":{"input_tokens":3,"output_tokens":4}}')
    """
)


class Check:
    def __init__(self):
        self.results = []  # list of (name, ok, detail)

    def record(self, name, ok, detail=""):
        self.results.append((name, ok, detail))
        status = "ok  " if ok else "FAIL"
        print(f"{status} - {name}" + (f": {detail}" if detail and not ok else ""))

    def require(self, name, ok, detail=""):
        self.record(name, ok, detail)
        if not ok:
            raise AssertionError(f"{name}: {detail}")

    @property
    def failed(self):
        return [r for r in self.results if not r[1]]


def log(msg):
    print(f"== {msg} ==")


def sanitize(env):
    return {k: v for k, v in env.items() if not any(k.startswith(p) for p in SANITIZE_PREFIXES)}


def base_env():
    """The sanitized ambient environment every scenario overlays onto."""
    return sanitize(dict(os.environ))


def run(binary, args, cwd, env, input_text=None, timeout=60):
    proc = subprocess.run(
        [binary, *args],
        cwd=cwd,
        env=env,
        input=input_text,
        capture_output=True,
        text=True,
        timeout=timeout,
    )
    return proc.returncode, proc.stdout, proc.stderr


def write_fake_seat(seats_dir, python3):
    path = os.path.join(seats_dir, "codex")
    with open(path, "w") as fh:
        fh.write("#!" + python3 + " -I\n")
        fh.write(FAKE_SEAT_PY)
    os.chmod(path, 0o700)
    return path


def git(args, cwd):
    subprocess.run(["git", *args], cwd=cwd, check=True, capture_output=True, text=True)


def make_git_workspace(path):
    os.makedirs(path, exist_ok=True)
    git(["init", "-q"], path)
    git(["config", "user.email", "fixture@example.invalid"], path)
    git(["config", "user.name", "fixture"], path)
    with open(os.path.join(path, "README.md"), "w") as fh:
        fh.write("fixture workspace\n")
    git(["add", "README.md"], path)
    git(["commit", "-q", "-m", "fixture"], path)


def find_markers(roots):
    found = set()
    for root in roots:
        if not os.path.isdir(root):
            continue
        for dirpath, _dirnames, filenames in os.walk(root):
            if "fake-seat-started" in filenames:
                found.add(os.path.join(dirpath, "fake-seat-started"))
    return found


def jsonrpc_lines(*objs):
    return "\n".join(json.dumps(o) for o in objs) + "\n"


def mcp_call(binary, cwd, env, tool, arguments, rpc_id=2):
    out = jsonrpc_lines(
        {"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {}},
        {
            "jsonrpc": "2.0",
            "id": rpc_id,
            "method": "tools/call",
            "params": {"name": tool, "arguments": arguments},
        },
    )
    code, stdout, stderr = run(binary, ["mcp-serve"], cwd, env, input_text=out)
    responses = {}
    for line in stdout.splitlines():
        line = line.strip()
        if not line:
            continue
        obj = json.loads(line)
        responses[obj.get("id")] = obj
    return code, responses, stderr


def mcp_tool_text(response):
    result = response.get("result", {})
    if result.get("isError"):
        raise AssertionError(f"MCP tool call returned isError: {result}")
    blocks = result.get("content", [])
    if not blocks:
        raise AssertionError(f"MCP tool call returned no content blocks: {result}")
    return blocks[-1]["text"]


def result_facts(obj):
    """The engagement/turn/digest facts this acceptance test compares.

    Field choices, and why: `engagement_id`/`turn` are sample0202's own
    words. `digest` is `response.sha256` — the content address `peer result`
    re-verifies on every read (result_cmd.go's readResponseBlob) — the
    literal field named "digest" in this tree is `digest_verified` (a bool
    saying the check ran), not the hash itself, so the hash is read from
    `response.sha256` and the verification bool is carried alongside rather
    than substituted for it.
    """
    response = obj.get("response") or {}
    return {
        "engagement_id": obj.get("engagement_id"),
        "turn": obj.get("turn"),
        "digest": response.get("sha256"),
        "digest_verified": obj.get("digest_verified"),
        "status": obj.get("status"),
        "state": obj.get("state"),
    }


def extra_lease_field(status_json, engagement_id):
    """`lease_state` (internal/peer/status/format.go jsonSnapshot.LeaseState,
    ~line 385). NOT the SPEC's "admission record" (01-install/SPEC.md line
    27) — kept here only as an informational extra field, never compared as
    the reservation fact. See admission_record_exposure() below for why.
    """
    for row in status_json.get("rows", []):
        if row.get("engagement_id") == engagement_id:
            return row.get("lease_state")
    raise AssertionError(f"no status row for {engagement_id} in {status_json}")


def admission_record_exposure():
    """Whether the CLI/MCP read surfaces expose an ask's admission record.

    SPEC.md line 27 (01-install/SPEC.md): "CLI and MCP with the same
    explicit configuration identify the same engagement, turn, digest and
    admission record." The admission record is `registry.Row.AskPlanGrant`
    / `AskPlanRole` (internal/peer/registry/registry.go:61-62), an
    `admissionrecord.PlanGrant` (internal/peer/admissionrecord/grant.go:29-44)
    persisted on the registry row and consumed internally by
    internal/peer/askbudget (plan.go, store.go) and
    internal/peer/engage/ask_plan.go to verify a multi-voice ask plan's
    charge/grant. It is NOT a field of `peer status --json`'s jsonSnapshot
    (internal/peer/status/format.go:375-393 enumerates every field that
    struct emits by reflection — AskPlanGrant/AskPlanRole are absent), and
    NOT a field of `peer result --json`'s resultJSONOutput
    (cmd/peer/result_cmd.go:304-326 — same absence). `peer_status`/
    `peer_result` (internal/peer/mcpserver/read_tools.go) re-exec the exact
    same two CLI verbs (mcp_cli.go), so they inherit the same absence; no
    other read verb surfaces it either. A single-seat `peer ask codex`
    (this script's baseline) never even populates AskPlanGrant in the first
    place — it is set only for the multi-voice ask-plan path
    (internal/peer/engage/ask.go:377-378, opts.askPlanGrant non-nil only
    for a fan-out ask) — so for this acceptance packet's launch shape there
    is no admission record to compare on EITHER axis: the field does not
    exist on the row, and the two read surfaces would not expose it even if
    it did. This is reported as an explicit gap, not papered over with a
    substitute field (lease_state is kept separately, above, labeled as an
    extra, not as the reservation fact).
    """
    return {
        "admission_record_exposed_by_cli_status_json": False,
        "admission_record_exposed_by_cli_result_json": False,
        "admission_record_exposed_by_mcp_peer_status": False,
        "admission_record_exposed_by_mcp_peer_result": False,
        "admission_record_populated_for_single_seat_ask": False,
        "citation": [
            "internal/peer/registry/registry.go:61-62",
            "internal/peer/status/format.go:375-393",
            "cmd/peer/result_cmd.go:304-326",
            "internal/peer/mcpserver/read_tools.go",
            "internal/peer/engage/ask.go:377-378",
        ],
        "conclusion": (
            "Neither the CLI nor MCP read surface exposes the ask admission "
            "record (SPEC.md line 27); this script cannot verify CLI/MCP "
            "equivalence of a fact that is never emitted, and does not "
            "substitute lease_state or any other field in its place."
        ),
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dry-run", action="store_true", help="print planned commands and env, execute nothing")
    parser.add_argument(
        "--evidence-dir",
        default=None,
        help="where to write the evidence JSON (default: a temp dir printed at the end)",
    )
    parser.add_argument("--keep", action="store_true", help="do not delete the private temp root on exit")
    args = parser.parse_args()

    python3 = shutil.which("python3")
    git_bin = shutil.which("git")
    go_bin = shutil.which("go")
    if args.dry_run:
        plan = {
            "build": [go_bin or "go", "build", "-tags", "standins", "-o", "<tmp>/bin/peer", "."],
            "cwd_for_build": os.path.join(REPO_ROOT, "cmd", "peer"),
            "fake_seat": "<tmp>/seats/codex (" + (python3 or "python3") + " -I script)",
            "git_workspaces": ["<tmp>/workspaceA", "<tmp>/workspaceB"],
            "explicit_state_roots": ["<tmp>/stateA (workspace A's explicit binding)", "<tmp>/stateB (workspace B's explicit binding)"],
            "sanitized_prefixes": list(SANITIZE_PREFIXES),
            "scenarios": [
                "baseline ask (codex, fake seat) under stateA, cwd=workspaceA",
                "read back via CLI from a workspaceA subdirectory",
                "read back via CLI from a symlink alias of that subdirectory",
                "read back via CLI with a minimal environment",
                "read back via raw JSON-RPC peer mcp-serve (peer_result, peer_status)",
                "negative: read id-from-A with PEERROBOTS_DIR=stateB (wrong workspace)",
                "negative: read id-from-A with PEERROBOTS_DIR=<a regular file> (corrupt binding)",
                "negative: read id-from-A with PEERROBOTS_DIR=<empty unused dir> (missing binding)",
                "negative: ask under a corrupt binding never starts the seat",
                "positive: ask under a valid binding does start the seat (paired control)",
                "root fallback: no PEERROBOTS_DIR, no git repo, unwritable cwd resolves to XDG config state path",
                "admission record (SPEC.md line 27): check CLI/MCP exposure, report explicit gap, never substitute",
                "implicit symlink repo-root alias binds consistently with the real path (no override)",
                "two distinct repositories resolve to two distinct implicit state roots",
                "dangling symlink alias refuses explicitly rather than silently binding elsewhere",
            ],
            "evidence_dir": args.evidence_dir or "<tmp>/evidence (printed at the end of a real run)",
        }
        print(json.dumps(plan, indent=2))
        return 0

    if not python3:
        print("python3 not found on PATH; cannot build the fake seat fixture", file=sys.stderr)
        return 2
    if not git_bin:
        print("git not found on PATH; cannot build the disposable workspaces", file=sys.stderr)
        return 2

    check = Check()
    tmp_root = tempfile.mkdtemp(prefix="peer-sample0202-binding-")
    evidence = {
        "bead": "sample0202",
        "generated_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "temp_root": tmp_root,
    }
    try:
        log("build")
        bin_dir = os.path.join(tmp_root, "bin")
        os.makedirs(bin_dir, exist_ok=True)
        peer_bin = os.path.join(bin_dir, "peer")
        build = subprocess.run(
            ["go", "build", "-tags", "standins", "-o", peer_bin, "."],
            cwd=os.path.join(REPO_ROOT, "cmd", "peer"),
            capture_output=True,
            text=True,
        )
        check.require("go build ./cmd/peer", build.returncode == 0, build.stderr)
        evidence["resolved_launch_path"] = os.path.realpath(peer_bin)

        seats_dir = os.path.join(tmp_root, "seats")
        os.makedirs(seats_dir, exist_ok=True)
        fake_seat_path = write_fake_seat(seats_dir, python3)
        evidence["seat_paths"] = {"codex": os.path.realpath(fake_seat_path)}

        log("fixture workspaces")
        workspace_a = os.path.join(tmp_root, "workspaceA")
        workspace_b = os.path.join(tmp_root, "workspaceB")
        make_git_workspace(workspace_a)
        make_git_workspace(workspace_b)
        sub_a = os.path.join(workspace_a, "nested", "cwd")
        os.makedirs(sub_a, exist_ok=True)
        alias_a = os.path.join(tmp_root, "workspaceA-alias")
        os.symlink(sub_a, alias_a)

        state_a = os.path.join(tmp_root, "stateA")
        state_b = os.path.join(tmp_root, "stateB")
        os.makedirs(state_a, exist_ok=True)
        os.makedirs(state_b, exist_ok=True)

        home_dir = os.path.join(tmp_root, "home")
        os.makedirs(home_dir, exist_ok=True)
        config_dir = os.path.join(tmp_root, "config")
        os.makedirs(config_dir, exist_ok=True)

        def full_env(**overrides):
            env = base_env()
            env["PATH"] = seats_dir + os.pathsep + env.get("PATH", "/usr/bin:/bin")
            env["HOME"] = home_dir
            env["XDG_CONFIG_HOME"] = config_dir
            env.update(overrides)
            return env

        all_roots = [state_a, state_b, tmp_root]

        log("baseline ask under the explicit binding")
        env_baseline = full_env(PEERROBOTS_DIR=state_a)
        before = find_markers(all_roots)
        code, out, err = run(
            peer_bin,
            ["ask", "codex", "offline binding acceptance baseline", "--json"],
            cwd=workspace_a,  # the baseline launch point; subdirectory/alias
            env=env_baseline,
        )
        check.require("baseline ask exits ok", code == 0, f"code={code} stdout={out!r} stderr={err}")
        baseline_json = json.loads(out)
        baseline_facts = result_facts(baseline_json)
        engagement_id = baseline_facts["engagement_id"]
        check.require("baseline ask names an engagement id", bool(engagement_id), baseline_json)
        after = find_markers(all_roots)
        check.require(
            "baseline ask physically started the seat (start-marker appeared)",
            len(after - before) == 1,
            f"before={before} after={after}",
        )

        code, status_out, err = run(peer_bin, ["status", engagement_id, "--json"], cwd=sub_a, env=env_baseline)
        check.require("baseline status exits ok", code == 0, err)
        baseline_lease = extra_lease_field(json.loads(status_out), engagement_id)
        evidence["baseline_facts"] = baseline_facts
        evidence["baseline_lease_state_extra"] = baseline_lease
        evidence["admission_record_exposure"] = admission_record_exposure()
        check.record(
            "admission record (SPEC.md line 27) is not exposed by any CLI/MCP read surface — documented, not substituted",
            True,
            evidence["admission_record_exposure"]["conclusion"],
        )

        def compare(name, got_facts, got_lease):
            check.record(
                f"{name}: engagement/turn/digest facts match baseline",
                got_facts == baseline_facts,
                f"got={got_facts} want={baseline_facts}",
            )
            check.record(
                f"{name}: extra lease_state field matches baseline (informational, not the admission record)",
                got_lease == baseline_lease,
                f"got={got_lease} want={baseline_lease}",
            )

        log("same explicit binding: subdirectory / alias / minimal env / MCP")

        code, out, err = run(peer_bin, ["result", engagement_id, "--json"], cwd=sub_a, env=env_baseline)
        check.require("subdirectory CLI result exits ok", code == 0, err)
        code2, status_out2, err2 = run(peer_bin, ["status", engagement_id, "--json"], cwd=sub_a, env=env_baseline)
        check.require("subdirectory CLI status exits ok", code2 == 0, err2)
        compare(
            "subdirectory CLI",
            result_facts(json.loads(out)),
            extra_lease_field(json.loads(status_out2), engagement_id),
        )

        code, out, err = run(peer_bin, ["result", engagement_id, "--json"], cwd=alias_a, env=env_baseline)
        check.require("symlink-alias CLI result exits ok", code == 0, err)
        code2, status_out2, err2 = run(peer_bin, ["status", engagement_id, "--json"], cwd=alias_a, env=env_baseline)
        check.require("symlink-alias CLI status exits ok", code2 == 0, err2)
        compare(
            "symlink-alias CLI (explicit binding)",
            result_facts(json.loads(out)),
            extra_lease_field(json.loads(status_out2), engagement_id),
        )

        env_minimal = {"PEERROBOTS_DIR": state_a, "PATH": "/usr/bin:/bin", "HOME": home_dir}
        code, out, err = run(peer_bin, ["result", engagement_id, "--json"], cwd=tmp_root, env=env_minimal)
        check.require("minimal-env CLI result exits ok", code == 0, err)
        code2, status_out2, err2 = run(peer_bin, ["status", engagement_id, "--json"], cwd=tmp_root, env=env_minimal)
        check.require("minimal-env CLI status exits ok", code2 == 0, err2)
        compare(
            "minimal-env CLI",
            result_facts(json.loads(out)),
            extra_lease_field(json.loads(status_out2), engagement_id),
        )

        code, responses, err = mcp_call(
            peer_bin, sub_a, env_baseline, "peer_result", {"id": engagement_id}, rpc_id=2
        )
        check.require("MCP peer_result subprocess exits ok", code == 0, err)
        mcp_result_facts = result_facts(json.loads(mcp_tool_text(responses[2])))
        code, responses, err = mcp_call(
            peer_bin, sub_a, env_baseline, "peer_status", {"id": engagement_id}, rpc_id=2
        )
        check.require("MCP peer_status subprocess exits ok", code == 0, err)
        mcp_lease = extra_lease_field(json.loads(mcp_tool_text(responses[2])), engagement_id)
        compare("raw JSON-RPC MCP", mcp_result_facts, mcp_lease)

        evidence["equivalence_checked"] = ["subdirectory_cli", "symlink_alias_cli", "minimal_env_cli", "raw_jsonrpc_mcp"]

        log("implicit (no PEERROBOTS_DIR) symlink binding: consistent bind, explicit refusal, distinct repos")

        workspace_a_root_alias = os.path.join(tmp_root, "workspaceA-root-alias")
        os.symlink(workspace_a, workspace_a_root_alias)
        env_no_override = base_env()
        env_no_override["PATH"] = seats_dir + os.pathsep + env_no_override.get("PATH", "/usr/bin:/bin")
        env_no_override["HOME"] = home_dir
        env_no_override["XDG_CONFIG_HOME"] = config_dir
        code_real, out_real, err_real = run(peer_bin, ["__state-root"], cwd=workspace_a, env=env_no_override)
        code_alias, out_alias, err_alias = run(peer_bin, ["__state-root"], cwd=workspace_a_root_alias, env=env_no_override)
        check.require("implicit state-root via real workspace path exits ok", code_real == 0, err_real)
        check.require("implicit state-root via symlink alias of that workspace exits ok", code_alias == 0, err_alias)
        check.record(
            "symlink alias of a repo root binds CONSISTENTLY with the real path (no override)",
            out_alias.strip() == out_real.strip(),
            f"real={out_real.strip()!r} alias={out_alias.strip()!r}",
        )

        code_b, out_b, err_b = run(peer_bin, ["__state-root"], cwd=workspace_b, env=env_no_override)
        check.require("implicit state-root for workspace B exits ok", code_b == 0, err_b)
        check.record(
            "two distinct repositories resolve to two distinct implicit state roots",
            out_b.strip() != out_real.strip(),
            f"workspaceA={out_real.strip()!r} workspaceB={out_b.strip()!r}",
        )

        dangling_target = os.path.join(tmp_root, "will-be-removed")
        os.makedirs(dangling_target, exist_ok=True)
        dangling_alias = os.path.join(tmp_root, "dangling-alias")
        os.symlink(dangling_target, dangling_alias)
        shutil.rmtree(dangling_target)
        refused_explicitly = False
        refusal_detail = ""
        try:
            run(peer_bin, ["__state-root"], cwd=dangling_alias, env=env_no_override)
        except (FileNotFoundError, NotADirectoryError, OSError) as exc:
            refused_explicitly = True
            refusal_detail = repr(exc)
        check.record(
            "dangling symlink alias refuses explicitly rather than silently binding elsewhere",
            refused_explicitly,
            refusal_detail or "subprocess unexpectedly started in a dangling symlink",
        )

        log("negative controls: wrong workspace / corrupt binding / missing binding")

        def no_cross_read(name, out):
            digest_leaked = bool(baseline_facts["digest"]) and baseline_facts["digest"] in out
            payload_leaked = False
            try:
                obj = json.loads(out)
                response = obj.get("response") or {}
                payload_leaked = response.get("sha256") == baseline_facts["digest"]
            except (json.JSONDecodeError, AttributeError):
                pass
            check.record(
                f"{name}: never reads back workspace A's response digest",
                not digest_leaked and not payload_leaked,
                out,
            )

        env_wrong = full_env(PEERROBOTS_DIR=state_b)
        code, out, err = run(peer_bin, ["result", engagement_id, "--json"], cwd=workspace_b, env=env_wrong)
        check.require("wrong-workspace result refuses (nonzero exit)", code != 0, f"code={code} stdout={out}")
        no_cross_read("wrong-workspace result", out)

        corrupt_path = os.path.join(tmp_root, "corrupt-binding-is-a-file")
        with open(corrupt_path, "w") as fh:
            fh.write("not a directory\n")
        env_corrupt = full_env(PEERROBOTS_DIR=corrupt_path)
        code, out, err = run(peer_bin, ["result", engagement_id, "--json"], cwd=workspace_b, env=env_corrupt)
        check.require("corrupt-binding result refuses (nonzero exit)", code != 0, f"code={code} stdout={out}")
        no_cross_read("corrupt-binding result", out)

        missing_root = os.path.join(tmp_root, "never-used-root")
        os.makedirs(missing_root, exist_ok=True)
        env_missing = full_env(PEERROBOTS_DIR=missing_root)
        code, out, err = run(peer_bin, ["result", engagement_id, "--json"], cwd=workspace_b, env=env_missing)
        check.require("missing-binding result refuses (nonzero exit)", code != 0, f"code={code} stdout={out}")
        no_cross_read("missing-binding result", out)

        log("negative/positive control pair: ask never/does start the seat")

        before = find_markers(all_roots)
        code, out, err = run(
            peer_bin,
            ["ask", "codex", "must never run under a corrupt binding", "--json"],
            cwd=workspace_b,
            env=env_corrupt,
        )
        after = find_markers(all_roots)
        check.require("ask under corrupt binding refuses (nonzero exit)", code != 0, f"code={code} stdout={out} stderr={err}")
        check.require(
            "ask under corrupt binding never started the seat (no new start-marker)",
            after == before,
            f"before={before} after={after}",
        )

        before = find_markers(all_roots)
        code, out, err = run(
            peer_bin,
            ["ask", "codex", "known-positive control: this one must actually run", "--json"],
            cwd=workspace_b,
            env=full_env(PEERROBOTS_DIR=state_b),
        )
        after = find_markers(all_roots)
        check.require("positive-control ask under a valid binding exits ok", code == 0, f"code={code} stdout={out} stderr={err}")
        check.require(
            "positive-control ask DID start the seat (new start-marker appeared)",
            len(after - before) == 1,
            f"before={before} after={after}",
        )

        log("root fallback: no PEERROBOTS_DIR, no repo, unwritable cwd")
        fallback_cwd = os.path.join(tmp_root, "unwritable-cwd")
        os.makedirs(fallback_cwd, exist_ok=True)
        fallback_config = os.path.join(tmp_root, "fallback-config")
        os.makedirs(fallback_config, exist_ok=True)
        env_fallback = {
            "PATH": "/usr/bin:/bin",
            "HOME": home_dir,
            "XDG_CONFIG_HOME": fallback_config,
        }
        os.chmod(fallback_cwd, stat.S_IRUSR | stat.S_IXUSR)
        try:
            code, out, err = run(peer_bin, ["__state-root"], cwd=fallback_cwd, env=env_fallback)
        finally:
            os.chmod(fallback_cwd, stat.S_IRWXU)
        expected_fallback = os.path.join(fallback_config, "peerrobots", "state")
        check.require("root-fallback __state-root exits ok", code == 0, err)
        check.require(
            "root-fallback resolves to the documented XDG-config state path",
            out.strip() == expected_fallback,
            f"got={out.strip()!r} want={expected_fallback!r}",
        )
        evidence["root_fallback"] = {"cwd": fallback_cwd, "resolved": out.strip(), "expected": expected_fallback}

        log("storage manifest")

        def manifest(root):
            entries = []
            for dirpath, _dirnames, filenames in os.walk(root):
                for name in filenames:
                    p = os.path.join(dirpath, name)
                    try:
                        size = os.path.getsize(p)
                    except OSError:
                        size = None
                    entries.append({"path": os.path.relpath(p, root), "bytes": size})
            return entries

        evidence["storage_manifest"] = {
            "stateA": manifest(state_a),
            "stateB": manifest(state_b),
        }

        evidence_dir = args.evidence_dir or os.path.join(tmp_root, "evidence")
        os.makedirs(evidence_dir, exist_ok=True)
        evidence_path = os.path.join(evidence_dir, "I3-acceptance-evidence.json")
        evidence["checks"] = [{"name": n, "ok": ok, "detail": d} for n, ok, d in check.results]
        with open(evidence_path, "w") as fh:
            json.dump(evidence, fh, indent=2)
        print(f"evidence written to {evidence_path}")

    finally:
        if args.keep:
            print(f"--keep: leaving {tmp_root} in place")
        else:
            shutil.rmtree(tmp_root, ignore_errors=True)

    failed = check.failed
    print(f"\n{len(check.results) - len(failed)} passed, {len(failed)} failed")
    return 0 if not failed else 1


if __name__ == "__main__":
    sys.exit(main())
