#!/usr/bin/env python3
"""Build the durable, machine-readable receipt for lane-certify.sh.

The shell wrapper owns the isolated worktree and command execution.  Keeping
receipt parsing here makes the emitted contract deterministic even when a
command crashes before it can write its normal JSON output.
"""
import argparse
import json
import os
import platform
import sys
import time
from collections import defaultdict


def load_json(path):
    try:
        with open(path, encoding="utf-8") as source:
            return json.load(source)
    except (OSError, UnicodeError, json.JSONDecodeError) as exc:
        return {"ok": False, "error": f"unreadable JSON receipt {os.path.basename(path)}: {exc}"}


def load_phases(path):
    phases = {}
    try:
        with open(path, encoding="utf-8") as source:
            for line in source:
                name, rc = line.rstrip("\n").split("\t", 1)
                code = int(rc)
                phases[name] = {"ok": code == 0, "exit_code": code}
    except (OSError, ValueError):
        phases["receipt_assembly"] = {"ok": False, "exit_code": None}
    return phases


def output_tail(output, limit=20):
    lines = []
    for chunk in output:
        lines.extend(line for line in str(chunk).splitlines() if line)
    return lines[-limit:]


def go_package(event):
    package = event.get("Package") or event.get("ImportPath")
    if not isinstance(package, str) or not package:
        return "<unknown>"
    return package.rsplit(" [", 1)[0] if package.endswith(".test]") and " [" in package else package


def go_failures(path, exit_code):
    failed_tests = set()
    failed_test_packages = set()
    package_output = defaultdict(list)
    unattributed_output = []
    all_output = []
    package_failures = {}
    try:
        with open(path, encoding="utf-8", errors="replace") as source:
            for raw_line in source:
                try:
                    event = json.loads(raw_line)
                except json.JSONDecodeError:
                    all_output.append(raw_line)
                    continue
                package = go_package(event)
                output = event.get("Output")
                if isinstance(output, str):
                    if package == "<unknown>":
                        unattributed_output.append(output)
                    else:
                        package_output[package].append(output)
                    all_output.append(output)
                action = event.get("Action")
                test = event.get("Test")
                if action == "fail" and isinstance(test, str) and test:
                    failed_tests.add((package, test))
                    failed_test_packages.add(package)
                elif event.get("FailedBuild"):
                    package_failures[package] = "build_failure"
                elif action == "build-fail":
                    package_failures[package] = "build_failure"
                elif action == "fail" and not test:
                    package_failures.setdefault(package, "non_test_exit")
    except OSError:
        return {"tests": [], "non_test": [{
            "kind": "non_test_exit",
            "package": "<unknown>",
            "output_tail": [f"go test output is unreadable: {path}"],
        }]}

    non_test = [
        {
            "kind": kind,
            "package": package,
            "output_tail": output_tail(package_output.get(package, []) + unattributed_output or all_output),
        }
        for package, kind in sorted(package_failures.items())
        if package not in failed_test_packages
    ]
    if exit_code not in (None, 0) and not failed_tests and not non_test:
        non_test.append({
            "kind": "non_test_exit",
            "package": "<unknown>",
            "output_tail": output_tail(all_output),
        })
    return {
        "tests": [f"{package}.{test}" for package, test in sorted(failed_tests)],
        "non_test": non_test,
    }


def jest_result(path):
    raw = load_json(path)
    if not isinstance(raw, dict) or "error" in raw:
        return {"passed": 0, "failed": 0, "pending": 0}, []
    failures = []
    for suite in raw.get("testResults", []):
        for assertion in suite.get("assertionResults", []):
            if assertion.get("status") == "failed":
                failures.append(assertion.get("fullName") or assertion.get("title") or "<unnamed Jest assertion>")
    return {
        "passed": raw.get("numPassedTests", 0),
        "failed": raw.get("numFailedTests", 0),
        "pending": raw.get("numPendingTests", 0),
    }, sorted(set(failures))


def classify_mutation_error(error):
    text = str(error)
    if "does not compile" in text:
        return "compile"
    if "MUTANT SURVIVED" in text:
        return "survived"
    if "expect_fail" in text or "pre-registered" in text:
        return "expect_fail"
    if "baseline" in text:
        return "baseline"
    return "other"


def mutation_summary(anchors, engine):
    bad = defaultdict(set)
    engine_mutations = engine.get("mutations", []) if isinstance(engine, dict) else []
    for item in anchors.get("rotted", []) if isinstance(anchors, dict) else []:
        if not isinstance(item, dict):
            continue
        kind = classify_mutation_error(item.get("error", ""))
        bad[kind].add((item.get("table"), item.get("label")))
    for item in engine_mutations:
        if not isinstance(item, dict) or item.get("ok") is True:
            continue
        kind = classify_mutation_error(item.get("error", ""))
        bad[kind].add((item.get("entry_source"), item.get("label")))
    if isinstance(engine, dict) and engine.get("ok") is False and not engine_mutations:
        bad["other"].add(("<engine>", engine.get("error", "unknown mutation engine failure"), None))
    return {
        "ok": bool(isinstance(anchors, dict) and anchors.get("ok") is True and isinstance(engine, dict) and engine.get("ok") is True),
        "total": len(engine_mutations),
        "bad_by_kind": {kind: len(items) for kind, items in sorted(bad.items())},
        "anchor_compile_checked": anchors.get("compile_checked", 0) if isinstance(anchors, dict) else 0,
        "entries": [
            {key: item[key] for key in ("label", "file", "ok", "killed", "error", "detail", "observed_failing", "baseline_failing") if key in item}
            for item in engine_mutations
            if isinstance(item, dict)
        ],
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--candidate", required=True)
    parser.add_argument("--base", required=True)
    parser.add_argument("--started", required=True, type=float)
    parser.add_argument("--phases", required=True)
    parser.add_argument("--go-output", required=True)
    parser.add_argument("--jest-json", required=True)
    parser.add_argument("--anchors", required=True)
    parser.add_argument("--engine", required=True)
    parser.add_argument("--protection", required=True)
    parser.add_argument("--protected-test-runs", required=True)
    parser.add_argument("--assertions", required=True)
    parser.add_argument("--mode", choices=("full", "mutants-only"), required=True)
    parser.add_argument("--out", help="write the receipt here instead of stdout")
    args = parser.parse_args()

    phases = load_phases(args.phases)
    anchors = load_json(args.anchors)
    engine = load_json(args.engine)
    protection = load_json(args.protection)
    protected_test_runs = load_json(args.protected_test_runs)
    assertions = load_json(args.assertions)
    jest_counts, jest_failures = jest_result(args.jest_json)
    mutation = mutation_summary(anchors, engine)
    go_phase = phases.get("go_test", {})
    go_result = go_failures(args.go_output, go_phase.get("exit_code"))
    receipt = {
        "schema": "peerrobots/lane-certify/v1",
        "candidate": args.candidate,
        "base": args.base,
        "mode": args.mode,
        "ok": all(phase["ok"] for phase in phases.values()) and mutation["ok"],
        "counts": {
            "phases": phases,
            "go_failed_tests": len(go_result["tests"]),
            "jest": jest_counts,
        },
        "failing_tests": {"go": go_result["tests"], "jest": jest_failures},
        "go_non_test_failures": go_result["non_test"],
        "mutation": mutation,
        "protection": protection,
        "protected_test_runs": protected_test_runs,
        "assertion_changes": assertions.get("changes", []) if isinstance(assertions, dict) else [],
        "wall_seconds": round(max(0.0, time.time() - args.started), 3),
        "host": {"os": platform.system().lower(), "arch": platform.machine().lower()},
    }
    rendered = json.dumps(receipt, indent=2, sort_keys=True) + "\n"
    if args.out:
        with open(args.out, "w", encoding="utf-8") as destination:
            destination.write(rendered)
    else:
        sys.stdout.write(rendered)
    return 0 if receipt["ok"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
