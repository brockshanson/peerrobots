"""Regression tests for mutation-runner environment isolation and Go events."""
import ast
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[2]
ENGINE = ROOT / "tools" / "floor" / "mutate_engine.py"
LEAK_KEY = "MUTATE_ENGINE_TEST_SECRET"


def load_go_event_classifier():
    """Load just the pure classifier without running the engine's CLI body."""
    tree = ast.parse(ENGINE.read_text(), filename=str(ENGINE))
    body = []
    for node in tree.body:
        if isinstance(node, ast.FunctionDef) and node.name == "classify_go_events":
            body.append(node)
        elif isinstance(node, ast.Assign) and any(
            isinstance(target, ast.Name) and target.id == "REFUSED_SKIP_MARKER"
            for target in node.targets
        ):
            body.append(node)
    namespace = {"json": json}
    exec(compile(ast.Module(body=body, type_ignores=[]), str(ENGINE), "exec"), namespace)
    return namespace["classify_go_events"]


class MutationRunnerEnvironmentTests(unittest.TestCase):
    def make_repo(self, runner):
        tmp = tempfile.TemporaryDirectory(prefix="mutate-engine-env-")
        root = Path(tmp.name)
        repo = root / "repo"
        workdir = root / "work"
        repo.mkdir()
        workdir.mkdir()
        self.addCleanup(tmp.cleanup)

        def write(rel, content):
            target = repo / rel
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text(content)

        subprocess.run(["git", "init", "-q", str(repo)], check=True, capture_output=True, text=True)
        subprocess.run(["git", "-C", str(repo), "config", "user.email", "floor@example.invalid"], check=True)
        subprocess.run(["git", "-C", str(repo), "config", "user.name", "floor fixture"], check=True)
        write("guarded.txt", "original\n")
        subprocess.run(["git", "-C", str(repo), "add", "."], check=True)
        subprocess.run(["git", "-C", str(repo), "commit", "-qm", "base"], check=True)
        base = subprocess.check_output(["git", "-C", str(repo), "rev-parse", "HEAD"], text=True).strip()

        spec = "guard/guard_test.go" if runner == "go" else "tests/unit/guard.test.js"
        target_file = "src/guarded.js" if runner in ("jest-syntax", "jest-transform") else "guarded.txt"
        find_text = (
            'const guarded: string = "original";'
            if runner == "jest-transform"
            else 'const guarded = "original";'
            if runner == "jest-syntax"
            else "original"
        )
        replace_text = "const guarded: string = ;" if runner == "jest-transform" else "const guarded = ;" if runner == "jest-syntax" else "mutated"
        entry = {
            "label": f"environment-isolation-{runner}",
            "file": target_file,
            "find": find_text,
            "replace": replace_text,
            "runner": "go" if runner == "go" else "jest",
            "specs": [spec],
            "expect_fail": ["example.TestGuard"] if runner == "go" else ["guard"],
        }
        write(spec, "placeholder\n")
        if runner in ("jest-syntax", "jest-transform"):
            write(target_file, find_text + "\n")
        write("tools/floor/mutations/env.json", json.dumps([entry]))
        subprocess.run(["git", "-C", str(repo), "add", "."], check=True)
        subprocess.run(["git", "-C", str(repo), "commit", "-qm", "head"], check=True)
        return root, repo, workdir, base

    def write_runner(self, root, runner, build_failure=False):
        log = root / f"{runner}-environment.jsonl"
        program = root / f"fake-{runner}"
        if runner == "go":
            body = f'''#!{sys.executable}
import json, os
from pathlib import Path
LOG = Path({str(log)!r})
with LOG.open("a") as f:
    f.write(json.dumps(dict(os.environ), sort_keys=True) + "\\n")
mutated = Path("guarded.txt").read_text() == "mutated\\n"
if mutated and {build_failure!r}:
    print(json.dumps({{"Action": "build-output", "ImportPath": "example [example.test]", "Output": "# example\\nguard.go:9:2: declared and not used: value\\n"}}))
    print(json.dumps({{"Action": "build-fail", "ImportPath": "example [example.test]"}}))
    print(json.dumps({{"Action": "fail", "Package": "example"}}))
else:
    print(json.dumps({{"Action": "fail" if mutated else "pass", "Package": "example", "Test": "TestGuard"}}))
    if mutated:
        print(json.dumps({{"Action": "fail", "Package": "example"}}))
raise SystemExit(1 if mutated else 0)
'''
        else:
            target = "src/guarded.js" if runner in ("jest-syntax", "jest-transform") else "guarded.txt"
            marker = " = ;" if runner in ("jest-syntax", "jest-transform") else None
            body = f'''#!{sys.executable}
import json, os, sys
from pathlib import Path
LOG = Path({str(log)!r})
with LOG.open("a") as f:
    f.write(json.dumps(dict(os.environ), sort_keys=True) + "\\n")
out = Path(next(arg.split("=", 1)[1] for arg in sys.argv if arg.startswith("--outputFile=")))
mutated = {marker!r} in Path({target!r}).read_text() if {marker!r} is not None else Path({target!r}).read_text() == "mutated\\n"
out.write_text(json.dumps({{"testResults": [{{"assertionResults": [{{"status": "failed" if mutated else "passed", "fullName": "guard"}}]}}]}}))
raise SystemExit(1 if mutated else 0)
'''
        program.write_text(body)
        program.chmod(0o755)
        return program, log

    def assert_runner_does_not_inherit_caller_secret(self, runner):
        root, repo, workdir, base = self.make_repo(runner)
        binary, log = self.write_runner(root, runner)
        env = dict(os.environ, **{LEAK_KEY: "must-not-reach-mutation-runners"})
        argv = [sys.executable, "-I", str(ENGINE), base, str(repo), str(workdir), str(binary), "0"]
        if runner == "go":
            argv.append(str(binary))
        result = subprocess.run(argv, capture_output=True, text=True, env=env)

        self.assertEqual(result.returncode, 0, result.stderr + result.stdout)
        observed = [json.loads(line) for line in log.read_text().splitlines()]
        self.assertEqual(len(observed), 2, "baseline and mutant runs must both be observed")
        for child_env in observed:
            self.assertNotIn(LEAK_KEY, child_env)
            if runner == "go":
                self.assertEqual(child_env.get("PEER_TEST_REQUIRE_FENCE_PROBES"), "1")

    def test_go_runner_does_not_inherit_caller_environment(self):
        self.assert_runner_does_not_inherit_caller_secret("go")

    def test_jest_runner_does_not_inherit_caller_environment(self):
        self.assert_runner_does_not_inherit_caller_secret("jest")

    def test_go_runner_passes_through_gemini_fence_probes_decline(self):
        """An explicit CI decline must reach
        the go runner's subprocess, even though an arbitrary caller secret
        must not. Dropping the decline turns an honest "do not spend quota" into
        an unset variable, which PEER_TEST_REQUIRE_FENCE_PROBES=1 then fails
        closed on instead of skipping quietly.
        """
        root, repo, workdir, base = self.make_repo("go")
        binary, log = self.write_runner(root, "go")
        env = dict(
            os.environ,
            **{LEAK_KEY: "must-not-reach-mutation-runners", "PEER_TEST_GEMINI_FENCE_PROBES": "0"},
        )
        argv = [sys.executable, "-I", str(ENGINE), base, str(repo), str(workdir), str(binary), "0", str(binary)]
        result = subprocess.run(argv, capture_output=True, text=True, env=env)

        self.assertEqual(result.returncode, 0, result.stderr + result.stdout)
        observed = [json.loads(line) for line in log.read_text().splitlines()]
        self.assertEqual(len(observed), 2, "baseline and mutant runs must both be observed")
        for child_env in observed:
            self.assertNotIn(LEAK_KEY, child_env)
            self.assertEqual(child_env.get("PEER_TEST_GEMINI_FENCE_PROBES"), "0")

    def test_build_failed_go_mutant_has_a_distinct_non_proof_result(self):
        root, repo, workdir, base = self.make_repo("go")
        binary, _ = self.write_runner(root, "go", build_failure=True)
        result = subprocess.run(
            [sys.executable, "-I", str(ENGINE), base, str(repo), str(workdir), str(binary), "0", str(binary)],
            capture_output=True,
            text=True,
        )

        self.assertEqual(result.returncode, 1, result.stderr + result.stdout)
        mutation = json.loads(result.stdout)["mutations"][0]
        self.assertEqual(mutation["build_failed"], True)
        self.assertEqual(mutation["killed"], False)
        self.assertEqual(
            mutation["error"],
            "mutant does not compile; the entry proves nothing (fix find/replace so the mutant builds)",
        )
        self.assertEqual(mutation["detail"], "guard.go:9:2: declared and not used: value")
        self.assertNotIn("missing_expected_fail", mutation)

    def test_javascript_syntax_error_is_not_counted_as_a_killed_mutant(self):
        root, repo, workdir, base = self.make_repo("jest-syntax")
        binary, _ = self.write_runner(root, "jest-syntax")
        result = subprocess.run(
            [sys.executable, "-I", str(ENGINE), base, str(repo), str(workdir), str(binary), "0"],
            capture_output=True,
            text=True,
        )

        self.assertEqual(result.returncode, 1, result.stderr + result.stdout)
        mutation = json.loads(result.stdout)["mutations"][0]
        self.assertEqual(mutation["build_failed"], True)
        self.assertEqual(mutation["killed"], False)
        self.assertEqual(
            mutation["error"],
            "mutant does not compile; the entry proves nothing (fix find/replace so the mutant builds)",
        )
        self.assertRegex(mutation["detail"], r"SyntaxError")

    def test_node_check_skips_a_mutant_when_the_jest_baseline_needs_a_transform(self):
        root, repo, workdir, base = self.make_repo("jest-transform")
        binary, _ = self.write_runner(root, "jest-transform")
        result = subprocess.run(
            [sys.executable, "-I", str(ENGINE), base, str(repo), str(workdir), str(binary), "0"],
            capture_output=True,
            text=True,
        )

        self.assertEqual(result.returncode, 0, result.stderr + result.stdout)
        mutation = json.loads(result.stdout)["mutations"][0]
        self.assertTrue(mutation["killed"])
        self.assertFalse(mutation.get("build_failed", False))
        self.assertEqual(
            mutation["node_syntax_check"],
            "not_applicable: baseline does not parse with node --check",
        )

    def test_classify_go_events_marks_an_explicit_build_failure(self):
        classify = load_go_event_classifier()
        stdout = "\n".join([
            json.dumps({"Action": "build-fail", "Package": "example"}),
            json.dumps({"Action": "fail", "Package": "example"}),
        ])

        real, refused, build_failed, pkg_failed_without_test_failure = classify(stdout)

        self.assertEqual(real, [])
        self.assertEqual(refused, [])
        self.assertTrue(build_failed)
        self.assertTrue(pkg_failed_without_test_failure)

    def test_classify_go_events_keeps_an_only_test_failure_as_a_test_failure(self):
        classify = load_go_event_classifier()
        stdout = "\n".join([
            json.dumps({"Action": "fail", "Package": "example", "Test": "TestOnly"}),
            json.dumps({"Action": "fail", "Package": "example"}),
        ])

        real, refused, build_failed, pkg_failed_without_test_failure = classify(stdout)

        self.assertEqual(real, ["example.TestOnly"])
        self.assertEqual(refused, [])
        self.assertFalse(build_failed)
        self.assertFalse(pkg_failed_without_test_failure)

    def test_classify_go_events_does_not_tolerate_another_package_without_test_events(self):
        classify = load_go_event_classifier()
        stdout = "\n".join([
            json.dumps({
                "Action": "output",
                "Package": "fence",
                "Test": "TestFence",
                "Output": "PEER_TEST_REQUIRE_FENCE_PROBES=1: refusing to skip a behavioural fence probe\\n",
            }),
            json.dumps({"Action": "fail", "Package": "fence", "Test": "TestFence"}),
            json.dumps({"Action": "fail", "Package": "fence"}),
            json.dumps({"Action": "fail", "Package": "broken"}),
        ])

        real, refused, build_failed, pkg_failed_without_test_failure = classify(stdout)

        self.assertEqual(real, [])
        self.assertEqual(refused, ["fence.TestFence"])
        self.assertFalse(build_failed)
        self.assertTrue(pkg_failed_without_test_failure)

    def test_all_refused_probe_does_not_make_another_package_green(self):
        root, repo, workdir, base = self.make_repo("go")
        fake_go = root / "all-refused-go"
        fake_go.write_text(f'''#!{sys.executable}
import json
from pathlib import Path
if Path("guarded.txt").read_text() == "mutated\\n":
    print(json.dumps({{"Action": "fail", "Package": "example", "Test": "TestGuard"}}))
    print(json.dumps({{"Action": "fail", "Package": "example"}}))
else:
    print(json.dumps({{"Action": "output", "Package": "fence", "Test": "TestFence", "Output": "PEER_TEST_REQUIRE_FENCE_PROBES=1: refusing to skip a behavioural fence probe\\n"}}))
    print(json.dumps({{"Action": "fail", "Package": "fence", "Test": "TestFence"}}))
    print(json.dumps({{"Action": "fail", "Package": "fence"}}))
    print(json.dumps({{"Action": "fail", "Package": "broken"}}))
raise SystemExit(1)
''')
        fake_go.chmod(0o755)
        result = subprocess.run(
            [sys.executable, "-I", str(ENGINE), base, str(repo), str(workdir), "unused-jest", "0", str(fake_go)],
            capture_output=True,
            text=True,
        )

        self.assertEqual(result.returncode, 1, result.stderr + result.stdout)
        receipt = json.loads(result.stdout)
        self.assertFalse(receipt["baselines"][0]["ok"])
        self.assertTrue(receipt["baselines"][0]["pkg_failed_without_test_failure"])
        self.assertEqual(
            receipt["mutations"][0]["error"],
            "baseline (unmutated) is not green — proves nothing",
        )

    def test_real_go_unused_local_is_reported_as_a_non_proof_build_failure(self):
        if shutil.which("go") is None:
            self.skipTest("go is not installed")

        tmp = tempfile.TemporaryDirectory(prefix="mutate-engine-real-go-")
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        repo = root / "repo"
        workdir = root / "work"
        repo.mkdir()
        workdir.mkdir()

        def write(rel, content):
            target = repo / rel
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text(content)

        def git(*args):
            subprocess.run(["git", "-C", str(repo), *args], check=True, capture_output=True, text=True)

        git("init", "-q")
        git("config", "user.email", "fixture@example.invalid")
        git("config", "user.name", "floor fixture")
        write("go.mod", "module example.com/compilefixture\n\ngo 1.24\n")
        write(
            "guard/guard.go",
            "package guard\n\nfunc guarded() int {\n\tvalue := 1\n\t_ = value\n\treturn 1\n}\n",
        )
        git("add", ".")
        git("commit", "-qm", "base")
        base = subprocess.check_output(["git", "-C", str(repo), "rev-parse", "HEAD"], text=True).strip()

        write(
            "guard/guard_test.go",
            "package guard\n\nimport \"testing\"\n\nfunc TestGuard(t *testing.T) { if guarded() != 1 { t.Fatal(\"bad result\") } }\n",
        )
        write(
            "tools/floor/mutations/table.json",
            json.dumps([{
                "label": "unused Go local",
                "file": "guard/guard.go",
                "find": "_ = value",
                "replace": "// removed",
                "runner": "go",
                "specs": ["guard/guard_test.go"],
                "expect_fail": ["example.com/compilefixture/guard.TestGuard"],
            }]),
        )
        git("add", ".")
        git("commit", "-qm", "head")

        go_cache = root / "go-build"
        go_tmp = root / "go-tmp"
        go_cache.mkdir()
        go_tmp.mkdir()
        env = dict(os.environ, GOCACHE=str(go_cache), GOTMPDIR=str(go_tmp))
        result = subprocess.run(
            [sys.executable, "-I", str(ENGINE), base, str(repo), str(workdir), "unused-jest", "0", "go"],
            capture_output=True,
            text=True,
            env=env,
            timeout=600,
        )

        self.assertEqual(result.returncode, 1, result.stderr + result.stdout)
        mutation = json.loads(result.stdout)["mutations"][0]
        self.assertTrue(mutation["build_failed"])
        self.assertFalse(mutation["killed"])
        self.assertEqual(
            mutation["error"],
            "mutant does not compile; the entry proves nothing (fix find/replace so the mutant builds)",
        )
        self.assertRegex(mutation["detail"], r"declared and not used")


if __name__ == "__main__":
    unittest.main()
