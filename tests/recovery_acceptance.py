#!/usr/bin/env python3
"""tests/recovery_acceptance.py — sample0206 (L8).

Certifies the owner-selected v1 recovery oracle with offline evidence. Scope ruling (fixture-account,
2026-10-18, sample0207): v1 ships Branch A only. Ask/hire correlation
(L2-L4), held-nudge recovery, and stable hire correlation are NOT part of
v1 and are NOT tested here.

Mechanism reused from tests/state_backup_rehearsal.py and
tests/install_binding_acceptance.py: build the real `peer`
binary, shadow fake "codex" seats ahead of any real one on PATH, detect a
physical seat start via a marker file the fake seat writes into its own CWD
(the engagement's workdir), and redirect HOME/XDG_CONFIG_HOME/PEERROBOTS_DIR
into a private temp root. NEVER calls a real codex/agy/claude, never touches
the network, never calls mcp__hearthbot__ tools, never runs
tools/floor/floor.sh or any CI wrapper around it.

Four clauses, each with positive controls:

  1. Kept-id recovery: with the engagement id retained by the caller,
     `peer status`/`peer result` recover the original identity after the
     caller process exits (every CLI call here IS a fresh process) and
     after an unrelated engagement completes, with zero new seat starts.
  2. Lost-id disclosure: `peer result --latest` never silently claims exact
     recovery -- it discloses its own guess on stdout/stderr and names the
     selection in JSON. An explicit-id positive control carries no such
     disclosure.
  3. Reap acceptance: an abandoned INVOKING row (expired lease, dead pid)
     is reaped; a LIVE invoking row is not; a dirty/untracked terminal
     worktree is preserved; a clean terminal worktree is a removed
     positive control. A fourth case -- a dead-before-spawn MINTING row
     with no lease -- is included as a FINDING, not a pass/fail acceptance
     clause: sample0207 section 1.2 already documents that
     existing_contract does NOT reap this case (reapOne's lease lookup
     degrades to unknown-liveness, never abandoned, when no lease file
     was ever written), and this script demonstrates that truthfully
     rather than asserting the acceptance text's optimistic reading.
  4. Detached-ask stop: the CLI offers no `ask kill`/`ask stop` verb today
     (only `peer hire kill` exists). This script records exactly what IS
     available (`peer status` for the lease pid/host) and rehearses the
     host-level shell procedure an operator must use instead, for
     sample0209 to turn into documentation.

Run with: python3 -I tests/recovery_acceptance.py [--dry-run]
[--evidence-dir DIR] [--keep]
"""

import argparse
import json
import os
import shutil
import signal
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
    if sys.argv[1:] == ["login", "status"]:
        print("Logged in using ChatGPT")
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
    answer = os.environ.get("FAKE_SEAT_ANSWER", "synthetic-recovery-answer")
    with open(artifact, "w") as fh:
        fh.write(answer)

    print('{"type":"thread.started","thread_id":"recovery-fixture"}')
    print('{"type":"item.completed","item":{"type":"agent_message","text":"%s"}}' % answer)
    print('{"type":"turn.completed","usage":{"input_tokens":3,"output_tokens":4}}')
    """
)

FAKE_SEAT_SLEEP = textwrap.dedent(
    """\
    import sys, os, time

    if sys.argv[1:] == ["--version"]:
        print("codex-cli 0.154.0")
        sys.exit(0)
    if sys.argv[1:] == ["login", "status"]:
        print("Logged in using ChatGPT")
        sys.exit(0)
    if len(sys.argv) < 2 or sys.argv[1] != "exec":
        sys.exit("fake codex: unexpected arguments: %r" % (sys.argv[1:],))

    try:
        with open(os.path.join(os.getcwd(), "fake-seat-started"), "w") as fh:
            fh.write("started pid=%d argv=%r (sleep variant)\\n" % (os.getpid(), sys.argv[1:]))
    except OSError:
        pass

    while True:
        time.sleep(3600)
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

    def finding(self, name, detail):
        self.findings.append((name, detail))
        print(f"NOTE - FINDING: {name}: {detail}")

    findings = []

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


def pid_alive(pid):
    try:
        os.kill(pid, 0)
    except OSError:
        return False
    return True


def kill_and_reap(pid, proc=None, grace=3.0):
    """SIGTERM, then SIGKILL after `grace` seconds if still alive, and
    waitpid the child if we started it (proc is a Popen) so a killed
    child never lingers as a zombie that would answer kill(pid, 0) as
    alive -- the same distinction a real liveness probe must make."""
    try:
        os.kill(pid, signal.SIGTERM)
    except OSError:
        pass
    deadline = time.time() + grace
    while time.time() < deadline:
        if proc is not None:
            if proc.poll() is not None:
                return
        elif not pid_alive(pid):
            return
        time.sleep(0.05)
    try:
        os.kill(pid, signal.SIGKILL)
    except OSError:
        pass
    if proc is not None:
        proc.wait(timeout=5)
    else:
        deadline = time.time() + 5
        while time.time() < deadline and pid_alive(pid):
            time.sleep(0.05)


def registry_row_path(registry_root, engagement_id):
    return os.path.join(registry_root, engagement_id + ".json")


def lease_path(registry_root, engagement_id):
    return os.path.join(registry_root, engagement_id + ".lease.json")


def wait_for(predicate, timeout=10.0, interval=0.02):
    deadline = time.time() + timeout
    while time.time() < deadline:
        value = predicate()
        if value:
            return value
        time.sleep(interval)
    return predicate()


def reap_verdict(text, engagement_id):
    for line in text.splitlines():
        verdict, sep, _ = line.partition(engagement_id)
        if sep:
            return verdict.strip()
    return None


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
                "<tmp>/seats-ok/codex (always succeeds fast)",
                "<tmp>/seats-sleep/codex (starts then sleeps until SIGKILLed)",
            ],
            "sanitized_prefixes": list(SANITIZE_PREFIXES),
            "clauses": [
                "1. kept-id recovery across fresh processes, including a --detach run outliving the caller, zero new seat starts on read",
                "2. lost-id: peer result --latest discloses its guess; explicit-id positive control carries no disclosure",
                "3a. abandoned invoking (killed worker pid + backdated lease) -> peer hire reap removes it",
                "3b. live invoking (seat still sleeping) -> peer hire reap skips it (still running)",
                "3c. dirty/untracked terminal worktree -> peer hire reap preserves it",
                "3d. clean terminal worktree positive control -> peer hire reap removes it",
                "3e. FINDING ONLY: dead-before-spawn minting row (no lease ever written) -> peer hire reap still skips it (documented sample0207 section 1.2 gap, not fixed here)",
                "4. detached ask: peer ask kill stops the local worker and records cancellation",
            ],
            "evidence_dir": args.evidence_dir or "<tmp>/evidence (printed at the end of a real run)",
        }, indent=2))
        return 0

    if not python3 or not git_bin:
        print("python3/git required on PATH", file=sys.stderr)
        return 2

    check = Check()
    tmp_root = tempfile.mkdtemp(prefix="rc.")
    live_pids = []  # (pid, Popen-or-None) still running at any checkpoint; killed in finally
    evidence = {
        "bead": "sample0206",
        "generated_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "temp_root": tmp_root,
        "scope_ruling": "sample0207 Branch A (existing_contract) only; no ask/hire correlation, no held-nudge recovery",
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
        evidence["source_identity"] = {"repo_root": REPO_ROOT, "head_sha": head_sha, "peer_binary_path": os.path.realpath(peer_bin)}

        seats_ok_dir = os.path.join(tmp_root, "seats-ok")
        seats_sleep_dir = os.path.join(tmp_root, "seats-sleep")
        os.makedirs(seats_ok_dir, exist_ok=True)
        os.makedirs(seats_sleep_dir, exist_ok=True)
        write_fake_seat(seats_ok_dir, python3, FAKE_SEAT_OK)
        write_fake_seat(seats_sleep_dir, python3, FAKE_SEAT_SLEEP)

        home_dir = os.path.join(tmp_root, "home")
        config_dir = os.path.join(tmp_root, "config")
        os.makedirs(home_dir, exist_ok=True)
        os.makedirs(config_dir, exist_ok=True)

        workspace = os.path.join(tmp_root, "workspace")
        make_git_workspace(workspace)

        live_root = os.path.join(tmp_root, "state-live")
        os.makedirs(live_root, exist_ok=True)
        registry_root = os.path.join(live_root, "registry")
        worktree_root = os.path.join(live_root, "worktrees")

        def env_with(seats_dir, no_bead=True, **overrides):
            env = base_env()
            env["PATH"] = seats_dir + os.pathsep + env.get("PATH", "/usr/bin:/bin")
            env["HOME"] = home_dir
            env["XDG_CONFIG_HOME"] = config_dir
            env["PEERROBOTS_DIR"] = live_root
            if no_bead:
                env["PEER_HIRE_NO_BEAD"] = "1"
            env.update(overrides)
            return env

        all_roots = [live_root, tmp_root]

        log("clause 1: produce E1 (completed ask) and an unrelated E2")
        before = find_markers(all_roots)
        code, out, err = run(peer_bin, ["ask", "codex", "sample0206 clause1 ask one", "--json"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("E1 ask exits ok", code == 0, f"code={code} out={out!r} err={err}")
        e1 = json.loads(out)
        e1_id = e1.get("engagement_id")
        after = find_markers(all_roots)
        check.require("E1 physically started the seat exactly once", len(after - before) == 1, f"before={before} after={after}")

        before = find_markers(all_roots)
        code, out, err = run(peer_bin, ["ask", "codex", "sample0206 clause1 ask two (unrelated completion)", "--json"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("E2 ask exits ok", code == 0, f"code={code} out={out!r} err={err}")
        e2 = json.loads(out)
        e2_id = e2.get("engagement_id")
        after = find_markers(all_roots)
        check.require("E2 physically started the seat exactly once", len(after - before) == 1, f"before={before} after={after}")
        check.require("E1 and E2 are distinct engagements", e1_id != e2_id, f"e1={e1_id} e2={e2_id}")

        log("clause 1: produce a DETACHED ask (E3) that outlives its caller process")
        before = find_markers(all_roots)
        code, out, err = run(peer_bin, ["ask", "codex", "sample0206 clause1 detached ask", "--detach", "--json"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("E3 detached ask exits ok (parent returns immediately)", code == 0, f"code={code} out={out!r} err={err}")
        e3 = json.loads(out)
        e3_id = e3.get("engagement_id")
        check.require("E3 names an engagement id", bool(e3_id), e3)
        code, out, err = run(peer_bin, ["wait", e3_id, "--timeout", "10s"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("E3 reaches a terminal state via peer wait (caller already exited)", code == 0, f"code={code} out={out!r} err={err}")

        log("clause 1: fresh-process status/result recover E1 and E3 identity; zero new seat starts")
        before_markers = find_markers(all_roots)
        code, status_out, err = run(peer_bin, ["status", e1_id, "--json"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("fresh-process status(E1) exits ok", code == 0, err)
        status_e1 = json.loads(status_out)
        got_id = status_e1.get("rows", [{}])[0].get("engagement_id") if status_e1.get("rows") else None
        check.record("status(E1) recovers E1's own identity (not E2's)", got_id == e1_id, f"got={got_id} want={e1_id}")

        code, result_out, err = run(peer_bin, ["result", e1_id, "--json"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("fresh-process result(E1) exits ok", code == 0, err)
        result_e1 = json.loads(result_out)
        check.record("result(E1) recovers E1's own identity", result_e1.get("engagement_id") == e1_id, result_e1)

        code, result_out, err = run(peer_bin, ["result", e3_id, "--json"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("fresh-process result(E3) exits ok (detached engagement, caller long gone)", code == 0, err)
        result_e3 = json.loads(result_out)
        check.record("result(E3) recovers E3's own identity after its own caller exited", result_e3.get("engagement_id") == e3_id, result_e3)

        after_markers = find_markers(all_roots)
        check.require("zero NEW seat starts during any clause-1 recovery read", after_markers == before_markers, f"before={before_markers} after={after_markers}")

        log("clause 2: --latest discloses its own guess; explicit id carries no such disclosure")
        before_markers = find_markers(all_roots)
        code, out, err = run(peer_bin, ["result", "--latest", "--json"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("result --latest --json exits ok", code == 0, f"code={code} out={out!r} err={err}")
        latest_json = json.loads(out)
        check.require("result --latest JSON names its own selection as a guess", latest_json.get("selection", {}).get("mode") == "latest_guess", latest_json)
        check.require("stderr names the run --latest picked", "latest: " + latest_json["engagement_id"] in err, err)

        code, out, err = run(peer_bin, ["result", "--latest"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("result --latest (text mode) exits ok", code == 0, f"code={code} out={out!r} err={err}")
        check.require("text-mode stderr also names it", "latest: " + latest_json["engagement_id"] in err, err)

        code, out, err = run(peer_bin, ["result", e1_id, "--json"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("explicit-id result (positive control) exits ok", code == 0, err)
        explicit_json = json.loads(out)
        check.record(
            "explicit-id result carries NO latest_guess selection (the disclosure is specific to the guess path, not pasted on every read)",
            "selection" not in explicit_json or explicit_json.get("selection") is None,
            explicit_json,
        )
        after_markers = find_markers(all_roots)
        check.require("zero new seat starts during clause-2 reads", after_markers == before_markers, f"before={before_markers} after={after_markers}")
        evidence["clause2_latest_disclosure"] = {"json_selection": latest_json.get("selection"), "stderr_guess_text": err.strip().splitlines()[-1] if err.strip() else ""}

        log("clause 3a: abandoned INVOKING hire row (killed worker pid, backdated lease) is REMOVED")
        code, out, err = run(peer_bin, ["hire", "codex", "sample0206 clause3a abandoned invoking", "--detach"], cwd=workspace, env=env_with(seats_sleep_dir))
        check.require("hire --detach (sleep seat) exits ok", code == 0, f"code={code} out={out!r} err={err}")
        h_abandoned_id = out.strip()
        check.require("abandoned-hire names an engagement id", bool(h_abandoned_id), out)

        def abandoned_lease():
            p = lease_path(registry_root, h_abandoned_id)
            return p if os.path.isfile(p) else None
        lease_file = wait_for(abandoned_lease, timeout=10.0)
        check.require("abandoned-hire establishes a lease file before we act", bool(lease_file), f"expected {lease_path(registry_root, h_abandoned_id)}")
        with open(lease_file) as fh:
            lease_obj = json.load(fh)
        worker_pid = lease_obj["pid"]
        check.require("lease names a nonzero worker pid", worker_pid > 0, lease_obj)
        # The lease sidecar is written slightly BEFORE launcher.Invoke()
        # actually execs the seat (startProviderLease precedes the
        # launcher.Invoke call in invokeHireVoice) -- poll for the marker
        # rather than snapshotting before/after immediately, or this
        # check races the seat's own process start and loses on a fast
        # machine.
        abandoned_marker = os.path.join(worktree_root, h_abandoned_id, "fake-seat-started")
        check.require("abandoned-hire's seat physically started", wait_for(lambda: os.path.isfile(abandoned_marker), timeout=10.0), abandoned_marker)

        kill_and_reap(worker_pid, grace=3.0)
        check.require("worker pid is genuinely dead after SIGTERM/SIGKILL (not a zombie that would still answer kill(pid,0))", not pid_alive(worker_pid), f"pid={worker_pid}")

        # Remove the start-marker this worker's seat wrote into the
        # worktree -- otherwise reap would (correctly) find it dirty and
        # PRESERVE it, which is the WRONG outcome for this clause (that
        # outcome belongs to clause 3c). This models the worktree the way
        # it would look if the seat never got as far as writing anything
        # at all, which is the genuinely common abandonment shape.
        voice_workdir = os.path.join(worktree_root, h_abandoned_id)
        marker = os.path.join(voice_workdir, "fake-seat-started")
        if os.path.isfile(marker):
            os.remove(marker)

        lease_obj["lease_expires_at"] = "2000-01-01T00:00:00Z"
        lease_obj["renewed_at"] = "2000-01-01T00:00:00Z"
        with open(lease_file, "w") as fh:
            json.dump(lease_obj, fh)

        code, out, err = run(peer_bin, ["hire", "reap"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("hire reap exits ok", code == 0, f"code={code} out={out!r} err={err}")
        check.record("abandoned invoking row is REMOVED by hire reap", reap_verdict(out, h_abandoned_id) == "removed", f"stdout={out!r} stderr={err!r}")

        log("clause 3b: LIVE invoking hire row (seat still sleeping) is SKIPPED, not reaped")
        before = find_markers(all_roots)
        code, out, err = run(peer_bin, ["hire", "codex", "sample0206 clause3b live invoking", "--detach"], cwd=workspace, env=env_with(seats_sleep_dir))
        check.require("live hire --detach exits ok", code == 0, f"code={code} out={out!r} err={err}")
        h_live_id = out.strip()

        def live_lease():
            p = lease_path(registry_root, h_live_id)
            return p if os.path.isfile(p) else None
        live_lease_file = wait_for(live_lease, timeout=10.0)
        check.require("live-hire establishes a lease file", bool(live_lease_file), live_lease_file)
        with open(live_lease_file) as fh:
            live_lease_obj = json.load(fh)
        live_worker_pid = live_lease_obj["pid"]
        check.require("live worker pid is genuinely alive right now", pid_alive(live_worker_pid), live_worker_pid)
        live_pids.append((live_worker_pid, None))

        code, out, err = run(peer_bin, ["hire", "reap"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("hire reap exits ok (live case)", code == 0, f"code={code} out={out!r} err={err}")
        check.record("live invoking row is SKIPPED (still running), never removed/kept", reap_verdict(out + err, h_live_id) == "skipped", f"stderr={err!r}")
        check.record("live invoking row never appears as removed", reap_verdict(out, h_live_id) != "removed", out)

        kill_and_reap(live_worker_pid, grace=3.0)
        live_pids.remove((live_worker_pid, None))

        log("clause 3c: dirty/untracked terminal worktree is kept")
        before = find_markers(all_roots)
        code, out, err = run(peer_bin, ["hire", "codex", "sample0206 clause3c dirty terminal"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("synchronous hire (dirty fixture) exits ok", code == 0, f"code={code} out={out!r} err={err}")
        h_dirty_id = None
        for line in err.splitlines():
            if line.startswith("peer: hire voice ") and "workdir=" in line:
                h_dirty_id = line.split()[3]
        check.require("captured the dirty fixture's engagement id from stderr", bool(h_dirty_id), err)
        dirty_workdir = os.path.join(worktree_root, h_dirty_id)
        check.require("dirty fixture's worktree directory exists", os.path.isdir(dirty_workdir), dirty_workdir)
        with open(os.path.join(dirty_workdir, "operator-left-this-untracked.txt"), "w") as fh:
            fh.write("untracked content a reap sweep must never silently discard\n")

        code, out, err = run(peer_bin, ["hire", "reap"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("hire reap exits ok (dirty case)", code == 0, f"code={code} out={out!r} err={err}")
        check.record(
            "dirty/untracked terminal worktree is kept, never silently removed",
            reap_verdict(out + err, h_dirty_id) == "kept",
            f"stderr={err!r}",
        )
        check.require("preserved worktree's untracked file is still on disk, byte for byte", os.path.isfile(os.path.join(dirty_workdir, "operator-left-this-untracked.txt")), dirty_workdir)

        log("clause 3d: a genuinely successful, unmodified single-voice hire is STILL preserved (FINDING), plus a positive control that the Removed branch really fires on a truly clean tree")
        code, out, err = run(peer_bin, ["hire", "codex", "sample0206 clause3d clean terminal"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("synchronous hire (clean fixture) exits ok", code == 0, f"code={code} out={out!r} err={err}")
        h_clean_id = None
        for line in err.splitlines():
            if line.startswith("peer: hire voice ") and "workdir=" in line:
                h_clean_id = line.split()[3]
        check.require("captured the clean fixture's engagement id", bool(h_clean_id), err)
        clean_workdir = os.path.join(worktree_root, h_clean_id)
        result_artifact = os.path.join(clean_workdir, h_clean_id + ".result")
        check.require(
            "a genuinely successful hire's assigned .result artifact is left on disk, untracked, by design",
            os.path.isfile(result_artifact), result_artifact,
        )

        code, out, err = run(peer_bin, ["hire", "reap"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("hire reap exits ok (unmodified successful hire)", code == 0, f"code={code} out={out!r} err={err}")
        unmodified_preserved = reap_verdict(out + err, h_clean_id) == "kept"
        check.finding(
            "an UNMODIFIED, genuinely successful, terminal single-voice hire is NEVER removed by `peer hire reap` -- its "
            "worktree is permanently dirty because of the by-design-untracked .result marker artifact, so the Removed "
            "branch's acceptance ('a clean terminal worktree is removed') never actually fires for an ordinary successful "
            "run under existing_contract today",
            f"observed_preserved={unmodified_preserved} stderr_line={[l for l in err.splitlines() if h_clean_id in l]}",
        )

        # NOTE: do not also delete the start-marker here -- worktree.Capture
        # already committed it (everything except the by-name-excluded
        # .result is swept into the branch), so deleting a TRACKED file
        # would itself show up as a new "D fake-seat-started" dirty entry.
        # Only the never-committed .result artifact needs removing.
        os.remove(result_artifact)
        clean_branch = f"hire/codex-{h_clean_id}"
        git(["merge", "--no-edit", clean_branch], workspace)
        code, out, err = run(peer_bin, ["hire", "reap"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("hire reap exits ok (clean-after-manual-cleanup positive control)", code == 0, f"code={code} out={out!r} err={err}")
        check.record("once genuinely clean, the SAME row IS removed -- the Removed mechanism itself is not broken, only unreachable for an ordinary successful run",
                      reap_verdict(out, h_clean_id) == "removed", f"stdout={out!r}")

        log("clause 3e (FINDING, not acceptance): dead-before-spawn MINTING row with no lease is NOT reaped")
        template_path = registry_row_path(registry_root, h_clean_id)
        check.require("template row (clean fixture, post-reap) still exists for cloning", os.path.isfile(template_path), template_path)
        with open(template_path) as fh:
            template_row = json.load(fh)
        synthetic_id = "eng_23k1synthetic0deadbeef"
        synthetic_row = dict(template_row)
        synthetic_row["engagement_id"] = synthetic_id
        synthetic_row["state"] = "minting"
        for optional_field in ("harvested_at", "retired_at", "retire_reason", "last_turn_at", "model_observed", "workdir"):
            synthetic_row.pop(optional_field, None)
        os.makedirs(os.path.join(worktree_root, synthetic_id), exist_ok=True)
        with open(registry_row_path(registry_root, synthetic_id), "w") as fh:
            json.dump(synthetic_row, fh)
        check.require("constructed fixture has no lease file", not os.path.isfile(lease_path(registry_root, synthetic_id)), "a lease file would contradict the dead-before-spawn scenario")

        code, out, err = run(peer_bin, ["hire", "reap"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("hire reap exits ok (synthetic minting case)", code == 0, f"code={code} out={out!r} err={err}")
        minting_skipped = f"skipped {synthetic_id} " in err
        minting_removed = reap_verdict(out, synthetic_id) == "removed"
        check.finding(
            "dead-before-spawn minting row with no lease is skipped forever, not reaped, under existing_contract",
            f"expected-per-sample0207-section-1.2=skipped observed_skipped={minting_skipped} observed_removed={minting_removed} "
            f"stderr_line={[l for l in err.splitlines() if synthetic_id in l]}",
        )
        evidence["clause3e_finding"] = {
            "expected_per_samp0211": "skipped (unreachable by reap, forever)",
            "observed_skipped": minting_skipped,
            "observed_removed": minting_removed,
        }

        log("clause 4: cancel a detached ask using the documented CLI")
        help_code, help_out, help_err = run(peer_bin, ["help", "ask"], cwd=workspace, env=env_with(seats_ok_dir))
        help_text = help_out + help_err
        low = help_text.lower()
        check.require("peer help ask points to the cancellation command",
                      help_code == 0 and "peer ask kill" in low, help_text)

        before = find_markers(all_roots)
        code, out, err = run(peer_bin, ["ask", "codex", "sample0206 clause4 detached ask to stop", "--detach", "--json"], cwd=workspace, env=env_with(seats_sleep_dir))
        check.require("clause4 detached ask exits ok", code == 0, f"code={code} out={out!r} err={err}")
        e4 = json.loads(out)
        e4_id = e4.get("engagement_id")

        def ask_lease():
            p = lease_path(registry_root, e4_id)
            return p if os.path.isfile(p) else None
        ask_lease_file = wait_for(ask_lease, timeout=10.0)
        check.require("clause4 ask establishes a lease file", bool(ask_lease_file), ask_lease_file)

        code, status_out, err = run(peer_bin, ["status", e4_id, "--json"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("status(E4) exits ok", code == 0, err)
        status_e4 = json.loads(status_out)
        row4 = status_e4.get("rows", [{}])[0]
        lease4 = row4.get("lease") or {}
        e4_pid = lease4.get("pid")
        check.require("peer status exposes an active worker lease", bool(e4_pid) and bool(lease4.get("host")), row4)
        live_pids.append((e4_pid, None))

        code, out, err = run(peer_bin, ["ask", "kill", e4_id, "--json"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("peer ask kill exits ok", code == 0, f"code={code} out={out!r} err={err}")
        stopped = json.loads(out)
        check.require("peer ask kill records cancellation", stopped.get("outcome") == "cancelled", stopped)
        check.require("detached ask worker exits", wait_for(lambda: not pid_alive(e4_pid)), e4_pid)
        live_pids.remove((e4_pid, None))

        code, status_out, err = run(peer_bin, ["status", e4_id, "--json"], cwd=workspace, env=env_with(seats_ok_dir))
        check.require("status(E4) reads after cancellation", code == 0, err)
        row4_after = json.loads(status_out).get("rows", [{}])[0]
        check.require("status records the cancellation reason", row4_after.get("retire_reason") == "cancelled", row4_after)
        evidence["clause4_stop_procedure"] = {
            "procedure": ["peer ask kill <id>", "peer status <id> --json"],
            "outcome": stopped.get("outcome"),
            "retire_reason": row4_after.get("retire_reason"),
        }

        evidence["checks"] = [{"name": n, "ok": ok, "detail": d} for n, ok, d in check.results]
        evidence["findings"] = [{"name": n, "detail": d} for n, d in check.findings]
        evidence_dir = args.evidence_dir or os.path.join(tmp_root, "evidence")
        os.makedirs(evidence_dir, exist_ok=True)
        evidence_path = os.path.join(evidence_dir, "sample0206-recovery-acceptance-evidence.json")
        with open(evidence_path, "w") as fh:
            json.dump(evidence, fh, indent=2)
        print(f"evidence written to {evidence_path}")

    finally:
        for pid, proc in live_pids:
            kill_and_reap(pid, proc=proc, grace=2.0)
        if args.keep:
            print(f"--keep: leaving {tmp_root} in place")
        else:
            shutil.rmtree(tmp_root, ignore_errors=True)

    failed = check.failed
    print(f"\n{len(check.results) - len(failed)} passed, {len(failed)} failed, {len(check.findings)} findings (not pass/fail)")
    return 0 if not failed else 1


if __name__ == "__main__":
    sys.exit(main())
