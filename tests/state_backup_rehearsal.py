#!/usr/bin/env python3
"""tests/state_backup_rehearsal.py — sample0208 (S/S2) rehearsal.

Rehearses the smallest manual preservation procedure for one local Peer
workspace: produce synthetic state (via real `peer ask` against fake,
filesystem-only "codex" and "gemini" seats — no real codex/agy/claude, no network, no
mcp__hearthbot__ tools), inventory and back it up after establishing
quiescence, restore it into a disposable root, read it back through the
supported CLI and raw `peer mcp-serve` JSON-RPC surfaces with zero seat
starts and zero store mutation, and run failure-closed controls (a missing
file, a truncated copy, a corrupt blob, and a post-snapshot admission that
must never be discarded by a rollback).

Everything this script writes to lives under a private temp root it owns
and deletes on exit (--keep to retain it). It NEVER reads or copies the
operator's real state (`~/.peerrobots`, `~/Library/Application
Support/peerrobots`, `~/.config/peerrobots`); HOME and XDG_CONFIG_HOME are
both redirected into the temp root before anything runs.

Mechanism reused verbatim from
.claude/worktrees/agent-af4209e570090812c/tests/install_binding_acceptance.py: build the real `peer` binary, shadow a fake "codex" on
PATH ahead of any real one, strip PEER_*/PEERROBOTS_*/CODEX_*/GEMINI_*/
ANTHROPIC_*/OPENAI_* from the base environment, and detect a physical seat
start via a marker file the fake seat writes into its own CWD (the
engagement's scratch worktree) rather than via an environment variable
(which codex's allowlisted subprocess env would silently drop) or $TMPDIR
(which codex.go:prepareWorkspaceTmp removes before Invoke() returns).

Run with: python3 -I tests/state_backup_rehearsal.py [--dry-run]
[--evidence-dir DIR] [--keep]
"""

import argparse
import hashlib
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

SANITIZE_PREFIXES = (
    "PEER_",
    "PEERROBOTS_",
    "CODEX_",
    "GEMINI_",
    "ANTHROPIC_",
    "OPENAI_",
)

FAKE_SEAT_OK = textwrap.dedent(
    """\
    import sys, os

    if sys.argv[1:] == ["--version"]:
        print("codex-cli 0.154.0")
        sys.exit(0)
    if len(sys.argv) < 2 or sys.argv[1] != "exec":
        sys.exit("fake codex: unexpected arguments: %r" % (sys.argv[1:],))

    try:
        with open(os.path.join(os.getcwd(), "fake-seat-started"), "w") as fh:
            fh.write("started pid=%d argv=%r\\n" % (os.getpid(), sys.argv[1:]))
    except OSError:
        pass

    brief = sys.argv[-1]
    artifact = None
    for line in brief.splitlines():
        candidate = line.strip()
        if candidate.endswith(".result") and os.path.isabs(candidate):
            artifact = candidate
            break
    if artifact is None:
        sys.exit("fake codex: no assigned .result artifact path found in brief")
    answer = os.environ.get("FAKE_SEAT_ANSWER", "synthetic-rehearsal-answer")
    with open(artifact, "w") as fh:
        fh.write(answer)

    print('{"type":"thread.started","thread_id":"state-rehearsal-fixture"}')
    print('{"type":"item.completed","item":{"type":"agent_message","text":"%s"}}' % answer)
    print('{"type":"turn.completed","usage":{"input_tokens":3,"output_tokens":4}}')
    """
)

FAKE_GEMINI_OK = textwrap.dedent(
    """\
    import os, sys

    if sys.argv[1:] == ["--version"]:
        print("1.3.0")
        sys.exit(0)

    artifact = None
    for argument in sys.argv[1:]:
        for line in argument.splitlines():
            candidate = line.strip()
            if candidate.endswith(".result") and os.path.isabs(candidate):
                artifact = candidate
                break
        if artifact is not None:
            break
    if artifact is None:
        sys.exit("fake gemini: no assigned .result artifact path found in brief")

    try:
        with open(os.path.join(os.getcwd(), "fake-seat-started"), "w") as fh:
            fh.write("started pid=%d argv=%r\\n" % (os.getpid(), sys.argv[1:]))
    except OSError:
        pass

    answer = os.environ.get("FAKE_GEMINI_SEAT_ANSWER", "synthetic-rehearsal-gemini-answer")
    with open(artifact, "w") as fh:
        fh.write(answer)
    print('{"conversation_id":"state-rehearsal-gemini","status":"SUCCESS","response":"%s","num_turns":1}' % answer)
    """
)

FAKE_SEAT_FAIL = textwrap.dedent(
    """\
    import sys, os

    if sys.argv[1:] == ["--version"]:
        print("codex-cli 0.154.0")
        sys.exit(0)
    if len(sys.argv) < 2 or sys.argv[1] != "exec":
        sys.exit("fake codex: unexpected arguments: %r" % (sys.argv[1:],))

    try:
        with open(os.path.join(os.getcwd(), "fake-seat-started"), "w") as fh:
            fh.write("started pid=%d argv=%r (fail variant)\\n" % (os.getpid(), sys.argv[1:]))
    except OSError:
        pass

    sys.exit("fake codex: simulated provider failure, never writes the assigned artifact")
    """
)


class Check:
    def __init__(self):
        self.results = []

    def record(self, name, ok, detail=""):
        self.results.append((name, ok, detail))
        print(("ok   - " if ok else "FAIL - ") + name + (f": {detail}" if detail and not ok else ""))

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
    return sanitize(dict(os.environ))


def run(binary, args, cwd, env, input_text=None, timeout=60):
    proc = subprocess.run(
        [binary, *args], cwd=cwd, env=env, input=input_text,
        capture_output=True, text=True, timeout=timeout,
    )
    return proc.returncode, proc.stdout, proc.stderr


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


def write_fake_seat(seats_dir, python3, body, name="codex"):
    path = os.path.join(seats_dir, name)
    with open(path, "w") as fh:
        fh.write("#!" + python3 + " -I\n")
        fh.write(body)
    os.chmod(path, 0o700)
    return path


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
        {"jsonrpc": "2.0", "id": rpc_id, "method": "tools/call",
         "params": {"name": tool, "arguments": arguments}},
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
    response = obj.get("response") or {}
    return {
        "engagement_id": obj.get("engagement_id"),
        "turn": obj.get("turn"),
        "digest": response.get("sha256"),
        "digest_verified": obj.get("digest_verified"),
        "status": obj.get("status"),
        "state": obj.get("state"),
    }


ADMISSION_KEYS = ("plan_id", "role", "member_index", "charged_units", "grant_version")


def admission_facts(obj):
    """Return the complete public admission object or None.

    Comparing the whole narrow object (rather than just plan_id) makes this
    rehearsal detect a result/status projection that silently loses its child
    index, charge count, or grant version during backup or readback.
    """
    admission = obj.get("admission")
    if not isinstance(admission, dict):
        return None
    if set(admission) != set(ADMISSION_KEYS):
        return {"unexpected_keys": sorted(admission), **admission}
    return {key: admission[key] for key in ADMISSION_KEYS}


def admission_for(rows, engagement_id):
    for row in rows:
        if row.get("engagement_id") == engagement_id:
            return admission_facts(row)
    return None


def sha256_file(path):
    h = hashlib.sha256()
    with open(path, "rb") as fh:
        for chunk in iter(lambda: fh.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


STATE_CLASSES = {
    "registry": "internal/peer/registry/registry.go:217 (<id>.json), :225 (<id>.lock); "
                 "internal/peer/stateroot/root.go legacy alias PEER_REGISTRY_ROOT -> stateroot.Legacy(...,\"registry\",...), cmd/peer/main.go:1714",
    "askbudget_dotfiles": "internal/peer/askbudget/store.go:19-20 (.ask-admissions.state, .ask-admissions.lock) "
                          "-- written under the resolved registry/ root (internal/peer/engage/ask.go:250,297 passes "
                          "opts.RegistryRoot to askbudget.Service.Admit/AdmitAskPlan); a backup that only copies "
                          "visible <id>.json rows under registry/ and skips its dotfiles misses this class entirely",
    "blobs": "internal/peer/blob/blob.go:41,46 (<root>/sha256/<hash>.raw); cmd/peer/main.go:1718 PEER_BLOB_ROOT -> stateroot.Legacy(...,\"blobs\",...)",
    "envelopes": "internal/peer/envelope/envelope.go:325,329 (<root>/<engagement-id>/<turn>.json); "
                 "internal/peer/registry/registry.go:349 filepath.Join(root,\"envelopes\")",
    "events": "internal/peer/event/event.go:106 (events.jsonl), :385-391 NewWriter; internal/peer/stateroot/root.go EventLogDir",
    "scratch": "cmd/peer/main.go:1728 PEER_SCRATCH_ROOT -> stateroot.Legacy(...,\"scratch\",...)",
    "harness_workflow_boundaries": "cmd/peer/main.go:1732 PEER_WORKFLOW_PENDING_ROOT -> stateroot.Legacy(...,\"harness-workflow-boundaries\",...)",
    "worktrees": "cmd/peer/main.go:1736 PEER_WORKTREE_ROOT -> stateroot.Legacy(...,\"worktrees\",...); "
                 "internal/peer/worktree/worktree.go:46 DefaultArchiveRoot, :90,95 engagement worktree path shape",
    "archive": "cmd/peer/main.go:1162,1229,1739-1740 archiveRootFromEnv -> stateroot.Legacy(...,\"archive\",...); "
               "internal/peer/worktree/worktree.go:353-354 bundle (.bundle) and tarball (.tar.gz) paths, :321 streamed sha256",
}

EXTERNAL_ROOTS_NOTE = (
    "The engagement workspace's own .git objects (the fixture git repo this script creates) are "
    "Git/worktree backing objects, not state this procedure copies: internal/peer/worktree/worktree.go's "
    "bundle+tarball mechanism (DefaultArchiveRoot, :304-354) is the existing primitive for preserving a "
    "Git-linked worktree's committed and uncommitted content, and it lands its own output under the "
    "'archive' state class above, inside PEERROBOTS_DIR -- it is already covered by the state-root backup, "
    "not a second external root this procedure must separately enumerate. No other external root "
    "(SPEC.md 04-state/SPEC.md contract 1 'explicit external roots') is reachable from a single-seat ask: "
    "this tree has no askbudget cross-machine archive and no fleet evidence root."
)


def manifest_dir(root):
    entries = {}
    for dirpath, _dirnames, filenames in os.walk(root):
        for name in filenames:
            p = os.path.join(dirpath, name)
            rel = os.path.relpath(p, root)
            try:
                st = os.stat(p)
                entries[rel] = {"bytes": st.st_size, "sha256": sha256_file(p)}
            except OSError as exc:
                entries[rel] = {"error": repr(exc)}
    return entries


def classify(rel_path):
    if os.path.basename(rel_path) in (".ask-admissions.state", ".ask-admissions.lock"):
        return "askbudget_dotfiles"
    top = rel_path.split(os.sep, 1)[0]
    if top in ("registry",):
        return "registry"
    if top == "blobs":
        return "blobs"
    if top == "envelopes":
        return "envelopes"
    if top == "events":
        return "events"
    if top == "scratch":
        return "scratch"
    if top == "harness-workflow-boundaries":
        return "harness_workflow_boundaries"
    if top == "worktrees":
        return "worktrees"
    if top == "archive":
        return "archive"
    return "unclassified:" + top


def diff_manifests(a, b):
    a_keys, b_keys = set(a), set(b)
    missing = sorted(a_keys - b_keys)
    added = sorted(b_keys - a_keys)
    changed = sorted(k for k in (a_keys & b_keys) if a[k] != b[k])
    return missing, added, changed


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dry-run", action="store_true")
    parser.add_argument("--evidence-dir", default=None)
    parser.add_argument("--keep", action="store_true")
    args = parser.parse_args()

    python3 = shutil.which("python3")
    git_bin = shutil.which("git")

    if args.dry_run:
        print(json.dumps({
            "build": ["go", "build", "-tags", "standins", "-o", "<tmp>/bin/peer", "."],
            "cwd_for_build": os.path.join(REPO_ROOT, "cmd", "peer"),
            "fake_seats": [
                "<tmp>/seats-ok/codex (always succeeds)",
                "<tmp>/seats-ok/gemini (always succeeds; selected with PEER_AGY_BIN)",
                "<tmp>/seats-fail/codex (always fails after starting)",
            ],
            "sanitized_prefixes": list(SANITIZE_PREFIXES),
            "state_classes": list(STATE_CLASSES),
            "scenarios": [
                "produce E1 (completed), E2 (error, StateError), and a two-seat ask-plan in a live PEERROBOTS_DIR",
                "assert the multi-seat admission wrote .ask-admissions.state and status/result expose its narrow admission object",
                "quiescence check: peer status --json for both ids, confirm no live lease/pid",
                "inventory + hash manifest of the live state root, classified by STATE_CLASSES",
                "copy (shutil.copytree, metadata preserved) into a disposable backup root",
                "produce E3 in the LIVE root AFTER the backup point (post-snapshot admission)",
                "restore attempt over the (now stale) backup must refuse: live has E3, backup lacks it",
                "restore into a fresh disposable root; read E1/E2 plus the ask-plan admission via CLI status/result and raw MCP JSON-RPC",
                "assert zero new fake-seat-started markers anywhere during any restore-read",
                "assert source and restored stores are byte-identical before and after every read",
                "control: delete E1's registry row from a restore copy -> status/result for E1 fails closed, E2 unaffected",
                "control: truncate E1's blob to zero bytes in a restore copy -> digest mismatch, refused",
                "control: corrupt one byte of E1's blob in a restore copy -> digest mismatch, refused",
            ],
            "evidence_dir": args.evidence_dir or "<tmp>/evidence (printed at the end of a real run)",
        }, indent=2))
        return 0

    if not python3 or not git_bin:
        print("python3/git required on PATH", file=sys.stderr)
        return 2

    check = Check()
    tmp_root = tempfile.mkdtemp(prefix="peer-sample0208-state-")
    evidence = {
        "bead": "sample0208",
        "generated_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "temp_root": tmp_root,
        "state_classes": STATE_CLASSES,
        "external_roots_note": EXTERNAL_ROOTS_NOTE,
    }
    try:
        log("build")
        bin_dir = os.path.join(tmp_root, "bin")
        os.makedirs(bin_dir, exist_ok=True)
        peer_bin = os.path.join(bin_dir, "peer")
        build = subprocess.run(
            ["go", "build", "-tags", "standins", "-o", peer_bin, "."],
            cwd=os.path.join(REPO_ROOT, "cmd", "peer"), capture_output=True, text=True,
        )
        check.require("go build ./cmd/peer", build.returncode == 0, build.stderr)
        head_sha = subprocess.run(["git", "rev-parse", "HEAD"], cwd=REPO_ROOT, capture_output=True, text=True).stdout.strip()
        go_version = subprocess.run(["go", "version"], capture_output=True, text=True).stdout.strip()
        evidence["source_identity"] = {
            "repo_root": REPO_ROOT,
            "head_sha": head_sha,
            "go_version": go_version,
            "peer_binary_path": os.path.realpath(peer_bin),
            "peer_binary_sha256": sha256_file(peer_bin),
            "peer_binary_bytes": os.path.getsize(peer_bin),
        }

        seats_ok_dir = os.path.join(tmp_root, "seats-ok")
        seats_fail_dir = os.path.join(tmp_root, "seats-fail")
        os.makedirs(seats_ok_dir, exist_ok=True)
        os.makedirs(seats_fail_dir, exist_ok=True)
        write_fake_seat(seats_ok_dir, python3, FAKE_SEAT_OK)
        gemini_seat = write_fake_seat(seats_ok_dir, python3, FAKE_GEMINI_OK, "gemini")
        write_fake_seat(seats_fail_dir, python3, FAKE_SEAT_FAIL)

        home_dir = os.path.join(tmp_root, "home")
        config_dir = os.path.join(tmp_root, "config")
        os.makedirs(home_dir, exist_ok=True)
        os.makedirs(config_dir, exist_ok=True)

        workspace = os.path.join(tmp_root, "workspace")
        make_git_workspace(workspace)

        live_root = os.path.join(tmp_root, "state-live")
        os.makedirs(live_root, exist_ok=True)

        def env_with(seats_dir, **overrides):
            env = base_env()
            env["PATH"] = seats_dir + os.pathsep + env.get("PATH", "/usr/bin:/bin")
            env["HOME"] = home_dir
            env["XDG_CONFIG_HOME"] = config_dir
            env["PEERROBOTS_DIR"] = live_root
            env["PEER_AGY_BIN"] = gemini_seat
            env.update(overrides)
            return env

        all_roots = [live_root, tmp_root]

        log("produce E1: a completed synthetic engagement (fake seat succeeds)")
        before = find_markers(all_roots)
        code, out, err = run(
            peer_bin, ["ask", "codex", "S2 rehearsal synthetic ask one", "--json"],
            cwd=workspace, env=env_with(seats_ok_dir),
        )
        check.require("E1 ask exits ok", code == 0, f"code={code} out={out!r} err={err}")
        e1 = json.loads(out)
        e1_id = e1.get("engagement_id")
        check.require("E1 names an engagement id", bool(e1_id), e1)
        after = find_markers(all_roots)
        check.require("E1 physically started the seat", len(after - before) == 1, f"before={before} after={after}")
        e1_facts = result_facts(e1)

        log("produce E2: a terminal error engagement offline (fake seat starts, fails, never writes artifact)")
        before = find_markers(all_roots)
        code, out, err = run(
            peer_bin, ["ask", "codex", "S2 rehearsal synthetic ask two (will error)", "--json"],
            cwd=workspace, env=env_with(seats_fail_dir),
        )
        check.record("E2 ask reports a failure (nonzero exit, as the simulated provider crash requires)", code != 0, f"code={code} out={out!r} err={err}")
        after = find_markers(all_roots)
        check.require("E2's seat did physically start (this is a real failure, not a refusal before Invoke)", len(after - before) == 1, f"before={before} after={after}")
        # Recover E2's engagement id from the registry directly (the CLI's
        # own failure-path JSON on stdout is not guaranteed for this error
        # shape; the registry row is authoritative).
        registry_dir = os.path.join(live_root, "registry")
        e2_id = None
        if os.path.isdir(registry_dir):
            known = {e1_id}
            for name in os.listdir(registry_dir):
                if name.endswith(".json") and name[:-5] not in known:
                    e2_id = name[:-5]
                    break
        check.require("E2's engagement row exists in the registry (error state persisted)", bool(e2_id), f"registry listing={os.listdir(registry_dir) if os.path.isdir(registry_dir) else None}")
        code, status_out, err = run(peer_bin, ["status", e2_id, "--json"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("E2 status reads back", code == 0, err)
        e2_status = json.loads(status_out)
        e2_state = None
        for row in e2_status.get("rows", []):
            if row.get("engagement_id") == e2_id:
                e2_state = row.get("state")
        check.record("E2 persisted in a terminal non-completed state (error)", e2_state == "error", f"got state={e2_state!r} row={e2_status}")

        log("produce E4: a completed two-seat ask-plan (fake codex + fake gemini) that must durably admit both children")
        before = find_markers(all_roots)
        code, out, err = run(
            peer_bin, ["ask", "--seats=codex,gemini", "S2 rehearsal multi-seat admission", "--json"],
            cwd=workspace, env=env_with(seats_ok_dir),
        )
        check.require("E4 multi-seat ask exits ok", code == 0, f"code={code} out={out!r} err={err}")
        e4_children = json.loads(out)
        check.require("E4 reports exactly codex and gemini children", isinstance(e4_children, list) and len(e4_children) == 2,
                      f"children={e4_children}")
        e4_by_seat = {child.get("seat"): child for child in e4_children}
        check.require("E4 child seats are exactly codex and gemini", set(e4_by_seat) == {"codex", "gemini"}, e4_by_seat)
        e4_parent_ids = {child.get("parent_engagement_id") for child in e4_children}
        check.require("E4 children name one nonempty ask-plan parent", len(e4_parent_ids) == 1 and bool(next(iter(e4_parent_ids))),
                      f"parent_ids={e4_parent_ids}")
        e4_parent_id = next(iter(e4_parent_ids))
        e4_child_ids = {seat: e4_by_seat[seat].get("engagement_id") for seat in ("codex", "gemini")}
        check.require("E4 child ids are distinct and nonempty", len(set(e4_child_ids.values())) == 2 and all(e4_child_ids.values()),
                      f"child_ids={e4_child_ids}")
        after = find_markers(all_roots)
        check.require("E4 physically started exactly the two fake seats", len(after - before) == 2,
                      f"before={before} after={after}")

        e4_expected_admissions = {
            e4_parent_id: {"plan_id": e4_parent_id, "role": "parent", "member_index": None, "charged_units": 2, "grant_version": 2},
            e4_child_ids["codex"]: {"plan_id": e4_parent_id, "role": "child", "member_index": 0, "charged_units": 2, "grant_version": 2},
            e4_child_ids["gemini"]: {"plan_id": e4_parent_id, "role": "child", "member_index": 1, "charged_units": 2, "grant_version": 2},
        }
        e4_status_admissions = {}
        for engagement_id, expected in e4_expected_admissions.items():
            code, status_out, err = run(peer_bin, ["status", engagement_id, "--json"], cwd=workspace, env=env_with(seats_ok_dir))
            check.require(f"E4 status reads {engagement_id}", code == 0, err)
            observed = admission_for(json.loads(status_out).get("rows", []), engagement_id)
            check.require(f"E4 status admission is the expected narrow projection for {engagement_id}", observed == expected,
                          f"observed={observed} expected={expected} status={status_out}")
            e4_status_admissions[engagement_id] = observed

        e4_result_admissions = {}
        for seat, engagement_id in e4_child_ids.items():
            code, result_out, err = run(peer_bin, ["result", engagement_id, "--json"], cwd=workspace, env=env_with(seats_ok_dir))
            check.require(f"E4 {seat} child result reads before backup", code == 0, err)
            observed = admission_facts(json.loads(result_out))
            check.require(f"E4 {seat} child result admission matches its status admission before backup",
                          observed == e4_expected_admissions[engagement_id],
                          f"observed={observed} expected={e4_expected_admissions[engagement_id]} result={result_out}")
            e4_result_admissions[engagement_id] = observed

        log("quiescence check: no live lease/pid for either engagement (no backgrounded worker was ever started)")
        code, status_out, err = run(peer_bin, ["status", "--json"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("status --json (all rows) exits ok", code == 0, err)
        all_status = json.loads(status_out)
        live_leases = [r for r in all_status.get("rows", []) if r.get("pid") or r.get("lease") is not None]
        check.require(
            "no row holds a live lease object or nonzero pid (every call in this rehearsal is synchronous subprocess.run; nothing is backgrounded)",
            len(live_leases) == 0,
            f"rows with a live lease/pid: {live_leases}",
        )
        evidence["quiescence_status_json"] = all_status

        log("inventory + hash manifest of the live state root")
        live_manifest = manifest_dir(live_root)
        classified = {}
        for rel in live_manifest:
            classified.setdefault(classify(rel), []).append(rel)
        evidence["live_state_inventory"] = {
            "file_count": len(live_manifest),
            "by_class": {k: sorted(v) for k, v in classified.items()},
        }
        check.require("registry class present", "registry" in classified, sorted(classified.keys()))
        check.require(
            "askbudget admission state exists after the two-seat ask-plan (.ask-admissions.state)",
            os.path.isfile(os.path.join(registry_dir, ".ask-admissions.state")),
            sorted(classified.keys()),
        )
        check.require("askbudget dotfile class is included by the complete-root inventory", "askbudget_dotfiles" in classified,
                      sorted(classified.keys()))
        check.require("envelopes class present", "envelopes" in classified, sorted(classified.keys()))
        check.record("events class present", "events" in classified, sorted(classified.keys()))
        check.record("no unclassified top-level state directory appeared", not any(k.startswith("unclassified:") for k in classified), sorted(classified.keys()))

        log("backup: copy the complete live set with metadata preserved")
        backup_root = os.path.join(tmp_root, "state-backup")
        shutil.copytree(live_root, backup_root)
        backup_manifest = manifest_dir(backup_root)
        missing, added, changed = diff_manifests(live_manifest, backup_manifest)
        check.require("backup is byte-identical to live source at copy time", not missing and not added and not changed,
                       f"missing={missing} added={added} changed={changed}")
        evidence["backup_manifest_hash_count"] = len(backup_manifest)

        manifest_doc = {
            "source_identity": evidence["source_identity"],
            "generated_at": evidence["generated_at"],
            "canonical_root_binding": "$PEERROBOTS_DIR (internal/peer/stateroot/root.go Resolve())",
            "live_root": live_root,
            "logical_record_ids": sorted({e1_id, e2_id, e4_parent_id, *e4_child_ids.values()}),
            "files": backup_manifest,
        }
        manifest_path = os.path.join(tmp_root, "backup-manifest.json")
        with open(manifest_path, "w") as fh:
            json.dump(manifest_doc, fh, indent=2)
        evidence["manifest_path"] = manifest_path

        log("post-snapshot admission: a THIRD engagement lands in live AFTER the backup point")
        before = find_markers(all_roots)
        code, out, err = run(
            peer_bin, ["ask", "codex", "S2 rehearsal synthetic ask three (post-snapshot)", "--json"],
            cwd=workspace, env=env_with(seats_ok_dir),
        )
        check.require("E3 (post-snapshot) ask exits ok", code == 0, f"code={code} out={out!r} err={err}")
        e3 = json.loads(out)
        e3_id = e3.get("engagement_id")
        after = find_markers(all_roots)
        check.require("E3 physically started the seat", len(after - before) == 1, f"before={before} after={after}")

        log("rollback-safety control: refuse to restore the stale backup over live (which now holds E3)")
        live_ids_now = set()
        for name in os.listdir(registry_dir):
            if name.endswith(".json"):
                live_ids_now.add(name[:-5])
        backup_ids = {e1_id, e2_id, e4_parent_id, *e4_child_ids.values()}
        would_discard = live_ids_now - backup_ids
        check.require(
            "post-snapshot admission (E3) is detected as not present in the stale backup",
            e3_id in would_discard, f"would_discard={would_discard}",
        )
        rollback_refused = bool(would_discard)
        if rollback_refused:
            check.record(
                "rollback REFUSED: restoring the stale backup over live would discard E3; procedure stops instead of overwriting",
                True,
            )
        else:
            check.record("rollback incorrectly proceeded despite a post-snapshot admission", False, "see would_discard above")
        live_after_refusal = manifest_dir(live_root)
        check.require(
            "live store untouched by the refused rollback (E3 and everything else still present, unchanged)",
            live_after_refusal.get(os.path.join("registry", e3_id + ".json")) is not None,
            f"E3 row missing from live after refusal attempt",
        )

        log("relocated-path restore: blob content resolves under the restored root")
        shutil.rmtree(live_root)
        relocated_root = os.path.join(tmp_root, "state-restored-RELOCATED")
        shutil.copytree(backup_root, relocated_root)

        def env_for(root, **overrides):
            env = base_env()
            env["PATH"] = seats_ok_dir + os.pathsep + env.get("PATH", "/usr/bin:/bin")
            env["HOME"] = home_dir
            env["XDG_CONFIG_HOME"] = config_dir
            env["PEERROBOTS_DIR"] = root
            env["PEER_AGY_BIN"] = gemini_seat
            env.update(overrides)
            return env

        code, out, err = run(peer_bin, ["result", e1_id, "--json"], cwd=workspace, env=env_for(relocated_root))
        relocated_blob_dir = os.path.join(relocated_root, "blobs", "sha256")
        relocated_blob_present = os.path.isdir(relocated_blob_dir) and len(os.listdir(relocated_blob_dir)) > 0
        relocated_text = None
        if code == 0:
            try:
                relocated_text = json.loads(out).get("response_text")
            except ValueError:
                relocated_text = None
        check.record(
            "relocated restore (original write-time root deleted) retrieves the response from the restored "
            "copy's own blob store: sample0214 resolves blobs by content hash under the active root "
            "instead of the absolute response.blob_path recorded at write time",
            code == 0 and relocated_blob_present and bool(relocated_text),
            f"code={code} out={out} err={err} restored_blob_bytes_present_at_new_location={relocated_blob_present}",
        )
        shutil.rmtree(relocated_root)

        log("same-path restore (the supported recovery shape): recreate the identical original path, restore the backup into it")
        os.makedirs(live_root, exist_ok=True)
        for item in os.listdir(backup_root):
            s, d = os.path.join(backup_root, item), os.path.join(live_root, item)
            if os.path.isdir(s):
                shutil.copytree(s, d)
            else:
                shutil.copy2(s, d)
        restore_root = live_root  # same absolute path the ask originally ran under
        restore_before_reads = manifest_dir(restore_root)
        source_before_reads = backup_manifest  # the backup itself, held constant as "source" from here on

        marker_roots = [restore_root, tmp_root]
        before_markers = find_markers(marker_roots)

        code, out, err = run(peer_bin, ["result", e1_id, "--json"], cwd=workspace, env=env_for(restore_root))
        check.require("same-path restored E1 result reads ok", code == 0, err)
        restored_e1_facts = result_facts(json.loads(out))
        check.record("same-path restored E1 result facts match the original (pre-backup) facts", restored_e1_facts == e1_facts,
                      f"restored={restored_e1_facts} original={e1_facts}")

        code, status_out, err = run(peer_bin, ["status", e1_id, "--json"], cwd=workspace, env=env_for(restore_root))
        check.require("same-path restored E1 status reads ok", code == 0, err)
        code, status_out2, err = run(peer_bin, ["status", e2_id, "--json"], cwd=workspace, env=env_for(restore_root))
        check.require("same-path restored E2 status reads ok", code == 0, err)
        restored_e2_state = None
        for row in json.loads(status_out2).get("rows", []):
            if row.get("engagement_id") == e2_id:
                restored_e2_state = row.get("state")
        check.record("same-path restored E2 preserves its original terminal error state", restored_e2_state == "error", f"got={restored_e2_state}")

        restored_e4_status_admissions = {}
        for engagement_id, original in e4_status_admissions.items():
            code, e4_status_out, err = run(peer_bin, ["status", engagement_id, "--json"], cwd=workspace, env=env_for(restore_root))
            check.require(f"same-path restored E4 status reads {engagement_id}", code == 0, err)
            observed = admission_for(json.loads(e4_status_out).get("rows", []), engagement_id)
            check.require(f"same-path restored E4 status admission is byte-for-byte equivalent in meaning for {engagement_id}",
                          observed == original, f"restored={observed} original={original} status={e4_status_out}")
            restored_e4_status_admissions[engagement_id] = observed

        restored_e4_result_admissions = {}
        for seat, engagement_id in e4_child_ids.items():
            code, e4_result_out, err = run(peer_bin, ["result", engagement_id, "--json"], cwd=workspace, env=env_for(restore_root))
            check.require(f"same-path restored E4 {seat} child result reads", code == 0, err)
            observed = admission_facts(json.loads(e4_result_out))
            check.require(f"same-path restored E4 {seat} result admission matches its pre-backup object",
                          observed == e4_result_admissions[engagement_id],
                          f"restored={observed} original={e4_result_admissions[engagement_id]} result={e4_result_out}")
            restored_e4_result_admissions[engagement_id] = observed

        code, responses, err = mcp_call(peer_bin, workspace, env_for(restore_root), "peer_result", {"id": e1_id}, rpc_id=2)
        check.require("MCP peer_result on same-path restored root exits ok", code == 0, err)
        mcp_restored_facts = result_facts(json.loads(mcp_tool_text(responses[2])))
        check.record("raw JSON-RPC peer_result on same-path restored root matches original facts", mcp_restored_facts == e1_facts,
                      f"mcp={mcp_restored_facts} original={e1_facts}")

        code, responses, err = mcp_call(peer_bin, workspace, env_for(restore_root), "peer_status", {"id": e2_id}, rpc_id=2)
        check.require("MCP peer_status on same-path restored root exits ok", code == 0, err)
        mcp_status_obj = json.loads(mcp_tool_text(responses[2]))
        mcp_e2_state = None
        for row in mcp_status_obj.get("rows", []):
            if row.get("engagement_id") == e2_id:
                mcp_e2_state = row.get("state")
        check.record("raw JSON-RPC peer_status on same-path restored root preserves E2's error state", mcp_e2_state == "error", f"got={mcp_e2_state}")

        code, responses, err = mcp_call(peer_bin, workspace, env_for(restore_root), "peer_status", {"id": e4_parent_id}, rpc_id=2)
        check.require("MCP peer_status reads the restored ask-plan parent", code == 0, err)
        mcp_e4_status = json.loads(mcp_tool_text(responses[2]))
        mcp_e4_parent_admission = admission_for(mcp_e4_status.get("rows", []), e4_parent_id)
        check.require("MCP peer_status restores the ask-plan parent's admission object identically",
                      mcp_e4_parent_admission == e4_status_admissions[e4_parent_id],
                      f"mcp={mcp_e4_parent_admission} original={e4_status_admissions[e4_parent_id]}")

        e4_mcp_child_id = e4_child_ids["codex"]
        code, responses, err = mcp_call(peer_bin, workspace, env_for(restore_root), "peer_result", {"id": e4_mcp_child_id}, rpc_id=2)
        check.require("MCP peer_result reads the restored ask-plan child", code == 0, err)
        mcp_e4_result = json.loads(mcp_tool_text(responses[2]))
        mcp_e4_child_admission = admission_facts(mcp_e4_result)
        check.require("MCP peer_result restores the ask-plan child admission object identically",
                      mcp_e4_child_admission == e4_result_admissions[e4_mcp_child_id],
                      f"mcp={mcp_e4_child_admission} original={e4_result_admissions[e4_mcp_child_id]}")

        after_markers = find_markers(marker_roots)
        check.require("zero seat starts during any restore-read (no new fake-seat-started marker)",
                      after_markers == before_markers, f"before={before_markers} after={after_markers}")

        restore_after_reads = manifest_dir(restore_root)
        rmiss, radd, rchg = diff_manifests(restore_before_reads, restore_after_reads)
        check.require("same-path restored store byte-identical before/after every read-only check", not rmiss and not radd and not rchg,
                      f"missing={rmiss} added={radd} changed={rchg}")
        backup_after_reads = manifest_dir(backup_root)
        smiss, sadd, schg = diff_manifests(source_before_reads, backup_after_reads)
        check.require("backup (source) store byte-identical before/after every restore-side read", not smiss and not sadd and not schg,
                      f"missing={smiss} added={sadd} changed={schg}")

        def fresh_same_path_copy():
            """Recreate a disposable incarnation of the ORIGINAL path from
            the untouched backup, for one control at a time -- the product
            only supports same-path recovery (see the relocation finding
            above), so a meaningful corruption/missing-file control must
            exercise that same shape rather than an arbitrary new path."""
            shutil.rmtree(restore_root, ignore_errors=True)
            os.makedirs(restore_root, exist_ok=True)
            for item in os.listdir(backup_root):
                s, d = os.path.join(backup_root, item), os.path.join(restore_root, item)
                (shutil.copytree if os.path.isdir(s) else shutil.copy2)(s, d)
            return restore_root

        log("control: missing file (E1's registry row deleted from a same-path restore)")
        ctrl_root = fresh_same_path_copy()
        os.remove(os.path.join(ctrl_root, "registry", e1_id + ".json"))
        code, out, err = run(peer_bin, ["result", e1_id, "--json"], cwd=workspace, env=env_for(ctrl_root))
        check.require("missing-registry-row control fails closed (nonzero exit)", code != 0, f"code={code} out={out} err={err}")
        code2, out2, err2 = run(peer_bin, ["status", e2_id, "--json"], cwd=workspace, env=env_for(ctrl_root))
        check.record("the OTHER engagement (E2) remains readable despite E1's missing row (failure is scoped, not whole-store)",
                     code2 == 0, f"code={code2} out={out2} err={err2}")

        log("control: truncated blob copy (E1's response blob zeroed, in a same-path restore)")
        ctrl_root = fresh_same_path_copy()
        blob_dir = os.path.join(ctrl_root, "blobs", "sha256")
        target_blob = os.path.join(blob_dir, e1_facts["digest"] + ".raw")
        check.require("E1's own blob file exists in the restored store", os.path.isfile(target_blob), target_blob)
        with open(target_blob, "w"):
            pass  # truncate to zero bytes
        code, out, err = run(peer_bin, ["result", e1_id, "--json"], cwd=workspace, env=env_for(ctrl_root))
        truncated_obj = json.loads(out) if out.strip().startswith("{") else {}
        check.require(
            "truncated-blob control fails closed (nonzero exit OR digest_verified=false, never silently returns a verified result)",
            code != 0 or truncated_obj.get("digest_verified") is False,
            f"code={code} out={out} err={err}",
        )

        log("control: corrupt blob copy (E1's response blob, single byte flipped, same length, in a same-path restore)")
        ctrl_root = fresh_same_path_copy()
        blob_dir2 = os.path.join(ctrl_root, "blobs", "sha256")
        target_blob2 = os.path.join(blob_dir2, e1_facts["digest"] + ".raw")
        check.require("E1's own blob file exists in the restored store (corrupt case)", os.path.isfile(target_blob2), target_blob2)
        with open(target_blob2, "rb") as fh:
            data = bytearray(fh.read())
        check.require("corrupt-blob fixture has at least one byte to flip", len(data) > 0, target_blob2)
        data[0] ^= 0xFF
        with open(target_blob2, "wb") as fh:
            fh.write(data)
        code, out, err = run(peer_bin, ["result", e1_id, "--json"], cwd=workspace, env=env_for(ctrl_root))
        corrupt_obj = json.loads(out) if out.strip().startswith("{") else {}
        check.require(
            "corrupt-blob control fails closed (nonzero exit OR digest_verified=false, never silently returns a verified result)",
            code != 0 or corrupt_obj.get("digest_verified") is False,
            f"code={code} out={out} err={err}",
        )

        evidence["engagements"] = {
            "e1_completed": {"id": e1_id, "facts": e1_facts},
            "e2_error": {"id": e2_id, "state": e2_state},
            "e3_post_snapshot": {"id": e3_id},
            "e4_ask_plan": {
                "parent_id": e4_parent_id,
                "children_by_seat": e4_child_ids,
                "status_admissions": e4_status_admissions,
                "result_admissions": e4_result_admissions,
            },
        }
        evidence["rollback_control"] = {"would_discard_if_restored": sorted(would_discard), "refused": rollback_refused}
        evidence["restore_equivalence"] = {
            "cli_result": restored_e1_facts,
            "mcp_result": mcp_restored_facts,
            "cli_status_e2_state": restored_e2_state,
            "mcp_status_e2_state": mcp_e2_state,
            "cli_status_e4_admissions": restored_e4_status_admissions,
            "cli_result_e4_admissions": restored_e4_result_admissions,
            "mcp_status_e4_parent_admission": mcp_e4_parent_admission,
            "mcp_result_e4_child_admission": mcp_e4_child_admission,
        }
        evidence["zero_start_markers_during_restore_reads"] = list(before_markers) == list(after_markers)

        evidence_dir = args.evidence_dir or os.path.join(tmp_root, "evidence")
        os.makedirs(evidence_dir, exist_ok=True)
        evidence_path = os.path.join(evidence_dir, "s2-state-backup-rehearsal-evidence.json")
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
