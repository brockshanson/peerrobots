#!/usr/bin/env python3
"""last_green.py — resolve `--base last-green` for a pre-push floor.

Prints the sha of the newest clean, passing floor stamp under
<repo_root>/.agents/ whose sha is an ancestor of HEAD (nearest by commit
count), or exits 1 with a reason on stderr.

A stamp qualifies only if it is a receipt the tag tier would also accept as
"this sha was green": a full commit sha, ok:true, dirty:false,
synthetic:false, mutation_proof.ok:true, and mutation_proof.cache_hits:0.
HEAD's own stamp is skipped: proving "since HEAD" would prove nothing.

This narrows the mutation proof to "tests changed since the last green
floor" — the Google/Stryker incremental idea. It is a PRE-PUSH convenience:
the tag tier must pass an explicit release base (previous tag) instead.
"""
import glob
import json
import os
import re
import subprocess
import sys


FULL_SHA = re.compile(r'^[0-9a-f]{40}$')


def git(repo_root, *args):
    return subprocess.run(['git', '-C', repo_root, *args], capture_output=True, text=True)


def main():
    if len(sys.argv) != 2:
        print('usage: last_green.py <repo_root>', file=sys.stderr)
        return 2
    repo_root = sys.argv[1]
    head = git(repo_root, 'rev-parse', 'HEAD').stdout.strip()
    best = None
    for path in glob.glob(os.path.join(repo_root, '.agents', 'floor-*.json')):
        try:
            with open(path) as f:
                stamp = json.load(f)
        except (OSError, json.JSONDecodeError):
            continue
        sha = stamp.get('sha')
        if not isinstance(sha, str) or not FULL_SHA.fullmatch(sha) or sha == head:
            continue
        if stamp.get('ok') is not True or stamp.get('dirty') is not False or stamp.get('synthetic') is not False:
            continue
        proof = stamp.get('mutation_proof')
        if not isinstance(proof, dict) or proof.get('ok') is not True:
            continue
        if type(proof.get('cache_hits')) is not int or proof['cache_hits'] != 0:
            continue
        if git(repo_root, 'merge-base', '--is-ancestor', sha, head).returncode != 0:
            continue
        distance = git(repo_root, 'rev-list', '--count', f'{sha}..{head}').stdout.strip()
        if not distance.isdigit() or int(distance) <= 0:
            continue
        if best is None or int(distance) < best[0]:
            best = (int(distance), sha, path)
    if best is None:
        print('last_green: no clean passing floor stamp on an ancestor of HEAD; pass an explicit --base', file=sys.stderr)
        return 1
    print(f'last_green: {best[1]} ({best[0]} commit(s) behind HEAD, {os.path.basename(best[2])})', file=sys.stderr)
    print(best[1])
    return 0


if __name__ == '__main__':
    sys.exit(main())
