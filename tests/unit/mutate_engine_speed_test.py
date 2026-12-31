"""Regression tests for the mutation-proof speed-up mechanisms.

These fixtures keep the runners deterministic while executing the production
functions extracted from mutate_engine.py.  Each test models the failure the
optimization must not hide: dirty reusable state, a selective runner that ran
nothing useful, a stale verdict, or a union receipt that blames the wrong
entry.
"""
import ast
import errno
import json
import os
from pathlib import Path
import shutil
import signal
import subprocess
import sys
import tempfile
import textwrap
import threading
import time
import types
import unittest
from unittest import mock


ROOT = Path(__file__).resolve().parents[2]
ENGINE = ROOT / "tools" / "floor" / "mutate_engine.py"
LAST_GREEN = ROOT / "tools" / "floor" / "last_green.py"
FLOOR = ROOT / "tools" / "floor" / "floor.sh"
sys.path.insert(0, str(ENGINE.parent))


def load_engine_symbols(*names, assignments=()):
    """Load selected production functions without invoking the engine CLI."""
    tree = ast.parse(ENGINE.read_text(), filename=str(ENGINE))
    if "go_import_paths" in names:
        shared = ENGINE.with_name("mutation_anchors.py")
        tree.body.extend(ast.parse(shared.read_text(), filename=str(shared)).body)
    wanted = set(names)
    wanted_assignments = set(assignments)
    if wanted & {"run_runner", "interrupted", "_kill_live_runner_groups"}:
        wanted.update((
            "_block_runner_signals", "_kill_runner_process_group", "_kill_live_runner_groups",
            "_restore_runner_signals", "runner_process_groups_supported", "_group_still_runs",
        ))
        wanted_assignments.update((
            "_live_runner_lock", "_live_runner_pgroups", "_runner_interrupted", "_runner_signal_kinds",
        ))
    if "progress" in wanted:
        wanted_assignments.add("_engine_started")
    if "run_go" in wanted:
        wanted.add("go_test_env")
    if "run_jest" in wanted:
        wanted.update(("_run_jest", "jest_name_pattern", "_go_re_escape"))
        wanted_assignments.add("_GO_RE_META")
    if wanted & {"run_jest", "baseline_key"}:
        wanted.add("whole_packages")
    body = []
    for node in tree.body:
        if isinstance(node, ast.FunctionDef) and node.name in wanted:
            body.append(node)
        elif isinstance(node, ast.Assign) and any(
            isinstance(target, ast.Name) and target.id in wanted_assignments
            for target in node.targets
        ):
            body.append(node)
    namespace = {
        "__name__": "mutate_engine_speed_fixture",
        "hashlib": __import__("hashlib"),
        "json": json,
        "os": os,
        "re": __import__("re"),
        "shlex": __import__("shlex"),
        "shutil": shutil,
        "signal": __import__("signal"),
        "slots": __import__("slots"),
        "subprocess": subprocess,
        "sys": sys,
        "tempfile": tempfile,
        "threading": __import__("threading"),
        "time": __import__("time"),
    }
    exec(compile(ast.Module(body=body, type_ignores=[]), str(ENGINE), "exec"), namespace)
    return namespace


class MutationEngineSpeedTests(unittest.TestCase):
    def make_repo(self, files):
        tmp = tempfile.TemporaryDirectory(prefix="mutate-engine-speed-")
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        repo = root / "repo"
        workdir = root / "work"
        repo.mkdir()
        workdir.mkdir()
        for rel, content in files.items():
            target = repo / rel
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text(content)
        self.git(repo, "init", "-q")
        self.git(repo, "config", "user.email", "floor@example.invalid")
        self.git(repo, "config", "user.name", "floor fixture")
        self.git(repo, "add", ".")
        self.git(repo, "commit", "-qm", "fixture")
        return root, repo, workdir

    @staticmethod
    def git(repo, *args):
        return subprocess.run(
            ["git", "-C", str(repo), *args], check=True, capture_output=True, text=True
        )

    @staticmethod
    def write_program(path, body):
        path.write_text("#!" + sys.executable + "\n" + textwrap.dedent(body))
        path.chmod(0o755)
        return path

    def test_slot_reuse_replaces_worktree_and_git_administration_at_its_stable_path(self):
        _root, repo, workdir = self.make_repo({"guarded.txt": "clean\n"})
        engine = load_engine_symbols(
            "sanitized_runner_env",
            "git",
            "find_node_modules",
            "_slot_git",
            "_reset_slot",
            "_is_clean",
            "_clone_checkout",
            "_pristine_checkout",
            "_freshen_slot",
            "_retire_slot",
            "acquire_slot",
            "release_slot",
            "release_all_slots",
            assignments=("_slot_lock", "_free_slots", "_slot_seq", "_head_sha", "_slot_root", "_pristine", "_pristine_lock"),
        )
        engine["repo_root"] = str(repo)
        engine["workdir"] = str(workdir)
        engine["_slot_root"] = str(_root / "persistent-slots")
        self.addCleanup(engine["release_all_slots"])

        holder, checkout = engine["acquire_slot"]()
        dirty = Path(checkout) / "guarded.txt"
        dirty.write_text("dirty\n")
        self.git(Path(checkout), "config", "poison.value", "survives-reset")
        self.git(Path(checkout), "update-ref", "refs/heads/poison", "HEAD")
        hook_fired = _root / "poison-hook-fired"
        hook = Path(checkout) / ".git/hooks/post-checkout"
        hook.write_text(f"#!/usr/bin/env bash\nprintf fired > {str(hook_fired)!r}\n")
        hook.chmod(0o755)
        engine["release_slot"](holder, checkout, True)

        reused_holder, reused_checkout = engine["acquire_slot"]()
        self.assertEqual(reused_holder, holder, "a healthy stable slot should be reused")
        self.assertEqual(reused_checkout, checkout)
        self.assertEqual((Path(reused_checkout) / "guarded.txt").read_text(), "clean\n")
        local_config = subprocess.run(
            ["git", "-C", reused_checkout, "config", "--local", "--get", "poison.value"],
            capture_output=True,
            text=True,
        )
        self.assertNotEqual(local_config.returncode, 0, "local Git config must not cross attempts")
        poisoned_ref = subprocess.run(
            ["git", "-C", reused_checkout, "show-ref", "--verify", "refs/heads/poison"],
            capture_output=True,
            text=True,
        )
        self.assertNotEqual(poisoned_ref.returncode, 0, "local refs must not cross attempts")
        self.assertFalse((Path(reused_checkout) / ".git/hooks/post-checkout").exists())
        self.assertFalse(hook_fired.exists(), "resetting through a test-installed hook executes untrusted admin state")
        status = subprocess.run(
            ["git", "-C", reused_checkout, "status", "--porcelain"],
            check=True,
            capture_output=True,
            text=True,
        )
        leftovers = [line for line in status.stdout.splitlines() if line[3:] != "node_modules"]
        self.assertEqual(leftovers, [], "a stable path must be recreated clean before handoff")

        (workdir / "pristine" / "repo" / "guarded.txt").write_text("CLEAN\n")
        self.assertFalse(engine["_freshen_slot"](holder, checkout), "a copy of a changed original must not be handed out")

    def test_slot_refresh_does_not_hold_the_pool_lock(self):
        root, repo, workdir = self.make_repo({"guarded.txt": "clean\n"})
        engine = load_engine_symbols(
            "git",
            "_retire_slot",
            "acquire_slot",
            assignments=("_slot_lock", "_free_slots", "_slot_seq", "_head_sha", "_slot_root"),
        )
        engine["repo_root"] = str(repo)
        engine["workdir"] = str(workdir)
        slot_root = root / "slots"
        reused_holder = slot_root / "slot-0"
        reused_checkout = reused_holder / "repo"
        slot_root.mkdir()
        reused_holder.mkdir()
        Path(str(reused_holder) + ".lock").mkdir()
        engine["_slot_root"] = str(slot_root)
        engine["_free_slots"].append((str(reused_holder), str(reused_checkout)))
        engine["_slot_seq"][0] = 1
        refresh_started = threading.Event()
        release_refresh = threading.Event()
        second_finished = threading.Event()
        refreshes = []
        acquired = []
        errors = []

        def slow_first_refresh(_holder, _checkout):
            refreshes.append(None)
            if len(refreshes) == 1:
                refresh_started.set()
                release_refresh.wait(30)  # outlasts the 5 s assertion below, which releases it
            return True

        def acquire(done=None):
            try:
                acquired.append(engine["acquire_slot"]())
            except BaseException as exc:  # captured so worker failures fail this test
                errors.append(exc)
            finally:
                if done:
                    done.set()

        engine["_freshen_slot"] = slow_first_refresh
        first = threading.Thread(target=acquire)
        first.start()
        self.assertTrue(refresh_started.wait(5), "first worker should begin refreshing its reused slot")
        second = threading.Thread(target=acquire, args=(second_finished,))
        second.start()
        try:
            self.assertTrue(
                second_finished.wait(5),
                "a clone/reset in one slot must not prevent another worker reserving a slot",
            )
        finally:
            release_refresh.set()
            first.join(5)
            second.join(5)
        self.assertFalse(first.is_alive())
        self.assertFalse(second.is_alive())
        self.assertEqual(errors, [])
        self.assertEqual(len(acquired), 2)

    def test_slot_refresh_exception_retires_the_reserved_holder(self):
        root, repo, workdir = self.make_repo({"guarded.txt": "clean\n"})
        engine = load_engine_symbols(
            "git",
            "_retire_slot",
            "acquire_slot",
            assignments=("_slot_lock", "_free_slots", "_slot_seq", "_head_sha", "_slot_root"),
        )
        holder = root / "slots" / "slot-0"
        checkout = holder / "repo"
        holder.mkdir(parents=True)
        Path(str(holder) + ".lock").mkdir()
        engine["repo_root"] = str(repo)
        engine["workdir"] = str(workdir)
        engine["_slot_root"] = str(root / "slots")
        engine["_free_slots"].append((str(holder), str(checkout)))
        engine["_slot_seq"][0] = 1

        def broken_refresh(_holder, _checkout):
            raise RuntimeError("clone failed")

        engine["_freshen_slot"] = broken_refresh
        with self.assertRaisesRegex(RuntimeError, "clone failed"):
            engine["acquire_slot"]()
        self.assertFalse(holder.exists(), "a failed refresh must not leave reusable state behind")
        self.assertFalse(Path(str(holder) + ".lock").exists(), "a failed refresh must release its slot lock")

    def test_slot_that_fails_clean_verification_is_retired_before_retry(self):
        root, repo, workdir = self.make_repo({"guarded.txt": "clean\n"})
        engine = load_engine_symbols(
            "git",
            "_retire_slot",
            "acquire_slot",
            assignments=("_slot_lock", "_free_slots", "_slot_seq", "_head_sha", "_slot_root"),
        )
        failed_holder = root / "slots" / "slot-0"
        failed_checkout = failed_holder / "repo"
        failed_holder.mkdir(parents=True)
        Path(str(failed_holder) + ".lock").mkdir()
        engine["repo_root"] = str(repo)
        engine["workdir"] = str(workdir)
        engine["_slot_root"] = str(root / "slots")
        engine["_free_slots"].append((str(failed_holder), str(failed_checkout)))
        engine["_slot_seq"][0] = 1

        def refresh(holder, _checkout):
            return Path(holder) != failed_holder

        engine["_freshen_slot"] = refresh
        replacement_holder, _replacement_checkout = engine["acquire_slot"]()
        self.assertNotEqual(replacement_holder, str(failed_holder))
        self.assertFalse(failed_holder.exists(), "a slot that does not verify clean must be retired")
        self.assertFalse(Path(str(failed_holder) + ".lock").exists())

    def test_bad_run_pattern_falls_back_to_the_whole_package(self):
        root, repo, _workdir = self.make_repo(
            {
                "go.mod": "module example.com/fallback\n\ngo 1.24\n",
                "guard/guard_test.go": "package guard\n",
            }
        )
        invocation_log = root / "go-invocations.jsonl"
        fake_go = self.write_program(
            root / "fake-go",
            f"""
            import json
            import sys
            from pathlib import Path

            args = sys.argv[1:]
            with Path({str(invocation_log)!r}).open("a") as f:
                f.write(json.dumps(args) + "\\n")
            package = "example.com/fallback/guard"
            if "-run" in args:
                print(json.dumps({{"Action": "run", "Package": package, "Test": "TestSomethingElse"}}))
                raise SystemExit(0)
            print(json.dumps({{"Action": "run", "Package": package, "Test": "TestWanted"}}))
            print(json.dumps({{"Action": "fail", "Package": package, "Test": "TestWanted"}}))
            print(json.dumps({{"Action": "fail", "Package": package}}))
            raise SystemExit(1)
            """,
        )
        engine = load_engine_symbols(
            "sanitized_runner_env",
            "_go_re_escape",
            "go_run_pattern",
            "go_import_paths",
            "go_tests_that_ran",
            "classify_go_events",
            "run_runner",
            "run_go",
            assignments=("_GO_RE_META", "REFUSED_SKIP_MARKER"),
        )
        engine["mutate_go_cmd"] = str(fake_go)
        output = root / "events.json"
        expected = "example.com/fallback/guard.TestWanted"
        rc, failing, *_ = engine["run_go"](
            ["guard/guard_test.go"], str(output), str(repo), str(repo), expect_fail=[expected]
        )

        calls = [json.loads(line) for line in invocation_log.read_text().splitlines()]
        self.assertEqual(len(calls), 2, "a pattern that ran the wrong test must trigger one whole-package retry")
        self.assertIn("-run", calls[0])
        self.assertNotIn("-run", calls[1])
        self.assertEqual(rc, 1)
        self.assertEqual(failing, [expected])

    def test_jest_runner_forwards_the_outer_go_cache_to_nested_floor(self):
        root, _repo, _workdir = self.make_repo({"tracked.txt": "clean\n"})
        engine = load_engine_symbols("run_jest", "sanitized_runner_env")
        engine["mutate_jest_cmd"] = "jest"
        engine["repo_root"] = str(root)
        calls = []

        def run_runner(cmd, cwd, timeout, env):
            calls.append((cmd, cwd, timeout, env))
            Path(cmd[-1].removeprefix("--outputFile=")).write_text('{"testResults": []}')
            return subprocess.CompletedProcess(cmd, 0, "", "")

        engine["run_runner"] = run_runner
        prior = os.environ.get("GOCACHE")
        cache = root / "go-cache"
        os.environ["GOCACHE"] = str(cache)
        try:
            engine["run_jest"](["tests/unit/guard.test.js"], str(root / "out.json"), str(root), str(root))
        finally:
            if prior is None:
                os.environ.pop("GOCACHE", None)
            else:
                os.environ["GOCACHE"] = prior
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0][3]["FLOOR_GOCACHE"], str(cache))
        self.assertEqual(calls[0][3]["FLOOR_GOCACHE_ALLOW_SHARED"], "1")
        self.assertEqual(calls[0][3]["FLOOR_GOCACHE_MAX_GB"], "1024")

    def run_jest_with(self, statuses_by_call, expect_fail):
        """Drive run_jest over a fake runner; return its result and the calls."""
        root, _repo, _workdir = self.make_repo({"tracked.txt": "clean\n"})
        engine = load_engine_symbols("run_jest", "sanitized_runner_env")
        engine["mutate_jest_cmd"] = "jest"
        engine["repo_root"] = str(root)
        calls = []

        def run_runner(cmd, cwd, timeout, env):
            statuses = statuses_by_call[len(calls)]
            calls.append(cmd)
            out = next(a for a in cmd if a.startswith("--outputFile=")).removeprefix("--outputFile=")
            Path(out).write_text(json.dumps({"testResults": [{"assertionResults": [
                {"fullName": name, "status": status} for name, status in statuses]}]}))
            return subprocess.CompletedProcess(cmd, 1 if any(s == "failed" for _, s in statuses) else 0, "", "")

        engine["run_runner"] = run_runner
        out = str(root / "out.json")
        rc, failing, *_ = engine["run_jest"](["a.test.js"], out, str(root), str(root), expect_fail=expect_fail)
        return rc, failing, calls

    def test_jest_runs_only_the_registered_test_by_its_exact_name(self):
        name = "suite (a) refuses a+b"
        rc, failing, calls = self.run_jest_with([[(name, "failed"), ("suite other", "pending")]], [name])
        self.assertEqual((rc, failing), (1, [name]))
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0][calls[0].index("-t") + 1], r"^(suite \(a\) refuses a\+b)$")

    def test_jest_runs_the_whole_file_when_the_registered_test_did_not_run(self):
        rc, failing, calls = self.run_jest_with(
            [[("suite wanted", "pending")], [("suite wanted", "failed")]], ["suite wanted"])
        self.assertEqual((rc, failing), (1, ["suite wanted"]))
        self.assertIn("-t", calls[0])
        self.assertNotIn("-t", calls[1])

    def test_parallel_baselines_never_overlap_on_one_target(self):
        engine = load_engine_symbols("run_baselines", assignments=("_baseline_locks",))
        engine["concurrent"] = __import__("concurrent.futures")
        busy, overlaps, peak = set(), [], [0]
        guard = threading.Lock()

        def run_baseline(index, group):
            targets = set(group["key"][1])
            with guard:
                overlaps.extend(targets & busy)
                busy.update(targets)
                peak[0] = max(peak[0], len(busy))
            time.sleep(0.05)
            with guard:
                busy.difference_update(targets)
            return index

        engine["run_baseline"] = run_baseline
        targets = [("a",), ("a", "b"), ("b",), ("c",), ("c", "a"), ("d",)]
        groups = [(i, {"key": ("go", t)}) for i, t in enumerate(targets)]
        self.assertEqual(engine["run_baselines"](groups, {0: "done"}, 6), {0: "done", 1: 1, 2: 2, 3: 3, 4: 4, 5: 5})
        self.assertEqual(overlaps, [])
        self.assertGreater(peak[0], 2, "independent baselines should run together")

    def test_a_mutant_starts_as_soon_as_its_own_baseline_is_green(self):
        engine = load_engine_symbols("run_baselines", "prove_alone", assignments=("_baseline_locks",))
        started, in_time = threading.Event(), []

        def run_baseline(index, _group):
            if index == 0:
                in_time.append(started.wait(10))
            return {"index": index}, 0, [], []

        def run_mutant(context):
            started.set()
            return context["idx"], {**context["result"], "ok": True}, None

        contexts = [{"idx": i, "baseline_key": ("go", (name,)), "runner": "go", "expect_fail": [], "result": {}}
                    for i, name in enumerate(["slow", "quick"])]
        engine.update({
            "concurrent": __import__("concurrent.futures"), "run_baseline": run_baseline, "run_mutant": run_mutant,
            "go_union_baseline": lambda _: {}, "requested_workers": 2, "workers_error": None,
            "mutation_results": [None, None], "critical_errors": [],
        })
        turns = types.SimpleNamespace(acquire=lambda: None, release=lambda turn: None)
        self.assertEqual(engine["prove_alone"](contexts, turns), [{"index": 0}, {"index": 1}])
        self.assertEqual(in_time, [True], "a mutant waited for another group's baseline")
        self.assertEqual([r["ok"] for r in engine["mutation_results"]], [True, True])

    def test_runner_timeout_kills_the_entire_process_group(self):
        root, _repo, _workdir = self.make_repo({"tracked.txt": "clean\n"})
        ready = root / "child-ready-before-timeout"
        marker = root / "orphan-wrote-after-timeout"
        child = (
            f"from pathlib import Path; import time; Path({str(ready)!r}).write_text('ready'); time.sleep(2.2); "
            f"Path({str(marker)!r}).write_text('orphan')"
        )
        parent = self.write_program(
            root / "runner-parent",
            f"""
            import subprocess
            import sys
            import time

            subprocess.Popen([sys.executable, "-c", {child!r}])
            time.sleep(30)
            """,
        )
        engine = load_engine_symbols("run_runner")
        errors = []

        def time_out_runner():
            try:
                engine["run_runner"]([str(parent)], str(root), 2, dict(os.environ))
            except BaseException as exc:
                errors.append(exc)

        runner = threading.Thread(target=time_out_runner)
        runner.start()
        deadline = time.monotonic() + 1
        while not ready.exists() and time.monotonic() < deadline:
            time.sleep(0.01)
        self.assertTrue(ready.exists(), "the child must exist before the timeout begins to matter")
        self.assertTrue(runner.is_alive(), "the parent must still be running when the child announces readiness")
        runner.join(4)
        self.assertFalse(runner.is_alive(), "the timed-out runner must return after killing its group")
        self.assertEqual(len(errors), 1)
        self.assertIsInstance(errors[0], subprocess.TimeoutExpired)
        time.sleep(0.5)
        self.assertFalse(marker.exists(), "a timed-out runner must not leave child processes alive")

    def test_runner_normal_exit_kills_a_lingering_child_before_slot_reuse(self):
        root, _repo, _workdir = self.make_repo({"tracked.txt": "clean\n"})
        ready = root / "child-ready-before-normal-exit"
        marker = root / "orphan-wrote-after-normal-exit"
        child = (
            f"from pathlib import Path; import time; Path({str(ready)!r}).write_text('ready'); time.sleep(0.35); "
            f"Path({str(marker)!r}).write_text('orphan')"
        )
        parent = self.write_program(
            root / "runner-parent",
            f"""
            import os
            import subprocess
            import sys
            import time

            subprocess.Popen([sys.executable, "-c", {child!r}], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            for _ in range(100):
                if os.path.exists({str(ready)!r}):
                    raise SystemExit(0)
                time.sleep(0.01)
            raise SystemExit("child did not become ready")
            """,
        )
        engine = load_engine_symbols("run_runner")
        result = engine["run_runner"]([str(parent)], str(root), 2, dict(os.environ))
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue(ready.exists(), "the parent must have observed the child before it exited")
        time.sleep(0.5)
        self.assertFalse(marker.exists(), "a normal runner exit must not leave a child in the reusable slot")

    def test_runner_returns_when_a_child_keeps_the_parent_standard_streams_open(self):
        root, _repo, _workdir = self.make_repo({"tracked.txt": "clean\n"})
        ready = root / "child-inherited-streams"
        marker = root / "child-wrote-after-parent-exit"
        child = (
            f"from pathlib import Path; import time; Path({str(ready)!r}).write_text('ready'); time.sleep(2.2); "
            f"Path({str(marker)!r}).write_text('orphan')"
        )
        parent = self.write_program(
            root / "runner-parent",
            f"""
            import os
            import subprocess
            import sys
            import time

            subprocess.Popen([sys.executable, "-c", {child!r}])
            for _ in range(100):
                if os.path.exists({str(ready)!r}):
                    print("parent exited")
                    raise SystemExit(0)
                time.sleep(0.01)
            raise SystemExit("child did not become ready")
            """,
        )
        engine = load_engine_symbols("run_runner")
        result = engine["run_runner"]([str(parent)], str(root), 2, dict(os.environ))
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("parent exited", result.stdout)
        time.sleep(0.5)
        self.assertFalse(marker.exists(), "the group cleanup must still kill the stream-holding child")

    @unittest.skipUnless(os.name == "posix", "process groups are POSIX-only")
    def test_runner_owns_a_process_group_without_becoming_a_session_leader(self):
        root, _repo, _workdir = self.make_repo({"tracked.txt": "clean\n"})
        runner = self.write_program(
            root / "report-process-group",
            """
            import os
            print(os.getpid(), os.getpgrp(), os.getsid(0))
            """,
        )
        engine = load_engine_symbols("run_runner")
        result = engine["run_runner"]([str(runner)], str(root), 2, dict(os.environ))
        pid, pgroup, session = map(int, result.stdout.split())
        self.assertEqual(pgroup, pid, "the runner must own the group killed on timeout or interrupt")
        self.assertNotEqual(session, pid, "a nested floor invocation needs its inherited session")

    def test_runner_interrupt_lock_is_reentrant_for_the_signal_handler(self):
        engine = load_engine_symbols("run_runner")
        lock = engine["_live_runner_lock"]
        self.assertTrue(lock.acquire(blocking=False))
        try:
            self.assertTrue(lock.acquire(blocking=False))
        finally:
            lock.release()
            lock.release()

    @unittest.skipUnless(os.name == "posix", "named pipes and process groups are POSIX-only")
    def test_runner_interrupt_kills_registered_runner_process_groups(self):
        root, _repo, _workdir = self.make_repo({"tracked.txt": "clean\n"})
        ready = root / "child-ready-before-interrupt"
        release = root / "release-child-after-interrupt"
        orphan = root / "orphan-wrote-after-interrupt"
        for pipe in (ready, release, orphan):
            os.mkfifo(pipe)
        ready_seen = threading.Event()
        orphan_seen = threading.Event()

        def listen(pipe, event):
            try:
                with open(pipe) as stream:
                    stream.read(1)
            except FileNotFoundError:
                return
            event.set()

        threading.Thread(target=listen, args=(ready, ready_seen), daemon=True).start()
        threading.Thread(target=listen, args=(orphan, orphan_seen), daemon=True).start()
        child = f"""
with open({str(ready)!r}, 'w') as signal:
    signal.write('1')
    signal.flush()
with open({str(release)!r}) as gate:
    gate.read(1)
with open({str(orphan)!r}, 'w') as signal:
    signal.write('1')
    signal.flush()
"""
        parent = self.write_program(
            root / "runner-parent",
            f"""
            import subprocess
            import sys
            import time

            subprocess.Popen([sys.executable, "-c", {child!r}])
            time.sleep(30)
            """,
        )
        engine = load_engine_symbols("run_runner", "interrupted")
        errors = []
        runner_done = threading.Event()

        def wait_for_runner():
            try:
                engine["run_runner"]([str(parent)], str(root), 30, dict(os.environ))
            except BaseException as exc:
                errors.append(exc)
            finally:
                runner_done.set()

        runner = threading.Thread(target=wait_for_runner)
        runner.start()
        self.assertTrue(ready_seen.wait(5), "the live process group must exist before interrupting it")
        old_handlers = {kind: signal.getsignal(kind) for kind in (signal.SIGINT, signal.SIGHUP, signal.SIGTERM)}
        try:
            with self.assertRaises(SystemExit) as interrupted:
                engine["interrupted"](signal.SIGINT, None)
            self.assertEqual(interrupted.exception.code, 128 + signal.SIGINT)
        finally:
            for kind, handler in old_handlers.items():
                signal.signal(kind, handler)
        self.assertTrue(runner_done.wait(5), "interrupt must unblock a worker waiting in communicate()")
        runner.join()
        self.assertFalse(runner.is_alive(), "interrupt must unblock a worker waiting in communicate()")
        self.assertEqual(len(errors), 1)
        self.assertIsInstance(errors[0], SystemExit)
        self.assertEqual(errors[0].code, 128 + signal.SIGTERM)
        self.assertEqual(engine["_live_runner_pgroups"], set())
        try:
            release_fd = os.open(release, os.O_WRONLY | os.O_NONBLOCK)
        except OSError as exc:
            self.assertEqual(exc.errno, errno.ENXIO, "only a killed child should leave no release-pipe reader")
        else:
            try:
                os.write(release_fd, b"1")
            finally:
                os.close(release_fd)
            self.assertFalse(orphan_seen.wait(1), "interrupt must not orphan a runner child")

    @unittest.skipUnless(os.name == "posix", "process groups are POSIX-only")
    def test_interrupt_kills_remaining_groups_after_one_permission_error(self):
        engine = load_engine_symbols("_kill_live_runner_groups")
        calls = []
        original_killpg = engine["os"].killpg

        def killpg(pgid, signal_kind):
            calls.append((pgid, signal_kind))
            if pgid == 101:
                raise PermissionError("first group exited while being inspected")

        engine["os"].killpg = killpg
        engine["_live_runner_pgroups"].update((101, 202))
        try:
            engine["_kill_live_runner_groups"]()
        finally:
            engine["os"].killpg = original_killpg
        self.assertCountEqual(calls, [(101, signal.SIGKILL), (202, signal.SIGKILL)])
        self.assertEqual(engine["_live_runner_pgroups"], set())

    @unittest.skipUnless(os.name == "posix", "process groups are POSIX-only")
    def test_a_refused_kill_passes_on_macos_only_when_the_group_has_ended(self):
        engine = load_engine_symbols("_kill_runner_process_group", "_group_still_runs")
        ended = subprocess.Popen([sys.executable, "-c", ""], process_group=0)
        running = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"], process_group=0)
        self.addCleanup(ended.wait)
        self.addCleanup(running.wait)
        self.addCleanup(running.kill)
        os.waitid(os.P_PID, ended.pid, os.WEXITED | os.WNOWAIT)
        engine["_kill_runner_process_group"](ended)

        def refused(_pgid, _signal):
            raise PermissionError("Operation not permitted")

        engine["os"] = types.SimpleNamespace(name="posix", killpg=refused, getpid=os.getpid)
        for platform, process, passes in (("darwin", ended, True), ("darwin", running, False), ("linux", ended, False)):
            engine["sys"] = types.SimpleNamespace(platform=platform)
            with self.subTest(platform=platform, passes=passes):
                if passes:
                    engine["_kill_runner_process_group"](process)
                else:
                    with self.assertRaises(PermissionError):
                        engine["_kill_runner_process_group"](process)

        engine["sys"] = types.SimpleNamespace(platform="darwin")
        for answer in ({"return_value": types.SimpleNamespace(returncode=0, stdout="")},
                       {"side_effect": subprocess.TimeoutExpired("ps", 10)}):
            with self.subTest(ps=answer), mock.patch.object(subprocess, "run", **answer) as ps:
                with self.assertRaises(PermissionError):
                    engine["_kill_runner_process_group"](ended)
                self.assertEqual(ps.call_args.kwargs["timeout"], 10)

    @unittest.skipUnless(hasattr(signal, "pthread_sigmask") and os.name == "posix", "POSIX signal masks are required")
    def test_runner_registers_a_main_thread_child_before_delivering_a_pending_interrupt(self):
        engine = load_engine_symbols("run_runner", "interrupted")
        killed = []

        class Process:
            pid = 4242
            returncode = None

            def communicate(self, timeout=None):
                time.sleep(1)

        process = Process()
        original_popen = engine["subprocess"].Popen
        original_killpg = engine["os"].killpg
        old_handlers = {kind: signal.getsignal(kind) for kind in (signal.SIGINT, signal.SIGHUP, signal.SIGTERM)}

        def popen(*_args, **_kwargs):
            os.kill(os.getpid(), signal.SIGINT)
            return process

        def killpg(pgid, signal_kind):
            killed.append((pgid, signal_kind))

        engine["subprocess"].Popen = popen
        engine["os"].killpg = killpg
        signal.signal(signal.SIGINT, engine["interrupted"])
        try:
            with self.assertRaises(SystemExit):
                engine["run_runner"](["runner"], ".", 1, {})
        finally:
            engine["subprocess"].Popen = original_popen
            engine["os"].killpg = original_killpg
            for kind, handler in old_handlers.items():
                signal.signal(kind, handler)
        self.assertEqual(set(killed), {(4242, signal.SIGKILL)})
        self.assertEqual(engine["_live_runner_pgroups"], set())

    def test_runner_refuses_posix_process_group_isolation_on_old_python(self):
        engine = load_engine_symbols("run_runner")
        engine["sys"] = types.SimpleNamespace(version_info=(3, 10))
        with self.assertRaisesRegex(RuntimeError, r"Python 3\.11\+"):
            engine["run_runner"](["runner"], ".", 1, {})

    def test_runner_exception_kills_its_process_group(self):
        engine = load_engine_symbols("run_runner")
        killed = []

        class ExplodingProcess:
            pid = 4242
            returncode = None

            def __init__(self):
                self.communicate_calls = 0

            def communicate(self, timeout=None):
                self.communicate_calls += 1
                if self.communicate_calls == 1:
                    raise KeyboardInterrupt("fixture interruption")
                return "", ""

        process = ExplodingProcess()
        engine["os"] = types.SimpleNamespace(name="posix", killpg=lambda pid, _signal: killed.append(pid))
        engine["subprocess"] = types.SimpleNamespace(
            Popen=lambda *_args, **_kwargs: process,
            PIPE=subprocess.PIPE,
            TimeoutExpired=subprocess.TimeoutExpired,
            CompletedProcess=subprocess.CompletedProcess,
        )
        with self.assertRaises(KeyboardInterrupt):
            engine["run_runner"](["runner"], ".", 1, {})
        self.assertIn(4242, killed, "any communicate exception must tear down the runner process group")
        self.assertEqual(process.communicate_calls, 2, "the exception path must reap the killed runner before re-raising")

    def test_runner_exception_retires_the_slot_before_it_can_be_reused(self):
        root, repo, _workdir = self.make_repo({"guarded.txt": "clean\n"})
        engine = load_engine_symbols("_run_mutant_uncached")
        engine["repo_root"] = str(repo)
        expected = "example.com/timeout.TestGuard"

        for error in (subprocess.TimeoutExpired(["runner"], 1), OSError("runner exploded")):
            with self.subTest(error=type(error).__name__):
                holder = root / ("slot-" + type(error).__name__)
                checkout = holder / "repo"
                checkout.mkdir(parents=True)
                (checkout / "guarded.txt").write_text("clean\n")
                released = []
                engine["acquire_slot"] = lambda: (str(holder), str(checkout))
                engine["release_slot"] = lambda *args: released.append(args)
                engine["progress"] = lambda *_args, **_kwargs: None

                def broken_runner(*_args, **_kwargs):
                    raise error

                context = {
                    "idx": 1,
                    "runner": "go",
                    "entry": {
                        "file": "guarded.txt",
                        "find": "clean",
                        "replace": "broken",
                        "specs": ["guarded_test.go"],
                        "expect_fail": [expected],
                    },
                    "result": {},
                    "original": "clean\n",
                    "cwd_rel": ".",
                    "baseline_key": ("go", (".",), ".", None),
                    "run_specs": broken_runner,
                }
                _idx, result, critical = engine["_run_mutant_uncached"](context)
                self.assertFalse(result["ok"])
                self.assertIsNone(critical)
                self.assertEqual(released, [(str(holder), str(checkout), False)])

    def test_cache_key_changes_when_the_mutated_file_contents_change(self):
        engine = load_engine_symbols("_write_cache_debug", "cache_key", assignments=("_cache_dir",))
        engine["_cache_dir"] = "cache-enabled-for-fixture"
        engine["_declared_cache_inputs"] = lambda: {"fixture": "declared"}
        engine["_cache_inputs"] = lambda _context: {"fixture": "tree"}
        engine["_toolchain"] = lambda: "fixture-toolchain"
        context = {
            "entry": {
                "file": "tools/floor/floor.sh",
                "find": "old",
                "replace": "new",
            },
            "original": "current contents\n",
        }
        initial = engine["cache_key"](context)
        changed = engine["cache_key"](dict(context, original="changed contents\n"))
        self.assertNotEqual(initial, changed, "the cache key must fingerprint the mutated file's current contents")

    def test_go_run_pattern_derives_literal_test_and_subtest_selection(self):
        engine = load_engine_symbols(
            "_go_re_escape",
            "go_run_pattern",
            assignments=("_GO_RE_META",),
        )
        package = "example.com/selection/guard"
        pattern = engine["go_run_pattern"](
            [
                package + ".Test[Brackets]/child.one",
                package + ".Test+Other/child?",
            ],
            [package],
        )
        self.assertEqual(
            pattern,
            "^(Test\\[Brackets\\]|Test\\+Other)$/^(child\\.one|child\\?)$",
        )
        self.assertIsNone(engine["go_run_pattern"](["other.module.TestNope"], [package]))

    def test_full_package_mode_disables_selective_go_runs_and_baseline_selection(self):
        root, repo, _workdir = self.make_repo(
            {
                "go.mod": "module example.com/fullpackage\n\ngo 1.24\n",
                "guard/guard_test.go": "package guard\n",
            }
        )
        invocation_log = root / "go-invocations.jsonl"
        fake_go = self.write_program(
            root / "fake-go",
            f"""
            import json
            import sys
            from pathlib import Path

            args = sys.argv[1:]
            with Path({str(invocation_log)!r}).open("a") as f:
                f.write(json.dumps(args) + "\\n")
            print(json.dumps({{"Action": "run", "Package": "example.com/fullpackage/guard", "Test": "TestWanted"}}))
            print(json.dumps({{"Action": "pass", "Package": "example.com/fullpackage/guard", "Test": "TestWanted"}}))
            print(json.dumps({{"Action": "pass", "Package": "example.com/fullpackage/guard"}}))
            """,
        )
        engine = load_engine_symbols(
            "sanitized_runner_env",
            "_go_re_escape",
            "go_run_pattern",
            "go_import_paths",
            "go_tests_that_ran",
            "classify_go_events",
            "run_runner",
            "run_go",
            "runner_package_set",
            "baseline_key",
            assignments=("_GO_RE_META", "REFUSED_SKIP_MARKER"),
        )
        engine["repo_root"] = str(repo)
        engine["mutate_go_cmd"] = str(fake_go)
        expected = "example.com/fullpackage/guard.TestWanted"
        before = dict(os.environ)
        self.addCleanup(lambda: (os.environ.clear(), os.environ.update(before)))
        os.environ["FLOOR_MUTATION_FULL_PACKAGE"] = "1"
        self.assertEqual(
            engine["baseline_key"]("go", ["guard/guard_test.go"], str(repo), [expected])[-1],
            None,
        )
        output = root / "events.json"
        rc, *_ = engine["run_go"](
            ["guard/guard_test.go"], str(output), str(repo), str(repo), expect_fail=[expected]
        )
        self.assertEqual(rc, 0)
        [call] = [json.loads(line) for line in invocation_log.read_text().splitlines()]
        self.assertNotIn("-run", call, "whole-package mode must not leave a selective runner flag behind")

    def test_tagged_go_entries_pass_their_tags_and_get_their_own_baseline(self):
        root, repo, _workdir = self.make_repo(
            {
                "go.mod": "module example.com/tagged\n\ngo 1.24\n",
                "guard/guard_test.go": "package guard\n",
            }
        )
        invocation_log = root / "go-invocations.jsonl"
        fake_go = self.write_program(
            root / "fake-go",
            f"""
            import json
            import sys
            from pathlib import Path

            args = sys.argv[1:]
            with Path({str(invocation_log)!r}).open("a") as f:
                f.write(json.dumps(args) + "\\n")
            print(json.dumps({{"Action": "pass", "Package": "example.com/tagged/guard"}}))
            """,
        )
        engine = load_engine_symbols(
            "sanitized_runner_env",
            "_go_re_escape",
            "go_run_pattern",
            "go_import_paths",
            "go_tests_that_ran",
            "classify_go_events",
            "run_runner",
            "run_go",
            "runner_package_set",
            "baseline_key",
            assignments=("_GO_RE_META", "REFUSED_SKIP_MARKER"),
        )
        engine["repo_root"] = str(repo)
        engine["mutate_go_cmd"] = str(fake_go)
        plain = engine["baseline_key"]("go", ["guard/guard_test.go"], str(repo))
        tagged = engine["baseline_key"]("go", ["guard/guard_test.go"], str(repo), None, ["failpoint"])
        self.assertEqual(len(plain), 4)
        self.assertEqual(tagged[:4], plain)
        self.assertEqual(tagged[4], ("failpoint",))
        rc, *_ = engine["run_go"](["guard/guard_test.go"], str(root / "events.json"), str(repo), str(repo), tags=["failpoint"])
        self.assertEqual(rc, 0)
        [call] = [json.loads(line) for line in invocation_log.read_text().splitlines()]
        self.assertIn("-tags", call)
        self.assertEqual(call[call.index("-tags") + 1], "failpoint")

    def test_selective_go_baseline_and_mutant_use_the_identical_run_pattern(self):
        root, repo, workdir = self.make_repo(
            {
                "go.mod": "module example.com/selection\n\ngo 1.24\n",
                "guard/guard_test.go": "package guard\n",
            }
        )
        invocation_log = root / "go-invocations.jsonl"
        expected = "example.com/selection/guard.TestWanted"
        fake_go = self.write_program(
            root / "fake-go",
            f"""
            import json
            import sys
            from pathlib import Path

            args = sys.argv[1:]
            with Path({str(invocation_log)!r}).open("a") as f:
                f.write(json.dumps(args) + "\\n")
            print(json.dumps({{"Action": "run", "Package": "example.com/selection/guard", "Test": "TestWanted"}}))
            print(json.dumps({{"Action": "pass", "Package": "example.com/selection/guard", "Test": "TestWanted"}}))
            print(json.dumps({{"Action": "pass", "Package": "example.com/selection/guard"}}))
            """,
        )
        engine = load_engine_symbols(
            "sanitized_runner_env",
            "git",
            "_go_re_escape",
            "go_run_pattern",
            "go_import_paths",
            "go_tests_that_ran",
            "classify_go_events",
            "run_runner",
            "run_go",
            "progress",
            "runner_package_set",
            "baseline_key",
            "source_tree_unmutated",
            "run_baseline",
            assignments=("_GO_RE_META", "REFUSED_SKIP_MARKER"),
        )
        engine["repo_root"] = str(repo)
        engine["workdir"] = str(workdir)
        engine["mutate_go_cmd"] = str(fake_go)
        specs = ["guard/guard_test.go"]
        key = engine["baseline_key"]("go", specs, str(repo), [expected])
        context = {
            "entry": {"specs": specs, "expect_fail": [expected]},
            "entry_cwd": str(repo),
            "run_specs": engine["run_go"],
            "result": {},
            "idx": 0,
        }
        record, rc, *_ = engine["run_baseline"](0, {"key": key, "contexts": [context]})
        self.assertEqual(rc, 0)
        self.assertEqual(record["selected_tests"], [expected])
        mutant_output = root / "mutant-events.json"
        engine["run_go"](specs, str(mutant_output), str(repo), str(repo), expect_fail=[expected])

        calls = [json.loads(line) for line in invocation_log.read_text().splitlines()]
        self.assertEqual(len(calls), 2)
        baseline_run = calls[0][calls[0].index("-run") + 1]
        mutant_run = calls[1][calls[1].index("-run") + 1]
        self.assertEqual(baseline_run, mutant_run)

    def test_uncached_go_mutant_passes_expect_fail_to_the_selective_runner(self):
        root, repo, _workdir = self.make_repo(
            {
                "go.mod": "module example.com/mutantside\n\ngo 1.24\n",
                "guard/guard.go": "package guard\n\nconst State = \"clean\"\n",
                "guard/guard_test.go": "package guard\n",
            }
        )
        holder = root / "slot"
        checkout = holder / "repo"
        shutil.copytree(repo, checkout)
        invocation_log = root / "go-invocations.jsonl"
        expected = "example.com/mutantside/guard.TestGuard"
        fake_go = self.write_program(
            root / "fake-go",
            f"""
            import json
            import sys
            from pathlib import Path

            args = sys.argv[1:]
            with Path({str(invocation_log)!r}).open("a") as f:
                f.write(json.dumps(args) + "\\n")
            package = "example.com/mutantside/guard"
            if "-run" not in args:
                raise SystemExit("mutant-side runner was not selective")
            print(json.dumps({{"Action": "run", "Package": package, "Test": "TestGuard"}}))
            print(json.dumps({{"Action": "fail", "Package": package, "Test": "TestGuard"}}))
            print(json.dumps({{"Action": "fail", "Package": package}}))
            raise SystemExit(1)
            """,
        )
        engine = load_engine_symbols(
            "sanitized_runner_env",
            "_go_re_escape",
            "go_run_pattern",
            "go_import_paths",
            "go_tests_that_ran",
            "classify_go_events",
            "run_runner",
            "run_go",
            "_run_mutant_uncached",
            assignments=("_GO_RE_META", "REFUSED_SKIP_MARKER"),
        )
        engine["repo_root"] = str(repo)
        engine["mutate_go_cmd"] = str(fake_go)
        engine["acquire_slot"] = lambda: (str(holder), str(checkout))
        released = []
        engine["release_slot"] = lambda *args: released.append(args)
        engine["progress"] = lambda *_args, **_kwargs: None
        context = {
            "idx": 4,
            "runner": "go",
            "entry": {
                "file": "guard/guard.go",
                "find": "clean",
                "replace": "broken",
                "specs": ["guard/guard_test.go"],
                "expect_fail": [expected],
            },
            "result": {},
            "original": "package guard\n\nconst State = \"clean\"\n",
            "cwd_rel": ".",
            "baseline_key": ("go", ("guard",), ".", (expected,)),
            "run_specs": engine["run_go"],
        }
        _idx, result, critical = engine["_run_mutant_uncached"](context)
        self.assertIsNone(critical)
        self.assertTrue(result["ok"])
        [call] = [json.loads(line) for line in invocation_log.read_text().splitlines()]
        self.assertIn("-run", call, "the mutant-side call must inherit expect_fail selection")
        self.assertEqual(released, [(str(holder), str(checkout), True)])

    def test_each_uncached_mutant_reports_elapsed_time(self):
        root, repo, _workdir = self.make_repo({"guarded.txt": "clean\n"})
        holder = root / "slot"
        checkout = holder / "repo"
        checkout.mkdir(parents=True)
        (checkout / "guarded.txt").write_text("clean\n")
        engine = load_engine_symbols("_run_mutant_uncached")
        engine["repo_root"] = str(repo)
        progress = []
        released = []
        expected = "example.com/elapsed.TestGuard"

        engine["acquire_slot"] = lambda: (str(holder), str(checkout))
        engine["release_slot"] = lambda *args: released.append(args)
        engine["progress"] = lambda kind, state, **fields: progress.append((kind, state, fields))

        def run_specs(_specs, _out_json, _cwd, _execution_root, expect_fail=None):
            self.assertEqual((checkout / "guarded.txt").read_text(), "broken\n")
            self.assertIsNone(expect_fail)
            return 1, [expected], "", "", 0, False, False

        context = {
            "idx": 9,
            "runner": "go",
            "entry": {
                "file": "guarded.txt",
                "find": "clean",
                "replace": "broken",
                "specs": ["guarded_test.go"],
                "expect_fail": [expected],
            },
            "result": {},
            "original": "clean\n",
            "cwd_rel": ".",
            "baseline_key": ("go", (".",), ".", None),
            "run_specs": run_specs,
        }
        _idx, result, critical = engine["_run_mutant_uncached"](context)
        self.assertTrue(result["ok"])
        self.assertIsNone(critical)
        self.assertEqual((checkout / "guarded.txt").read_text(), "clean\n")
        self.assertEqual(released, [(str(holder), str(checkout), True)])
        finish = next(fields for kind, state, fields in progress if (kind, state) == ("mutant", "finish"))
        self.assertIsInstance(finish["elapsed_ms"], int)
        self.assertGreaterEqual(finish["elapsed_ms"], 0)

    def test_cache_keeps_only_clean_kills_and_invalidates_every_declared_input(self):
        root, repo, _workdir = self.make_repo(
            {
                "go.mod": "module example.com/cachefixture\n\ngo 1.24\n",
                "guard/guard_test.go": "package guard\n",
                "guard/guard.go": "package guard\n",
                "dep/dep.go": "package dep\n",
            }
        )
        cache_dir = root / "cache"
        home = root / "home"
        home_config = home / ".config/floor.rc"
        home_config.parent.mkdir(parents=True)
        home_config.write_text("revision=1\n")
        external_input = root / "outside-module.txt"
        external_input.write_text("revision=1\n")
        path_bin = root / "bin"
        path_bin.mkdir()
        declared_tool = self.write_program(path_bin / "declared-tool", "raise SystemExit(0)\n")
        input_manifest = root / "cache-inputs.json"
        input_manifest.write_text(json.dumps({
            "version": 1,
            "hermetic": True,
            "environment": ["HOME", "PATH"],
            "executables": ["declared-tool"],
            "paths": ["$HOME/.config/floor.rc", str(external_input)],
        }))
        toolchain = root / "toolchain.txt"
        toolchain.write_text("go1.fixture darwin arm64\n")
        fake_go = self.write_program(
            root / "fake-go",
            f"""
            import sys
            from pathlib import Path

            args = sys.argv[1:]
            if args and args[0] == "list":
                print({str(repo / 'guard')!r})
                print({str(repo / 'dep')!r})
            elif args and args[0] == "env":
                print(Path({str(toolchain)!r}).read_text(), end="")
            else:
                raise SystemExit(2)
            """,
        )
        engine = load_engine_symbols(
            "sanitized_runner_env",
            "git",
            "_hash_filesystem",
            "_filesystem_id",
            "_resolve_declared_path",
            "_resolve_executable",
            "_declared_cache_inputs",
            "_tree_id",
            "_cache_inputs",
            "_toolchain",
            "_write_cache_debug",
            "cache_key",
            "cache_get",
            "cache_put",
            assignments=("_cache_dir", "_cache_inputs_memo", "_cache_lock", "_cache_debug_lock", "_toolchain_id", "DEFAULT_CACHE_EXTRA", "_CACHE_INPUT_MANIFEST_ENV", "_declared_cache_inputs_memo", "CACHED_FIELDS"),
        )
        engine["repo_root"] = str(repo)
        engine["mutate_go_cmd"] = str(fake_go)
        engine["mutate_jest_cmd"] = sys.executable
        engine["_cache_dir"] = str(cache_dir)
        engine["DEFAULT_CACHE_EXTRA"] = ""
        context = {
            "runner": "go",
            "baseline_key": ("go", ("guard",), ".", ("example.com/cachefixture/guard.TestGuard",)),
            "entry": {
                "file": "guard/guard.go",
                "find": "package guard",
                "replace": "package guard // broken",
                "specs": ["guard/guard_test.go"],
            },
            "original": (repo / "guard/guard.go").read_text(),
        }

        before = dict(os.environ)
        self.addCleanup(lambda: (os.environ.clear(), os.environ.update(before)))
        os.environ.pop("FLOOR_MUTATION_FULL_PACKAGE", None)
        os.environ.pop("PEER_TEST_GEMINI_FENCE_PROBES", None)
        os.environ.pop("FLOOR_MUTATION_CACHE_INPUTS", None)
        os.environ["HOME"] = str(home)
        os.environ["PATH"] = str(path_bin) + os.pathsep + before["PATH"]
        engine["_cache_inputs_memo"] = {}
        engine["_toolchain_id"] = []
        self.assertIsNone(engine["cache_key"](context), "cache must stay disabled without a hermetic-input declaration")
        os.environ["FLOOR_MUTATION_CACHE_INPUTS"] = str(input_manifest)
        initial = engine["cache_key"](context)
        self.assertIsNotNone(initial)
        engine["cache_put"](initial, {"ok": True, "killed": True, "observed_failing": ["guard"]})
        self.assertTrue((cache_dir / (initial + ".json")).exists())
        self.assertEqual(engine["cache_get"](initial)["observed_failing"], ["guard"])

        unclean = initial + "unclean"
        (cache_dir / (unclean + ".json")).write_text(json.dumps({"ok": True, "killed": False}))
        self.assertIsNone(engine["cache_get"](unclean), "a cached survivor must never replay as evidence")

        survivor = initial + "survivor"
        engine["cache_put"](survivor, {"ok": True, "killed": False})
        self.assertFalse((cache_dir / (survivor + ".json")).exists(), "survivors must never be cached")

        changed_mutation = dict(context)
        changed_mutation["entry"] = dict(context["entry"], replace="package guard // differently broken")
        self.assertNotEqual(
            initial,
            engine["cache_key"](changed_mutation),
            "find/replace text changes must miss even when all external inputs match",
        )
        changed_contents = dict(context, original=context["original"] + "// local source changed\n")
        self.assertNotEqual(
            initial,
            engine["cache_key"](changed_contents),
            "the current mutated file contents must be part of the cache key",
        )

        home_config.write_text("revision=2\n")
        engine["_declared_cache_inputs_memo"] = []
        changed_home = engine["cache_key"](context)
        self.assertNotEqual(initial, changed_home, "$HOME configuration changes must miss")
        home_config.write_text("revision=1\n")

        declared_tool.write_text("#!" + sys.executable + "\nraise SystemExit(1)\n")
        engine["_declared_cache_inputs_memo"] = []
        changed_path_binary = engine["cache_key"](context)
        self.assertNotEqual(initial, changed_path_binary, "declared PATH binary changes must miss")
        self.write_program(declared_tool, "raise SystemExit(0)\n")

        external_input.write_text("revision=2\n")
        engine["_declared_cache_inputs_memo"] = []
        changed_external = engine["cache_key"](context)
        self.assertNotEqual(initial, changed_external, "declared non-module inputs must miss")
        external_input.write_text("revision=1\n")

        toolchain.write_text("go2.fixture darwin arm64\n")
        engine["_toolchain_id"] = []
        engine["_declared_cache_inputs_memo"] = []
        changed_toolchain = engine["cache_key"](context)
        self.assertNotEqual(initial, changed_toolchain, "toolchain changes must miss")
        self.assertIsNone(engine["cache_get"](changed_toolchain))

        toolchain.write_text("go1.fixture darwin arm64\n")
        engine["_toolchain_id"] = []
        os.environ["FLOOR_MUTATION_FULL_PACKAGE"] = "1"
        changed_env = engine["cache_key"](context)
        self.assertNotEqual(initial, changed_env, "runner-mode changes must miss")
        self.assertIsNone(engine["cache_get"](changed_env))
        os.environ.pop("FLOOR_MUTATION_FULL_PACKAGE")

        first_workdir = root / "work-a"
        second_workdir = root / "work-b"
        first_slot_root = root / "slots-a"
        second_slot_root = root / "slots-b"
        for path in (first_workdir, second_workdir, first_slot_root, second_slot_root):
            path.mkdir()
        os.environ["FLOOR_MUTATION_CACHE_DEBUG"] = "1"
        os.environ["TMPDIR"] = str(first_workdir)
        os.environ["TMP"] = str(first_workdir)
        os.environ["TEMP"] = str(first_workdir)
        os.environ["GOCACHE"] = str(first_workdir / "go-cache")
        engine["workdir"] = str(first_workdir)
        engine["_slot_root"] = str(first_slot_root)
        engine["_declared_cache_inputs_memo"] = []
        first_run_key = engine["cache_key"](context)

        os.environ["TMPDIR"] = str(second_workdir)
        os.environ["TMP"] = str(second_workdir)
        os.environ["TEMP"] = str(second_workdir)
        os.environ["GOCACHE"] = str(second_workdir / "go-cache")
        engine["workdir"] = str(second_workdir)
        engine["_slot_root"] = str(second_slot_root)
        engine["_declared_cache_inputs_memo"] = []
        second_run_key = engine["cache_key"](context)
        self.assertEqual(first_run_key, second_run_key, "scratch paths and stable-slot roots must not fragment verdict cache keys")
        debug_records = [json.loads(line) for line in (cache_dir / "cache-debug.jsonl").read_text().splitlines()]
        self.assertEqual([record["key"] for record in debug_records[-2:]], [first_run_key, second_run_key])
        self.assertFalse(
            {"TMPDIR", "TMP", "TEMP", "GOCACHE", "GOTMPDIR"}
            & set(debug_records[-1]["components"]["declared"]["environment"]),
        )

        (repo / "dep/dep.go").write_text("package dep\n\nconst Revision = 2\n")
        self.git(repo, "add", "dep/dep.go")
        self.git(repo, "commit", "-qm", "dependency changed")
        engine["_cache_inputs_memo"] = {}
        changed_dependency = engine["cache_key"](context)
        self.assertNotEqual(initial, changed_dependency, "dependency-tree changes must miss")
        self.assertIsNone(engine["cache_get"](changed_dependency))

    def test_last_green_chooses_the_nearest_clean_ancestor_and_refuses_blocked_mode(self):
        root, repo, _workdir = self.make_repo({"tracked.txt": "base\n"})
        older = subprocess.check_output(["git", "-C", str(repo), "rev-parse", "HEAD"], text=True).strip()
        (repo / "tracked.txt").write_text("middle\n")
        self.git(repo, "add", "tracked.txt")
        self.git(repo, "commit", "-qm", "middle")
        newest = subprocess.check_output(["git", "-C", str(repo), "rev-parse", "HEAD"], text=True).strip()
        (repo / "tracked.txt").write_text("head\n")
        self.git(repo, "add", "tracked.txt")
        self.git(repo, "commit", "-qm", "head")
        branch = subprocess.check_output(["git", "-C", str(repo), "branch", "--show-current"], text=True).strip()
        self.git(repo, "checkout", "-qb", "foreign", older)
        (repo / "foreign.txt").write_text("not on the tested history\n")
        self.git(repo, "add", "foreign.txt")
        self.git(repo, "commit", "-qm", "foreign")
        foreign = subprocess.check_output(["git", "-C", str(repo), "rev-parse", "HEAD"], text=True).strip()
        self.git(repo, "checkout", "-q", branch)
        agents = repo / ".agents"
        agents.mkdir()
        (agents / "floor-older.json").write_text(json.dumps({"sha": older, "ok": True, "dirty": False, "synthetic": False, "mutation_proof": {"ok": True, "cache_hits": 0}}))
        (agents / "floor-newest-no-proof.json").write_text(json.dumps({"sha": newest, "ok": True, "dirty": False, "synthetic": False, "mutation_proof": None}))
        (agents / "floor-newest-malformed-proof.json").write_text(json.dumps({"sha": newest, "ok": True, "dirty": False, "synthetic": False, "mutation_proof": "green"}))
        (agents / "floor-dirty.json").write_text(json.dumps({"sha": newest, "ok": True, "dirty": True, "synthetic": False}))
        (agents / "floor-bad-proof.json").write_text(json.dumps({"sha": newest, "ok": True, "dirty": False, "synthetic": False, "mutation_proof": {"ok": False}}))
        (agents / "floor-foreign.json").write_text(json.dumps({"sha": foreign, "ok": True, "dirty": False, "synthetic": False}))

        resolved = subprocess.run([sys.executable, str(LAST_GREEN), str(repo)], capture_output=True, text=True)
        self.assertEqual(resolved.returncode, 0, resolved.stderr)
        self.assertEqual(resolved.stdout.strip(), older)
        self.assertIn("2 commit(s) behind HEAD", resolved.stderr)

        refused = subprocess.run(
            [str(FLOOR), "--repo-root", str(repo), "--base", "last-green", "--expect", "manifest.json", "--expect-blocked", "blocked.json", "--json"],
            capture_output=True,
            text=True,
        )
        self.assertEqual(refused.returncode, 2)
        self.assertIn("--base last-green cannot be combined with --expect-blocked", refused.stderr)

    def test_last_green_rejects_each_nonreceipt_fixture_independently(self):
        _root, repo, _workdir = self.make_repo({"tracked.txt": "base\n"})
        older = subprocess.check_output(["git", "-C", str(repo), "rev-parse", "HEAD"], text=True).strip()
        (repo / "tracked.txt").write_text("middle\n")
        self.git(repo, "add", "tracked.txt")
        self.git(repo, "commit", "-qm", "middle")
        newest = subprocess.check_output(["git", "-C", str(repo), "rev-parse", "HEAD"], text=True).strip()
        (repo / "tracked.txt").write_text("head\n")
        self.git(repo, "add", "tracked.txt")
        self.git(repo, "commit", "-qm", "head")
        head = subprocess.check_output(["git", "-C", str(repo), "rev-parse", "HEAD"], text=True).strip()
        agents = repo / ".agents"
        agents.mkdir()

        def receipt(sha, **overrides):
            value = {
                "sha": sha,
                "ok": True,
                "dirty": False,
                "synthetic": False,
                "mutation_proof": {"ok": True, "cache_hits": 0},
            }
            value.update(overrides)
            return value

        (agents / "floor-fallback.json").write_text(json.dumps(receipt(older)))
        cases = {
            "ok-false": receipt(newest, ok=False),
            "synthetic": receipt(newest, synthetic=True),
            "dirty": receipt(newest, dirty=True),
            "foreign": receipt("f" * 40),
            "at-head": receipt(head),
            "short-sha": receipt(newest[:12]),
            "no-proof": receipt(newest, mutation_proof=None),
            "missing-cache-hits": receipt(newest, mutation_proof={"ok": True}),
            "boolean-cache-hits": receipt(newest, mutation_proof={"ok": True, "cache_hits": False}),
            "cached-proof": receipt(newest, mutation_proof={"ok": True, "cache_hits": 1}),
        }
        for name, candidate in cases.items():
            with self.subTest(name=name):
                candidate_path = agents / "floor-candidate.json"
                candidate_path.write_text(json.dumps(candidate))
                resolved = subprocess.run([sys.executable, str(LAST_GREEN), str(repo)], capture_output=True, text=True)
                self.assertEqual(resolved.returncode, 0, resolved.stderr)
                self.assertEqual(resolved.stdout.strip(), older)

        (agents / "floor-candidate.json").write_text(json.dumps(receipt(newest)))
        resolved = subprocess.run([sys.executable, str(LAST_GREEN), str(repo)], capture_output=True, text=True)
        self.assertEqual(resolved.returncode, 0, resolved.stderr)
        self.assertEqual(resolved.stdout.strip(), newest)

    def test_whole_package_go_baselines_union_packages_unless_serialized(self):
        root, repo, workdir = self.make_repo(
            {
                "go.mod": "module example.com/unionfixture\n\ngo 1.24\n",
                "alpha/alpha_test.go": "package alpha\n",
                "beta/beta_test.go": "package beta\n",
            }
        )
        invocation_log = root / "go-invocations.jsonl"
        fake_go = self.write_program(
            root / "fake-go",
            f"""
            import json
            import sys
            from pathlib import Path

            packages = [arg.replace('\\\\', '/') for arg in sys.argv[1:] if arg.endswith(('alpha', 'beta'))]
            with Path({str(invocation_log)!r}).open("a") as f:
                f.write(json.dumps(packages) + "\\n")
            for path in packages:
                package = 'example.com/unionfixture/' + path.rsplit('/', 1)[-1]
                test = 'TestAlpha' if package.endswith('/alpha') else 'TestBeta'
                print(json.dumps({{"Action": "run", "Package": package, "Test": test}}))
                if test == "TestAlpha":
                    print(json.dumps({{"Action": "fail", "Package": package, "Test": test}}))
                    print(json.dumps({{"Action": "fail", "Package": package}}))
                else:
                    print(json.dumps({{"Action": "pass", "Package": package, "Test": test}}))
                    print(json.dumps({{"Action": "pass", "Package": package}}))
            raise SystemExit(1 if any(path.endswith('/alpha') for path in packages) else 0)
            """,
        )
        engine = load_engine_symbols(
            "sanitized_runner_env",
            "git",
            "_go_re_escape",
            "go_run_pattern",
            "go_import_paths",
            "classify_go_events",
            "run_runner",
            "progress",
            "source_tree_unmutated",
            "go_union_baseline",
            assignments=("_GO_RE_META", "REFUSED_SKIP_MARKER"),
        )
        engine["repo_root"] = str(repo)
        engine["workdir"] = str(workdir)
        engine["mutate_go_cmd"] = str(fake_go)
        contexts = []
        for idx, package in enumerate(("alpha", "beta")):
            spec = f"{package}/{package}_test.go"
            contexts.append({
                "entry": {"specs": [spec]},
                "entry_cwd": str(repo),
                "result": {},
                "idx": idx,
            })
        groups = [
            {"key": ("go", ("alpha",), ".", None), "contexts": [contexts[0]]},
            {"key": ("go", ("beta",), ".", None), "contexts": [contexts[1]]},
        ]
        before = dict(os.environ)
        self.addCleanup(lambda: (os.environ.clear(), os.environ.update(before)))
        os.environ.pop("FLOOR_MUTATION_SERIAL_BASELINES", None)
        results = engine["go_union_baseline"](list(enumerate(groups)))
        calls = [json.loads(line) for line in invocation_log.read_text().splitlines()]
        expected_call = [
            os.path.realpath(repo / "alpha").replace("\\", "/"),
            os.path.realpath(repo / "beta").replace("\\", "/"),
        ]
        self.assertEqual(calls, [expected_call])
        self.assertEqual(results[0][1], 1)
        self.assertEqual(results[0][2], ["example.com/unionfixture/alpha.TestAlpha"])
        self.assertEqual(results[1][1], 0)
        self.assertEqual(results[1][2], [])
        self.assertTrue(results[0][0]["union"])
        self.assertTrue(results[1][0]["union"])

        os.environ["FLOOR_MUTATION_SERIAL_BASELINES"] = "1"
        self.assertEqual(engine["go_union_baseline"](list(enumerate(groups))), {})
        self.assertEqual(
            [json.loads(line) for line in invocation_log.read_text().splitlines()],
            [expected_call],
            "serial mode must leave each group for its own baseline run",
        )

    def test_union_baseline_fails_closed_for_missing_events_build_failure_dirty_tree_and_import_mismatch(self):
        root, repo, workdir = self.make_repo(
            {
                "go.mod": "module example.com/unionfailclosed\n\ngo 1.24\n",
                "alpha/alpha_test.go": "package alpha\n",
                "beta/beta_test.go": "package beta\n",
            }
        )
        engine = load_engine_symbols(
            "sanitized_runner_env",
            "classify_go_events",
            "go_union_baseline",
            assignments=("REFUSED_SKIP_MARKER",),
        )
        engine["repo_root"] = str(repo)
        engine["workdir"] = str(workdir)
        engine["mutate_go_cmd"] = "go"
        engine["progress"] = lambda *_args, **_kwargs: None
        engine["sanitized_runner_env"] = lambda _extra=None: dict(os.environ)
        engine["go_import_paths"] = lambda _dirs, _cwd: [
            "example.com/unionfailclosed/alpha",
            "example.com/unionfailclosed/beta",
        ]
        groups = [
            {"key": ("go", ("alpha",), ".", None), "contexts": [{"idx": 0}]},
            {"key": ("go", ("beta",), ".", None), "contexts": [{"idx": 1}]},
        ]
        alpha = "example.com/unionfailclosed/alpha"
        beta = "example.com/unionfailclosed/beta"

        def result(stdout):
            return subprocess.CompletedProcess(["go"], 0, stdout, "")

        engine["source_tree_unmutated"] = lambda: (True, None)
        engine["run_runner"] = lambda *_args, **_kwargs: result(
            json.dumps({"Action": "run", "Package": beta, "Test": "TestBeta"}) + "\n"
        )
        missing = engine["go_union_baseline"](list(enumerate(groups)))
        self.assertEqual(missing[0][1], 1, "a package with no union events must not look green")
        self.assertTrue(missing[0][0]["build_failed"])

        engine["run_runner"] = lambda *_args, **_kwargs: result(
            "\n".join([
                json.dumps({"Action": "run", "Package": alpha, "Test": "TestAlpha"}),
                json.dumps({"Action": "pass", "Package": alpha, "Test": "TestAlpha"}),
                json.dumps({"Action": "build-fail", "Package": beta}),
            ]) + "\n"
        )
        build_failed = engine["go_union_baseline"](list(enumerate(groups)))
        self.assertEqual([build_failed[index][1] for index in (0, 1)], [1, 1])

        engine["source_tree_unmutated"] = lambda: (False, "source tree is dirty")
        dirty = engine["go_union_baseline"](list(enumerate(groups)))
        self.assertEqual([dirty[index][1] for index in (0, 1)], [None, None])
        self.assertTrue(all(not dirty[index][0]["tree_unmutated"] for index in (0, 1)))

        engine["source_tree_unmutated"] = lambda: (True, None)
        engine["go_import_paths"] = lambda _dirs, _cwd: [alpha]
        self.assertEqual(
            engine["go_union_baseline"](list(enumerate(groups))),
            {},
            "an import-path count mismatch must fall back to individual baselines, never fabricate a union green",
        )


if __name__ == "__main__":
    unittest.main()
