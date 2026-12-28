#!/usr/bin/env python3
"""Discover Go packages holding cassette-tagged replay tests.

Why: the floor's go_test_cassette phase must find every `//go:build cassette`
test file without a hardcoded package list, so a cassette test added later is
picked up automatically instead of shipping past the gate the way
TestCassetteCopilotSignedOut and the SL-02 regression once did. Comparing
`go list -json` output with and without `-tags cassette` finds every test
file that appears ONLY under the tag — true by construction of Go build
constraints, regardless of what the file happens to be named.
"""
import json
import os
import subprocess
import sys


def _iter_json_objects(text):
    """`go list -json ./...` concatenates one JSON object per package with
    no enclosing array or separator; json.load can't parse that directly."""
    decoder = json.JSONDecoder()
    index = 0
    length = len(text)
    while index < length:
        while index < length and text[index] in " \t\r\n":
            index += 1
        if index >= length:
            break
        obj, end = decoder.raw_decode(text, index)
        yield obj
        index = end


def _list_test_files(repo_root, go_bin, tags):
    cmd = [go_bin, "list", "-json"]
    if tags:
        cmd += ["-tags", tags]
    cmd.append("./...")
    result = subprocess.run(cmd, cwd=repo_root, capture_output=True, text=True, check=True)
    files = {}
    for obj in _iter_json_objects(result.stdout):
        import_path = obj.get("ImportPath")
        if not import_path:
            continue
        files[import_path] = set(obj.get("TestGoFiles") or []) | set(obj.get("XTestGoFiles") or [])
    return files


def discover(repo_root, go_bin):
    """Import paths whose test file set only grows when -tags=cassette is set."""
    base = _list_test_files(repo_root, go_bin, None)
    tagged = _list_test_files(repo_root, go_bin, "cassette")
    return sorted(
        import_path
        for import_path, files in tagged.items()
        if files - base.get(import_path, set())
    )


def main():
    if len(sys.argv) != 2:
        print("usage: cassette_packages.py <repo-root>", file=sys.stderr)
        return 2
    repo_root = sys.argv[1]
    go_bin = os.environ.get("GO_BIN") or "go"
    try:
        packages = discover(repo_root, go_bin)
    except subprocess.CalledProcessError as exc:
        stderr = (exc.stderr or "").strip()
        print(f"cassette_packages: {' '.join(exc.cmd)} failed: {stderr}", file=sys.stderr)
        return 1
    for import_path in packages:
        print(import_path)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
