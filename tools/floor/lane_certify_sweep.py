#!/usr/bin/env python3
"""Sweep temp roots left by interrupted lane-certify and Jest runs.

The certifier owns only the two names below, directly below the supplied temp
directory.  Keeping the predicate that narrow makes this safe to invoke at
the start of both the shell certifier and its Jest suites.
"""
import argparse
import os
import shutil
import subprocess
import sys
import time


def lane_temp_name(name):
    return name.startswith("peer-lane-certify.") or name.startswith("lane-certify-test-")


def stale_lane_directory(entry, cutoff):
    """Return whether an entry is one of our old, real directories."""
    if not lane_temp_name(entry.name) or not entry.is_dir(follow_symlinks=False):
        return False
    try:
        return entry.stat(follow_symlinks=False).st_mtime < cutoff
    except OSError as exc:
        print(f"lane-certify: could not stat temporary directory {entry.path}: {exc}", file=sys.stderr)
        return False


def sweep_temp_dirs(tmpdir, max_age_seconds):
    cutoff = time.time() - max_age_seconds
    try:
        entries = list(os.scandir(tmpdir))
    except FileNotFoundError:
        return True
    except OSError as exc:
        print(f"lane-certify: could not scan temporary directory {tmpdir}: {exc}", file=sys.stderr)
        return False

    ok = True
    for entry in entries:
        if not stale_lane_directory(entry, cutoff):
            continue
        try:
            shutil.rmtree(entry.path)
        except OSError as exc:
            print(f"lane-certify: could not remove stale temporary directory {entry.path}: {exc}", file=sys.stderr)
            ok = False
        else:
            print(f"lane-certify: removed stale temporary directory {entry.path}", file=sys.stderr)
    return ok


def prune_missing_worktrees(repo_root):
    result = subprocess.run(
        ["git", "-C", repo_root, "worktree", "prune", "--expire", "now", "--verbose"],
        capture_output=True,
        text=True,
    )
    for line in (result.stdout + result.stderr).splitlines():
        print(f"lane-certify: worktree prune: {line}", file=sys.stderr)
    if result.returncode:
        print(f"lane-certify: worktree prune failed (exit {result.returncode})", file=sys.stderr)
        return False
    return True


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--tmpdir", required=True)
    parser.add_argument("--repo-root", required=True)
    parser.add_argument("--max-age-seconds", type=int, default=120 * 60)
    args = parser.parse_args()
    if args.max_age_seconds < 0:
        parser.error("--max-age-seconds must be non-negative")

    temp_ok = sweep_temp_dirs(args.tmpdir, args.max_age_seconds)
    prune_ok = prune_missing_worktrees(args.repo_root)
    return 0 if temp_ok and prune_ok else 1


if __name__ == "__main__":
    raise SystemExit(main())
