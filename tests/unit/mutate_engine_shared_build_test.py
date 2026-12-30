"""The shared mutation build must reach the verdicts a rebuild reaches.

The fixture holds one mutant for every verdict the engine can give. Each test
runs the real engine on it, with real Go, with and without the shared build.
"""
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import types
import unittest


ROOT = Path(__file__).resolve().parents[2]
FLOOR = ROOT / "tools" / "floor"
ENGINE = FLOOR / "mutate_engine.py"
MODULE = "example.com/fixture"
KERNEL_TIMESTAMP_TICK = 0.05

LIB = """package lib

import (
	_ "embed"
	"strings"
)

//go:embed note.txt
var Note string

func Add(a, b int) int { return a + b }

func Upper(s string) string { return strings.ToUpper(s) }

var Names = map[string]string{"a": "alpha"}

const Limit = 3

func Touch() string { return "clean" }

func Unguarded() int { return 1 }

func Documented() string { return "documented" }

func Tracked() string { return "tracked" }
"""

LIB_TEST = r"""package lib

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAdd(t *testing.T) {
	if Add(2, 3) != 5 {
		t.Fatal("sum")
	}
}

func TestUpper(t *testing.T) {
	if Upper("a") != "A" {
		t.Fatal("case")
	}
}

func TestNames(t *testing.T) {
	t.Run("a", func(t *testing.T) {
		if Names["a"] != "alpha" {
			t.Fatal("name")
		}
	})
}

func TestLimit(t *testing.T) {
	if Limit != 3 {
		t.Fatal("limit")
	}
}

func TestTouch(t *testing.T) {
	if err := os.WriteFile("left-behind", []byte(Touch()), 0o644); err != nil {
		t.Fatal(err)
	}
	if Touch() != "clean" {
		t.Fatal("touch")
	}
}

func TestReadsItsOwnSource(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("lib.go"))
	if err != nil || len(data) != SOURCESIZE {
		t.Fatal("source changed")
	}
}

func TestReadsADocument(t *testing.T) {
	data, err := os.ReadFile("guide.md")
	if err != nil || string(data) != "guide\n" {
		t.Fatal("document changed")
	}
}

func TestEmbedded(t *testing.T) {
	if Note != "note\n" {
		t.Fatal("note")
	}
}

func TestEmbeddedMatchesDisk(t *testing.T) {
	data, err := os.ReadFile("note.txt")
	if err != nil || string(data) != Note {
		t.Fatal("the binary and the tree disagree")
	}
}

func TestCodeMatchesSource(t *testing.T) {
	data, err := os.ReadFile("lib.go")
	if err != nil || !strings.Contains(string(data), "return \""+Documented()+"\"") {
		t.Fatal("the code and its source disagree")
	}
}

func TestAsksGitAboutItsSource(t *testing.T) {
	_, self, _, _ := runtime.Caller(0)
	if out, err := exec.Command("git", "-C", filepath.Dir(self), "status").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if Tracked() != "tracked" {
		t.Fatal("tracked")
	}
}

func TestUnguarded(t *testing.T) { Unguarded() }

func TestAlwaysRed(t *testing.T) { t.Fatal("red") }
"""


def mutant(label, find, replace, *tests, file="lib/lib.go"):
    return {"label": label, "file": file, "find": find, "replace": replace, "runner": "go",
            "specs": ["lib/lib_test.go"], "expect_fail": [f"{MODULE}/lib.{t}" for t in tests]}


MUTANTS = [
    mutant("killed in a body", "return a + b", "return a - b", "TestAdd"),
    mutant("killed in a variable", '"alpha"', '"beta"', "TestNames/a"),
    mutant("killed in a constant", "const Limit = 3", "const Limit = 4", "TestLimit"),
    mutant("killed by a test that reads the source", "return a + b", "return b + a + 0", "TestReadsItsOwnSource"),
    mutant("killed while writing to the checkout", 'return "clean"', 'return "dirty"', "TestTouch"),
    mutant("killed in a document", "guide", "other", "TestReadsADocument", file="lib/guide.md"),
    mutant("killed in an embedded file", "note", "other", "TestEmbedded", file="lib/note.txt"),
    mutant("survives where the binary and the tree agree", "note", "other", "TestEmbeddedMatchesDisk", file="lib/note.txt"),
    mutant("survives where the code and its source agree", '"documented"', '"changed"', "TestCodeMatchesSource"),
    mutant("killed while git looks at the build tree", '"tracked"', '"other"', "TestAsksGitAboutItsSource"),
    mutant("survives", "return 1", "return 2", "TestUnguarded"),
    mutant("another test than registered would fail", "return a + b", "return a - b", "TestAdd", "TestUpper"),
    mutant("does not compile", "strings.ToUpper(s)", "s", "TestUpper"),
    mutant("baseline is red", "return 1", "return 3", "TestAlwaysRed"),
]


def load_shared_build():
    spec = importlib.util.spec_from_file_location("shared_build", FLOOR / "shared_build.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def git(repo, *args):
    subprocess.run(["git", "-C", str(repo), "-c", "user.email=floor@example.invalid", "-c", "user.name=floor", *args],
                   check=True, capture_output=True, text=True)


class SharedBuildTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory(prefix="shared-build-", ignore_cleanup_errors=True)
        cls.root = Path(cls.tmp.name).resolve()
        cls.addClassCleanup(cls.tmp.cleanup)
        repo = cls.repo = cls.root / "repo"
        (repo / "lib").mkdir(parents=True)
        (repo / "go.mod").write_text(f"module {MODULE}\n\ngo 1.24\n")
        (repo / "lib" / "lib.go").write_text(LIB)
        (repo / "lib" / "note.txt").write_text("note\n")
        (repo / "lib" / "guide.md").write_text("guide\n")
        git(cls.root, "init", "-q", str(repo))
        git(repo, "add", ".")
        git(repo, "commit", "-qm", "base")
        cls.base = subprocess.check_output(["git", "-C", str(repo), "rev-parse", "HEAD"], text=True).strip()
        (repo / "lib" / "lib_test.go").write_text(LIB_TEST.replace("SOURCESIZE", str(len(LIB))))
        table = repo / "tools" / "floor" / "mutations" / "table.json"
        table.parent.mkdir(parents=True)
        table.write_text(json.dumps(MUTANTS))
        git(repo, "add", ".")
        git(repo, "commit", "-qm", "head")

    def prove(self, name, **env):
        workdir = self.root / name
        workdir.mkdir()
        r = subprocess.run(
            [sys.executable, "-I", str(ENGINE), self.base, str(self.repo), str(workdir), "false", "0", "go"],
            capture_output=True, text=True, env={**os.environ, "FLOOR_MUTATION_WORKERS": "2", **env})
        self.assertEqual(r.returncode, 1, r.stderr)
        self.assertFalse((workdir / "shared-build").exists(), "the shared build must clean up")
        return json.loads(r.stdout)

    def test_every_verdict_matches_a_rebuild(self):
        shared = self.prove("shared")
        rebuilt = self.prove("rebuilt", FLOOR_MUTATION_REBUILD="1")
        self.assertNotIn("shared_build", rebuilt)

        def verdicts(result):
            return {m["label"]: {k: m.get(k) for k in ("ok", "killed", "error", "observed_failing", "build_failed")}
                    for m in result["mutations"]}

        self.assertEqual(verdicts(shared), verdicts(rebuilt))
        killed = {label for label, v in verdicts(shared).items() if v["killed"]}
        self.assertEqual(killed, {m["label"] for m in MUTANTS if m["label"].startswith("killed")})
        by_label = {m["label"]: m for m in shared["mutations"]}
        credited = {label for label, m in by_label.items() if m.get("proof") == "shared-build"}
        self.assertEqual(credited, killed, shared["shared_build"])
        self.assertIn("survived", by_label["survives"]["rebuilt_because"])

    def test_only_a_clean_kill_is_credited(self):
        unproven = load_shared_build().SharedBuild._unproven
        key = (("lib",), ("lib.TestA", "lib.TestB"))
        clean = {"rc": 1, "failing": ["lib.TestA", "lib.TestB", "lib.TestC"], "build_failed": False}
        self.assertIsNone(unproven(clean, key))
        for name, run in {
            "timed out": None,
            "stayed green": {**clean, "rc": 0},
            "one registered test passed": {**clean, "failing": ["lib.TestA", "lib.TestC"]},
            "did not build": {**clean, "build_failed": True},
        }.items():
            with self.subTest(name):
                self.assertIsNotNone(unproven(run, key))

    def test_the_build_tree_may_only_be_locked(self):
        module = load_shared_build()
        engine = types.SimpleNamespace(workdir=str(self.root / "unused"), go="go", go_test_env=dict)

        def lock(tree):
            (tree / ".git" / "index.lock").write_text("")
            (tree / ".git" / "index.lock").unlink()

        def lock_and(change):
            return lambda tree: (lock(tree), change(tree))

        for name, change, harmless in (
            ("lock", lock, True),
            ("source", lock_and(lambda tree: (tree / "file").write_text("two")), False),
            ("source-folder", lock_and(lambda tree: ((tree / "x").write_text(""), (tree / "x").unlink())), False),
            ("ref", lock_and(lambda tree: (tree / ".git" / "HEAD").write_text("other")), False),
            ("hook", lock_and(lambda tree: (tree / ".git" / "hook").write_text("evil")), False),
            ("gone", lock_and(lambda tree: (tree / ".git" / "HEAD").unlink()), False),
        ):
            with self.subTest(name):
                build = module.SharedBuild(engine, str(ROOT))
                build.tree_holder = str(self.root / f"tree-{name}")
                tree = Path(build.tree_holder) / "repo"
                (tree / ".git").mkdir(parents=True)
                (tree / ".git" / "HEAD").write_text("one")
                (tree / "file").write_text("one")
                build.tree = str(tree)
                build.tree_listing = build._listing(build.tree)
                build._mark(build.tree_holder)
                time.sleep(KERNEL_TIMESTAMP_TICK)
                change(tree)
                self.assertEqual(build._only_locked(build._changes(build.tree_holder, build.tree)), harmless)

    def test_a_checkout_is_repaired_only_when_a_test_just_added_to_it(self):
        module = load_shared_build()
        engine = types.SimpleNamespace(workdir=str(self.root / "unused"), go="go", go_test_env=dict)
        build = module.SharedBuild(engine, str(ROOT))

        def checkout(name):
            holder = self.root / f"slot-{name}"
            tree = holder / "repo"
            (tree / ".git").mkdir(parents=True)
            (tree / "pkg").mkdir()
            (tree / "pkg" / "file").write_text("one")
            (tree / ".git" / "config").write_text("clean")
            build.listings[str(holder)] = build._listing(str(tree))
            build._mark(str(holder))
            time.sleep(KERNEL_TIMESTAMP_TICK)
            return holder, tree

        def add(tree):
            (tree / "pkg" / "new" / "deep").mkdir(parents=True)
            (tree / "pkg" / "new" / "deep" / "f").write_text("x")

        def sneaky(tree):
            stat = os.stat(tree / "pkg" / "file")
            (tree / "pkg" / "file").write_text("two")
            os.utime(tree / "pkg" / "file", ns=(stat.st_atime_ns, stat.st_mtime_ns))

        for name, change, repaired in (
            ("nothing", lambda tree: None, None),
            ("added", add, True),
            ("edited-with-its-old-time", sneaky, False),
            ("deleted", lambda tree: (tree / "pkg" / "file").unlink(), False),
            ("mode", lambda tree: os.chmod(tree / "pkg", 0o700), False),
            ("git", lambda tree: (tree / ".git" / "hook").write_text("evil"), False),
        ):
            with self.subTest(name):
                holder, tree = checkout(name)
                change(tree)
                changed = build._changes(str(holder), str(tree))
                self.assertEqual(changed == [], repaired is None)
                if repaired is not None:
                    self.assertEqual(build._repair(str(holder), str(tree), changed), repaired)
                if repaired:
                    self.assertFalse((tree / "pkg" / "new").exists())


if __name__ == "__main__":
    unittest.main()
