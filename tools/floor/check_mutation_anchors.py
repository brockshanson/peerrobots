#!/usr/bin/env python3
"""Fail when a mutation entry loses its source anchor or names an absent test.

This is deliberately separate from mutate_engine.py. The engine validates an
anchor only for entries selected by a changed test file; this checker scans the
whole table on every floor run, so a dormant entry cannot rot invisibly.
"""
import argparse
import concurrent.futures
import json
import os
import re
import subprocess
import sys
import tempfile

# See mutate_engine.py: isolated Python intentionally has no ambient module
# path, so the sibling module is named explicitly rather than relying on cwd.
script_dir = os.path.dirname(os.path.abspath(__file__))
if script_dir not in sys.path:
    sys.path.insert(0, script_dir)
from mutation_anchors import check_anchor, go_import_paths


def package_dir(relpath):
    directory = os.path.dirname(relpath) or "."
    normalized = os.path.normpath(directory).replace(os.sep, "/")
    return "." if normalized == "." else "./" + normalized


def is_go_source(entry):
    return isinstance(entry.get("file"), str) and entry["file"].endswith(".go")


def configured_go_bin():
    """Match floor's mutation runner precedence when invoked directly too."""
    return os.environ.get("FLOOR_MUTATE_GO_CMD") or os.environ.get("GO_BIN") or "go"


def resolve_entry_cwd(repo_root, entry):
    """Resolve the engine's optional, repo-confined working directory."""
    root = os.path.realpath(repo_root)
    rel = entry.get("cwd")
    if rel in (None, "", "."):
        return root
    if not isinstance(rel, str) or os.path.isabs(rel):
        raise ValueError("entry cwd must be a repo-relative path")
    resolved = os.path.realpath(os.path.join(root, rel))
    if resolved != root and not resolved.startswith(root + os.sep):
        raise ValueError(f"entry cwd {rel!r} escapes the repo root")
    if not os.path.isdir(resolved):
        raise ValueError(f"entry cwd {rel!r} is not a directory under the repo root")
    return resolved


def go_targets(repo_root, entry, entry_cwd=None):
    file_path = entry["file"]
    if not isinstance(file_path, str):
        raise ValueError("Go entry file must be a path string")
    root = os.path.realpath(repo_root)
    entry_cwd = entry_cwd or resolve_entry_cwd(root, entry)
    paths = [file_path] if is_go_source(entry) else []
    specs = entry.get("specs", [])
    if not isinstance(specs, list) or not all(isinstance(spec, str) for spec in specs):
        raise ValueError("Go entry specs must be an array of paths")
    paths.extend(specs)
    targets = []
    for relpath in paths:
        directory = os.path.realpath(os.path.join(root, os.path.dirname(relpath) or "."))
        target = os.path.relpath(directory, entry_cwd).replace(os.sep, "/")
        if target == ".":
            target = "."
        elif not target.startswith("."):
            target = "./" + target
        if target not in targets:
            targets.append(target)
    if not targets:
        raise ValueError("Go entry needs a Go source file or at least one spec")
    return tuple(sorted(targets))


class ToolchainFailure(Exception):
    """A compiler could not run, so no individual mutant is to blame."""

    def __init__(self, tool, error):
        super().__init__(error)
        self.tool = tool
        self.error = error


def first_line(result, tool):
    lines = (result.stderr or "").splitlines() + (result.stdout or "").splitlines()
    if tool == "node":
        for line in lines:
            stripped = line.strip()
            if re.match(r"^\w*Error: ", stripped):
                return stripped
    elif tool == "go":
        for line in lines:
            stripped = line.strip()
            if re.match(r"^\S+\.go:\d+:\d+: ", stripped):
                return stripped
    diagnostics = [
        line.strip()
        for line in lines
        if line.strip() and ": " in line and not line.startswith(("go:", "FAIL "))
    ]
    return diagnostics[0] if diagnostics else next(
        (line.strip() for line in lines if line.strip()),
        "compiler exited without diagnostic output",
    )


def compile_go(repo_root, entry, mutated=None, goos=None):
    try:
        root = os.path.realpath(repo_root)
        entry_cwd = resolve_entry_cwd(root, entry)
        compile_cwd = os.path.realpath(entry_cwd)
        targets = go_targets(root, entry, compile_cwd)
        go_bin = configured_go_bin()
        env = dict(os.environ)
        env["PWD"] = compile_cwd
        if goos:
            env["GOOS"] = goos
        with tempfile.TemporaryDirectory(prefix="mutation-anchor-compile-") as temp_dir:
            overlay_path = None
            if mutated is not None:
                source_path = os.path.realpath(os.path.join(root, entry["file"]))
                mutated_path = os.path.realpath(os.path.join(temp_dir, os.path.basename(entry["file"])))
                with open(mutated_path, "w", encoding="utf-8") as mutated_file:
                    mutated_file.write(mutated)
                overlay_path = os.path.join(temp_dir, "overlay.json")
                with open(overlay_path, "w", encoding="utf-8") as overlay_file:
                    json.dump({"Replace": {source_path: mutated_path}}, overlay_file)
            for index, target in enumerate(targets):
                output_dir = os.path.join(temp_dir, f"package-{index}")
                os.mkdir(output_dir)
                command = [go_bin, "test", "-c", "-o", output_dir + os.sep, "-vet=off"]
                if entry.get("tags"):
                    command.extend(["-tags", ",".join(entry["tags"])])
                if overlay_path is not None:
                    command.extend(["-overlay", overlay_path])
                command.append(target)
                result = subprocess.run(
                    command,
                    cwd=compile_cwd,
                    capture_output=True,
                    text=True,
                    timeout=600,
                    env=env,
                )
                if result.returncode != 0:
                    return first_line(result, "go")
    except FileNotFoundError as exc:
        raise ToolchainFailure("go", f"go toolchain is unavailable: {exc}") from exc
    except subprocess.TimeoutExpired as exc:
        raise ToolchainFailure("go", f"go toolchain timed out: {exc}") from exc
    except (KeyError, OSError, TypeError, UnicodeError, ValueError, subprocess.SubprocessError) as exc:
        return str(exc)
    return None


MIN_TYPE_CHECKED = 8


def type_checked(repo_root, entries, goos):
    """Indexes of the entries whose mutant the Go type checker accepts.

    Linking a test binary for every entry took most of an hour on a release's
    table. tools/floor/schemata type-checks a mutant in milliseconds, with the
    package, export data and rules the compiler uses, and refuses to answer
    unless it first rejects a deliberately broken file. Only an acceptance is
    used: an entry it rejects, or cannot judge, is compiled as before, which
    also supplies the diagnostic. A mutant this host runs is compiled again by
    the mutation proof itself.
    """
    if len(entries) < MIN_TYPE_CHECKED or os.environ.get("FLOOR_MUTATION_REBUILD") == "1":
        return set()
    root = os.path.realpath(repo_root)
    tool_root = os.path.dirname(os.path.dirname(script_dir))
    go_bin = configured_go_bin()
    with tempfile.TemporaryDirectory(prefix="floor-type-check-") as temp_dir:
        tool = os.path.join(temp_dir, "schemata")
        env = dict(os.environ)
        if goos:
            env["GOOS"] = goos
        try:
            built = subprocess.run([go_bin, "build", "-o", tool, "./tools/floor/schemata"],
                                   cwd=tool_root, capture_output=True, timeout=600)
            if built.returncode != 0:
                return set()
            request = {
                "root": root, "build_root": root, "out": temp_dir, "go": go_bin,
                "entries": [{"id": i, "file": e["file"], "find": e["find"], "replace": e["replace"]}
                            for i, e in enumerate(entries)],
            }
            checked = subprocess.run([tool], input=json.dumps(request), cwd=root, env=env,
                                     capture_output=True, text=True, timeout=1200)
            if checked.returncode != 0:
                return set()
            verdicts = json.loads(checked.stdout)["entries"]
        except (OSError, ValueError, KeyError, subprocess.SubprocessError):
            return set()
    return {v["id"] for v in verdicts if not v.get("reason")}


def compile_javascript(repo_root, entry, mutated):
    suffix = os.path.splitext(entry.get("file", ""))[1].lower()
    if entry.get("runner", "jest") != "jest" or suffix not in (".js", ".mjs", ".cjs"):
        return None
    try:
        with tempfile.TemporaryDirectory(prefix="mutation-anchor-check-") as temp_dir:
            source_path = os.path.join(temp_dir, "mutated" + suffix)
            is_module = suffix == ".js" and javascript_module(repo_root, entry["file"])
            if is_module:
                with open(os.path.join(temp_dir, "package.json"), "w", encoding="utf-8") as package_file:
                    json.dump({"type": "module"}, package_file)
            with open(source_path, "w", encoding="utf-8") as source_file:
                source_file.write(mutated)
            result = subprocess.run(
                ["node", "--check", source_path],
                capture_output=True,
                text=True,
                timeout=30,
            )
    except FileNotFoundError as exc:
        raise ToolchainFailure("node", f"node toolchain is unavailable: {exc}") from exc
    except subprocess.TimeoutExpired as exc:
        raise ToolchainFailure("node", f"node toolchain timed out: {exc}") from exc
    except (KeyError, OSError, TypeError, UnicodeError, ValueError, json.JSONDecodeError, subprocess.SubprocessError) as exc:
        return str(exc)
    return None if result.returncode == 0 else first_line(result, "node")


def compile_python(mutated):
    """Syntax-check a Python mutant in scratch space, never in the source tree."""
    try:
        with tempfile.TemporaryDirectory(prefix="mutation-anchor-py-check-") as temp_dir:
            source_path = os.path.join(temp_dir, "mutated.py")
            with open(source_path, "w", encoding="utf-8") as source_file:
                source_file.write(mutated)
            result = subprocess.run(
                [sys.executable, "-m", "py_compile", source_path],
                capture_output=True,
                text=True,
                timeout=30,
            )
    except FileNotFoundError as exc:
        raise ToolchainFailure("python", f"python toolchain is unavailable: {exc}") from exc
    except subprocess.TimeoutExpired as exc:
        raise ToolchainFailure("python", f"python toolchain timed out: {exc}") from exc
    except (OSError, TypeError, UnicodeError, ValueError, subprocess.SubprocessError) as exc:
        return str(exc)
    return None if result.returncode == 0 else first_line(result, "python")


def host_goos(entry_cwd):
    """Ask the same selected Go binary that will compile the mutant."""
    try:
        result = subprocess.run(
            [configured_go_bin(), "env", "GOOS"],
            cwd=entry_cwd,
            capture_output=True,
            text=True,
            timeout=30,
            env={**os.environ, "PWD": entry_cwd},
        )
    except FileNotFoundError as exc:
        raise ToolchainFailure("go", f"go toolchain is unavailable: {exc}") from exc
    except subprocess.TimeoutExpired as exc:
        raise ToolchainFailure("go", f"go toolchain timed out: {exc}") from exc
    if result.returncode != 0:
        raise ToolchainFailure("go", f"go toolchain could not report GOOS: {first_line(result, 'go')}")
    return result.stdout.strip()


def javascript_module(repo_root, relpath):
    root = os.path.realpath(repo_root)
    directory = os.path.realpath(os.path.join(root, os.path.dirname(relpath)))
    while os.path.commonpath((root, directory)) == root:
        package_path = os.path.join(directory, "package.json")
        try:
            with open(package_path, encoding="utf-8") as package_file:
                return json.load(package_file).get("type") == "module"
        except FileNotFoundError:
            pass
        except (OSError, UnicodeError, json.JSONDecodeError) as exc:
            raise ValueError(f"cannot read {package_path}: {exc}") from exc
        parent = os.path.dirname(directory)
        if parent == directory or os.path.commonpath((root, parent)) != root:
            break
        directory = parent
    return False


def changed_paths(repo_root, base_ref):
    """Return the candidate paths since base_ref, or raise a named failure.

    Compile-checking every registered mutant is useful at release time, but it
    is needlessly expensive for a lane.  The lane claim concerns the code and
    tests it changed, so select an entry when either its guarded source file
    or one of the specs it relies on changed in the candidate range.
    """
    result = subprocess.run(
        ["git", "-C", repo_root, "diff", "--name-only", f"{base_ref}...HEAD"],
        capture_output=True,
        text=True,
    )
    if result.returncode != 0:
        detail = first_line(result, "git")
        raise ValueError(f"cannot determine paths changed since {base_ref}: {detail}")
    return {path for path in result.stdout.splitlines() if path}


BREAK_SYSTEMS = ("darwin", "linux")
KNOWN_SYSTEMS = "darwin|linux|windows"


def builds_on(relpath, text, system, tags):
    """Whether Go builds this file on system, on any processor."""
    suffix = re.search(rf"_({KNOWN_SYSTEMS})(_(amd64|arm64))?(_test)?\.go$", relpath)
    if suffix and suffix[1] != system:
        return False
    rule = re.search(r"^//go:build (.+)$", text.partition("\npackage ")[0], re.M)
    if not rule:
        return True
    holds = {system, "amd64", "arm64", "cgo", *tags}
    if system != "windows":
        holds.add("unix")
    words = {"&&": " and ", "||": " or ", "!": " not ", "(": "(", ")": ")"}
    tokens = re.findall(r"&&|\|\||[!()]|[\w.]+", rule[1])
    expression = "".join(words.get(token, str(token in holds)) for token in tokens)
    return bool(eval(expression, {"__builtins__": {}}))


def unprovable_systems(repo_root, entry):
    """Systems where the entry runs but an expected Go test isn't built."""
    if entry.get("runner") != "go":
        return []
    systems = entry.get("goos") or BREAK_SYSTEMS
    if isinstance(systems, str):
        systems = [systems]
    sources = {}
    for spec in entry.get("specs") or []:
        try:
            with open(os.path.join(repo_root, spec), encoding="utf-8") as spec_file:
                sources[spec] = spec_file.read()
        except (OSError, TypeError, UnicodeError):
            continue
    unbuilt = set()
    for expected in entry.get("expect_fail") or []:
        name = re.search(r"\.(Test\w+)", expected)
        homes = {spec: text for spec, text in sources.items() if name and f"func {name[1]}(" in text}
        for system in systems if homes else []:
            if not any(builds_on(spec, text, system, entry.get("tags") or ()) for spec, text in homes.items()):
                unbuilt.add(system)
    return sorted(unbuilt)


def entry_changed(entry, paths):
    """Whether an entry's guarded file or any declared spec changed."""
    return entry.get("file") in paths or bool(set(entry.get("specs", [])) & paths)


def test_index(command, paths):
    try:
        result = subprocess.run(
            command, input=json.dumps(sorted(paths)), text=True,
            capture_output=True, timeout=120, env={**os.environ, "GOTOOLCHAIN": "local"},
        )
        if result.returncode:
            raise ValueError(result.stderr.strip()[:1024] or "no parser output")
        index = json.loads(result.stdout)
        if not isinstance(index, dict) or set(index) != set(paths):
            raise ValueError("incomplete test index")
        return index
    except (OSError, subprocess.TimeoutExpired, ValueError) as exc:
        raise ToolchainFailure(command[0], f"cannot index test declarations: {exc}") from exc


def go_test_exists(name, package, names):
    if not name.startswith(package + "."):
        return False
    test = name[len(package) + 1:]
    if test in names:
        return True
    while "/" in test:
        test = test.rsplit("/", 1)[0]
        if names.get(test):
            return None
    return False


def missing_tests(root, entries, failures, record_toolchain_failure):
    root = os.path.realpath(root)
    checks = {"go": [], "jest": []}
    for source, entry in entries:
        runner = entry.get("runner", "jest")
        names, specs = entry["expect_fail"], entry.get("specs")
        if not all(isinstance(values, list) and values and all(isinstance(v, str) and v.strip() for v in values)
                   for values in (specs, names)):
            failures.append({**source, "error": "specs and expect_fail must be non-empty lists of strings"})
            continue
        if not isinstance(runner, str) or runner not in checks:
            failures.append({**source, "error": f"unknown test runner {runner!r}"})
            continue
        paths = []
        for spec in specs:
            path = os.path.realpath(os.path.join(root, spec))
            suffix = "_test.go" if runner == "go" else ".test.js"
            if (os.path.isabs(spec) or os.path.commonpath([root, path]) != root
                    or not path.endswith(suffix) or not os.path.isfile(path)):
                failures.append({**source, "error": f"missing or invalid {runner} spec {spec!r}"})
                break
            paths.append(os.path.dirname(path) if runner == "go" else path)
        else:
            checks[runner].append((source, names, paths))

    for runner, jobs in checks.items():
        if not jobs:
            continue
        paths = sorted({p for _, _, group in jobs for p in group})
        try:
            if runner == "go":
                packages = {path: (go_import_paths([path]) or [None])[0] for path in paths}
                module = (go_import_paths([root]) or [""])[0]
                index = test_index([configured_go_bin(), "run", "-p", "2", os.path.join(script_dir, "testnames", "main.go"), root, module], paths)
            else:
                index = test_index(["node", os.path.join(script_dir, "jest_names.cjs"), root], paths)
        except ToolchainFailure as exc:
            record_toolchain_failure(exc)
            continue
        for source, names, group in jobs:
            for name in names:
                if runner == "go":
                    if any(not packages[p] for p in group):
                        failures.append({**source, "error": f"no Go module for expect_fail test {name!r}"})
                        continue
                    matches = {go_test_exists(name, packages[p], index[p]) for p in group}
                else:
                    matches = {None if ".*" in pattern else True
                               for p in group for pattern in index[p] if re.fullmatch(pattern, name)}
                if True in matches:
                    continue
                if None in matches:
                    error = f"cannot resolve generated test {name!r} in the selected {runner} specs"
                else:
                    error = f"expect_fail test {name!r} does not exist in the selected {runner} specs"
                failures.append({**source, "error": error})


def check(repo_root, compile_mutants=False, changed_since=None):
    """Return a stable result for every invalid, non-unique, or duplicate table entry."""
    mutation_dir = os.path.join(repo_root, "tools", "floor", "mutations")
    failures = []
    checked = 0
    go_groups = {}
    failed_toolchains = set()
    declarations = {}
    test_entries = []
    changed = None
    compile_checked = 0

    if changed_since is not None:
        try:
            changed = changed_paths(repo_root, changed_since)
        except ValueError as exc:
            return {
                "ok": False,
                "checked": checked,
                "compile": bool(compile_mutants),
                "compile_scope": "changed",
                "compile_checked": compile_checked,
                "rotted": [{"table": "<git>", "label": "changed-entry selection", "error": str(exc)}],
            }

    def record_toolchain_failure(failure):
        if failure.tool in failed_toolchains:
            return
        failed_toolchains.add(failure.tool)
        failures.append({
            "table": "<toolchain>",
            "label": failure.tool,
            "error": failure.error,
        })

    if not os.path.isdir(mutation_dir):
        return {
            "ok": True,
            "checked": checked,
            "rotted": failures,
            "compile": bool(compile_mutants),
            "compile_scope": "changed" if changed is not None else ("all" if compile_mutants else "none"),
            "compile_checked": compile_checked,
        }

    for filename in sorted(os.listdir(mutation_dir)):
        if not filename.endswith(".json"):
            continue
        table_path = os.path.join(mutation_dir, filename)
        try:
            with open(table_path, encoding="utf-8") as table_file:
                entries = json.load(table_file)
        except (OSError, json.JSONDecodeError) as exc:
            failures.append(
                {
                    "table": filename,
                    "label": "<table>",
                    "error": f"cannot load mutation table: {exc}",
                }
            )
            continue

        if not isinstance(entries, list):
            failures.append(
                {
                    "table": filename,
                    "label": "<table>",
                    "error": "mutation table must contain an array of entries",
                }
            )
            continue

        for index, entry in enumerate(entries):
            checked += 1
            label = entry.get("label", "<unlabeled>") if isinstance(entry, dict) else "<invalid entry>"
            if not isinstance(entry, dict):
                failures.append(
                    {
                        "table": filename,
                        "label": label,
                        "error": f"entry {index} is not an object",
                    }
                )
                continue

            signature = json.dumps(entry, sort_keys=True, separators=(",", ":"))
            first = declarations.get(signature)
            if first is not None:
                failures.append({
                    "table": filename,
                    "label": label,
                    "error": f"duplicate mutation already declared in {first[0]} entry {first[1]}",
                })
                continue
            declarations[signature] = (filename, index + 1)

            anchor = check_anchor(repo_root, entry)
            if anchor["error"]:
                failure = {
                    "table": filename,
                    "label": label,
                    "error": anchor["error"],
                }
                if anchor.get("file") is not None:
                    failure["file"] = anchor["file"]
                if "matches" in anchor:
                    failure["matches"] = anchor["matches"]
                failures.append(failure)
                continue

            unbuilt = unprovable_systems(repo_root, entry)
            if unbuilt:
                failures.append({
                    "table": filename,
                    "label": label,
                    "error": "its test is not built on " + " or ".join(unbuilt) + "; name the systems that build it in goos",
                })
                continue

            if "expect_fail" in entry:
                test_entries.append(({"table": filename, "label": label, "file": entry["file"]}, entry))

            should_compile_entry = compile_mutants and (changed is None or entry_changed(entry, changed))
            if not should_compile_entry:
                continue
            compile_checked += 1
            replace = entry.get("replace")
            if not isinstance(replace, str):
                failures.append({
                    "table": filename,
                    "label": label,
                    "error": "mutant does not compile",
                    "detail": "entry needs a string replace field",
                })
                continue
            runner = entry.get("runner", "jest")
            if runner == "go":
                try:
                    entry_cwd = resolve_entry_cwd(repo_root, entry)
                    go_targets(repo_root, entry, entry_cwd)
                except (KeyError, ValueError) as exc:
                    failures.append({
                        "table": filename,
                        "label": label,
                        "error": "mutant does not compile",
                        "detail": str(exc),
                    })
                    continue
                goos = entry.get("goos")
                system = re.search(r"_(windows|linux|darwin)\.go$", entry["file"])
                compile_goos = system[1] if system else None
                if goos:
                    try:
                        compile_goos = host_goos(entry_cwd)
                    except ToolchainFailure as exc:
                        record_toolchain_failure(exc)
                        continue
                    if compile_goos not in goos:
                        continue
                source_package = (
                    ("source", os.path.realpath(os.path.join(repo_root, os.path.dirname(entry["file"]) or ".")))
                    if is_go_source(entry)
                    else ("specs", go_targets(repo_root, entry, entry_cwd))
                )
                go_groups.setdefault((entry_cwd, compile_goos, source_package, tuple(entry.get("tags") or ())), []).append((filename, label, entry, anchor["original"]))
            else:
                suffix = os.path.splitext(entry.get("file", ""))[1].lower()
                if suffix == ".py":
                    if "python" in failed_toolchains:
                        continue
                    try:
                        baseline = compile_python(anchor["original"])
                    except ToolchainFailure as exc:
                        record_toolchain_failure(exc)
                        continue
                    if baseline:
                        continue
                    try:
                        detail = compile_python(anchor["original"].replace(entry["find"], replace))
                    except ToolchainFailure as exc:
                        record_toolchain_failure(exc)
                        continue
                elif "node" in failed_toolchains:
                    continue
                else:
                    try:
                        baseline = compile_javascript(repo_root, entry, anchor["original"])
                    except ToolchainFailure as exc:
                        record_toolchain_failure(exc)
                        continue
                    if baseline:
                        continue
                    mutated = anchor["original"].replace(entry["find"], replace)
                    try:
                        detail = compile_javascript(repo_root, entry, mutated)
                    except ToolchainFailure as exc:
                        record_toolchain_failure(exc)
                        continue
                if detail:
                    failures.append({
                        "table": filename,
                        "label": label,
                        "error": "mutant does not compile",
                        "detail": detail,
                    })

    missing_tests(repo_root, test_entries, failures, record_toolchain_failure)
    accepted = set()
    by_goos = {}
    for (entry_cwd, compile_goos, _, tags), entries in go_groups.items():
        if entry_cwd == os.path.realpath(repo_root) and not tags:
            by_goos.setdefault(compile_goos, []).extend(e for _, _, e, _ in entries if is_go_source(e))
    for compile_goos, entries in by_goos.items():
        accepted.update(id(entries[i]) for i in type_checked(repo_root, entries, compile_goos))

    def check_group(item):
        (entry_cwd, compile_goos, _, _), entries = item
        found, broken = [], []
        entries = [e for e in entries if id(e[2]) not in accepted]
        if not entries:
            return found, broken
        baseline_entry = dict(entries[0][2])
        baseline_entry["specs"] = list(dict.fromkeys(
            spec for _, _, entry, _ in entries for spec in entry.get("specs", [])
        ))
        try:
            baseline = compile_go(repo_root, baseline_entry, goos=compile_goos)
        except ToolchainFailure as exc:
            broken.append(exc)
            return found, broken
        if baseline:
            for filename, label, _, _ in entries:
                found.append({
                    "table": filename,
                    "label": label,
                    "error": "baseline does not compile",
                    "detail": baseline,
                })
            return found, broken
        source_entry = next(((entry, original) for _, _, entry, original in entries if is_go_source(entry)), None)
        if source_entry:
            entry, original = source_entry
            try:
                control = compile_go(repo_root, entry, original + "\nconst mutationOverlayPositiveControl =\n", goos=compile_goos)
            except ToolchainFailure as exc:
                broken.append(exc)
                return found, broken
            if control is None:
                for filename, label, candidate, _ in entries:
                    if is_go_source(candidate):
                        found.append({
                            "table": filename,
                            "label": label,
                            "error": "overlay positive control did not fail",
                            "detail": "Go did not reject a deliberately invalid overlay; mutation compilation is untrustworthy",
                        })
                return found, broken
        for filename, label, entry, original in entries:
            if not is_go_source(entry):
                continue
            mutated = original.replace(entry["find"], entry["replace"])
            try:
                detail = compile_go(repo_root, entry, mutated, goos=compile_goos)
            except ToolchainFailure as exc:
                broken.append(exc)
                break
            if detail:
                found.append({
                    "table": filename,
                    "label": label,
                    "error": "mutant does not compile",
                    "detail": detail,
                })
        return found, broken

    if "go" not in failed_toolchains and go_groups:
        with concurrent.futures.ThreadPoolExecutor(max_workers=max(1, (os.cpu_count() or 2) // 2)) as pool:
            for found, broken in pool.map(check_group, go_groups.items()):
                failures.extend(found)
                for failure in broken:
                    record_toolchain_failure(failure)

    result = {
        "ok": not failures,
        "checked": checked,
        "rotted": failures,
        "compile": bool(compile_mutants),
        "compile_scope": "changed" if changed is not None else ("all" if compile_mutants else "none"),
        "compile_checked": compile_checked,
    }
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true", help="emit the result object as JSON")
    parser.add_argument("--compile", action="store_true", help="check that each mutant compiles without modifying the source tree")
    parser.add_argument(
        "--changed-since",
        metavar="BASE",
        help="with --compile, compile only entries whose source file or specs changed since BASE",
    )
    parser.add_argument("repo_root", nargs="?", default=".", help="repository root (default: current directory)")
    args = parser.parse_args()

    if args.changed_since and not args.compile:
        parser.error("--changed-since requires --compile")

    result = check(os.path.abspath(args.repo_root), args.compile, args.changed_since)
    if args.json:
        print(json.dumps(result, indent=2, sort_keys=True))
    elif result["ok"]:
        print(f"mutation anchors: ok ({result['checked']} entries checked)")

    if not result["ok"]:
        for failure in result["rotted"]:
            detail = f": {failure['detail']}" if failure.get("detail") else ""
            print(
                f"mutation anchors: {failure['table']} [{failure['label']}]: {failure['error']}{detail}",
                file=sys.stderr,
            )

    return 0 if result["ok"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
